package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"clipgear/pkg/syncproto"
)

const (
	DefaultPingInterval = 30 * time.Second
	DefaultPingTimeout  = 10 * time.Second
	DefaultWriteTimeout = 5 * time.Second
	sendBufferSize      = 32
	maxInboundBytes     = 4096
)

// Option 配置 Hub 参数。
type Option func(*Hub)

// WithPingInterval 设置服务端 WebSocket Ping 保活周期（默认 30s）。
func WithPingInterval(d time.Duration) Option {
	return func(h *Hub) {
		if d > 0 {
			h.pingInterval = d
		}
	}
}

// WithPingTimeout 设置单次 Ping 等待 Pong 的超时时间（默认 10s）。
func WithPingTimeout(d time.Duration) Option {
	return func(h *Hub) {
		if d > 0 {
			h.pingTimeout = d
		}
	}
}

// WithWriteTimeout 设置向客户端写单帧的超时时间（默认 5s）。
func WithWriteTimeout(d time.Duration) Option {
	return func(h *Hub) {
		if d > 0 {
			h.writeTimeout = d
		}
	}
}

type clientConn struct {
	id             uint64
	userID         string
	deviceID       string
	conn           *websocket.Conn
	rawConn        net.Conn
	sendCh         chan []byte
	cancel         context.CancelFunc
	writeMu        sync.Mutex
	closed         atomic.Bool
	disconnectOnce sync.Once
}

type closingHandle struct {
	conn    *websocket.Conn
	rawConn net.Conn
}

type hijackRecorder struct {
	http.ResponseWriter
	rawConn net.Conn
}

func (r *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	rc := http.NewResponseController(r.ResponseWriter)
	nc, brw, err := rc.Hijack()
	if err == nil {
		r.rawConn = nc
	}
	return nc, brw, err
}

// Hub 按 userID 维护活跃 WebSocket 连接，提供轻量控制帧广播、30s Ping 保活与设备即时踢下线。
type Hub struct {
	pingInterval time.Duration
	pingTimeout  time.Duration
	writeTimeout time.Duration

	mu      sync.RWMutex
	closed  bool
	nextID  uint64
	users   map[string]map[uint64]*clientConn
	closing map[uint64]closingHandle
	wg      sync.WaitGroup
}

// NewHub 创建 WebSocket 广播中心。
func NewHub(opts ...Option) *Hub {
	h := &Hub{
		pingInterval: DefaultPingInterval,
		pingTimeout:  DefaultPingTimeout,
		writeTimeout: DefaultWriteTimeout,
		users:        make(map[string]map[uint64]*clientConn),
		closing:      make(map[uint64]closingHandle),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// ServeWS 完成 HTTP -> WebSocket 协议升级并阻塞托管该连接生命周期直至断开。
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request, userID, deviceID string) error {
	if userID == "" || deviceID == "" {
		return errors.New("userID and deviceID are required")
	}
	rec := &hijackRecorder{ResponseWriter: w}
	conn, err := websocket.Accept(rec, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return err
	}
	h.serveConnWithRaw(r.Context(), conn, rec.rawConn, userID, deviceID)
	return nil
}

// ServeConn 注册已升级的 WebSocket 连接，并发运行读循环、写循环与 30s Ping 保活，直至连接结束。
func (h *Hub) ServeConn(ctx context.Context, conn *websocket.Conn, userID, deviceID string) {
	h.serveConnWithRaw(ctx, conn, nil, userID, deviceID)
}

func (h *Hub) serveConnWithRaw(ctx context.Context, conn *websocket.Conn, rawConn net.Conn, userID, deviceID string) {
	conn.SetReadLimit(maxInboundBytes)
	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	c := &clientConn{
		userID:   userID,
		deviceID: deviceID,
		conn:     conn,
		rawConn:  rawConn,
		sendCh:   make(chan []byte, sendBufferSize),
		cancel:   cancel,
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = conn.CloseNow()
		return
	}
	h.nextID++
	c.id = h.nextID
	userMap, ok := h.users[userID]
	if !ok {
		userMap = make(map[uint64]*clientConn)
		h.users[userID] = userMap
	}
	userMap[c.id] = c
	h.wg.Add(1)
	h.mu.Unlock()

	defer func() {
		c.closed.Store(true)
		cancel()
		h.unregister(c)
		_ = conn.CloseNow()
		h.wg.Done()
	}()

	var loopWG sync.WaitGroup
	loopWG.Add(2)

	// Writer goroutine
	go func() {
		defer loopWG.Done()
		for {
			select {
			case <-connCtx.Done():
				return
			case payload := <-c.sendCh:
				if err := h.writePayload(connCtx, c, payload); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// 30s Ping keepalive goroutine
	go func() {
		defer loopWG.Done()
		ticker := time.NewTicker(h.pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				pingCtx, pingCancel := context.WithTimeout(connCtx, h.pingTimeout)
				err := conn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// Reader loop processes Pong & Close control frames until peer disconnects or connCtx cancels.
	for {
		if _, _, err := conn.Read(connCtx); err != nil {
			cancel()
			break
		}
	}

	loopWG.Wait()
}

func (h *Hub) writePayload(parentCtx context.Context, c *clientConn, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.closed.Load() {
		return errors.New("connection closed")
	}
	writeCtx, cancel := context.WithTimeout(parentCtx, h.writeTimeout)
	defer cancel()
	return c.conn.Write(writeCtx, websocket.MessageText, payload)
}

func (h *Hub) unregister(c *clientConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if userMap, ok := h.users[c.userID]; ok {
		delete(userMap, c.id)
		if len(userMap) == 0 {
			delete(h.users, c.userID)
		}
	}
}

// ActiveDeviceCount 返回指定用户当前在 Hub 中注册的活跃连接数。
func (h *Hub) ActiveDeviceCount(userID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.users[userID])
}

// BroadcastPoke 向同一用户名下的所有在线连接广播增量变更唤醒帧。
func (h *Hub) BroadcastPoke(userID string, latestSeq int64, fromDeviceID string) {
	payload, err := json.Marshal(syncproto.WSControlFrame{
		Type:         syncproto.WSFramePoke,
		LatestSeq:    latestSeq,
		FromDeviceID: fromDeviceID,
	})
	if err != nil {
		return
	}
	h.broadcastUser(userID, payload, "")
}

// BroadcastVaultReset 向该用户在线设备（可选排除发起重置的设备）广播保险库重置通知帧。
func (h *Hub) BroadcastVaultReset(userID string, vaultEpoch int, excludeDeviceID ...string) {
	excluded := ""
	if len(excludeDeviceID) > 0 {
		excluded = excludeDeviceID[0]
	}
	payload, err := json.Marshal(syncproto.WSControlFrame{
		Type:       syncproto.WSFrameVaultReset,
		VaultEpoch: vaultEpoch,
	})
	if err != nil {
		return
	}
	h.broadcastUser(userID, payload, excluded)
}

// BroadcastVaultRatchet 向该用户其他在线设备广播前向安全棘轮演进通知帧，驱动在线设备立即推进并擦除旧代数密钥。
func (h *Hub) BroadcastVaultRatchet(userID string, vaultEpoch, keyGen int, excludeDeviceID ...string) {
	excluded := ""
	if len(excludeDeviceID) > 0 {
		excluded = excludeDeviceID[0]
	}
	payload, err := json.Marshal(syncproto.WSControlFrame{
		Type:       syncproto.WSFrameVaultRatchet,
		VaultEpoch: vaultEpoch,
		KeyGen:     keyGen,
	})
	if err != nil {
		return
	}
	h.broadcastUser(userID, payload, excluded)
}

func (h *Hub) broadcastUser(userID string, payload []byte, excludeDeviceID string) {
	h.mu.RLock()
	userMap := h.users[userID]
	if len(userMap) == 0 {
		h.mu.RUnlock()
		return
	}
	targets := make([]*clientConn, 0, len(userMap))
	for _, c := range userMap {
		if excludeDeviceID != "" && c.deviceID == excludeDeviceID {
			continue
		}
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		if c.closed.Load() {
			continue
		}
		select {
		case c.sendCh <- payload:
		default:
			// Slow/stalled socket: close so client reconnects and reconciles via Pull cursor.
			c.cancel()
		}
	}
}

// DisconnectDevice 立即将目标设备从广播中心摘除，下发控制帧（如 device_revoked）并主动断开其连接。
func (h *Hub) DisconnectDevice(userID, deviceID, reason string) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	var targets []*clientConn
	if userMap, ok := h.users[userID]; ok {
		for id, c := range userMap {
			if c.deviceID == deviceID {
				targets = append(targets, c)
				delete(userMap, id)
				h.closing[id] = closingHandle{conn: c.conn, rawConn: c.rawConn}
				h.wg.Add(1)
			}
		}
		if len(userMap) == 0 {
			delete(h.users, userID)
		}
	}
	h.mu.Unlock()

	for _, c := range targets {
		h.terminateClient(c, reason)
	}
}

// DisconnectUser 立即断开指定用户名下所有设备的连接（如禁用账号时调用）。
func (h *Hub) DisconnectUser(userID, reason string) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	var targets []*clientConn
	if userMap, ok := h.users[userID]; ok {
		targets = make([]*clientConn, 0, len(userMap))
		for id, c := range userMap {
			targets = append(targets, c)
			h.closing[id] = closingHandle{conn: c.conn, rawConn: c.rawConn}
			h.wg.Add(1)
		}
		delete(h.users, userID)
	}
	h.mu.Unlock()

	for _, c := range targets {
		h.terminateClient(c, reason)
	}
}

func (h *Hub) terminateClient(c *clientConn, reason string) {
	dispatched := false
	c.disconnectOnce.Do(func() {
		dispatched = true
		c.writeMu.Lock()
		c.closed.Store(true)
		if reason != "" {
			if payload, err := json.Marshal(syncproto.WSControlFrame{Type: reason}); err == nil {
				writeCtx, cancel := context.WithTimeout(context.Background(), h.writeTimeout)
				_ = c.conn.Write(writeCtx, websocket.MessageText, payload)
				cancel()
			}
		}
		c.writeMu.Unlock()

		// Note: Do NOT call c.cancel() before writing the Close frame, otherwise ServeConn's
		// deferred conn.CloseNow() could race TCP RST ahead of the WebSocket Close handshake!
		go func() {
			defer func() {
				c.cancel()
				h.mu.Lock()
				delete(h.closing, c.id)
				h.mu.Unlock()
				h.wg.Done()
			}()
			_ = c.conn.Close(websocket.StatusPolicyViolation, truncateCloseReason(reason))
		}()
	})
	if !dispatched {
		h.mu.Lock()
		delete(h.closing, c.id)
		h.mu.Unlock()
		h.wg.Done()
	}
}

// Close 关闭所有连接并等待全部后台读写协程安全退出。
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		h.wg.Wait()
		return
	}
	h.closed = true
	var toAbort []closingHandle
	for _, userMap := range h.users {
		for _, c := range userMap {
			c.closed.Store(true)
			c.cancel()
			toAbort = append(toAbort, closingHandle{conn: c.conn, rawConn: c.rawConn})
		}
	}
	for _, ch := range h.closing {
		toAbort = append(toAbort, ch)
	}
	h.users = make(map[string]map[uint64]*clientConn)
	h.closing = make(map[uint64]closingHandle)
	h.mu.Unlock()

	for _, ch := range toAbort {
		if ch.rawConn != nil {
			_ = ch.rawConn.Close()
		}
		_ = ch.conn.CloseNow()
	}
	h.wg.Wait()
}

func truncateCloseReason(reason string) string {
	if len(reason) <= 120 {
		return reason
	}
	return reason[:120]
}
