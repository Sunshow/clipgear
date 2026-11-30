package hub_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"clipgear/internal/server/hub"
	"clipgear/pkg/syncproto"
)

func readFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) syncproto.WSControlFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("conn.Read failed: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("expected MessageText, got %v", typ)
	}
	var frame syncproto.WSControlFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("unmarshal WSControlFrame (%q): %v", string(data), err)
	}
	return frame
}

func assertNoFrame(t *testing.T, conn *websocket.Conn, wait time.Duration) {
	t.Helper()
	errCh := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_, _, err := conn.Read(ctx)
		errCh <- err
	}()

	select {
	case err := <-errCh:
		t.Fatalf("expected no frame within %v, but Read returned err=%v", wait, err)
	case <-time.After(wait):
		cancel()
		<-errCh
	}
}

func TestHub_BroadcastPoke_VaultReset_Keepalive_AndDisconnectDevice(t *testing.T) {
	h := hub.NewHub(hub.WithPingInterval(40 * time.Millisecond))
	defer h.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := r.URL.Query().Get("user_id")
		deviceID := r.URL.Query().Get("device_id")
		if err := h.ServeWS(w, r, userID, deviceID); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialDevice := func(userID, deviceID string) *websocket.Conn {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, wsBase+"?user_id="+userID+"&device_id="+deviceID, nil)
		if err != nil {
			t.Fatalf("dial %s/%s failed: %v", userID, deviceID, err)
		}
		return conn
	}

	connA := dialDevice("user1", "devA")
	defer func() { _ = connA.CloseNow() }()
	connB := dialDevice("user1", "devB")
	defer func() { _ = connB.CloseNow() }()
	connC := dialDevice("user2", "devC")
	defer func() { _ = connC.CloseNow() }()

	// Wait until all 3 connections are registered in the Hub.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.ActiveDeviceCount("user1") == 2 && h.ActiveDeviceCount("user2") == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if h.ActiveDeviceCount("user1") != 2 || h.ActiveDeviceCount("user2") != 1 {
		t.Fatalf("unexpected active counts: user1=%d user2=%d",
			h.ActiveDeviceCount("user1"), h.ActiveDeviceCount("user2"))
	}

	// BroadcastPoke(user1, 42, "devA") must be delivered ONLY to user1 (devA & devB), NOT user2 (devC).
	h.BroadcastPoke("user1", 42, "devA")

	frameA := readFrame(t, connA, 2*time.Second)
	if frameA.Type != syncproto.WSFramePoke || frameA.LatestSeq != 42 || frameA.FromDeviceID != "devA" {
		t.Fatalf("unexpected frameA: %+v", frameA)
	}
	frameB := readFrame(t, connB, 2*time.Second)
	if frameB.Type != syncproto.WSFramePoke || frameB.LatestSeq != 42 || frameB.FromDeviceID != "devA" {
		t.Fatalf("unexpected frameB: %+v", frameB)
	}

	// Verify user2 (connC) did NOT receive user1's poke (send a marker poke to user2 so we don't cancel connC!).
	h.BroadcastPoke("user2", 7, "devC")
	frameC := readFrame(t, connC, 2*time.Second)
	if frameC.Type != syncproto.WSFramePoke || frameC.LatestSeq != 7 || frameC.FromDeviceID != "devC" {
		t.Fatalf("connC received unexpected frame (cross-user leak?): %+v", frameC)
	}

	// BroadcastVaultReset to user1 excluding initiating devA -> devB receives vault_reset.
	h.BroadcastVaultReset("user1", 3, "devA")
	resetB := readFrame(t, connB, 2*time.Second)
	if resetB.Type != syncproto.WSFrameVaultReset || resetB.VaultEpoch != 3 {
		t.Fatalf("unexpected resetB: %+v", resetB)
	}

	// Allow at least two 40ms ping intervals to run while active readers process Pong frames.
	time.Sleep(95 * time.Millisecond)

	// DisconnectDevice(user1, "devB", "device_revoked") sends device_revoked frame and immediately disconnects devB,
	// while devA remains online.
	h.DisconnectDevice("user1", "devB", syncproto.WSFrameDeviceRevoked)

	revokedFrame := readFrame(t, connB, 2*time.Second)
	if revokedFrame.Type != syncproto.WSFrameDeviceRevoked {
		t.Fatalf("expected device_revoked frame on devB, got %+v", revokedFrame)
	}

	readCloseCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClose()
	if _, _, err := connB.Read(readCloseCtx); err == nil {
		t.Fatal("expected devB connection to be closed immediately after device_revoked frame")
	}

	// Verify devA is still online and receives subsequent broadcasts cleanly.
	if h.ActiveDeviceCount("user1") != 1 {
		t.Fatalf("expected 1 active connection left for user1 (devA), got %d", h.ActiveDeviceCount("user1"))
	}
	h.BroadcastPoke("user1", 99, "devOther")
	afterFrameA := readFrame(t, connA, 2*time.Second)
	if afterFrameA.Type != syncproto.WSFramePoke || afterFrameA.LatestSeq != 99 {
		t.Fatalf("expected devA to stay online and receive seq 99, got %+v", afterFrameA)
	}

	// Also verify connC still hasn't received anything extra.
	assertNoFrame(t, connC, 40*time.Millisecond)
}

func TestHub_DisconnectUserAndFastCloseWithoutUnreadHang(t *testing.T) {
	h := hub.NewHub()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = h.ServeWS(w, r, r.URL.Query().Get("u"), r.URL.Query().Get("d"))
	}))
	defer srv.Close()

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	c1, _, err := websocket.Dial(ctx, wsBase+"?u=u1&d=d1", nil)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer func() { _ = c1.CloseNow() }()

	c2, _, err := websocket.Dial(ctx, wsBase+"?u=u1&d=d2", nil)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer func() { _ = c2.CloseNow() }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && h.ActiveDeviceCount("u1") < 2 {
		time.Sleep(5 * time.Millisecond)
	}

	// Disconnect entire user without reading from c1/c2 first, then immediately Close() hub.
	// Hub.Close() must abort pending close handshakes and return well under 1 second.
	h.DisconnectUser("u1", syncproto.WSFrameDeviceRevoked)
	start := time.Now()
	h.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Hub.Close() took too long (%v) when client did not echo close", elapsed)
	}
}
