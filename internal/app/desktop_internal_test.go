package app

import (
	"bytes"
	"image/png"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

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

	// Linux / Omarchy formatting & shortcut validation (uses "Super" instead of "Win", allows Super+V if free in WM)
	if got := formatShortcutForOS("linux", "Shift+Super+V"); got != "Shift+Super+V" {
		t.Fatalf("formatShortcutForOS(linux, Shift+Super+V) = %q, want Shift+Super+V", got)
	}
	if got := formatShowMenuLabelForOS("linux", "Alt+Shift+V"); got != "显示 ClipGear (Alt+Shift+V)" {
		t.Fatalf("formatShowMenuLabelForOS(linux, Alt+Shift+V) = %q", got)
	}
	linuxCfg := config.DefaultConfigForOS("linux")
	if err := validateAndNormalizeShortcutsForOS("linux", &linuxCfg); err != nil {
		t.Fatalf("expected default Linux shortcuts to pass validation, got %v", err)
	}
	linuxCfg.GlobalShortcut = "Shift+Super+V"
	if err := validateAndNormalizeShortcutsForOS("linux", &linuxCfg); err != nil {
		t.Fatalf("expected Shift+Super+V to pass Linux validation, got %v", err)
	}
	linuxSysReserved := config.DefaultConfigForOS("linux")
	linuxSysReserved.GlobalShortcut = "Ctrl+Q"
	if err := validateAndNormalizeShortcutsForOS("linux", &linuxSysReserved); err == nil {
		t.Fatal("expected Ctrl+Q to be rejected as reserved shortcut on Linux")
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

type mockDynamicOriginPlatform struct {
	*platform.MockPlatform
}

func (m *mockDynamicOriginPlatform) ComputePopupOrigin(pos platform.PopupPosition, _, _ int) (int, int, error) {
	if pos == platform.PositionCenter {
		return 526, 210, nil
	}
	return 1044, 33, nil
}

func TestDesktopApp_ScratchpadDragPinPositionPersistenceAndScreenClamp(t *testing.T) {
	cfgPath := t.TempDir() + "/config.json"
	cfgMgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := &mockDynamicOriginPlatform{MockPlatform: platform.NewMockPlatform()}

	var (
		posHistory       [][2]int
		curX, curY       int
		visible          bool
		configChangedCnt atomic.Int32
		workAreas        = []application.Rect{
			{X: 0, Y: 25, Width: 1512, Height: 957},
			{X: 1512, Y: 0, Width: 2560, Height: 1440},
		}
	)

	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(eventName string, _ any) {
			if eventName == "config:changed" {
				configChangedCnt.Add(1)
			}
		},
		setScratchpadPosFn: func(x, y int) {
			curX, curY = x, y
			posHistory = append(posHistory, [2]int{x, y})
		},
		getScratchpadPosFn: func() (int, int, bool) {
			return curX, curY, true
		},
		isScratchpadVisFn: func() bool {
			return visible
		},
		getScreenWorkAreasFn: func() []application.Rect {
			return workAreas
		},
	}
	d.setupConfigSync()
	defer func() {
		if d.unsubCfg != nil {
			d.unsubCfg()
		}
	}()

	binding := NewClipGearBinding(t.TempDir(), cfgMgr, nil, mockPlat, d, d)

	// 1. 首次唤起随手记：使用默认弹窗原点，且程序内部的 SetPosition 触发 WindowDidMove 不会误标自定义位置
	d.ShowScratchpadPopup()
	visible = true
	d.onScratchpadWindowMoved()
	if len(posHistory) != 1 || curX != 1044 || curY != 33 {
		t.Fatalf("initial ShowScratchpadPopup() pos = (%d, %d), history=%v, want (1044, 33)", curX, curY, posHistory)
	}
	if cfgMgr.Get().ScratchpadCustomPos {
		t.Fatal("expected programmatic SetPosition not to mark ScratchpadCustomPos=true")
	}

	// 2. 用户拖动随手记到副屏 (2200, 180) 并钉住 (Pin)：再次调用 ShowScratchpadPopup（如「追加到随手记」）绝不跳位
	curX, curY = 2200, 180
	binding.StartScratchpadDrag()
	d.onScratchpadWindowMoved()
	binding.SetScratchpadPinned(true)
	if mockPlat.StartWindowDragCalls != 1 {
		t.Fatalf("expected StartWindowDragCalls=1, got %d", mockPlat.StartWindowDragCalls)
	}
	if !d.scratchpadPinned.Load() {
		t.Fatal("expected scratchpadPinned=true")
	}

	prevPosLen := len(posHistory)
	d.ShowScratchpadPopup()
	if len(posHistory) != prevPosLen || curX != 2200 || curY != 180 {
		t.Fatalf("ShowScratchpadPopup() while already visible/pinned repositioned window: history=%v", posHistory)
	}

	// 3. 收起随手记时立即刷盘坐标，且仅坐标落盘不广播冗余 config:changed；重新唤起（含重启新建实例）恢复原位
	d.HideScratchpadPopup()
	visible = false
	if gotCfg := cfgMgr.Get(); !gotCfg.ScratchpadCustomPos || gotCfg.ScratchpadPosX != 2200 || gotCfg.ScratchpadPosY != 180 {
		t.Fatalf("expected persisted custom scratchpad pos (2200, 180), got %+v", gotCfg)
	}
	if configChangedCnt.Load() != 0 {
		t.Fatalf("expected 0 config:changed events from local scratchpad coordinate save, got %d", configChangedCnt.Load())
	}

	curX, curY = 0, 0
	d.ShowScratchpadPopup()
	visible = true
	if curX != 2200 || curY != 180 {
		t.Fatalf("reopen ShowScratchpadPopup() pos = (%d, %d), want saved (2200, 180)", curX, curY)
	}

	// 模拟重启后新建 DesktopApp 实例读取同一份磁盘配置
	var restartedX, restartedY int
	dRestarted := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(string, any) {},
		setScratchpadPosFn: func(x, y int) {
			restartedX, restartedY = x, y
		},
		getScreenWorkAreasFn: func() []application.Rect {
			return workAreas
		},
	}
	dRestarted.ShowScratchpadPopup()
	if restartedX != 2200 || restartedY != 180 {
		t.Fatalf("restarted DesktopApp pos = (%d, %d), want persisted (2200, 180)", restartedX, restartedY)
	}

	// 4. 修改无关偏好设置（如深色主题）保留随手记自定义位置；拔掉外接副屏后重开自动救援回主屏可见工作区
	nextCfg := cfgMgr.Get()
	nextCfg.Theme = "dark"
	if _, err := binding.UpdateConfig(nextCfg); err != nil {
		t.Fatalf("UpdateConfig(theme=dark) error = %v", err)
	}
	if gotCfg := cfgMgr.Get(); !gotCfg.ScratchpadCustomPos || gotCfg.ScratchpadPosX != 2200 {
		t.Fatalf("expected UpdateConfig(theme) to preserve custom scratchpad position, got %+v", gotCfg)
	}

	visible = false
	workAreas = []application.Rect{{X: 0, Y: 25, Width: 1512, Height: 957}}
	d.ShowScratchpadPopup()
	visible = true
	wantClampedX := 1512 - ScratchpadPopupWidth - 8
	if curX != wantClampedX || curY != 180 {
		t.Fatalf("disconnected monitor rescue pos = (%d, %d), want (%d, 180)", curX, curY, wantClampedX)
	}

	// 用户刻意将随手记半藏于屏幕右侧边缘（仍保留 >=96px 顶栏可抓取区域）时，保持原像素坐标不强制推回
	if tx, ty := clampScratchpadPositionToWorkAreas(1320, 200, ScratchpadPopupWidth, ScratchpadPopupHeight, workAreas); tx != 1320 || ty != 200 {
		t.Fatalf("edge-tucked position clamped to (%d, %d), want exact (1320, 200)", tx, ty)
	}

	// 5. 双击手柄调用 ResetScratchpadPosition 立即回到默认原点；若用户在偏好设置切换弹窗位置同样自动重置
	binding.ResetScratchpadPosition()
	if curX != 1044 || curY != 33 || cfgMgr.Get().ScratchpadCustomPos {
		t.Fatalf("ResetScratchpadPosition() pos=(%d,%d) custom=%v, want (1044,33) custom=false",
			curX, curY, cfgMgr.Get().ScratchpadCustomPos)
	}

	curX, curY = 360, 280
	binding.StartScratchpadDrag()
	d.onScratchpadWindowMoved()
	d.HideScratchpadPopup()
	visible = false
	if !cfgMgr.Get().ScratchpadCustomPos {
		t.Fatal("expected custom position recorded before PopupPosition switch")
	}

	centerCfg := cfgMgr.Get()
	centerCfg.PopupPosition = "center"
	if _, err := binding.UpdateConfig(centerCfg); err != nil {
		t.Fatalf("UpdateConfig(popupPosition=center) error = %v", err)
	}
	if cfgMgr.Get().ScratchpadCustomPos {
		t.Fatal("expected changing PopupPosition in Settings to reset ScratchpadCustomPos")
	}
	d.ShowScratchpadPopup()
	if curX != 526 || curY != 210 {
		t.Fatalf("ShowScratchpadPopup() after switching to center = (%d, %d), want (526, 210)", curX, curY)
	}
}

type mockTrayAndCenterOriginPlatform struct {
	*platform.MockPlatform
	trayClickCalls int
}

func (m *mockTrayAndCenterOriginPlatform) ComputePopupOrigin(pos platform.PopupPosition, _, _ int) (int, int, error) {
	if pos == platform.PositionCenter {
		return 510, 190, nil
	}
	return 1044, 33, nil
}

func (m *mockTrayAndCenterOriginPlatform) ComputeTrayPopupOrigin(_ bool, _, _ int) (int, int, error) {
	m.trayClickCalls++
	return 1409, 33, nil
}

func TestDesktopApp_PopupAndPhrasesDragPositionPersistenceIndependenceAndReset(t *testing.T) {
	cfgPath := t.TempDir() + "/config.json"
	cfgMgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := &mockTrayAndCenterOriginPlatform{MockPlatform: platform.NewMockPlatform()}

	var (
		popupX, popupY     int
		popupVis           bool
		phrasesX, phrasesY int
		phrasesVis         bool
		configChangedCnt   atomic.Int32
		lastPopupCustom    bool
		lastPhrasesCustom  bool
		resetPanels        []string
		workAreas          = []application.Rect{
			{X: 0, Y: 25, Width: 1512, Height: 957},
			{X: 1512, Y: 0, Width: 2560, Height: 1440},
		}
	)

	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(eventName string, payload any) {
			switch eventName {
			case "config:changed":
				configChangedCnt.Add(1)
			case "popup:shown":
				if m, ok := payload.(map[string]any); ok {
					lastPopupCustom, _ = m["customPosition"].(bool)
				}
			case "phrases:shown":
				if m, ok := payload.(map[string]any); ok {
					lastPhrasesCustom, _ = m["customPosition"].(bool)
				}
			case "panel:position-reset":
				if m, ok := payload.(map[string]any); ok {
					if p, ok := m["panel"].(string); ok {
						resetPanels = append(resetPanels, p)
					}
				}
			}
		},
		setPopupPosFn: func(x, y int) {
			popupX, popupY = x, y
		},
		getPopupPosFn: func() (int, int, bool) {
			return popupX, popupY, true
		},
		isPopupVisFn: func() bool {
			return popupVis
		},
		setPhrasesPosFn: func(x, y int) {
			phrasesX, phrasesY = x, y
		},
		getPhrasesPosFn: func() (int, int, bool) {
			return phrasesX, phrasesY, true
		},
		isPhrasesVisFn: func() bool {
			return phrasesVis
		},
		getScreenWorkAreasFn: func() []application.Rect {
			return workAreas
		},
	}
	d.setupConfigSync()
	defer func() {
		if d.unsubCfg != nil {
			d.unsubCfg()
		}
	}()

	binding := NewClipGearBinding(t.TempDir(), cfgMgr, nil, mockPlat, d, d)

	// 1. 首次唤起剪贴板与快捷短语：均走默认定位，且程序内部 SetPosition 不会误记为自定义位置
	d.ShowPopup()
	popupVis = true
	d.onPopupWindowMoved()
	if popupX != 1044 || popupY != 33 || lastPopupCustom || cfgMgr.Get().PopupCustomPos {
		t.Fatalf("initial ShowPopup() pos=(%d,%d) custom=%v, want (1044,33) custom=false", popupX, popupY, lastPopupCustom)
	}

	// 2. 用户拖动剪贴板到 (280, 160)，随后直接切换呼出快捷短语：
	//    剪贴板位置在切换隐藏前立即落盘，且快捷短语保持独立默认位置 (1044, 33)
	popupX, popupY = 280, 160
	binding.StartPopupDrag()
	d.onPopupWindowMoved()
	if mockPlat.StartWindowDragCalls != 1 {
		t.Fatalf("expected StartWindowDragCalls=1 after StartPopupDrag, got %d", mockPlat.StartWindowDragCalls)
	}

	d.ShowPhrasesPopup()
	popupVis = false
	phrasesVis = true
	d.onPhrasesWindowMoved()
	if gotCfg := cfgMgr.Get(); !gotCfg.PopupCustomPos || gotCfg.PopupPosX != 280 || gotCfg.PopupPosY != 160 {
		t.Fatalf("expected switching to phrases to flush popup custom pos (280,160), got %+v", gotCfg)
	}
	if phrasesX != 1044 || phrasesY != 33 || lastPhrasesCustom || cfgMgr.Get().PhrasesCustomPos {
		t.Fatalf("expected phrases popup to stay at independent default pos (1044,33), got (%d,%d) custom=%v",
			phrasesX, phrasesY, lastPhrasesCustom)
	}
	if configChangedCnt.Load() != 0 {
		t.Fatalf("expected 0 config:changed events from local popup coordinate save, got %d", configChangedCnt.Load())
	}

	// 3. 用户拖动快捷短语到副屏 (2100, 240)，随后通过托盘点击唤起剪贴板：
	//    快捷短语坐标自动落盘；剪贴板即使通过托盘点击唤起也优先记住用户拖动的 (280, 160)
	phrasesX, phrasesY = 2100, 240
	binding.StartPhrasesDrag()
	d.onPhrasesWindowMoved()
	if mockPlat.StartWindowDragCalls != 2 {
		t.Fatalf("expected StartWindowDragCalls=2 after StartPhrasesDrag, got %d", mockPlat.StartWindowDragCalls)
	}

	popupX, popupY = 0, 0
	trayCallsBefore := mockPlat.trayClickCalls
	d.togglePopupInternal(true)
	phrasesVis = false
	popupVis = true
	if popupX != 280 || popupY != 160 || !lastPopupCustom {
		t.Fatalf("tray click ShowPopup with custom pos = (%d,%d) custom=%v, want (280,160) custom=true",
			popupX, popupY, lastPopupCustom)
	}
	if mockPlat.trayClickCalls != trayCallsBefore {
		t.Fatalf("expected custom popup position to bypass tray origin, trayClickCalls=%d -> %d",
			trayCallsBefore, mockPlat.trayClickCalls)
	}
	if gotCfg := cfgMgr.Get(); !gotCfg.PhrasesCustomPos || gotCfg.PhrasesPosX != 2100 || gotCfg.PhrasesPosY != 240 {
		t.Fatalf("expected phrases custom pos (2100,240) persisted, got %+v", gotCfg)
	}

	// 4. 模拟重启新建实例与拔掉副屏：两个面板均从磁盘恢复，副屏上的快捷短语被自动救援回主屏工作区
	var restartedPopupX, restartedPopupY, restartedPhrasesX, restartedPhrasesY int
	workAreas = []application.Rect{{X: 0, Y: 25, Width: 1512, Height: 957}}
	dRestarted := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(string, any) {},
		setPopupPosFn: func(x, y int) {
			restartedPopupX, restartedPopupY = x, y
		},
		setPhrasesPosFn: func(x, y int) {
			restartedPhrasesX, restartedPhrasesY = x, y
		},
		getScreenWorkAreasFn: func() []application.Rect {
			return workAreas
		},
	}
	dRestarted.ShowPopup()
	dRestarted.ShowPhrasesPopup()
	wantClampedPhrasesX := 1512 - PhrasesPopupWidth - 8
	if restartedPopupX != 280 || restartedPopupY != 160 {
		t.Fatalf("restarted popup pos = (%d,%d), want (280,160)", restartedPopupX, restartedPopupY)
	}
	if restartedPhrasesX != wantClampedPhrasesX || restartedPhrasesY != 240 {
		t.Fatalf("restarted phrases rescued pos = (%d,%d), want (%d,240)", restartedPhrasesX, restartedPhrasesY, wantClampedPhrasesX)
	}

	// 5. 修改无关设置（如切换深色主题）保留两者自定义位置；单独重置剪贴板不影响快捷短语，且剪贴板恢复托盘点击定位
	nextCfg := cfgMgr.Get()
	nextCfg.Theme = "dark"
	if _, err := binding.UpdateConfig(nextCfg); err != nil {
		t.Fatalf("UpdateConfig(theme=dark) error = %v", err)
	}
	if got := cfgMgr.Get(); !got.PopupCustomPos || !got.PhrasesCustomPos {
		t.Fatalf("expected UpdateConfig(theme) to preserve both custom positions, got %+v", got)
	}

	binding.ResetPopupPosition()
	if popupX != 1044 || popupY != 33 || cfgMgr.Get().PopupCustomPos {
		t.Fatalf("ResetPopupPosition() pos=(%d,%d) custom=%v, want (1044,33) false",
			popupX, popupY, cfgMgr.Get().PopupCustomPos)
	}
	if !cfgMgr.Get().PhrasesCustomPos {
		t.Fatal("expected ResetPopupPosition() not to clear PhrasesCustomPos")
	}
	d.HidePopup()
	popupVis = false
	d.togglePopupInternal(true)
	if popupX != 1409 || popupY != 33 {
		t.Fatalf("tray click after ResetPopupPosition() = (%d,%d), want tray origin (1409,33)", popupX, popupY)
	}

	// 6. 单独重置快捷短语，以及在偏好设置切换全局弹窗唤起位置时联动重置全部自定义坐标
	binding.ResetPhrasesPosition()
	if phrasesX != 1044 || phrasesY != 33 || cfgMgr.Get().PhrasesCustomPos {
		t.Fatalf("ResetPhrasesPosition() pos=(%d,%d) custom=%v, want (1044,33) false",
			phrasesX, phrasesY, cfgMgr.Get().PhrasesCustomPos)
	}
	if len(resetPanels) != 2 || resetPanels[0] != "popup" || resetPanels[1] != "phrases" {
		t.Fatalf("expected panel:position-reset events [popup phrases], got %v", resetPanels)
	}

	popupX, popupY = 300, 200
	binding.StartPopupDrag()
	d.onPopupWindowMoved()
	d.HidePopup()
	phrasesX, phrasesY = 420, 260
	binding.StartPhrasesDrag()
	d.onPhrasesWindowMoved()
	d.HidePhrasesPopup()
	if !cfgMgr.Get().PopupCustomPos || !cfgMgr.Get().PhrasesCustomPos {
		t.Fatal("expected both custom positions recorded before PopupPosition switch")
	}

	centerCfg := cfgMgr.Get()
	centerCfg.PopupPosition = "center"
	if _, err := binding.UpdateConfig(centerCfg); err != nil {
		t.Fatalf("UpdateConfig(popupPosition=center) error = %v", err)
	}
	if cfgMgr.Get().PopupCustomPos || cfgMgr.Get().PhrasesCustomPos {
		t.Fatalf("expected switching PopupPosition in Settings to reset both custom positions, got %+v", cfgMgr.Get())
	}
	d.ShowPopup()
	d.ShowPhrasesPopup()
	if popupX != 510 || popupY != 190 || phrasesX != 510 || phrasesY != 190 {
		t.Fatalf("positions after switching to center: popup=(%d,%d) phrases=(%d,%d), want (510,190)",
			popupX, popupY, phrasesX, phrasesY)
	}
}

func TestDesktopApp_PreShowPopupHookAndIdempotentPopupHiddenEvent(t *testing.T) {
	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()

	var eventsLog []string
	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(eventName string, _ any) {
			eventsLog = append(eventsLog, eventName)
		},
	}
	d.SetPreShowPopupHook(func() {
		eventsLog = append(eventsLog, "hook:pre_show_flush")
	})

	// 未曾展示过主窗口时调用 HidePopup 不误发 popup:hidden
	d.HidePopup()
	if len(eventsLog) != 0 {
		t.Fatalf("expected no events on HidePopup before ShowPopup, got %v", eventsLog)
	}

	// ShowPopup 先执行 preShow 剪贴板即时冲洗钩子，再发送 popup:shown
	d.ShowPopup()
	if len(eventsLog) != 2 || eventsLog[0] != "hook:pre_show_flush" || eventsLog[1] != "popup:shown" {
		t.Fatalf("unexpected ShowPopup event order: %v", eventsLog)
	}

	// HidePopup 紧跟 hidePopupOnBlur：仅广播一次 popup:hidden
	d.HidePopup()
	d.hidePopupOnBlur()
	if len(eventsLog) != 3 || eventsLog[2] != "popup:hidden" {
		t.Fatalf("expected exactly one popup:hidden after HidePopup + blur, got %v", eventsLog)
	}
}

func TestDesktopApp_PopupPinToTopDefaultOffBlurKeepOpenAndCoexistWithPanels(t *testing.T) {
	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.ForcePopupInputSource = true
		c.PopupInputSourceID = "com.apple.keylayout.ABC"
		return nil
	}); err != nil {
		t.Fatalf("cfgMgr.Update() error = %v", err)
	}

	mockPlat := platform.NewMockPlatform()
	mockPlat.SetCurrentInputSource("com.apple.inputmethod.SCIM.ITABC")

	var (
		popupVis        bool
		lastShownPinned bool
		hiddenCount     int
	)
	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		isPopupVisFn: func() bool {
			return popupVis
		},
		emitFn: func(eventName string, payload any) {
			switch eventName {
			case "popup:shown":
				if m, ok := payload.(map[string]any); ok {
					lastShownPinned, _ = m["pinned"].(bool)
				}
			case "popup:hidden":
				hiddenCount++
			}
		},
	}
	binding := NewClipGearBinding(t.TempDir(), cfgMgr, nil, mockPlat, d, d)

	// 1. 默认不固定置顶：首次唤起 pinned=false
	if d.IsPopupPinned() {
		t.Fatal("expected IsPopupPinned() false by default")
	}
	d.ShowPopup()
	popupVis = true
	if lastShownPinned || d.IsPopupPinned() {
		t.Fatalf("expected initial popup:shown pinned=false, got shown=%v state=%v", lastShownPinned, d.IsPopupPinned())
	}
	if mockPlat.LastSelectedInputSourceID != "com.apple.keylayout.ABC" {
		t.Fatalf("expected input source switched to ABC on ShowPopup, got %q", mockPlat.LastSelectedInputSourceID)
	}

	// 2. 用户点击钉住置顶后切到外部应用复制对比：失焦不隐藏窗口，但自动恢复原输入法并收起右键菜单状态
	binding.SetPopupPinned(true)
	d.SetContextMenuOpen(true)
	if !d.IsPopupPinned() {
		t.Fatal("expected IsPopupPinned() true after SetPopupPinned(true)")
	}

	d.hidePopupOnBlur()
	if hiddenCount != 0 || !d.IsPopupPinned() {
		t.Fatalf("expected pinned popup to stay open on blur (hiddenCount=%d, pinned=%v)", hiddenCount, d.IsPopupPinned())
	}
	if d.contextMenuOpen.Load() {
		t.Fatal("expected contextMenuOpen reset on pinned popup blur")
	}
	if mockPlat.LastSelectedInputSourceID != "com.apple.inputmethod.SCIM.ITABC" {
		t.Fatalf("expected external app input source ITABC restored when pinned popup loses focus, got %q",
			mockPlat.LastSelectedInputSourceID)
	}

	// 3. 钉住期间打开随手记、快捷短语或偏好设置，剪贴板浮窗保持固定不消失
	d.ShowScratchpadPopup()
	d.ShowPhrasesPopup()
	d.OpenSettings()
	if hiddenCount != 0 || !d.IsPopupPinned() {
		t.Fatalf("expected pinned popup preserved across sibling panels, hiddenCount=%d pinned=%v",
			hiddenCount, d.IsPopupPinned())
	}

	// 4. 主动关闭（如 Esc 或全局快捷键 TogglePopup -> HidePopup）自动解除钉住，下次唤起恢复默认不固定
	d.HidePopup()
	popupVis = false
	if hiddenCount != 1 || d.IsPopupPinned() {
		t.Fatalf("expected explicit HidePopup() to emit popup:hidden once and reset IsPopupPinned=false, got hidden=%d pinned=%v",
			hiddenCount, d.IsPopupPinned())
	}

	lastShownPinned = true
	d.ShowPopup()
	if lastShownPinned || d.IsPopupPinned() {
		t.Fatalf("expected reopened popup to default back to unpinned, got shown=%v state=%v",
			lastShownPinned, d.IsPopupPinned())
	}
}

func TestDesktopApp_PostResetPermissionStartupRequestAndArgParsing(t *testing.T) {
	if got := parseReopenSettingsRequestArg([]string{"--foo", "--reopen-settings-request=ScreenCapture"}); got != "ScreenCapture" {
		t.Fatalf("expected ScreenCapture, got %q", got)
	}
	if got := parseReopenSettingsRequestArg([]string{"--reopen-settings-request=Accessibility"}); got != "Accessibility" {
		t.Fatalf("expected Accessibility, got %q", got)
	}
	if got := parseReopenSettingsRequestArg([]string{"--reopen-settings-request=All"}); got != "" {
		t.Fatalf("expected invalid service to be ignored, got %q", got)
	}

	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	mockPlat.SetScreenCaptureTrusted(false)
	mockPlat.SetAccessibilityTrusted(false)

	d := &DesktopApp{
		cfgMgr:        cfgMgr,
		winInt:        mockPlat,
		screenshotMgr: NewScreenshotManager(cfgMgr, mockPlat, mockPlat, nil),
	}

	d.handlePostResetPermissionRequest("ScreenCapture")
	if mockPlat.ScreenCaptureRequestCalls != 1 {
		t.Fatalf("expected ScreenCaptureRequestCalls=1 on post-reset startup, got %d", mockPlat.ScreenCaptureRequestCalls)
	}
	if tab := d.ConsumePendingSettingsTab(); tab != "general" {
		t.Fatalf("expected pending settings tab 'general', got %q", tab)
	}
}

func TestDesktopApp_KeepAwakeTrayIconsAndVisualStateSync(t *testing.T) {
	normalMac := makeFallbackTrayIconPNG()
	awakeMac := makeKeepAwakeMacTrayIconPNG()
	if bytes.Equal(normalMac, awakeMac) {
		t.Fatal("expected keep-awake macOS tray icon to differ from normal tray icon")
	}
	macImg, err := png.Decode(bytes.NewReader(awakeMac))
	if err != nil {
		t.Fatalf("png.Decode(makeKeepAwakeMacTrayIconPNG) error = %v", err)
	}
	if macImg.Bounds().Dx() != 64 || macImg.Bounds().Dy() != 64 {
		t.Fatalf("expected 64x64 macOS keep-awake tray icon, got %v", macImg.Bounds())
	}
	hasAmberOpaque := false
	hasTransparent := false
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			r, g, b, a := macImg.At(x, y).RGBA()
			if a == 0 {
				hasTransparent = true
			} else if a > 0xE000 && r > g && g > b && b < 0x3000 {
				hasAmberOpaque = true
			}
		}
	}
	if !hasAmberOpaque || !hasTransparent {
		t.Fatalf("expected macOS keep-awake icon to contain amber opaque pixels and transparent background (amber=%v, transparent=%v)",
			hasAmberOpaque, hasTransparent)
	}

	normalWin := makeWindowsTrayIconPNG()
	awakeWin := makeKeepAwakeWindowsTrayIconPNG()
	if bytes.Equal(normalWin, awakeWin) {
		t.Fatal("expected keep-awake Windows/Linux tray icon to differ from normal tray icon")
	}
	winImg, err := png.Decode(bytes.NewReader(awakeWin))
	if err != nil {
		t.Fatalf("png.Decode(makeKeepAwakeWindowsTrayIconPNG) error = %v", err)
	}
	if winImg.Bounds().Dx() != 64 || winImg.Bounds().Dy() != 64 {
		t.Fatalf("expected 64x64 Windows/Linux keep-awake tray icon, got %v", winImg.Bounds())
	}

	if got := formatKeepAwakeTrayTooltip(model.KeepAwakeStatus{Active: false, Mode: model.KeepAwakeModeDisplay}); got != "ClipGear" {
		t.Fatalf("formatKeepAwakeTrayTooltip(inactive) = %q, want ClipGear", got)
	}
	if got := formatKeepAwakeTrayTooltip(model.KeepAwakeStatus{Active: true, Mode: model.KeepAwakeModeDisplay}); got != "ClipGear - 正在阻止休眠与息屏" {
		t.Fatalf("formatKeepAwakeTrayTooltip(display) = %q", got)
	}
	if got := formatKeepAwakeTrayTooltip(model.KeepAwakeStatus{Active: true, Mode: model.KeepAwakeModeSystem}); got != "ClipGear - 正在阻止系统休眠" {
		t.Fatalf("formatKeepAwakeTrayTooltip(system) = %q", got)
	}

	// 验证 KeepAwakeManager 状态变更（开启、切换模式、关闭功能开关自动释放）实时同步到托盘状态栏视觉适配器
	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	_, err = cfgMgr.Update(func(c *config.AppConfig) error {
		c.KeepAwakeEnabled = true
		c.KeepAwakeMode = model.KeepAwakeModeDisplay
		return nil
	})
	if err != nil {
		t.Fatalf("cfgMgr.Update() error = %v", err)
	}

	mockPlat := platform.NewMockPlatform()
	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(_ string, _ any) {},
	}
	kaMgr := NewKeepAwakeManager(cfgMgr, mockPlat, d)
	d.keepAwakeMgr = kaMgr
	kaMgr.SetOnChange(func(st model.KeepAwakeStatus) {
		d.applyKeepAwakeStatusToTray(st)
	})

	if _, err := kaMgr.Toggle(); err != nil {
		t.Fatalf("kaMgr.Toggle(on) error = %v", err)
	}
	if !mockPlat.TrayKeepAwakeActive || mockPlat.TrayTooltip != "ClipGear - 正在阻止休眠与息屏" {
		t.Fatalf("expected tray active with display tooltip, got active=%v tooltip=%q",
			mockPlat.TrayKeepAwakeActive, mockPlat.TrayTooltip)
	}

	sysCfg, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.KeepAwakeMode = model.KeepAwakeModeSystem
		return nil
	})
	if err != nil {
		t.Fatalf("cfgMgr.Update(system) error = %v", err)
	}
	kaMgr.SyncWithConfig(sysCfg)
	if !mockPlat.TrayKeepAwakeActive || mockPlat.TrayTooltip != "ClipGear - 正在阻止系统休眠" {
		t.Fatalf("expected tray active with system tooltip after mode change, got active=%v tooltip=%q",
			mockPlat.TrayKeepAwakeActive, mockPlat.TrayTooltip)
	}

	offCfg, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.KeepAwakeEnabled = false
		return nil
	})
	if err != nil {
		t.Fatalf("cfgMgr.Update(disable) error = %v", err)
	}
	kaMgr.SyncWithConfig(offCfg)
	if mockPlat.TrayKeepAwakeActive || mockPlat.TrayTooltip != "ClipGear" {
		t.Fatalf("expected tray restored to inactive on feature disable, got active=%v tooltip=%q",
			mockPlat.TrayKeepAwakeActive, mockPlat.TrayTooltip)
	}

	callsBeforeShutdown := mockPlat.SetTrayKeepAwakeCalls
	d.shuttingDown.Store(true)
	d.applyKeepAwakeStatusToTray(model.KeepAwakeStatus{Active: true, Mode: model.KeepAwakeModeDisplay})
	if mockPlat.SetTrayKeepAwakeCalls != callsBeforeShutdown {
		t.Fatalf("expected no tray updates while shuttingDown=true, got %d -> %d",
			callsBeforeShutdown, mockPlat.SetTrayKeepAwakeCalls)
	}
}

func TestSpecialShortcuts_ValidationOverlapRoutingAndRecordingMode(t *testing.T) {
	// 1. macOS supports simultaneous Left vs Right double-tap modifiers, Single/Double Fn, and Left vs Right combinations
	macCfg := config.DefaultConfigForOS("darwin")
	macCfg.GlobalShortcut = "doubletap+leftoption"
	macCfg.QuickPhraseShortcut = "DoubleTap+RightOption"
	macCfg.ScratchpadShortcut = "fn"
	macCfg.ScreenshotShortcut = "DoubleTap+Fn"
	macCfg.ColorPickerShortcut = "LeftAlt+C"
	macCfg.KeepAwakeShortcut = "RightAlt+C"
	macCfg.PlainPasteShortcut = "RightAlt+Enter"
	if err := validateAndNormalizeShortcutsForOS("darwin", &macCfg); err != nil {
		t.Fatalf("expected non-overlapping sided & Fn shortcuts to pass on macOS, got %v", err)
	}
	if macCfg.GlobalShortcut != "DoubleTap+LeftAlt" ||
		macCfg.QuickPhraseShortcut != "DoubleTap+RightAlt" ||
		macCfg.ScratchpadShortcut != "Fn" {
		t.Fatalf("unexpected normalized shortcuts: global=%q phrase=%q scratch=%q",
			macCfg.GlobalShortcut, macCfg.QuickPhraseShortcut, macCfg.ScratchpadShortcut)
	}

	// Menu label formatting for special triggers
	if got := formatShowMenuLabelForOS("darwin", "DoubleTap+LeftAlt"); got != "显示 ClipGear (双击 左⌥)" {
		t.Fatalf("formatShowMenuLabelForOS(darwin, DoubleTap+LeftAlt) = %q", got)
	}
	if got := formatShowMenuLabelForOS("darwin", "RightSuper+V"); got != "显示 ClipGear (右⌘V)" {
		t.Fatalf("formatShowMenuLabelForOS(darwin, RightSuper+V) = %q", got)
	}
	if got := formatShowMenuLabelForOS("windows", "DoubleTap+RightSuper"); got != "显示 ClipGear (双击 右Win)" {
		t.Fatalf("formatShowMenuLabelForOS(windows, DoubleTap+RightSuper) = %q", got)
	}

	// 2. Overlap detection: generic DoubleTap+Alt overlaps with DoubleTap+LeftAlt; generic Alt+C overlaps with LeftAlt+C
	overlapTap := macCfg
	overlapTap.QuickPhraseShortcut = "DoubleTap+Alt"
	if err := validateAndNormalizeShortcutsForOS("darwin", &overlapTap); err == nil {
		t.Fatal("expected DoubleTap+Alt and DoubleTap+LeftAlt to be rejected as overlapping")
	}
	overlapCombo := macCfg
	overlapCombo.KeepAwakeShortcut = "Alt+C"
	if err := validateAndNormalizeShortcutsForOS("darwin", &overlapCombo); err == nil {
		t.Fatal("expected Alt+C and LeftAlt+C to be rejected as overlapping")
	}

	// 3. System & popup reserved overlap detection for sided modifiers
	sidedSysReserved := config.DefaultConfigForOS("darwin")
	sidedSysReserved.GlobalShortcut = "RightSuper+Q"
	if err := validateAndNormalizeShortcutsForOS("darwin", &sidedSysReserved); err == nil {
		t.Fatal("expected RightSuper+Q to be rejected by reserved Super+Q")
	}
	sidedPopupReserved := config.DefaultConfigForOS("darwin")
	sidedPopupReserved.PlainPasteShortcut = "LeftSuper+F"
	if err := validateAndNormalizeShortcutsForOS("darwin", &sidedPopupReserved); err == nil {
		t.Fatal("expected LeftSuper+F on popup-scoped shortcut to be rejected by reserved Super+F")
	}

	// 4. Popup-scoped shortcuts reject Fn and DoubleTap+*, and Windows rejects Fn
	popupFn := config.DefaultConfigForOS("darwin")
	popupFn.PlainPasteShortcut = "Fn"
	if err := validateAndNormalizeShortcutsForOS("darwin", &popupFn); err == nil {
		t.Fatal("expected popup-scoped shortcut to reject Fn")
	}
	winFn := config.DefaultConfigForOS("windows")
	winFn.GlobalShortcut = "Fn"
	if err := validateAndNormalizeShortcutsForOS("windows", &winFn); err == nil {
		t.Fatal("expected Windows to reject Fn shortcut")
	}
	winSided := config.DefaultConfigForOS("windows")
	winSided.GlobalShortcut = "DoubleTap+LeftAlt"
	winSided.QuickPhraseShortcut = "RightCtrl+K"
	if err := validateAndNormalizeShortcutsForOS("windows", &winSided); err != nil {
		t.Fatalf("expected Windows to accept DoubleTap+LeftAlt and RightCtrl+K, got %v", err)
	}

	// 5. DesktopApp SelectiveGlobalShortcutProvider routing & recording suppression + Fn observer forwarding
	cfgMgr, err := config.NewFileManager(t.TempDir() + "/config.json")
	if err != nil {
		t.Fatalf("NewFileManager error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	var fnEvents []bool
	var popupToggles int
	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: mockPlat,
		emitFn: func(eventName string, payload any) {
			if eventName == "shortcut:fn-key" {
				if m, ok := payload.(map[string]any); ok {
					if down, ok := m["down"].(bool); ok {
						fnEvents = append(fnEvents, down)
					}
				}
			}
			if eventName == "popup:shown" {
				popupToggles++
			}
		},
	}

	if err := d.RebindGlobalShortcut("", "DoubleTap+LeftAlt"); err != nil {
		t.Fatalf("RebindGlobalShortcut(DoubleTap+LeftAlt) error = %v", err)
	}
	if mockPlat.SpecialShortcuts["global"] != "DoubleTap+LeftAlt" {
		t.Fatalf("expected MockPlatform SpecialShortcuts[global] = DoubleTap+LeftAlt, got %q", mockPlat.SpecialShortcuts["global"])
	}

	// While shortcut recording is active, global shortcut triggers are suppressed and physical Fn transitions emit events
	d.SetShortcutRecording(true)
	if !mockPlat.ShortcutRecordingActive || mockPlat.FnRecordingObserver == nil {
		t.Fatal("expected ShortcutRecordingActive=true and FnRecordingObserver installed")
	}
	mockPlat.SpecialShortcutCallbacks["global"]()
	if popupToggles != 0 {
		t.Fatalf("expected global shortcut callback to be suppressed during recording, got %d toggles", popupToggles)
	}
	mockPlat.FnRecordingObserver(true)
	mockPlat.FnRecordingObserver(false)
	if len(fnEvents) != 2 || !fnEvents[0] || fnEvents[1] {
		t.Fatalf("expected shortcut:fn-key [true, false], got %+v", fnEvents)
	}

	// Closing Settings automatically exits shortcut recording mode and restores triggering
	d.closeSettingsWindow()
	if mockPlat.ShortcutRecordingActive {
		t.Fatal("expected closeSettingsWindow to reset ShortcutRecordingActive=false")
	}
	mockPlat.SpecialShortcutCallbacks["global"]()
	if popupToggles != 1 {
		t.Fatalf("expected global shortcut callback to fire after recording ended, got %d", popupToggles)
	}

	if err := d.RebindGlobalShortcut("DoubleTap+LeftAlt", ""); err != nil {
		t.Fatalf("RebindGlobalShortcut(clear) error = %v", err)
	}
	if _, exists := mockPlat.SpecialShortcuts["global"]; exists {
		t.Fatal("expected clearing global shortcut to unregister from SelectiveGlobalShortcutProvider")
	}
}
