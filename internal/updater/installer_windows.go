//go:build windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	xwin "golang.org/x/sys/windows"
)

type windowsInstaller struct {
	exePath     string
	preferSetup bool
	canInstall  bool
}

func probeDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".cg-upd-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func NewDefaultInstaller() Installer {
	exePath, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
		exePath = resolved
	}
	preferSetup := IsWindowsSetupInstall(exePath)
	canInstall := exePath != "" && probeDirWritable(filepath.Dir(exePath))
	return &windowsInstaller{
		exePath:     exePath,
		preferSetup: preferSetup,
		canInstall:  canInstall,
	}
}

func (w *windowsInstaller) CanAutoInstall() bool {
	return w.canInstall
}

func (w *windowsInstaller) PreferWindowsSetupInstaller() bool {
	return w.preferSetup
}

func (w *windowsInstaller) CleanStaleArtifacts(updatesDir string) {
	cleanCommonStaleArtifacts(updatesDir, w.exePath)
}

func startHiddenPowerShell(psCommand string, extraEnv ...string) error {
	psExe := "powershell.exe"
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		candidate := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			psExe = candidate
		}
	}
	cmd := exec.Command(
		psExe,
		"-NoProfile",
		"-NonInteractive",
		"-WindowStyle",
		"Hidden",
		"-Command",
		psCommand,
	)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: xwin.CREATE_NEW_PROCESS_GROUP | xwin.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (w *windowsInstaller) InstallAndRestart(_ context.Context, packagePath string, _ string, triggerQuit func()) error {
	if !w.canInstall || w.exePath == "" {
		return errors.New("当前程序所在目录无写入权限（如受保护系统目录），请前往发布页下载安装包手动运行升级")
	}

	lowerPkg := strings.ToLower(packagePath)
	pidStr := strconv.Itoa(os.Getpid())
	installDir := filepath.Dir(w.exePath)

	switch {
	case strings.HasSuffix(lowerPkg, ".exe"):
		const setupScript = `
Wait-Process -Id ([int]$env:CG_OLD_PID) -Timeout 20 -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 300
Start-Process -FilePath $env:CG_SETUP_EXE -ArgumentList @('/S', ('/D=' + $env:CG_INSTALL_DIR)) -Wait
Remove-Item -LiteralPath $env:CG_SETUP_EXE -Force -ErrorAction SilentlyContinue
if (Test-Path -LiteralPath $env:CG_TARGET_EXE) {
  Start-Process -FilePath $env:CG_TARGET_EXE
}
`
		if err := startHiddenPowerShell(
			setupScript,
			"CG_OLD_PID="+pidStr,
			"CG_SETUP_EXE="+packagePath,
			"CG_INSTALL_DIR="+installDir,
			"CG_TARGET_EXE="+w.exePath,
		); err != nil {
			return fmt.Errorf("启动安装向导失败: %w", err)
		}

	case strings.HasSuffix(lowerPkg, ".zip"):
		newExe := w.exePath + ".new"
		oldExe := w.exePath + ".old"
		_ = os.Remove(newExe)
		_ = os.Remove(oldExe)

		if err := ExtractExeFromPortableZip(packagePath, newExe); err != nil {
			return err
		}
		if err := os.Rename(w.exePath, oldExe); err != nil {
			_ = os.Remove(newExe)
			return fmt.Errorf("备份旧版本可执行文件失败: %w", err)
		}
		if err := os.Rename(newExe, w.exePath); err != nil {
			_ = os.Rename(oldExe, w.exePath)
			_ = os.Remove(newExe)
			return fmt.Errorf("替换新版本可执行文件失败: %w", err)
		}

		const relaunchScript = `
Wait-Process -Id ([int]$env:CG_OLD_PID) -Timeout 20 -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 250
Remove-Item -LiteralPath $env:CG_OLD_EXE -Force -ErrorAction SilentlyContinue
Remove-Item -LiteralPath $env:CG_ZIP_FILE -Force -ErrorAction SilentlyContinue
if (Test-Path -LiteralPath $env:CG_TARGET_EXE) {
  Start-Process -FilePath $env:CG_TARGET_EXE
}
`
		if err := startHiddenPowerShell(
			relaunchScript,
			"CG_OLD_PID="+pidStr,
			"CG_OLD_EXE="+oldExe,
			"CG_ZIP_FILE="+packagePath,
			"CG_TARGET_EXE="+w.exePath,
		); err != nil {
			return fmt.Errorf("启动重启助手失败: %w", err)
		}

	default:
		return fmt.Errorf("不支持的 Windows 更新包格式: %s", filepath.Base(packagePath))
	}

	if triggerQuit != nil {
		triggerQuit()
	}
	return nil
}
