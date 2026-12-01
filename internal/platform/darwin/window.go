//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
	"unsafe"

	"clipgear/internal/platform"
)

const (
	lsregisterBin = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	tccutilBin    = "/usr/bin/tccutil"
)

func (a *Adapter) SetAccessoryPolicy() {
	C.cg_set_accessory_policy()
}

func (a *Adapter) ConfigureFloatingPanel(nativeWindowPtr uintptr) error {
	C.cg_configure_floating_panel(C.uintptr_t(nativeWindowPtr))
	return nil
}

func (a *Adapter) IsWindowVisible(nativeWindowPtr uintptr) bool {
	return C.cg_is_window_visible(C.uintptr_t(nativeWindowPtr)) != 0
}

func (a *Adapter) SetSettingsWindowOpen(nativeWindowPtr uintptr, open bool) error {
	flag := 0
	if open {
		flag = 1
	}
	C.cg_set_settings_window_open(C.uintptr_t(nativeWindowPtr), C.int(flag))
	return nil
}

func (a *Adapter) CapturePreviousApp(selfBundleID string) error {
	cSelf := C.CString(selfBundleID)
	defer C.free(unsafe.Pointer(cSelf))
	C.cg_capture_previous_app(cSelf)
	return nil
}

func (a *Adapter) ComputePopupOrigin(pos platform.PopupPosition, winWidth, winHeight int) (int, int, error) {
	mode := 0
	switch pos {
	case platform.PositionCursor:
		mode = 1
	case platform.PositionCenter:
		mode = 2
	}
	var cx, cy C.int
	C.cg_compute_popup_origin(C.int(mode), C.int(winWidth), C.int(winHeight), &cx, &cy)
	return int(cx), int(cy), nil
}

func (a *Adapter) ComputeTrayPopupOrigin(fromTrayClick bool, winWidth, winHeight int) (int, int, error) {
	clicked := 0
	if fromTrayClick {
		clicked = 1
	}
	var cx, cy C.int
	C.cg_compute_tray_popup_origin(C.int(clicked), C.int(winWidth), C.int(winHeight), &cx, &cy)
	return int(cx), int(cy), nil
}

func (a *Adapter) IsAccessibilityTrusted(promptUser bool) bool {
	p := 0
	if promptUser {
		p = 1
	}
	return C.cg_is_accessibility_trusted(C.int(p)) != 0
}

func (a *Adapter) OpenAccessibilitySettings() error {
	C.cg_open_accessibility_settings()
	return nil
}

func (a *Adapter) ResetAccessibilityPermission() error {
	var cID *C.char
	var cPath *C.char
	C.cg_current_app_bundle(&cID, &cPath)
	if cID != nil {
		defer C.free(unsafe.Pointer(cID))
	}
	if cPath != nil {
		defer C.free(unsafe.Pointer(cPath))
	}

	bundleID := strings.TrimSpace(C.GoString(cID))
	bundlePath := strings.TrimSpace(C.GoString(cPath))
	if bundleID == "" || bundlePath == "" {
		return nil
	}

	// 1. 优先将当前正在运行的 .app 包强制刷新至 LaunchServices（消除旧目录或未卸载 DMG 卷的注册干扰）
	if _, err := os.Stat(lsregisterBin); err == nil {
		ctxLS, cancelLS := context.WithTimeout(context.Background(), 2*time.Second)
		_ = exec.CommandContext(ctxLS, lsregisterBin, "-f", bundlePath).Run()
		cancelLS()
	}

	// 2. 清理同 Bundle ID 残留的旧版（如早期 Ad-hoc 签名版）失效 TCC 辅助功能记录
	ctxTCC, cancelTCC := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelTCC()
	err := exec.CommandContext(ctxTCC, tccutilBin, "reset", "Accessibility", bundleID).Run()
	if err == nil {
		// 留出短暂窗口让 tccd 向系统设置同步移除旧记录，随后再由 AXIsProcessTrustedWithOptions 注册新签名条目
		time.Sleep(120 * time.Millisecond)
	}
	return err
}

func (a *Adapter) SetLaunchAtLogin(enabled bool) error {
	flag := 0
	if enabled {
		flag = 1
	}
	if C.cg_set_launch_at_login(C.int(flag)) == 0 {
		return errors.New("SMAppService launch-at-login registration failed (requires signed .app bundle)")
	}
	return nil
}

func (a *Adapter) IsControlPressed() bool {
	return C.cg_is_control_pressed() != 0
}

func (a *Adapter) RestoreFocusAndPaste(simulateCmdV bool) error {
	flag := 0
	if simulateCmdV {
		flag = 1
	}
	C.cg_restore_focus_and_paste(C.int(flag))
	return nil
}
