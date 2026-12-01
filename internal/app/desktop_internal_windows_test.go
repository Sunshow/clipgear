//go:build windows

package app

import (
	"os"
	"testing"
)

func TestOpenDataDirectory_ReapsChildProcessOnWindows(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() error = %v", err)
	}

	if err := startAndReapCommand(exe, "-test.run=^$"); err != nil {
		t.Fatalf("startAndReapCommand() error = %v", err)
	}

	bOK := &ClipGearBinding{dataDir: "-test.run=^$", openCmd: exe}
	if err := bOK.OpenDataDirectory(); err != nil {
		t.Fatalf("OpenDataDirectory(exe) error = %v", err)
	}

	bBad := &ClipGearBinding{dataDir: t.TempDir(), openCmd: `C:\nonexistent-clipgear-test-bin.exe`}
	if err := bBad.OpenDataDirectory(); err == nil {
		t.Fatal("expected error for nonexistent open command")
	}
}
