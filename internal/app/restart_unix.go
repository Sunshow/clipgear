//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"clipgear/internal/updater"
)

func spawnDetachedRelaunch() error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil && resolved != "" {
		exePath = resolved
	}

	pidStr := strconv.Itoa(os.Getpid())
	var cmd *exec.Cmd
	if appBundle, ok := updater.ResolveMacAppBundleFromExePath(exePath); ok && appBundle != "" {
		script := `i=0; while [ "$i" -lt 50 ]; do kill -0 "$1" 2>/dev/null || break; sleep 0.1; i=$((i+1)); done; open "$2"`
		cmd = exec.Command("/bin/sh", "-c", script, "clipgear-relaunch", pidStr, appBundle)
	} else {
		script := `i=0; while [ "$i" -lt 50 ]; do kill -0 "$1" 2>/dev/null || break; sleep 0.1; i=$((i+1)); done; exec "$2"`
		cmd = exec.Command("/bin/sh", "-c", script, "clipgear-relaunch", pidStr, exePath)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
