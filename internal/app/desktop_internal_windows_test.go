//go:build windows

package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenDataDirectory_ReapsChildProcessOnWindows(t *testing.T) {
	tmp := t.TempDir()
	markerFile := filepath.Join(tmp, "done.txt")

	if err := startAndReapCommand("cmd", "/c", `echo ok > "`+markerFile+`"`); err != nil {
		t.Fatalf("startAndReapCommand() error = %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(markerFile); err == nil && len(raw) > 0 {
			found = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !found {
		t.Fatal("expected child command on Windows to run and write marker file")
	}

	bBad := &ClipGearBinding{dataDir: tmp, openCmd: `C:\nonexistent-clipgear-test-bin.exe`}
	if err := bBad.OpenDataDirectory(); err == nil {
		t.Fatal("expected error for nonexistent open command")
	}
}
