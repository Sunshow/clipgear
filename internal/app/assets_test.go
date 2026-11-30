package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func TestAssetMiddleware_ImmutableCache_DefaultIcon_AndPathTraversalGuard(t *testing.T) {
	tmp := t.TempDir()
	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	hash, _, err := blobMgr.PutBytes([]byte("raw-binary-content"))
	if err != nil {
		t.Fatalf("PutBytes() error = %v", err)
	}

	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("spa-index"))
	})
	handler := app.NewLocalAssetMiddleware(blobMgr, fallback)

	// 1. 合法 blob 请求返回二进制内容与 immutable 强缓存头
	recBlob := httptest.NewRecorder()
	handler.ServeHTTP(recBlob, httptest.NewRequest(http.MethodGet, "/local-assets/blob/"+hash, nil))
	if recBlob.Code != http.StatusOK || !strings.Contains(recBlob.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected 200 with immutable header, got code=%d cc=%q", recBlob.Code, recBlob.Header().Get("Cache-Control"))
	}
	if recBlob.Body.String() != "raw-binary-content" {
		t.Fatalf("unexpected blob body: %q", recBlob.Body.String())
	}

	// 2. 尚未缓存的合法 BundleID 图标请求自动回退内置默认 SVG
	recIcon := httptest.NewRecorder()
	handler.ServeHTTP(recIcon, httptest.NewRequest(http.MethodGet, "/local-assets/icon/com.unknown.app", nil))
	if recIcon.Code != http.StatusOK || !strings.Contains(recIcon.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("expected SVG fallback icon, got code=%d ct=%q", recIcon.Code, recIcon.Header().Get("Content-Type"))
	}

	// 3. 目录穿越或非法哈希严格返回 400
	for _, badPath := range []string{
		"/local-assets/blob/../../etc/passwd",
		"/local-assets/thumb/not-a-sha256",
		"/local-assets/icon/..%2Fsecret",
	} {
		recBad := httptest.NewRecorder()
		handler.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, badPath, nil))
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %q, got %d", badPath, recBad.Code)
		}
	}

	// 4. 非 /local-assets/ 请求透传给前端 SPA fallback
	recSPA := httptest.NewRecorder()
	handler.ServeHTTP(recSPA, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if recSPA.Body.String() != "spa-index" {
		t.Fatalf("expected fallback handler invoked")
	}
}

func TestAssetMiddleware_Thumbs_CachedIcon_Methods_AndMissingAssets(t *testing.T) {
	tmp := t.TempDir()
	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	img.SetNRGBA(4, 4, color.NRGBA{R: 10, G: 132, B: 255, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}

	imgMeta, err := blobMgr.SaveNormalizedImage(pngBuf.Bytes())
	if err != nil {
		t.Fatalf("SaveNormalizedImage() error = %v", err)
	}
	if _, err := blobMgr.GenerateThumbnail(imgMeta.BlobHash, 240); err != nil {
		t.Fatalf("GenerateThumbnail() error = %v", err)
	}
	if _, err := blobMgr.SaveAppIcon("com.apple.Terminal", pngBuf.Bytes()); err != nil {
		t.Fatalf("SaveAppIcon() error = %v", err)
	}

	handler := app.NewLocalAssetMiddleware(blobMgr, nil)

	// 1. 已生成的缩略图返回 PNG 与 immutable 缓存头
	recThumb := httptest.NewRecorder()
	handler.ServeHTTP(recThumb, httptest.NewRequest(http.MethodGet, "/local-assets/thumb/"+imgMeta.BlobHash, nil))
	if recThumb.Code != http.StatusOK || !strings.Contains(recThumb.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected 200 immutable thumb, got code=%d cc=%q", recThumb.Code, recThumb.Header().Get("Cache-Control"))
	}
	if !strings.Contains(recThumb.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("expected image/png content-type, got %q", recThumb.Header().Get("Content-Type"))
	}

	// 2. 已缓存的 App 图标返回 PNG 与 86400s 缓存头
	recCachedIcon := httptest.NewRecorder()
	handler.ServeHTTP(recCachedIcon, httptest.NewRequest(http.MethodGet, "/local-assets/icon/com.apple.Terminal", nil))
	if recCachedIcon.Code != http.StatusOK || !strings.Contains(recCachedIcon.Header().Get("Cache-Control"), "max-age=86400") {
		t.Fatalf("expected cached icon 200 max-age=86400, got code=%d cc=%q", recCachedIcon.Code, recCachedIcon.Header().Get("Cache-Control"))
	}

	// 3. HEAD 请求默认 SVG 图标不返回响应体
	recHead := httptest.NewRecorder()
	handler.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/local-assets/icon/com.missing.app", nil))
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 {
		t.Fatalf("expected HEAD 200 with empty body, got code=%d len=%d", recHead.Code, recHead.Body.Len())
	}

	// 4. 非法 HTTP 方法返回 405
	recPost := httptest.NewRecorder()
	handler.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/local-assets/blob/"+imgMeta.BlobHash, nil))
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", recPost.Code)
	}

	// 5. 合法但不存在的哈希返回 404
	missingHash := strings.Repeat("a", 64)
	for _, p := range []string{"/local-assets/blob/" + missingHash, "/local-assets/thumb/" + missingHash} {
		rec404 := httptest.NewRecorder()
		handler.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, p, nil))
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for missing %q, got %d", p, rec404.Code)
		}
	}

	// 6. 未知资源类别与空键返回 400，无 fallback 时非资产路径返回 404
	for _, p := range []string{"/local-assets/unknown/abc", "/local-assets/blob/"} {
		rec400 := httptest.NewRecorder()
		handler.ServeHTTP(rec400, httptest.NewRequest(http.MethodGet, p, nil))
		if rec400.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %q, got %d", p, rec400.Code)
		}
	}
	recNilNext := httptest.NewRecorder()
	handler.ServeHTTP(recNilNext, httptest.NewRequest(http.MethodGet, "/other", nil))
	if recNilNext.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when next handler is nil, got %d", recNilNext.Code)
	}
}

type mockWinCtrl struct {
	mu          sync.Mutex
	hideCount   int
	openSetCnt  int
	ctxMenuOpen bool
	quitCount   int
	rebindErr   error
	lastOldSc   string
	lastNewSc   string
}

func (m *mockWinCtrl) HidePopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hideCount++
}

func (m *mockWinCtrl) OpenSettings() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.openSetCnt++
}

func (m *mockWinCtrl) SetContextMenuOpen(open bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctxMenuOpen = open
}

func (m *mockWinCtrl) RebindGlobalShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldSc = oldShortcut
	m.lastNewSc = newShortcut
	return m.rebindErr
}

func (m *mockWinCtrl) Quit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quitCount++
}

type mockEvent struct {
	name    string
	payload any
}

type mockEmitter struct {
	mu     sync.Mutex
	events []mockEvent
}

func (e *mockEmitter) Emit(name string, payload any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, mockEvent{name: name, payload: payload})
}

func (e *mockEmitter) countByName(name string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, ev := range e.events {
		if ev.name == name {
			n++
		}
	}
	return n
}

type launchErrPlatform struct {
	*platform.MockPlatform
	launchErr       error
	openedAXSetting int
}

func (p *launchErrPlatform) SetLaunchAtLogin(_ bool) error {
	return p.launchErr
}

func (p *launchErrPlatform) OpenAccessibilitySettings() error {
	p.openedAXSetting++
	return nil
}

func TestClipGearBinding_FacadeWorkflows_AndConfigGuards(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	plat := &launchErrPlatform{
		MockPlatform: platform.NewMockPlatform(),
		launchErr:    errors.New("not in signed app bundle"),
	}
	emitter := &mockEmitter{}
	winCtrl := &mockWinCtrl{}
	svc := history.NewService(cfgMgr, st, blobMgr, plat, plat, plat, emitter)
	defer svc.Wait()
	binding := app.NewClipGearBinding(tmp, cfgMgr, svc, plat, winCtrl, emitter)

	// 入库一条测试记录并通过 Binding 读写、置顶、分组、粘贴
	if err := svc.Ingest(context.Background(), capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "binding-hello",
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.Terminal", Name: "Terminal"},
	}); err != nil {
		t.Fatalf("Ingest() error = %v", err)
	}

	res, err := binding.ListItems(model.ListQuery{Filter: model.FilterAll, Limit: 10, IncludeTotal: true})
	if err != nil || len(res.Items) != 1 {
		t.Fatalf("ListItems() unexpected result: %+v, err=%v", res, err)
	}
	itemID := res.Items[0].ID

	detail, err := binding.UpdateItemText(itemID, "https://example.com")
	if err != nil || detail.PrimaryType != model.TypeLink {
		t.Fatalf("UpdateItemText() expected link reclassification, got %+v, err=%v", detail, err)
	}
	if gotDetail, err := binding.GetItemDetail(itemID); err != nil || gotDetail.PlainText != "https://example.com" {
		t.Fatalf("GetItemDetail() unexpected: %+v, err=%v", gotDetail, err)
	}

	col, err := binding.CreateCollection("常用链接")
	if err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	if err := binding.RenameCollection(col.ID, "核心链接"); err != nil {
		t.Fatalf("RenameCollection() error = %v", err)
	}
	if err := binding.SetItemCollections(itemID, []string{col.ID}); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}
	cols, err := binding.ListCollections()
	if err != nil || len(cols) != 1 || cols[0].Name != "核心链接" || cols[0].ItemCount != 1 {
		t.Fatalf("ListCollections() unexpected: %+v, err=%v", cols, err)
	}

	// PasteItem 先隐藏悬浮窗；若粘贴不存在条目则发送 app:toast
	if err := binding.PasteItem(itemID, model.PastePlainText); err != nil {
		t.Fatalf("PasteItem() error = %v", err)
	}
	if winCtrl.hideCount != 1 {
		t.Fatalf("expected HidePopup called once on PasteItem, got %d", winCtrl.hideCount)
	}
	if err := binding.PasteItem("non-existent-id", model.PasteOriginal); err == nil {
		t.Fatal("expected PasteItem error for missing item")
	}
	if emitter.countByName("app:toast") == 0 {
		t.Fatal("expected app:toast emitted on PasteItem failure")
	}

	// UpdateConfig：快捷键冲突时阻断保存并保持原配置不变
	origCfg := binding.GetConfig()
	winCtrl.rebindErr = errors.New("shortcut occupied")
	conflictAttempt := origCfg
	conflictAttempt.GlobalShortcut = "Alt+Space"
	returnedCfg, err := binding.UpdateConfig(conflictAttempt)
	if err == nil || returnedCfg.GlobalShortcut != origCfg.GlobalShortcut || binding.GetConfig().GlobalShortcut != origCfg.GlobalShortcut {
		t.Fatalf("expected shortcut conflict to preserve previous shortcut, got %+v, err=%v", returnedCfg, err)
	}

	// UpdateConfig：快捷键重绑成功 + LaunchAtLogin 失败时发出 warn toast 且保留 DeviceID
	winCtrl.rebindErr = nil
	toastBefore := emitter.countByName("app:toast")
	validNext := origCfg
	validNext.GlobalShortcut = "Ctrl+Shift+V"
	validNext.LaunchAtLogin = true
	validNext.DeviceID = "tampered-device-id"
	savedCfg, err := binding.UpdateConfig(validNext)
	if err != nil {
		t.Fatalf("UpdateConfig() unexpected error = %v", err)
	}
	if savedCfg.DeviceID != origCfg.DeviceID || savedCfg.GlobalShortcut != "Ctrl+Shift+V" {
		t.Fatalf("expected DeviceID preserved and shortcut updated, got %+v", savedCfg)
	}
	if emitter.countByName("app:toast") <= toastBefore {
		t.Fatal("expected warn toast when SetLaunchAtLogin returns error")
	}

	if pausedCfg, err := binding.SetPauseCapture(true); err != nil || !pausedCfg.PauseCapture {
		t.Fatalf("SetPauseCapture(true) failed: %+v, err=%v", pausedCfg, err)
	}

	// 窗口控制与权限探测（此前两次 PasteItem 已各调用一次 HidePopup，此处再调用一次共 3 次）
	binding.HidePopup()
	binding.OpenSettingsWindow()
	binding.SetContextMenuOpen(true)
	binding.QuitApp()
	if winCtrl.hideCount != 3 || winCtrl.openSetCnt != 1 || !winCtrl.ctxMenuOpen || winCtrl.quitCount != 1 {
		t.Fatalf("unexpected window controller state: %+v", winCtrl)
	}

	plat.SetAccessibilityTrusted(false)
	if binding.GetAccessibilityStatus() {
		t.Fatal("expected accessibility status false")
	}
	if binding.RequestAccessibilityPermission() || plat.openedAXSetting != 1 {
		t.Fatalf("expected RequestAccessibilityPermission false and settings opened once, got %d", plat.openedAXSetting)
	}

	// 统计、最近来源应用、压测与清理
	if apps, err := binding.ListRecentSourceApps(); err != nil || len(apps) != 1 {
		t.Fatalf("ListRecentSourceApps() unexpected: %+v, err=%v", apps, err)
	}
	if report, err := binding.RunBenchmark(20); err != nil || report.GeneratedCount != 20 {
		t.Fatalf("RunBenchmark() unexpected: %+v, err=%v", report, err)
	}
	if stats, err := binding.GetStorageStats(); err != nil || stats.BenchmarkItems != 20 {
		t.Fatalf("GetStorageStats() unexpected: %+v, err=%v", stats, err)
	}
	if cleared, err := binding.ClearBenchmarkData(); err != nil || cleared != 20 {
		t.Fatalf("ClearBenchmarkData() unexpected: %d, err=%v", cleared, err)
	}
	if err := binding.RunMaintenanceNow(); err != nil {
		t.Fatalf("RunMaintenanceNow() error = %v", err)
	}
	if err := binding.DeleteCollection(col.ID); err != nil {
		t.Fatalf("DeleteCollection() error = %v", err)
	}
	if err := binding.SetPinned(itemID, false); err != nil {
		t.Fatalf("SetPinned() error = %v", err)
	}
	if clearedHist, err := binding.ClearUnprotectedHistory(); err != nil || clearedHist != 1 {
		t.Fatalf("ClearUnprotectedHistory() expected 1, got %d, err=%v", clearedHist, err)
	}
}

func TestAssetMiddleware_RemoteBlobFallback(t *testing.T) {
	tmp := t.TempDir()
	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	remotePayload := []byte("remote-on-demand-asset-bytes")
	sum := sha256.Sum256(remotePayload)
	validHash := hex.EncodeToString(sum[:])
	failHash := strings.Repeat("f", 64)

	var remoteCalls atomic.Int32
	blobMgr.SetRemoteProvider(blob.RemoteBlobProviderFunc(func(_ context.Context, plainSHA256 string) ([]byte, error) {
		remoteCalls.Add(1)
		if plainSHA256 == validHash {
			return remotePayload, nil
		}
		return nil, errors.New("network unreachable")
	}))

	if _, err := os.Stat(blobMgr.BlobPath(validHash)); !os.IsNotExist(err) {
		t.Fatalf("expected blob absent before HTTP request, stat err=%v", err)
	}

	handler := app.NewLocalAssetMiddleware(blobMgr, nil)

	// 1. 本地缺失但远端可拉取：返回 200 OK + immutable 缓存头 + 完整内容，且落盘缓存
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, "/local-assets/blob/"+validHash, nil))
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected 200 OK with immutable Cache-Control, got code=%d cc=%q", recOK.Code, recOK.Header().Get("Cache-Control"))
	}
	if !bytes.Equal(recOK.Body.Bytes(), remotePayload) {
		t.Fatalf("unexpected fetched blob body: %q", recOK.Body.String())
	}
	if got := remoteCalls.Load(); got != 1 {
		t.Fatalf("expected 1 remote fetch call, got %d", got)
	}

	// 再次请求命中本地磁盘，不再触发远端拉取
	recCached := httptest.NewRecorder()
	handler.ServeHTTP(recCached, httptest.NewRequest(http.MethodGet, "/local-assets/blob/"+validHash, nil))
	if recCached.Code != http.StatusOK || remoteCalls.Load() != 1 {
		t.Fatalf("expected cached hit without extra remote call, code=%d calls=%d", recCached.Code, remoteCalls.Load())
	}

	// 2. 本地缺失且远端拉取失败：返回 404
	recFail := httptest.NewRecorder()
	handler.ServeHTTP(recFail, httptest.NewRequest(http.MethodGet, "/local-assets/blob/"+failHash, nil))
	if recFail.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when remote fetch fails, got %d", recFail.Code)
	}
	if strings.Contains(recFail.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected 404 response not marked immutable, got %q", recFail.Header().Get("Cache-Control"))
	}
}
