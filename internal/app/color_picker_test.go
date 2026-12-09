package app_test

import (
	"context"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func TestColorPicker_OptInLifecycle_PixelSamplingAndColorHistoryIngest(t *testing.T) {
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

	// 1. 默认关闭且不占用全局快捷键，未开启时拒绝取色
	cfg := binding.GetConfig()
	if cfg.ColorPickerEnabled || cfg.ColorPickerShortcut != "" || cfg.ColorPickerFormat != "hex" {
		t.Fatalf("unexpected default color picker config: %+v", cfg)
	}
	if err := binding.StartColorPicker(); err == nil {
		t.Fatal("expected StartColorPicker to fail when ColorPickerEnabled=false")
	}

	// 2. 未启用时保存快捷键不绑定；启用后自动绑定；关闭后自动解绑
	cfg.ColorPickerShortcut = "alt+shift+c"
	saved, err := binding.UpdateConfig(cfg)
	if err != nil {
		t.Fatalf("UpdateConfig(disabled shortcut) error = %v", err)
	}
	if saved.ColorPickerShortcut != "Alt+Shift+C" || winCtrl.lastNewPickSc != "" {
		t.Fatalf("expected canonicalized shortcut without binding while disabled, got cfg=%q bound=%q", saved.ColorPickerShortcut, winCtrl.lastNewPickSc)
	}

	saved.ColorPickerEnabled = true
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(enable color picker) error = %v", err)
	}
	if winCtrl.lastNewPickSc != "Alt+Shift+C" {
		t.Fatalf("expected Alt+Shift+C bound on enable, got %q", winCtrl.lastNewPickSc)
	}
	if err := binding.StartColorPicker(); err != nil || winCtrl.triggerCpCount != 1 {
		t.Fatalf("expected StartColorPicker to trigger UI, err=%v count=%d", err, winCtrl.triggerCpCount)
	}

	// 3. 像素采样、HEX/RGB/HSL 格式化、剪贴板写入与「颜色」历史分类入库（即使 ScreenshotEnabled=false 也可独立运行）
	dispImg := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			dispImg.SetNRGBA(x, y, color.NRGBA{R: 18, G: 52, B: 86, A: 255}) // #123456
		}
	}
	dispImg.SetNRGBA(12, 8, color.NRGBA{R: 255, G: 85, B: 0, A: 255}) // #FF5500 -> rgb(255, 85, 0) -> hsl(20, 100%, 50%)
	plat.SetMockDisplay(&platform.CapturedDisplay{
		LogicalX:    0,
		LogicalY:    0,
		LogicalW:    40,
		LogicalH:    30,
		ScaleFactor: 2.0,
		Image:       dispImg,
	})

	scMgr := app.NewScreenshotManager(cfgMgr, plat, plat, svc)
	assetHandler := app.NewLocalAssetMiddlewareWithScreenshot(blobMgr, scMgr, nil)

	cpSess, _, err := scMgr.StartColorPickerSession()
	if err != nil {
		t.Fatalf("StartColorPickerSession() error = %v", err)
	}
	// 取色会话与截图会话相互隔离
	if scMgr.GetActiveSession() != nil {
		t.Fatal("expected GetActiveSession() (screenshot) to be nil during colorpicker session")
	}
	if scMgr.GetActiveColorPickerSession() == nil {
		t.Fatal("expected GetActiveColorPickerSession() to return active session")
	}

	recDisp := httptest.NewRecorder()
	assetHandler.ServeHTTP(recDisp, httptest.NewRequest(http.MethodGet, cpSess.DisplayURL, nil))
	if recDisp.Code != http.StatusOK {
		t.Fatalf("expected 200 display PNG for color picker, got %d", recDisp.Code)
	}

	sampled, err := scMgr.SampleColorPixel(cpSess.SessionID, 12, 8)
	if err != nil {
		t.Fatalf("SampleColorPixel() error = %v", err)
	}
	if sampled.HEX != "#FF5500" || sampled.RGB != "rgb(255, 85, 0)" || sampled.HSL != "hsl(20, 100%, 50%)" {
		t.Fatalf("unexpected sampled color formats: %+v", sampled)
	}

	picked, err := scMgr.FinishColorPickAndHide(context.Background(), model.ColorPickInput{
		SessionID: cpSess.SessionID,
		X:         12,
		Y:         8,
		Format:    model.ColorFormatRGB,
	}, winCtrl)
	if err != nil {
		t.Fatalf("FinishColorPickAndHide() error = %v", err)
	}
	if picked.Formatted != "rgb(255, 85, 0)" || winCtrl.hideColorPickCn != 1 {
		t.Fatalf("unexpected FinishColorPickAndHide result: picked=%+v hide=%d", picked, winCtrl.hideColorPickCn)
	}
	if string(plat.LastWrite.Formats[0].Bytes) != "rgb(255, 85, 0)" || !plat.LastWrite.MarkSelfWrite {
		t.Fatalf("expected rgb(255, 85, 0) self-write to clipboard, got %+v", plat.LastWrite)
	}
	// 记住上次确认的格式
	if cfgMgr.Get().ColorPickerFormat != model.ColorFormatRGB {
		t.Fatalf("expected persisted ColorPickerFormat=rgb, got %q", cfgMgr.Get().ColorPickerFormat)
	}

	colorList, err := svc.ListItems(context.Background(), model.ListQuery{
		Filter: model.FilterColor,
		Limit:  10,
	})
	if err != nil || len(colorList.Items) != 1 || colorList.Items[0].Snippet != "rgb(255, 85, 0)" {
		t.Fatalf("expected picked color ingested into FilterColor history, got %+v err=%v", colorList, err)
	}
}
