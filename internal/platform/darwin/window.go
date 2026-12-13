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
	"unicode/utf16"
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

func (a *Adapter) ActivateAppForeground() {
	C.cg_activate_app_foreground()
}

func (a *Adapter) ConfigureFloatingPanel(nativeWindowPtr uintptr) error {
	C.cg_configure_floating_panel(C.uintptr_t(nativeWindowPtr))
	return nil
}

func (a *Adapter) FocusFloatingPanel(nativeWindowPtr uintptr) {
	C.cg_focus_floating_panel(C.uintptr_t(nativeWindowPtr))
}

func (a *Adapter) StartWindowDrag(nativeWindowPtr uintptr) error {
	C.cg_start_window_drag(C.uintptr_t(nativeWindowPtr))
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

type ScreenGeom struct {
	FrameX, FrameY, FrameW, FrameH float64
	VisX, VisY, VisW, VisH         float64
}

type StatusWinGeom struct {
	X, Y, W, H         float64
	IsVisible          bool
	IsOcclusionVisible bool
}

type PopupLayoutQuery struct {
	IsTrayOrigin   bool
	FromTrayClick  bool
	Pos            platform.PopupPosition
	WinW, WinH     int
	MouseX, MouseY float64
	HasFocusedWin  bool
	FocusedWinX    float64
	FocusedWinY    float64
	FocusedWinW    float64
	FocusedWinH    float64
}

func SolvePopupOrigin(screens []ScreenGeom, statusWins []StatusWinGeom, q PopupLayoutQuery) (int, int) {
	var cScreens *C.CGScreenGeom
	if len(screens) > 0 {
		buf := make([]C.CGScreenGeom, len(screens))
		for i, s := range screens {
			buf[i] = C.CGScreenGeom{
				frame_x: C.double(s.FrameX),
				frame_y: C.double(s.FrameY),
				frame_w: C.double(s.FrameW),
				frame_h: C.double(s.FrameH),
				vis_x:   C.double(s.VisX),
				vis_y:   C.double(s.VisY),
				vis_w:   C.double(s.VisW),
				vis_h:   C.double(s.VisH),
			}
		}
		cScreens = &buf[0]
	}

	var cStatus *C.CGStatusWinGeom
	if len(statusWins) > 0 {
		buf := make([]C.CGStatusWinGeom, len(statusWins))
		for i, sw := range statusWins {
			vis := 0
			if sw.IsVisible {
				vis = 1
			}
			occ := 0
			if sw.IsOcclusionVisible {
				occ = 1
			}
			buf[i] = C.CGStatusWinGeom{
				x:                    C.double(sw.X),
				y:                    C.double(sw.Y),
				w:                    C.double(sw.W),
				h:                    C.double(sw.H),
				is_visible:           C.int(vis),
				is_occlusion_visible: C.int(occ),
			}
		}
		cStatus = &buf[0]
	}

	mode := 0
	switch q.Pos {
	case platform.PositionCursor:
		mode = 1
	case platform.PositionCenter:
		mode = 2
	}
	isTray := 0
	if q.IsTrayOrigin {
		isTray = 1
	}
	fromClick := 0
	if q.FromTrayClick {
		fromClick = 1
	}
	hasFocus := 0
	if q.HasFocusedWin {
		hasFocus = 1
	}

	cq := C.CGPopupLayoutQuery{
		is_tray_origin:  C.int(isTray),
		from_tray_click: C.int(fromClick),
		mode:            C.int(mode),
		win_w:           C.int(q.WinW),
		win_h:           C.int(q.WinH),
		mouse_x:         C.double(q.MouseX),
		mouse_y:         C.double(q.MouseY),
		has_focused_win: C.int(hasFocus),
		focused_win_x:   C.double(q.FocusedWinX),
		focused_win_y:   C.double(q.FocusedWinY),
		focused_win_w:   C.double(q.FocusedWinW),
		focused_win_h:   C.double(q.FocusedWinH),
	}

	var cx, cy C.int
	C.cg_solve_popup_origin(cScreens, C.size_t(len(screens)), cStatus, C.size_t(len(statusWins)), cq, &cx, &cy)
	return int(cx), int(cy)
}

func refreshCurrentBundleLaunchServices() {
	var cID *C.char
	var cPath *C.char
	C.cg_current_app_bundle(&cID, &cPath)
	if cID != nil {
		defer C.free(unsafe.Pointer(cID))
	}
	if cPath != nil {
		defer C.free(unsafe.Pointer(cPath))
	}
	bundlePath := strings.TrimSpace(C.GoString(cPath))
	if bundlePath == "" {
		return
	}
	if _, err := os.Stat(lsregisterBin); err == nil {
		ctxLS, cancelLS := context.WithTimeout(context.Background(), 2*time.Second)
		_ = exec.CommandContext(ctxLS, lsregisterBin, "-f", bundlePath).Run()
		cancelLS()
	}
}

func (a *Adapter) IsAccessibilityTrusted(promptUser bool) bool {
	if !promptUser {
		return C.cg_is_accessibility_trusted(0) != 0
	}
	if C.cg_is_accessibility_trusted(0) != 0 {
		return true
	}
	refreshCurrentBundleLaunchServices()
	return C.cg_is_accessibility_trusted(1) != 0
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

func (a *Adapter) SetTrayKeepAwakeState(active bool, tooltip string) {
	flag := 0
	if active {
		flag = 1
	}
	cTip := C.CString(tooltip)
	defer C.free(unsafe.Pointer(cTip))
	C.cg_set_tray_keep_awake_state(C.int(flag), cTip)
}

func SampleKeepAwakeTrayImage(pngBytes []byte, darkMode bool) (isTemplate bool, r, g, b, a int, ok bool) {
	if len(pngBytes) == 0 {
		return false, 0, 0, 0, 0, false
	}
	dark := 0
	if darkMode {
		dark = 1
	}
	var cTmpl, cR, cG, cB, cA C.int
	res := C.cg_render_keep_awake_tray_image_sample(
		(*C.uchar)(unsafe.Pointer(&pngBytes[0])),
		C.size_t(len(pngBytes)),
		C.int(dark),
		&cTmpl,
		&cR,
		&cG,
		&cB,
		&cA,
	)
	return cTmpl != 0, int(cR), int(cG), int(cB), int(cA), res != 0
}

func (a *Adapter) RestoreFocusAndPaste(simulateCmdV bool) error {
	return a.RestoreFocusAndPasteWithOptions(simulateCmdV, false)
}

func (a *Adapter) RestoreFocusAndPasteWithOptions(simulateCmdV bool, autoSubmit bool) error {
	pasteFlag := 0
	if simulateCmdV {
		pasteFlag = 1
	}
	submitFlag := 0
	if autoSubmit {
		submitFlag = 1
	}
	return inputError(C.cg_restore_focus_and_paste_ex(C.int(pasteFlag), C.int(submitFlag)))
}

func inputError(result C.int) error {
	switch result {
	case C.CG_INPUT_OK:
		return nil
	case C.CG_INPUT_NO_FOCUS:
		return errors.New("原输入窗口已关闭或失去焦点")
	default:
		return errors.New("未能向原输入窗口投递按键")
	}
}

var _ platform.DirectPhraseTyper = (*Adapter)(nil)

func (a *Adapter) TryTypePhrase(text string, autoSubmit bool) (bool, error) {
	// Larger key bursts overflow the WindowServer queue in AppKit and WebKit targets.
	if !platform.CanTypePhraseAsUnicode(text, 128) {
		return false, nil
	}
	units := utf16.Encode([]rune(text))
	submit := C.int(0)
	if autoSubmit {
		submit = 1
	}
	result := C.cg_type_phrase((*C.uint16_t)(&units[0]), C.size_t(len(units)), submit)
	if result == C.CG_INPUT_UNSUPPORTED {
		return false, nil
	}
	return true, inputError(result)
}
