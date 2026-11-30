//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"errors"
	"unsafe"

	"clipgear/internal/platform"
)

func (a *Adapter) SetAccessoryPolicy() {
	C.cg_set_accessory_policy()
}

func (a *Adapter) ConfigureFloatingPanel(nativeWindowPtr uintptr) error {
	C.cg_configure_floating_panel(C.uintptr_t(nativeWindowPtr))
	return nil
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
