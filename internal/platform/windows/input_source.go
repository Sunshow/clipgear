//go:build windows

package windows

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	xwin "golang.org/x/sys/windows"

	"clipgear/pkg/model"
)

const (
	wmInputLangChangeRequest = 0x0050
	wmIMEControl             = 0x0283
	imcGetConversionMode     = 0x0001
	imcSetConversionMode     = 0x0002
	imcGetOpenStatus         = 0x0005
	imcSetOpenStatus         = 0x0006
	imeCModeNative           = 0x0001
	smtoAbortIfHung          = 0x0002
	localeSLanguage          = 0x00000002
)

func queryInstalledHKLs() []uintptr {
	cnt, _, _ := procGetKeyboardLayoutList.Call(0, 0)
	if cnt == 0 || cnt > 64 {
		return nil
	}
	hkls := make([]uintptr, int(cnt))
	got, _, _ := procGetKeyboardLayoutList.Call(cnt, uintptr(unsafe.Pointer(&hkls[0])))
	if got == 0 {
		return nil
	}
	return hkls[:int(got)]
}

func formatHKLLocaleName(hkl uintptr) string {
	langID := uint16(hkl & 0xFFFF)
	if langID == 0 {
		return fmt.Sprintf("0x%08X", uint32(hkl))
	}
	var buf [128]uint16
	n, _, _ := procGetLocaleInfoW.Call(
		uintptr(langID),
		localeSLanguage,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if n > 0 {
		if s := strings.TrimSpace(xwin.UTF16ToString(buf[:n])); s != "" {
			return fmt.Sprintf("%s (0x%08X)", s, uint32(hkl))
		}
	}
	return fmt.Sprintf("键盘布局 0x%08X", uint32(hkl))
}

func (a *Adapter) ListInputSources() ([]model.InputSourceInfo, error) {
	out := []model.InputSourceInfo{
		{ID: "win:en", Name: "英文输入模式 (English)", IsASCII: true},
		{ID: "win:zh", Name: "中文输入模式 (中文)", IsASCII: false},
	}

	seen := make(map[uint32]bool)
	for _, hkl := range queryInstalledHKLs() {
		id32 := uint32(hkl)
		if seen[id32] {
			continue
		}
		seen[id32] = true
		langPrimary := id32 & 0x03FF
		isASCII := langPrimary == 0x09 // LANG_ENGLISH
		out = append(out, model.InputSourceInfo{
			ID:      fmt.Sprintf("hkl:%08X", id32),
			Name:    formatHKLLocaleName(hkl),
			IsASCII: isASCII,
		})
	}
	return out, nil
}

func activateWindowHKL(hwnd uintptr, hkl uintptr) {
	if hkl == 0 {
		return
	}
	procActivateKeyboardLayout.Call(hkl, 0)
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmInputLangChangeRequest, 0, hkl)
	}
}

func (a *Adapter) resolveTargetIMEHwnd(nativeWindowPtr uintptr) uintptr {
	if nativeWindowPtr != 0 {
		return nativeWindowPtr
	}
	a.focusMu.Lock()
	prev := a.previousExternalHwnd
	settingsOpen := a.settingsOpen
	settingsHwnd := a.settingsHwnd
	pasteToSettings := a.pasteTargetIsSettings
	a.focusMu.Unlock()

	if pasteToSettings && settingsOpen && settingsHwnd != 0 {
		if valid, _, _ := procIsWindow.Call(settingsHwnd); valid != 0 {
			return settingsHwnd
		}
	}
	if prev != 0 {
		if valid, _, _ := procIsWindow.Call(prev); valid != 0 {
			return prev
		}
	}
	fg, _, _ := procGetForegroundWindow.Call()
	return fg
}

func queryWindowIMEState(hwnd uintptr) (hasOpen bool, isOpen bool, convMode uint32) {
	if hwnd == 0 {
		return false, false, 0
	}
	if procImmGetContext.Find() == nil {
		himc, _, _ := procImmGetContext.Call(hwnd)
		if himc != 0 {
			openRet, _, _ := procImmGetOpenStatus.Call(himc)
			var conv, sent uint32
			procImmGetConversionStatus.Call(himc, uintptr(unsafe.Pointer(&conv)), uintptr(unsafe.Pointer(&sent)))
			procImmReleaseContext.Call(hwnd, himc)
			return true, openRet != 0, conv
		}
	}
	if procImmGetDefaultIMEWnd.Find() == nil {
		imeWnd, _, _ := procImmGetDefaultIMEWnd.Call(hwnd)
		if imeWnd != 0 {
			var openRes, convRes uintptr
			r1, _, _ := procSendMessageTimeoutW.Call(imeWnd, wmIMEControl, imcGetOpenStatus, 0, smtoAbortIfHung, 80, uintptr(unsafe.Pointer(&openRes)))
			r2, _, _ := procSendMessageTimeoutW.Call(imeWnd, wmIMEControl, imcGetConversionMode, 0, smtoAbortIfHung, 80, uintptr(unsafe.Pointer(&convRes)))
			if r1 != 0 {
				var c uint32
				if r2 != 0 {
					c = uint32(convRes)
				}
				return true, openRes != 0, c
			}
		}
	}
	return false, false, 0
}

func (a *Adapter) CurrentInputSource(nativeWindowPtr uintptr) (string, error) {
	hwnd := a.resolveTargetIMEHwnd(nativeWindowPtr)
	var tid uintptr
	if hwnd != 0 {
		tid, _, _ = procGetWindowThreadProcessId.Call(hwnd, 0)
	}
	hkl, _, _ := procGetKeyboardLayout.Call(tid)
	if hkl == 0 {
		return "", nil
	}
	id32 := uint32(hkl)
	if (id32 & 0x03FF) == 0x09 {
		return fmt.Sprintf("winstate:%08X:-:0", id32), nil
	}
	hasOpen, isOpen, conv := queryWindowIMEState(hwnd)
	openTok := "-"
	if hasOpen {
		if isOpen {
			openTok = "1"
		} else {
			openTok = "0"
		}
	}
	return fmt.Sprintf("winstate:%08X:%s:%X", id32, openTok, conv), nil
}

func setWindowIMEState(hwnd uintptr, open bool, convMode uintptr) {
	if hwnd == 0 {
		hwnd, _, _ = procGetForegroundWindow.Call()
	}
	if hwnd == 0 {
		return
	}
	openVal := uintptr(0)
	if open {
		openVal = 1
	}

	if procImmGetContext.Find() == nil {
		himc, _, _ := procImmGetContext.Call(hwnd)
		if himc != 0 {
			procImmSetOpenStatus.Call(himc, openVal)
			procImmSetConversionStatus.Call(himc, convMode, 0)
			procImmReleaseContext.Call(hwnd, himc)
		}
	}

	if procImmGetDefaultIMEWnd.Find() == nil {
		imeWnd, _, _ := procImmGetDefaultIMEWnd.Call(hwnd)
		if imeWnd != 0 {
			var res uintptr
			procSendMessageTimeoutW.Call(imeWnd, wmIMEControl, imcSetOpenStatus, openVal, smtoAbortIfHung, 80, uintptr(unsafe.Pointer(&res)))
			procSendMessageTimeoutW.Call(imeWnd, wmIMEControl, imcSetConversionMode, convMode, smtoAbortIfHung, 80, uintptr(unsafe.Pointer(&res)))
		}
	}
}

func setWindowIMEOpen(hwnd uintptr, open bool) {
	convMode := uintptr(0)
	if open {
		convMode = imeCModeNative
	}
	setWindowIMEState(hwnd, open, convMode)
}

func resolveInstalledOrRawHKL(val uint32) uintptr {
	targetHKL := uintptr(int32(val))
	for _, hkl := range queryInstalledHKLs() {
		if uint32(hkl) == val {
			return hkl
		}
	}
	return targetHKL
}

func findHKLByPrimaryLang(primaryLang uint32) uintptr {
	for _, hkl := range queryInstalledHKLs() {
		if (uint32(hkl) & 0x03FF) == primaryLang {
			return hkl
		}
	}
	return 0
}

func (a *Adapter) SelectInputSource(nativeWindowPtr uintptr, sourceID string) error {
	trimmed := strings.TrimSpace(sourceID)
	if trimmed == "" {
		return nil
	}
	targetHwnd := a.resolveTargetIMEHwnd(nativeWindowPtr)
	lower := strings.ToLower(trimmed)

	switch lower {
	case "win:en":
		if enHKL := findHKLByPrimaryLang(0x09); enHKL != 0 {
			activateWindowHKL(targetHwnd, enHKL)
		}
		setWindowIMEOpen(targetHwnd, false)
		return nil

	case "win:zh":
		if zhHKL := findHKLByPrimaryLang(0x04); zhHKL != 0 {
			activateWindowHKL(targetHwnd, zhHKL)
		}
		setWindowIMEOpen(targetHwnd, true)
		return nil
	}

	if strings.HasPrefix(lower, "winstate:") {
		parts := strings.Split(trimmed[len("winstate:"):], ":")
		if len(parts) < 2 {
			return nil
		}
		val, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 16, 32)
		if err != nil {
			return err
		}
		targetHKL := resolveInstalledOrRawHKL(uint32(val))
		activateWindowHKL(targetHwnd, targetHKL)

		openTok := strings.TrimSpace(parts[1])
		if openTok == "0" || openTok == "1" {
			open := openTok == "1"
			var conv uintptr
			if open {
				conv = imeCModeNative
			}
			if len(parts) >= 3 {
				if parsedConv, err := strconv.ParseUint(strings.TrimSpace(parts[2]), 16, 32); err == nil {
					conv = uintptr(parsedConv)
				}
			}
			setWindowIMEState(targetHwnd, open, conv)
		} else if (uint32(val) & 0x03FF) == 0x09 {
			setWindowIMEOpen(targetHwnd, false)
		}
		return nil
	}

	if strings.HasPrefix(lower, "hkl:") {
		hexPart := strings.TrimSpace(trimmed[4:])
		val, err := strconv.ParseUint(hexPart, 16, 32)
		if err != nil {
			return err
		}
		targetHKL := resolveInstalledOrRawHKL(uint32(val))
		activateWindowHKL(targetHwnd, targetHKL)
		if (uint32(val) & 0x03FF) == 0x09 {
			setWindowIMEOpen(targetHwnd, false)
		}
		return nil
	}
	return nil
}
