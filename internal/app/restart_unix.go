//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"clipgear/internal/updater"
	"clipgear/pkg/model"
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

func spawnDetachedPermissionResetAndRelaunch(service string) error {
	cleanSvc, err := validateTCCResetService(service)
	if err != nil {
		return err
	}
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil && resolved != "" {
		exePath = resolved
	}

	pidStr := strconv.Itoa(os.Getpid())
	reopenArg := "--reopen-settings-request=" + cleanSvc
	var cmd *exec.Cmd
	if appBundle, ok := updater.ResolveMacAppBundleFromExePath(exePath); ok && appBundle != "" {
		// 必须等待当前 ClipGear 进程彻底退出后再执行 tccutil reset，否则运行态进程与 tccd 会话失步，
		// 会导致后续授权请求被系统静默忽略且无法自动出现在系统设置列表中。
		script := `i=0; while [ "$i" -lt 50 ]; do kill -0 "$1" 2>/dev/null || break; sleep 0.1; i=$((i+1)); done; ` +
			`if [ -x /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister ]; then ` +
			`/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$2" >/dev/null 2>&1 || true; fi; ` +
			`if [ -x /usr/bin/tccutil ]; then /usr/bin/tccutil reset "$3" "$4" >/dev/null 2>&1 || true; sleep 0.2; fi; ` +
			`open "$2" --args "$5"`
		cmd = exec.Command("/bin/sh", "-c", script, "clipgear-tcc-relaunch", pidStr, appBundle, cleanSvc, model.AppBundleID, reopenArg)
	} else {
		script := `i=0; while [ "$i" -lt 50 ]; do kill -0 "$1" 2>/dev/null || break; sleep 0.1; i=$((i+1)); done; exec "$2" "$3"`
		cmd = exec.Command("/bin/sh", "-c", script, "clipgear-tcc-relaunch", pidStr, exePath, reopenArg)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
