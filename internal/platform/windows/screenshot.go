//go:build windows

package windows

import (
	"errors"
	"image"
	"math"
	"os"
	"strings"
	"syscall"
	"unsafe"

	xwin "golang.org/x/sys/windows"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func (a *Adapter) IsScreenCaptureTrusted() bool {
	return true
}

func (a *Adapter) RequestScreenCapturePermission() bool {
	return true
}

func (a *Adapter) OpenScreenCaptureSettings() error {
	return nil
}

func queryMonitorScale(hMon uintptr) float64 {
	if hMon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		hr, _, _ := procGetDpiForMonitor.Call(
			hMon,
			mdtEffectiveDPI,
			uintptr(unsafe.Pointer(&dpiX)),
			uintptr(unsafe.Pointer(&dpiY)),
		)
		if hr == 0 && dpiX > 0 {
			return float64(dpiX) / 96.0
		}
	}
	return 1.0
}

func readWindowClassName(hwnd uintptr) string {
	var buf [128]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return xwin.UTF16ToString(buf[:n])
}

func readWindowTitle(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if length == 0 || length > 2048 {
		return ""
	}
	buf := make([]uint16, length+1)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return strings.TrimSpace(xwin.UTF16ToString(buf[:n]))
}

func queryExtendedWindowBounds(hwnd uintptr) (winRect, bool) {
	var ext winRect
	if procDwmGetWindowAttribute.Find() == nil {
		hr, _, _ := procDwmGetWindowAttribute.Call(
			hwnd,
			dwmwaExtendedFrameBounds,
			uintptr(unsafe.Pointer(&ext)),
			unsafe.Sizeof(ext),
		)
		if hr == 0 && ext.Right > ext.Left && ext.Bottom > ext.Top {
			return ext, true
		}
	}
	var full winRect
	r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&full)))
	if r != 0 && full.Right > full.Left && full.Bottom > full.Top {
		return full, true
	}
	return winRect{}, false
}

func isWindowCloaked(hwnd uintptr) bool {
	if procDwmGetWindowAttribute.Find() != nil {
		return false
	}
	var cloaked uint32
	hr, _, _ := procDwmGetWindowAttribute.Call(
		hwnd,
		dwmwaCloaked,
		uintptr(unsafe.Pointer(&cloaked)),
		unsafe.Sizeof(cloaked),
	)
	return hr == 0 && cloaked != 0
}

func (a *Adapter) friendlyAppNameForHwnd(hwnd uintptr) string {
	pid := resolveForegroundProcessID(hwnd)
	if pid == 0 {
		return ""
	}
	exePath := queryProcessImagePath(pid)
	if exePath == "" {
		return ""
	}
	a.appPathsMu.RLock()
	cached, ok := a.appNames[exePath]
	a.appPathsMu.RUnlock()
	if ok {
		return cached
	}
	name := readFriendlyExeName(exePath)
	a.appPathsMu.Lock()
	a.appNames[exePath] = name
	a.appPathsMu.Unlock()
	return name
}

func (a *Adapter) enumerateMonitorWindows(monRect winRect) []model.ScreenshotWindowRect {
	selfPID := uint32(os.Getpid())
	a.focusMu.Lock()
	settingsHwnd := uintptr(0)
	if a.settingsOpen && a.settingsHwnd != 0 {
		settingsHwnd = a.settingsHwnd
	}
	a.focusMu.Unlock()

	var out []model.ScreenshotWindowRect
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			return 1
		}
		if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
			return 1
		}
		if isWindowCloaked(hwnd) {
			return 1
		}

		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == selfPID && (settingsHwnd == 0 || hwnd != settingsHwnd) {
			return 1
		}

		cls := readWindowClassName(hwnd)
		switch cls {
		case "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "Windows.UI.Core.CoreWindow":
			if cls != "Windows.UI.Core.CoreWindow" {
				return 1
			}
		}

		exIdx := int(gwlExStyle)
		exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(exIdx))
		if (exStyle&wsExTransparent) != 0 && (exStyle&wsExLayered) != 0 {
			return 1
		}

		bounds, ok := queryExtendedWindowBounds(hwnd)
		if !ok {
			return 1
		}
		w := int(bounds.Right - bounds.Left)
		h := int(bounds.Bottom - bounds.Top)
		if w < 40 || h < 30 {
			return 1
		}

		interL := max(int(bounds.Left), int(monRect.Left))
		interT := max(int(bounds.Top), int(monRect.Top))
		interR := min(int(bounds.Right), int(monRect.Right))
		interB := min(int(bounds.Bottom), int(monRect.Bottom))
		if interR-interL < 8 || interB-interT < 8 {
			return 1
		}

		out = append(out, model.ScreenshotWindowRect{
			ID:      uint64(hwnd),
			AppName: a.friendlyAppNameForHwnd(hwnd),
			Title:   readWindowTitle(hwnd),
			X:       int(bounds.Left - monRect.Left),
			Y:       int(bounds.Top - monRect.Top),
			W:       w,
			H:       h,
		})
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

func extractBitmapToNRGBA(hdc uintptr, hbm uintptr, fullW, fullH int, crop image.Rectangle) (*image.NRGBA, bool, error) {
	bih := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(fullW),
		BiHeight:      -int32(fullH), // top-down scanlines
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: 0, // BI_RGB
	}
	bgra := make([]byte, fullW*fullH*4)
	lines, _, _ := procGetDIBits.Call(
		hdc,
		hbm,
		0,
		uintptr(fullH),
		uintptr(unsafe.Pointer(&bgra[0])),
		uintptr(unsafe.Pointer(&bih)),
		0,
	)
	if lines == 0 {
		return nil, false, errors.New("GetDIBits failed")
	}

	crop = crop.Intersect(image.Rect(0, 0, fullW, fullH))
	cw := crop.Dx()
	ch := crop.Dy()
	if cw <= 0 || ch <= 0 {
		return nil, false, errors.New("empty crop bounds")
	}

	img := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	nonBlank := false
	for y := 0; y < ch; y++ {
		srcRow := (crop.Min.Y + y) * fullW * 4
		dstRow := y * img.Stride
		for x := 0; x < cw; x++ {
			si := srcRow + (crop.Min.X+x)*4
			di := dstRow + x*4
			b, g, rCh, a := bgra[si], bgra[si+1], bgra[si+2], bgra[si+3]
			if rCh != 0 || g != 0 || b != 0 || a != 0 {
				nonBlank = true
			}
			img.Pix[di] = rCh
			img.Pix[di+1] = g
			img.Pix[di+2] = b
			img.Pix[di+3] = 255
		}
	}
	return img, nonBlank, nil
}

func (a *Adapter) CaptureActiveDisplay() (*platform.CapturedDisplay, error) {
	var cursor winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	ptPacked := uintptr(uint32(cursor.X)) | (uintptr(uint32(cursor.Y)) << 32)
	hMon, _, _ := procMonitorFromPoint.Call(ptPacked, monitorDefaultToNearest)

	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	monRect := winRect{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	if hMon != 0 {
		if r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); r != 0 {
			monRect = mi.RcMonitor
		}
	}

	physW := int(monRect.Right - monRect.Left)
	physH := int(monRect.Bottom - monRect.Top)
	if physW <= 0 || physH <= 0 {
		return nil, errors.New("invalid monitor dimensions")
	}
	scale := queryMonitorScale(hMon)

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, errors.New("GetDC(0) failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hbm, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(physW), uintptr(physH))
	if hbm == 0 {
		return nil, errors.New("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hbm)

	oldObj, _, _ := procSelectObject.Call(hdcMem, hbm)
	defer procSelectObject.Call(hdcMem, oldObj)

	bltOK, _, _ := procBitBlt.Call(
		hdcMem,
		0,
		0,
		uintptr(physW),
		uintptr(physH),
		hdcScreen,
		uintptr(int(monRect.Left)),
		uintptr(int(monRect.Top)),
		srccopy|captureBlt,
	)
	if bltOK == 0 {
		return nil, errors.New("BitBlt screen capture failed")
	}

	img, _, err := extractBitmapToNRGBA(hdcMem, hbm, physW, physH, image.Rect(0, 0, physW, physH))
	if err != nil {
		return nil, err
	}

	logicalX := int(math.Round(float64(monRect.Left) / scale))
	logicalY := int(math.Round(float64(monRect.Top) / scale))
	logicalW := max(1, int(math.Round(float64(physW)/scale)))
	logicalH := max(1, int(math.Round(float64(physH)/scale)))

	return &platform.CapturedDisplay{
		LogicalX:    logicalX,
		LogicalY:    logicalY,
		LogicalW:    logicalW,
		LogicalH:    logicalH,
		PhysX:       int(monRect.Left),
		PhysY:       int(monRect.Top),
		ScaleFactor: scale,
		Image:       img,
		Windows:     a.enumerateMonitorWindows(monRect),
	}, nil
}

func (a *Adapter) CaptureWindow(windowID uint64) (*platform.CapturedWindow, error) {
	hwnd := uintptr(windowID)
	if hwnd == 0 {
		return nil, errors.New("invalid window handle")
	}
	if valid, _, _ := procIsWindow.Call(hwnd); valid == 0 {
		return nil, errors.New("target window no longer exists")
	}
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
		return nil, errors.New("target window is hidden")
	}
	if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
		return nil, errors.New("target window is minimized")
	}

	var fullRect winRect
	if r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&fullRect))); r == 0 {
		return nil, errors.New("GetWindowRect failed")
	}
	fullW := int(fullRect.Right - fullRect.Left)
	fullH := int(fullRect.Bottom - fullRect.Top)
	if fullW <= 0 || fullH <= 0 {
		return nil, errors.New("empty window bounds")
	}

	extRect, ok := queryExtendedWindowBounds(hwnd)
	if !ok {
		extRect = fullRect
	}

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, errors.New("GetDC(0) failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hbm, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(fullW), uintptr(fullH))
	if hbm == 0 {
		return nil, errors.New("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hbm)

	oldObj, _, _ := procSelectObject.Call(hdcMem, hbm)
	defer procSelectObject.Call(hdcMem, oldObj)

	printed, _, _ := procPrintWindow.Call(hwnd, hdcMem, pwRenderFullContent)
	if printed == 0 {
		printed, _, _ = procPrintWindow.Call(hwnd, hdcMem, 0)
	}
	if printed == 0 {
		return nil, errors.New("PrintWindow failed")
	}

	crop := image.Rect(
		int(extRect.Left-fullRect.Left),
		int(extRect.Top-fullRect.Top),
		int(extRect.Right-fullRect.Left),
		int(extRect.Bottom-fullRect.Top),
	)
	img, nonBlank, err := extractBitmapToNRGBA(hdcMem, hbm, fullW, fullH, crop)
	if err != nil {
		return nil, err
	}
	if !nonBlank {
		return nil, errors.New("PrintWindow produced blank buffer")
	}

	midX := (fullRect.Left + fullRect.Right) / 2
	midY := (fullRect.Top + fullRect.Bottom) / 2
	ptPacked := uintptr(uint32(midX)) | (uintptr(uint32(midY)) << 32)
	hMon, _, _ := procMonitorFromPoint.Call(ptPacked, monitorDefaultToNearest)

	return &platform.CapturedWindow{
		ID:          windowID,
		ScaleFactor: queryMonitorScale(hMon),
		Image:       img,
	}, nil
}

func (a *Adapter) ConfigureScreenshotWindow(nativeWindowPtr uintptr, display *platform.CapturedDisplay) error {
	if nativeWindowPtr == 0 || display == nil || display.Image == nil {
		return nil
	}
	exIdx := int(gwlExStyle)
	exStyle, _, _ := procGetWindowLongPtrW.Call(nativeWindowPtr, uintptr(exIdx))
	nextEx := (exStyle | wsExToolWindow) &^ wsExAppWindow
	if nextEx != exStyle {
		procSetWindowLongPtrW.Call(nativeWindowPtr, uintptr(exIdx), nextEx)
	}

	cornerPref := uint32(dwmwcpDoNotRound)
	procDwmSetWindowAttribute.Call(
		nativeWindowPtr,
		dwmwaWindowCornerPreference,
		uintptr(unsafe.Pointer(&cornerPref)),
		unsafe.Sizeof(cornerPref),
	)
	borderNone := uint32(dwmColorNone)
	procDwmSetWindowAttribute.Call(
		nativeWindowPtr,
		dwmwaBorderColor,
		uintptr(unsafe.Pointer(&borderNone)),
		unsafe.Sizeof(borderNone),
	)

	physW := display.Image.Bounds().Dx()
	physH := display.Image.Bounds().Dy()
	procSetWindowPos.Call(
		nativeWindowPtr,
		hwndTopmost,
		uintptr(display.PhysX),
		uintptr(display.PhysY),
		uintptr(physW),
		uintptr(physH),
		swpFrameChanged|swpShowWindow,
	)
	forceForegroundWindow(nativeWindowPtr)
	return nil
}
