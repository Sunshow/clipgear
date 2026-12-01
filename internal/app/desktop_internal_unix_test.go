//go:build !windows

package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
