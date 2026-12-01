//go:build windows

package windows

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"

	xwin "golang.org/x/sys/windows"

	"clipgear/internal/platform"
	"clipgear/internal/platform/wincodec"
)

func queryProcessImagePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	hProc, err := xwin.OpenProcess(xwin.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer xwin.CloseHandle(hProc)

	buf := make([]uint16, 1024)
	sz := uint32(len(buf))
	if err := xwin.QueryFullProcessImageName(hProc, 0, &buf[0], &sz); err != nil || sz == 0 {
		return ""
	}
	return xwin.UTF16ToString(buf[:sz])
}

func resolveForegroundProcessID(fgHwnd uintptr) uint32 {
	if fgHwnd == 0 {
		return 0
	}
	var fgPID uint32
	procGetWindowThreadProcessId.Call(fgHwnd, uintptr(unsafe.Pointer(&fgPID)))
	if fgPID == 0 {
		return 0
	}

	// UWP apps are hosted inside ApplicationFrameHost.exe; inspect child windows to locate the real app process.
	imgPath := queryProcessImagePath(fgPID)
	if strings.EqualFold(filepath.Base(imgPath), "ApplicationFrameHost.exe") {
		var realPID uint32
		cb := syscall.NewCallback(func(childHwnd uintptr, _ uintptr) uintptr {
			var cpid uint32
			procGetWindowThreadProcessId.Call(childHwnd, uintptr(unsafe.Pointer(&cpid)))
			if cpid != 0 && cpid != fgPID {
				realPID = cpid
				return 0 // stop enumeration
			}
			return 1
		})
		procEnumChildWindows.Call(fgHwnd, cb, 0)
		if realPID != 0 {
			return realPID
		}
	}
	return fgPID
}

func readFriendlyExeName(exePath string) string {
	base := filepath.Base(exePath)
	fallback := strings.TrimSuffix(base, filepath.Ext(base))
	if fallback == "" {
		fallback = base
	}

	pUTF16, err := xwin.UTF16PtrFromString(exePath)
	if err != nil {
		return fallback
	}
	var handle uint32
	verSize, _, _ := procGetFileVersionInfoSizeW.Call(
		uintptr(unsafe.Pointer(pUTF16)),
		uintptr(unsafe.Pointer(&handle)),
	)
	if verSize == 0 || verSize > 4<<20 {
		return fallback
	}

	verData := make([]byte, verSize)
	ok, _, _ := procGetFileVersionInfoW.Call(
		uintptr(unsafe.Pointer(pUTF16)),
		0,
		verSize,
		uintptr(unsafe.Pointer(&verData[0])),
	)
	if ok == 0 {
		return fallback
	}

	// Read VarFileInfo\Translation table (pairs of uint16 langID + codePage)
	type langCodePage struct {
		lang     uint16
		codePage uint16
	}
	candidates := []langCodePage{}
	if transSub, err := xwin.UTF16PtrFromString(`\VarFileInfo\Translation`); err == nil {
		var transPtr uintptr
		var transLen uint32
		r, _, _ := procVerQueryValueW.Call(
			uintptr(unsafe.Pointer(&verData[0])),
			uintptr(unsafe.Pointer(transSub)),
			uintptr(unsafe.Pointer(&transPtr)),
			uintptr(unsafe.Pointer(&transLen)),
		)
		if r != 0 && transPtr != 0 && transLen >= 4 {
			rawTrans := unsafe.Slice((*byte)(unsafe.Pointer(transPtr)), int(transLen))
			for i := 0; i+4 <= len(rawTrans); i += 4 {
				candidates = append(candidates, langCodePage{
					lang:     binary.LittleEndian.Uint16(rawTrans[i : i+2]),
					codePage: binary.LittleEndian.Uint16(rawTrans[i+2 : i+4]),
				})
			}
		}
	}
	// Common English / Neutral / Simplified Chinese fallbacks
	candidates = append(candidates,
		langCodePage{0x0409, 0x04B0},
		langCodePage{0x0804, 0x04B0},
		langCodePage{0x0000, 0x04B0},
		langCodePage{0x0409, 0x04E4},
	)

	for _, keyName := range []string{"FileDescription", "ProductName"} {
		for _, lc := range candidates {
			query := fmt.Sprintf(`\StringFileInfo\%04x%04x\%s`, lc.lang, lc.codePage, keyName)
			qPtr, err := xwin.UTF16PtrFromString(query)
			if err != nil {
				continue
			}
			var valPtr uintptr
			var valChars uint32
			r, _, _ := procVerQueryValueW.Call(
				uintptr(unsafe.Pointer(&verData[0])),
				uintptr(unsafe.Pointer(qPtr)),
				uintptr(unsafe.Pointer(&valPtr)),
				uintptr(unsafe.Pointer(&valChars)),
			)
			if r != 0 && valPtr != 0 && valChars > 0 && valChars < 512 {
				u16 := unsafe.Slice((*uint16)(unsafe.Pointer(valPtr)), int(valChars))
				val := strings.TrimSpace(xwin.UTF16ToString(u16))
				if val != "" {
					return val
				}
			}
		}
	}
	return fallback
}

func (a *Adapter) FrontmostApp() (*platform.AppInfo, error) {
	fgHwnd, _, _ := procGetForegroundWindow.Call()
	pid := resolveForegroundProcessID(fgHwnd)
	if pid == 0 {
		return &platform.AppInfo{}, nil
	}
	exePath := queryProcessImagePath(pid)
	if exePath == "" {
		return &platform.AppInfo{}, nil
	}

	appID := wincodec.SanitizeWindowsAppID(filepath.Base(exePath))
	if appID == "" {
		return &platform.AppInfo{}, nil
	}

	a.appPathsMu.RLock()
	cachedName, hasName := a.appNames[exePath]
	a.appPathsMu.RUnlock()

	if !hasName {
		cachedName = readFriendlyExeName(exePath)
		a.appPathsMu.Lock()
		a.appPaths[appID] = exePath
		a.appNames[exePath] = cachedName
		a.appPathsMu.Unlock()
	} else {
		a.appPathsMu.RLock()
		_, hasPath := a.appPaths[appID]
		a.appPathsMu.RUnlock()
		if !hasPath {
			a.appPathsMu.Lock()
			a.appPaths[appID] = exePath
			a.appPathsMu.Unlock()
		}
	}

	return &platform.AppInfo{
		BundleID: appID,
		Name:     cachedName,
	}, nil
}

func (a *Adapter) resolveExePathForAppID(bundleID string) string {
	key := strings.ToLower(strings.TrimSpace(bundleID))
	if key == "" {
		return ""
	}

	a.appPathsMu.RLock()
	if p, ok := a.appPaths[key]; ok && p != "" {
		a.appPathsMu.RUnlock()
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	} else {
		a.appPathsMu.RUnlock()
	}

	// Fallback 1: check SystemRoot / System32 (e.g. explorer.exe, notepad.exe) and PATH
	candidates := []string{key}
	if !strings.HasSuffix(key, ".exe") {
		candidates = append(candidates, key+".exe")
	}
	if winDir := os.Getenv("SystemRoot"); winDir != "" {
		for _, c := range candidates {
			for _, dir := range []string{winDir, filepath.Join(winDir, "System32")} {
				full := filepath.Join(dir, c)
				if st, err := os.Stat(full); err == nil && !st.IsDir() {
					a.appPathsMu.Lock()
					a.appPaths[key] = full
					a.appPathsMu.Unlock()
					return full
				}
			}
		}
	}

	// Fallback 2: enumerate currently running processes via CreateToolhelp32Snapshot
	snap, err := xwin.CreateToolhelp32Snapshot(xwin.TH32CS_SNAPPROCESS, 0)
	if err == nil {
		defer xwin.CloseHandle(snap)
		var pe xwin.ProcessEntry32
		pe.Size = uint32(unsafe.Sizeof(pe))
		if err := xwin.Process32First(snap, &pe); err == nil {
			for {
				exeName := xwin.UTF16ToString(pe.ExeFile[:])
				if wincodec.SanitizeWindowsAppID(exeName) == key {
					if full := queryProcessImagePath(pe.ProcessID); full != "" {
						a.appPathsMu.Lock()
						a.appPaths[key] = full
						a.appPathsMu.Unlock()
						return full
					}
				}
				if err := xwin.Process32Next(snap, &pe); err != nil {
					break
				}
			}
		}
	}
	return ""
}

func hiconToPNG(hIcon uintptr) ([]byte, error) {
	if hIcon == 0 {
		return nil, nil
	}
	var ii iconInfo
	r, _, _ := procGetIconInfo.Call(hIcon, uintptr(unsafe.Pointer(&ii)))
	if r == 0 {
		return nil, nil
	}
	if ii.HbmColor != 0 {
		defer procDeleteObject.Call(ii.HbmColor)
	}
	if ii.HbmMask != 0 {
		defer procDeleteObject.Call(ii.HbmMask)
	}

	targetBmp := ii.HbmColor
	if targetBmp == 0 {
		targetBmp = ii.HbmMask
	}
	if targetBmp == 0 {
		return nil, nil
	}

	var bm gdiBitmap
	gotObj, _, _ := procGetObjectW.Call(targetBmp, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
	if gotObj == 0 || bm.BmWidth <= 0 || bm.BmHeight <= 0 {
		return nil, nil
	}
	w := int(bm.BmWidth)
	h := int(bm.BmHeight)
	if ii.HbmColor == 0 && h > 1 {
		// Monochrome mask-only icon stores AND + XOR masks vertically stacked.
		h /= 2
	}

	hdc, _, _ := procCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil, nil
	}
	defer procDeleteDC.Call(hdc)

	bih := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h), // top-down scanlines
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: 0, // BI_RGB
	}
	bgra := make([]byte, w*h*4)
	lines, _, _ := procGetDIBits.Call(
		hdc,
		targetBmp,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&bgra[0])),
		uintptr(unsafe.Pointer(&bih)),
		0, // DIB_RGB_COLORS
	)
	if lines == 0 {
		return nil, nil
	}

	hasAlpha := false
	for i := 3; i < len(bgra); i += 4 {
		if bgra[i] != 0 {
			hasAlpha = true
			break
		}
	}

	// If color bitmap has all-zero alpha channel (legacy 24-bit/palette icon), apply 1-bit AND mask from HbmMask.
	var maskBGRA []byte
	if !hasAlpha && ii.HbmMask != 0 {
		maskBih := bih
		maskBuf := make([]byte, w*h*4)
		mLines, _, _ := procGetDIBits.Call(
			hdc,
			ii.HbmMask,
			0,
			uintptr(h),
			uintptr(unsafe.Pointer(&maskBuf[0])),
			uintptr(unsafe.Pointer(&maskBih)),
			0,
		)
		if mLines != 0 {
			maskBGRA = maskBuf
		}
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		si := i * 4
		b, g, rCh, a := bgra[si], bgra[si+1], bgra[si+2], bgra[si+3]
		if !hasAlpha {
			if maskBGRA != nil && (maskBGRA[si] != 0 || maskBGRA[si+1] != 0 || maskBGRA[si+2] != 0) {
				a = 0
			} else {
				a = 255
			}
		}
		img.Pix[si] = rCh
		img.Pix[si+1] = g
		img.Pix[si+2] = b
		img.Pix[si+3] = a
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (a *Adapter) ExtractAppIconPNG(bundleID string) ([]byte, error) {
	if strings.TrimSpace(bundleID) == "" || !utf8.ValidString(bundleID) {
		return nil, nil
	}
	exePath := a.resolveExePathForAppID(bundleID)
	if exePath == "" {
		return nil, nil
	}
	pUTF16, err := xwin.UTF16PtrFromString(exePath)
	if err != nil {
		return nil, nil
	}

	// Prefer 128x128 high-resolution icon extraction via PrivateExtractIconsW.
	var hIcon uintptr
	var iconID uint32
	extracted, _, _ := procPrivateExtractIconsW.Call(
		uintptr(unsafe.Pointer(pUTF16)),
		0,
		128,
		128,
		uintptr(unsafe.Pointer(&hIcon)),
		uintptr(unsafe.Pointer(&iconID)),
		1,
		0,
	)
	if extracted == 0 || hIcon == 0 || hIcon == ^uintptr(0) {
		hIcon = 0
		var sfi shFileInfoW
		ret, _, _ := procSHGetFileInfoW.Call(
			uintptr(unsafe.Pointer(pUTF16)),
			0,
			uintptr(unsafe.Pointer(&sfi)),
			unsafe.Sizeof(sfi),
			shgfiIcon|shgfiLargeIcon,
		)
		if ret != 0 && sfi.HIcon != 0 {
			hIcon = sfi.HIcon
		}
	}
	if hIcon == 0 {
		return nil, nil
	}
	defer procDestroyIcon.Call(hIcon)

	return hiconToPNG(hIcon)
}
