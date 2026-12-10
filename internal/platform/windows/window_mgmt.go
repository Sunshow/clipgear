//go:build windows

package windows

import (
	"errors"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

var _ platform.WindowLayoutController = (*Adapter)(nil)

var (
	errWinNoActiveWindow = errors.New("未找到可调整的当前活动窗口")

	enumDisplaysOnce sync.Once
	enumDisplaysCB   uintptr
	enumDisplaysMu   sync.Mutex
	enumDisplaysBuf  []platform.DisplayBounds

	enumWinsOnce sync.Once
	enumWinsCB   uintptr
	enumWinsMu   sync.Mutex
	enumWinsBuf  []uintptr
)

func collectWin32Displays() []platform.DisplayBounds {
	enumDisplaysOnce.Do(func() {
		enumDisplaysCB = syscall.NewCallback(func(hMon, _, _, _ uintptr) uintptr {
			var mi monitorInfo
			mi.CbSize = uint32(unsafe.Sizeof(mi))
			r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
			if r != 0 {
				enumDisplaysBuf = append(enumDisplaysBuf, platform.DisplayBounds{
					ID: len(enumDisplaysBuf) + 1,
					Frame: platform.Rect{
						X: int(mi.RcMonitor.Left),
						Y: int(mi.RcMonitor.Top),
						W: int(mi.RcMonitor.Right - mi.RcMonitor.Left),
						H: int(mi.RcMonitor.Bottom - mi.RcMonitor.Top),
					},
					WorkArea: platform.Rect{
						X: int(mi.RcWork.Left),
						Y: int(mi.RcWork.Top),
						W: int(mi.RcWork.Right - mi.RcWork.Left),
						H: int(mi.RcWork.Bottom - mi.RcWork.Top),
					},
				})
			}
			return 1
		})
	})

	enumDisplaysMu.Lock()
	enumDisplaysBuf = enumDisplaysBuf[:0]
	procEnumDisplayMonitors.Call(0, 0, enumDisplaysCB, 0)
	out := slices.Clone(enumDisplaysBuf)
	enumDisplaysMu.Unlock()
	return out
}

func enumTopLevelWindows() []uintptr {
	enumWinsOnce.Do(func() {
		enumWinsCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			enumWinsBuf = append(enumWinsBuf, hwnd)
			return 1
		})
	})

	enumWinsMu.Lock()
	enumWinsBuf = enumWinsBuf[:0]
	procEnumWindows.Call(enumWinsCB, 0)
	out := slices.Clone(enumWinsBuf)
	enumWinsMu.Unlock()
	return out
}

func isShellOrDesktopClass(cls string) bool {
	switch cls {
	case "Progman",
		"WorkerW",
		"Shell_TrayWnd",
		"Shell_SecondaryTrayWnd",
		"DV2ControlHost",
		"MultitaskingViewFrame",
		"Windows.UI.Core.CoreWindow":
		return true
	default:
		return false
	}
}

func isManageableNormalWindow(hwnd uintptr, selfPID uint32, settingsHwnd uintptr, requireMinimizable bool) bool {
	if hwnd == 0 {
		return false
	}
	if valid, _, _ := procIsWindow.Call(hwnd); valid == 0 {
		return false
	}
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
		return false
	}
	if isWindowCloaked(hwnd) {
		return false
	}

	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == selfPID && (settingsHwnd == 0 || hwnd != settingsHwnd) {
		return false
	}

	cls := readWindowClassName(hwnd)
	if isShellOrDesktopClass(cls) {
		return false
	}

	styleIdx := int(gwlStyle)
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(styleIdx))
	if (style & wsDisabled) != 0 {
		return false
	}

	exIdx := int(gwlExStyle)
	exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(exIdx))
	if (exStyle&wsExToolWindow) != 0 && (exStyle&wsExAppWindow) == 0 {
		return false
	}
	if (exStyle&wsExNoActivate) != 0 && (exStyle&wsExAppWindow) == 0 {
		return false
	}
	if (exStyle&wsExTransparent) != 0 && (exStyle&wsExLayered) != 0 {
		return false
	}

	if requireMinimizable {
		owner, _, _ := procGetWindow.Call(hwnd, gwOwner)
		if owner != 0 && (exStyle&wsExAppWindow) == 0 {
			return false
		}
		if (style&wsMinimizeBox) == 0 && (style&wsCaption) == 0 {
			return false
		}
	}

	bounds, ok := queryExtendedWindowBounds(hwnd)
	if !ok || (bounds.Right-bounds.Left) < 50 || (bounds.Bottom-bounds.Top) < 40 {
		return false
	}
	return true
}

func queryWindowBorderDelta(hwnd uintptr) (visRect platform.Rect, dLeft, dTop, dRight, dBottom int, ok bool) {
	var full winRect
	r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&full)))
	if r == 0 || full.Right <= full.Left || full.Bottom <= full.Top {
		return platform.Rect{}, 0, 0, 0, 0, false
	}
	ext, hasExt := queryExtendedWindowBounds(hwnd)
	if !hasExt {
		ext = full
	}
	vis := platform.Rect{
		X: int(ext.Left),
		Y: int(ext.Top),
		W: int(ext.Right - ext.Left),
		H: int(ext.Bottom - ext.Top),
	}
	return vis,
		int(full.Left - ext.Left),
		int(full.Top - ext.Top),
		int(full.Right - ext.Right),
		int(full.Bottom - ext.Bottom),
		true
}

func (a *Adapter) resolveTargetWindowForLayout() uintptr {
	selfPID := uint32(os.Getpid())

	a.focusMu.Lock()
	settingsHwnd := uintptr(0)
	if a.settingsOpen && a.settingsHwnd != 0 {
		settingsHwnd = a.settingsHwnd
	}
	prevExt := a.previousExternalHwnd
	a.focusMu.Unlock()

	fg, _, _ := procGetForegroundWindow.Call()
	if fg != 0 {
		var fgPID uint32
		procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&fgPID)))
		if fgPID == selfPID {
			if settingsHwnd != 0 && fg == settingsHwnd {
				return settingsHwnd
			}
		} else if isManageableNormalWindow(fg, selfPID, settingsHwnd, false) {
			return fg
		}
	}

	if prevExt != 0 && isManageableNormalWindow(prevExt, selfPID, settingsHwnd, false) {
		return prevExt
	}

	for _, hwnd := range enumTopLevelWindows() {
		if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
			continue
		}
		if isManageableNormalWindow(hwnd, selfPID, settingsHwnd, false) {
			return hwnd
		}
	}
	return 0
}

func (a *Adapter) toggleMinimizeAllWindows() (model.WindowActionResult, error) {
	a.winMgmtMu.Lock()
	defer a.winMgmtMu.Unlock()

	selfPID := uint32(os.Getpid())
	a.focusMu.Lock()
	settingsHwnd := uintptr(0)
	if a.settingsOpen && a.settingsHwnd != 0 {
		settingsHwnd = a.settingsHwnd
	}
	prevExt := a.previousExternalHwnd
	a.focusMu.Unlock()

	inGrace := !a.minimizedAt.IsZero() && time.Since(a.minimizedAt) < 600*time.Millisecond

	// 1. 过滤上次最小化批次中仍然存在且处于最小化状态的窗口
	aliveBatch := a.minimizedBatch[:0]
	for _, h := range a.minimizedBatch {
		if valid, _, _ := procIsWindow.Call(h); valid == 0 {
			continue
		}
		ic, _, _ := procIsIconic.Call(h)
		if ic != 0 || inGrace {
			aliveBatch = append(aliveBatch, h)
		}
	}
	a.minimizedBatch = aliveBatch

	// 2. 扫描当前桌面可见且未最小化的可最小化普通窗口
	var candidates []uintptr
	freshCount := 0
	for _, h := range enumTopLevelWindows() {
		if ic, _, _ := procIsIconic.Call(h); ic != 0 {
			continue
		}
		if !isManageableNormalWindow(h, selfPID, settingsHwnd, true) {
			continue
		}
		if inGrace && slices.Contains(a.minimizedBatch, h) {
			continue
		}
		candidates = append(candidates, h)
		if !slices.Contains(a.stubbornBatch, h) {
			freshCount++
		}
	}

	// 3. 若无新增可见窗口且存在上次最小化记录 -> 按逆 Z 序恢复并还原原焦点窗口
	if len(a.minimizedBatch) > 0 && freshCount == 0 {
		restored := 0
		for i := len(a.minimizedBatch) - 1; i >= 0; i-- {
			h := a.minimizedBatch[i]
			if valid, _, _ := procIsWindow.Call(h); valid == 0 {
				continue
			}
			r, _, _ := procShowWindowAsync.Call(h, swRestore)
			if r != 0 {
				restored++
			}
		}
		restoreFocus := a.savedFrontHwnd
		a.minimizedBatch = nil
		a.stubbornBatch = nil
		a.savedFrontHwnd = 0
		a.minimizedAt = time.Time{}

		if restoreFocus != 0 {
			if valid, _, _ := procIsWindow.Call(restoreFocus); valid != 0 {
				forceForegroundWindow(restoreFocus)
			}
		}
		return model.WindowActionResult{
			Action:        model.WindowActionMinimizeAllToggle,
			RestoredCount: restored,
		}, nil
	}

	// 4. 否则最小化当前所有候选窗口并记录批次
	a.minimizedBatch = nil
	a.stubbornBatch = nil
	a.savedFrontHwnd = 0
	a.minimizedAt = time.Time{}

	if len(candidates) == 0 {
		return model.WindowActionResult{Action: model.WindowActionMinimizeAllToggle}, nil
	}

	fg, _, _ := procGetForegroundWindow.Call()
	var fgPID uint32
	if fg != 0 {
		procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&fgPID)))
	}
	if fg != 0 && (fgPID != selfPID || (settingsHwnd != 0 && fg == settingsHwnd)) && slices.Contains(candidates, fg) {
		a.savedFrontHwnd = fg
	} else if prevExt != 0 && slices.Contains(candidates, prevExt) {
		a.savedFrontHwnd = prevExt
	} else {
		a.savedFrontHwnd = candidates[0]
	}

	minimized := 0
	for _, h := range candidates {
		r, _, _ := procShowWindowAsync.Call(h, swMinimize)
		if r != 0 {
			a.minimizedBatch = append(a.minimizedBatch, h)
			minimized++
		} else {
			a.stubbornBatch = append(a.stubbornBatch, h)
		}
	}
	if minimized > 0 {
		a.minimizedAt = time.Now()
	} else {
		a.savedFrontHwnd = 0
	}

	return model.WindowActionResult{
		Action:         model.WindowActionMinimizeAllToggle,
		MinimizedCount: minimized,
	}, nil
}

func (a *Adapter) PerformWindowAction(
	action model.WindowAction,
	opts model.WindowActionOptions,
) (model.WindowActionResult, error) {
	if action == model.WindowActionMinimizeAllToggle {
		return a.toggleMinimizeAllWindows()
	}

	displays := collectWin32Displays()
	if len(displays) == 0 {
		return model.WindowActionResult{}, errors.New("未检测到可用显示器")
	}

	hwnd := a.resolveTargetWindowForLayout()
	if hwnd == 0 {
		return model.WindowActionResult{}, errWinNoActiveWindow
	}

	if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}

	styleIdx := int(gwlStyle)
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(styleIdx))
	wasZoomedR, _, _ := procIsZoomed.Call(hwnd)
	wasZoomed := wasZoomedR != 0

	if action == model.WindowActionMaximize && (style&wsMaximizeBox) != 0 {
		procShowWindow.Call(hwnd, swMaximize)
		return model.WindowActionResult{Action: action}, nil
	}

	curVis, _, _, _, _, ok := queryWindowBorderDelta(hwnd)
	if !ok {
		return model.WindowActionResult{}, errWinNoActiveWindow
	}

	target, targetWork, layoutOK := platform.ComputeWindowActionRect(displays, curVis, action, opts)
	if !layoutOK {
		if action == model.WindowActionPrevMonitor || action == model.WindowActionNextMonitor {
			return model.WindowActionResult{Action: action}, nil
		}
		return model.WindowActionResult{}, errors.New("不支持的窗口操作")
	}

	// 若原窗口处于最大化状态且执行跨屏移动：先还原再移入目标屏幕并重新最大化（对齐 Win+Shift+Left/Right 体验）
	if wasZoomed && (action == model.WindowActionPrevMonitor || action == model.WindowActionNextMonitor) && (style&wsMaximizeBox) != 0 {
		procShowWindow.Call(hwnd, swRestore)
		_, dL, dT, dR, dB, hasDelta := queryWindowBorderDelta(hwnd)
		if !hasDelta {
			dL, dT, dR, dB = 0, 0, 0, 0
		}
		procSetWindowPos.Call(
			hwnd,
			0,
			uintptr(target.X+dL),
			uintptr(target.Y+dT),
			uintptr(target.W+(dR-dL)),
			uintptr(target.H+(dB-dT)),
			swpNoZOrder|swpNoActivate,
		)
		procShowWindow.Call(hwnd, swMaximize)
		return model.WindowActionResult{Action: action}, nil
	}

	if wasZoomed {
		procShowWindow.Call(hwnd, swRestore)
	}

	curVis, dLeft, dTop, dRight, dBottom, ok := queryWindowBorderDelta(hwnd)
	if !ok {
		return model.WindowActionResult{}, errWinNoActiveWindow
	}

	isResizable := (style & wsThickFrame) != 0
	if !isResizable {
		adjX, adjY := platform.AdjustPositionForConstrainedSize(action, targetWork, target, curVis.W, curVis.H)
		procSetWindowPos.Call(
			hwnd,
			0,
			uintptr(adjX+dLeft),
			uintptr(adjY+dTop),
			0,
			0,
			swpNoSize|swpNoZOrder|swpNoActivate,
		)
		return model.WindowActionResult{Action: action}, nil
	}

	procSetWindowPos.Call(
		hwnd,
		0,
		uintptr(target.X+dLeft),
		uintptr(target.Y+dTop),
		uintptr(target.W+(dRight-dLeft)),
		uintptr(target.H+(dBottom-dTop)),
		swpNoZOrder|swpNoActivate,
	)

	// 二次校验：兼容跨不同 DPI 显示器缩放变化导致阴影边框宽度变化，以及窗口最小尺寸限制（WM_GETMINMAXINFO）
	if afterVis, dL2, dT2, dR2, dB2, ok2 := queryWindowBorderDelta(hwnd); ok2 {
		adjX, adjY := platform.AdjustPositionForConstrainedSize(action, targetWork, target, afterVis.W, afterVis.H)
		borderChanged := dL2 != dLeft || dT2 != dTop || dR2 != dRight || dB2 != dBottom
		if borderChanged {
			procSetWindowPos.Call(
				hwnd,
				0,
				uintptr(target.X+dL2),
				uintptr(target.Y+dT2),
				uintptr(target.W+(dR2-dL2)),
				uintptr(target.H+(dB2-dT2)),
				swpNoZOrder|swpNoActivate,
			)
			afterVis, dL2, dT2, dR2, dB2, ok2 = queryWindowBorderDelta(hwnd)
			if ok2 {
				adjX, adjY = platform.AdjustPositionForConstrainedSize(action, targetWork, target, afterVis.W, afterVis.H)
			}
		}
		if ok2 && (afterVis.X != adjX || afterVis.Y != adjY) {
			procSetWindowPos.Call(
				hwnd,
				0,
				uintptr(adjX+dL2),
				uintptr(adjY+dT2),
				0,
				0,
				swpNoSize|swpNoZOrder|swpNoActivate,
			)
		}
	}

	return model.WindowActionResult{Action: action}, nil
}
