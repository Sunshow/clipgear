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
	"runtime"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"

	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/internal/sync"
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

	// 5. /local-assets/env/platform.js 同步注入真实 runtime.GOOS，防止 Linux WebKitGTK 伪装 macOS UA
	recEnv := httptest.NewRecorder()
	handler.ServeHTTP(recEnv, httptest.NewRequest(http.MethodGet, "/local-assets/env/platform.js", nil))
	if recEnv.Code != http.StatusOK || !strings.Contains(recEnv.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("expected 200 javascript for platform.js, got code=%d ct=%q", recEnv.Code, recEnv.Header().Get("Content-Type"))
	}
	wantSnippet := `window.__CLIPGEAR_PLATFORM__ = "` + runtime.GOOS + `";`
	if !strings.Contains(recEnv.Body.String(), wantSnippet) {
		t.Fatalf("platform.js body = %q, want %q", recEnv.Body.String(), wantSnippet)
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
	mu               stdsync.Mutex
	hideCount        int
	hideScreenshotCn int
	triggerScCount   int
	hideColorPickCn  int
	triggerCpCount   int
	restartCount     int
	openSetCnt       int
	lastTab          string
	pendingTab       string
	ctxMenuOpen      bool
	quitCount        int
	rebindErr        error
	rebindScErr      error
	rebindCpErr      error
	rebindKaErr      error
	lastOldSc        string
	lastNewSc        string
	lastOldShotSc    string
	lastNewShotSc    string
	lastOldPickSc    string
	lastNewPickSc    string
	lastOldAwakeSc   string
	lastNewAwakeSc   string
	lastOldPhraseSc  string
	lastNewPhraseSc  string
	rebindPhraseErr  error
	showPhrasesCount int
	hidePhrasesCount int
	showScratchCount int
	hideScratchCount int
	popupPinned      bool
	scratchPinned    bool
	lastOldScratchSc string
	lastNewScratchSc string
	rebindScratchErr error
	saveFilePath      string
	selectDirPath     string
	saveDialogErr     error
	lastDefaultFile   string
	resetPermServices []string
	winBoundShortcuts map[model.WindowAction]string
	rebindWinErrFor   map[model.WindowAction]error
}

func (m *mockWinCtrl) HidePopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.popupPinned = false
	m.hideCount++
}

func (m *mockWinCtrl) SetPopupPinned(pinned bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.popupPinned = pinned
}

func (m *mockWinCtrl) IsPopupPinned() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.popupPinned
}

func (m *mockWinCtrl) StartPopupDrag() {}

func (m *mockWinCtrl) ResetPopupPosition() {}

func (m *mockWinCtrl) ShowPhrasesPopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.showPhrasesCount++
}

func (m *mockWinCtrl) HidePhrasesPopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hidePhrasesCount++
}

func (m *mockWinCtrl) TogglePhrasesPopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.showPhrasesCount++
}

func (m *mockWinCtrl) StartPhrasesDrag() {}

func (m *mockWinCtrl) ResetPhrasesPosition() {}

func (m *mockWinCtrl) ShowScratchpadPopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.showScratchCount++
}

func (m *mockWinCtrl) HideScratchpadPopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scratchPinned = false
	m.hideScratchCount++
}

func (m *mockWinCtrl) ToggleScratchpadPopup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.showScratchCount++
}

func (m *mockWinCtrl) SetScratchpadPinned(pinned bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scratchPinned = pinned
}

func (m *mockWinCtrl) StartScratchpadDrag() {}

func (m *mockWinCtrl) ResetScratchpadPosition() {}

func (m *mockWinCtrl) HideScreenshotOverlay() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hideScreenshotCn++
}

func (m *mockWinCtrl) TriggerScreenshotFromUI() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.triggerScCount++
	return nil
}

func (m *mockWinCtrl) HideColorPickerOverlay() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hideColorPickCn++
}

func (m *mockWinCtrl) TriggerColorPickerFromUI() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.triggerCpCount++
	return nil
}

func (m *mockWinCtrl) RestartApp() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.restartCount++
	return nil
}

func (m *mockWinCtrl) ResetPermissionAndRestart(service string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetPermServices = append(m.resetPermServices, service)
	return nil
}

func (m *mockWinCtrl) OpenSettings() {
	m.OpenSettingsTab("general")
}

func (m *mockWinCtrl) OpenSettingsTab(tab string) {
	target := strings.TrimSpace(tab)
	if target == "" {
		target = "general"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.openSetCnt++
	m.lastTab = target
	m.pendingTab = target
}

func (m *mockWinCtrl) ConsumePendingSettingsTab() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.pendingTab
	m.pendingTab = ""
	return t
}

func (m *mockWinCtrl) SetContextMenuOpen(open bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctxMenuOpen = open
}

func (m *mockWinCtrl) SetShortcutRecording(_ bool) {}

func (m *mockWinCtrl) PromptSaveFile(defaultFilename string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastDefaultFile = defaultFilename
	if m.saveFilePath != "" || m.saveDialogErr != nil {
		return m.saveFilePath, m.saveDialogErr
	}
	return "", nil
}

func (m *mockWinCtrl) PromptSelectDirectory(_ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.selectDirPath != "" || m.saveDialogErr != nil {
		return m.selectDirPath, m.saveDialogErr
	}
	return "", nil
}

func (m *mockWinCtrl) RebindGlobalShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldSc = oldShortcut
	m.lastNewSc = newShortcut
	return m.rebindErr
}

func (m *mockWinCtrl) RebindScreenshotShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldShotSc = oldShortcut
	m.lastNewShotSc = newShortcut
	return m.rebindScErr
}

func (m *mockWinCtrl) RebindColorPickerShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldPickSc = oldShortcut
	m.lastNewPickSc = newShortcut
	return m.rebindCpErr
}

func (m *mockWinCtrl) RebindKeepAwakeShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldAwakeSc = oldShortcut
	m.lastNewAwakeSc = newShortcut
	return m.rebindKaErr
}

func (m *mockWinCtrl) RebindQuickPhraseShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldPhraseSc = oldShortcut
	m.lastNewPhraseSc = newShortcut
	return m.rebindPhraseErr
}

func (m *mockWinCtrl) RebindScratchpadShortcut(oldShortcut, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOldScratchSc = oldShortcut
	m.lastNewScratchSc = newShortcut
	return m.rebindScratchErr
}

func (m *mockWinCtrl) RebindWindowActionShortcut(action model.WindowAction, _ string, newShortcut string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rebindWinErrFor != nil {
		if err, ok := m.rebindWinErrFor[action]; ok && err != nil {
			return err
		}
	}
	if m.winBoundShortcuts == nil {
		m.winBoundShortcuts = make(map[model.WindowAction]string)
	}
	if newShortcut == "" {
		delete(m.winBoundShortcuts, action)
	} else {
		m.winBoundShortcuts[action] = newShortcut
	}
	return nil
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
	mu     stdsync.Mutex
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
	resetAXCount    int
	openedSCSetting int
	resetSCCount    int
}

func (p *launchErrPlatform) SetLaunchAtLogin(_ bool) error {
	return p.launchErr
}

func (p *launchErrPlatform) OpenAccessibilitySettings() error {
	p.openedAXSetting++
	return nil
}

func (p *launchErrPlatform) ResetAccessibilityPermission() error {
	p.resetAXCount++
	return nil
}

func (p *launchErrPlatform) OpenScreenCaptureSettings() error {
	p.openedSCSetting++
	return nil
}

func (p *launchErrPlatform) ResetScreenCapturePermission() error {
	p.resetSCCount++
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
	// 钉住剪贴板浮窗后执行粘贴：保持浮窗不消失（不触发 HidePopup），取消钉住后恢复默认
	binding.SetPopupPinned(true)
	if !winCtrl.IsPopupPinned() {
		t.Fatal("expected popupPinned=true after SetPopupPinned(true)")
	}
	if err := binding.PasteItem(itemID, model.PastePlainText); err != nil {
		t.Fatalf("PasteItem() while pinned error = %v", err)
	}
	if winCtrl.hideCount != 1 {
		t.Fatalf("expected pinned popup NOT hidden on PasteItem, got hideCount=%d", winCtrl.hideCount)
	}
	binding.SetPopupPinned(false)
	if winCtrl.IsPopupPinned() {
		t.Fatal("expected popupPinned=false after SetPopupPinned(false)")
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

	// UpdateConfig：自定义快捷键重复冲突或占用保留键时直接拦截且不触发 RebindGlobalShortcut
	dupAttempt := origCfg
	dupAttempt.PrevTabShortcut = "super+enter"
	dupAttempt.PlainPasteShortcut = "Super+Enter"
	if _, err := binding.UpdateConfig(dupAttempt); err == nil {
		t.Fatal("expected duplicate custom shortcut error, got nil")
	}
	reservedAttempt := origCfg
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		reservedAttempt.PlainPasteShortcut = "Ctrl+F"
	} else {
		reservedAttempt.PlainPasteShortcut = "Super+F"
	}
	if _, err := binding.UpdateConfig(reservedAttempt); err == nil {
		t.Fatal("expected reserved popup shortcut error, got nil")
	}
	sysReservedAttempt := origCfg
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		sysReservedAttempt.GlobalShortcut = "Ctrl+Q"
	} else {
		sysReservedAttempt.GlobalShortcut = "Super+Q"
	}
	if _, err := binding.UpdateConfig(sysReservedAttempt); err == nil {
		t.Fatal("expected reserved system shortcut error, got nil")
	}

	// UpdateConfig：快捷键重绑成功 + 自定义快捷键规范化落盘 + LaunchAtLogin 失败时发出 warn toast 且保留 DeviceID
	winCtrl.rebindErr = nil
	toastBefore := emitter.countByName("app:toast")
	validNext := origCfg
	validNext.GlobalShortcut = "Ctrl+Shift+V"
	validNext.PrevTabShortcut = "alt+["
	validNext.NextTabShortcut = "alt+]"
	validNext.PlainPasteShortcut = "alt+return"
	validNext.LaunchAtLogin = true
	validNext.DeviceID = "tampered-device-id"
	savedCfg, err := binding.UpdateConfig(validNext)
	if err != nil {
		t.Fatalf("UpdateConfig() unexpected error = %v", err)
	}
	if savedCfg.DeviceID != origCfg.DeviceID || savedCfg.GlobalShortcut != "Ctrl+Shift+V" || savedCfg.PrevTabShortcut != "Alt+[" || savedCfg.NextTabShortcut != "Alt+]" || savedCfg.PlainPasteShortcut != "Alt+Enter" {
		t.Fatalf("expected DeviceID preserved and shortcuts canonicalized, got %+v", savedCfg)
	}
	if emitter.countByName("app:toast") <= toastBefore {
		t.Fatal("expected warn toast when SetLaunchAtLogin returns error")
	}

	if pausedCfg, err := binding.SetPauseCapture(true); err != nil || !pausedCfg.PauseCapture {
		t.Fatalf("SetPauseCapture(true) failed: %+v, err=%v", pausedCfg, err)
	}

	// 窗口控制与权限探测（此前成功 PasteItem 调用一次 HidePopup，缺失条目预检失败保持弹窗不隐藏，此处再调用一次共 2 次）
	binding.HidePopup()
	binding.OpenSettingsWindow()
	binding.SetContextMenuOpen(true)
	binding.QuitApp()
	if winCtrl.hideCount != 2 || winCtrl.openSetCnt != 1 || !winCtrl.ctxMenuOpen || winCtrl.quitCount != 1 {
		t.Fatalf("unexpected window controller state: %+v", winCtrl)
	}

	// 默认权限请求走 100% 纯原生路径（绝不在运行态进程内执行 tccutil reset，确保首次安装正常弹出系统提示并自动写入系统设置列表）
	plat.SetAccessibilityTrusted(false)
	if binding.GetAccessibilityStatus() {
		t.Fatal("expected accessibility status false")
	}
	if binding.RequestAccessibilityPermission() || plat.resetAXCount != 0 || plat.openedAXSetting != 1 {
		t.Fatalf("expected RequestAccessibilityPermission false with zero in-process reset (resetAXCount=0) and openedAXSetting=1, got reset=%d opened=%d", plat.resetAXCount, plat.openedAXSetting)
	}
	plat.SetAccessibilityTrusted(true)
	if !binding.RequestAccessibilityPermission() || plat.resetAXCount != 0 || plat.openedAXSetting != 1 {
		t.Fatalf("expected already-trusted RequestAccessibilityPermission to skip settings, got reset=%d opened=%d", plat.resetAXCount, plat.openedAXSetting)
	}

	plat.SetScreenCaptureTrusted(false)
	if binding.GetScreenCaptureStatus() {
		t.Fatal("expected screen capture status false")
	}
	if binding.RequestScreenCapturePermission() || plat.resetSCCount != 0 || plat.openedSCSetting != 1 {
		t.Fatalf("expected RequestScreenCapturePermission false with zero in-process reset (resetSCCount=0) and openedSCSetting=1, got reset=%d opened=%d", plat.resetSCCount, plat.openedSCSetting)
	}
	plat.SetScreenCaptureTrusted(true)
	if !binding.RequestScreenCapturePermission() || plat.resetSCCount != 0 || plat.openedSCSetting != 1 {
		t.Fatalf("expected already-trusted RequestScreenCapturePermission to skip settings, got reset=%d opened=%d", plat.resetSCCount, plat.openedSCSetting)
	}

	// 独立退出后重置旧授权通道：严格校验服务名白名单并委派给 WindowController
	if err := binding.ResetPermissionAndRestart("InvalidService"); err == nil {
		t.Fatal("expected ResetPermissionAndRestart to reject invalid service")
	}
	if err := binding.ResetPermissionAndRestart("ScreenCapture"); err != nil {
		t.Fatalf("ResetPermissionAndRestart(ScreenCapture) error = %v", err)
	}
	if err := binding.ResetPermissionAndRestart("Accessibility"); err != nil {
		t.Fatalf("ResetPermissionAndRestart(Accessibility) error = %v", err)
	}
	if len(winCtrl.resetPermServices) != 2 || winCtrl.resetPermServices[0] != "ScreenCapture" || winCtrl.resetPermServices[1] != "Accessibility" {
		t.Fatalf("unexpected resetPermServices: %+v", winCtrl.resetPermServices)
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

type mockSyncController struct {
	mu                stdsync.Mutex
	status            model.SyncStatus
	switchCheck       model.SyncAccountSwitchCheck
	devices           []model.DeviceInfo
	calls             []string
	lastSwitchServer  string
	lastSwitchUser    string
	lastUpdatedServer string
	lastAuthInput     model.SyncAuthInput
	lastPassphrase    string
	lastOldPassphrase string
	lastNewPassphrase string
	lastDeviceID      string
	lastDeviceName    string
	notifyLocalCount  int
	onCfgChangedCount int
}

var _ sync.Controller = (*mockSyncController)(nil)

func (m *mockSyncController) record(call string) {
	m.calls = append(m.calls, call)
}

func (m *mockSyncController) statusCopy() *model.SyncStatus {
	cp := m.status
	return &cp
}

func (m *mockSyncController) GetStatus(_ context.Context) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("GetStatus")
	return m.statusCopy(), nil
}

func (m *mockSyncController) CheckAccountSwitch(_ context.Context, serverURL, username string) (*model.SyncAccountSwitchCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("CheckAccountSwitch")
	m.lastSwitchServer = serverURL
	m.lastSwitchUser = username
	cp := m.switchCheck
	return &cp, nil
}

func (m *mockSyncController) Register(_ context.Context, input model.SyncAuthInput) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("Register")
	m.lastAuthInput = input
	m.status.State = model.SyncStateVaultLocked
	m.status.ServerURL = input.ServerURL
	m.status.Username = input.Username
	return m.statusCopy(), nil
}

func (m *mockSyncController) Login(_ context.Context, input model.SyncAuthInput) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("Login")
	m.lastAuthInput = input
	m.status.State = model.SyncStateVaultLocked
	m.status.ServerURL = input.ServerURL
	m.status.Username = input.Username
	return m.statusCopy(), nil
}

func (m *mockSyncController) UpdateServerURL(_ context.Context, newServerURL string) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("UpdateServerURL")
	m.lastUpdatedServer = newServerURL
	m.status.ServerURL = newServerURL
	return m.statusCopy(), nil
}

func (m *mockSyncController) Logout(_ context.Context) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("Logout")
	m.status.State = model.SyncStateDisabled
	return m.statusCopy(), nil
}

func (m *mockSyncController) InitVault(_ context.Context, syncPassphrase string) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("InitVault")
	m.lastPassphrase = syncPassphrase
	m.status.VaultInitialized = true
	m.status.VaultEpoch = 1
	m.status.State = model.SyncStateIdle
	return m.statusCopy(), nil
}

func (m *mockSyncController) UnlockVault(_ context.Context, syncPassphrase string) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("UnlockVault")
	m.lastPassphrase = syncPassphrase
	m.status.State = model.SyncStateIdle
	return m.statusCopy(), nil
}

func (m *mockSyncController) ChangePassphrase(_ context.Context, oldPassphrase, newPassphrase string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("ChangePassphrase")
	m.lastOldPassphrase = oldPassphrase
	m.lastNewPassphrase = newPassphrase
	return nil
}

func (m *mockSyncController) ResetVault(_ context.Context, newPassphrase string) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("ResetVault")
	m.lastPassphrase = newPassphrase
	m.status.VaultEpoch++
	m.status.State = model.SyncStateIdle
	return m.statusCopy(), nil
}

func (m *mockSyncController) TriggerSyncNow(_ context.Context) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("TriggerSyncNow")
	return m.statusCopy(), nil
}

func (m *mockSyncController) RotateSyncKeys(_ context.Context) (*model.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("RotateSyncKeys")
	if m.status.KeyGen <= 0 {
		m.status.KeyGen = 1
	}
	m.status.KeyGen++
	m.status.ForwardSecrecy = true
	return m.statusCopy(), nil
}

func (m *mockSyncController) ListDevices(_ context.Context) ([]model.DeviceInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("ListDevices")
	out := make([]model.DeviceInfo, len(m.devices))
	copy(out, m.devices)
	return out, nil
}

func (m *mockSyncController) RenameDevice(_ context.Context, deviceID, newName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("RenameDevice")
	m.lastDeviceID = deviceID
	m.lastDeviceName = newName
	return nil
}

func (m *mockSyncController) RevokeDevice(_ context.Context, deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("RevokeDevice")
	m.lastDeviceID = deviceID
	return nil
}

func (m *mockSyncController) NotifyLocalChange() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifyLocalCount++
}

func (m *mockSyncController) OnConfigChanged() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onCfgChangedCount++
}

func TestClipGearBinding_PasteItem_PreFlightEnsureBlob(t *testing.T) {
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

	plat := platform.NewMockPlatform()
	emitter := &mockEmitter{}
	winCtrl := &mockWinCtrl{}
	svc := history.NewService(cfgMgr, st, blobMgr, plat, plat, plat, emitter)
	defer svc.Wait()
	binding := app.NewClipGearBinding(tmp, cfgMgr, svc, plat, winCtrl, emitter)

	// 构造一张 PNG 图片入库后删除本地原图 Blob，模拟尚未缓存原图的远端同步条目
	img := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	img.SetNRGBA(2, 2, color.NRGBA{R: 255, G: 80, B: 20, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}

	if err := svc.Ingest(context.Background(), capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("Ingest(image) error = %v", err)
	}

	listRes, err := binding.ListItems(model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(listRes.Items) != 1 {
		t.Fatalf("ListItems() unexpected: %+v, err=%v", listRes, err)
	}
	imgItemID := listRes.Items[0].ID

	// 找到并删除本地原图 Blob 文件
	var origPNGBytes []byte
	var origBlobHash string
	_ = filepath.WalkDir(filepath.Join(tmp, "blobs"), func(path string, d os.DirEntry, walkErr error) error {
		if walkErr == nil && !d.IsDir() && blob.IsValidSHA256Hex(d.Name()) {
			raw, rErr := os.ReadFile(path)
			if rErr == nil {
				origPNGBytes = raw
				origBlobHash = d.Name()
			}
		}
		return nil
	})
	if origBlobHash == "" {
		t.Fatal("expected normalized image blob on disk")
	}
	if err := os.Remove(blobMgr.BlobPath(origBlobHash)); err != nil {
		t.Fatalf("os.Remove(blob) error = %v", err)
	}

	var allowRemote atomic.Bool
	blobMgr.SetRemoteProvider(blob.RemoteBlobProviderFunc(func(_ context.Context, plainSHA256 string) ([]byte, error) {
		if !allowRemote.Load() {
			return nil, errors.New("offline")
		}
		if plainSHA256 == origBlobHash {
			return origPNGBytes, nil
		}
		return nil, errors.New("unexpected blob hash")
	}))

	// 1. 远端大对象离线拉取失败时：不隐藏悬浮窗、发射 app:toast 并返回错误
	toastBefore := emitter.countByName("app:toast")
	if err := binding.PasteItem(imgItemID, model.PasteOriginal); err == nil {
		t.Fatal("expected PasteItem(PasteOriginal) to fail when remote blob fetch fails")
	}
	if winCtrl.hideCount != 0 {
		t.Fatalf("expected HidePopup NOT called when EnsureItemBlobs fails, got hideCount=%d", winCtrl.hideCount)
	}
	if emitter.countByName("app:toast") <= toastBefore {
		t.Fatal("expected app:toast emitted when remote blob pre-flight fails")
	}
	if plat.PasteCalls != 0 {
		t.Fatalf("expected RestoreFocusAndPaste not called on pre-flight failure, got %d", plat.PasteCalls)
	}

	// 2. 远端恢复可拉取后：正常拉回缓存、隐藏窗口并完成粘贴
	allowRemote.Store(true)
	if err := binding.PasteItem(imgItemID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(PasteOriginal) online error = %v", err)
	}
	if winCtrl.hideCount != 1 {
		t.Fatalf("expected HidePopup called once after blob ready, got hideCount=%d", winCtrl.hideCount)
	}
	if plat.PasteCalls != 1 {
		t.Fatalf("expected RestoreFocusAndPaste called once, got %d", plat.PasteCalls)
	}
	if len(plat.LastWrite.Formats) != 1 || !bytes.Equal(plat.LastWrite.Formats[0].Bytes, origPNGBytes) {
		t.Fatalf("expected fetched PNG bytes written to system clipboard")
	}
}

func TestClipGearBinding_SetSyncControllerAndAll14NewBindings(t *testing.T) {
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

	plat := platform.NewMockPlatform()
	emitter := &mockEmitter{}
	winCtrl := &mockWinCtrl{}
	svc := history.NewService(cfgMgr, st, blobMgr, plat, plat, plat, emitter)
	defer svc.Wait()
	binding := app.NewClipGearBinding(tmp, cfgMgr, svc, plat, winCtrl, emitter)

	mockCtrl := &mockSyncController{
		status: model.SyncStatus{
			State:   model.SyncStateIdle,
			Enabled: true,
			UserID:  "user-1",
		},
		switchCheck: model.SyncAccountSwitchCheck{
			NeedsConfirm:   true,
			BoundServerURL: "https://old.example.com",
			BoundUsername:  "bob",
		},
		devices: []model.DeviceInfo{
			{DeviceID: "dev-1", DeviceName: "MacBook Pro", Platform: "darwin", IsCurrent: true},
		},
	}
	binding.SetSyncController(mockCtrl)

	// 1. OpenSettingsTab + ConsumePendingSettingsTab() (string, error)
	binding.OpenSettingsTab("sync")
	if winCtrl.lastTab != "sync" {
		t.Fatalf("expected winCtrl.lastTab = %q, got %q", "sync", winCtrl.lastTab)
	}
	tab1, err := binding.ConsumePendingSettingsTab()
	if err != nil || tab1 != "sync" {
		t.Fatalf("ConsumePendingSettingsTab() first call = (%q, %v), want (\"sync\", nil)", tab1, err)
	}
	tab2, err := binding.ConsumePendingSettingsTab()
	if err != nil || tab2 != "" {
		t.Fatalf("ConsumePendingSettingsTab() second call = (%q, %v), want (\"\", nil)", tab2, err)
	}

	// 2~14. 全部 13 个云同步绑定方法
	if stGot, err := binding.GetSyncStatus(); err != nil || stGot.UserID != "user-1" {
		t.Fatalf("GetSyncStatus() = (%+v, %v)", stGot, err)
	}
	if sw, err := binding.CheckSyncAccountSwitch("https://sync.example.com", "alice"); err != nil || !sw.NeedsConfirm || mockCtrl.lastSwitchUser != "alice" {
		t.Fatalf("CheckSyncAccountSwitch() = (%+v, %v)", sw, err)
	}
	authIn := model.SyncAuthInput{
		ServerURL: "https://sync.example.com",
		Username:  "alice",
		Password:  "login-pass",
	}
	if regSt, err := binding.SyncRegister(authIn); err != nil || regSt.Username != "alice" {
		t.Fatalf("SyncRegister() = (%+v, %v)", regSt, err)
	}
	if loginSt, err := binding.SyncLogin(authIn); err != nil || loginSt.State != model.SyncStateVaultLocked {
		t.Fatalf("SyncLogin() = (%+v, %v)", loginSt, err)
	}
	if updSrvSt, err := binding.SyncUpdateServerURL("192.168.9.6:8090"); err != nil || updSrvSt.ServerURL != "192.168.9.6:8090" || mockCtrl.lastUpdatedServer != "192.168.9.6:8090" {
		t.Fatalf("SyncUpdateServerURL() = (%+v, %v), last=%q", updSrvSt, err, mockCtrl.lastUpdatedServer)
	}
	if initSt, err := binding.SyncInitVault("vault-secret-1"); err != nil || !initSt.VaultInitialized || initSt.VaultEpoch != 1 {
		t.Fatalf("SyncInitVault() = (%+v, %v)", initSt, err)
	}
	if unlockSt, err := binding.SyncUnlockVault("vault-secret-1"); err != nil || unlockSt.State != model.SyncStateIdle {
		t.Fatalf("SyncUnlockVault() = (%+v, %v)", unlockSt, err)
	}
	if err := binding.SyncChangePassphrase("vault-secret-1", "vault-secret-2"); err != nil || mockCtrl.lastOldPassphrase != "vault-secret-1" || mockCtrl.lastNewPassphrase != "vault-secret-2" {
		t.Fatalf("SyncChangePassphrase() err=%v, old=%q, new=%q", err, mockCtrl.lastOldPassphrase, mockCtrl.lastNewPassphrase)
	}
	if resetSt, err := binding.SyncResetVault("vault-secret-3"); err != nil || resetSt.VaultEpoch != 2 {
		t.Fatalf("SyncResetVault() = (%+v, %v)", resetSt, err)
	}
	if trigSt, err := binding.TriggerSyncNow(); err != nil || trigSt.State != model.SyncStateIdle {
		t.Fatalf("TriggerSyncNow() = (%+v, %v)", trigSt, err)
	}
	if devs, err := binding.ListSyncDevices(); err != nil || len(devs) != 1 || devs[0].DeviceID != "dev-1" {
		t.Fatalf("ListSyncDevices() = (%+v, %v)", devs, err)
	}
	if err := binding.RenameSyncDevice("dev-1", "Studio Mac"); err != nil || mockCtrl.lastDeviceID != "dev-1" || mockCtrl.lastDeviceName != "Studio Mac" {
		t.Fatalf("RenameSyncDevice() err=%v, id=%q, name=%q", err, mockCtrl.lastDeviceID, mockCtrl.lastDeviceName)
	}
	if err := binding.RevokeSyncDevice("dev-2"); err != nil || mockCtrl.lastDeviceID != "dev-2" {
		t.Fatalf("RevokeSyncDevice() err=%v, id=%q", err, mockCtrl.lastDeviceID)
	}
	if outSt, err := binding.SyncLogout(); err != nil || outSt.State != model.SyncStateDisabled {
		t.Fatalf("SyncLogout() = (%+v, %v)", outSt, err)
	}
	if len(mockCtrl.calls) != 14 {
		t.Fatalf("expected all 14 sync controller methods invoked once, got %d: %v", len(mockCtrl.calls), mockCtrl.calls)
	}
}

func TestClipGearBinding_UpdateConfigSyncGuards_AndRemoteEventEchoSuppression(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	origDeviceID := cfgMgr.Get().DeviceID
	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncEnabled = false
		c.SyncServerURL = "https://sync.example.com"
		c.SyncUserID = "uid-bound-001"
		c.SyncUsername = "alice"
		return nil
	}); err != nil {
		t.Fatalf("seed config error = %v", err)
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

	plat := platform.NewMockPlatform()
	winCtrl := &mockWinCtrl{}
	desktop := &app.DesktopApp{}
	svc := history.NewService(cfgMgr, st, blobMgr, plat, plat, plat, desktop)
	defer svc.Wait()
	binding := app.NewClipGearBinding(tmp, cfgMgr, svc, plat, winCtrl, desktop)

	mockCtrl := &mockSyncController{}
	desktop.SetSyncController(mockCtrl)
	binding.SetSyncController(mockCtrl)

	// 1. UpdateConfig 严格保护 DeviceID / SyncServerURL / SyncUserID / SyncUsername 不被前端载荷篡改，
	//    且在 SyncEnabled 开关变化时触发 OnConfigChanged()
	attempt := binding.GetConfig()
	attempt.DeviceID = "tampered-device"
	attempt.SyncServerURL = "https://tampered.example.com"
	attempt.SyncUserID = "tampered-uid"
	attempt.SyncUsername = "mallory"
	attempt.SyncEnabled = true
	attempt.AutoRelayClipboard = true
	attempt.AutoPrefetchMaxMB = 10
	attempt.DeviceName = "Office Mac"

	saved, err := binding.UpdateConfig(attempt)
	if err != nil {
		t.Fatalf("UpdateConfig() error = %v", err)
	}
	if saved.DeviceID != origDeviceID ||
		saved.SyncServerURL != "https://sync.example.com" ||
		saved.SyncUserID != "uid-bound-001" ||
		saved.SyncUsername != "alice" {
		t.Fatalf("expected protected identity fields preserved, got %+v", saved)
	}
	if !saved.SyncEnabled || !saved.AutoRelayClipboard || saved.AutoPrefetchMaxMB != 10 || saved.DeviceName != "Office Mac" {
		t.Fatalf("expected mutable sync preferences updated, got %+v", saved)
	}
	mockCtrl.mu.Lock()
	cfgChangedAfterToggle := mockCtrl.onCfgChangedCount
	mockCtrl.mu.Unlock()
	if cfgChangedAfterToggle != 1 {
		t.Fatalf("expected OnConfigChanged called once when SyncEnabled changed, got %d", cfgChangedAfterToggle)
	}

	// SyncEnabled 未变化时更新其他字段不额外触发 OnConfigChanged
	attempt2 := saved
	attempt2.AutoRelayClipboard = false
	if _, err := binding.UpdateConfig(attempt2); err != nil {
		t.Fatalf("UpdateConfig(no SyncEnabled change) error = %v", err)
	}
	mockCtrl.mu.Lock()
	cfgChangedAfterSame := mockCtrl.onCfgChangedCount
	mockCtrl.mu.Unlock()
	if cfgChangedAfterSame != 1 {
		t.Fatalf("expected OnConfigChanged not re-triggered when SyncEnabled unchanged, got %d", cfgChangedAfterSame)
	}

	// 2. 远端同步触发的 clip:changed（reason 为 synced、remote_thumb_ready 或 remote_blob_ready）绝不反向调用 NotifyLocalChange()
	desktop.Emit("clip:changed", map[string]any{"reason": "synced", "itemId": ""})
	desktop.Emit("clip:changed", map[string]any{"reason": "remote_thumb_ready", "itemId": "item-remote-1"})
	desktop.Emit("clip:changed", map[string]any{"reason": "remote_blob_ready", "itemId": "item-remote-file-1"})
	mockCtrl.mu.Lock()
	if mockCtrl.notifyLocalCount != 0 {
		mockCtrl.mu.Unlock()
		t.Fatalf("expected 0 NotifyLocalChange calls for remote sync events, got %d", mockCtrl.notifyLocalCount)
	}
	mockCtrl.mu.Unlock()

	// 修改 AutoPrefetchFileMaxMB 时同样通知 SyncController.OnConfigChanged()
	attempt3 := binding.GetConfig()
	attempt3.AutoPrefetchFileMaxMB = 0
	if _, err := binding.UpdateConfig(attempt3); err != nil {
		t.Fatalf("UpdateConfig(AutoPrefetchFileMaxMB=0) error = %v", err)
	}
	mockCtrl.mu.Lock()
	cfgChangedAfterFilePrefetch := mockCtrl.onCfgChangedCount
	mockCtrl.mu.Unlock()
	if cfgChangedAfterFilePrefetch != 2 {
		t.Fatalf("expected OnConfigChanged triggered on AutoPrefetchFileMaxMB change, got %d", cfgChangedAfterFilePrefetch)
	}

	// 3. SaveItemAs：单文件另存为（自动隐藏悬浮窗并返回落盘路径）与用户取消返回空串无错
	srcFile := filepath.Join(tmp, "origin-doc.txt")
	if err := os.WriteFile(srcFile, []byte("save-as-payload"), 0o644); err != nil {
		t.Fatalf("WriteFile(srcFile) error = %v", err)
	}
	if err := svc.Ingest(context.Background(), capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{srcFile},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest(srcFile) error = %v", err)
	}
	fileItems, err := binding.ListItems(model.ListQuery{Filter: model.FilterFile, Limit: 5})
	if err != nil || len(fileItems.Items) != 1 {
		t.Fatalf("ListItems(file) unexpected: %+v, err=%v", fileItems, err)
	}
	fileItemID := fileItems.Items[0].ID

	// 用户取消保存对话框时返回 ("", nil)
	winCtrl.saveFilePath = ""
	if cancelledPath, err := binding.SaveItemAs(fileItemID); err != nil || cancelledPath != "" {
		t.Fatalf("expected empty path and nil error on cancel, got path=%q err=%v", cancelledPath, err)
	}

	// 确认保存单文件
	targetSavePath := filepath.Join(tmp, "saved-doc.txt")
	winCtrl.saveFilePath = targetSavePath
	savedPath, err := binding.SaveItemAs(fileItemID)
	if err != nil || savedPath != targetSavePath {
		t.Fatalf("SaveItemAs() got path=%q err=%v, want %q", savedPath, err, targetSavePath)
	}
	if winCtrl.lastDefaultFile != "origin-doc.txt" {
		t.Fatalf("expected default filename origin-doc.txt, got %q", winCtrl.lastDefaultFile)
	}
	if gotBytes, err := os.ReadFile(targetSavePath); err != nil || string(gotBytes) != "save-as-payload" {
		t.Fatalf("unexpected saved file content: %q, err=%v", string(gotBytes), err)
	}

	// 本地真实变更（此前 Ingest(srcFile) 已记 1 次，此处再 Ingest 文本 + thumb_ready 共 3 次）正常触发 NotifyLocalChange()
	mockCtrl.mu.Lock()
	mockCtrl.notifyLocalCount = 0
	mockCtrl.mu.Unlock()
	if err := svc.Ingest(context.Background(), capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "local-clip-triggers-push",
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.Terminal", Name: "Terminal"},
	}); err != nil {
		t.Fatalf("Ingest() error = %v", err)
	}
	desktop.Emit("clip:changed", map[string]any{"reason": "thumb_ready", "itemId": "item-local-1"})

	mockCtrl.mu.Lock()
	localNotifies := mockCtrl.notifyLocalCount
	mockCtrl.mu.Unlock()
	if localNotifies != 2 {
		t.Fatalf("expected 2 NotifyLocalChange calls for local clip:changed events, got %d", localNotifies)
	}

	// 4. OpenItem & RevealItemInFolder：链接直开（HTTP/HTTPS）与文件打开 / 定位
	type openCall struct {
		action  string
		targets []string
	}
	var openCalls []openCall
	app.SetShellOpenHookForTest(binding, func(action string, targets []string) error {
		cp := append([]string(nil), targets...)
		openCalls = append(openCalls, openCall{action: action, targets: cp})
		return nil
	})

	// 4a. HTTP 与 HTTPS 链接均可直接打开；纯文本记录拒绝直接打开
	if err := svc.Ingest(context.Background(), capture.IngestPayload{
		PrimaryType: model.TypeLink,
		PlainText:   "http://localhost:8090/health",
		PreviewMeta: map[string]any{"host": "localhost:8090", "scheme": "http"},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.Safari", Name: "Safari"},
	}); err != nil {
		t.Fatalf("Ingest(link) error = %v", err)
	}
	linkItems, err := binding.ListItems(model.ListQuery{Filter: model.FilterLink, Limit: 5})
	if err != nil || len(linkItems.Items) == 0 {
		t.Fatalf("ListItems(link) unexpected: %+v err=%v", linkItems, err)
	}
	if err := binding.OpenItem(linkItems.Items[0].ID, -1); err != nil {
		t.Fatalf("OpenItem(link) error = %v", err)
	}
	if len(openCalls) != 1 || openCalls[0].action != "url" || openCalls[0].targets[0] != "http://localhost:8090/health" {
		t.Fatalf("unexpected openCalls after OpenItem(link): %+v", openCalls)
	}

	textItems, _ := binding.ListItems(model.ListQuery{Filter: model.FilterText, Limit: 5})
	if len(textItems.Items) > 0 {
		if err := binding.OpenItem(textItems.Items[0].ID, -1); err == nil {
			t.Fatal("expected OpenItem on plain text item to fail")
		}
	}

	// 4b. 单文件直接打开与在文件夹中定位
	openCalls = nil
	if err := binding.OpenItem(fileItemID, -1); err != nil {
		t.Fatalf("OpenItem(single file) error = %v", err)
	}
	absSrcFile, _ := filepath.Abs(srcFile)
	if len(openCalls) != 1 || openCalls[0].action != "file" || openCalls[0].targets[0] != absSrcFile {
		t.Fatalf("unexpected openCalls after OpenItem(single file): %+v (want %q)", openCalls, absSrcFile)
	}

	openCalls = nil
	if err := binding.RevealItemInFolder(fileItemID, 0); err != nil {
		t.Fatalf("RevealItemInFolder(single file) error = %v", err)
	}
	if len(openCalls) != 1 || openCalls[0].action != "reveal" || openCalls[0].targets[0] != absSrcFile {
		t.Fatalf("unexpected openCalls after RevealItemInFolder: %+v", openCalls)
	}

	// 4c. 多文件记录：整卡 OpenItem(-1) 自动走目录定位；指定 fileIndex 打开对应单文件；原文件删除后自动落盘云同步缓存打开
	secondFile := filepath.Join(tmp, "second-doc.txt")
	if err := os.WriteFile(secondFile, []byte("second-file-content"), 0o644); err != nil {
		t.Fatalf("WriteFile(secondFile) error = %v", err)
	}
	if err := svc.Ingest(context.Background(), capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{srcFile, secondFile},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest(multi files) error = %v", err)
	}
	multiFileItems, err := binding.ListItems(model.ListQuery{Filter: model.FilterFile, Limit: 5})
	if err != nil || len(multiFileItems.Items) < 2 {
		t.Fatalf("ListItems(multi file) unexpected: %+v err=%v", multiFileItems, err)
	}
	multiItemID := multiFileItems.Items[0].ID

	openCalls = nil
	if err := binding.OpenItem(multiItemID, -1); err != nil {
		t.Fatalf("OpenItem(multi file -1) error = %v", err)
	}
	if len(openCalls) != 1 || openCalls[0].action != "reveal" || len(openCalls[0].targets) != 2 {
		t.Fatalf("expected multi-file OpenItem(-1) to reveal 2 files, got %+v", openCalls)
	}

	// 删除第二个本地原文件，验证按索引 1 打开时自动从同步载荷具象化缓存文件并打开
	_ = os.Remove(secondFile)
	openCalls = nil
	if err := binding.OpenItem(multiItemID, 1); err != nil {
		t.Fatalf("OpenItem(multi file index 1 via synced fallback) error = %v", err)
	}
	if len(openCalls) != 1 || openCalls[0].action != "file" {
		t.Fatalf("expected single file open for index 1, got %+v", openCalls)
	}
	if stagedContent, err := os.ReadFile(openCalls[0].targets[0]); err != nil || string(stagedContent) != "second-file-content" {
		t.Fatalf("expected staged synced file content, got %q err=%v", string(stagedContent), err)
	}
}
