package sync_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/server/api"
	"clipgear/internal/server/auth"
	srvconfig "clipgear/internal/server/config"
	"clipgear/internal/server/hub"
	"clipgear/internal/server/repo"
	"clipgear/internal/server/s3store"
	"clipgear/internal/store"
	gosync "clipgear/internal/sync"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

type netGate struct {
	offline        atomic.Bool
	failNextS3Gets atomic.Int32
	mu             stdsync.Mutex
	conns          map[net.Conn]struct{}
}

func newNetGate() *netGate {
	return &netGate{
		conns: make(map[net.Conn]struct{}),
	}
}

type trackedConn struct {
	net.Conn
	gate *netGate
	once stdsync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.gate.mu.Lock()
		delete(c.gate.conns, c.Conn)
		c.gate.mu.Unlock()
	})
	return c.Conn.Close()
}

func (g *netGate) SetOffline(down bool) {
	g.offline.Store(down)
	if down {
		g.mu.Lock()
		active := make([]net.Conn, 0, len(g.conns))
		for c := range g.conns {
			active = append(active, c)
		}
		g.conns = make(map[net.Conn]struct{})
		g.mu.Unlock()

		for _, c := range active {
			_ = c.Close()
		}
	}
}

type gatedRoundTripper struct {
	base http.RoundTripper
	gate *netGate
}

func (rt *gatedRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/objects/") {
		for {
			rem := rt.gate.failNextS3Gets.Load()
			if rem <= 0 {
				break
			}
			if rt.gate.failNextS3Gets.CompareAndSwap(rem, rem-1) {
				return nil, errors.New("simulated transient s3 get failure")
			}
		}
	}
	return rt.base.RoundTrip(r)
}

func (g *netGate) newHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if g.offline.Load() {
				return nil, errors.New("simulated network unreachable")
			}
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if g.offline.Load() {
				_ = conn.Close()
				return nil, errors.New("simulated network unreachable")
			}
			g.mu.Lock()
			g.conns[conn] = struct{}{}
			g.mu.Unlock()
			return &trackedConn{Conn: conn, gate: g}, nil
		},
	}
	return &http.Client{Transport: &gatedRoundTripper{base: tr, gate: g}}
}

type statusRecorderWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (w *statusRecorderWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorderWriter) Write(p []byte) (int, error) {
	_, _ = w.buf.Write(p)
	return w.ResponseWriter.Write(p)
}

type apiTrafficStats struct {
	mu                     stdsync.Mutex
	pushReqsByDevice       map[string]int
	pullReqsByDevice       map[string]int
	entityPushesByDevice   map[string]map[string]int
	selfEchoPulledByDevice map[string]int
	missingBlobErrors      int
	quotaExceededErrors    int
	refreshReqs            int
	presignDownloadReqs    int
}

func newAPITrafficStats() *apiTrafficStats {
	return &apiTrafficStats{
		pushReqsByDevice:       make(map[string]int),
		pullReqsByDevice:       make(map[string]int),
		entityPushesByDevice:   make(map[string]map[string]int),
		selfEchoPulledByDevice: make(map[string]int),
	}
}

func (s *apiTrafficStats) PushRequests(deviceID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pushReqsByDevice[deviceID]
}

func (s *apiTrafficStats) PullRequests(deviceID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pullReqsByDevice[deviceID]
}

func (s *apiTrafficStats) EntityPushCount(deviceID, entityID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entityPushesByDevice[deviceID][entityID]
}

func (s *apiTrafficStats) SelfEchoEntities(deviceID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selfEchoPulledByDevice[deviceID]
}

func (s *apiTrafficStats) MissingBlob400Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.missingBlobErrors
}

func (s *apiTrafficStats) Quota413Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.quotaExceededErrors
}

func (s *apiTrafficStats) RefreshRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshReqs
}

func (s *apiTrafficStats) PresignDownloadRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.presignDownloadReqs
}

type syncTestServer struct {
	repo    *repo.MemoryRepo
	s3      *s3store.MemoryObjectStore
	authMgr *auth.Manager
	wsHub   *hub.Hub
	apiSrv  *api.Server
	httpSrv *httptest.Server
	stats   *apiTrafficStats
}

func newSyncTestServer(t *testing.T) *syncTestServer {
	t.Helper()

	memRepo := repo.NewMemoryRepo()
	memS3 := s3store.NewMemoryObjectStore()
	hasher := auth.NewPasswordHasher(auth.WithArgon2Params(auth.Argon2Params{
		Time:     1,
		MemoryKB: 8 * 1024,
		Threads:  1,
		KeyLen:   32,
		SaltLen:  16,
	}))
	authMgr, err := auth.NewManager([]byte("0123456789abcdef0123456789abcdef-e2e-jwt-key"), auth.WithPasswordHasher(hasher))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	wsHub := hub.NewHub(
		hub.WithPingInterval(10*time.Second),
		hub.WithPingTimeout(3*time.Second),
		hub.WithWriteTimeout(3*time.Second),
	)
	srvCfg := &srvconfig.ServeConfig{
		RegistrationMode:       srvconfig.RegistrationModeOpen,
		DefaultUserQuotaMB:     64,
		DefaultUserQuotaBytes:  64 * 1024 * 1024,
		MaxSingleBlobMB:        16,
		MaxSingleBlobBytes:     16 * 1024 * 1024,
		TombstoneRetentionDays: 60,
	}
	apiSrv := api.NewServer(srvCfg, memRepo, memS3, authMgr, wsHub)
	stats := newAPITrafficStats()

	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/sync/ws" {
			apiSrv.ServeHTTP(w, r)
			return
		}

		var deviceID string
		if rawAuth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(rawAuth), "bearer ") {
			tok := strings.TrimSpace(rawAuth[7:])
			if claims, verifyErr := authMgr.VerifyAccessToken(tok); verifyErr == nil {
				deviceID = claims.DeviceID
			}
		}

		var pushReq syncproto.PushRequest
		isPush := r.Method == http.MethodPost && r.URL.Path == "/api/v1/sync/push"
		if isPush && r.Body != nil {
			bodyBytes, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			_ = json.Unmarshal(bodyBytes, &pushReq)
		}

		rec := &statusRecorderWriter{ResponseWriter: w, status: http.StatusOK}
		apiSrv.ServeHTTP(rec, r)

		stats.mu.Lock()
		defer stats.mu.Unlock()

		if rec.status == http.StatusRequestEntityTooLarge {
			stats.quotaExceededErrors++
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/refresh" && rec.status == http.StatusOK {
			stats.refreshReqs++
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/blobs/presign-download" {
			stats.presignDownloadReqs++
		}
		if isPush {
			if deviceID != "" {
				stats.pushReqsByDevice[deviceID]++
			}
			if rec.status == http.StatusOK && deviceID != "" {
				if stats.entityPushesByDevice[deviceID] == nil {
					stats.entityPushesByDevice[deviceID] = make(map[string]int)
				}
				for _, it := range pushReq.Items {
					stats.entityPushesByDevice[deviceID][it.EntityID]++
				}
			}
			if rec.status == http.StatusBadRequest {
				var errResp syncproto.ErrorResponse
				if json.Unmarshal(rec.buf.Bytes(), &errResp) == nil && errResp.Code == syncproto.ErrCodeMissingBlob {
					stats.missingBlobErrors++
				}
			}
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/sync/changes" && deviceID != "" {
			stats.pullReqsByDevice[deviceID]++
			if rec.status == http.StatusOK && r.URL.Query().Get("after_seq") != "" && r.URL.Query().Get("after_seq") != "0" {
				var pullResp syncproto.PullResponse
				if json.Unmarshal(rec.buf.Bytes(), &pullResp) == nil {
					for _, ent := range pullResp.Items {
						if ent.OriginDeviceID == deviceID {
							stats.selfEchoPulledByDevice[deviceID]++
						}
					}
				}
			}
		}
	})

	httpSrv := httptest.NewServer(wrapped)
	t.Cleanup(func() {
		wsHub.Close()
		httpSrv.Close()
		_ = apiSrv.Close()
		memS3.Close()
		_ = memRepo.Close()
	})

	return &syncTestServer{
		repo:    memRepo,
		s3:      memS3,
		authMgr: authMgr,
		wsHub:   wsHub,
		apiSrv:  apiSrv,
		httpSrv: httpSrv,
		stats:   stats,
	}
}

type countingClipboard struct {
	*platform.MockPlatform
	mu     stdsync.Mutex
	writes []platform.WrittenClipboard
}

func newCountingClipboard(base *platform.MockPlatform) *countingClipboard {
	return &countingClipboard{MockPlatform: base}
}

func (c *countingClipboard) WriteFormats(formats []platform.FormatData, fileURLs []string, markSelfWrite bool) error {
	if err := c.MockPlatform.WriteFormats(formats, fileURLs, markSelfWrite); err != nil {
		return err
	}
	cloned := make([]platform.FormatData, len(formats))
	for i, f := range formats {
		cp := make([]byte, len(f.Bytes))
		copy(cp, f.Bytes)
		cloned[i] = platform.FormatData{UTI: f.UTI, Bytes: cp}
	}
	c.mu.Lock()
	c.writes = append(c.writes, platform.WrittenClipboard{
		Formats:       cloned,
		FileURLs:      append([]string(nil), fileURLs...),
		MarkSelfWrite: markSelfWrite,
	})
	c.mu.Unlock()
	return nil
}

func (c *countingClipboard) WriteCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.writes)
}

func (c *countingClipboard) LastWritten() (platform.WrittenClipboard, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.writes) == 0 {
		return platform.WrittenClipboard{}, false
	}
	return c.writes[len(c.writes)-1], true
}

type clientEventBus struct {
	mu     stdsync.RWMutex
	ctrl   gosync.Controller
	events []string
}

func (b *clientEventBus) SetController(ctrl gosync.Controller) {
	b.mu.Lock()
	b.ctrl = ctrl
	b.mu.Unlock()
}

func (b *clientEventBus) Emit(eventName string, payload any) {
	b.mu.Lock()
	b.events = append(b.events, eventName)
	ctrl := b.ctrl
	b.mu.Unlock()

	if (eventName == "clip:changed" || eventName == "phrases:changed") && ctrl != nil {
		if m, ok := payload.(map[string]any); ok {
			reason, _ := m["reason"].(string)
			if reason == "synced" || reason == "remote_thumb_ready" || reason == "remote_blob_ready" {
				return
			}
		}
		ctrl.NotifyLocalChange()
	}
}

type desktopTestClient struct {
	name      string
	rootDir   string
	deviceID  string
	cfgMgr    *config.FileManager
	store     *store.SQLiteStore
	blobs     *blob.FSManager
	mockPlat  *platform.MockPlatform
	clipboard *countingClipboard
	bus       *clientEventBus
	hist      *history.DefaultService
	gate      *netGate
	engine    *gosync.Engine
	ctx       context.Context
	cancel    context.CancelFunc
}

func newDesktopTestClient(t *testing.T, name, deviceID string, extraOpts ...gosync.EngineOption) *desktopTestClient {
	t.Helper()
	return setupDesktopTestClient(t, name, deviceID, true, extraOpts...)
}

func setupDesktopTestClient(t *testing.T, name, deviceID string, start bool, extraOpts ...gosync.EngineOption) *desktopTestClient {
	t.Helper()

	rootDir := filepath.Join(t.TempDir(), name)
	cfgMgr, err := config.NewFileManager(filepath.Join(rootDir, "config.json"))
	if err != nil {
		t.Fatalf("[%s] NewFileManager: %v", name, err)
	}
	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.DeviceID = deviceID
		c.DeviceName = "Device-" + name
		return nil
	}); err != nil {
		t.Fatalf("[%s] set deviceId: %v", name, err)
	}

	blobMgr, err := blob.NewFSManager(
		filepath.Join(rootDir, "blobs"),
		filepath.Join(rootDir, "thumbs"),
		filepath.Join(rootDir, "icons"),
	)
	if err != nil {
		t.Fatalf("[%s] NewFSManager: %v", name, err)
	}

	st, err := store.OpenSQLiteStore(filepath.Join(rootDir, "clipgear.db"))
	if err != nil {
		t.Fatalf("[%s] OpenSQLiteStore: %v", name, err)
	}

	mockPlat := platform.NewMockPlatform()
	clip := newCountingClipboard(mockPlat)
	bus := &clientEventBus{}
	histSvc := history.NewService(cfgMgr, st, blobMgr, clip, mockPlat, mockPlat, bus)

	gate := newNetGate()
	engineOpts := []gosync.EngineOption{
		gosync.WithKDFParams(crypto.FastTestKDFParams),
		gosync.WithHTTPClient(gate.newHTTPClient()),
		gosync.WithDebounce(60*time.Millisecond, 250*time.Millisecond),
		gosync.WithBackoff(80*time.Millisecond, 400*time.Millisecond),
	}
	engineOpts = append(engineOpts, extraOpts...)
	engine := gosync.NewEngine(
		cfgMgr,
		st,
		blobMgr,
		mockPlat,
		clip,
		bus,
		engineOpts...,
	)
	blobMgr.SetRemoteProvider(engine)
	bus.SetController(engine)

	ctx, cancel := context.WithCancel(context.Background())
	if start {
		histSvc.StartBackgroundWorkers(ctx)
		engine.Start(ctx)
	}

	c := &desktopTestClient{
		name:      name,
		rootDir:   rootDir,
		deviceID:  deviceID,
		cfgMgr:    cfgMgr,
		store:     st,
		blobs:     blobMgr,
		mockPlat:  mockPlat,
		clipboard: clip,
		bus:       bus,
		hist:      histSvc,
		gate:      gate,
		engine:    engine,
		ctx:       ctx,
		cancel:    cancel,
	}

	t.Cleanup(func() {
		cancel()
		engine.Wait()
		histSvc.Wait()
		_ = st.Close()
	})
	return c
}

func makeDeterministicPNG(t *testing.T, width, height int, seed byte) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: byte((x*17 + int(seed)) & 0xff),
				G: byte((y*31 + int(seed)*3) & 0xff),
				B: byte(((x ^ y) + int(seed)*7) & 0xff),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
}

func extractBlobHashFromMeta(rawMeta string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(rawMeta), &m); err != nil {
		return ""
	}
	h, _ := m["blobHash"].(string)
	return h
}

func isThumbReadyInMeta(rawMeta string) bool {
	var m map[string]any
	if err := json.Unmarshal([]byte(rawMeta), &m); err != nil {
		return false
	}
	ready, _ := m["thumbReady"].(bool)
	return ready
}

func TestSyncE2E_DualPasswordVault_AllFormats_LazyLargeBlob_AndZeroWasteCounters(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "A", "dev-a")
	clientB := newDesktopTestClient(t, "B", "dev-b")
	ctx := context.Background()

	// 1. A 注册并初始化保险库 -> B 登录并输入正确同步主密码解锁（验证错误密码先被拒绝）
	regStatus, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "alice",
		Password:   "login-pass-alice-123",
		DeviceName: "Alice MacBook",
	})
	if err != nil {
		t.Fatalf("clientA Register: %v", err)
	}
	if regStatus.State != model.SyncStateVaultLocked || regStatus.VaultInitialized {
		t.Fatalf("expected uninitialized vault_locked after Register, got %+v", regStatus)
	}

	initStatus, err := clientA.engine.InitVault(ctx, "sync-master-secret-999")
	if err != nil {
		t.Fatalf("clientA InitVault: %v", err)
	}
	if !initStatus.VaultInitialized || initStatus.VaultEpoch != 1 {
		t.Fatalf("unexpected InitVault status: %+v", initStatus)
	}

	loginStatusB, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "alice",
		Password:   "login-pass-alice-123",
		DeviceName: "Alice Studio",
	})
	if err != nil {
		t.Fatalf("clientB Login: %v", err)
	}
	if loginStatusB.State != model.SyncStateVaultLocked || !loginStatusB.VaultInitialized {
		t.Fatalf("expected initialized vault_locked on B after Login, got %+v", loginStatusB)
	}

	if _, err := clientB.engine.UnlockVault(ctx, "wrong-sync-passphrase"); err == nil {
		t.Fatalf("expected UnlockVault with wrong passphrase to fail")
	}

	unlockStatusB, err := clientB.engine.UnlockVault(ctx, "sync-master-secret-999")
	if err != nil {
		t.Fatalf("clientB UnlockVault: %v", err)
	}
	if unlockStatusB.VaultEpoch != 1 {
		t.Fatalf("expected VaultEpoch=1 on B, got %+v", unlockStatusB)
	}

	// 等待双端 WebSocket 连接就绪并完成初始同步
	waitForCondition(t, 5*time.Second, "both devices connected to WS hub and idle", func() bool {
		stA, _ := clientA.engine.GetStatus(ctx)
		stB, _ := clientB.engine.GetStatus(ctx)
		return srv.wsHub.ActiveDeviceCount(regStatus.UserID) == 2 &&
			stA != nil && stA.State == model.SyncStateIdle &&
			stB != nil && stB.State == model.SyncStateIdle
	})

	pullReqsABefore := srv.stats.PullRequests("dev-a")

	// 2. A 复制纯文本、>20KB 富文本、链接、颜色、图片并创建收藏夹关联
	sourceApp := platform.AppInfo{BundleID: "com.apple.Notes", Name: "Notes"}

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "hello zero-knowledge sync",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest plain text: %v", err)
	}

	largeRTF := "{\\rtf1\\ansi " + strings.Repeat("RichTextSegment-ClipGear-E2EE-", 900) + "}" // > 25KB (> 20KB)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "Rich text summary body",
		ExtraFormats: []platform.FormatData{
			{UTI: "public.rtf", Bytes: []byte(largeRTF)},
		},
		SourceApp: sourceApp,
	}); err != nil {
		t.Fatalf("ingest >20KB richtext: %v", err)
	}

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeLink,
		PlainText:   "https://example.com/clipgear/spec",
		PreviewMeta: map[string]any{"host": "example.com", "scheme": "https"},
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest link: %v", err)
	}

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeColor,
		PlainText:   "#3B82F6",
		PreviewMeta: map[string]any{"hex": "#3B82F6"},
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest color: %v", err)
	}

	png1 := makeDeterministicPNG(t, 320, 240, 11)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: png1,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("ingest image 1: %v", err)
	}

	colA, err := clientA.hist.CreateCollection(ctx, "工作素材")
	if err != nil {
		t.Fatalf("CreateCollection on A: %v", err)
	}

	listA, err := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 20, IncludeTotal: true})
	if err != nil || len(listA.Items) != 5 {
		t.Fatalf("expected 5 items on A, got len=%d err=%v", len(listA.Items), err)
	}
	var img1ID, img1BlobHash, textItemID, rtfItemID string
	for _, it := range listA.Items {
		switch it.PrimaryType {
		case model.TypeImage:
			img1ID = it.ID
			img1BlobHash = extractBlobHashFromMeta(it.PreviewMeta)
		case model.TypeText:
			textItemID = it.ID
		case model.TypeRichText:
			rtfItemID = it.ID
		}
	}
	if img1ID == "" || img1BlobHash == "" || textItemID == "" || rtfItemID == "" {
		t.Fatalf("missing expected items on A: img=%s hash=%s text=%s rtf=%s", img1ID, img1BlobHash, textItemID, rtfItemID)
	}
	if err := clientA.hist.SetItemCollections(ctx, img1ID, []string{colA.ID}); err != nil {
		t.Fatalf("SetItemCollections on A: %v", err)
	}

	// B 通过 WebSocket poke 自动拉齐全部 5 条记录、收藏夹关联与图片缩略图
	waitForCondition(t, 6*time.Second, "B receives all 5 items, collection link, and thumbnail via WS poke", func() bool {
		listB, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 20, IncludeTotal: true})
		if err != nil || len(listB.Items) != 5 {
			return false
		}
		colsB, err := clientB.hist.ListCollections(ctx)
		if err != nil || len(colsB) != 1 || colsB[0].ItemCount != 1 {
			return false
		}
		for _, it := range listB.Items {
			if it.ID == img1ID {
				if !isThumbReadyInMeta(it.PreviewMeta) {
					return false
				}
				st, statErr := os.Stat(clientB.blobs.ThumbPath(img1BlobHash))
				return statErr == nil && st.Size() > 0
			}
		}
		return false
	})

	// 验证 >20KB 富文本在 B 上也可完整读取还原
	_, rtfFormatsB, err := clientB.store.GetItemByID(ctx, rtfItemID)
	if err != nil {
		t.Fatalf("GetItemByID rtf on B: %v", err)
	}
	foundRTF := false
	for _, f := range rtfFormatsB {
		if f.UTIType == "public.rtf" {
			gotRTF, readErr := clientB.blobs.GetBytesContext(ctx, f.BlobHash)
			if readErr != nil {
				t.Fatalf("GetBytesContext rtf on B: %v", readErr)
			}
			if string(gotRTF) != largeRTF {
				t.Fatalf("rtf content mismatch on B: got len=%d want len=%d", len(gotRTF), len(largeRTF))
			}
			foundRTF = true
		}
	}
	if !foundRTF {
		t.Fatalf("public.rtf format missing on B")
	}

	// 硬性零回显断言：A 收到自身 poke 原地丢弃（0 次多余 Pull HTTP 请求，0 条自推回显下载实体）
	time.Sleep(150 * time.Millisecond)
	if got := srv.stats.SelfEchoEntities("dev-a"); got != 0 {
		t.Fatalf("expected 0 self-echo downloaded entities for A, got %d", got)
	}
	if pullDelta := srv.stats.PullRequests("dev-a") - pullReqsABefore; pullDelta != 0 {
		t.Fatalf("expected 0 Pull HTTP requests triggered by self-poke on A, got %d", pullDelta)
	}

	// 3. A 断网模拟下对同一记录连续编辑 5 次、置顶切换 2 次，恢复后断言该 entityId 仅推送 1 次
	waitForCondition(t, 3*time.Second, "A outbox drained before offline test", func() bool {
		cnt, _ := clientA.store.CountOutbox(ctx)
		return cnt == 0
	})
	pushesBeforeOfflineEdit := srv.stats.EntityPushCount("dev-a", textItemID)
	clientA.gate.SetOffline(true)

	currID := textItemID
	for i := 1; i <= 5; i++ {
		detail, editErr := clientA.hist.UpdateItemText(ctx, currID, fmt.Sprintf("edited-offline-version-%d", i))
		if editErr != nil {
			t.Fatalf("UpdateItemText #%d: %v", i, editErr)
		}
		currID = detail.ID
	}
	if err := clientA.hist.SetPinned(ctx, currID, true); err != nil {
		t.Fatalf("SetPinned true: %v", err)
	}
	if err := clientA.hist.SetPinned(ctx, currID, false); err != nil {
		t.Fatalf("SetPinned false: %v", err)
	}

	// 等待一次离线失败使引擎可进入离线退避，然后恢复网络
	time.Sleep(180 * time.Millisecond)
	clientA.gate.SetOffline(false)
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("clientA TriggerSyncNow after reconnect: %v", err)
	}

	entityPushDelta := srv.stats.EntityPushCount("dev-a", currID) - pushesBeforeOfflineEdit
	if entityPushDelta != 1 {
		t.Fatalf("expected coalesced entity %s to be pushed strictly 1 time, got %d", currID, entityPushDelta)
	}
	waitForCondition(t, 5*time.Second, "B receives coalesced offline edit", func() bool {
		d, err := clientB.hist.GetItemDetail(ctx, currID)
		return err == nil && d.PlainText == "edited-offline-version-5" && !d.IsPinned
	})

	// 4. B 再次复制与 A 完全相同的 PNG 图片，断言底层 s3Store.PutRequests() 增量为 0
	waitForCondition(t, 3*time.Second, "B idle before duplicate PNG copy", func() bool {
		cnt, _ := clientB.store.CountOutbox(ctx)
		return cnt == 0
	})
	// 即使清除 B 本地 synced_blobs 强制走服务端 presign-upload 秒传校验，s3Store.PutRequests 增量仍必须严格为 0！
	krProbe, _ := clientB.store.GetSyncBinding(ctx)
	_ = krProbe
	s3PutsBefore := srv.s3.PutRequests()
	if err := clientB.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: png1,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("clientB ingest identical png1: %v", err)
	}
	if _, err := clientB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("clientB TriggerSyncNow after identical png: %v", err)
	}
	// 同时再验证一次清除本地 synced_blobs 后命中服务端 exists:true 秒传零 S3 PUT
	if err := clientB.store.ResetForNewVaultEpoch(ctx, 1, time.Now().UnixMilli()); err != nil {
		t.Fatalf("re-queue B items to verify server exists:true dedup: %v", err)
	}
	if _, err := clientB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("clientB TriggerSyncNow exists:true check: %v", err)
	}
	if putDelta := srv.s3.PutRequests() - s3PutsBefore; putDelta != 0 {
		t.Fatalf("expected 0 S3 PUT requests for duplicate PNG (exists:true instant dedup), got %d", putDelta)
	}

	// 5. 设置 AutoPrefetchMaxMB = 0，A 复制新图同步至 B，并发 5 协程按需拉取（首协程 5ms 取消 ctx）
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = 0
		return nil
	}); err != nil {
		t.Fatalf("disable prefetch on B: %v", err)
	}
	clientB.engine.OnConfigChanged()

	pngLazy := makeDeterministicPNG(t, 400, 300, 77)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngLazy,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("clientA ingest lazy png: %v", err)
	}
	// 找出新图 imgLazyHash
	listA2, err := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if err != nil {
		t.Fatalf("list images on A: %v", err)
	}
	var lazyItemID, lazyBlobHash string
	for _, it := range listA2.Items {
		h := extractBlobHashFromMeta(it.PreviewMeta)
		if h != "" && h != img1BlobHash {
			lazyItemID = it.ID
			lazyBlobHash = h
			break
		}
	}
	if lazyBlobHash == "" {
		t.Fatalf("failed to find lazy image hash on A")
	}
	expectedLazyRaw, err := clientA.blobs.GetBytes(lazyBlobHash)
	if err != nil {
		t.Fatalf("read lazy raw bytes on A: %v", err)
	}

	waitForCondition(t, 5*time.Second, "B receives lazy image metadata & thumb without prefetching raw blob", func() bool {
		_, _, err := clientB.store.GetItemByID(ctx, lazyItemID)
		if err != nil {
			return false
		}
		st, statErr := os.Stat(clientB.blobs.ThumbPath(lazyBlobHash))
		return statErr == nil && st.Size() > 0
	})
	if _, statErr := os.Stat(clientB.blobs.BlobPath(lazyBlobHash)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected raw lazy image blob NOT to be prefetched on B when AutoPrefetchMaxMB=0, statErr=%v", statErr)
	}

	srv.s3.SetGetDelay(45 * time.Millisecond)
	getsBeforeLazy := srv.s3.GetRequests()

	const callers = 5
	type fetchOutcome struct {
		data []byte
		err  error
	}
	outcomes := make([]fetchOutcome, callers)
	var wg stdsync.WaitGroup
	wg.Add(callers)

	ctx0, cancel0 := context.WithCancel(ctx)
	go func() {
		defer wg.Done()
		b, fErr := clientB.blobs.GetBytesContext(ctx0, lazyBlobHash)
		outcomes[0] = fetchOutcome{data: b, err: fErr}
	}()
	time.Sleep(2 * time.Millisecond)
	for i := 1; i < callers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			cCtx, cCancel := context.WithTimeout(ctx, 5*time.Second)
			defer cCancel()
			b, fErr := clientB.blobs.GetBytesContext(cCtx, lazyBlobHash)
			outcomes[idx] = fetchOutcome{data: b, err: fErr}
		}()
	}
	time.Sleep(5 * time.Millisecond)
	cancel0()
	wg.Wait()
	srv.s3.SetGetDelay(0)

	if !errors.Is(outcomes[0].err, context.Canceled) {
		t.Fatalf("expected caller 0 to return context.Canceled, got %v", outcomes[0].err)
	}
	for i := 1; i < callers; i++ {
		if outcomes[i].err != nil {
			t.Fatalf("caller %d failed unexpectedly due to cancellation contagion: %v", i, outcomes[i].err)
		}
		if !bytes.Equal(outcomes[i].data, expectedLazyRaw) {
			t.Fatalf("caller %d returned mismatched image bytes (got %d, want %d)", i, len(outcomes[i].data), len(expectedLazyRaw))
		}
	}
	if getDelta := srv.s3.GetRequests() - getsBeforeLazy; getDelta != 1 {
		t.Fatalf("expected strictly 1 S3 GET request for concurrent singleflight fetch, got %d", getDelta)
	}

	// 6. A 与 B 离线同时复制 "offline-identical-text" 后同时上线完成同步，断言双端最终均存活同一个 min(idA, idB) 记录而非互删
	clientA.gate.SetOffline(true)
	clientB.gate.SetOffline(true)

	const dupOfflineText = "offline-identical-text"
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   dupOfflineText,
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("offline ingest on A: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := clientB.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   dupOfflineText,
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("offline ingest on B: %v", err)
	}

	findItemBySnippet := func(c *desktopTestClient, text string) []string {
		res, err := c.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: text, Limit: 20})
		if err != nil {
			return nil
		}
		var ids []string
		for _, it := range res.Items {
			if it.Snippet == text {
				ids = append(ids, it.ID)
			}
		}
		return ids
	}

	idsA := findItemBySnippet(clientA, dupOfflineText)
	idsB := findItemBySnippet(clientB, dupOfflineText)
	if len(idsA) != 1 || len(idsB) != 1 || idsA[0] == idsB[0] {
		t.Fatalf("expected distinct local UUIDs before online merge, got A=%v B=%v", idsA, idsB)
	}
	expectedWinnerID := min(idsA[0], idsB[0])

	clientA.gate.SetOffline(false)
	clientB.gate.SetOffline(false)

	var syncWG stdsync.WaitGroup
	syncWG.Add(2)
	go func() {
		defer syncWG.Done()
		_, _ = clientA.engine.TriggerSyncNow(ctx)
	}()
	go func() {
		defer syncWG.Done()
		_, _ = clientB.engine.TriggerSyncNow(ctx)
	}()
	syncWG.Wait()

	// 仅依赖 WS 重连与 poke 自动串联 Pull -> 对称碰撞墓碑入队 -> 自动当轮 Push -> 对端 WS poke 自动收敛（不在 waitForCondition 中轮询 TriggerSyncNow！）
	waitForCondition(t, 6*time.Second, "both A and B automatically converge on surviving min(idA, idB) and drain outbox via WS poke", func() bool {
		remA := findItemBySnippet(clientA, dupOfflineText)
		remB := findItemBySnippet(clientB, dupOfflineText)
		outA, _ := clientA.store.CountOutbox(ctx)
		outB, _ := clientB.store.CountOutbox(ctx)
		return len(remA) == 1 && len(remB) == 1 &&
			remA[0] == expectedWinnerID && remB[0] == expectedWinnerID &&
			outA == 0 && outB == 0
	})

	// 7. 模拟服务端清理未引用 sync_blobs 后客户端重推遇到 400 ERR_MISSING_BLOB，验证自动清除本地 synced_blobs 补传自愈成功
	healText := "{\\rtf1\\ansi " + strings.Repeat("SelfHealMissingBlobPayload-", 800) + "}" // > 20KB 外部 Blob
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "self-heal-missing-blob-doc",
		ExtraFormats: []platform.FormatData{
			{UTI: "public.rtf", Bytes: []byte(healText)},
		},
		SourceApp: sourceApp,
	}); err != nil {
		t.Fatalf("ingest heal doc on A: %v", err)
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("sync heal doc on A: %v", err)
	}
	healIDs := findItemBySnippet(clientA, "self-heal-missing-blob-doc")
	if len(healIDs) != 1 {
		t.Fatalf("expected heal doc on A, got %v", healIDs)
	}
	if err := clientA.hist.DeleteItem(ctx, healIDs[0]); err != nil {
		t.Fatalf("delete heal doc on A: %v", err)
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("push heal doc tombstone: %v", err)
	}

	// 服务端执行超 24h 孤儿 Blob 垃圾回收，物理移除未被任何存活实体引用的该 RTF 加密对象（此时 A 的 synced_blobs 仍缓存有它）
	gcRes, err := srv.repo.RunGarbageCollection(ctx, repo.GCParams{
		NowMs:                 time.Now().Add(48 * time.Hour).UnixMilli(),
		OrphanBlobGracePeriod: time.Hour,
	})
	if err != nil {
		t.Fatalf("RunGarbageCollection: %v", err)
	}
	if gcRes.OrphanBlobCount == 0 {
		t.Fatalf("expected server GC to reclaim orphan blob, got %+v", gcRes)
	}
	_ = srv.s3.RemoveObjects(ctx, gcRes.DeletedS3Keys)

	missingBefore := srv.stats.MissingBlob400Count()
	// A 重新复制同一份 >20KB 富文本：首次 Push 命中 400 ERR_MISSING_BLOB，客户端自动清除 synced_blobs 补传并重推成功
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "self-heal-missing-blob-doc",
		ExtraFormats: []platform.FormatData{
			{UTI: "public.rtf", Bytes: []byte(healText)},
		},
		SourceApp: sourceApp,
	}); err != nil {
		t.Fatalf("re-ingest heal doc on A: %v", err)
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow self-heal on A failed: %v", err)
	}
	if srv.stats.MissingBlob400Count() <= missingBefore {
		t.Fatalf("expected 400 ERR_MISSING_BLOB to be encountered and self-healed")
	}

	waitForCondition(t, 5*time.Second, "B pulls self-healed item and downloads re-uploaded blob", func() bool {
		ids := findItemBySnippet(clientB, "self-heal-missing-blob-doc")
		if len(ids) != 1 {
			return false
		}
		_, fmts, err := clientB.store.GetItemByID(ctx, ids[0])
		if err != nil {
			return false
		}
		for _, f := range fmts {
			if f.UTIType == "public.rtf" {
				raw, rErr := clientB.blobs.GetBytesContext(ctx, f.BlobHash)
				return rErr == nil && string(raw) == healText
			}
		}
		return false
	})
}

func TestSyncE2E_QuotaCircuitBreaker_DeviceRevoke_VaultReset_AccountSwitch_AndAutoRelay(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "A", "dev-a")
	clientB := newDesktopTestClient(t, "B", "dev-b")
	ctx := context.Background()
	sourceApp := platform.AppInfo{BundleID: "com.apple.Terminal", Name: "Terminal"}

	regA, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "alice",
		Password:   "alice-login-pw-123",
		DeviceName: "Alice Primary",
	})
	if err != nil {
		t.Fatalf("Register alice on A: %v", err)
	}
	if _, err := clientA.engine.InitVault(ctx, "vault-pass-v1"); err != nil {
		t.Fatalf("InitVault on A: %v", err)
	}

	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "alice",
		Password:   "alice-login-pw-123",
		DeviceName: "Alice Secondary",
	}); err != nil {
		t.Fatalf("Login alice on B: %v", err)
	}
	if _, err := clientB.engine.UnlockVault(ctx, "vault-pass-v1"); err != nil {
		t.Fatalf("UnlockVault on B: %v", err)
	}

	waitForCondition(t, 5*time.Second, "A and B initial sync idle", func() bool {
		stA, _ := clientA.engine.GetStatus(ctx)
		stB, _ := clientB.engine.GetStatus(ctx)
		return srv.wsHub.ActiveDeviceCount(regA.UserID) == 2 &&
			stA != nil && stA.State == model.SyncStateIdle &&
			stB != nil && stB.State == model.SyncStateIdle
	})

	// 1. 开启 B 的 AutoRelayClipboard = true：A 复制 "relay-now"，B 自动带 MarkSelfWrite == true 写剪贴板；A 点置顶时 B 不重复覆写
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoRelayClipboard = true
		return nil
	}); err != nil {
		t.Fatalf("enable AutoRelayClipboard on B: %v", err)
	}
	clientB.engine.OnConfigChanged()

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "relay-now",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest relay-now on A: %v", err)
	}

	waitForCondition(t, 5*time.Second, "B auto-relays 'relay-now' to system clipboard", func() bool {
		return clientB.clipboard.WriteCount() == 1
	})
	written, ok := clientB.clipboard.LastWritten()
	if !ok || !written.MarkSelfWrite {
		t.Fatalf("expected MarkSelfWrite=true on relayed clipboard write, got %+v", written)
	}
	foundRelayText := false
	for _, f := range written.Formats {
		if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "relay-now" {
			foundRelayText = true
		}
	}
	if !foundRelayText {
		t.Fatalf("expected relayed plain text 'relay-now', got %+v", written.Formats)
	}

	listA, err := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(listA.Items) == 0 {
		t.Fatalf("list items on A: %v", err)
	}
	relayItemID := listA.Items[0].ID

	// A 仅对该记录点 SetPinned(true)，B 同步置顶状态但绝不二次覆写剪贴板
	if err := clientA.hist.SetPinned(ctx, relayItemID, true); err != nil {
		t.Fatalf("SetPinned on relay item: %v", err)
	}
	waitForCondition(t, 5*time.Second, "B syncs pinned=true on relay item", func() bool {
		d, err := clientB.hist.GetItemDetail(ctx, relayItemID)
		return err == nil && d.IsPinned
	})
	time.Sleep(120 * time.Millisecond)
	if got := clientB.clipboard.WriteCount(); got != 1 {
		t.Fatalf("expected clipboard WriteCount to remain 1 after SetPinned, got %d", got)
	}

	// 2. 配额调低触发 413 ERR_QUOTA_EXCEEDED 后 A 立即熔断进入 SyncStateQuotaExceeded，零死循环刷接口；调高配额后手动 TriggerSyncNow 恢复
	if _, err := srv.repo.SetUserQuota(ctx, regA.UserID, 100, time.Now().UnixMilli()); err != nil {
		t.Fatalf("lower quota: %v", err)
	}
	bigBlobText := "{\\rtf1\\ansi " + strings.Repeat("QuotaBreakerPayload-", 1200) + "}" // > 24KB > 100B quota
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "quota-exceeded-doc",
		ExtraFormats: []platform.FormatData{
			{UTI: "public.rtf", Bytes: []byte(bigBlobText)},
		},
		SourceApp: sourceApp,
	}); err != nil {
		t.Fatalf("ingest quota-exceeded doc: %v", err)
	}

	waitForCondition(t, 5*time.Second, "A enters SyncStateQuotaExceeded", func() bool {
		st, err := clientA.engine.GetStatus(ctx)
		return err == nil && st.State == model.SyncStateQuotaExceeded && st.PendingOutboxCount > 0
	})
	q413AfterTrip := srv.stats.Quota413Count()
	// 即使本地继续编辑，熔断期间也不应后台死循环刷接口
	_ = clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "queued-while-quota-breaker-open",
		SourceApp:   sourceApp,
	})
	time.Sleep(350 * time.Millisecond)
	if delta413 := srv.stats.Quota413Count() - q413AfterTrip; delta413 != 0 {
		t.Fatalf("expected 0 repeated 413 calls while circuit breaker is open, got %d", delta413)
	}

	// 调高配额后手动 TriggerSyncNow 恢复
	if _, err := srv.repo.SetUserQuota(ctx, regA.UserID, 64*1024*1024, time.Now().UnixMilli()); err != nil {
		t.Fatalf("restore quota: %v", err)
	}
	recoveredSt, err := clientA.engine.TriggerSyncNow(ctx)
	if err != nil {
		t.Fatalf("TriggerSyncNow after quota increase: %v", err)
	}
	if recoveredSt.State != model.SyncStateIdle || recoveredSt.PendingOutboxCount != 0 {
		t.Fatalf("expected SyncStateIdle and 0 pending outbox after recovery, got %+v", recoveredSt)
	}

	// 3. A 踢掉设备 B 后，B 毫秒级进入 SyncStateAuthExpired 停止重连
	devices, err := clientA.engine.ListDevices(ctx)
	if err != nil || len(devices) != 2 {
		t.Fatalf("ListDevices on A: got %+v, err=%v", devices, err)
	}
	if err := clientA.engine.RenameDevice(ctx, "dev-b", "Kicked Secondary"); err != nil {
		t.Fatalf("RenameDevice: %v", err)
	}
	revokeStart := time.Now()
	if err := clientA.engine.RevokeDevice(ctx, "dev-b"); err != nil {
		t.Fatalf("RevokeDevice dev-b: %v", err)
	}
	waitForCondition(t, 1*time.Second, "B enters SyncStateAuthExpired within milliseconds", func() bool {
		stB, err := clientB.engine.GetStatus(ctx)
		return err == nil && stB.State == model.SyncStateAuthExpired
	})
	if elapsed := time.Since(revokeStart); elapsed > 800*time.Millisecond {
		t.Fatalf("expected sub-second transition to SyncStateAuthExpired, took %v", elapsed)
	}
	// 验证 B 停止重连
	time.Sleep(300 * time.Millisecond)
	if srv.wsHub.ActiveDeviceCount(regA.UserID) != 1 {
		t.Fatalf("expected only device A to remain connected on WS hub, got %d", srv.wsHub.ActiveDeviceCount(regA.UserID))
	}

	// 4. 先测试同账号重置保险库 ResetVault：递增 vaultEpoch 并将本地存活历史以新密钥完整重新上云
	resetSt, err := clientA.engine.ResetVault(ctx, "vault-pass-v2-fresh")
	if err != nil {
		t.Fatalf("ResetVault on A: %v", err)
	}
	if resetSt.VaultEpoch != 2 {
		t.Fatalf("expected VaultEpoch=2 after ResetVault, got %+v", resetSt)
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow after ResetVault: %v", err)
	}

	// 启动新设备 C 登录 alice 并用新主密码解锁，验证本地存活历史全部以 epoch=2 新密钥在云端可读！
	clientC := newDesktopTestClient(t, "C", "dev-c")
	if _, err := clientC.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "alice",
		Password:   "alice-login-pw-123",
		DeviceName: "Alice Fresh iMac",
	}); err != nil {
		t.Fatalf("clientC Login: %v", err)
	}
	if _, err := clientC.engine.UnlockVault(ctx, "vault-pass-v1"); err == nil {
		t.Fatalf("expected old passphrase to fail after ResetVault")
	}
	if _, err := clientC.engine.UnlockVault(ctx, "vault-pass-v2-fresh"); err != nil {
		t.Fatalf("clientC UnlockVault with v2 passphrase: %v", err)
	}
	waitForCondition(t, 5*time.Second, "clientC pulls all re-uploaded alice items under epoch 2", func() bool {
		resC, err := clientC.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 20})
		return err == nil && len(resC.Items) >= 3
	})

	// 同时验证免重加密修改主密码 ChangePassphrase
	if err := clientA.engine.ChangePassphrase(ctx, "vault-pass-v2-fresh", "vault-pass-v2-changed"); err != nil {
		t.Fatalf("ChangePassphrase on A: %v", err)
	}

	// 5. A 执行 Logout() 后尝试登录另一账号 bob：
	//    CheckAccountSwitch 返回 NeedsConfirm: true, BoundUsername: "alice"；
	//    未传 ClearLocalOnSwitch: true 时 Login 拒绝合并；
	//    传 ClearLocalOnSwitch: true 时清空本地旧历史与孤儿 Blob 后干净登录 bob。
	// 先在独立临时设备注册 bob 账号
	bobSeeder := newDesktopTestClient(t, "BobSeed", "dev-bob-seed")
	if _, err := bobSeeder.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "bob",
		Password:   "bob-login-pw-456",
		DeviceName: "Bob Seed",
	}); err != nil {
		t.Fatalf("seed bob account: %v", err)
	}

	blobsBeforeSwitch, _, _ := clientA.blobs.DirSizes()
	if blobsBeforeSwitch == 0 {
		t.Fatalf("expected non-zero local blob files on A before account switch")
	}

	logoutSt, err := clientA.engine.Logout(ctx)
	if err != nil {
		t.Fatalf("clientA Logout: %v", err)
	}
	if logoutSt.State != model.SyncStateDisabled || logoutSt.Enabled {
		t.Fatalf("expected disabled status after Logout, got %+v", logoutSt)
	}

	swCheck, err := clientA.engine.CheckAccountSwitch(ctx, srv.httpSrv.URL, "bob")
	if err != nil {
		t.Fatalf("CheckAccountSwitch after Logout: %v", err)
	}
	if !swCheck.NeedsConfirm || swCheck.BoundUsername != "alice" {
		t.Fatalf("expected NeedsConfirm=true & BoundUsername='alice', got %+v", swCheck)
	}

	// 未传 ClearLocalOnSwitch: true 时 Login 拒绝合并
	if _, err := clientA.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:          srv.httpSrv.URL,
		Username:           "bob",
		Password:           "bob-login-pw-456",
		ClearLocalOnSwitch: false,
	}); err == nil {
		t.Fatalf("expected Login into bob without ClearLocalOnSwitch to be rejected")
	}
	// 旧历史仍完好保留
	preSwitchList, _ := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 20})
	if len(preSwitchList.Items) == 0 {
		t.Fatalf("expected alice local history to remain intact after rejected switch")
	}

	// 传 ClearLocalOnSwitch: true 时清空本地旧历史与孤儿 Blob 后干净登录 bob
	bobLoginSt, err := clientA.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:          srv.httpSrv.URL,
		Username:           "bob",
		Password:           "bob-login-pw-456",
		ClearLocalOnSwitch: true,
	})
	if err != nil {
		t.Fatalf("Login into bob with ClearLocalOnSwitch=true: %v", err)
	}
	if bobLoginSt.Username != "bob" {
		t.Fatalf("expected logged-in username 'bob', got %+v", bobLoginSt)
	}

	postSwitchList, err := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 20})
	if err != nil || len(postSwitchList.Items) != 0 {
		t.Fatalf("expected 0 local items after ClearLocalOnSwitch=true, got len=%d err=%v", len(postSwitchList.Items), err)
	}
	blobsAfterSwitch, thumbsAfterSwitch, err := clientA.blobs.DirSizes()
	if err != nil || blobsAfterSwitch != 0 || thumbsAfterSwitch != 0 {
		t.Fatalf("expected 0 local blobs/thumbs after ClearLocalOnSwitch=true, got blobs=%d thumbs=%d err=%v", blobsAfterSwitch, thumbsAfterSwitch, err)
	}
}

func TestSyncE2E_ColdRestart_RefreshSingleflight_WSVaultReset_AndSnapshotReconciliation(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "A", "dev-a")
	clientB := newDesktopTestClient(t, "B", "dev-b")
	ctx := context.Background()
	sourceApp := platform.AppInfo{BundleID: "com.apple.Safari", Name: "Safari"}

	regA, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "carol",
		Password:   "carol-pass-123",
		DeviceName: "Carol MacBook",
	})
	if err != nil {
		t.Fatalf("Register carol: %v", err)
	}
	if _, err := clientA.engine.InitVault(ctx, "carol-vault-v1"); err != nil {
		t.Fatalf("InitVault carol: %v", err)
	}

	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "carol",
		Password:   "carol-pass-123",
		DeviceName: "Carol Studio",
	}); err != nil {
		t.Fatalf("Login carol on B: %v", err)
	}
	if _, err := clientB.engine.UnlockVault(ctx, "carol-vault-v1"); err != nil {
		t.Fatalf("UnlockVault carol on B: %v", err)
	}

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "old-synced-before-long-offline",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest old item on A: %v", err)
	}
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "surviving-synced-item",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest surviving item on A: %v", err)
	}

	waitForCondition(t, 5*time.Second, "B syncs both initial items", func() bool {
		res, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
		return err == nil && len(res.Items) == 2
	})

	// 1. 模拟客户端 B 进程重启（复用同一配置文件、SQLite 与 Keychain 凭据）：
	//    内存中无 AccessToken，启动瞬间并发触发 WS 握手 + 5 个 ListDevices 调用，验证 refreshMu 单飞仅刷新 1 次！
	clientB.cancel()
	clientB.engine.Wait()
	clientB.hist.Wait()

	refreshBefore := srv.stats.RefreshRequests()
	restartedGate := newNetGate()
	restartedEngine := gosync.NewEngine(
		clientB.cfgMgr,
		clientB.store,
		clientB.blobs,
		clientB.mockPlat,
		clientB.clipboard,
		clientB.bus,
		gosync.WithKDFParams(crypto.FastTestKDFParams),
		gosync.WithHTTPClient(restartedGate.newHTTPClient()),
		gosync.WithDebounce(60*time.Millisecond, 250*time.Millisecond),
		gosync.WithBackoff(80*time.Millisecond, 400*time.Millisecond),
	)
	clientB.blobs.SetRemoteProvider(restartedEngine)
	clientB.bus.SetController(restartedEngine)

	bCtx2, bCancel2 := context.WithCancel(context.Background())
	t.Cleanup(func() {
		bCancel2()
		restartedEngine.Wait()
	})
	restartedEngine.Start(bCtx2)

	var concWG stdsync.WaitGroup
	concWG.Add(5)
	for i := 0; i < 5; i++ {
		go func() {
			defer concWG.Done()
			if _, dErr := restartedEngine.ListDevices(ctx); dErr != nil {
				t.Errorf("concurrent ListDevices on cold start failed: %v", dErr)
			}
		}()
	}
	concWG.Wait()
	waitForCondition(t, 5*time.Second, "restarted B reconnects to WS hub", func() bool {
		return srv.wsHub.ActiveDeviceCount(regA.UserID) == 2
	})
	if refreshDelta := srv.stats.RefreshRequests() - refreshBefore; refreshDelta != 1 {
		t.Fatalf("expected strictly 1 /auth/refresh call via singleflight refreshMu on cold start burst, got %d", refreshDelta)
	}

	// 2. 验证离线超 60 天墓碑清理触发 resetRequired: true 快照对账（且期间强制抑制 AutoRelayClipboard）
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoRelayClipboard = true
		return nil
	}); err != nil {
		t.Fatalf("enable AutoRelayClipboard on restarted B: %v", err)
	}
	restartedEngine.OnConfigChanged()
	restartedGate.SetOffline(true)

	// B 离线期间新复制一条本地记录（应在快照对账中原样保留并随后上传）
	time.Sleep(15 * time.Millisecond)
	bHist2 := history.NewService(clientB.cfgMgr, clientB.store, clientB.blobs, clientB.clipboard, clientB.mockPlat, clientB.mockPlat, clientB.bus)
	if err := bHist2.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "b-created-while-offline",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest offline item on B: %v", err)
	}

	// A 删除 "old-synced-before-long-offline" 并新增一条记录推进高水位 server_seq，随后服务端执行超 60 天墓碑物理回收推进 min_retained_seq
	listA, _ := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	for _, it := range listA.Items {
		if it.Snippet == "old-synced-before-long-offline" {
			if err := clientA.hist.DeleteItem(ctx, it.ID); err != nil {
				t.Fatalf("delete old item on A: %v", err)
			}
		}
	}
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "a-post-purge-anchor",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest anchor on A: %v", err)
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow on A: %v", err)
	}

	gcSnap, err := srv.repo.RunGarbageCollection(ctx, repo.GCParams{
		NowMs:                  time.Now().Add(90 * 24 * time.Hour).UnixMilli(),
		TombstoneRetentionDays: 60,
	})
	if err != nil || gcSnap.PurgedTombstoneCount == 0 {
		t.Fatalf("expected tombstone purge to advance min_retained_seq, got %+v err=%v", gcSnap, err)
	}

	writesBeforeSnap := clientB.clipboard.WriteCount()
	restartedGate.SetOffline(false)
	if _, err := restartedEngine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("restartedEngine TriggerSyncNow snapshot reconciliation: %v", err)
	}

	// 验证 B 本地已清理过期远端删除项、保留了离线新建项且未触发 AutoRelayClipboard
	if clientB.clipboard.WriteCount() != writesBeforeSnap {
		t.Fatalf("expected AutoRelayClipboard to be suppressed during resetRequired snapshot reconciliation")
	}
	resB, err := bHist2.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 20})
	if err != nil {
		t.Fatalf("list items on B after snapshot reconciliation: %v", err)
	}
	snippetsB := make(map[string]bool)
	for _, it := range resB.Items {
		snippetsB[it.Snippet] = true
	}
	if snippetsB["old-synced-before-long-offline"] {
		t.Fatalf("expected purged item 'old-synced-before-long-offline' to be reconciled away on B")
	}
	if !snippetsB["surviving-synced-item"] || !snippetsB["b-created-while-offline"] || !snippetsB["a-post-purge-anchor"] {
		t.Fatalf("unexpected surviving items on B after snapshot reconciliation: %+v", snippetsB)
	}

	// 3. 验证 A 调用 ResetVault 时，在线设备 B 通过 WS vault_reset 广播立即切入 SyncStateVaultLocked，解锁新密码后恢复同步
	waitForCondition(t, 5*time.Second, "restarted B connected to WS before ResetVault", func() bool {
		return srv.wsHub.ActiveDeviceCount(regA.UserID) == 2
	})
	if _, err := clientA.engine.ResetVault(ctx, "carol-vault-v2"); err != nil {
		t.Fatalf("ResetVault on A: %v", err)
	}
	waitForCondition(t, 2*time.Second, "B receives WS vault_reset and transitions to SyncStateVaultLocked", func() bool {
		st, err := restartedEngine.GetStatus(ctx)
		return err == nil && st.State == model.SyncStateVaultLocked && st.VaultEpoch == 2
	})
	if _, err := restartedEngine.UnlockVault(ctx, "carol-vault-v2"); err != nil {
		t.Fatalf("restarted B UnlockVault with v2 passphrase: %v", err)
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow on A after v2 reset: %v", err)
	}
	if _, err := restartedEngine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow on B after v2 unlock: %v", err)
	}
}

func TestSyncE2E_SpecReviewRegressions(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "A", "dev-a")
	clientB := newDesktopTestClient(t, "B", "dev-b")
	ctx := context.Background()
	sourceApp := platform.AppInfo{BundleID: "com.apple.Notes", Name: "Notes"}

	regA, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "dave",
		Password:   "dave-pass-123",
		DeviceName: "Dave Primary",
	})
	if err != nil {
		t.Fatalf("Register dave: %v", err)
	}
	if _, err := clientA.engine.InitVault(ctx, "dave-vault-secret"); err != nil {
		t.Fatalf("InitVault dave: %v", err)
	}

	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "dave",
		Password:   "dave-pass-123",
		DeviceName: "Dave Secondary",
	}); err != nil {
		t.Fatalf("Login dave on B: %v", err)
	}
	if _, err := clientB.engine.UnlockVault(ctx, "dave-vault-secret"); err != nil {
		t.Fatalf("UnlockVault dave on B: %v", err)
	}

	waitForCondition(t, 5*time.Second, "A and B idle on WS hub", func() bool {
		stA, _ := clientA.engine.GetStatus(ctx)
		stB, _ := clientB.engine.GetStatus(ctx)
		return srv.wsHub.ActiveDeviceCount(regA.UserID) == 2 &&
			stA != nil && stA.State == model.SyncStateIdle &&
			stB != nil && stB.State == model.SyncStateIdle
	})

	// 1. [Issue 1] 纯空闲态收到 WS poke 触发跨 ID 对称去重时，自动串联当轮 Push 清空败出方墓碑（零手动干预）
	clientA.gate.SetOffline(true)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "idle-ws-poke-symmetric-dedup",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("offline ingest on A: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	// B 在线但暂缓推送或让 B 先离线写入同文后保持 B 在线空闲、由 A 上线推送发 poke 唤醒空闲态 B
	clientB.gate.SetOffline(true)
	if err := clientB.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "idle-ws-poke-symmetric-dedup",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("offline ingest on B: %v", err)
	}
	// 先让 B 恢复网络完成自身上线同步并回到完全空闲态（pendingPush == false）
	clientB.gate.SetOffline(false)
	if _, err := clientB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("B initial online push: %v", err)
	}
	waitForCondition(t, 3*time.Second, "B idle with 0 outbox", func() bool {
		cnt, _ := clientB.store.CountOutbox(ctx)
		st, _ := clientB.engine.GetStatus(ctx)
		return cnt == 0 && st != nil && st.State == model.SyncStateIdle && srv.wsHub.ActiveDeviceCount(regA.UserID) >= 1
	})
	// 现在恢复 A 上线推送，观察纯靠 WS poke 唤醒空闲端自动收敛至同一 min ID 且双端 Outbox 归零
	clientA.gate.SetOffline(false)
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("A online push: %v", err)
	}
	waitForCondition(t, 5*time.Second, "idle B woken by WS poke converges and drains outbox to 0 without manual trigger", func() bool {
		outA, _ := clientA.store.CountOutbox(ctx)
		outB, _ := clientB.store.CountOutbox(ctx)
		if outA != 0 || outB != 0 {
			return false
		}
		resA, _ := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "idle-ws-poke-symmetric-dedup", Limit: 10})
		resB, _ := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "idle-ws-poke-symmetric-dedup", Limit: 10})
		return len(resA.Items) == 1 && len(resB.Items) == 1 && resA.Items[0].ID == resB.Items[0].ID
	})

	// 2. [Issue 3] 远端游标已推进后 DownloadThumbnails 遇瞬时 S3 错误，后续退避重试自动补下缩略图并置 thumbReady=true
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = 0
		return nil
	}); err != nil {
		t.Fatalf("disable prefetch on B: %v", err)
	}
	clientB.engine.OnConfigChanged()
	clientB.gate.failNextS3Gets.Store(1) // 令首次缩略图 S3 GET 失败（此时 PullChanges 游标已落库推进）

	thumbTestPNG := makeDeterministicPNG(t, 200, 160, 55)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: thumbTestPNG,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("ingest thumbTestPNG on A: %v", err)
	}

	var thumbRetryHash, thumbRetryID string
	imgsA, _ := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if len(imgsA.Items) > 0 {
		thumbRetryID = imgsA.Items[0].ID
		thumbRetryHash = extractBlobHashFromMeta(imgsA.Items[0].PreviewMeta)
	}
	if thumbRetryHash == "" {
		t.Fatalf("expected image item on A")
	}

	waitForCondition(t, 6*time.Second, "B automatically retries failed thumbnail after cursor advance and marks thumbReady", func() bool {
		detailB, err := clientB.hist.GetItemDetail(ctx, thumbRetryID)
		if err != nil || !isThumbReadyInMeta(detailB.PreviewMeta) {
			return false
		}
		st, statErr := os.Stat(clientB.blobs.ThumbPath(thumbRetryHash))
		return statErr == nil && st.Size() > 0
	})

	// 3. [Issue 2] 混合批次（就绪文本 + 处于 <3000ms 宽限期且永不生成缩略图的异常图片）：
	//    就绪文本先行推送后不丢弃调度定时器，宽限期届满自动放行推送原图且 Outbox 归零
	rawImgBytes := makeDeterministicPNG(t, 64, 64, 91)
	rawHash, rawSz, err := clientA.blobs.PutBytes(rawImgBytes)
	if err != nil {
		t.Fatalf("PutBytes raw image: %v", err)
	}
	unreadyID, _ := model.NewID()
	// 设置 NowMs = 当前 - 2300ms，使初始处于 <3000ms 缩略图等待窗口，约 700ms 后自动过窗放行
	almostExpiredMs := time.Now().UnixMilli() - 2300
	if _, _, err := clientA.store.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            unreadyID,
		ContentHash:   "img-grace-" + unreadyID,
		PrimaryType:   model.TypeImage,
		PlainText:     "",
		ByteSize:      rawSz,
		PreviewMeta:   fmt.Sprintf(`{"blobHash":%q,"thumbReady":false,"width":64,"height":64,"format":"png"}`, rawHash),
		SourceAppID:   sourceApp.BundleID,
		SourceAppName: sourceApp.Name,
		DeviceID:      clientA.deviceID,
		NowMs:         almostExpiredMs,
		Formats: []store.FormatRecord{{
			UTIType:  "public.png",
			ByteSize: rawSz,
			BlobHash: rawHash,
		}},
	}); err != nil {
		t.Fatalf("UpsertClipItem unready image: %v", err)
	}
	// 同时写入一条立即可推的普通文本，构成 0 < len(candidates) < MaxPushBatchSize 混合批次
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "companion-ready-text-item",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest companion text: %v", err)
	}

	waitForCondition(t, 5*time.Second, "unready image automatically pushed after 3s grace window without manual trigger", func() bool {
		outA, _ := clientA.store.CountOutbox(ctx)
		if outA != 0 {
			return false
		}
		_, _, err := clientB.store.GetItemByID(ctx, unreadyID)
		return err == nil
	})

	// 4. [Issue 4] 超过 100 条（跨多页）首次全量拉取时，即便本机 DeviceID 与云端历史写入设备相同，第 2 页仍完整拉回绝不漏数据
	for i := 0; i < 110; i++ {
		id, _ := model.NewID()
		txt := fmt.Sprintf("bulk-multipage-item-%03d", i)
		if _, _, err := clientA.store.UpsertClipItem(ctx, store.UpsertRecord{
			ID:            id,
			ContentHash:   model.HashText(txt),
			PrimaryType:   model.TypeText,
			PlainText:     txt,
			CharCount:     len(txt),
			ByteSize:      int64(len(txt)),
			PreviewMeta:   "{}",
			SourceAppID:   sourceApp.BundleID,
			SourceAppName: sourceApp.Name,
			DeviceID:      "dev-a",
			NowMs:         time.Now().UnixMilli(),
			Formats: []store.FormatRecord{{
				UTIType:    "public.utf8-plain-text",
				ByteSize:   int64(len(txt)),
				InlineData: []byte(txt),
			}},
		}); err != nil {
			t.Fatalf("seed bulk item %d: %v", i, err)
		}
	}
	if _, err := clientA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("push 110+ items from A: %v", err)
	}
	totalOnResA, _ := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 1, IncludeTotal: true})

	// 停止旧 clientA 并在全新空目录以相同 DeviceID ("dev-a") 重新登录拉取全量多页数据
	clientA.cancel()
	clientA.engine.Wait()
	clientA.hist.Wait()

	reinstallA := newDesktopTestClient(t, "ReinstallA", "dev-a")
	if _, err := reinstallA.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "dave",
		Password:   "dave-pass-123",
		DeviceName: "Dave Reinstalled",
	}); err != nil {
		t.Fatalf("reinstallA Login: %v", err)
	}
	if _, err := reinstallA.engine.UnlockVault(ctx, "dave-vault-secret"); err != nil {
		t.Fatalf("reinstallA UnlockVault: %v", err)
	}
	waitForCondition(t, 6*time.Second, "reinstallA with same DeviceID pulls all >110 items across multiple pages", func() bool {
		res, err := reinstallA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 1, IncludeTotal: true})
		return err == nil && res.TotalCount == totalOnResA.TotalCount && res.TotalCount >= 112
	})

	// 5. [Issue 5] 跨账号切换 ClearLocalOnSwitch=true 时，前账号仍在后台 DoChan 下载中的慢速 S3 对象完成后绝不落盘污染新账号
	evaSeeder := newDesktopTestClient(t, "EvaSeed", "dev-eva-seed")
	if _, err := evaSeeder.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "eva",
		Password:   "eva-pass-456",
		DeviceName: "Eva Seed",
	}); err != nil {
		t.Fatalf("seed eva: %v", err)
	}

	srv.s3.SetGetDelay(180 * time.Millisecond)
	shortCtx, shortCancel := context.WithTimeout(ctx, 10*time.Millisecond)
	_, _ = clientB.blobs.GetBytesContext(shortCtx, thumbRetryHash) // 10ms 取消 callerCtx，底层 DoChan 继续跑 180ms
	shortCancel()

	// 在旧账号 dave 的后台 DoChan 仍在下载途中，立即切换登录 eva 并执行 ClearLocalOnSwitch=true 清盘
	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:          srv.httpSrv.URL,
		Username:           "eva",
		Password:           "eva-pass-456",
		ClearLocalOnSwitch: true,
	}); err != nil {
		t.Fatalf("switch clientB to eva: %v", err)
	}
	// 等待旧 DoChan 完整跑完，断言旧账号明文文件与 synced_blobs 绝未写入新会话
	time.Sleep(260 * time.Millisecond)
	srv.s3.SetGetDelay(0)
	bBytes, tBytes, err := clientB.blobs.DirSizes()
	if err != nil || bBytes != 0 || tBytes != 0 {
		t.Fatalf("stale DoChan polluted switched account disk: blobs=%d thumbs=%d err=%v", bBytes, tBytes, err)
	}

	// 6. [Issue 6] 冷启动且 SyncEnabled=false（内存中无 AccessToken、仅 Keychain 存有 RefreshToken）时调用 Logout()，
	//    仍能通过自动刷新令牌完成服务端注销，从其他设备的在线设备列表中彻底移除
	clientD := newDesktopTestClient(t, "D", "dev-d")
	if _, err := clientD.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "dave",
		Password:   "dave-pass-123",
		DeviceName: "Dave ColdLogout",
	}); err != nil {
		t.Fatalf("clientD Login: %v", err)
	}
	if _, err := clientD.cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncEnabled = false
		return nil
	}); err != nil {
		t.Fatalf("disable sync on D before cold restart: %v", err)
	}
	clientD.cancel()
	clientD.engine.Wait()
	clientD.hist.Wait()

	coldGateD := newNetGate()
	coldEngineD := gosync.NewEngine(
		clientD.cfgMgr,
		clientD.store,
		clientD.blobs,
		clientD.mockPlat,
		clientD.clipboard,
		clientD.bus,
		gosync.WithKDFParams(crypto.FastTestKDFParams),
		gosync.WithHTTPClient(coldGateD.newHTTPClient()),
	)
	dCtx2, dCancel2 := context.WithCancel(context.Background())
	t.Cleanup(func() {
		dCancel2()
		coldEngineD.Wait()
	})
	coldEngineD.Start(dCtx2) // SyncEnabled=false 且 vault_locked：内存中 accessToken 为空！

	devsBefore, err := reinstallA.engine.ListDevices(ctx)
	if err != nil {
		t.Fatalf("ListDevices before cold logout: %v", err)
	}
	hasDevDBefore := false
	for _, dv := range devsBefore {
		if dv.DeviceID == "dev-d" {
			hasDevDBefore = true
		}
	}
	if !hasDevDBefore {
		t.Fatalf("expected dev-d to be active on server before cold logout, got %+v", devsBefore)
	}

	if _, err := coldEngineD.Logout(ctx); err != nil {
		t.Fatalf("coldEngineD Logout: %v", err)
	}

	devsAfter, err := reinstallA.engine.ListDevices(ctx)
	if err != nil {
		t.Fatalf("ListDevices after cold logout: %v", err)
	}
	for _, dv := range devsAfter {
		if dv.DeviceID == "dev-d" {
			t.Fatalf("expected dev-d session to be revoked on server after cold-start Logout, still present in %+v", devsAfter)
		}
	}
}

func TestSyncE2E_LazyBlobResetVault_And_ConcurrentShutdownWaitRace(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "A", "dev-a")
	clientB := newDesktopTestClient(t, "B", "dev-b")
	ctx := context.Background()
	sourceApp := platform.AppInfo{BundleID: "com.apple.Pages", Name: "Pages"}

	if _, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "frank",
		Password:   "frank-pass-123",
		DeviceName: "Frank MacBook",
	}); err != nil {
		t.Fatalf("Register frank: %v", err)
	}
	if _, err := clientA.engine.InitVault(ctx, "frank-vault-v1"); err != nil {
		t.Fatalf("InitVault frank: %v", err)
	}

	// B 开启 AutoPrefetchMaxMB = 0（不自动预取原图与 >16KB 外部格式对象）
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = 0
		return nil
	}); err != nil {
		t.Fatalf("set AutoPrefetchMaxMB=0 on B: %v", err)
	}
	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "frank",
		Password:   "frank-pass-123",
		DeviceName: "Frank Studio",
	}); err != nil {
		t.Fatalf("Login frank on B: %v", err)
	}
	if _, err := clientB.engine.UnlockVault(ctx, "frank-vault-v1"); err != nil {
		t.Fatalf("UnlockVault frank on B: %v", err)
	}

	// A 复制一张图片 + 一条 >20KB 富文本同步至 B（B 本地仅有元数据与缩略图，磁盘无原图和外部 RTF 文件）
	lazyPNG := makeDeterministicPNG(t, 240, 180, 33)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: lazyPNG,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("ingest lazyPNG on A: %v", err)
	}
	lazyRTF := "{\\rtf1\\ansi " + strings.Repeat("LazyVaultResetRTF-", 1200) + "}"
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "lazy-richtext-plain-fallback",
		ExtraFormats: []platform.FormatData{
			{UTI: "public.rtf", Bytes: []byte(lazyRTF)},
		},
		SourceApp: sourceApp,
	}); err != nil {
		t.Fatalf("ingest lazyRTF on A: %v", err)
	}

	waitForCondition(t, 5*time.Second, "B receives lazy image and lazy richtext metadata", func() bool {
		resB, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
		return err == nil && len(resB.Items) == 2
	})

	// B 本地再复制一条自有纯文本记录
	if err := clientB.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "b-local-text-survives-reset",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest local text on B: %v", err)
	}
	if _, err := clientB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow on B: %v", err)
	}

	// 确认 B 本地 blobs 目录确实为 0（原图与外部 RTF 均未落盘）
	blobsOnB, _, _ := clientB.blobs.DirSizes()
	if blobsOnB != 0 {
		t.Fatalf("expected 0 raw blob bytes on B with AutoPrefetchMaxMB=0, got %d", blobsOnB)
	}

	// 1. 在 B 上直接执行 ResetVault：服务端清空全部旧 S3 对象，B 全量重入队 sync_outbox。
	//    验证懒加载缺失对象不会阻塞整批推送、不会上传孤儿缩略图、不会误入 SyncStateOffline 死循环刷 PresignDownload！
	s3PutsBeforeReset := srv.s3.PutRequests()
	if _, err := clientB.engine.ResetVault(ctx, "frank-vault-v2"); err != nil {
		t.Fatalf("ResetVault on B: %v", err)
	}
	stAfterReset, err := clientB.engine.TriggerSyncNow(ctx)
	if err != nil {
		t.Fatalf("TriggerSyncNow on B after ResetVault failed (head-of-line blocked): %v", err)
	}
	if stAfterReset.State != model.SyncStateIdle || stAfterReset.PendingOutboxCount != 0 {
		t.Fatalf("expected SyncStateIdle & PendingOutboxCount=0 on B after ResetVault, got %+v", stAfterReset)
	}
	// 跳过的懒加载图片不应上传任何孤儿缩略图（仅推送了纯文本与剥离外部 RTF 后的内联文本，零 S3 PUT）
	if putDelta := srv.s3.PutRequests() - s3PutsBeforeReset; putDelta != 0 {
		t.Fatalf("expected 0 orphan S3 PUTs when pushing text-only surviving formats, got %d", putDelta)
	}

	presignDlAfterSettle := srv.stats.PresignDownloadRequests()
	time.Sleep(350 * time.Millisecond)
	if dlDelta := srv.stats.PresignDownloadRequests() - presignDlAfterSettle; dlDelta != 0 {
		t.Fatalf("expected 0 repeated PresignDownload retry requests after settle, got %d", dlDelta)
	}

	// 新设备 C 解锁 v2 密码，验证 B 本地健康文本与富文本内联摘要均已在新 epoch 下正常上云！
	clientC := newDesktopTestClient(t, "C", "dev-c")
	if _, err := clientC.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "frank",
		Password:   "frank-pass-123",
		DeviceName: "Frank Verifier",
	}); err != nil {
		t.Fatalf("clientC Login: %v", err)
	}
	if _, err := clientC.engine.UnlockVault(ctx, "frank-vault-v2"); err != nil {
		t.Fatalf("clientC UnlockVault v2: %v", err)
	}
	waitForCondition(t, 5*time.Second, "clientC pulls healthy surviving items under epoch 2", func() bool {
		resC, err := clientC.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
		if err != nil || len(resC.Items) != 2 {
			return false
		}
		got := map[string]bool{}
		for _, it := range resC.Items {
			got[it.Snippet] = true
		}
		return got["b-local-text-survives-reset"] && got["lazy-richtext-plain-fallback"]
	})

	// 2. 验证未调用 Start() 时直接调用 FetchBlob / TriggerSyncNow / Wait()，以及高频并发配置变更/手动触发与 Engine.Wait() 零 WaitGroup 竞态
	unstartedRoot := filepath.Join(t.TempDir(), "unstarted")
	uCfg, _ := config.NewFileManager(filepath.Join(unstartedRoot, "config.json"))
	uBlobs, _ := blob.NewFSManager(filepath.Join(unstartedRoot, "blobs"), filepath.Join(unstartedRoot, "thumbs"), filepath.Join(unstartedRoot, "icons"))
	uStore, err := store.OpenSQLiteStore(filepath.Join(unstartedRoot, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore unstarted: %v", err)
	}
	defer uStore.Close()
	uPlat := platform.NewMockPlatform()
	unstartedEng := gosync.NewEngine(uCfg, uStore, uBlobs, uPlat, uPlat, nil, gosync.WithKDFParams(crypto.FastTestKDFParams))
	_, _ = unstartedEng.TriggerSyncNow(ctx)
	_, _ = unstartedEng.FetchBlob(ctx, strings.Repeat("a", 64))
	unstartedEng.Wait() // 未 Start 直接 Wait 绝不阻塞或泄露

	for iter := 0; iter < 8; iter++ {
		raceClient := newDesktopTestClient(t, fmt.Sprintf("Race-%d", iter), fmt.Sprintf("dev-race-%d", iter))
		if _, err := raceClient.engine.Login(ctx, model.SyncAuthInput{
			ServerURL:  srv.httpSrv.URL,
			Username:   "frank",
			Password:   "frank-pass-123",
			DeviceName: "Race Node",
		}); err != nil {
			t.Fatalf("raceClient Login: %v", err)
		}
		if _, err := raceClient.engine.UnlockVault(ctx, "frank-vault-v2"); err != nil {
			t.Fatalf("raceClient UnlockVault: %v", err)
		}

		var rwg stdsync.WaitGroup
		rwg.Add(4)
		go func() {
			defer rwg.Done()
			for j := 0; j < 10; j++ {
				raceClient.engine.OnConfigChanged()
				raceClient.engine.NotifyLocalChange()
			}
		}()
		go func() {
			defer rwg.Done()
			tCtx, tCancel := context.WithTimeout(ctx, 80*time.Millisecond)
			defer tCancel()
			_, _ = raceClient.engine.TriggerSyncNow(tCtx)
		}()
		go func() {
			defer rwg.Done()
			_, _ = raceClient.cfgMgr.Update(func(c *config.AppConfig) error {
				c.SyncEnabled = false
				return nil
			})
			_, _ = raceClient.cfgMgr.Update(func(c *config.AppConfig) error {
				c.SyncEnabled = true
				return nil
			})
		}()
		go func() {
			defer rwg.Done()
			time.Sleep(3 * time.Millisecond)
			raceClient.engine.Wait()
		}()
		rwg.Wait()
	}
}

func TestSyncE2E_LocalFSStorageDriver_ZeroS3Dependency(t *testing.T) {
	ctx := context.Background()
	memRepo := repo.NewMemoryRepo()
	t.Cleanup(func() { _ = memRepo.Close() })

	jwtSecret := []byte("0123456789abcdef0123456789abcdef-localfs-e2e-key")
	localBlobsDir := filepath.Join(t.TempDir(), "server-blobs")
	localStore, err := s3store.NewLocalFSStore(s3store.LocalFSConfig{
		RootDir:        localBlobsDir,
		SigningSecret:  jwtSecret,
		PublicBaseURL:  "", // 验证根相对路径 /api/v1/storage/objects/... 自动拼接客户端 ServerURL
		MaxUploadBytes: 16 * 1024 * 1024,
	})
	if err != nil {
		t.Fatalf("NewLocalFSStore: %v", err)
	}
	if err := localStore.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket: %v", err)
	}

	hasher := auth.NewPasswordHasher(auth.WithArgon2Params(auth.Argon2Params{
		Time: 1, MemoryKB: 8 * 1024, Threads: 1, KeyLen: 32, SaltLen: 16,
	}))
	authMgr, err := auth.NewManager(jwtSecret, auth.WithPasswordHasher(hasher))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	wsHub := hub.NewHub()
	t.Cleanup(wsHub.Close)

	srvCfg := &srvconfig.ServeConfig{
		RegistrationMode:       srvconfig.RegistrationModeOpen,
		StorageDriver:          srvconfig.StorageDriverLocal,
		DefaultUserQuotaMB:     64,
		DefaultUserQuotaBytes:  64 * 1024 * 1024,
		MaxSingleBlobMB:        16,
		MaxSingleBlobBytes:     16 * 1024 * 1024,
		TombstoneRetentionDays: 60,
	}
	apiSrv := api.NewServer(srvCfg, memRepo, localStore, authMgr, wsHub)
	t.Cleanup(func() { _ = apiSrv.Close() })
	httpSrv := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(httpSrv.Close)

	clientA := newDesktopTestClient(t, "Mac-LocalFS-A", "dev-lfs-a")
	clientB := newDesktopTestClient(t, "Mac-LocalFS-B", "dev-lfs-b")
	_, _ = clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = 0 // 强制大原图走按需拉取
		return nil
	})

	if _, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  httpSrv.URL,
		Username:   "local_user",
		Password:   "login-pass-123",
		DeviceName: "Mac A",
	}); err != nil {
		t.Fatalf("Register A: %v", err)
	}
	if _, err := clientA.engine.InitVault(ctx, "vault-pass-local"); err != nil {
		t.Fatalf("InitVault A: %v", err)
	}

	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  httpSrv.URL,
		Username:   "local_user",
		Password:   "login-pass-123",
		DeviceName: "Mac B",
	}); err != nil {
		t.Fatalf("Login B: %v", err)
	}
	if _, err := clientB.engine.UnlockVault(ctx, "vault-pass-local"); err != nil {
		t.Fatalf("UnlockVault B: %v", err)
	}

	// A 采集一张图片（缩略图 + 原图均走服务端本地磁盘 LocalFSStore 预签名路由）
	rawPNG := makeDeterministicPNG(t, 320, 240, 42)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: rawPNG,
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("Ingest image on A: %v", err)
	}

	var syncedImgHash string
	waitForCondition(t, 6*time.Second, "Client B receives image & thumb via LocalFSStore", func() bool {
		res, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
		if err != nil || len(res.Items) != 1 {
			return false
		}
		var meta map[string]any
		_ = json.Unmarshal([]byte(res.Items[0].PreviewMeta), &meta)
		bh, _ := meta["blobHash"].(string)
		tr, _ := meta["thumbReady"].(bool)
		if bh == "" || !tr {
			return false
		}
		if _, statErr := os.Stat(clientB.blobs.ThumbPath(bh)); statErr != nil {
			return false
		}
		syncedImgHash = bh
		return true
	})

	// B 按需拉取原图，验证通过根相对预签名 URL 从 LocalFSStore 下载并解密成功
	fetchedBytes, err := clientB.blobs.GetBytesContext(ctx, syncedImgHash)
	if err != nil || len(fetchedBytes) == 0 {
		t.Fatalf("GetBytesContext on B via LocalFSStore failed: len=%d err=%v", len(fetchedBytes), err)
	}
}

func TestSyncE2E_FileSync_PrefetchRelay_PrivacyStrip_AndOnDemandPaste(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "FileA", "dev-file-a")
	clientB := newDesktopTestClient(t, "FileB", "dev-file-b")
	ctx := context.Background()

	// B 开启跨设备实时接力剪贴板与 10 MB 自动预下载远端文件
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoRelayClipboard = true
		c.AutoPrefetchFileMaxMB = 10
		return nil
	}); err != nil {
		t.Fatalf("configure clientB: %v", err)
	}

	if _, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "fileuser",
		Password:   "login-file-pass-123",
		DeviceName: "Mac A",
	}); err != nil {
		t.Fatalf("Register A: %v", err)
	}
	if _, err := clientA.engine.InitVault(ctx, "file-vault-secret-888"); err != nil {
		t.Fatalf("InitVault A: %v", err)
	}
	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "fileuser",
		Password:   "login-file-pass-123",
		DeviceName: "Win B",
	}); err != nil {
		t.Fatalf("Login B: %v", err)
	}
	if _, err := clientB.engine.UnlockVault(ctx, "file-vault-secret-888"); err != nil {
		t.Fatalf("UnlockVault B: %v", err)
	}

	waitForCondition(t, 5*time.Second, "both devices idle", func() bool {
		stA, _ := clientA.engine.GetStatus(ctx)
		stB, _ := clientB.engine.GetStatus(ctx)
		return stA.State == model.SyncStateIdle && stB.State == model.SyncStateIdle
	})

	// 1. A 复制两个普通文件（内联小文件 + >16KB 外部加密 Blob）与一个本地文件夹
	secretDir := filepath.Join(t.TempDir(), "secret-private-path")
	_ = os.MkdirAll(secretDir, 0o755)
	inlineDoc := filepath.Join(secretDir, "notes.md")
	largeBin := filepath.Join(secretDir, "dataset.bin")
	inlineBytes := []byte("# Cross-Device Synced Note\n")
	largeBytes := bytes.Repeat([]byte("encrypted-blob-chunk-"), 1200) // ~25.2 KB > 16 KB
	_ = os.WriteFile(inlineDoc, inlineBytes, 0o644)
	_ = os.WriteFile(largeBin, largeBytes, 0o644)

	localFolder := filepath.Join(secretDir, "node_modules")
	_ = os.MkdirAll(localFolder, 0o755)

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{localFolder},
		PreviewMeta: map[string]any{"isDir": true},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest folder on A: %v", err)
	}
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{inlineDoc, largeBin},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest synced files on A: %v", err)
	}

	// 验证 B 仅收到普通文件条目（文件夹不上传），且 B 自动预下载暂存并接力写入系统剪贴板 FileURLs！
	var syncedFileID string
	waitForCondition(t, 6*time.Second, "Client B prefetches, stages, and relays synced files to clipboard", func() bool {
		res, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
		if err != nil || len(res.Items) != 1 {
			return false
		}
		syncedFileID = res.Items[0].ID
		lastClip, ok := clientB.clipboard.LastWritten()
		if !ok || !lastClip.MarkSelfWrite || len(lastClip.FileURLs) != 2 {
			return false
		}
		for _, p := range lastClip.FileURLs {
			if _, stErr := os.Stat(p); stErr != nil {
				return false
			}
		}
		return true
	})

	// 验证隐私脱敏：B 收到的记录绝不包含 A 的本地私有目录路径 "secret-private-path"
	detailB, err := clientB.hist.GetItemDetail(ctx, syncedFileID)
	if err != nil {
		t.Fatalf("GetItemDetail on B: %v", err)
	}
	if strings.Contains(detailB.PlainText, "secret-private-path") || strings.Contains(detailB.PreviewMeta, "secret-private-path") {
		t.Fatalf("expected sender local path stripped before upload, got plain=%q meta=%s", detailB.PlainText, detailB.PreviewMeta)
	}
	if len(detailB.Files) != 2 || !detailB.Files[0].Synced || !detailB.Files[0].Cached || !detailB.Files[1].Synced || !detailB.Files[1].Cached {
		t.Fatalf("expected both files Synced=true Cached=true on B, got %+v", detailB.Files)
	}
	lastClip, _ := clientB.clipboard.LastWritten()
	relayedByName := make(map[string][]byte, len(lastClip.FileURLs))
	for _, p := range lastClip.FileURLs {
		b, readErr := os.ReadFile(p)
		if readErr != nil {
			t.Fatalf("read relayed staged file %q: %v", p, readErr)
		}
		relayedByName[filepath.Base(p)] = b
	}
	if !bytes.Equal(relayedByName["notes.md"], inlineBytes) || !bytes.Equal(relayedByName["dataset.bin"], largeBytes) {
		t.Fatalf("relayed staged file contents mismatch on B: keys=%d", len(relayedByName))
	}

	// 2. 将 B 的 AutoPrefetchFileMaxMB 设为 0（仅按需下载）：新大文件仅同步元数据，粘贴或另存为时再按需拉取
	if _, err := clientB.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchFileMaxMB = 0
		return nil
	}); err != nil {
		t.Fatalf("set AutoPrefetchFileMaxMB=0 on B: %v", err)
	}
	clientB.engine.OnConfigChanged()

	lazyFile := filepath.Join(secretDir, "lazy-spec.pdf")
	lazyBytes := bytes.Repeat([]byte("on-demand-pdf-data-"), 1500) // ~28.5 KB > 16 KB
	_ = os.WriteFile(lazyFile, lazyBytes, 0o644)
	writesBeforeLazy := clientB.clipboard.WriteCount()

	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{lazyFile},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest lazyFile on A: %v", err)
	}

	var lazyItemID string
	waitForCondition(t, 6*time.Second, "Client B receives lazy file metadata", func() bool {
		res, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
		if err != nil || len(res.Items) != 2 {
			return false
		}
		lazyItemID = res.Items[0].ID
		return lazyItemID != syncedFileID
	})

	// 此时 AutoPrefetchFileMaxMB=0：未预下载，也不自动接力覆盖剪贴板
	lazyDetailBefore, err := clientB.hist.GetItemDetail(ctx, lazyItemID)
	if err != nil || len(lazyDetailBefore.Files) != 1 {
		t.Fatalf("GetItemDetail(lazy before paste) error = %v", err)
	}
	if lazyDetailBefore.Files[0].Cached || lazyDetailBefore.Files[0].Exists || !lazyDetailBefore.Files[0].Synced {
		t.Fatalf("expected lazy file Synced=true Cached=false Exists=false before on-demand paste, got %+v", lazyDetailBefore.Files[0])
	}
	if clientB.clipboard.WriteCount() != writesBeforeLazy {
		t.Fatalf("expected no clipboard relay when AutoPrefetchFileMaxMB=0")
	}

	// B 上触发另存为与原格式粘贴：自动按需拉取解密并落盘暂存成功
	saveTarget := filepath.Join(t.TempDir(), "downloaded-spec.pdf")
	if _, err := clientB.hist.SaveItemToPath(ctx, lazyItemID, saveTarget); err != nil {
		t.Fatalf("SaveItemToPath on-demand on B failed: %v", err)
	}
	if savedBytes, err := os.ReadFile(saveTarget); err != nil || !bytes.Equal(savedBytes, lazyBytes) {
		t.Fatalf("on-demand SaveItemToPath bytes mismatch, err=%v", err)
	}
	if err := clientB.hist.PasteItem(ctx, lazyItemID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem on-demand on B failed: %v", err)
	}
	pastedClip, ok := clientB.clipboard.LastWritten()
	if !ok || len(pastedClip.FileURLs) != 1 || filepath.Base(pastedClip.FileURLs[0]) != "lazy-spec.pdf" {
		t.Fatalf("expected staged lazy-spec.pdf written to clipboard on B, got %+v", pastedClip)
	}
}

func TestSyncE2E_QuickPhrases_And_CrossOSSettingsSync(t *testing.T) {
	srv := newSyncTestServer(t)
	macPeer := newDesktopTestClient(t, "mac-peer", "dev-mac-1", gosync.WithTargetOS("darwin"))
	winPeer := newDesktopTestClient(t, "win-peer", "dev-win-1", gosync.WithTargetOS("windows"))

	// 初始化 winPeer 为 Windows 默认快捷键以模拟真实 Windows 客户端
	if _, err := winPeer.cfgMgr.Update(func(c *config.AppConfig) error {
		defWin := config.DefaultConfigForOS("windows")
		c.GlobalShortcut = defWin.GlobalShortcut
		c.QuickPhraseShortcut = defWin.QuickPhraseShortcut
		c.PlainPasteShortcut = defWin.PlainPasteShortcut
		c.PrevTabShortcut = defWin.PrevTabShortcut
		c.NextTabShortcut = defWin.NextTabShortcut
		return nil
	}); err != nil {
		t.Fatalf("init winPeer defaults: %v", err)
	}
	// 清空初始化测试固件产生的本地修改标记，模拟全新安装的 Windows 客户端登录
	_ = winPeer.store.ResetLocalDataForAccountSwitch(context.Background())
	_, _ = winPeer.cfgMgr.Update(func(c *config.AppConfig) error {
		c.DeviceID = "dev-win-1"
		c.DeviceName = "Win Workstation"
		c.LaunchAtLogin = true // 本机独有状态，不应被远端覆盖
		return nil
	})

	ctx := context.Background()

	// 1. Mac 端修改通用主题、Mac 专属快捷键，并创建快捷短语分组与槽位
	if _, err := macPeer.cfgMgr.Update(func(c *config.AppConfig) error {
		c.Theme = "dark"
		c.PopupPosition = "cursor"
		c.QuickPhraseShortcut = "Shift+Super+J"
		c.LaunchAtLogin = false
		return nil
	}); err != nil {
		t.Fatalf("update macPeer config: %v", err)
	}
	grp, err := macPeer.store.CreatePhraseGroup(ctx, "grp-vibe", "Vibe Prompts", 0)
	if err != nil {
		t.Fatalf("CreatePhraseGroup on mac: %v", err)
	}
	if _, err := macPeer.store.UpsertPhraseSlot(ctx, grp.ID, 1, "继续执行", "继续，跑一下单测", 0); err != nil {
		t.Fatalf("UpsertPhraseSlot(1) on mac: %v", err)
	}
	if _, err := macPeer.store.UpsertPhraseSlot(ctx, grp.ID, 10, "提交代码", "生成中文 commit message 并提交", 0); err != nil {
		t.Fatalf("UpsertPhraseSlot(10) on mac: %v", err)
	}

	if _, err := macPeer.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "vibeuser",
		Password:   "vibe-pass-123456",
		DeviceName: "MacBook Pro",
	}); err != nil {
		t.Fatalf("Register macPeer: %v", err)
	}
	if _, err := macPeer.engine.InitVault(ctx, "vibe-vault-key-999"); err != nil {
		t.Fatalf("InitVault macPeer: %v", err)
	}

	if _, err := winPeer.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "vibeuser",
		Password:   "vibe-pass-123456",
		DeviceName: "Win Workstation",
	}); err != nil {
		t.Fatalf("Login winPeer: %v", err)
	}
	if _, err := winPeer.engine.UnlockVault(ctx, "vibe-vault-key-999"); err != nil {
		t.Fatalf("UnlockVault winPeer: %v", err)
	}

	// 2. 验证 Windows 收到快捷短语分组/槽位与通用设置，但保留 Windows 快捷键及本机 LaunchAtLogin
	waitForCondition(t, 5*time.Second, "winPeer receives phrases and common settings without clobbering Win shortcuts", func() bool {
		wCfg := winPeer.cfgMgr.Get()
		if wCfg.Theme != "dark" || wCfg.PopupPosition != "cursor" {
			return false
		}
		groups, gErr := winPeer.store.ListPhraseGroups(ctx)
		if gErr != nil || len(groups) != 1 || groups[0].ID != "grp-vibe" {
			return false
		}
		return groups[0].Slots[0].Title == "继续执行" && groups[0].Slots[9].Title == "提交代码"
	})

	wCfg := winPeer.cfgMgr.Get()
	if wCfg.GlobalShortcut != "Alt+Shift+V" || wCfg.QuickPhraseShortcut != "Alt+Shift+K" {
		t.Fatalf("expected Windows shortcuts preserved, got global=%q phrase=%q", wCfg.GlobalShortcut, wCfg.QuickPhraseShortcut)
	}
	if !wCfg.LaunchAtLogin {
		t.Fatalf("expected local LaunchAtLogin=true preserved on winPeer")
	}

	// 3. 双端离线并发编辑同一分组的不同槽位（Mac 改槽位 2，Win 改槽位 3 + 自定义 Win 快捷键），恢复网络后无损合并
	macPeer.gate.SetOffline(true)
	winPeer.gate.SetOffline(true)

	if _, err := macPeer.store.UpsertPhraseSlot(ctx, "grp-vibe", 2, "先出方案", "先给方案不要写代码", 0); err != nil {
		t.Fatalf("mac offline slot 2: %v", err)
	}
	macPeer.bus.Emit("phrases:changed", map[string]any{"reason": "updated"})

	if _, err := winPeer.store.UpsertPhraseSlot(ctx, "grp-vibe", 3, "查Diff", "检查当前 git diff", 0); err != nil {
		t.Fatalf("win offline slot 3: %v", err)
	}
	winPeer.bus.Emit("phrases:changed", map[string]any{"reason": "updated"})
	if _, err := winPeer.cfgMgr.Update(func(c *config.AppConfig) error {
		c.QuickPhraseShortcut = "Alt+Shift+P"
		return nil
	}); err != nil {
		t.Fatalf("win update shortcut: %v", err)
	}

	macPeer.gate.SetOffline(false)
	winPeer.gate.SetOffline(false)
	_, _ = macPeer.engine.TriggerSyncNow(ctx)
	_, _ = winPeer.engine.TriggerSyncNow(ctx)
	_, _ = macPeer.engine.TriggerSyncNow(ctx)

	waitForCondition(t, 5*time.Second, "concurrent phrase slots merged on both peers and OS shortcuts remain isolated", func() bool {
		mGroups, _ := macPeer.store.ListPhraseGroups(ctx)
		wGroups, _ := winPeer.store.ListPhraseGroups(ctx)
		if len(mGroups) != 1 || len(wGroups) != 1 {
			return false
		}
		return mGroups[0].Slots[1].Title == "先出方案" &&
			mGroups[0].Slots[2].Title == "查Diff" &&
			wGroups[0].Slots[1].Title == "先出方案" &&
			wGroups[0].Slots[2].Title == "查Diff"
	})

	if macPeer.cfgMgr.Get().QuickPhraseShortcut != "Shift+Super+J" {
		t.Fatalf("expected Mac shortcut preserved as Shift+Super+J, got %q", macPeer.cfgMgr.Get().QuickPhraseShortcut)
	}
	if winPeer.cfgMgr.Get().QuickPhraseShortcut != "Alt+Shift+P" {
		t.Fatalf("expected Win shortcut preserved as Alt+Shift+P, got %q", winPeer.cfgMgr.Get().QuickPhraseShortcut)
	}
}

func TestSyncE2E_LegacyPhrasesAndIndependentSlotWrites(t *testing.T) {
	ctx := context.Background()
	srv := newSyncTestServer(t)
	a := setupDesktopTestClient(t, "A", "dev-a", false)
	b := setupDesktopTestClient(t, "B", "dev-b", false)
	auth := model.SyncAuthInput{ServerURL: srv.httpSrv.URL, Username: "phrases", Password: "password-12345", DeviceName: "A"}
	if _, err := a.engine.Register(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engine.InitVault(ctx, "test-vault"); err != nil {
		t.Fatal(err)
	}
	auth.DeviceName = "B"
	if _, err := b.engine.Login(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if _, err := b.engine.UnlockVault(ctx, "test-vault"); err != nil {
		t.Fatal(err)
	}
	syncNow := func(c *desktopTestClient) {
		t.Helper()
		if _, err := c.engine.TriggerSyncNow(ctx); err != nil {
			t.Fatalf("sync %s: %v", c.name, err)
		}
	}
	if err := a.hist.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeText, PlainText: "unrelated clipboard item"}); err != nil {
		t.Fatal(err)
	}
	syncNow(a)
	syncNow(b)
	syncNow(a)

	// The workers are idle between manual cycles. Seed a pre-upgrade file and
	// reopen it through the real migration with an already-completed binding.
	upgrade := func(c *desktopTestClient, fixture string) {
		t.Helper()
		path := filepath.Join(c.rootDir, "clipgear.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec(fixture); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`DELETE FROM sync_meta WHERE key = 'phrase_replay_after'`); err != nil {
			t.Fatal(err)
		}
		migrated, err := store.OpenSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		defer migrated.Close()
		binding, err := migrated.GetSyncBinding(ctx)
		if err != nil || !binding.InitialSyncDone || binding.LastPulledSeq <= 0 || binding.PhraseReplayAfter == nil {
			t.Fatalf("expected historical phrase replay on %s: %+v %v", c.name, binding, err)
		}
	}
	if _, err := a.store.ListPhraseGroups(ctx); err != nil {
		t.Fatal(err)
	}
	upgrade(a, `
		UPDATE phrase_groups SET updated_at = 100 WHERE id = 'default';
		ALTER TABLE phrase_slots DROP COLUMN entry_id;
		ALTER TABLE phrase_slots DROP COLUMN replaces_entry_id;
		INSERT INTO phrase_slots(group_id, slot_num, title, content, created_at, updated_at, origin_device_id)
		VALUES ('default', 1, 'first', 'A1', 101, 101, ''), ('default', 2, '', 'A2', 102, 102, 'dev-a'),
		       ('default', 3, '', 'A3', 103, 103, 'dev-a');`)
	groups, err := b.hist.ListPhraseGroups(ctx)
	if err != nil || len(groups) != 1 {
		t.Fatalf("B groups: %+v %v", groups, err)
	}
	for i, val := range []string{"B1", "B2"} {
		empty := groups[0].Slots[i]
		if empty.Content != "" {
			t.Fatal("expected B to see an empty slot")
		}
		if _, err := b.hist.UpsertPhraseSlot(ctx, empty.GroupID, empty.SlotNum, "", val, empty); err != nil {
			t.Fatal(err)
		}
	}
	syncNow(b) // B publishes before A's legacy phrases have ever been uploaded.
	syncNow(a)
	syncNow(b)
	syncNow(a)
	contents := func(c *desktopTestClient) map[string]string {
		t.Helper()
		groups, err := c.hist.ListPhraseGroups(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, g := range groups {
			for _, slot := range g.Slots {
				if slot.Content != "" {
					if _, dup := out[slot.Content]; dup {
						t.Fatalf("duplicate %s on %s", slot.Content, c.name)
					}
					out[slot.Content] = syncproto.MakePhraseSlotEntityID(g.ID, slot.SlotNum)
				}
			}
		}
		return out
	}
	want := contents(a)
	if len(want) != 5 || want["B1"] != "default:1" || want["B2"] != "default:2" || want["A3"] != "default:3" ||
		!strings.HasPrefix(want["A1"], "recovered-") || !strings.HasPrefix(want["A2"], "recovered-") || !maps.Equal(want, contents(b)) {
		t.Fatalf("expected five accessible phrases on each peer: A=%v B=%v", want, contents(b))
	}

	// Simulate a receiver that advanced its shared cursor without applying
	// phrases. Nothing local can seed the repair, including its own B1/B2.
	upgrade(b, `DELETE FROM phrase_slots; DELETE FROM phrase_groups; DELETE FROM clip_items;`)
	writes := b.clipboard.WriteCount()
	syncNow(b)
	syncNow(b)
	items, err := b.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(items.Items) != 0 || b.clipboard.WriteCount() != writes || !maps.Equal(want, contents(b)) {
		t.Fatalf("phrase-only replay: %v, items=%+v err=%v", contents(b), items, err)
	}
	binding, err := b.store.GetSyncBinding(ctx)
	if err != nil || binding.PhraseReplayAfter != nil {
		t.Fatalf("replay still pending: %+v %v", binding, err)
	}

	// Concurrent pushes with identical millisecond timestamps still preserve
	// both creations. Repeated delivery must agree on the recovery address.
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, peer := range []*desktopTestClient{a, b} {
		if _, err := peer.store.UpsertPhraseSlot(ctx, "default", 4, "", peer.name+"4", 400); err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			_, err := peer.engine.TriggerSyncNow(ctx)
			results <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	syncNow(a)
	syncNow(b)
	syncNow(a)
	converged := contents(b)
	if len(converged) != 7 || converged["B4"] != "default:4" || !strings.HasPrefix(converged["A4"], "recovered-") || !maps.Equal(converged, contents(a)) {
		t.Fatalf("concurrent writes: A=%v B=%v", contents(a), converged)
	}
}

func TestSyncE2E_SameAccountServerURLSwitch_BareLANIP_AndDistinctServerGuard(t *testing.T) {
	ctx := context.Background()
	srv := newSyncTestServer(t)
	// 为同一后端实例额外启动第二个 HTTP 监听端口，模拟家庭 NAS 同时拥有公网入口与局域网 IP:Port 直连入口
	lanSrv := httptest.NewServer(srv.apiSrv.Handler())
	t.Cleanup(lanSrv.Close)
	bareLANAddr := strings.TrimPrefix(lanSrv.URL, "http://") // 例如 "127.0.0.1:54321"（无 http:// 协议头）

	// 另启一套完全独立的第二服务端，用于验证同名但不同 UserID 账号绝不误合并
	independentSrv := newSyncTestServer(t)

	clientDesktop := newDesktopTestClient(t, "HomeDesktop", "dev-home-pc")
	clientLaptop := newDesktopTestClient(t, "MobileLaptop", "dev-laptop")
	srcApp := platform.AppInfo{BundleID: "com.apple.TextEdit", Name: "TextEdit"}

	// 1. 台式机初始通过公网入口注册并初始化保险库，写入一条剪贴板记录
	regSt, err := clientDesktop.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "dengni",
		Password:   "login-secret-123",
		DeviceName: "Home Desktop",
	})
	if err != nil {
		t.Fatalf("Register desktop: %v", err)
	}
	userID := regSt.UserID
	if _, err := clientDesktop.engine.InitVault(ctx, "vault-master-pw"); err != nil {
		t.Fatalf("InitVault desktop: %v", err)
	}
	if err := clientDesktop.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "clip-before-lan-switch",
		SourceApp:   srcApp,
	}); err != nil {
		t.Fatalf("Ingest initial clip: %v", err)
	}
	if _, err := clientDesktop.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow initial: %v", err)
	}

	// 笔记本始终通过原公网地址连接同一账号
	if _, err := clientLaptop.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "dengni",
		Password:   "login-secret-123",
		DeviceName: "Mobile Laptop",
	}); err != nil {
		t.Fatalf("Login laptop: %v", err)
	}
	if _, err := clientLaptop.engine.UnlockVault(ctx, "vault-master-pw"); err != nil {
		t.Fatalf("UnlockVault laptop: %v", err)
	}

	// 2. 若在线尝试切换到另一台不认识当前设备会话的独立服务端，必须拒绝且不破坏现有连接与凭据
	if _, err := clientDesktop.engine.UpdateServerURL(ctx, independentSrv.httpSrv.URL); err == nil {
		t.Fatal("expected UpdateServerURL to independent server to fail")
	}
	if curCfg := clientDesktop.cfgMgr.Get(); curCfg.SyncServerURL != srv.httpSrv.URL {
		t.Fatalf("expected SyncServerURL unchanged after failed switch, got %q", curCfg.SyncServerURL)
	}

	// 3. 在线无损切换到裸局域网 IP:Port（不带 http://）：免密码、不清空本地历史、保留游标与已解锁保险库并自动重连 WebSocket
	bindingBefore, _ := clientDesktop.store.GetSyncBinding(ctx)
	switchedSt, err := clientDesktop.engine.UpdateServerURL(ctx, bareLANAddr)
	if err != nil {
		t.Fatalf("UpdateServerURL(bareLANAddr=%q) error = %v", bareLANAddr, err)
	}
	if switchedSt.ServerURL != lanSrv.URL || (switchedSt.State != model.SyncStateIdle && switchedSt.State != model.SyncStateSyncing) {
		t.Fatalf("expected normalized serverUrl=%q & active unlocked state (idle/syncing), got %+v", lanSrv.URL, switchedSt)
	}
	bindingAfter, _ := clientDesktop.store.GetSyncBinding(ctx)
	if bindingAfter.BoundServerURL != lanSrv.URL || bindingAfter.LastPulledSeq < bindingBefore.LastPulledSeq {
		t.Fatalf("expected BoundServerURL=%q and cursor preserved (>= %d), got %+v", lanSrv.URL, bindingBefore.LastPulledSeq, bindingAfter)
	}
	// 旧地址钥匙串条目已清理，新地址钥匙串条目已就位
	if _, oldErr := clientDesktop.mockPlat.GetSecret(platform.FormatCredentialAccount(srv.httpSrv.URL, userID)); !errors.Is(oldErr, platform.ErrSecretNotFound) {
		t.Fatalf("expected old server credential cleaned up, got err=%v", oldErr)
	}
	if _, newErr := clientDesktop.mockPlat.GetSecret(platform.FormatCredentialAccount(lanSrv.URL, userID)); newErr != nil {
		t.Fatalf("expected new LAN server credential persisted, got err=%v", newErr)
	}

	// 验证台式机（走局域网入口）与笔记本（走公网入口）双向实时同步完全正常
	if err := clientLaptop.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "from-laptop-via-public",
		SourceApp:   srcApp,
	}); err != nil {
		t.Fatalf("Ingest on laptop: %v", err)
	}
	waitForCondition(t, 5*time.Second, "desktop on LAN URL receives clip pushed by laptop on public URL", func() bool {
		res, lErr := clientDesktop.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "from-laptop-via-public", Limit: 10})
		return lErr == nil && len(res.Items) == 1
	})

	// 4. 退登后换回原公网地址登录同一账号 vs 登录独立服务端上的同名不同 UserID 账号
	if _, err := clientDesktop.engine.Logout(ctx); err != nil {
		t.Fatalf("Logout desktop: %v", err)
	}
	// 退登期间本地新增一条剪贴板记录，验证换地址登录同一账号时不会被清空且能同步上云
	if err := clientDesktop.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "offline-clip-kept-across-url-change",
		SourceApp:   srcApp,
	}); err != nil {
		t.Fatalf("Ingest offline clip: %v", err)
	}

	// 同用户名仅地址改变时 CheckAccountSwitch 不提前弹黄框拦截
	swSameUser, err := clientDesktop.engine.CheckAccountSwitch(ctx, srv.httpSrv.URL, "dengni")
	if err != nil || swSameUser.NeedsConfirm {
		t.Fatalf("expected NeedsConfirm=false for same username across URL change, got (%+v, %v)", swSameUser, err)
	}

	// 在另一台独立服务端注册同名账号 "dengni"（生成不同的 UserID）：未传 ClearLocalOnSwitch 时必须被真实 UserID 核验拦截！
	otherPeer := newDesktopTestClient(t, "OtherSeed", "dev-other-seed")
	if _, err := otherPeer.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  independentSrv.httpSrv.URL,
		Username:   "dengni",
		Password:   "other-pass-999",
		DeviceName: "Other Seed",
	}); err != nil {
		t.Fatalf("seed same-named user on independentSrv: %v", err)
	}
	if _, err := clientDesktop.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:          independentSrv.httpSrv.URL,
		Username:           "dengni",
		Password:           "other-pass-999",
		ClearLocalOnSwitch: false,
	}); !errors.Is(err, gosync.ErrAccountSwitchConfirmRequired) {
		t.Fatalf("expected ErrAccountSwitchConfirmRequired for same-username different-UserID server, got %v", err)
	}

	// 登录回同一服务端（原公网地址，UserID 一致）：无需 ClearLocalOnSwitch，本地全部记录完好保留
	reloginSt, err := clientDesktop.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:          srv.httpSrv.URL,
		Username:           "dengni",
		Password:           "login-secret-123",
		ClearLocalOnSwitch: false,
	})
	if err != nil {
		t.Fatalf("Login same account on original URL without ClearLocalOnSwitch: %v", err)
	}
	if reloginSt.UserID != userID {
		t.Fatalf("unexpected userID %q", reloginSt.UserID)
	}
	if _, err := clientDesktop.engine.UnlockVault(ctx, "vault-master-pw"); err != nil {
		t.Fatalf("UnlockVault after relogin: %v", err)
	}
	waitForCondition(t, 5*time.Second, "offline clip preserved across URL switch syncs to laptop", func() bool {
		res, lErr := clientLaptop.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "offline-clip-kept-across-url-change", Limit: 10})
		return lErr == nil && len(res.Items) == 1
	})
}
