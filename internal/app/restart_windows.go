//go:build windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	xwin "golang.org/x/sys/windows"
)

func spawnDetachedRelaunch() error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil && resolved != "" {
		exePath = resolved
	}

	psExe := "powershell.exe"
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		candidate := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if st, statErr := os.Stat(candidate); statErr == nil && !st.IsDir() {
			psExe = candidate
		}
	}
	psScript := `$oldPid = [int]$env:CG_OLD_PID; for ($i=0; $i -lt 50; $i++) { if (-not (Get-Process -Id $oldPid -ErrorAction SilentlyContinue)) { break }; Start-Sleep -Milliseconds 100 }; Start-Process -FilePath $env:CG_EXE_PATH`
	cmd := exec.Command(psExe, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psScript)
	cmd.Env = append(os.Environ(),
		"CG_OLD_PID="+strconv.Itoa(os.Getpid()),
		"CG_EXE_PATH="+exePath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: xwin.CREATE_NEW_PROCESS_GROUP | xwin.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func spawnDetachedPermissionResetAndRelaunch(service string) error {
	if _, err := validateTCCResetService(service); err != nil {
		return err
	}
	return spawnDetachedRelaunch()
}
