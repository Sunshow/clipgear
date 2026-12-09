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
	"image"
	"os"
	"os/exec"
	"strings"
	"time"
	"unsafe"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func (a *Adapter) IsScreenCaptureTrusted() bool {
	return C.cg_is_screen_capture_trusted() != 0
}

func (a *Adapter) RequestScreenCapturePermission() bool {
	if C.cg_is_screen_capture_trusted() != 0 {
		return true
	}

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
	if bundlePath != "" {
		if _, err := os.Stat(lsregisterBin); err == nil {
			ctxLS, cancelLS := context.WithTimeout(context.Background(), 2*time.Second)
			_ = exec.CommandContext(ctxLS, lsregisterBin, "-f", bundlePath).Run()
			cancelLS()
		}
	}

	return C.cg_request_screen_capture_permission() != 0
}

func (a *Adapter) ResetScreenCapturePermission() error {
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

	// 2. 清理同 Bundle ID 残留的旧签名（如更换开发者证书或早期 Ad-hoc 签名版）失效 TCC 屏幕录制记录
	ctxTCC, cancelTCC := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelTCC()
	err := exec.CommandContext(ctxTCC, tccutilBin, "reset", "ScreenCapture", bundleID).Run()
	if err == nil {
		// 留出短暂窗口让 tccd 同步移除旧 csreq 记录，随后再由 CGRequestScreenCaptureAccess 注册新签名条目
		time.Sleep(150 * time.Millisecond)
	}
	return err
}

func (a *Adapter) OpenScreenCaptureSettings() error {
	C.cg_open_screen_capture_settings()
	return nil
}

func (a *Adapter) CaptureActiveDisplay() (*platform.CapturedDisplay, error) {
	res := C.cg_capture_active_display()
	defer C.cg_free_captured_display(res)

	if res.ok == 0 {
		msg := strings.TrimSpace(C.GoString(res.err_msg))
		if msg == "" {
			msg = "macOS 屏幕截图失败"
		}
		return nil, errors.New(msg)
	}

	pixW := int(res.pixel_w)
	pixH := int(res.pixel_h)
	expectedLen := pixW * pixH * 4
	if pixW <= 0 || pixH <= 0 || int(res.nrgba_len) < expectedLen || res.nrgba_bytes == nil {
		return nil, errors.New("无效的屏幕像素数据")
	}

	pix := C.GoBytes(unsafe.Pointer(res.nrgba_bytes), C.int(expectedLen))
	img := &image.NRGBA{
		Pix:    pix,
		Stride: pixW * 4,
		Rect:   image.Rect(0, 0, pixW, pixH),
	}

	var wins []model.ScreenshotWindowRect
	if res.window_count > 0 && res.windows != nil {
		cWins := unsafe.Slice(res.windows, int(res.window_count))
		wins = make([]model.ScreenshotWindowRect, 0, len(cWins))
		for _, cw := range cWins {
			wins = append(wins, model.ScreenshotWindowRect{
				ID:      uint64(cw.window_id),
				AppName: C.GoString(cw.app_name),
				Title:   C.GoString(cw.title),
				X:       int(cw.x),
				Y:       int(cw.y),
				W:       int(cw.w),
				H:       int(cw.h),
			})
		}
	}

	return &platform.CapturedDisplay{
		LogicalX:    int(res.logical_x),
		LogicalY:    int(res.logical_y),
		LogicalW:    int(res.logical_w),
		LogicalH:    int(res.logical_h),
		PhysX:       int(res.logical_x),
		PhysY:       int(res.logical_y),
		ScaleFactor: float64(res.scale_factor),
		Image:       img,
		Windows:     wins,
	}, nil
}

func (a *Adapter) CaptureWindow(windowID uint64) (*platform.CapturedWindow, error) {
	if windowID == 0 {
		return nil, errors.New("invalid window id")
	}
	res := C.cg_capture_window(C.uint64_t(windowID))
	defer C.cg_free_captured_window(res)

	if res.ok == 0 {
		msg := strings.TrimSpace(C.GoString(res.err_msg))
		if msg == "" {
			msg = "抓取独立窗口图层失败"
		}
		return nil, errors.New(msg)
	}

	pixW := int(res.pixel_w)
	pixH := int(res.pixel_h)
	expectedLen := pixW * pixH * 4
	if pixW <= 0 || pixH <= 0 || int(res.nrgba_len) < expectedLen || res.nrgba_bytes == nil {
		return nil, errors.New("无效的窗口像素数据")
	}

	pix := C.GoBytes(unsafe.Pointer(res.nrgba_bytes), C.int(expectedLen))
	img := &image.NRGBA{
		Pix:    pix,
		Stride: pixW * 4,
		Rect:   image.Rect(0, 0, pixW, pixH),
	}

	return &platform.CapturedWindow{
		ID:          windowID,
		ScaleFactor: float64(res.scale_factor),
		Image:       img,
	}, nil
}

func (a *Adapter) ConfigureScreenshotWindow(nativeWindowPtr uintptr, display *platform.CapturedDisplay) error {
	if nativeWindowPtr == 0 || display == nil {
		return nil
	}
	C.cg_configure_screenshot_window(
		C.uintptr_t(nativeWindowPtr),
		C.int(display.LogicalX),
		C.int(display.LogicalY),
		C.int(display.LogicalW),
		C.int(display.LogicalH),
	)
	return nil
}
