//go:build darwin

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

	"golang.org/x/sys/unix"
)

type darwinInstaller struct {
	exePath       string
	appBundlePath string
	canInstall    bool
}

func NewDefaultInstaller() Installer {
	exePath, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
		exePath = resolved
	}
	appBundle, ok := ResolveMacAppBundleFromExePath(exePath)
	canInstall := false
	if ok {
		parentDir := filepath.Dir(appBundle)
		if err := unix.Access(parentDir, unix.W_OK); err == nil {
			canInstall = true
		}
	}
	return &darwinInstaller{
		exePath:       exePath,
		appBundlePath: appBundle,
		canInstall:    canInstall,
	}
}

func (d *darwinInstaller) CanAutoInstall() bool {
	return d.canInstall
}

func (d *darwinInstaller) PreferWindowsSetupInstaller() bool {
	return false
}

func (d *darwinInstaller) CleanStaleArtifacts(updatesDir string) {
	cleanCommonStaleArtifacts(updatesDir, d.exePath)
}

func (d *darwinInstaller) InstallAndRestart(ctx context.Context, packagePath string, updatesDir string, triggerQuit func()) error {
	if !d.canInstall || d.appBundlePath == "" {
		return errors.New("当前未以可写 .app 应用包运行，请前往发布页下载 DMG 手动替换安装")
	}
	if !strings.HasSuffix(strings.ToLower(packagePath), ".dmg") {
		return fmt.Errorf("不支持的 macOS 更新包格式: %s", filepath.Base(packagePath))
	}

	if err := os.MkdirAll(updatesDir, 0o755); err != nil {
		return err
	}
	mountDir, err := os.MkdirTemp(updatesDir, "mnt-*")
	if err != nil {
		return fmt.Errorf("创建挂载目录失败: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(mountDir)
	}()

	attachCmd := exec.CommandContext(
		ctx,
		"/usr/bin/hdiutil",
		"attach",
		"-nobrowse",
		"-readonly",
		"-noverify",
		"-mountpoint",
		mountDir,
		packagePath,
	)
	if out, err := attachCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("挂载更新镜像失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	detached := false
	detachMount := func() {
		if detached {
			return
		}
		detached = true
		_ = exec.Command("/usr/bin/hdiutil", "detach", mountDir, "-force").Run()
	}
	defer detachMount()

	srcApp := filepath.Join(mountDir, "ClipGear.app")
	if st, err := os.Stat(srcApp); err != nil || !st.IsDir() {
		entries, _ := os.ReadDir(mountDir)
		srcApp = ""
		for _, e := range entries {
			if e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".app") {
				srcApp = filepath.Join(mountDir, e.Name())
				break
			}
		}
		if srcApp == "" {
			return errors.New("DMG 镜像中未找到 ClipGear.app 应用包")
		}
	}

	stageDir, err := os.MkdirTemp(updatesDir, "stage-*")
	if err != nil {
		return fmt.Errorf("创建暂存目录失败: %w", err)
	}
	stagedApp := filepath.Join(stageDir, filepath.Base(d.appBundlePath))

	dittoCmd := exec.CommandContext(ctx, "/usr/bin/ditto", srcApp, stagedApp)
	if out, err := dittoCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("解包新版本应用失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	detachMount()

	// Remove quarantine attribute so Gatekeeper does not block seamless relaunch
	_ = exec.CommandContext(ctx, "/usr/bin/xattr", "-dr", "com.apple.quarantine", stagedApp).Run()

	verifyCmd := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", stagedApp)
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("新版本签名完整性校验未通过: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	const applyScript = `#!/bin/sh
OLD_PID="$1"
STAGED_APP="$2"
TARGET_APP="$3"
STAGE_DIR="$4"
DMG_FILE="$5"

i=0
while [ "$i" -lt 60 ]; do
  if ! kill -0 "$OLD_PID" 2>/dev/null; then
    break
  fi
  sleep 0.25
  i=$((i + 1))
done

BACKUP_APP="${TARGET_APP}.backup.$$"
rm -rf "$BACKUP_APP"
if mv "$TARGET_APP" "$BACKUP_APP"; then
  if mv "$STAGED_APP" "$TARGET_APP"; then
    rm -rf "$BACKUP_APP"
  else
    mv "$BACKUP_APP" "$TARGET_APP"
    rm -rf "$STAGE_DIR"
    rm -f "$0"
    exit 1
  fi
else
  rm -rf "$STAGE_DIR"
  rm -f "$0"
  exit 1
fi

rm -rf "$STAGE_DIR" "$DMG_FILE"
open "$TARGET_APP"
rm -f "$0"
`
	scriptPath := filepath.Join(updatesDir, fmt.Sprintf("apply_update_%d.sh", os.Getpid()))
	if err := os.WriteFile(scriptPath, []byte(applyScript), 0o700); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("写入更新脚本失败: %w", err)
	}

	helperCmd := exec.Command(
		"/bin/sh",
		scriptPath,
		strconv.Itoa(os.Getpid()),
		stagedApp,
		d.appBundlePath,
		stageDir,
		packagePath,
	)
	helperCmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := helperCmd.Start(); err != nil {
		_ = os.Remove(scriptPath)
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("启动后台更新助手失败: %w", err)
	}
	go func() { _ = helperCmd.Wait() }()

	if triggerQuit != nil {
		triggerQuit()
	}
	return nil
}
