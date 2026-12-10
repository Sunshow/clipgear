package app_test

import (
	"errors"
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

func TestWindowMgmt_OptInGate_ShortcutRollback_ConflictAndActions(t *testing.T) {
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

	// 1. 默认未开启：拒绝执行任何窗口动作
	cfg := binding.GetConfig()
	if cfg.WindowMgmtEnabled || cfg.WindowCenterWidthPct != 70 || cfg.WindowCenterHeightPct != 70 {
		t.Fatalf("unexpected initial window mgmt config: %+v", cfg)
	}
	if _, err := binding.TriggerWindowAction(model.WindowActionMaximize); err == nil {
		t.Fatal("expected TriggerWindowAction to fail when WindowMgmtEnabled=false")
	}

	// 2. 未启用时保存快捷键：规范化入库但不注册系统热键
	cfg.WinLeftHalfShortcut = "ctrl+alt+super+left"
	cfg.WinRightHalfShortcut = "ctrl+alt+super+right"
	cfg.WinCenterShortcut = "ctrl+alt+super+c"
	cfg.WindowCenterWidthPct = 65
	cfg.WindowCenterHeightPct = 75
	saved, err := binding.UpdateConfig(cfg)
	if err != nil {
		t.Fatalf("UpdateConfig(disabled with shortcuts) error = %v", err)
	}
	if saved.WinLeftHalfShortcut != "Ctrl+Alt+Super+ArrowLeft" || saved.WinRightHalfShortcut != "Ctrl+Alt+Super+ArrowRight" {
		t.Fatalf("expected canonicalized arrow shortcuts, got left=%q right=%q", saved.WinLeftHalfShortcut, saved.WinRightHalfShortcut)
	}
	if len(winCtrl.winBoundShortcuts) != 0 {
		t.Fatalf("expected 0 window shortcuts registered while disabled, got %+v", winCtrl.winBoundShortcuts)
	}

	// 3. 快捷键重复冲突检测（两个窗口动作相同，或与主唤醒快捷键冲突）
	conflictCfg := saved
	conflictCfg.WinMaximizeShortcut = saved.WinCenterShortcut
	if _, err := binding.UpdateConfig(conflictCfg); err == nil {
		t.Fatal("expected duplicate shortcut conflict error between WinMaximizeShortcut and WinCenterShortcut")
	}
	conflictGlobal := saved
	conflictGlobal.WinMaximizeShortcut = saved.GlobalShortcut
	if _, err := binding.UpdateConfig(conflictGlobal); err == nil {
		t.Fatal("expected shortcut conflict error against GlobalShortcut")
	}

	// 4. 开启窗口管理时若某个动作注册热键失败：必须把前面已注册的动作全部回滚，且配置保持未开启
	winCtrl.rebindWinErrFor = map[model.WindowAction]error{
		model.WindowActionRightHalf: errors.New("hotkey busy"),
	}
	enableTry := saved
	enableTry.WindowMgmtEnabled = true
	if _, err := binding.UpdateConfig(enableTry); err == nil {
		t.Fatal("expected UpdateConfig to fail when RightHalf hotkey registration fails")
	}
	if binding.GetConfig().WindowMgmtEnabled {
		t.Fatal("expected WindowMgmtEnabled to remain false after rollback")
	}
	if len(winCtrl.winBoundShortcuts) != 0 {
		t.Fatalf("expected all partially-bound window shortcuts rolled back, got %+v", winCtrl.winBoundShortcuts)
	}
	winCtrl.rebindWinErrFor = nil

	// 5. 正常开启功能：注册热键并执行全部典型动作
	saved.WindowMgmtEnabled = true
	saved.WinMinimizeAllShortcut = "Ctrl+Alt+Super+D"
	saved.WinMaximizeShortcut = "Ctrl+Alt+Super+M"
	saved.WinPrevMonitorShortcut = "Ctrl+Alt+ArrowLeft"
	saved.WinNextMonitorShortcut = "Ctrl+Alt+ArrowRight"
	saved.WinTopLeftShortcut = "Ctrl+Alt+Shift+ArrowLeft"
	saved.WinTopRightShortcut = "Ctrl+Alt+Shift+ArrowUp"
	saved.WinBottomLeftShortcut = "Ctrl+Alt+Shift+ArrowDown"
	saved.WinBottomRightShortcut = "Ctrl+Alt+Shift+ArrowRight"
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(enable window mgmt) error = %v", err)
	}
	if winCtrl.winBoundShortcuts[model.WindowActionLeftHalf] != "Ctrl+Alt+Super+ArrowLeft" ||
		winCtrl.winBoundShortcuts[model.WindowActionTopRight] != "Ctrl+Alt+Shift+ArrowUp" {
		t.Fatalf("unexpected bound window shortcuts: %+v", winCtrl.winBoundShortcuts)
	}

	// 验证最小化全部 -> 再按一下恢复
	minRes, err := binding.TriggerWindowAction(model.WindowActionMinimizeAllToggle)
	if err != nil || minRes.MinimizedCount != 3 || minRes.RestoredCount != 0 {
		t.Fatalf("first MinimizeAllToggle = (%+v, %v), want MinimizedCount=3", minRes, err)
	}
	resRes, err := binding.TriggerWindowAction(model.WindowActionMinimizeAllToggle)
	if err != nil || resRes.RestoredCount != 3 || resRes.MinimizedCount != 0 {
		t.Fatalf("second MinimizeAllToggle = (%+v, %v), want RestoredCount=3", resRes, err)
	}

	// 验证居中参数透传与分屏/跨屏动作
	for _, act := range []model.WindowAction{
		model.WindowActionMaximize,
		model.WindowActionCenter,
		model.WindowActionPrevMonitor,
		model.WindowActionNextMonitor,
		model.WindowActionLeftHalf,
		model.WindowActionRightHalf,
		model.WindowActionTopHalf,
		model.WindowActionBottomHalf,
		model.WindowActionTopLeft,
		model.WindowActionTopRight,
		model.WindowActionBottomLeft,
		model.WindowActionBottomRight,
	} {
		if _, err := binding.TriggerWindowAction(act); err != nil {
			t.Fatalf("TriggerWindowAction(%s) error = %v", act, err)
		}
	}
	if plat.LastWindowActionOpts.CenterWidthPct != 65 || plat.LastWindowActionOpts.CenterHeightPct != 75 {
		t.Fatalf("expected center options 65x75 passed to platform, got %+v", plat.LastWindowActionOpts)
	}

	// 6. 关闭总开关：自动注销全部系统全局快捷键，但保留已保存的快捷键文本
	saved.WindowMgmtEnabled = false
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(disable window mgmt) error = %v", err)
	}
	if len(winCtrl.winBoundShortcuts) != 0 {
		t.Fatalf("expected 0 bound window shortcuts after disabling, got %+v", winCtrl.winBoundShortcuts)
	}
	if saved.WinLeftHalfShortcut != "Ctrl+Alt+Super+ArrowLeft" {
		t.Fatalf("expected saved shortcut string retained in config after disabling, got %q", saved.WinLeftHalfShortcut)
	}
}
