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
	imcSetConversionMode     = 0x0002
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

func setWindowIMEOpen(hwnd uintptr, open bool) {
	if hwnd == 0 {
		hwnd, _, _ = procGetForegroundWindow.Call()
	}
	if hwnd == 0 {
		return
	}
	openVal := uintptr(0)
	convMode := uintptr(0)
	if open {
		openVal = 1
		convMode = imeCModeNative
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

	switch trimmed {
	case "win:en":
		if enHKL := findHKLByPrimaryLang(0x09); enHKL != 0 {
			activateWindowHKL(nativeWindowPtr, enHKL)
		}
		setWindowIMEOpen(nativeWindowPtr, false)
		return nil

	case "win:zh":
		if zhHKL := findHKLByPrimaryLang(0x04); zhHKL != 0 {
			activateWindowHKL(nativeWindowPtr, zhHKL)
		}
		setWindowIMEOpen(nativeWindowPtr, true)
		return nil
	}

	if strings.HasPrefix(strings.ToLower(trimmed), "hkl:") {
		hexPart := strings.TrimSpace(trimmed[4:])
		val, err := strconv.ParseUint(hexPart, 16, 32)
		if err != nil {
			return err
		}
		targetHKL := uintptr(int32(uint32(val)))
		for _, hkl := range queryInstalledHKLs() {
			if uint32(hkl) == uint32(val) {
				targetHKL = hkl
				break
			}
		}
		activateWindowHKL(nativeWindowPtr, targetHKL)
		if (uint32(val) & 0x03FF) == 0x09 {
			setWindowIMEOpen(nativeWindowPtr, false)
		}
		return nil
	}
	return nil
}
