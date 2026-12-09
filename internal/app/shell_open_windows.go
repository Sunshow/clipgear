//go:build windows

package app

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	xwin "golang.org/x/sys/windows"
)

func platformOpenBrowserURL(openCmd string, cleanURL string) error {
	if openCmd != "" {
		return startAndReapCommand(openCmd, cleanURL)
	}
	verbPtr, err := xwin.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := xwin.UTF16PtrFromString(cleanURL)
	if err != nil {
		return err
	}
	return xwin.ShellExecute(0, verbPtr, targetPtr, nil, nil, xwin.SW_SHOWNORMAL)
}

func platformOpenLocalPath(openCmd string, absPath string) error {
	clean := filepath.Clean(absPath)
	if clean == "" || clean == "." {
		return errors.New("无效的本地文件路径")
	}
	if openCmd != "" {
		return startAndReapCommand(openCmd, clean)
	}
	verbPtr, err := xwin.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := xwin.UTF16PtrFromString(clean)
	if err != nil {
		return err
	}
	dirPtr, _ := xwin.UTF16PtrFromString(filepath.Dir(clean))
	return xwin.ShellExecute(0, verbPtr, targetPtr, nil, dirPtr, xwin.SW_SHOWNORMAL)
}

func platformRevealLocalPaths(openCmd string, absPaths []string) error {
	if len(absPaths) == 0 {
		return errors.New("未找到可定位的文件路径")
	}
	first := strings.ReplaceAll(filepath.Clean(absPaths[0]), `"`, "")
	if openCmd != "" {
		return startAndReapCommand(openCmd, first)
	}
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: fmt.Sprintf(`explorer.exe /select,"%s"`, first),
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
