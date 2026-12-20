//go:build linux

package linux_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"clipgear/internal/platform"
	linuxplat "clipgear/internal/platform/linux"
	"clipgear/pkg/model"
)

func makeTestPNG(w, h int, c color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// mockHyprlandServer simulates Hyprland's .socket.sock IPC protocol.
type mockHyprlandServer struct {
	t          *testing.T
	sockPath   string
	ln         net.Listener
	mu         sync.Mutex
	luaMode    bool
	activeWin  map[string]any
	clients    []map[string]any
	monitors   []map[string]any
	cursor     map[string]int
	binds      []map[string]any
	dispatches []string
	keywords   []string
}

func startMockHyprlandServer(t *testing.T) *mockHyprlandServer {
	t.Helper()
	// Use /tmp short directory so Unix socket path stays well below 108-byte sun_path limit.
	shortDir, err := os.MkdirTemp("/tmp", "cg-hypr-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })

	sockPath := filepath.Join(shortDir, "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("Listen unix: %v", err)
	}
	srv := &mockHyprlandServer{
		t:        t,
		sockPath: sockPath,
		ln:       ln,
		cursor:   map[string]int{"x": 400, "y": 300},
		monitors: []map[string]any{
			{
				"id":              0,
				"name":            "DP-1",
				"width":           3840,
				"height":          2160,
				"scale":           2.0,
				"x":               0,
				"y":               0,
				"activeWorkspace": map[string]any{"id": 1, "name": "1"},
				"reserved":        []int{0, 32, 0, 0}, // Omarchy top Waybar 32px
				"transform":       0,
				"focused":         true,
			},
			{
				"id":              1,
				"name":            "HDMI-A-1",
				"width":           1920,
				"height":          1080,
				"scale":           1.0,
				"x":               1920,
				"y":               0,
				"activeWorkspace": map[string]any{"id": 2, "name": "2"},
				"reserved":        []int{0, 32, 0, 0},
				"transform":       0,
				"focused":         false,
			},
		},
	}
	t.Cleanup(func() { _ = ln.Close() })

	go srv.acceptLoop()
	return srv
}

func (s *mockHyprlandServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *mockHyprlandServer) handleConn(conn net.Conn) {
	defer conn.Close()
	raw, err := io.ReadAll(conn)
	if err != nil {
		return
	}
	cmd := strings.TrimSpace(string(raw))

	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case cmd == "j/activewindow":
		if s.activeWin == nil {
			_, _ = conn.Write([]byte("{}"))
			return
		}
		b, _ := json.Marshal(s.activeWin)
		_, _ = conn.Write(b)
	case cmd == "j/clients":
		b, _ := json.Marshal(s.clients)
		_, _ = conn.Write(b)
	case cmd == "j/monitors":
		b, _ := json.Marshal(s.monitors)
		_, _ = conn.Write(b)
	case cmd == "j/cursorpos":
		b, _ := json.Marshal(s.cursor)
		_, _ = conn.Write(b)
	case cmd == "j/binds":
		b, _ := json.Marshal(s.binds)
		_, _ = conn.Write(b)
	case cmd == "j/devices":
		_, _ = conn.Write([]byte(`{"keyboards":[{"name":"main-kb","layout":"us","active_keymap":"English (US)","main":true}]}`))
	case strings.HasPrefix(cmd, "dispatch "):
		arg := strings.TrimPrefix(cmd, "dispatch ")
		if s.luaMode && !strings.HasPrefix(strings.TrimSpace(arg), "hl.dsp.") {
			_, _ = conn.Write([]byte(
				`error: 3 [string "return hl.dispatch(` + arg + `)"]:1: ')' expected` +
					"\n\n → Note: dispatch in lua is a shorthand for hl.dispatch(...), your syntax might need to be updated.",
			))
			return
		}
		s.dispatches = append(s.dispatches, arg)
		// Update mock client workspace if movetoworkspacesilent or hl.dsp.window.move({ workspace = ... }) was dispatched!
		if strings.HasPrefix(arg, "movetoworkspacesilent ") {
			rest := strings.TrimPrefix(arg, "movetoworkspacesilent ")
			parts := strings.SplitN(rest, ",address:", 2)
			if len(parts) == 2 {
				wsSpec := strings.TrimSpace(parts[0])
				addr := strings.TrimSpace(parts[1])
				s.updateMockClientWorkspace(addr, wsSpec)
			}
		} else if strings.HasPrefix(arg, "hl.dsp.window.move(") && strings.Contains(arg, "workspace =") {
			wsIdx := strings.Index(arg, "workspace =")
			addrIdx := strings.Index(arg, `window = "address:`)
			if wsIdx >= 0 && addrIdx >= 0 {
				wsPart := strings.TrimSpace(arg[wsIdx+len("workspace ="):])
				if comma := strings.IndexByte(wsPart, ','); comma >= 0 {
					wsSpec := strings.Trim(strings.TrimSpace(wsPart[:comma]), `"`)
					addrPart := arg[addrIdx+len(`window = "address:`):]
					if q := strings.IndexByte(addrPart, '"'); q >= 0 {
						s.updateMockClientWorkspace(addrPart[:q], wsSpec)
					}
				}
			}
		}
		_, _ = conn.Write([]byte("ok"))
	case strings.HasPrefix(cmd, "keyword "):
		s.keywords = append(s.keywords, strings.TrimPrefix(cmd, "keyword "))
		_, _ = conn.Write([]byte("ok"))
	default:
		_, _ = conn.Write([]byte("ok"))
	}
}

func (s *mockHyprlandServer) updateMockClientWorkspace(addr, wsSpec string) {
	for i := range s.clients {
		if s.clients[i]["address"] == addr {
			if strings.HasPrefix(wsSpec, "special:") {
				s.clients[i]["workspace"] = map[string]any{"id": -99, "name": wsSpec}
			} else {
				var wsID int
				_, _ = fmt.Sscanf(wsSpec, "%d", &wsID)
				s.clients[i]["workspace"] = map[string]any{"id": wsID, "name": wsSpec}
			}
		}
	}
}

// mockWaylandDCServer simulates a Wayland compositor advertising ext_data_control_manager_v1.
type mockWaylandDCServer struct {
	sockPath string
	ln       *net.UnixListener

	mu             sync.Mutex
	clientConn     *net.UnixConn
	deviceObjID    uint32
	nextOfferID    uint32
	extPayloads    map[string][]byte
	clientSources  map[uint32][]string
	selectedSource uint32
}

func startMockWaylandDCServer(t *testing.T) *mockWaylandDCServer {
	t.Helper()
	shortDir, err := os.MkdirTemp("/tmp", "cg-wl-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })

	sockPath := filepath.Join(shortDir, "wl-0")
	addr, err := net.ResolveUnixAddr("unix", sockPath)
	if err != nil {
		t.Fatalf("ResolveUnixAddr: %v", err)
	}
	ln, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	srv := &mockWaylandDCServer{
		sockPath:      sockPath,
		ln:            ln,
		nextOfferID:   0xff000001,
		clientSources: make(map[uint32][]string),
	}
	go srv.acceptLoop()
	return srv
}

func wlEncodeStr(buf *bytes.Buffer, s string) {
	n := uint32(len(s) + 1)
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], n)
	buf.Write(b[:])
	buf.WriteString(s)
	buf.WriteByte(0)
	pad := (4 - (int(n) % 4)) % 4
	for i := 0; i < pad; i++ {
		buf.WriteByte(0)
	}
}

func wlDecodeStr(raw []byte) (string, int) {
	if len(raw) < 4 {
		return "", 0
	}
	n := int(binary.LittleEndian.Uint32(raw[:4]))
	padded := ((n + 3) / 4) * 4
	if n <= 0 || len(raw) < 4+padded {
		return "", 4
	}
	s := string(bytes.TrimRight(raw[4:4+n], "\x00"))
	return s, 4 + padded
}

func (s *mockWaylandDCServer) sendEvent(conn *net.UnixConn, objID uint32, opcode uint16, payload []byte, fd int) {
	msg := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint32(msg[0:4], objID)
	binary.LittleEndian.PutUint32(msg[4:8], (uint32(len(msg))<<16)|uint32(opcode))
	copy(msg[8:], payload)
	var oob []byte
	if fd >= 0 {
		oob = syscall.UnixRights(fd)
	}
	_, _, _ = conn.WriteMsgUnix(msg, oob, nil)
}

func (s *mockWaylandDCServer) acceptLoop() {
	conn, err := s.ln.AcceptUnix()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.clientConn = conn
	s.mu.Unlock()
	defer conn.Close()

	var mgrID uint32
	tmp := make([]byte, 16384)
	oob := make([]byte, syscall.CmsgSpace(16*4))
	var buf []byte
	var fds []int

	for {
		n, oobn, _, _, err := conn.ReadMsgUnix(tmp, oob)
		if oobn > 0 {
			if scms, pErr := syscall.ParseSocketControlMessage(oob[:oobn]); pErr == nil {
				for _, scm := range scms {
					if gotFDs, fErr := syscall.ParseUnixRights(&scm); fErr == nil {
						fds = append(fds, gotFDs...)
					}
				}
			}
		}
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			for len(buf) >= 8 {
				objID := binary.LittleEndian.Uint32(buf[0:4])
				szOp := binary.LittleEndian.Uint32(buf[4:8])
				sz := int(szOp >> 16)
				op := uint16(szOp & 0xffff)
				if sz < 8 || len(buf) < sz {
					break
				}
				payload := buf[8:sz]
				buf = buf[sz:]

				switch {
				case objID == 1 && op == 1: // wl_display.get_registry
					regID := binary.LittleEndian.Uint32(payload[0:4])
					for idx, g := range []struct {
						name uint32
						ifc  string
						ver  uint32
					}{
						{1, "wl_seat", 2},
						{2, "ext_data_control_manager_v1", 1},
					} {
						_ = idx
						var p bytes.Buffer
						var u [4]byte
						binary.LittleEndian.PutUint32(u[:], g.name)
						p.Write(u[:])
						wlEncodeStr(&p, g.ifc)
						binary.LittleEndian.PutUint32(u[:], g.ver)
						p.Write(u[:])
						s.sendEvent(conn, regID, 0, p.Bytes(), -1)
					}

				case objID == 1 && op == 0: // wl_display.sync
					cbID := binary.LittleEndian.Uint32(payload[0:4])
					var u [4]byte
					s.sendEvent(conn, cbID, 0, u[:], -1) // wl_callback.done
					binary.LittleEndian.PutUint32(u[:], cbID)
					s.sendEvent(conn, 1, 1, u[:], -1) // wl_display.delete_id

				case objID == 2 && op == 0: // wl_registry.bind
					gName := binary.LittleEndian.Uint32(payload[0:4])
					_, off := wlDecodeStr(payload[4:])
					newID := binary.LittleEndian.Uint32(payload[4+off+4 : 4+off+8])
					if gName == 2 {
						mgrID = newID
					}

				case mgrID != 0 && objID == mgrID && op == 1: // get_data_device
					devID := binary.LittleEndian.Uint32(payload[0:4])
					s.mu.Lock()
					s.deviceObjID = devID
					s.mu.Unlock()
					// Initial empty selection(0)
					var zero [4]byte
					s.sendEvent(conn, devID, 1, zero[:], -1)

				case mgrID != 0 && objID == mgrID && op == 0: // create_data_source
					srcID := binary.LittleEndian.Uint32(payload[0:4])
					s.mu.Lock()
					s.clientSources[srcID] = nil
					s.mu.Unlock()

				case s.isClientSource(objID) && op == 0: // source.offer
					mime, _ := wlDecodeStr(payload)
					s.mu.Lock()
					s.clientSources[objID] = append(s.clientSources[objID], mime)
					s.mu.Unlock()

				case s.isClientSource(objID) && op == 1: // source.destroy
					s.mu.Lock()
					delete(s.clientSources, objID)
					s.mu.Unlock()
					var u [4]byte
					binary.LittleEndian.PutUint32(u[:], objID)
					s.sendEvent(conn, 1, 1, u[:], -1)

				case s.isDevice(objID) && op == 0: // device.set_selection
					srcID := binary.LittleEndian.Uint32(payload[0:4])
					s.mu.Lock()
					prevSrc := s.selectedSource
					s.selectedSource = srcID
					s.extPayloads = nil
					mimes := append([]string(nil), s.clientSources[srcID]...)
					devID := s.deviceObjID
					var offerID uint32
					if srcID != 0 {
						offerID = s.nextOfferID
						s.nextOfferID++
					}
					s.mu.Unlock()

					if prevSrc != 0 && prevSrc != srcID {
						s.sendEvent(conn, prevSrc, 1, nil, -1) // source.cancelled
					}
					if offerID == 0 {
						var zero [4]byte
						s.sendEvent(conn, devID, 1, zero[:], -1)
					} else {
						var u [4]byte
						binary.LittleEndian.PutUint32(u[:], offerID)
						s.sendEvent(conn, devID, 0, u[:], -1) // data_offer
						for _, m := range mimes {
							var mb bytes.Buffer
							wlEncodeStr(&mb, m)
							s.sendEvent(conn, offerID, 0, mb.Bytes(), -1)
						}
						s.sendEvent(conn, devID, 1, u[:], -1) // selection
					}

				case objID >= 0xff000000 && op == 0: // offer.receive(mime, fd)
					mime, _ := wlDecodeStr(payload)
					if len(fds) > 0 {
						fd := fds[0]
						fds = fds[1:]
						s.mu.Lock()
						data := s.extPayloads[mime]
						s.mu.Unlock()
						f := os.NewFile(uintptr(fd), "offer-recv")
						if f != nil {
							_, _ = f.Write(data)
							_ = f.Close()
						} else {
							_ = syscall.Close(fd)
						}
					}
				}
			}
		}
		if err != nil {
			for _, fd := range fds {
				_ = syscall.Close(fd)
			}
			return
		}
	}
}

func (s *mockWaylandDCServer) isDevice(id uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deviceObjID != 0 && s.deviceObjID == id
}

func (s *mockWaylandDCServer) isClientSource(id uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.clientSources[id]
	return ok
}

func (s *mockWaylandDCServer) PublishExternalSelection(payloads map[string][]byte) {
	s.mu.Lock()
	conn := s.clientConn
	devID := s.deviceObjID
	prevSrc := s.selectedSource
	s.selectedSource = 0
	s.extPayloads = payloads
	offerID := s.nextOfferID
	s.nextOfferID++
	s.mu.Unlock()

	if prevSrc != 0 {
		s.sendEvent(conn, prevSrc, 1, nil, -1) // cancelled
	}
	var u [4]byte
	binary.LittleEndian.PutUint32(u[:], offerID)
	s.sendEvent(conn, devID, 0, u[:], -1)
	for mime := range payloads {
		var mb bytes.Buffer
		wlEncodeStr(&mb, mime)
		s.sendEvent(conn, offerID, 0, mb.Bytes(), -1)
	}
	s.sendEvent(conn, devID, 1, u[:], -1)
}

func (s *mockWaylandDCServer) RequestPasteFromClientSource(t *testing.T, mime string) []byte {
	t.Helper()
	s.mu.Lock()
	conn := s.clientConn
	srcID := s.selectedSource
	s.mu.Unlock()
	if srcID == 0 {
		t.Fatal("expected client to own current selection source")
	}

	rFile, wFile, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	defer rFile.Close()

	var mb bytes.Buffer
	wlEncodeStr(&mb, mime)
	s.sendEvent(conn, srcID, 0, mb.Bytes(), int(wFile.Fd()))
	_ = wFile.Close()

	_ = rFile.SetReadDeadline(time.Now().Add(2 * time.Second))
	got, err := io.ReadAll(rFile)
	if err != nil {
		t.Fatalf("ReadAll from client data source: %v", err)
	}
	return got
}

func TestWaylandDataControl_MultiMIMECopyWatchAndConcurrency(t *testing.T) {
	wlSrv := startMockWaylandDCServer(t)
	adapter := linuxplat.NewAdapter(
		linuxplat.WithWaylandSocketPath(wlSrv.sockPath),
		linuxplat.WithDataRoot(t.TempDir()),
	)
	defer adapter.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watchCh, err := adapter.WatchChanges(ctx, 200)
	if err != nil {
		t.Fatalf("WatchChanges: %v", err)
	}

	// 1. External copy with HTML + PlainText -> event-driven snapshot arrives automatically!
	wlSrv.PublishExternalSelection(map[string][]byte{
		"text/plain;charset=utf-8": []byte("Hello Omarchy"),
		"text/html":                []byte("<b>Hello Omarchy</b>"),
	})

	select {
	case snap := <-watchCh:
		if snap.IsEmpty || snap.IsSelfWrite || snap.IsSensitive {
			t.Fatalf("unexpected flags on external snapshot: %+v", snap)
		}
		if len(snap.Formats) != 2 {
			t.Fatalf("expected 2 formats (plain + html), got %+v", snap.Formats)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Wayland data-control push snapshot")
	}

	// 2. External sensitive password manager copy (x-kde-passwordManagerHint=secret)
	wlSrv.PublishExternalSelection(map[string][]byte{
		"text/plain;charset=utf-8": []byte("super-secret-pw"),
		"x-kde-passwordManagerHint": []byte("secret"),
	})
	select {
	case snap := <-watchCh:
		if !snap.IsSensitive {
			t.Fatalf("expected IsSensitive=true for x-kde-passwordManagerHint=secret, got %+v", snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sensitive snapshot")
	}

	// 3. Optimistic concurrency mismatch check
	if _, err := adapter.WriteFormatsIfUnchanged(999999, []platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("stale")},
	}, nil, true); !errors.Is(err, platform.ErrClipboardChanged) {
		t.Fatalf("expected ErrClipboardChanged, got %v", err)
	}

	// 4. Multi-MIME self-write (HTML + PlainText + SelfWrite marker) served simultaneously over SCM_RIGHTS!
	cur, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent: %v", err)
	}
	newSeq, err := adapter.WriteFormatsIfUnchanged(cur.ChangeCount, []platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("Multi MIME Plain")},
		{UTI: "public.html", Bytes: []byte("<em>Multi MIME HTML</em>")},
	}, nil, true)
	if err != nil || newSeq <= cur.ChangeCount {
		t.Fatalf("WriteFormatsIfUnchanged = (%d, %v), prev=%d", newSeq, err, cur.ChangeCount)
	}

	if gotPlain := string(wlSrv.RequestPasteFromClientSource(t, "text/plain;charset=utf-8")); gotPlain != "Multi MIME Plain" {
		t.Fatalf("pasted plain = %q, want Multi MIME Plain", gotPlain)
	}
	if gotHTML := string(wlSrv.RequestPasteFromClientSource(t, "text/html")); gotHTML != "<em>Multi MIME HTML</em>" {
		t.Fatalf("pasted html = %q, want <em>Multi MIME HTML</em>", gotHTML)
	}

	selfSnap, err := adapter.ReadCurrent()
	if err != nil || !selfSnap.IsSelfWrite {
		t.Fatalf("expected IsSelfWrite=true on self-written selection, got %+v (err=%v)", selfSnap, err)
	}

	// 5. File copy simultaneously serves BOTH Nautilus x-special/gnome-copied-files AND Chromium text/uri-list!
	if err := adapter.WriteFormats(nil, []string{"/home/dev/My Notes.md"}, true); err != nil {
		t.Fatalf("WriteFormats files: %v", err)
	}
	gotURI := string(wlSrv.RequestPasteFromClientSource(t, "text/uri-list"))
	gotGnome := string(wlSrv.RequestPasteFromClientSource(t, "x-special/gnome-copied-files"))
	if !strings.Contains(gotURI, "file:///home/dev/My%20Notes.md\r\n") {
		t.Fatalf("unexpected text/uri-list: %q", gotURI)
	}
	if !strings.HasPrefix(gotGnome, "copy\nfile:///home/dev/My%20Notes.md") {
		t.Fatalf("unexpected x-special/gnome-copied-files: %q", gotGnome)
	}
}

func TestHyprlandIntegration_PasteShortcutsPopupOriginScreenshotAndWindowMgmt(t *testing.T) {
	hypr := startMockHyprlandServer(t)

	// Prepare temporary .desktop file and PNG icon for app detection & icon extraction
	appDir := t.TempDir()
	iconBase := t.TempDir()
	iconDir := filepath.Join(iconBase, "hicolor", "128x128", "apps")
	if err := os.MkdirAll(iconDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	iconBytes := makeTestPNG(16, 16, color.NRGBA{R: 30, G: 140, B: 240, A: 255})
	if err := os.WriteFile(filepath.Join(iconDir, "ghostty.png"), iconBytes, 0o644); err != nil {
		t.Fatalf("WriteFile icon: %v", err)
	}
	desktopEntry := `[Desktop Entry]
Type=Application
Name=Ghostty
Name[zh_CN]=Ghostty 终端
Icon=ghostty
StartupWMClass=com.mitchellh.ghostty
Exec=ghostty
`
	if err := os.WriteFile(filepath.Join(appDir, "com.mitchellh.ghostty.desktop"), []byte(desktopEntry), 0o644); err != nil {
		t.Fatalf("WriteFile desktop: %v", err)
	}

	fakeScreenPNG := makeTestPNG(3840, 2160, color.NRGBA{R: 12, G: 34, B: 56, A: 255})

	adapter := linuxplat.NewAdapter(
		linuxplat.WithHyprlandSocketPath(hypr.sockPath),
		linuxplat.WithDBusSessionAddress("unix:path="+filepath.Join(t.TempDir(), "no-host-dbus.sock")),
		linuxplat.WithDisableWaylandDataControl(true),
		linuxplat.WithDesktopSearchDirs([]string{appDir}, []string{iconBase}),
		linuxplat.WithExecutablePath("/usr/local/bin/clipgear"),
		linuxplat.WithAutostartDir(filepath.Join(t.TempDir(), "autostart")),
		linuxplat.WithDataRoot(t.TempDir()),
		linuxplat.WithCommandRunner(func(name string, _ []byte, args ...string) ([]byte, error) {
			if name == "grim" {
				return fakeScreenPNG, nil
			}
			return nil, nil
		}, func(file string) (string, error) {
			if file == "grim" {
				return "/usr/bin/grim", nil
			}
			return "", errors.New("not found")
		}),
	)
	defer adapter.Close()

	// 1. FrontmostApp & ExtractAppIconPNG
	hypr.mu.Lock()
	hypr.activeWin = map[string]any{
		"address":      "0x55aa11",
		"mapped":       true,
		"hidden":       false,
		"at":           []int{40, 60},
		"size":         []int{900, 600},
		"workspace":    map[string]any{"id": 1, "name": "1"},
		"floating":     false,
		"monitor":      0,
		"class":        "com.mitchellh.ghostty",
		"title":        "zsh",
		"pid":          999999,
	}
	hypr.clients = []map[string]any{hypr.activeWin}
	hypr.mu.Unlock()

	front, err := adapter.FrontmostApp()
	if err != nil || front.BundleID != "com.mitchellh.ghostty" || front.Name != "Ghostty 终端" {
		t.Fatalf("FrontmostApp = %+v, err=%v", front, err)
	}
	gotIcon, err := adapter.ExtractAppIconPNG("com.mitchellh.ghostty")
	if err != nil || len(gotIcon) == 0 {
		t.Fatalf("ExtractAppIconPNG len=%d, err=%v", len(gotIcon), err)
	}

	// 2. CapturePreviousApp + RestoreFocusAndPasteWithOptions -> Terminal receives CTRL_SHIFT, V + Return!
	if err := adapter.CapturePreviousApp(model.AppBundleID); err != nil {
		t.Fatalf("CapturePreviousApp: %v", err)
	}
	if err := adapter.RestoreFocusAndPasteWithOptions(true, true); err != nil {
		t.Fatalf("RestoreFocusAndPasteWithOptions: %v", err)
	}
	hypr.mu.Lock()
	dispatches := append([]string(nil), hypr.dispatches...)
	hypr.dispatches = nil
	hypr.mu.Unlock()
	joined := strings.Join(dispatches, " | ")
	if !strings.Contains(joined, "focuswindow address:0x55aa11") ||
		!strings.Contains(joined, "sendshortcut CTRL_SHIFT, V, address:0x55aa11") ||
		!strings.Contains(joined, "sendshortcut , Return, address:0x55aa11") {
		t.Fatalf("unexpected terminal paste dispatches: %s", joined)
	}

	// Switch active window to Chromium (GUI app) -> receives CTRL, V!
	hypr.mu.Lock()
	hypr.activeWin = map[string]any{
		"address":   "0x77bb22",
		"mapped":    true,
		"hidden":    false,
		"at":        []int{100, 80},
		"size":      []int{1200, 800},
		"workspace": map[string]any{"id": 1, "name": "1"},
		"floating":  false,
		"monitor":   0,
		"class":     "chromium",
		"title":     "Omarchy Docs",
		"pid":       888888,
	}
	hypr.clients = append(hypr.clients, hypr.activeWin)
	hypr.mu.Unlock()

	_ = adapter.CapturePreviousApp(model.AppBundleID)
	_ = adapter.RestoreFocusAndPaste(true)
	hypr.mu.Lock()
	guiDispatches := strings.Join(hypr.dispatches, " | ")
	hypr.dispatches = nil
	hypr.mu.Unlock()
	if !strings.Contains(guiDispatches, "sendshortcut CTRL, V, address:0x77bb22") {
		t.Fatalf("expected CTRL, V for Chromium, got: %s", guiDispatches)
	}

	// 3. ComputePopupOrigin respects 2x scale (3840x2160 -> 1920x1080 logical) & 32px top Waybar reserve!
	px, py, err := adapter.ComputePopupOrigin(platform.PositionTray, 420, 760)
	if err != nil {
		t.Fatalf("ComputePopupOrigin: %v", err)
	}
	// Logical width=1920 => x = 1920 - 420 - 12 = 1488; top reserved=32 => y = 32 + 12 = 44
	if px != 1488 || py != 44 {
		t.Fatalf("ComputePopupOrigin(tray) = (%d, %d), want (1488, 44)", px, py)
	}

	// 4. XDG GlobalShortcuts Portal action dispatch & live Hyprland `global` bind reflection (zero `keyword bind` injection!)
	hypr.mu.Lock()
	hypr.binds = []map[string]any{
		{
			"modmask":     8 | 1, // ALT + SHIFT
			"submap":      "",
			"key":         "v",
			"description": "ClipGear clipboard",
			"dispatcher":  "global",
			"arg":         "com.sunshow.clipgear:toggle_popup",
		},
		{
			"modmask":     8 | 1, // ALT + SHIFT
			"submap":      "",
			"key":         "k",
			"description": "ClipGear quick phrases",
			"dispatcher":  "global",
			"arg":         "com.sunshow.clipgear:quick_phrases",
		},
		{
			"modmask":     8, // ALT
			"submap":      "",
			"key":         "a",
			"description": "ClipGear screenshot",
			"dispatcher":  "global",
			"arg":         "com.sunshow.clipgear:screenshot",
		},
	}
	hypr.mu.Unlock()

	var phrasesTriggered sync.WaitGroup
	phrasesTriggered.Add(1)
	_ = adapter.SyncPortalGlobalShortcuts([]platform.PortalShortcutSpec{
		{PortalID: "toggle_popup", Description: "Show/Hide Clipboard", PreferredTrigger: "Alt+Shift+V", Callback: func() {}},
		{PortalID: "quick_phrases", Description: "Show/Hide Quick Phrases", PreferredTrigger: "Alt+Shift+K", Callback: func() {
			phrasesTriggered.Done()
		}},
		{PortalID: "screenshot", Description: "Screenshot", Callback: func() {}},
	})

	if !adapter.DispatchShortcutAction("phrases") {
		t.Fatal("expected legacy CLI IPC alias 'phrases' to dispatch quick_phrases callback")
	}
	phrasesTriggered.Wait()

	portalSt := adapter.GetGlobalShortcutsPortalStatus()
	if !portalSt.ManagedByPortal || !portalSt.IsHyprland || portalSt.AppID != "com.sunshow.clipgear" {
		t.Fatalf("unexpected GetGlobalShortcutsPortalStatus: %+v", portalSt)
	}
	trigMap := make(map[string]string)
	for _, sc := range portalSt.Shortcuts {
		trigMap[sc.FullID] = sc.TriggerDescription
	}
	if trigMap["com.sunshow.clipgear:toggle_popup"] != "Alt+Shift+V" ||
		trigMap["com.sunshow.clipgear:quick_phrases"] != "Alt+Shift+K" ||
		trigMap["com.sunshow.clipgear:screenshot"] != "Alt+A" {
		t.Fatalf("expected Hyprland global dispatcher binds reflected in status, got %+v", trigMap)
	}

	hypr.mu.Lock()
	kwCount := len(hypr.keywords)
	hypr.mu.Unlock()
	if kwCount != 0 {
		t.Fatalf("expected zero runtime hyprctl keyword bind injections, got %d", kwCount)
	}

	// 4b. Non-blocking FocusFloatingPanel strictly waits for matching window title ("ClipGear Quick Phrases")
	// even when another ClipGear panel ("ClipGear") is still mapped during unmap transition!
	selfPID := os.Getpid()
	hypr.mu.Lock()
	hypr.dispatches = nil
	hypr.clients = append(hypr.clients, map[string]any{
		"address":   "0x111111",
		"mapped":    true,
		"hidden":    false,
		"at":        []int{1400, 44},
		"size":      []int{420, 760},
		"workspace": map[string]any{"id": 1, "name": "1"},
		"floating":  true,
		"pinned":    true,
		"monitor":   0,
		"class":     "com.sunshow.clipgear",
		"title":     "ClipGear",
		"pid":       selfPID,
	})
	hypr.mu.Unlock()

	// Pass nativeWindowPtr=0 in headless CGO tests so we don't dereference a non-GTK pointer in C.
	_ = adapter.ConfigureFloatingPanelNamed(0, "ClipGear Quick Phrases", 1488, 44, 420, 500)
	adapter.FocusFloatingPanel(0)

	time.Sleep(35 * time.Millisecond)
	hypr.mu.Lock()
	hypr.clients = append(hypr.clients, map[string]any{
		"address":   "0x222222",
		"mapped":    true,
		"hidden":    false,
		"at":        []int{0, 0},
		"size":      []int{420, 500},
		"workspace": map[string]any{"id": 1, "name": "1"},
		"floating":  false,
		"pinned":    false,
		"monitor":   0,
		"class":     "com.sunshow.clipgear",
		"title":     "ClipGear Quick Phrases",
		"pid":       selfPID,
	})
	hypr.mu.Unlock()

	var phrasesFocused bool
	for range 30 {
		hypr.mu.Lock()
		dStr := strings.Join(hypr.dispatches, " | ")
		hypr.mu.Unlock()
		if strings.Contains(dStr, "setfloating address:0x222222") &&
			strings.Contains(dStr, "movewindowpixel exact 1488 44,address:0x222222") &&
			strings.Contains(dStr, "focuswindow address:0x222222") &&
			!strings.Contains(dStr, "address:0x111111") {
			phrasesFocused = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !phrasesFocused {
		hypr.mu.Lock()
		dStr := strings.Join(hypr.dispatches, " | ")
		hypr.mu.Unlock()
		t.Fatalf("expected FocusFloatingPanel to strictly target 0x222222 (ClipGear Quick Phrases), got dispatches: %s", dStr)
	}

	// Remove selfPID mock panels before WindowLayoutController minimize-all test below.
	hypr.mu.Lock()
	hypr.clients = hypr.clients[:2]
	hypr.dispatches = nil
	hypr.mu.Unlock()

	// 5. Screenshot CaptureActiveDisplay converts 2x HiDPI logical client rects to physical image pixels!
	disp, err := adapter.CaptureActiveDisplay()
	if err != nil {
		t.Fatalf("CaptureActiveDisplay: %v", err)
	}
	if disp.LogicalW != 1920 || disp.LogicalH != 1080 || disp.ScaleFactor != 2.0 || len(disp.Windows) < 2 {
		t.Fatalf("unexpected CapturedDisplay: logical=%dx%d scale=%v wins=%+v", disp.LogicalW, disp.LogicalH, disp.ScaleFactor, disp.Windows)
	}
	// Ghostty logical (40,60,900,600) at 2.0x => physical (80,120,1800,1200)
	foundGhostty := false
	for _, w := range disp.Windows {
		if w.AppName == "Ghostty 终端" && w.X == 80 && w.Y == 120 && w.W == 1800 && w.H == 1200 {
			foundGhostty = true
		}
	}
	if !foundGhostty {
		t.Fatalf("expected 2x physical coordinates for Ghostty window, got %+v", disp.Windows)
	}

	// 6. WindowLayoutController: LeftHalf + ToggleMinimizeAll stash & restore
	if _, err := adapter.PerformWindowAction(model.WindowActionLeftHalf, model.WindowActionOptions{}); err != nil {
		t.Fatalf("PerformWindowAction(LeftHalf): %v", err)
	}
	minRes, err := adapter.PerformWindowAction(model.WindowActionMinimizeAllToggle, model.WindowActionOptions{})
	if err != nil || minRes.MinimizedCount != 2 {
		t.Fatalf("ToggleMinimizeAll (stash) = (%+v, %v), want MinimizedCount=2", minRes, err)
	}
	resRes, err := adapter.PerformWindowAction(model.WindowActionMinimizeAllToggle, model.WindowActionOptions{})
	if err != nil || resRes.RestoredCount != 2 {
		t.Fatalf("ToggleMinimizeAll (restore) = (%+v, %v), want RestoredCount=2", resRes, err)
	}
}

func TestLinuxCredentialStoreFallbackAndAutostart(t *testing.T) {
	t.Setenv("CLIPGEAR_LINUX_FILE_KEYRING", "1")
	dataRoot := t.TempDir()
	autostartDir := filepath.Join(t.TempDir(), "autostart")

	adapter := linuxplat.NewAdapter(
		linuxplat.WithDataRoot(dataRoot),
		linuxplat.WithAutostartDir(autostartDir),
		linuxplat.WithExecutablePath("/home/dev/.local/bin/clipgear"),
	)
	defer adapter.Close()

	// Test raw binary 32-byte VaultKey roundtrip (including NUL & non-UTF8 bytes)
	rawSecret := []byte{0x00, 0xff, 0x10, 0x0a, 0x0d, 0x80, 0xfe, 0x42, 0x99, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
	account := "https://sync.example.com|user-123"

	if _, err := adapter.GetSecret(account); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound initially, got %v", err)
	}
	if err := adapter.SetSecret(account, rawSecret); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}

	// Verify disk file is encrypted (never contains plaintext bytes or base64 of plaintext)
	diskBytes, err := os.ReadFile(filepath.Join(dataRoot, ".keyring.json"))
	if err != nil {
		t.Fatalf("ReadFile .keyring.json: %v", err)
	}
	if bytes.Contains(diskBytes, rawSecret) {
		t.Fatal("expected .keyring.json to be AEAD encrypted, found raw secret bytes")
	}

	got, err := adapter.GetSecret(account)
	if err != nil || !bytes.Equal(got, rawSecret) {
		t.Fatalf("GetSecret = (%x, %v), want %x", got, err, rawSecret)
	}

	if err := adapter.DeleteSecret(account); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}
	if _, err := adapter.GetSecret(account); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound after delete, got %v", err)
	}

	// XDG Autostart .desktop lifecycle
	if err := adapter.SetLaunchAtLogin(true); err != nil {
		t.Fatalf("SetLaunchAtLogin(true): %v", err)
	}
	desktopFile := filepath.Join(autostartDir, "com.sunshow.clipgear.desktop")
	rawDesktop, err := os.ReadFile(desktopFile)
	if err != nil || !strings.Contains(string(rawDesktop), "Exec=/home/dev/.local/bin/clipgear") {
		t.Fatalf("unexpected autostart desktop file: %q (err=%v)", string(rawDesktop), err)
	}
	if err := adapter.SetLaunchAtLogin(false); err != nil {
		t.Fatalf("SetLaunchAtLogin(false): %v", err)
	}
	if _, err := os.Stat(desktopFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected autostart desktop file removed, err=%v", err)
	}
}

type mockPortalHostRegistry struct {
	mu           sync.Mutex
	registeredID string
	registerSeq  int
	propGetSeq   int
	callCounter  int
}

func (r *mockPortalHostRegistry) Register(appID string, _ map[string]dbus.Variant) *dbus.Error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.callCounter++
	r.registerSeq = r.callCounter
	r.registeredID = appID
	return nil
}

type mockPortalShortcutStruct struct {
	ID      string
	Options map[string]dbus.Variant
}

type mockPortalGlobalShortcuts struct {
	conn     *dbus.Conn
	registry *mockPortalHostRegistry

	mu            sync.Mutex
	lastSession   dbus.ObjectPath
	boundEntries  []mockPortalShortcutStruct
	configureCall int
}

func (p *mockPortalGlobalShortcuts) senderSlug(sender dbus.Sender) string {
	return strings.ReplaceAll(strings.TrimPrefix(string(sender), ":"), ".", "_")
}

func (p *mockPortalGlobalShortcuts) CreateSession(sender dbus.Sender, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	slug := p.senderSlug(sender)
	reqTok, _ := options["handle_token"].Value().(string)
	sessTok, _ := options["session_handle_token"].Value().(string)
	reqPath := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/portal/desktop/request/%s/%s", slug, reqTok))
	sessPath := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/portal/desktop/session/%s/%s", slug, sessTok))

	p.mu.Lock()
	p.lastSession = sessPath
	p.mu.Unlock()

	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = p.conn.Emit(reqPath, "org.freedesktop.portal.Request.Response", uint32(0), map[string]dbus.Variant{
			// xdg-desktop-portal sends session_handle as string ("s") inside a{sv}
			"session_handle": dbus.MakeVariant(string(sessPath)),
		})
	}()
	return reqPath, nil
}

func (p *mockPortalGlobalShortcuts) BindShortcuts(
	sender dbus.Sender,
	sessionHandle dbus.ObjectPath,
	shortcuts []mockPortalShortcutStruct,
	_ string,
	options map[string]dbus.Variant,
) (dbus.ObjectPath, *dbus.Error) {
	slug := p.senderSlug(sender)
	reqTok, _ := options["handle_token"].Value().(string)
	reqPath := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/portal/desktop/request/%s/%s", slug, reqTok))

	p.mu.Lock()
	p.lastSession = sessionHandle
	p.boundEntries = append([]mockPortalShortcutStruct(nil), shortcuts...)
	p.mu.Unlock()

	returned := make([]mockPortalShortcutStruct, 0, len(shortcuts))
	for _, sc := range shortcuts {
		opts := map[string]dbus.Variant{}
		if d, ok := sc.Options["description"]; ok {
			opts["description"] = d
		}
		// Simulate xdg-desktop-portal-hyprland leaving trigger_description empty until bound in compositor
		if sc.ID == "toggle_popup" {
			opts["trigger_description"] = dbus.MakeVariant("Alt+Shift+V")
		}
		returned = append(returned, mockPortalShortcutStruct{
			ID:      sc.ID,
			Options: opts,
		})
	}

	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = p.conn.Emit(reqPath, "org.freedesktop.portal.Request.Response", uint32(0), map[string]dbus.Variant{
			"shortcuts": dbus.MakeVariant(returned),
		})
	}()
	return reqPath, nil
}

type mockPortalProperties struct {
	registry *mockPortalHostRegistry
	version  uint32
}

func (pr *mockPortalProperties) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	pr.registry.mu.Lock()
	pr.registry.callCounter++
	pr.registry.propGetSeq = pr.registry.callCounter
	pr.registry.mu.Unlock()

	if iface == "org.freedesktop.portal.GlobalShortcuts" && prop == "version" {
		return dbus.MakeVariant(pr.version), nil
	}
	return dbus.Variant{}, dbus.MakeFailedError(errors.New("unknown property"))
}

func TestXDGGlobalShortcutsPortal_DBusEndToEnd(t *testing.T) {
	dbusDaemonPath, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed, skipping live D-Bus portal test")
	}

	shortDir, err := os.MkdirTemp("/tmp", "cg-dbus-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
	sockPath := filepath.Join(shortDir, "bus.sock")
	confPath := filepath.Join(shortDir, "bus.conf")
	busConf := `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=` + sockPath + `</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>`
	if err := os.WriteFile(confPath, []byte(busConf), 0o600); err != nil {
		t.Fatalf("WriteFile bus.conf: %v", err)
	}

	cmd := exec.Command(
		dbusDaemonPath,
		"--config-file="+confPath,
		"--nofork",
		"--nopidfile",
		"--print-address",
	)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	type addrResult struct {
		line string
		err  error
	}
	addrCh := make(chan addrResult, 1)
	go func() {
		line, rErr := bufio.NewReader(stdoutPipe).ReadString('\n')
		addrCh <- addrResult{line: line, err: rErr}
	}()

	var busAddr string
	select {
	case res := <-addrCh:
		if res.err != nil {
			t.Fatalf("read dbus address: %v", res.err)
		}
		busAddr = strings.TrimSpace(res.line)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dbus-daemon --print-address")
	}
	if busAddr == "" {
		t.Fatal("empty dbus-daemon address")
	}

	srvConn, err := dbus.Connect(busAddr)
	if err != nil {
		t.Fatalf("dbus.Connect mock portal server: %v", err)
	}
	t.Cleanup(func() { _ = srvConn.Close() })

	reply, err := srvConn.RequestName("org.freedesktop.portal.Desktop", dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName org.freedesktop.portal.Desktop = (%v, %v)", reply, err)
	}

	reg := &mockPortalHostRegistry{}
	gs := &mockPortalGlobalShortcuts{conn: srvConn, registry: reg}
	props := &mockPortalProperties{registry: reg, version: 1} // v1 like xdg-desktop-portal-hyprland (no ConfigureShortcuts)

	const portalPath = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	if err := srvConn.Export(reg, portalPath, "org.freedesktop.host.portal.Registry"); err != nil {
		t.Fatalf("Export Registry: %v", err)
	}
	if err := srvConn.Export(gs, portalPath, "org.freedesktop.portal.GlobalShortcuts"); err != nil {
		t.Fatalf("Export GlobalShortcuts: %v", err)
	}
	if err := srvConn.Export(props, portalPath, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatalf("Export Properties: %v", err)
	}

	adapter := linuxplat.NewAdapter(
		linuxplat.WithDBusSessionAddress(busAddr),
		linuxplat.WithDisableWaylandDataControl(true),
		linuxplat.WithDataRoot(t.TempDir()),
	)
	defer adapter.Close()

	activatedCh := make(chan string, 8)
	err = adapter.SyncPortalGlobalShortcuts([]platform.PortalShortcutSpec{
		{
			PortalID:         "toggle_popup",
			Description:      "Show/Hide Clipboard",
			PreferredTrigger: "Alt+Shift+V",
			Callback:         func() { activatedCh <- "toggle_popup" },
		},
		{
			PortalID:         "quick_phrases",
			Description:      "Show/Hide Quick Phrases",
			PreferredTrigger: "Alt+Shift+K",
			Callback:         func() { activatedCh <- "quick_phrases" },
		},
		{
			PortalID:    "screenshot",
			Description: "Screenshot",
			Callback:    func() { activatedCh <- "screenshot" },
		},
	})
	if err != nil {
		t.Fatalf("SyncPortalGlobalShortcuts: %v", err)
	}

	// Verify host.portal.Registry.Register("com.sunshow.clipgear") ran BEFORE Properties.Get
	reg.mu.Lock()
	gotAppID := reg.registeredID
	regOrderOK := reg.registerSeq > 0 && reg.registerSeq < reg.propGetSeq
	reg.mu.Unlock()
	if gotAppID != "com.sunshow.clipgear" || !regOrderOK {
		t.Fatalf("expected Registry.Register(com.sunshow.clipgear) called before Properties.Get, got appID=%q regSeq=%d propSeq=%d",
			gotAppID, reg.registerSeq, reg.propGetSeq)
	}

	// Verify BindShortcuts payload & status
	st := adapter.GetGlobalShortcutsPortalStatus()
	if !st.ManagedByPortal || st.CanConfigureShortcuts || st.PortalVersion != 1 || len(st.Shortcuts) != 3 {
		t.Fatalf("unexpected portal status: %+v", st)
	}
	if st.Shortcuts[0].FullID != "com.sunshow.clipgear:toggle_popup" || st.Shortcuts[0].TriggerDescription != "Alt+Shift+V" {
		t.Fatalf("unexpected toggle_popup binding info: %+v", st.Shortcuts[0])
	}
	if st.Shortcuts[1].FullID != "com.sunshow.clipgear:quick_phrases" {
		t.Fatalf("unexpected quick_phrases binding info: %+v", st.Shortcuts[1])
	}

	// Simulate compositor firing hl.dsp.global("com.sunshow.clipgear:quick_phrases") -> Portal emits Activated!
	gs.mu.Lock()
	activeSess := gs.lastSession
	gs.mu.Unlock()
	if err := srvConn.Emit(
		portalPath,
		"org.freedesktop.portal.GlobalShortcuts.Activated",
		activeSess,
		"quick_phrases",
		uint64(123456),
		map[string]dbus.Variant{},
	); err != nil {
		t.Fatalf("Emit Activated: %v", err)
	}

	select {
	case gotID := <-activatedCh:
		if gotID != "quick_phrases" {
			t.Fatalf("expected quick_phrases activated, got %q", gotID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for GlobalShortcuts.Activated callback")
	}
}

func TestHyprlandLuaMode_DispatchersAndLuaConfigReflection(t *testing.T) {
	hypr := startMockHyprlandServer(t)
	hypr.mu.Lock()
	hypr.luaMode = true
	// Simulate Hyprland 0.57.2 Lua mode where `j/binds` emits opaque `HL.Dispatcher(global)` arg refs.
	hypr.binds = []map[string]any{
		{
			"modmask":     8,
			"submap":      "",
			"key":         "A",
			"description": "WeChat screenshot",
			"dispatcher":  "HL.Dispatcher(global)",
			"arg":         "384",
		},
	}
	hypr.activeWin = map[string]any{
		"address":   "0xabc123",
		"mapped":    true,
		"hidden":    false,
		"at":        []int{40, 60},
		"size":      []int{900, 600},
		"workspace": map[string]any{"id": 1, "name": "1"},
		"floating":  false,
		"monitor":   0,
		"class":     "com.mitchellh.ghostty",
		"title":     "zsh",
		"pid":       777777,
	}
	hypr.clients = []map[string]any{hypr.activeWin}
	hypr.mu.Unlock()

	hyprCfgDir := filepath.Join(t.TempDir(), "hypr")
	if err := os.MkdirAll(filepath.Join(hyprCfgDir, "hyprland"), 0o755); err != nil {
		t.Fatalf("MkdirAll hyprland: %v", err)
	}
	bindingsLua := `-- Hyprland 0.57+ Lua bindings
bind("SUPER + Q", hl.dsp.exec_cmd("ghostty"), "Launch terminal")
-- bind("ALT + X", hl.dsp.global("com.sunshow.clipgear:screenshot"), "Commented out")
bind("ALT + SHIFT + V", hl.dsp.global("com.sunshow.clipgear:toggle_popup"), "ClipGear clipboard")
hl.bind(
  "ALT + SHIFT + K",
  hl.dsp.global("com.sunshow.clipgear:quick_phrases")
)
`
	if err := os.WriteFile(filepath.Join(hyprCfgDir, "hyprland", "bindings.lua"), []byte(bindingsLua), 0o644); err != nil {
		t.Fatalf("WriteFile bindings.lua: %v", err)
	}

	adapter := linuxplat.NewAdapter(
		linuxplat.WithHyprlandSocketPath(hypr.sockPath),
		linuxplat.WithHyprlandConfigDir(hyprCfgDir),
		linuxplat.WithDBusSessionAddress("unix:path="+filepath.Join(t.TempDir(), "no-host-dbus.sock")),
		linuxplat.WithDisableWaylandDataControl(true),
		linuxplat.WithDataRoot(t.TempDir()),
	)
	defer adapter.Close()

	// 1. Verify Lua config `hl.dsp.global("com.sunshow.clipgear:...")` reflection (without bleeding from SUPER+Q or commented lines!)
	_ = adapter.SyncPortalGlobalShortcuts([]platform.PortalShortcutSpec{
		{PortalID: "toggle_popup", Description: "Show/Hide Clipboard"},
		{PortalID: "quick_phrases", Description: "Show/Hide Quick Phrases"},
		{PortalID: "screenshot", Description: "Screenshot"},
	})
	st := adapter.GetGlobalShortcutsPortalStatus()
	trigMap := make(map[string]string)
	for _, sc := range st.Shortcuts {
		trigMap[sc.FullID] = sc.TriggerDescription
	}
	if trigMap["com.sunshow.clipgear:toggle_popup"] != "Alt+Shift+V" ||
		trigMap["com.sunshow.clipgear:quick_phrases"] != "Alt+Shift+K" ||
		trigMap["com.sunshow.clipgear:screenshot"] != "" {
		t.Fatalf("unexpected Lua config trigger reflection: %+v", trigMap)
	}

	// 2. Verify terminal auto-paste + auto-submit switches automatically to Lua `hl.dsp.*` dispatchers!
	if err := adapter.CapturePreviousApp(model.AppBundleID); err != nil {
		t.Fatalf("CapturePreviousApp: %v", err)
	}
	if err := adapter.RestoreFocusAndPasteWithOptions(true, true); err != nil {
		t.Fatalf("RestoreFocusAndPasteWithOptions in Lua mode: %v", err)
	}
	hypr.mu.Lock()
	pasteDispatches := strings.Join(hypr.dispatches, " | ")
	hypr.dispatches = nil
	hypr.mu.Unlock()

	if !strings.Contains(pasteDispatches, `hl.dsp.focus({ window = "address:0xabc123" })`) ||
		!strings.Contains(pasteDispatches, `hl.dsp.send_shortcut({ mods = "CTRL + SHIFT", key = "V", window = "address:0xabc123" })`) ||
		!strings.Contains(pasteDispatches, `hl.dsp.send_shortcut({ mods = "", key = "Return", window = "address:0xabc123" })`) {
		t.Fatalf("expected Hyprland Lua dispatchers for paste, got: %s", pasteDispatches)
	}

	// 3. Verify FocusFloatingPanel uses `hl.dsp.window.float/pin/move` + `hl.dsp.focus`!
	selfPID := os.Getpid()
	hypr.mu.Lock()
	hypr.clients = append(hypr.clients, map[string]any{
		"address":   "0x334455",
		"mapped":    true,
		"hidden":    false,
		"at":        []int{0, 0},
		"size":      []int{420, 500},
		"workspace": map[string]any{"id": 1, "name": "1"},
		"floating":  false,
		"pinned":    false,
		"monitor":   0,
		"class":     "com.sunshow.clipgear",
		"title":     "ClipGear Quick Phrases",
		"pid":       selfPID,
	})
	hypr.mu.Unlock()

	_ = adapter.ConfigureFloatingPanelNamed(0, "ClipGear Quick Phrases", 1488, 44, 420, 500)
	adapter.FocusFloatingPanel(0)

	var luaPanelFocused bool
	for range 30 {
		hypr.mu.Lock()
		dStr := strings.Join(hypr.dispatches, " | ")
		hypr.mu.Unlock()
		if strings.Contains(dStr, `hl.dsp.window.float({ action = "set", window = "address:0x334455" })`) &&
			strings.Contains(dStr, `hl.dsp.window.pin({ action = "set", window = "address:0x334455" })`) &&
			strings.Contains(dStr, `hl.dsp.window.move({ x = 1488, y = 44, relative = false, window = "address:0x334455" })`) &&
			strings.Contains(dStr, `hl.dsp.focus({ window = "address:0x334455" })`) {
			luaPanelFocused = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !luaPanelFocused {
		hypr.mu.Lock()
		dStr := strings.Join(hypr.dispatches, " | ")
		hypr.mu.Unlock()
		t.Fatalf("expected Lua float/pin/move/focus for floating panel, got: %s", dStr)
	}

	// 4. Verify WindowLayoutController (LeftHalf, NextMonitor, MinimizeAllToggle stash & restore) in Lua mode!
	hypr.mu.Lock()
	hypr.clients = hypr.clients[:1]
	hypr.dispatches = nil
	hypr.mu.Unlock()

	if _, err := adapter.PerformWindowAction(model.WindowActionNextMonitor, model.WindowActionOptions{}); err != nil {
		t.Fatalf("PerformWindowAction(NextMonitor) in Lua mode: %v", err)
	}
	if _, err := adapter.PerformWindowAction(model.WindowActionLeftHalf, model.WindowActionOptions{}); err != nil {
		t.Fatalf("PerformWindowAction(LeftHalf) in Lua mode: %v", err)
	}
	minRes, err := adapter.PerformWindowAction(model.WindowActionMinimizeAllToggle, model.WindowActionOptions{})
	if err != nil || minRes.MinimizedCount != 1 {
		t.Fatalf("MinimizeAllToggle (stash) in Lua mode = (%+v, %v), want 1", minRes, err)
	}
	resRes, err := adapter.PerformWindowAction(model.WindowActionMinimizeAllToggle, model.WindowActionOptions{})
	if err != nil || resRes.RestoredCount != 1 {
		t.Fatalf("MinimizeAllToggle (restore) in Lua mode = (%+v, %v), want 1", resRes, err)
	}
}

func TestXDGGlobalShortcutsPortal_DelayedStartAndPortalRestartRecovery(t *testing.T) {
	dbusDaemonPath, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed, skipping live D-Bus portal recovery test")
	}

	shortDir, err := os.MkdirTemp("/tmp", "cg-dbus-rec-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
	sockPath := filepath.Join(shortDir, "bus.sock")
	confPath := filepath.Join(shortDir, "bus.conf")
	busConf := `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=` + sockPath + `</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>`
	if err := os.WriteFile(confPath, []byte(busConf), 0o600); err != nil {
		t.Fatalf("WriteFile bus.conf: %v", err)
	}

	cmd := exec.Command(
		dbusDaemonPath,
		"--config-file="+confPath,
		"--nofork",
		"--nopidfile",
		"--print-address",
	)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	type addrResult struct {
		line string
		err  error
	}
	addrCh := make(chan addrResult, 1)
	go func() {
		line, rErr := bufio.NewReader(stdoutPipe).ReadString('\n')
		addrCh <- addrResult{line: line, err: rErr}
	}()

	var busAddr string
	select {
	case res := <-addrCh:
		if res.err != nil {
			t.Fatalf("read dbus address: %v", res.err)
		}
		busAddr = strings.TrimSpace(res.line)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dbus-daemon --print-address")
	}

	const portalPath = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	startMockPortalOwner := func() (*dbus.Conn, *mockPortalHostRegistry, *mockPortalGlobalShortcuts) {
		t.Helper()
		conn, cErr := dbus.Connect(busAddr)
		if cErr != nil {
			t.Fatalf("dbus.Connect mock portal server: %v", cErr)
		}
		reg := &mockPortalHostRegistry{}
		gs := &mockPortalGlobalShortcuts{conn: conn, registry: reg}
		props := &mockPortalProperties{registry: reg, version: 1}
		if eErr := conn.Export(reg, portalPath, "org.freedesktop.host.portal.Registry"); eErr != nil {
			t.Fatalf("Export Registry: %v", eErr)
		}
		if eErr := conn.Export(gs, portalPath, "org.freedesktop.portal.GlobalShortcuts"); eErr != nil {
			t.Fatalf("Export GlobalShortcuts: %v", eErr)
		}
		if eErr := conn.Export(props, portalPath, "org.freedesktop.DBus.Properties"); eErr != nil {
			t.Fatalf("Export Properties: %v", eErr)
		}
		reply, rErr := conn.RequestName("org.freedesktop.portal.Desktop", dbus.NameFlagDoNotQueue)
		if rErr != nil || reply != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("RequestName org.freedesktop.portal.Desktop = (%v, %v)", reply, rErr)
		}
		return conn, reg, gs
	}

	adapter := linuxplat.NewAdapter(
		linuxplat.WithDBusSessionAddress(busAddr),
		linuxplat.WithDisableWaylandDataControl(true),
		linuxplat.WithPortalRetryBackoffs(25*time.Millisecond, 50*time.Millisecond),
		linuxplat.WithDataRoot(t.TempDir()),
	)
	defer adapter.Close()

	changedCh := make(chan struct{}, 8)
	adapter.SetOnPortalShortcutsChanged(func() {
		select {
		case changedCh <- struct{}{}:
		default:
		}
	})

	activatedCh := make(chan string, 8)
	// Phase 1: ClipGear starts BEFORE org.freedesktop.portal.Desktop is available (or lacking GlobalShortcuts).
	if syncErr := adapter.SyncPortalGlobalShortcuts([]platform.PortalShortcutSpec{
		{
			PortalID:         "toggle_popup",
			Description:      "Show/Hide Clipboard",
			PreferredTrigger: "Alt+Shift+V",
			Callback:         func() { activatedCh <- "toggle_popup" },
		},
		{
			PortalID:         "quick_phrases",
			Description:      "Show/Hide Quick Phrases",
			PreferredTrigger: "Alt+Shift+K",
			Callback:         func() { activatedCh <- "quick_phrases" },
		},
	}); syncErr == nil {
		t.Fatal("expected initial SyncPortalGlobalShortcuts to fail while portal is offline")
	}

	// Wait past initial backoff budget so recovery relies on NameOwnerChanged when portal finally starts.
	time.Sleep(150 * time.Millisecond)

	srvConn1, reg1, gs1 := startMockPortalOwner()
	t.Cleanup(func() { _ = srvConn1.Close() })

	select {
	case <-changedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ClipGear to bind shortcuts after delayed portal startup")
	}

	reg1.mu.Lock()
	gotAppID1 := reg1.registeredID
	orderOK1 := reg1.registerSeq > 0 && reg1.registerSeq < reg1.propGetSeq
	reg1.mu.Unlock()
	if gotAppID1 != "com.sunshow.clipgear" || !orderOK1 {
		t.Fatalf("phase 1 expected Registry.Register before Properties.Get, got appID=%q regSeq=%d propSeq=%d",
			gotAppID1, reg1.registerSeq, reg1.propGetSeq)
	}

	gs1.mu.Lock()
	sess1 := gs1.lastSession
	bound1 := len(gs1.boundEntries)
	gs1.mu.Unlock()
	if sess1 == "" || bound1 != 2 {
		t.Fatalf("phase 1 expected 2 bound shortcuts on active session, got sess=%q count=%d", sess1, bound1)
	}

	if emitErr := srvConn1.Emit(
		portalPath,
		"org.freedesktop.portal.GlobalShortcuts.Activated",
		sess1,
		"toggle_popup",
		uint64(1),
		map[string]dbus.Variant{},
	); emitErr != nil {
		t.Fatalf("phase 1 Emit Activated: %v", emitErr)
	}
	select {
	case got := <-activatedCh:
		if got != "toggle_popup" {
			t.Fatalf("phase 1 expected toggle_popup, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("phase 1 timed out waiting for toggle_popup activation")
	}

	// Phase 2: Simulate `systemctl --user restart xdg-desktop-portal.service` (old daemon exits WITHOUT Session.Closed,
	// new daemon starts with an empty in-memory host Registry).
	drainChanged:
	for {
		select {
		case <-changedCh:
		default:
			break drainChanged
		}
	}

	_ = srvConn1.Close()
	time.Sleep(30 * time.Millisecond)

	srvConn2, reg2, gs2 := startMockPortalOwner()
	t.Cleanup(func() { _ = srvConn2.Close() })

	select {
	case <-changedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ClipGear to re-register shortcuts after portal daemon restart")
	}

	reg2.mu.Lock()
	gotAppID2 := reg2.registeredID
	orderOK2 := reg2.registerSeq > 0 && reg2.registerSeq < reg2.propGetSeq
	reg2.mu.Unlock()
	if gotAppID2 != "com.sunshow.clipgear" || !orderOK2 {
		t.Fatalf("phase 2 expected fresh D-Bus connection calling Registry.Register before Properties.Get, got appID=%q regSeq=%d propSeq=%d",
			gotAppID2, reg2.registerSeq, reg2.propGetSeq)
	}

	gs2.mu.Lock()
	sess2 := gs2.lastSession
	bound2 := len(gs2.boundEntries)
	gs2.mu.Unlock()
	if sess2 == "" || bound2 != 2 {
		t.Fatalf("phase 2 expected 2 bound shortcuts on new session, got sess=%q count=%d", sess2, bound2)
	}

	if emitErr := srvConn2.Emit(
		portalPath,
		"org.freedesktop.portal.GlobalShortcuts.Activated",
		sess2,
		"quick_phrases",
		uint64(2),
		map[string]dbus.Variant{},
	); emitErr != nil {
		t.Fatalf("phase 2 Emit Activated: %v", emitErr)
	}
	select {
	case got := <-activatedCh:
		if got != "quick_phrases" {
			t.Fatalf("phase 2 expected quick_phrases, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("phase 2 timed out waiting for quick_phrases activation")
	}
}
