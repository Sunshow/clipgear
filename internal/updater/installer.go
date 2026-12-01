package updater

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Installer interface {
	CanAutoInstall() bool
	PreferWindowsSetupInstaller() bool
	CleanStaleArtifacts(updatesDir string)
	InstallAndRestart(ctx context.Context, packagePath string, updatesDir string, triggerQuit func()) error
}

// ResolveMacAppBundleFromExePath extracts "/path/to/ClipGear.app" from "/path/to/ClipGear.app/Contents/MacOS/clipgear".
func ResolveMacAppBundleFromExePath(exePath string) (string, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(exePath))
	if cleaned == "" || cleaned == "." {
		return "", false
	}
	macosDir := filepath.Dir(cleaned)
	contentsDir := filepath.Dir(macosDir)
	appDir := filepath.Dir(contentsDir)
	if filepath.Base(macosDir) != "MacOS" || filepath.Base(contentsDir) != "Contents" {
		return "", false
	}
	if !strings.HasSuffix(strings.ToLower(filepath.Base(appDir)), ".app") {
		return "", false
	}
	return appDir, true
}

// IsWindowsSetupInstall returns true if Uninstall.exe sits alongside ClipGear.exe (installed via NSIS).
func IsWindowsSetupInstall(exePath string) bool {
	cleaned := strings.TrimSpace(exePath)
	if cleaned == "" {
		return false
	}
	uninst := filepath.Join(filepath.Dir(cleaned), "Uninstall.exe")
	st, err := os.Stat(uninst)
	return err == nil && !st.IsDir()
}

func cleanCommonStaleArtifacts(updatesDir, exePath string) {
	if exePath != "" {
		_ = os.Remove(exePath + ".old")
		_ = os.Remove(exePath + ".new")
	}
	if strings.TrimSpace(updatesDir) == "" {
		return
	}
	entries, err := os.ReadDir(updatesDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, ent := range entries {
		full := filepath.Join(updatesDir, ent.Name())
		if strings.HasSuffix(ent.Name(), ".part") {
			_ = os.RemoveAll(full)
			continue
		}
		if info, err := ent.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(full)
		}
	}
}
