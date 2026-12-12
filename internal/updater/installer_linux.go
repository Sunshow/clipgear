//go:build linux

package updater

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type linuxInstaller struct {
	resolveExePath func() (string, error)
}

func NewDefaultInstaller() Installer {
	return &linuxInstaller{
		resolveExePath: func() (string, error) {
			exe, err := os.Executable()
			if err != nil {
				return "", err
			}
			if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
				return resolved, nil
			}
			return exe, nil
		},
	}
}

func isWritableDirectory(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".clipgear-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (l *linuxInstaller) CanAutoInstall() bool {
	exe, err := l.resolveExePath()
	if err != nil || strings.TrimSpace(exe) == "" {
		return false
	}
	return isWritableDirectory(filepath.Dir(exe))
}

func (l *linuxInstaller) PreferWindowsSetupInstaller() bool {
	return false
}

func (l *linuxInstaller) CleanStaleArtifacts(updatesDir string) {
	cleanCommonStaleArtifacts(updatesDir, "")
	if exe, err := l.resolveExePath(); err == nil && exe != "" {
		dir := filepath.Dir(exe)
		entries, readErr := os.ReadDir(dir)
		if readErr == nil {
			for _, ent := range entries {
				if strings.HasPrefix(ent.Name(), ".clipgear.update-") {
					_ = os.Remove(filepath.Join(dir, ent.Name()))
				}
			}
		}
	}
}

func copyVerifiedELFFile(srcPath, destPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	magic := make([]byte, 4)
	if _, err := io.ReadFull(in, magic); err != nil || !bytes.Equal(magic, []byte{0x7f, 'E', 'L', 'F'}) {
		return errors.New("更新文件不是有效的 Linux ELF 可执行文件")
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := out.Write(magic); err != nil {
		_ = out.Close()
		_ = os.Remove(destPath)
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(in, maxPackageBytes)); err != nil {
		_ = out.Close()
		_ = os.Remove(destPath)
		return err
	}
	if err := out.Chmod(0o755); err != nil {
		_ = out.Close()
		_ = os.Remove(destPath)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(destPath)
		return err
	}
	return out.Close()
}

func (l *linuxInstaller) InstallAndRestart(_ context.Context, packagePath string, _ string, triggerQuit func()) error {
	exePath, err := l.resolveExePath()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return errors.New("无法定位当前运行程序路径")
	}
	exeDir := filepath.Dir(exePath)
	if !isWritableDirectory(exeDir) {
		return fmt.Errorf("当前安装目录 %s 无写入权限（如通过 pacman / 系统包管理器安装，请通过包管理器或前往发布页升级）", exeDir)
	}

	stagedBin := filepath.Join(exeDir, fmt.Sprintf(".clipgear.update-%d", os.Getpid()))
	defer func() { _ = os.Remove(stagedBin) }()

	lowerPkg := strings.ToLower(packagePath)
	switch {
	case strings.HasSuffix(lowerPkg, ".tar.gz") || strings.HasSuffix(lowerPkg, ".tgz"):
		if err := ExtractBinaryFromLinuxTarGz(packagePath, stagedBin); err != nil {
			return err
		}
	case strings.HasSuffix(lowerPkg, ".appimage"):
		if err := copyVerifiedELFFile(packagePath, stagedBin); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的 Linux 更新包格式: %s", filepath.Base(packagePath))
	}

	// Unix allows atomically renaming a new inode over a currently running executable path.
	if err := os.Rename(stagedBin, exePath); err != nil {
		return fmt.Errorf("替换可执行文件失败: %w", err)
	}

	pidStr := strconv.Itoa(os.Getpid())
	script := `i=0; while [ "$i" -lt 60 ]; do kill -0 "$1" 2>/dev/null || break; sleep 0.1; i=$((i+1)); done; exec "$2"`
	cmd := exec.Command("/bin/sh", "-c", script, "clipgear-linux-updater", pidStr, exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本进程失败: %w", err)
	}
	go func() { _ = cmd.Wait() }()

	if triggerQuit != nil {
		triggerQuit()
	}
	return nil
}
