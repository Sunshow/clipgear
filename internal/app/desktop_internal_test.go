package app

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func TestDesktopApp_QuitDrainsMainThreadDependentWorkerBeforeWailsQuit(t *testing.T) {
	mainQueue := make(chan func())
	workerEntered := make(chan struct{})

	var coordWg sync.WaitGroup
	coordWg.Add(1)
	go func() {
		defer coordWg.Done()
		close(workerEntered)
		// 模拟采集协程在退出瞬间调用 dispatch_sync(dispatch_get_main_queue(), ...)
		done := make(chan struct{})
		mainQueue <- func() {
			close(done)
		}
		<-done
	}()

	<-workerEntered

	var shutdownCalls atomic.Int32
	var unsubCalls atomic.Int32
	var workerFinished atomic.Bool
	var quitCalledAfterDrain atomic.Bool
	quitDone := make(chan struct{})

	d := &DesktopApp{
		onShutdown: func() {
			shutdownCalls.Add(1)
			coordWg.Wait()
			workerFinished.Store(true)
		},
		unsubCfg: func() {
			unsubCalls.Add(1)
		},
	}
	d.quitWails = func() {
		quitCalledAfterDrain.Store(workerFinished.Load())
		close(quitDone)
	}

	// 在模拟的 Cocoa 主线程调用 Quit（并重复调用验证幂等），随后继续泵送主队列任务
	d.Quit()
	d.Quit()

	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	loopDone := false
	for !loopDone {
		select {
		case fn := <-mainQueue:
			fn()
		case <-quitDone:
			loopDone = true
		case <-timeout.C:
			t.Fatal("deadlock detected: Quit() blocked main queue before background worker drained")
		}
	}

	if !quitCalledAfterDrain.Load() {
		t.Fatal("expected wails Quit() to be invoked only after onShutdown finished draining workers")
	}

	// 模拟 Wails 随后触发 OnShutdown 回调：应幂等跳过，不会二次执行 onShutdown
	d.runShutdown()
	d.Emit("clip:changed", map[string]any{"reason": "updated"})

	if !d.shuttingDown.Load() {
		t.Fatal("expected shuttingDown flag to be true")
	}
	if got := shutdownCalls.Load(); got != 1 {
		t.Fatalf("expected onShutdown called once, got %d", got)
	}
	if got := unsubCalls.Load(); got != 1 {
		t.Fatalf("expected unsubCfg called once, got %d", got)
	}
}

func TestDesktopApp_OpenSettingsEmitsShownAndConflictEvents(t *testing.T) {
	type emitted struct {
		name    string
		payload map[string]any
	}

	var mu sync.Mutex
	var got []emitted

	mockPlat := platform.NewMockPlatform()
	mockPlat.SetAccessibilityTrusted(false)

	d := &DesktopApp{
		winInt:           mockPlat,
		shortcutConflict: "全局快捷键 Shift+Super+V 已被占用",
		emitFn: func(eventName string, payload any) {
			m, _ := payload.(map[string]any)
			mu.Lock()
			got = append(got, emitted{name: eventName, payload: m})
			mu.Unlock()
		},
	}
	d.SetContextMenuOpen(true)

	d.OpenSettings()

	if d.contextMenuOpen.Load() {
		t.Fatal("expected OpenSettings to reset contextMenuOpen via HidePopup")
	}

	mu.Lock()
	if len(got) != 1 || got[0].name != "settings:shown" || got[0].payload["accessibilityTrusted"] != false {
		mu.Unlock()
		t.Fatalf("expected immediate settings:shown with accessibilityTrusted=false, got %+v", got)
	}
	mu.Unlock()

	deadline := time.Now().Add(1 * time.Second)
	conflictReceived := false
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(got) >= 2 && got[1].name == "shortcut:conflict" && got[1].payload["message"] == "全局快捷键 Shift+Super+V 已被占用" {
			conflictReceived = true
			mu.Unlock()
			break
		}
		mu.Unlock()
		time.Sleep(15 * time.Millisecond)
	}
	if !conflictReceived {
		t.Fatalf("expected delayed shortcut:conflict event after OpenSettings, got %+v", got)
	}

	// 用户在系统设置授予辅助功能权限后重开设置窗口：应推送最新 accessibilityTrusted=true
	d.mu.Lock()
	d.shortcutConflict = ""
	d.mu.Unlock()
	mockPlat.SetAccessibilityTrusted(true)

	d.OpenSettings()

	mu.Lock()
	last := got[len(got)-1]
	mu.Unlock()
	if last.name != "settings:shown" || last.payload["accessibilityTrusted"] != true {
		t.Fatalf("expected settings:shown with accessibilityTrusted=true after granting permission, got %+v", last)
	}
}

func TestDesktopApp_OpenSettingsTabAndConsumePendingSettingsTab(t *testing.T) {
	type emitted struct {
		name    string
		payload map[string]any
	}

	var mu sync.Mutex
	var got []emitted

	mockPlat := platform.NewMockPlatform()
	mockPlat.SetAccessibilityTrusted(true)

	d := &DesktopApp{
		winInt: mockPlat,
		emitFn: func(eventName string, payload any) {
			m, _ := payload.(map[string]any)
			mu.Lock()
			got = append(got, emitted{name: eventName, payload: m})
			mu.Unlock()
		},
	}

	if tab := d.ConsumePendingSettingsTab(); tab != "" {
		t.Fatalf("expected initial ConsumePendingSettingsTab() empty, got %q", tab)
	}

	d.OpenSettingsTab("sync")

	mu.Lock()
	if len(got) != 1 || got[0].name != "settings:shown" || got[0].payload["tab"] != "sync" || got[0].payload["accessibilityTrusted"] != true {
		mu.Unlock()
		t.Fatalf("expected settings:shown with tab=sync and accessibilityTrusted=true, got %+v", got)
	}
	mu.Unlock()

	if first := d.ConsumePendingSettingsTab(); first != "sync" {
		t.Fatalf("expected first ConsumePendingSettingsTab() = %q, got %q", "sync", first)
	}
	if second := d.ConsumePendingSettingsTab(); second != "" {
		t.Fatalf("expected second ConsumePendingSettingsTab() = %q, got %q", "", second)
	}

	// OpenSettings() 重新聚焦时不强制覆盖已有 tab（避免切回窗口时冲掉正在填写的云同步表单）
	d.OpenSettings()

	if !mockPlat.SettingsWindowOpen {
		t.Fatal("expected SettingsWindowOpen to be true while settings window is open")
	}

	mu.Lock()
	last := got[len(got)-1]
	mu.Unlock()
	if last.name != "settings:shown" {
		t.Fatalf("expected OpenSettings() to emit settings:shown, got %+v", last)
	}
	if _, hasTab := last.payload["tab"]; hasTab {
		t.Fatalf("expected OpenSettings() to omit tab override so current tab stays intact, got %+v", last.payload)
	}
	if tab := d.ConsumePendingSettingsTab(); tab != "" {
		t.Fatalf("expected ConsumePendingSettingsTab() after OpenSettings() to remain empty, got %q", tab)
	}

	// 关闭设置窗口时应恢复后台 Accessory 模式并广播 settings:hidden
	d.closeSettingsWindow()
	if mockPlat.SettingsWindowOpen {
		t.Fatal("expected SettingsWindowOpen to be false after closing settings window")
	}
	mu.Lock()
	closedEv := got[len(got)-1]
	mu.Unlock()
	if closedEv.name != "settings:hidden" {
		t.Fatalf("expected settings:hidden on closeSettingsWindow, got %+v", closedEv)
	}
}

func TestDesktopApp_SetSyncControllerPropagatesToBinding(t *testing.T) {
	b := &ClipGearBinding{}
	d := &DesktopApp{binding: b}
	if _, err := b.GetSyncStatus(); err == nil {
		t.Fatal("expected error from GetSyncStatus before SetSyncController")
	}
	d.SetSyncController(nil)
	if _, err := b.GetSyncStatus(); err == nil {
		t.Fatal("expected error from GetSyncStatus when controller is nil")
	}
}

func TestNormalizeWailsAcceleratorAndFormatShowMenuLabel(t *testing.T) {
	// macOS accelerator & formatting
	if got := normalizeWailsAcceleratorForOS("darwin", "Shift+Super+V"); got != "Shift+CmdOrCtrl+V" {
		t.Fatalf("normalizeWailsAcceleratorForOS(darwin, Shift+Super+V) = %q", got)
	}
	if got := normalizeWailsAcceleratorForOS("darwin", "Alt+Super+ArrowLeft"); got != "Alt+CmdOrCtrl+Left" {
		t.Fatalf("normalizeWailsAcceleratorForOS(darwin, Alt+Super+ArrowLeft) = %q", got)
	}
	if got := formatShowMenuLabelForOS("darwin", "Shift+Super+V"); got != "显示 ClipGear (⇧⌘V)" {
		t.Fatalf("formatShowMenuLabelForOS(darwin, Shift+Super+V) = %q", got)
	}
	if got := formatShowMenuLabelForOS("darwin", "  "); got != "显示 ClipGear" {
		t.Fatalf("formatShowMenuLabelForOS(darwin, empty) = %q", got)
	}

	// Windows accelerator & formatting (Super stays Super so Win key binds MOD_WIN instead of MOD_CONTROL)
	if got := normalizeWailsAcceleratorForOS("windows", "Alt+Shift+V"); got != "Alt+Shift+V" {
		t.Fatalf("normalizeWailsAcceleratorForOS(windows, Alt+Shift+V) = %q", got)
	}
	if got := normalizeWailsAcceleratorForOS("windows", "Alt+Super+ArrowRight"); got != "Alt+Super+Right" {
		t.Fatalf("normalizeWailsAcceleratorForOS(windows, Alt+Super+ArrowRight) = %q", got)
	}
	if got := formatShowMenuLabelForOS("windows", "Alt+Shift+V"); got != "显示 ClipGear (Alt+Shift+V)" {
		t.Fatalf("formatShowMenuLabelForOS(windows, Alt+Shift+V) = %q", got)
	}
	if got := formatShortcutForOS("windows", "Ctrl+Enter"); got != "Ctrl+Enter" {
		t.Fatalf("formatShortcutForOS(windows, Ctrl+Enter) = %q", got)
	}
	if got := formatShortcutForOS("windows", "Super+V"); got != "Win+V" {
		t.Fatalf("formatShortcutForOS(windows, Super+V) = %q", got)
	}

	// Windows reserved shortcut validation
	winCfg := config.DefaultConfigForOS("windows")
	if err := validateAndNormalizeShortcutsForOS("windows", &winCfg); err != nil {
		t.Fatalf("expected default Windows shortcuts to pass validation, got %v", err)
	}
	winReserved := config.DefaultConfigForOS("windows")
	winReserved.GlobalShortcut = "Super+V"
	if err := validateAndNormalizeShortcutsForOS("windows", &winReserved); err == nil {
		t.Fatal("expected Super+V (Win+V) to be rejected as reserved system shortcut on Windows")
	}
	winPopupReserved := config.DefaultConfigForOS("windows")
	winPopupReserved.PlainPasteShortcut = "Ctrl+F"
	if err := validateAndNormalizeShortcutsForOS("windows", &winPopupReserved); err == nil {
		t.Fatal("expected Ctrl+F to be rejected as reserved popup shortcut on Windows")
	}

	// Verify Windows colored tray icon PNG generator produces valid PNG
	winTrayPNG := makeWindowsTrayIconPNG()
	if len(winTrayPNG) < 8 || !bytes.Equal(winTrayPNG[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatalf("expected valid PNG header from makeWindowsTrayIconPNG, got len=%d", len(winTrayPNG))
	}

	// Verify tray update menu label formatting across states
	if got := formatUpdateMenuLabel(model.UpdateStatus{State: model.UpdateStateIdle}); got != "检查更新..." {
		t.Fatalf("formatUpdateMenuLabel(idle) = %q", got)
	}
	if got := formatUpdateMenuLabel(model.UpdateStatus{State: model.UpdateStateAvailable, LatestVersion: "0.2.0"}); got != "发现新版本 v0.2.0..." {
		t.Fatalf("formatUpdateMenuLabel(available) = %q", got)
	}
	if got := formatUpdateMenuLabel(model.UpdateStatus{State: model.UpdateStateDownloading, ProgressPercent: 64}); got != "正在下载更新 (64%)..." {
		t.Fatalf("formatUpdateMenuLabel(downloading) = %q", got)
	}

	// Verify OpenExternalURL strictly rejects non-HTTPS schemes
	for _, bad := range []string{"", "http://example.com/a", "file:///etc/passwd", "javascript:alert(1)"} {
		if _, err := validateExternalHTTPSURL(bad); err == nil {
			t.Fatalf("expected validateExternalHTTPSURL(%q) to fail", bad)
		}
	}
	if u, err := validateExternalHTTPSURL("https://github.com/Sunshow/clipgear/releases/tag/v0.2.0"); err != nil || u == "" {
		t.Fatalf("expected valid HTTPS URL to pass, got %q (err=%v)", u, err)
	}
}

type mockTrayOriginPlatform struct {
	*platform.MockPlatform
	popupOriginCalls     int
	trayPopupOriginCalls int
	lastTrayClickArg     bool
}

func (m *mockTrayOriginPlatform) ComputePopupOrigin(pos platform.PopupPosition, _, _ int) (int, int, error) {
	m.popupOriginCalls++
	if pos == platform.PositionTray {
		return 2132, 33, nil // 当前窗体显示器右上角
	}
	return 600, 300, nil
}

func (m *mockTrayOriginPlatform) ComputeTrayPopupOrigin(fromTrayClick bool, _, _ int) (int, int, error) {
	m.trayPopupOriginCalls++
	m.lastTrayClickArg = fromTrayClick
	return 1409, 33, nil // 菜单栏图标正下方
}

func TestDesktopApp_ShortcutUsesPopupOriginWhileTrayClickUsesTrayOrigin(t *testing.T) {
	cfgPath := t.TempDir() + "/config.json"
	cfgMgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager error = %v", err)
	}
	mockPlat := &mockTrayOriginPlatform{MockPlatform: platform.NewMockPlatform()}

	var gotX, gotY int
	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(_ string, _ any) {},
		setPopupPosFn: func(x, y int) {
			gotX, gotY = x, y
		},
	}

	// 1. 全局快捷键 Cmd+Shift+V (TogglePopup -> fromTrayClick=false)：应走右上角定位而非托盘图标下方
	d.TogglePopup()
	if gotX != 2132 || gotY != 33 {
		t.Fatalf("TogglePopup() positioned at (%d, %d), want top-right (2132, 33)", gotX, gotY)
	}
	if mockPlat.trayPopupOriginCalls != 0 || mockPlat.popupOriginCalls != 1 {
		t.Fatalf("expected TogglePopup() to call ComputePopupOrigin once and ComputeTrayPopupOrigin 0 times, got popup=%d tray=%d",
			mockPlat.popupOriginCalls, mockPlat.trayPopupOriginCalls)
	}

	// 2. 点击菜单栏托盘图标 (togglePopupInternal(true))：应走托盘图标下方定位
	d.togglePopupInternal(true)
	if gotX != 1409 || gotY != 33 {
		t.Fatalf("tray click positioned at (%d, %d), want under tray icon (1409, 33)", gotX, gotY)
	}
	if mockPlat.trayPopupOriginCalls != 1 || !mockPlat.lastTrayClickArg {
		t.Fatalf("expected tray click to call ComputeTrayPopupOrigin(true), got calls=%d arg=%v",
			mockPlat.trayPopupOriginCalls, mockPlat.lastTrayClickArg)
	}
}

func TestDesktopApp_ShowPopup_ForceInputSourceRememberSkipAndRestore(t *testing.T) {
	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	mockPlat.SetCurrentInputSource("com.apple.inputmethod.SCIM.ITABC")

	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(_ string, _ any) {},
	}

	// 1. 默认关闭时，唤醒与隐藏主窗口绝不切换输入法
	d.ShowPopup()
	d.HidePopup()
	if mockPlat.SelectInputSourceCalls != 0 {
		t.Fatalf("expected 0 SelectInputSource calls when ForcePopupInputSource=false, got %d", mockPlat.SelectInputSourceCalls)
	}

	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.ForcePopupInputSource = true
		c.PopupInputSourceID = "com.apple.keylayout.ABC"
		return nil
	}); err != nil {
		t.Fatalf("cfgMgr.Update() error = %v", err)
	}

	// 2. 当前输入法与目标一致时：唤醒不动、退出也不动
	mockPlat.SetCurrentInputSource("com.apple.keylayout.ABC")
	d.ShowPopup()
	if mockPlat.SelectInputSourceCalls != 0 {
		t.Fatalf("expected 0 SelectInputSource calls when current already matches target, got %d", mockPlat.SelectInputSourceCalls)
	}
	d.HidePopup()
	if mockPlat.SelectInputSourceCalls != 0 {
		t.Fatalf("expected 0 SelectInputSource calls on HidePopup when no switch happened, got %d", mockPlat.SelectInputSourceCalls)
	}

	// 3. 当前输入法与目标不一致时：唤醒记住原输入法并切换，重复 ShowPopup 不覆盖记忆，HidePopup 恢复原输入法
	mockPlat.SetCurrentInputSource("com.apple.inputmethod.SCIM.ITABC")
	d.ShowPopup()
	if mockPlat.SelectInputSourceCalls != 1 || mockPlat.LastSelectedInputSourceID != "com.apple.keylayout.ABC" {
		t.Fatalf("expected switch to ABC once, got calls=%d id=%q",
			mockPlat.SelectInputSourceCalls, mockPlat.LastSelectedInputSourceID)
	}
	// 窗口未关闭期间再次调用 ShowPopup：此时已经是 ABC，不应覆盖原先保存的拼音输入法
	d.ShowPopup()
	if mockPlat.SelectInputSourceCalls != 1 {
		t.Fatalf("expected no redundant switch on repeated ShowPopup, got calls=%d", mockPlat.SelectInputSourceCalls)
	}
	d.HidePopup()
	if mockPlat.SelectInputSourceCalls != 2 || mockPlat.LastSelectedInputSourceID != "com.apple.inputmethod.SCIM.ITABC" {
		t.Fatalf("expected HidePopup to restore ITABC, got calls=%d id=%q",
			mockPlat.SelectInputSourceCalls, mockPlat.LastSelectedInputSourceID)
	}
	// HidePopup 之后若紧接着触发 WindowLostFocus，不应二次重复恢复
	d.hidePopupOnBlur()
	if mockPlat.SelectInputSourceCalls != 2 {
		t.Fatalf("expected no duplicate restore on subsequent blur, got calls=%d", mockPlat.SelectInputSourceCalls)
	}

	// 4. 点击外部失焦退出 (WindowLostFocus -> hidePopupOnBlur) 同样恢复原输入法
	d.ShowPopup()
	if mockPlat.SelectInputSourceCalls != 3 || mockPlat.LastSelectedInputSourceID != "com.apple.keylayout.ABC" {
		t.Fatalf("expected switch to ABC on reopen, got calls=%d id=%q",
			mockPlat.SelectInputSourceCalls, mockPlat.LastSelectedInputSourceID)
	}
	d.hidePopupOnBlur()
	if mockPlat.SelectInputSourceCalls != 4 || mockPlat.LastSelectedInputSourceID != "com.apple.inputmethod.SCIM.ITABC" {
		t.Fatalf("expected blur exit to restore ITABC, got calls=%d id=%q",
			mockPlat.SelectInputSourceCalls, mockPlat.LastSelectedInputSourceID)
	}

	// 5. 弹窗打开期间直接退出应用 (runShutdown) 也会恢复原输入法
	d.ShowPopup()
	d.runShutdown()
	if mockPlat.SelectInputSourceCalls != 6 || mockPlat.LastSelectedInputSourceID != "com.apple.inputmethod.SCIM.ITABC" {
		t.Fatalf("expected runShutdown to restore ITABC, got calls=%d id=%q",
			mockPlat.SelectInputSourceCalls, mockPlat.LastSelectedInputSourceID)
	}

	// 6. 快捷短语面板无唤醒搜索框：即便开启 ForcePopupInputSource 且当前为豆包等中文输入法，ShowPhrasesPopup / HidePhrasesPopup 也绝不切换输入法阻塞 ⌘V
	mockPlat.SetCurrentInputSource("com.bytedance.inputmethod.doubaoime")
	beforeCalls := mockPlat.SelectInputSourceCalls
	d.ShowPhrasesPopup()
	d.HidePhrasesPopup()
	if mockPlat.SelectInputSourceCalls != beforeCalls {
		t.Fatalf("expected ShowPhrasesPopup/HidePhrasesPopup to never churn input source, got calls=%d (before=%d)",
			mockPlat.SelectInputSourceCalls, beforeCalls)
	}

	b := NewClipGearBinding(t.TempDir(), cfgMgr, nil, mockPlat, nil, nil)
	sources, err := b.ListInputSources()
	if err != nil || len(sources) != 2 || sources[0].ID != "com.apple.keylayout.ABC" {
		t.Fatalf("ListInputSources() unexpected: %+v, err=%v", sources, err)
	}
}

func TestInputSourcesMatch_WindowsAndDarwinTokens(t *testing.T) {
	cases := []struct {
		cur  string
		tgt  string
		want bool
	}{
		{"com.apple.keylayout.ABC", "com.apple.keylayout.ABC", true},
		{"com.apple.inputmethod.SCIM.ITABC", "com.apple.keylayout.ABC", false},
		{"winstate:04090409:-:0", "win:en", true},
		{"winstate:08040804:0:0", "win:en", true},
		{"winstate:08040804:1:1", "win:en", false},
		{"winstate:08040804:1:1", "win:zh", true},
		{"winstate:08040804:0:0", "win:zh", false},
		{"winstate:08040804:1:1", "hkl:08040804", true},
		{"winstate:04090409:-:0", "hkl:08040804", false},
	}
	for _, tc := range cases {
		if got := platform.InputSourcesMatch(tc.cur, tc.tgt); got != tc.want {
			t.Fatalf("InputSourcesMatch(%q, %q) = %v, want %v", tc.cur, tc.tgt, got, tc.want)
		}
	}
}

func TestDesktopApp_KeepAwakeMenuLabelsShortcutToggleAndShutdownRelease(t *testing.T) {
	if got := formatKeepAwakeMenuLabelForOS("darwin", ""); got != "阻止休眠" {
		t.Fatalf("darwin empty label = %q, want 阻止休眠", got)
	}
	if got := formatKeepAwakeMenuLabelForOS("darwin", "Alt+Shift+K"); got != "阻止休眠 (⌥⇧K)" {
		t.Fatalf("darwin shortcut label = %q, want 阻止休眠 (⌥⇧K)", got)
	}
	if got := formatKeepAwakeMenuLabelForOS("windows", "Alt+Shift+K"); got != "阻止休眠 (Alt+Shift+K)" {
		t.Fatalf("windows shortcut label = %q, want 阻止休眠 (Alt+Shift+K)", got)
	}

	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	kaMgr := NewKeepAwakeManager(cfgMgr, mockPlat, nil)
	d := &DesktopApp{
		cfgMgr:       cfgMgr,
		winInt:       mockPlat,
		keepAwakeMgr: kaMgr,
		emitFn:       func(string, any) {},
	}

	// 未启用时快捷键触发安全忽略
	d.ToggleKeepAwakeFromShortcut()
	if mockPlat.PreventSleepActive {
		t.Fatal("expected ToggleKeepAwakeFromShortcut to be ignored while disabled")
	}

	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.KeepAwakeEnabled = true
		c.KeepAwakeMode = model.KeepAwakeModeDisplay
		return nil
	}); err != nil {
		t.Fatalf("cfgMgr.Update() error = %v", err)
	}

	d.ToggleKeepAwakeFromShortcut()
	if !mockPlat.PreventSleepActive || !mockPlat.PreventDisplaySleep {
		t.Fatalf("expected PreventSleepActive=true PreventDisplaySleep=true, got active=%v display=%v",
			mockPlat.PreventSleepActive, mockPlat.PreventDisplaySleep)
	}

	// 退出应用 (runShutdown) 自动释放防休眠断言
	d.runShutdown()
	if mockPlat.PreventSleepActive || mockPlat.PreventDisplaySleep {
		t.Fatalf("expected runShutdown to release sleep prevention, got active=%v display=%v",
			mockPlat.PreventSleepActive, mockPlat.PreventDisplaySleep)
	}
}
