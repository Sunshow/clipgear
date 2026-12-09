//go:build windows

package windows

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"clipgear/internal/platform"
)

const (
	defaultRunRegistrySubKey = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValueName       = "ClipGear"
)

func (a *Adapter) ConfigureFloatingPanel(nativeWindowPtr uintptr) error {
	if nativeWindowPtr == 0 {
		return nil
	}
	// Hide from taskbar (WS_EX_TOOLWINDOW) and clear WS_EX_APPWINDOW while keeping keyboard focus capability.
	exIdx := int(gwlExStyle)
	exStyle, _, _ := procGetWindowLongPtrW.Call(nativeWindowPtr, uintptr(exIdx))
	nextEx := (exStyle | wsExToolWindow) &^ wsExAppWindow
	if nextEx != exStyle {
		procSetWindowLongPtrW.Call(nativeWindowPtr, uintptr(exIdx), nextEx)
	}

	// Enable native rounded corners on Windows 11+ (silently ignored on Windows 10).
	cornerPref := uint32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(
		nativeWindowPtr,
		dwmwaWindowCornerPreference,
		uintptr(unsafe.Pointer(&cornerPref)),
		unsafe.Sizeof(cornerPref),
	)

	// Suppress DWM's native 1px outer window border so no empty frame flashes before WebView2 paints.
	borderNone := uint32(dwmColorNone)
	procDwmSetWindowAttribute.Call(
		nativeWindowPtr,
		dwmwaBorderColor,
		uintptr(unsafe.Pointer(&borderNone)),
		unsafe.Sizeof(borderNone),
	)

	procSetWindowPos.Call(
		nativeWindowPtr,
		hwndTopmost,
		0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoActivate|swpFrameChanged,
	)
	return nil
}

func (a *Adapter) IsWindowVisible(nativeWindowPtr uintptr) bool {
	if nativeWindowPtr == 0 {
		return false
	}
	r, _, _ := procIsWindowVisible.Call(nativeWindowPtr)
	return r != 0
}

func (a *Adapter) StartWindowDrag(nativeWindowPtr uintptr) error {
	if nativeWindowPtr == 0 || !isKeyDown(vkLButton) {
		return nil
	}
	procReleaseCapture.Call()
	procPostMessageW.Call(nativeWindowPtr, wmNCLButtonDown, htCaption, 0)
	return nil
}

func (a *Adapter) SetSettingsWindowOpen(nativeWindowPtr uintptr, open bool) error {
	a.focusMu.Lock()
	if nativeWindowPtr != 0 {
		a.settingsHwnd = nativeWindowPtr
	}
	a.settingsOpen = open
	if !open {
		a.pasteTargetIsSettings = false
	}
	hwnd := a.settingsHwnd
	a.focusMu.Unlock()

	if open && hwnd != 0 {
		if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
			procShowWindow.Call(hwnd, swRestore)
		}
		forceForegroundWindow(hwnd)
	}
	return nil
}

func (a *Adapter) CapturePreviousApp(_ string) error {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 {
		return nil
	}

	var fgPID uint32
	procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&fgPID)))
	selfPID := uint32(os.Getpid())

	a.focusMu.Lock()
	defer a.focusMu.Unlock()

	if fgPID == selfPID {
		if a.settingsOpen && a.settingsHwnd != 0 && fg == a.settingsHwnd {
			a.pasteTargetIsSettings = true
		}
		return nil
	}

	if wValid, _, _ := procIsWindow.Call(fg); wValid != 0 {
		a.pasteTargetIsSettings = false
		a.previousExternalHwnd = fg
	}
	return nil
}

func queryMonitorWorkAreaDIP(cursor winPoint) (workX, workY, workW, workH, curDipX, curDipY int) {
	ptPacked := uintptr(uint32(cursor.X)) | (uintptr(uint32(cursor.Y)) << 32)
	hMon, _, _ := procMonitorFromPoint.Call(ptPacked, monitorDefaultToNearest)

	scale := 1.0
	if hMon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		hr, _, _ := procGetDpiForMonitor.Call(
			hMon,
			mdtEffectiveDPI,
			uintptr(unsafe.Pointer(&dpiX)),
			uintptr(unsafe.Pointer(&dpiY)),
		)
		if hr == 0 && dpiX > 0 {
			scale = float64(dpiX) / 96.0
		}
	}

	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if hMon != 0 {
		r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
		if r != 0 {
			workX = int(math.Round(float64(mi.RcWork.Left) / scale))
			workY = int(math.Round(float64(mi.RcWork.Top) / scale))
			workW = int(math.Round(float64(mi.RcWork.Right-mi.RcWork.Left) / scale))
			workH = int(math.Round(float64(mi.RcWork.Bottom-mi.RcWork.Top) / scale))
			curDipX = int(math.Round(float64(cursor.X) / scale))
			curDipY = int(math.Round(float64(cursor.Y) / scale))
			return
		}
	}

	return 0, 0, 1920, 1040, int(cursor.X), int(cursor.Y)
}

func queryTaskbarEdge() uint32 {
	var abd appBarData
	abd.CbSize = uint32(unsafe.Sizeof(abd))
	r, _, _ := procSHAppBarMessage.Call(abmGetTaskbarPos, uintptr(unsafe.Pointer(&abd)))
	if r == 0 {
		return abeBottom
	}
	return abd.UEdge
}

func clampPopupToWorkArea(x, y, winW, winH, workX, workY, workW, workH int) (int, int) {
	const margin = 8
	minX := workX + margin
	maxX := workX + workW - winW - margin
	minY := workY + margin
	maxY := workY + workH - winH - margin

	if x > maxX {
		x = maxX
	}
	if x < minX {
		x = minX
	}
	if y > maxY {
		y = maxY
	}
	if y < minY {
		y = minY
	}
	return x, y
}

func (a *Adapter) ComputePopupOrigin(pos platform.PopupPosition, winWidth, winHeight int) (int, int, error) {
	var cursor winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	workX, workY, workW, workH, curX, curY := queryMonitorWorkAreaDIP(cursor)

	var x, y int
	switch pos {
	case platform.PositionCursor:
		x = curX + 12
		y = curY + 12
	case platform.PositionCenter:
		x = workX + (workW-winWidth)/2
		y = workY + int(float64(workH-winHeight)/2.4)
	default:
		edge := queryTaskbarEdge()
		switch edge {
		case abeTop:
			x = workX + workW - winWidth - 12
			y = workY + 12
		case abeLeft:
			x = workX + 12
			y = workY + workH - winHeight - 12
		default: // bottom or right taskbar
			x = workX + workW - winWidth - 12
			y = workY + workH - winHeight - 12
		}
	}

	x, y = clampPopupToWorkArea(x, y, winWidth, winHeight, workX, workY, workW, workH)
	return x, y, nil
}

func (a *Adapter) ComputeTrayPopupOrigin(fromTrayClick bool, winWidth, winHeight int) (int, int, error) {
	if !fromTrayClick {
		return a.ComputePopupOrigin(platform.PositionTray, winWidth, winHeight)
	}
	var cursor winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	workX, workY, workW, workH, curX, curY := queryMonitorWorkAreaDIP(cursor)

	edge := queryTaskbarEdge()
	var x, y int
	switch edge {
	case abeTop:
		x = curX - winWidth/2
		y = workY + 8
	case abeLeft:
		x = workX + 8
		y = curY - winHeight/2
	case abeRight:
		x = workX + workW - winWidth - 8
		y = curY - winHeight/2
	default: // bottom taskbar
		x = curX - winWidth/2
		y = workY + workH - winHeight - 8
	}

	x, y = clampPopupToWorkArea(x, y, winWidth, winHeight, workX, workY, workW, workH)
	return x, y, nil
}

// IsAccessibilityTrusted returns true on Windows because standard user-mode processes
// can synthesize keyboard paste input via Win32 SendInput without special TCC grants.
func (a *Adapter) IsAccessibilityTrusted(_ bool) bool {
	return true
}

func (a *Adapter) OpenAccessibilitySettings() error {
	cmd := exec.Command("cmd", "/c", "start", "", "ms-settings:clipboard")
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func quoteWindowsCommandExe(exe string) string {
	if !strings.ContainsAny(exe, " \t\"") {
		return exe
	}
	return `"` + strings.ReplaceAll(exe, `"`, `\"`) + `"`
}

func SetLaunchAtLoginRegistry(subKey string, valueName string, exePath string, enabled bool) error {
	if strings.TrimSpace(subKey) == "" {
		subKey = defaultRunRegistrySubKey
	}
	if strings.TrimSpace(valueName) == "" {
		valueName = autostartValueName
	}

	if enabled {
		if strings.TrimSpace(exePath) == "" {
			return errors.New("empty executable path")
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, subKey, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("open Run registry key: %w", err)
		}
		defer k.Close()
		return k.SetStringValue(valueName, quoteWindowsCommandExe(exePath))
	}

	k, err := registry.OpenKey(registry.CURRENT_USER, subKey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("open Run registry key for delete: %w", err)
	}
	defer k.Close()
	if err := k.DeleteValue(valueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("delete Run registry value: %w", err)
	}
	return nil
}

func (a *Adapter) SetLaunchAtLogin(enabled bool) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
		exe = resolved
	}
	return SetLaunchAtLoginRegistry(defaultRunRegistrySubKey, autostartValueName, exe, enabled)
}

func (a *Adapter) IsControlPressed() bool {
	return isKeyDown(vkControl)
}

func forceForegroundWindow(targetHwnd uintptr) {
	if targetHwnd == 0 {
		return
	}
	if valid, _, _ := procIsWindow.Call(targetHwnd); valid == 0 {
		return
	}
	if ic, _, _ := procIsIconic.Call(targetHwnd); ic != 0 {
		procShowWindow.Call(targetHwnd, swRestore)
	}

	fgHwnd, _, _ := procGetForegroundWindow.Call()
	if fgHwnd == targetHwnd {
		return
	}

	curTID, _, _ := procGetCurrentTID.Call()
	var fgTID uintptr
	if fgHwnd != 0 {
		fgTID, _, _ = procGetWindowThreadProcessId.Call(fgHwnd, 0)
	}
	targetTID, _, _ := procGetWindowThreadProcessId.Call(targetHwnd, 0)

	attachedFG := false
	attachedTarget := false
	if fgTID != 0 && fgTID != curTID {
		r, _, _ := procAttachThreadInput.Call(curTID, fgTID, 1)
		attachedFG = r != 0
	}
	if targetTID != 0 && targetTID != curTID && targetTID != fgTID {
		r, _, _ := procAttachThreadInput.Call(curTID, targetTID, 1)
		attachedTarget = r != 0
	}

	procBringWindowToTop.Call(targetHwnd)
	procSetForegroundWindow.Call(targetHwnd)

	if attachedTarget {
		procAttachThreadInput.Call(curTID, targetTID, 0)
	}
	if attachedFG {
		procAttachThreadInput.Call(curTID, fgTID, 0)
	}
}

func appendModifierReleaseInputs(seq []keyboardInputRecord) []keyboardInputRecord {
	for _, modVK := range []struct {
		check int
		vk    uint16
	}{
		{vkLShift, vkLShift},
		{vkRShift, vkRShift},
		{vkLMenu, vkLMenu},
		{vkRMenu, vkRMenu},
		{vkLWin, vkLWin},
		{vkRWin, vkRWin},
		{vkLControl, vkLControl},
		{vkRControl, vkRControl},
	} {
		if isKeyDown(modVK.check) {
			seq = append(seq, makeKeyInput(modVK.vk, true))
		}
	}
	return seq
}

func makeUnicodeCharInput(codeUnit uint16, keyUp bool) keyboardInputRecord {
	flags := uint32(keyeventfUnicode)
	if keyUp {
		flags |= keyeventfKeyUp
	}
	return keyboardInputRecord{
		Type: inputKeyboard,
		Ki: keybdInput{
			WVk:     0,
			WScan:   codeUnit,
			DwFlags: flags,
		},
	}
}

func sendSyntheticCtrlV() {
	seq := make([]keyboardInputRecord, 0, 12)
	seq = appendModifierReleaseInputs(seq)
	seq = append(seq,
		makeKeyInput(vkLControl, false),
		makeKeyInput(vkV, false),
		makeKeyInput(vkV, true),
		makeKeyInput(vkLControl, true),
	)

	procSendInput.Call(
		uintptr(len(seq)),
		uintptr(unsafe.Pointer(&seq[0])),
		unsafe.Sizeof(seq[0]),
	)
}

func sendSyntheticReturn() error {
	seq := make([]keyboardInputRecord, 0, 10)
	seq = appendModifierReleaseInputs(seq)
	seq = append(seq,
		makeKeyInput(vkReturn, false),
		makeKeyInput(vkReturn, true),
	)
	inserted, _, err := procSendInput.Call(
		uintptr(len(seq)),
		uintptr(unsafe.Pointer(&seq[0])),
		unsafe.Sizeof(seq[0]),
	)
	if inserted != uintptr(len(seq)) {
		return fmt.Errorf("SendInput delivered %d of %d events: %v", inserted, len(seq), err)
	}
	return nil
}

func restoreTargetWindowFast(targetHwnd uintptr) {
	if targetHwnd == 0 {
		return
	}
	fgHwnd, _, _ := procGetForegroundWindow.Call()
	if fgHwnd == targetHwnd {
		time.Sleep(15 * time.Millisecond)
		return
	}
	forceForegroundWindow(targetHwnd)
	time.Sleep(40 * time.Millisecond)
}

func executeWindowsRestoreFocusAndPaste(pasteToSettings bool, settingsHwnd uintptr, targetHwnd uintptr, simulatePaste bool, autoSubmit bool) {
	if pasteToSettings {
		restoreTargetWindowFast(settingsHwnd)
		sendSyntheticCtrlV()
		if simulatePaste && autoSubmit {
			time.Sleep(55 * time.Millisecond)
			sendSyntheticReturn()
		}
		return
	}
	restoreTargetWindowFast(targetHwnd)
	if simulatePaste {
		sendSyntheticCtrlV()
		if autoSubmit {
			time.Sleep(95 * time.Millisecond)
			sendSyntheticReturn()
		}
	}
}

func (a *Adapter) TryTypePhrase(text string, autoSubmit bool) (bool, error) {
	if !platform.CanTypePhraseAsUnicode(text, 512) {
		return false, nil
	}
	a.focusMu.Lock()
	toSettings := a.pasteTargetIsSettings && a.settingsOpen && a.settingsHwnd != 0
	targetHwnd := a.previousExternalHwnd
	a.focusMu.Unlock()
	if toSettings {
		return false, nil
	}

	restoreTargetWindowFast(targetHwnd)
	if fg, _, _ := procGetForegroundWindow.Call(); targetHwnd == 0 || fg != targetHwnd {
		return true, errors.New("原输入窗口已关闭或失去焦点")
	}

	units := utf16.Encode([]rune(text))
	seq := make([]keyboardInputRecord, 0, len(units)*2+10)
	seq = appendModifierReleaseInputs(seq)
	for _, u := range units {
		seq = append(seq,
			makeUnicodeCharInput(u, false),
			makeUnicodeCharInput(u, true),
		)
	}
	inserted, _, err := procSendInput.Call(
		uintptr(len(seq)),
		uintptr(unsafe.Pointer(&seq[0])),
		unsafe.Sizeof(seq[0]),
	)
	if inserted != uintptr(len(seq)) {
		return true, fmt.Errorf("SendInput delivered %d of %d events: %v", inserted, len(seq), err)
	}
	if autoSubmit {
		time.Sleep(45 * time.Millisecond)
		if fg, _, _ := procGetForegroundWindow.Call(); fg != targetHwnd {
			return true, errors.New("提交前原输入窗口已失去焦点")
		}
		return true, sendSyntheticReturn()
	}
	return true, nil
}

func (a *Adapter) RestoreFocusAndPaste(simulatePaste bool) error {
	a.focusMu.Lock()
	pasteToSettings := a.pasteTargetIsSettings && a.settingsOpen && a.settingsHwnd != 0
	settingsHwnd := a.settingsHwnd
	targetHwnd := a.previousExternalHwnd
	a.focusMu.Unlock()

	executeWindowsRestoreFocusAndPaste(pasteToSettings, settingsHwnd, targetHwnd, simulatePaste, false)
	return nil
}

func (a *Adapter) RestoreFocusAndPasteWithOptions(simulatePaste bool, autoSubmit bool) error {
	a.focusMu.Lock()
	pasteToSettings := a.pasteTargetIsSettings && a.settingsOpen && a.settingsHwnd != 0
	settingsHwnd := a.settingsHwnd
	targetHwnd := a.previousExternalHwnd
	a.focusMu.Unlock()

	executeWindowsRestoreFocusAndPaste(pasteToSettings, settingsHwnd, targetHwnd, simulatePaste, autoSubmit)
	return nil
}
