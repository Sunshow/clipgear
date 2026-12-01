//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	xwin "golang.org/x/sys/windows"

	winplat "clipgear/internal/platform/windows"
)

var (
	siUser32                   = xwin.NewLazySystemDLL("user32.dll")
	siKernel32                 = xwin.NewLazySystemDLL("kernel32.dll")
	procRegisterWindowMessageW = siUser32.NewProc("RegisterWindowMessageW")
	procRegisterClassExW       = siUser32.NewProc("RegisterClassExW")
	procCreateWindowExW        = siUser32.NewProc("CreateWindowExW")
	procDestroyWindow          = siUser32.NewProc("DestroyWindow")
	procDefWindowProcW         = siUser32.NewProc("DefWindowProcW")
	procFindWindowExW          = siUser32.NewProc("FindWindowExW")
	procPostMessageW           = siUser32.NewProc("PostMessageW")
	procGetMessageW            = siUser32.NewProc("GetMessageW")
	procTranslateMessage       = siUser32.NewProc("TranslateMessage")
	procDispatchMessageW       = siUser32.NewProc("DispatchMessageW")
	procPostQuitMessage        = siUser32.NewProc("PostQuitMessage")
	procGetModuleHandleW       = siKernel32.NewProc("GetModuleHandleW")
)

const (
	hwndMessageOnly = ^uintptr(2) // (HWND)-3 == HWND_MESSAGE
	wmClose         = 0x0010
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
	Private uint32
}

type windowsRuntimePlatform struct {
	*winplat.Adapter
}

func newDesktopPlatform() desktopPlatform {
	return &windowsRuntimePlatform{Adapter: winplat.NewAdapter()}
}

func (p *windowsRuntimePlatform) PrepareRuntime() {}

func instanceKeyForRoot(dataRoot string) string {
	norm := strings.ToLower(filepath.Clean(strings.TrimSpace(dataRoot)))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:8])
}

func (p *windowsRuntimePlatform) AcquireSingleInstance(dataRoot string, onActivate func()) (func(), bool) {
	key := instanceKeyForRoot(dataRoot)
	mutexName, _ := xwin.UTF16PtrFromString(`Local\ClipGear-Instance-` + key)
	classNameStr := "ClipGearSingleInstanceClass_" + key
	winNameStr := "ClipGearSingleInstanceWin_" + key
	wakeMsgStr, _ := xwin.UTF16PtrFromString("ClipGearWakeup_" + key)

	wakeMsgID, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(wakeMsgStr)))
	className, _ := xwin.UTF16PtrFromString(classNameStr)
	winName, _ := xwin.UTF16PtrFromString(winNameStr)

	hMutex, mutexErr := xwin.CreateMutex(nil, false, mutexName)
	if errors.Is(mutexErr, xwin.ERROR_ALREADY_EXISTS) {
		if hMutex != 0 {
			_ = xwin.CloseHandle(hMutex)
		}
		// Notify the already-running primary instance to show its popup window.
		for i := 0; i < 10; i++ {
			targetHwnd, _, _ := procFindWindowExW.Call(
				hwndMessageOnly,
				0,
				uintptr(unsafe.Pointer(className)),
				uintptr(unsafe.Pointer(winName)),
			)
			if targetHwnd != 0 && wakeMsgID != 0 {
				procPostMessageW.Call(targetHwnd, wakeMsgID, 0, 0)
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		return func() {}, true
	}
	if mutexErr != nil {
		return func() {}, false
	}

	readyCh := make(chan uintptr, 1)
	doneCh := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(doneCh)

		hInst, _, _ := procGetModuleHandleW.Call(0)
		cb := syscall.NewCallback(func(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
			if wakeMsgID != 0 && uintptr(msg) == wakeMsgID {
				if onActivate != nil {
					go onActivate()
				}
				return 0
			}
			if msg == wmClose {
				procDestroyWindow.Call(hwnd)
				procPostQuitMessage.Call(0)
				return 0
			}
			ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
			return ret
		})

		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   cb,
			HInstance:     hInst,
			LpszClassName: className,
		}
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(winName)),
			0,
			0, 0, 0, 0,
			hwndMessageOnly,
			0,
			hInst,
			0,
		)
		readyCh <- hwnd
		if hwnd == 0 {
			return
		}

		var m winMsg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	msgHwnd := <-readyCh
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			if msgHwnd != 0 {
				procPostMessageW.Call(msgHwnd, wmClose, 0, 0)
				select {
				case <-doneCh:
				case <-time.After(500 * time.Millisecond):
				}
			}
			if hMutex != 0 {
				_ = xwin.CloseHandle(hMutex)
			}
		})
	}
	return release, false
}
