//go:build linux

package linux

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	wlDisplayID  uint32 = 1
	wlRegistryID uint32 = 2

	// wl_display requests & events
	wlDisplayOpSync      uint16 = 0
	wlDisplayOpRegistry  uint16 = 1
	wlDisplayEvError     uint16 = 0
	wlDisplayEvDeleteID  uint16 = 1
	wlCallbackEvDone     uint16 = 0
	wlRegistryOpBind     uint16 = 0
	wlRegistryEvGlobal   uint16 = 0

	// zwlr_data_control_manager_v1 / ext_data_control_manager_v1 requests
	dcMgrOpCreateSource uint16 = 0
	dcMgrOpGetDevice    uint16 = 1

	// zwlr_data_control_device_v1 / ext_data_control_device_v1 requests & events
	dcDevOpSetSelection uint16 = 0
	dcDevEvDataOffer    uint16 = 0
	dcDevEvSelection    uint16 = 1
	dcDevEvFinished     uint16 = 2

	// offer requests & events
	dcOfferOpReceive uint16 = 0
	dcOfferOpDestroy uint16 = 1
	dcOfferEvOffer   uint16 = 0

	// source requests & events
	dcSourceOpOffer     uint16 = 0
	dcSourceOpDestroy   uint16 = 1
	dcSourceEvSend      uint16 = 0
	dcSourceEvCancelled uint16 = 1

	maxClipboardReadBytes = 256 << 20 // 256 MiB
)

type wlGlobal struct {
	name    uint32
	iface   string
	version uint32
}

type waylandDataControlClient struct {
	conn *net.UnixConn

	writeMu sync.Mutex
	mu      sync.Mutex

	nextClientID uint32
	freeIDs      []uint32

	globals       []wlGlobal
	syncWaiters   map[uint32]chan struct{}
	seatID        uint32
	managerID     uint32
	managerIface  string
	deviceID      uint32
	pendingOffers map[uint32][]string
	currentOffer  uint32
	currentMIMEs  []string
	selectionSeq  int64

	activeSources map[uint32]map[string][]byte
	currentSource uint32

	listenersMu sync.Mutex
	listeners   map[int]chan struct{}
	nextSubID   int

	closed    atomic.Bool
	closeOnce sync.Once
	doneCh    chan struct{}
}

func resolveWaylandSocketPath(override string) string {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		return trimmed
	}
	disp := strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY"))
	if disp == "" {
		return ""
	}
	if filepath.IsAbs(disp) {
		return disp
	}
	xdgRun := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	if xdgRun == "" {
		return ""
	}
	return filepath.Join(xdgRun, disp)
}

func dialWaylandDataControl(socketOverride string) (*waylandDataControlClient, error) {
	sockPath := resolveWaylandSocketPath(socketOverride)
	if sockPath == "" {
		return nil, errors.New("WAYLAND_DISPLAY socket path not available")
	}
	addr, err := net.ResolveUnixAddr("unix", sockPath)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return nil, err
	}

	c := &waylandDataControlClient{
		conn:          conn,
		nextClientID:  3, // 1 = wl_display, 2 = wl_registry
		syncWaiters:   make(map[uint32]chan struct{}),
		pendingOffers: make(map[uint32][]string),
		activeSources: make(map[uint32]map[string][]byte),
		listeners:     make(map[int]chan struct{}),
		selectionSeq:  1,
		doneCh:        make(chan struct{}),
	}

	go c.readLoop()

	// 1. Enumerate globals via wl_display.get_registry(2) + sync roundtrip.
	var regPayload [4]byte
	binary.LittleEndian.PutUint32(regPayload[:], wlRegistryID)
	if err := c.sendMsg(wlDisplayID, wlDisplayOpRegistry, regPayload[:], -1); err != nil {
		c.Close()
		return nil, err
	}
	if err := c.roundtrip(1500 * time.Millisecond); err != nil {
		c.Close()
		return nil, err
	}

	// 2. Locate wl_seat and either ext_data_control_manager_v1 or zwlr_data_control_manager_v1.
	c.mu.Lock()
	var seatGlobal *wlGlobal
	var extMgrGlobal *wlGlobal
	var wlrMgrGlobal *wlGlobal
	for i := range c.globals {
		g := &c.globals[i]
		switch g.iface {
		case "wl_seat":
			if seatGlobal == nil {
				seatGlobal = g
			}
		case "ext_data_control_manager_v1":
			if extMgrGlobal == nil {
				extMgrGlobal = g
			}
		case "zwlr_data_control_manager_v1":
			if wlrMgrGlobal == nil {
				wlrMgrGlobal = g
			}
		}
	}
	if seatGlobal == nil || (extMgrGlobal == nil && wlrMgrGlobal == nil) {
		c.mu.Unlock()
		c.Close()
		return nil, errors.New("compositor does not advertise ext_data_control_manager_v1 or zwlr_data_control_manager_v1")
	}

	mgrGlobal := extMgrGlobal
	wantMgrVer := uint32(1)
	if mgrGlobal == nil {
		mgrGlobal = wlrMgrGlobal
		wantMgrVer = min(mgrGlobal.version, 2)
		if wantMgrVer == 0 {
			wantMgrVer = 1
		}
	}

	seatID := c.allocIDLocked()
	mgrID := c.allocIDLocked()
	devID := c.allocIDLocked()
	c.seatID = seatID
	c.managerID = mgrID
	c.managerIface = mgrGlobal.iface
	c.deviceID = devID
	seatName := seatGlobal.name
	seatVer := min(seatGlobal.version, 2)
	if seatVer == 0 {
		seatVer = 1
	}
	mgrName := mgrGlobal.name
	mgrIface := mgrGlobal.iface
	c.mu.Unlock()

	if err := c.bindRegistryGlobal(seatName, "wl_seat", seatVer, seatID); err != nil {
		c.Close()
		return nil, err
	}
	if err := c.bindRegistryGlobal(mgrName, mgrIface, wantMgrVer, mgrID); err != nil {
		c.Close()
		return nil, err
	}

	// 3. Create data control device: get_data_device(id: new_id, seat: object)
	var devPayload [8]byte
	binary.LittleEndian.PutUint32(devPayload[0:4], devID)
	binary.LittleEndian.PutUint32(devPayload[4:8], seatID)
	if err := c.sendMsg(mgrID, dcMgrOpGetDevice, devPayload[:], -1); err != nil {
		c.Close()
		return nil, err
	}

	// Roundtrip once so initial selection event from compositor is populated before returning.
	if err := c.roundtrip(1500 * time.Millisecond); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *waylandDataControlClient) Close() {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.conn != nil {
			_ = c.conn.Close()
		}
		c.mu.Lock()
		for id, ch := range c.syncWaiters {
			close(ch)
			delete(c.syncWaiters, id)
		}
		c.mu.Unlock()

		c.listenersMu.Lock()
		for id, ch := range c.listeners {
			close(ch)
			delete(c.listeners, id)
		}
		c.listenersMu.Unlock()
	})
}

func (c *waylandDataControlClient) IsAlive() bool {
	return c != nil && !c.closed.Load()
}

func (c *waylandDataControlClient) SubscribeSelection() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	c.listenersMu.Lock()
	id := c.nextSubID
	c.nextSubID++
	c.listeners[id] = ch
	c.listenersMu.Unlock()

	unsub := func() {
		c.listenersMu.Lock()
		delete(c.listeners, id)
		c.listenersMu.Unlock()
	}
	return ch, unsub
}

func (c *waylandDataControlClient) notifySelectionListeners() {
	c.listenersMu.Lock()
	defer c.listenersMu.Unlock()
	for _, ch := range c.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (c *waylandDataControlClient) allocIDLocked() uint32 {
	if n := len(c.freeIDs); n > 0 {
		id := c.freeIDs[n-1]
		c.freeIDs = c.freeIDs[:n-1]
		return id
	}
	id := c.nextClientID
	c.nextClientID++
	return id
}

func encodeWaylandString(buf *bytes.Buffer, s string) {
	strLenWithNul := uint32(len(s) + 1)
	var lenBytes [4]byte
	binary.LittleEndian.PutUint32(lenBytes[:], strLenWithNul)
	buf.Write(lenBytes[:])
	buf.WriteString(s)
	buf.WriteByte(0)
	pad := (4 - (int(strLenWithNul) % 4)) % 4
	for i := 0; i < pad; i++ {
		buf.WriteByte(0)
	}
}

func decodeWaylandString(payload []byte) (string, int, bool) {
	if len(payload) < 4 {
		return "", 0, false
	}
	n := int(binary.LittleEndian.Uint32(payload[0:4]))
	if n == 0 {
		return "", 4, true
	}
	if n < 0 || n > 65536 {
		return "", 0, false
	}
	padded := ((n + 3) / 4) * 4
	if len(payload) < 4+padded {
		return "", 0, false
	}
	raw := payload[4 : 4+n]
	if len(raw) > 0 && raw[len(raw)-1] == 0 {
		raw = raw[:len(raw)-1]
	}
	return string(raw), 4 + padded, true
}

func (c *waylandDataControlClient) sendMsg(objID uint32, opcode uint16, payload []byte, fd int) error {
	if c.closed.Load() {
		return errors.New("wayland connection closed")
	}
	if len(payload)%4 != 0 {
		return fmt.Errorf("unaligned wayland payload (%d bytes)", len(payload))
	}
	totalLen := 8 + len(payload)
	if totalLen > 0xffff {
		return errors.New("wayland message exceeds 64KiB")
	}
	msg := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(msg[0:4], objID)
	binary.LittleEndian.PutUint32(msg[4:8], (uint32(totalLen)<<16)|uint32(opcode))
	copy(msg[8:], payload)

	var oob []byte
	if fd >= 0 {
		oob = syscall.UnixRights(fd)
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(1500 * time.Millisecond))
	n, oobn, err := c.conn.WriteMsgUnix(msg, oob, nil)
	if err != nil {
		return err
	}
	if n != len(msg) || oobn != len(oob) {
		return io.ErrShortWrite
	}
	return nil
}

func (c *waylandDataControlClient) bindRegistryGlobal(name uint32, iface string, version uint32, newID uint32) error {
	var buf bytes.Buffer
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], name)
	buf.Write(u32[:])
	encodeWaylandString(&buf, iface)
	binary.LittleEndian.PutUint32(u32[:], version)
	buf.Write(u32[:])
	binary.LittleEndian.PutUint32(u32[:], newID)
	buf.Write(u32[:])
	return c.sendMsg(wlRegistryID, wlRegistryOpBind, buf.Bytes(), -1)
}

func (c *waylandDataControlClient) roundtrip(timeout time.Duration) error {
	ch := make(chan struct{})
	c.mu.Lock()
	cbID := c.allocIDLocked()
	c.syncWaiters[cbID] = ch
	c.mu.Unlock()

	var payload [4]byte
	binary.LittleEndian.PutUint32(payload[:], cbID)
	if err := c.sendMsg(wlDisplayID, wlDisplayOpSync, payload[:], -1); err != nil {
		c.mu.Lock()
		delete(c.syncWaiters, cbID)
		c.mu.Unlock()
		return err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		if c.closed.Load() {
			return errors.New("wayland connection closed during roundtrip")
		}
		return nil
	case <-timer.C:
		c.mu.Lock()
		delete(c.syncWaiters, cbID)
		c.mu.Unlock()
		return errors.New("wayland roundtrip timed out")
	}
}

func (c *waylandDataControlClient) readLoop() {
	defer func() {
		close(c.doneCh)
		c.Close()
	}()

	tmpBuf := make([]byte, 16*1024)
	oobBuf := make([]byte, syscall.CmsgSpace(16*4))
	var readBuf []byte
	var fdQueue []int

	defer func() {
		for _, fd := range fdQueue {
			_ = syscall.Close(fd)
		}
	}()

	for {
		n, oobn, _, _, err := c.conn.ReadMsgUnix(tmpBuf, oobBuf)
		if oobn > 0 {
			scms, parseErr := syscall.ParseSocketControlMessage(oobBuf[:oobn])
			if parseErr == nil {
				for _, scm := range scms {
					fds, fdErr := syscall.ParseUnixRights(&scm)
					if fdErr == nil {
						fdQueue = append(fdQueue, fds...)
					}
				}
			}
		}
		if n > 0 {
			readBuf = append(readBuf, tmpBuf[:n]...)
			for len(readBuf) >= 8 {
				objID := binary.LittleEndian.Uint32(readBuf[0:4])
				sizeAndOp := binary.LittleEndian.Uint32(readBuf[4:8])
				msgSize := int(sizeAndOp >> 16)
				opcode := uint16(sizeAndOp & 0xffff)
				if msgSize < 8 || msgSize%4 != 0 {
					return
				}
				if len(readBuf) < msgSize {
					break
				}
				payload := readBuf[8:msgSize]
				consumedFD := c.handleEvent(objID, opcode, payload, fdQueue)
				if consumedFD && len(fdQueue) > 0 {
					fdQueue = fdQueue[1:]
				}
				readBuf = readBuf[msgSize:]
			}
			if len(readBuf) == 0 && cap(readBuf) > 64*1024 {
				readBuf = nil
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *waylandDataControlClient) handleEvent(objID uint32, opcode uint16, payload []byte, fdQueue []int) (consumedFD bool) {
	c.mu.Lock()

	switch {
	case objID == wlDisplayID:
		if opcode == wlDisplayEvDeleteID && len(payload) >= 4 {
			freedID := binary.LittleEndian.Uint32(payload[0:4])
			delete(c.syncWaiters, freedID)
			delete(c.activeSources, freedID)
			if freedID >= 3 && freedID < 0xff000000 {
				c.freeIDs = append(c.freeIDs, freedID)
			}
			c.mu.Unlock()
			return false
		}
		if opcode == wlDisplayEvError {
			c.mu.Unlock()
			c.Close()
			return false
		}

	case objID == wlRegistryID:
		if opcode == wlRegistryEvGlobal && len(payload) >= 8 {
			name := binary.LittleEndian.Uint32(payload[0:4])
			iface, nextOff, ok := decodeWaylandString(payload[4:])
			if ok && len(payload) >= 4+nextOff+4 {
				ver := binary.LittleEndian.Uint32(payload[4+nextOff : 4+nextOff+4])
				c.globals = append(c.globals, wlGlobal{name: name, iface: iface, version: ver})
			}
			c.mu.Unlock()
			return false
		}

	case c.deviceID != 0 && objID == c.deviceID:
		switch opcode {
		case dcDevEvDataOffer:
			if len(payload) >= 4 {
				offerID := binary.LittleEndian.Uint32(payload[0:4])
				if offerID != 0 {
					c.pendingOffers[offerID] = nil
				}
			}
			c.mu.Unlock()
			return false

		case dcDevEvSelection:
			var newOffer uint32
			if len(payload) >= 4 {
				newOffer = binary.LittleEndian.Uint32(payload[0:4])
			}
			oldOffer := c.currentOffer
			var newMIMEs []string
			if newOffer != 0 {
				newMIMEs = slices.Clone(c.pendingOffers[newOffer])
				delete(c.pendingOffers, newOffer)
			}
			// Destroy any orphaned pending offers that were never selected.
			var staleOffers []uint32
			if oldOffer != 0 && oldOffer != newOffer {
				staleOffers = append(staleOffers, oldOffer)
			}
			c.currentOffer = newOffer
			c.currentMIMEs = newMIMEs
			c.selectionSeq++
			c.mu.Unlock()

			for _, stale := range staleOffers {
				_ = c.sendMsg(stale, dcOfferOpDestroy, nil, -1)
			}
			c.notifySelectionListeners()
			return false

		case dcDevEvFinished:
			c.mu.Unlock()
			c.Close()
			return false
		}

	default:
		// Check if objID is a sync wl_callback
		if waitCh, isSync := c.syncWaiters[objID]; isSync && opcode == wlCallbackEvDone {
			delete(c.syncWaiters, objID)
			c.mu.Unlock()
			close(waitCh)
			return false
		}

		// Check if objID is a pending or current data_offer receiving offer(mime_type)
		if opcode == dcOfferEvOffer {
			if mimes, isPending := c.pendingOffers[objID]; isPending {
				if mime, _, ok := decodeWaylandString(payload); ok && mime != "" {
					if !slices.Contains(mimes, mime) {
						c.pendingOffers[objID] = append(mimes, mime)
					}
				}
				c.mu.Unlock()
				return false
			}
			if objID != 0 && objID == c.currentOffer {
				if mime, _, ok := decodeWaylandString(payload); ok && mime != "" {
					if !slices.Contains(c.currentMIMEs, mime) {
						c.currentMIMEs = append(c.currentMIMEs, mime)
					}
				}
				c.mu.Unlock()
				return false
			}
		}

		// Check if objID is one of our active data sources receiving send(mime, fd) or cancelled()
		if mimeMap, isSource := c.activeSources[objID]; isSource {
			switch opcode {
			case dcSourceEvSend:
				mime, _, ok := decodeWaylandString(payload)
				var fd int = -1
				if len(fdQueue) > 0 {
					fd = fdQueue[0]
				}
				var data []byte
				if ok {
					data = mimeMap[mime]
				}
				c.mu.Unlock()
				if fd >= 0 {
					go writeAndClosePipeFD(fd, data)
					return true
				}
				return false

			case dcSourceEvCancelled:
				delete(c.activeSources, objID)
				if c.currentSource == objID {
					c.currentSource = 0
				}
				c.mu.Unlock()
				_ = c.sendMsg(objID, dcSourceOpDestroy, nil, -1)
				return false
			}
		}
	}

	c.mu.Unlock()
	return false
}

func writeAndClosePipeFD(fd int, data []byte) {
	f := os.NewFile(uintptr(fd), "wayland-clipboard-send")
	if f == nil {
		_ = syscall.Close(fd)
		return
	}
	defer f.Close()
	_ = f.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if len(data) > 0 {
		_, _ = f.Write(data)
	}
}

func (c *waylandDataControlClient) SnapshotOffer() (seq int64, offerID uint32, mimes []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.selectionSeq, c.currentOffer, slices.Clone(c.currentMIMEs)
}

func (c *waylandDataControlClient) ReadOfferMIME(offerID uint32, mime string, maxBytes int64) ([]byte, error) {
	if c.closed.Load() {
		return nil, errors.New("wayland connection closed")
	}
	if offerID == 0 {
		return nil, nil
	}
	if maxBytes <= 0 || maxBytes > maxClipboardReadBytes {
		maxBytes = maxClipboardReadBytes
	}

	// Fast-path: if we ourselves currently own the selection via activeSources, return our in-memory slice directly
	// without roundtripping through a pipe!
	c.mu.Lock()
	if c.currentOffer == offerID && c.currentSource != 0 {
		if srcMap, ok := c.activeSources[c.currentSource]; ok {
			if data, has := srcMap[mime]; has {
				cloned := bytes.Clone(data)
				c.mu.Unlock()
				return cloned, nil
			}
		}
	}
	if c.currentOffer != offerID {
		c.mu.Unlock()
		return nil, errors.New("clipboard selection offer changed during read")
	}
	c.mu.Unlock()

	rFile, wFile, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer rFile.Close()

	var buf bytes.Buffer
	encodeWaylandString(&buf, mime)

	sendErr := c.sendMsg(offerID, dcOfferOpReceive, buf.Bytes(), int(wFile.Fd()))
	// Close our write end immediately so EOF is observed as soon as the clipboard owner finishes writing.
	_ = wFile.Close()
	if sendErr != nil {
		return nil, sendErr
	}

	// Flush request to compositor via sync roundtrip so the source process receives the FD promptly.
	if err := c.roundtrip(1200 * time.Millisecond); err != nil {
		return nil, err
	}

	_ = rFile.SetReadDeadline(time.Now().Add(2500 * time.Millisecond))
	data, err := io.ReadAll(io.LimitReader(rFile, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return data[:maxBytes], nil
	}
	return data, nil
}

func (c *waylandDataControlClient) SetSelection(mimePayloads map[string][]byte) (int64, error) {
	if c.closed.Load() {
		return -1, errors.New("wayland connection closed")
	}

	c.mu.Lock()
	mgrID := c.managerID
	devID := c.deviceID
	prevSrc := c.currentSource
	c.mu.Unlock()

	if mgrID == 0 || devID == 0 {
		return -1, errors.New("wayland data control device not initialized")
	}

	// Empty map clears the clipboard selection: set_selection(0)
	if len(mimePayloads) == 0 {
		var clearPayload [4]byte
		if err := c.sendMsg(devID, dcDevOpSetSelection, clearPayload[:], -1); err != nil {
			return -1, err
		}
		if prevSrc != 0 {
			c.mu.Lock()
			delete(c.activeSources, prevSrc)
			if c.currentSource == prevSrc {
				c.currentSource = 0
			}
			c.mu.Unlock()
			_ = c.sendMsg(prevSrc, dcSourceOpDestroy, nil, -1)
		}
		_ = c.roundtrip(1200 * time.Millisecond)
		c.mu.Lock()
		seq := c.selectionSeq
		c.mu.Unlock()
		return seq, nil
	}

	clonedMap := make(map[string][]byte, len(mimePayloads))
	orderedMIMEs := make([]string, 0, len(mimePayloads))
	for k, v := range mimePayloads {
		if k == "" {
			continue
		}
		clonedMap[k] = bytes.Clone(v)
		orderedMIMEs = append(orderedMIMEs, k)
	}
	slices.Sort(orderedMIMEs)

	c.mu.Lock()
	srcID := c.allocIDLocked()
	c.activeSources[srcID] = clonedMap
	c.currentSource = srcID
	c.mu.Unlock()

	// 1. manager.create_data_source(srcID)
	var createPayload [4]byte
	binary.LittleEndian.PutUint32(createPayload[:], srcID)
	if err := c.sendMsg(mgrID, dcMgrOpCreateSource, createPayload[:], -1); err != nil {
		c.mu.Lock()
		delete(c.activeSources, srcID)
		c.mu.Unlock()
		return -1, err
	}

	// 2. source.offer(mime) for each advertised MIME type
	for _, mime := range orderedMIMEs {
		var offerBuf bytes.Buffer
		encodeWaylandString(&offerBuf, mime)
		if err := c.sendMsg(srcID, dcSourceOpOffer, offerBuf.Bytes(), -1); err != nil {
			return -1, err
		}
	}

	// 3. device.set_selection(srcID)
	var selPayload [4]byte
	binary.LittleEndian.PutUint32(selPayload[:], srcID)
	if err := c.sendMsg(devID, dcDevOpSetSelection, selPayload[:], -1); err != nil {
		return -1, err
	}

	// Roundtrip so compositor processes set_selection and emits our new selection event & seq.
	if err := c.roundtrip(1200 * time.Millisecond); err != nil {
		return -1, err
	}

	c.mu.Lock()
	seq := c.selectionSeq
	c.mu.Unlock()
	return seq, nil
}
