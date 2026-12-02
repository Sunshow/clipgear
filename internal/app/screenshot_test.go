package app_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func TestScreenshot_DisabledByDefault_ZeroPermissionAndShortcutIsolation(t *testing.T) {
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

	// 1. 默认配置：截图关闭、无默认快捷键、零权限调用
	cfg := binding.GetConfig()
	if cfg.ScreenshotEnabled || cfg.ScreenshotShortcut != "" {
		t.Fatalf("expected ScreenshotEnabled=false and empty ScreenshotShortcut, got %+v", cfg)
	}
	if plat.ScreenCaptureStatusChecks != 0 || plat.ScreenCaptureRequestCalls != 0 || plat.CaptureDisplayCalls != 0 {
		t.Fatalf("expected zero screen capture calls on init, got checks=%d req=%d cap=%d",
			plat.ScreenCaptureStatusChecks, plat.ScreenCaptureRequestCalls, plat.CaptureDisplayCalls)
	}

	// 2. 未启用时调用 StartScreenshot 立即拒绝，绝不触发平台截屏或权限查询
	if err := binding.StartScreenshot(); err == nil {
		t.Fatal("expected StartScreenshot to fail when ScreenshotEnabled=false")
	}
	if plat.ScreenCaptureStatusChecks != 0 || plat.ScreenCaptureRequestCalls != 0 || plat.CaptureDisplayCalls != 0 {
		t.Fatalf("expected zero screen capture calls when disabled, got checks=%d req=%d cap=%d",
			plat.ScreenCaptureStatusChecks, plat.ScreenCaptureRequestCalls, plat.CaptureDisplayCalls)
	}

	// 3. 未启用时预先保存截图快捷键：不注册全局热键
	cfg.ScreenshotShortcut = "alt+shift+a"
	saved, err := binding.UpdateConfig(cfg)
	if err != nil {
		t.Fatalf("UpdateConfig(disabled with shortcut) error = %v", err)
	}
	if saved.ScreenshotShortcut != "Alt+Shift+A" {
		t.Fatalf("expected canonicalized ScreenshotShortcut=Alt+Shift+A, got %q", saved.ScreenshotShortcut)
	}
	if winCtrl.lastNewShotSc != "" {
		t.Fatalf("expected no global screenshot shortcut bound while disabled, got %q", winCtrl.lastNewShotSc)
	}

	// 4. 用户主动启用截图：此时才绑定已配置的快捷键
	saved.ScreenshotEnabled = true
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(enable screenshot) error = %v", err)
	}
	if winCtrl.lastOldShotSc != "" || winCtrl.lastNewShotSc != "Alt+Shift+A" {
		t.Fatalf("expected screenshot shortcut bound on enable, got old=%q new=%q", winCtrl.lastOldShotSc, winCtrl.lastNewShotSc)
	}

	// 5. 用户再次关闭截图：立即解绑全局快捷键，但保留配置字符串
	saved.ScreenshotEnabled = false
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(disable screenshot) error = %v", err)
	}
	if winCtrl.lastOldShotSc != "Alt+Shift+A" || winCtrl.lastNewShotSc != "" || saved.ScreenshotShortcut != "Alt+Shift+A" {
		t.Fatalf("expected screenshot shortcut unbound on disable while preserving config, got old=%q new=%q sc=%q",
			winCtrl.lastOldShotSc, winCtrl.lastNewShotSc, saved.ScreenshotShortcut)
	}
}

func TestScreenshotManager_Region_Fullscreen_AndIndependentWindowLayer(t *testing.T) {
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

	// 构造合成桌面底图（纯红色背景，模拟目标窗口在桌面上被红色遮挡）
	dispImg := image.NewNRGBA(image.Rect(0, 0, 160, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 160; x++ {
			dispImg.SetNRGBA(x, y, color.NRGBA{R: 220, G: 20, B: 20, A: 255})
		}
	}
	plat.SetMockDisplay(&platform.CapturedDisplay{
		LogicalX:    0,
		LogicalY:    0,
		LogicalW:    160,
		LogicalH:    100,
		ScaleFactor: 1.0,
		Image:       dispImg,
		Windows: []model.ScreenshotWindowRect{
			{ID: 42, AppName: "Notes", Title: "Memo", X: 20, Y: 10, W: 80, H: 60},
		},
	})

	// 构造独立窗口图层（纯绿色 + 圆角透明像素，验证无遮挡独立图层抓取与微调裁切）
	winImg := image.NewNRGBA(image.Rect(0, 0, 80, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 80; x++ {
			winImg.SetNRGBA(x, y, color.NRGBA{R: 10, G: 200, B: 50, A: 255})
		}
	}
	winImg.SetNRGBA(0, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 0}) // 模拟透明圆角
	plat.SetMockWindow(&platform.CapturedWindow{
		ID:          42,
		ScaleFactor: 1.0,
		Image:       winImg,
	})

	// 开启截图功能
	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.ScreenshotEnabled = true
		return nil
	}); err != nil {
		t.Fatalf("cfgMgr.Update() error = %v", err)
	}

	scMgr := app.NewScreenshotManager(cfgMgr, plat, plat, svc)
	assetHandler := app.NewLocalAssetMiddlewareWithScreenshot(blobMgr, scMgr, nil)

	// 1. 启动会话并验证预览流与独立窗口图层流可访问
	sess, _, err := scMgr.StartSession()
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	recDisp := httptest.NewRecorder()
	assetHandler.ServeHTTP(recDisp, httptest.NewRequest(http.MethodGet, sess.DisplayURL, nil))
	if recDisp.Code != http.StatusOK || !strings.Contains(recDisp.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected 200 no-store display PNG, got code=%d cc=%q", recDisp.Code, recDisp.Header().Get("Cache-Control"))
	}

	layerInfo, err := scMgr.PrepareWindowLayer(sess.SessionID, 42)
	if err != nil {
		t.Fatalf("PrepareWindowLayer() error = %v", err)
	}
	recLayer := httptest.NewRecorder()
	assetHandler.ServeHTTP(recLayer, httptest.NewRequest(http.MethodGet, layerInfo.LayerURL, nil))
	if recLayer.Code != http.StatusOK {
		t.Fatalf("expected 200 window layer PNG, got %d", recLayer.Code)
	}

	// 2. 完整确认独立窗口图层（带透明圆角与绿色像素，而非桌面红色像素）
	if err := scMgr.FinishScreenshotAndHide(context.Background(), model.ScreenshotSelectionInput{
		SessionID: sess.SessionID,
		Mode:      "window",
		WindowID:  42,
		X:         20,
		Y:         10,
		W:         80,
		H:         60,
	}, winCtrl); err != nil {
		t.Fatalf("FinishScreenshotAndHide(window) error = %v", err)
	}
	if winCtrl.hideScreenshotCn != 1 {
		t.Fatalf("expected HideScreenshotOverlay called once, got %d", winCtrl.hideScreenshotCn)
	}
	// 会话结束后预览流立即释放返回 404
	recAfter := httptest.NewRecorder()
	assetHandler.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, sess.DisplayURL, nil))
	if recAfter.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after session finished, got %d", recAfter.Code)
	}

	decodedWin, err := png.Decode(bytes.NewReader(plat.LastWrite.Formats[0].Bytes))
	if err != nil {
		t.Fatalf("png.Decode(window result) error = %v", err)
	}
	if decodedWin.Bounds().Dx() != 80 || decodedWin.Bounds().Dy() != 60 {
		t.Fatalf("expected 80x60 window output, got %v", decodedWin.Bounds())
	}
	_, gVal, _, _ := decodedWin.At(10, 10).RGBA()
	if gVal>>8 != 200 {
		t.Fatalf("expected unoccluded green pixel from independent window layer, got %v", decodedWin.At(10, 10))
	}
	_, _, _, cornerAlpha := decodedWin.At(0, 0).RGBA()
	if cornerAlpha != 0 {
		t.Fatalf("expected transparent rounded corner alpha=0 preserved, got %d", cornerAlpha)
	}

	// 3. 在独立窗口内部微调裁切（30,20,40,30 位于 20..100, 10..70 内）：仍应从绿色独立窗口图层裁切
	sess2, _, err := scMgr.StartSession()
	if err != nil {
		t.Fatalf("StartSession(2) error = %v", err)
	}
	if err := scMgr.FinishSession(context.Background(), model.ScreenshotSelectionInput{
		SessionID: sess2.SessionID,
		Mode:      "window",
		WindowID:  42,
		X:         30,
		Y:         20,
		W:         40,
		H:         30,
	}); err != nil {
		t.Fatalf("FinishSession(window fine-tune inside) error = %v", err)
	}
	decodedSubWin, err := png.Decode(bytes.NewReader(plat.LastWrite.Formats[0].Bytes))
	if err != nil {
		t.Fatalf("png.Decode(sub-window) error = %v", err)
	}
	if decodedSubWin.Bounds().Dx() != 40 || decodedSubWin.Bounds().Dy() != 30 {
		t.Fatalf("expected 40x30 sub-window output, got %v", decodedSubWin.Bounds())
	}
	_, gSub, _, _ := decodedSubWin.At(5, 5).RGBA()
	if gSub>>8 != 200 {
		t.Fatalf("expected green pixel from cropped independent window layer, got %v", decodedSubWin.At(5, 5))
	}

	// 4. 自由框选与全屏截图验证，并校验已入库 ClipGear 历史记录
	sess3, _, err := scMgr.StartSession()
	if err != nil {
		t.Fatalf("StartSession(3) error = %v", err)
	}
	if err := scMgr.FinishSession(context.Background(), model.ScreenshotSelectionInput{
		SessionID: sess3.SessionID,
		Mode:      "fullscreen",
	}); err != nil {
		t.Fatalf("FinishSession(fullscreen) error = %v", err)
	}
	decodedFull, err := png.Decode(bytes.NewReader(plat.LastWrite.Formats[0].Bytes))
	if err != nil {
		t.Fatalf("png.Decode(fullscreen) error = %v", err)
	}
	if decodedFull.Bounds().Dx() != 160 || decodedFull.Bounds().Dy() != 100 {
		t.Fatalf("expected 160x100 fullscreen output, got %v", decodedFull.Bounds())
	}

	itemsRes, err := svc.ListItems(context.Background(), model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if err != nil || len(itemsRes.Items) != 3 {
		t.Fatalf("expected 3 unique screenshot images ingested into history, got %+v, err=%v", itemsRes, err)
	}
}
