//go:build linux

package linux

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"

	"github.com/godbus/dbus/v5"
)

const (
	screenSaverService = "org.freedesktop.ScreenSaver"
	screenSaverPath    = dbus.ObjectPath("/org/freedesktop/ScreenSaver")
	screenSaverAltPath = dbus.ObjectPath("/ScreenSaver")

	login1Service = "org.freedesktop.login1"
	login1Path    = dbus.ObjectPath("/org/freedesktop/login1")
	login1MgrIf   = "org.freedesktop.login1.Manager"
)

func inhibitScreenSaverDBus() (uint32, bool) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return 0, false
	}
	for _, path := range []dbus.ObjectPath{screenSaverPath, screenSaverAltPath} {
		var cookie uint32
		call := conn.Object(screenSaverService, path).Call(
			screenSaverService+".Inhibit",
			0,
			"ClipGear",
			"ClipGear Keep Awake",
		)
		if call.Err == nil && call.Store(&cookie) == nil {
			return cookie, true
		}
	}
	return 0, false
}

func uninhibitScreenSaverDBus(cookie uint32) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return
	}
	for _, path := range []dbus.ObjectPath{screenSaverPath, screenSaverAltPath} {
		if conn.Object(screenSaverService, path).Call(screenSaverService+".UnInhibit", 0, cookie).Err == nil {
			return
		}
	}
}

func inhibitLogindDBus(preventDisplay bool) (int, error) {
	conn, err := dbus.SystemBus()
	if err != nil {
		return -1, err
	}
	what := "sleep"
	if preventDisplay {
		what = "idle:sleep"
	}
	var fd dbus.UnixFD
	call := conn.Object(login1Service, login1Path).Call(
		login1MgrIf+".Inhibit",
		0,
		what,
		"ClipGear",
		"ClipGear Keep Awake",
		"block",
	)
	if call.Err != nil {
		return -1, call.Err
	}
	if err := call.Store(&fd); err != nil {
		return -1, err
	}
	if int(fd) < 0 {
		return -1, errors.New("invalid logind inhibitor fd")
	}
	return int(fd), nil
}

func (a *Adapter) releasePowerInhibitorsLocked() {
	if a.hasScreenSaverInhib {
		uninhibitScreenSaverDBus(a.screenSaverCookie)
		a.screenSaverCookie = 0
		a.hasScreenSaverInhib = false
	}
	if a.loginInhibitFD >= 0 {
		_ = syscall.Close(a.loginInhibitFD)
		a.loginInhibitFD = -1
	}
	if a.powerInhibitCmd != nil {
		if a.powerInhibitCmd.Process != nil {
			_ = a.powerInhibitCmd.Process.Kill()
		}
		_ = a.powerInhibitCmd.Wait()
		a.powerInhibitCmd = nil
	}
	a.powerActive = false
	a.powerPreventDisplay = false
}

func (a *Adapter) SetPreventSleep(active bool, preventDisplay bool) error {
	a.powerMu.Lock()
	defer a.powerMu.Unlock()

	if !active {
		a.releasePowerInhibitorsLocked()
		return nil
	}
	if a.powerActive && a.powerPreventDisplay == preventDisplay {
		return nil
	}

	// Release previous locks before acquiring new mode.
	a.releasePowerInhibitorsLocked()

	acquiredAny := false

	// 1. If preventing display blanking/lock (hypridle / GNOME / KDE / XFCE), inhibit org.freedesktop.ScreenSaver on session D-Bus.
	if preventDisplay {
		if cookie, ok := inhibitScreenSaverDBus(); ok {
			a.screenSaverCookie = cookie
			a.hasScreenSaverInhib = true
			acquiredAny = true
		}
	}

	// 2. Acquire systemd-logind sleep/idle inhibitor FD over system D-Bus (auto-released by kernel if process exits).
	if fd, err := inhibitLogindDBus(preventDisplay); err == nil && fd >= 0 {
		a.loginInhibitFD = fd
		acquiredAny = true
	} else if a.hasCommand("systemd-inhibit") {
		what := "sleep"
		if preventDisplay {
			what = "idle:sleep"
		}
		cmd := exec.Command(
			"systemd-inhibit",
			"--what="+what,
			"--who=ClipGear",
			"--why=ClipGear Keep Awake",
			"--mode=block",
			"sleep",
			"infinity",
		)
		if startErr := cmd.Start(); startErr == nil {
			a.powerInhibitCmd = cmd
			acquiredAny = true
		}
	}

	if !acquiredAny {
		return fmt.Errorf("无法创建 Linux 电源防休眠锁（未检测到 systemd-logind 或 org.freedesktop.ScreenSaver）")
	}

	a.powerActive = true
	a.powerPreventDisplay = preventDisplay
	return nil
}
