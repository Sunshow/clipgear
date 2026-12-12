//go:build !darwin && !windows && !linux

package updater

import (
	"context"
	"errors"
)

type noopInstaller struct{}

func NewDefaultInstaller() Installer {
	return noopInstaller{}
}

func (noopInstaller) CanAutoInstall() bool {
	return false
}

func (noopInstaller) PreferWindowsSetupInstaller() bool {
	return false
}

func (noopInstaller) CleanStaleArtifacts(updatesDir string) {
	cleanCommonStaleArtifacts(updatesDir, "")
}

func (noopInstaller) InstallAndRestart(_ context.Context, _ string, _ string, _ func()) error {
	return errors.New("当前操作系统暂不支持内置自动替换升级，请前往发布页手动下载安装")
}
