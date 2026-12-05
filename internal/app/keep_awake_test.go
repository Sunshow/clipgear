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

func TestKeepAwake_OptInGate_ModeLiveSwitch_ShortcutIsolation_AndAutoRelease(t *testing.T) {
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

	// 1. 默认关闭，不调用任何底层防休眠接口，且未启用时拒绝开启
	cfg := binding.GetConfig()
	if cfg.KeepAwakeEnabled || cfg.KeepAwakeMode != model.KeepAwakeModeDisplay || cfg.KeepAwakeShortcut != "" {
		t.Fatalf("unexpected initial keep-awake config: %+v", cfg)
	}
	initStatus := binding.GetKeepAwakeStatus()
	if initStatus.Active || initStatus.Mode != model.KeepAwakeModeDisplay {
		t.Fatalf("expected inactive display mode on init, got %+v", initStatus)
	}
	if _, err := binding.ToggleKeepAwake(); err == nil {
		t.Fatal("expected ToggleKeepAwake to fail while KeepAwakeEnabled=false")
	}
	if _, err := binding.SetKeepAwake(true); err == nil {
		t.Fatal("expected SetKeepAwake(true) to fail while KeepAwakeEnabled=false")
	}
	if plat.SetPreventSleepCalls != 0 {
		t.Fatalf("expected 0 platform sleep calls while disabled, got %d", plat.SetPreventSleepCalls)
	}

	// 2. 未开启功能时预先保存快捷键：规范化入库但不绑定系统全局快捷键
	cfg.KeepAwakeShortcut = "alt+shift+m"
	saved, err := binding.UpdateConfig(cfg)
	if err != nil {
		t.Fatalf("UpdateConfig(disabled with shortcut) error = %v", err)
	}
	if saved.KeepAwakeShortcut != "Alt+Shift+M" {
		t.Fatalf("expected canonicalized KeepAwakeShortcut=Alt+Shift+M, got %q", saved.KeepAwakeShortcut)
	}
	if winCtrl.lastNewAwakeSc != "" {
		t.Fatalf("expected no global keep-awake shortcut bound while disabled, got %q", winCtrl.lastNewAwakeSc)
	}

	// 3. 开启功能时若全局快捷键注册失败：回滚且不落盘
	winCtrl.rebindKaErr = errors.New("hotkey occupied")
	saved.KeepAwakeEnabled = true
	if _, err := binding.UpdateConfig(saved); err == nil {
		t.Fatal("expected UpdateConfig to fail when RebindKeepAwakeShortcut fails")
	}
	if binding.GetConfig().KeepAwakeEnabled {
		t.Fatal("expected KeepAwakeEnabled to remain false after rebind error rollback")
	}
	winCtrl.rebindKaErr = nil

	// 4. 正常开启功能：注册全局快捷键，并验证一键切换、防息屏/仅防系统休眠热切换
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(enable keep-awake) error = %v", err)
	}
	if winCtrl.lastOldAwakeSc != "" || winCtrl.lastNewAwakeSc != "Alt+Shift+M" {
		t.Fatalf("expected keep-awake shortcut bound on enable, got old=%q new=%q", winCtrl.lastOldAwakeSc, winCtrl.lastNewAwakeSc)
	}

	stOn, err := binding.ToggleKeepAwake()
	if err != nil {
		t.Fatalf("ToggleKeepAwake(on) error = %v", err)
	}
	if !stOn.Active || stOn.Mode != model.KeepAwakeModeDisplay || !plat.PreventSleepActive || !plat.PreventDisplaySleep {
		t.Fatalf("expected active display-sleep prevention, got status=%+v plat=(active=%v, display=%v)",
			stOn, plat.PreventSleepActive, plat.PreventDisplaySleep)
	}

	// 激活状态下将子选项从 display 切换为 system：应实时热更新底层防休眠范围
	saved.KeepAwakeMode = model.KeepAwakeModeSystem
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(switch mode to system) error = %v", err)
	}
	stSys := binding.GetKeepAwakeStatus()
	if !stSys.Active || stSys.Mode != model.KeepAwakeModeSystem || !plat.PreventSleepActive || plat.PreventDisplaySleep {
		t.Fatalf("expected live switch to system-only sleep prevention, got status=%+v plat=(active=%v, display=%v)",
			stSys, plat.PreventSleepActive, plat.PreventDisplaySleep)
	}

	// 5. 用户在设置中关闭功能开关：自动释放防休眠断言并解绑全局快捷键（保留快捷键字符串）
	saved.KeepAwakeEnabled = false
	saved, err = binding.UpdateConfig(saved)
	if err != nil {
		t.Fatalf("UpdateConfig(disable keep-awake while active) error = %v", err)
	}
	stAfterDisable := binding.GetKeepAwakeStatus()
	if stAfterDisable.Active || plat.PreventSleepActive || plat.PreventDisplaySleep {
		t.Fatalf("expected sleep prevention automatically released on feature disable, got status=%+v plat=(active=%v, display=%v)",
			stAfterDisable, plat.PreventSleepActive, plat.PreventDisplaySleep)
	}
	if winCtrl.lastOldAwakeSc != "Alt+Shift+M" || winCtrl.lastNewAwakeSc != "" || saved.KeepAwakeShortcut != "Alt+Shift+M" {
		t.Fatalf("expected keep-awake shortcut unbound while preserving config string, got old=%q new=%q sc=%q",
			winCtrl.lastOldAwakeSc, winCtrl.lastNewAwakeSc, saved.KeepAwakeShortcut)
	}
	if emitter.countByName("keepawake:status") < 3 {
		t.Fatalf("expected keepawake:status events emitted on toggle, mode change, and auto-release, got %d",
			emitter.countByName("keepawake:status"))
	}
}
