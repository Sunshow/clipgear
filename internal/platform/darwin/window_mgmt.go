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
	"clipgear/pkg/model"
)

var _ platform.WindowLayoutController = (*Adapter)(nil)

var (
	errAccessibilityRequired = errors.New("需要开启 macOS「辅助功能」权限才能控制窗口尺寸与位置")
	errNoActiveWindow        = errors.New("未找到可调整的当前活动窗口")
	errWindowInFullScreen    = errors.New("当前窗口处于系统全屏空间，请先退出全屏后再分屏")
	errWindowResizeFailed    = errors.New("当前窗口不支持移动或调整尺寸")
)

func collectQuartzDisplays() []platform.DisplayBounds {
	var cArr *C.CGQuartzDisplayGeom
	count := C.cg_collect_quartz_displays(&cArr)
	if count == 0 || cArr == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(cArr))

	raw := unsafe.Slice(cArr, int(count))
	out := make([]platform.DisplayBounds, len(raw))
	for i, d := range raw {
		out[i] = platform.DisplayBounds{
			ID: int(d.id),
			Frame: platform.Rect{
				X: int(d.frame_x),
				Y: int(d.frame_y),
				W: int(d.frame_w),
				H: int(d.frame_h),
			},
			WorkArea: platform.Rect{
				X: int(d.work_x),
				Y: int(d.work_y),
				W: int(d.work_w),
				H: int(d.work_h),
			},
		}
	}
	return out
}

func mapWinMgrError(code C.int) error {
	switch code {
	case C.CG_WIN_MGR_OK:
		return nil
	case C.CG_WIN_MGR_NO_ACCESSIBILITY:
		return errAccessibilityRequired
	case C.CG_WIN_MGR_NO_WINDOW:
		return errNoActiveWindow
	case C.CG_WIN_MGR_FULLSCREEN:
		return errWindowInFullScreen
	default:
		return errWindowResizeFailed
	}
}

func (a *Adapter) QueryDisplays() []platform.DisplayBounds {
	return collectQuartzDisplays()
}

func (a *Adapter) PerformWindowAction(
	action model.WindowAction,
	opts model.WindowActionOptions,
) (model.WindowActionResult, error) {
	if action == model.WindowActionMinimizeAllToggle {
		var minimized, restored C.int
		rc := C.cg_toggle_minimize_all_windows(&minimized, &restored)
		if err := mapWinMgrError(rc); err != nil {
			return model.WindowActionResult{}, err
		}
		return model.WindowActionResult{
			Action:         action,
			MinimizedCount: int(minimized),
			RestoredCount:  int(restored),
		}, nil
	}

	displays := collectQuartzDisplays()
	if len(displays) == 0 {
		return model.WindowActionResult{}, errors.New("未检测到可用显示器")
	}

	var handle C.uintptr_t
	var curX, curY, curW, curH C.int
	rc := C.cg_acquire_target_window(&handle, &curX, &curY, &curW, &curH)
	if err := mapWinMgrError(rc); err != nil {
		return model.WindowActionResult{}, err
	}
	defer C.cg_release_target_window(handle)

	curRect := platform.Rect{
		X: int(curX),
		Y: int(curY),
		W: int(curW),
		H: int(curH),
	}
	target, targetWork, ok := platform.ComputeWindowActionRect(displays, curRect, action, opts)
	if !ok {
		// 单显示器执行「上一屏幕 / 下一屏幕」时安全无操作返回
		if action == model.WindowActionPrevMonitor || action == model.WindowActionNextMonitor {
			return model.WindowActionResult{Action: action}, nil
		}
		return model.WindowActionResult{}, errors.New("不支持的窗口操作")
	}

	var actualW, actualH C.int
	applyRC := C.cg_apply_target_window_rect(
		handle,
		C.int(target.X),
		C.int(target.Y),
		C.int(target.W),
		C.int(target.H),
		&actualW,
		&actualH,
	)
	if err := mapWinMgrError(applyRC); err != nil {
		return model.WindowActionResult{}, err
	}

	adjX, adjY := platform.AdjustPositionForConstrainedSize(
		action,
		targetWork,
		target,
		int(actualW),
		int(actualH),
	)
	if adjX != target.X || adjY != target.Y {
		_ = C.cg_set_target_window_position(handle, C.int(adjX), C.int(adjY))
	}

	return model.WindowActionResult{Action: action}, nil
}
