package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"clipgear/internal/platform"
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

func TestOpenDataDirectory_ReapsChildProcessWithoutZombie(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "child.pid")

	if err := startAndReapCommand("sh", "-c", "echo $$ > "+pidFile); err != nil {
		t.Fatalf("startAndReapCommand() error = %v", err)
	}

	var pid int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(pidFile)
		if err == nil {
			if parsed, pErr := strconv.Atoi(strings.TrimSpace(string(raw))); pErr == nil && parsed > 0 {
				pid = parsed
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("failed to capture child PID")
	}

	// 若未调用 cmd.Wait()，子进程会残留为 zombie，syscall.Kill(pid, 0) 将持续返回 nil；
	// 正确回收后内核移除进程表项，应返回 ESRCH。
	reaped := false
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			reaped = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !reaped {
		t.Fatalf("child process pid=%d was not reaped (zombie leak)", pid)
	}

	// 验证 ClipGearBinding.OpenDataDirectory 正常路径与错误路径
	bOK := &ClipGearBinding{dataDir: tmp, openCmd: "true"}
	if err := bOK.OpenDataDirectory(); err != nil {
		t.Fatalf("OpenDataDirectory(true) error = %v", err)
	}
	bBad := &ClipGearBinding{dataDir: tmp, openCmd: "/nonexistent-binary-clipgear-test"}
	if err := bBad.OpenDataDirectory(); err == nil {
		t.Fatal("expected error for nonexistent open command")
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
	if got := normalizeWailsAccelerator("Shift+Super+V"); got != "Shift+CmdOrCtrl+V" {
		t.Fatalf("normalizeWailsAccelerator(Shift+Super+V) = %q", got)
	}
	if got := normalizeWailsAccelerator("Alt+Super+ArrowLeft"); got != "Alt+CmdOrCtrl+Left" {
		t.Fatalf("normalizeWailsAccelerator(Alt+Super+ArrowLeft) = %q", got)
	}
	if got := formatShowMenuLabel("Shift+Super+V"); got != "显示 ClipGear (⇧⌘V)" {
		t.Fatalf("formatShowMenuLabel(Shift+Super+V) = %q", got)
	}
	if got := formatShowMenuLabel("  "); got != "显示 ClipGear" {
		t.Fatalf("formatShowMenuLabel(empty) = %q", got)
	}
}
