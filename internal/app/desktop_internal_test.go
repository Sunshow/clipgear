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
