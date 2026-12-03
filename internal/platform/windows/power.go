//go:build windows

package windows

import (
	"fmt"
	"runtime"
	"unsafe"

	xwin "golang.org/x/sys/windows"
)

func isValidPowerHandle(h uintptr) bool {
	return h != 0 && h != uintptr(xwin.InvalidHandle)
}

func (a *Adapter) releasePowerHandleLocked() {
	if !isValidPowerHandle(a.powerHandle) {
		a.powerHandle = 0
		a.powerSystemSet = false
		a.powerDisplaySet = false
		a.powerExecSet = false
		return
	}
	if a.powerDisplaySet {
		procPowerClearRequest.Call(a.powerHandle, powerRequestDisplayRequired)
	}
	if a.powerSystemSet {
		procPowerClearRequest.Call(a.powerHandle, powerRequestSystemRequired)
	}
	if a.powerExecSet {
		procPowerClearRequest.Call(a.powerHandle, powerRequestExecutionRequired)
	}
	_ = xwin.CloseHandle(xwin.Handle(a.powerHandle))
	a.powerHandle = 0
	a.powerSystemSet = false
	a.powerDisplaySet = false
	a.powerExecSet = false
}

func (a *Adapter) SetPreventSleep(active bool, preventDisplay bool) error {
	a.powerMu.Lock()
	defer a.powerMu.Unlock()

	if !active {
		a.releasePowerHandleLocked()
		return nil
	}

	if isValidPowerHandle(a.powerHandle) && a.powerSystemSet && a.powerDisplaySet == preventDisplay {
		return nil
	}

	newlyCreated := false
	if !isValidPowerHandle(a.powerHandle) {
		reasonPtr, err := xwin.UTF16PtrFromString("ClipGear Keep Awake")
		if err != nil {
			return fmt.Errorf("encode power request reason: %w", err)
		}
		ctx := powerReasonContext{
			Version:            powerRequestContextVersion,
			Flags:              powerRequestContextSimpleString,
			SimpleReasonString: reasonPtr,
		}
		h, _, callErr := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&ctx)))
		runtime.KeepAlive(reasonPtr)
		runtime.KeepAlive(&ctx)
		if !isValidPowerHandle(h) {
			return fmt.Errorf("PowerCreateRequest failed: %w", callErr)
		}
		a.powerHandle = h
		newlyCreated = true
	}

	if !a.powerSystemSet {
		ret, _, callErr := procPowerSetRequest.Call(a.powerHandle, powerRequestSystemRequired)
		if ret == 0 {
			if newlyCreated {
				a.releasePowerHandleLocked()
			}
			return fmt.Errorf("PowerSetRequest(SystemRequired) failed: %w", callErr)
		}
		a.powerSystemSet = true
	}

	if !a.powerExecSet {
		// Best-effort on Windows 8+ / S0 Modern Standby systems.
		if ret, _, _ := procPowerSetRequest.Call(a.powerHandle, powerRequestExecutionRequired); ret != 0 {
			a.powerExecSet = true
		}
	}

	if preventDisplay && !a.powerDisplaySet {
		ret, _, callErr := procPowerSetRequest.Call(a.powerHandle, powerRequestDisplayRequired)
		if ret == 0 {
			if newlyCreated {
				a.releasePowerHandleLocked()
			}
			return fmt.Errorf("PowerSetRequest(DisplayRequired) failed: %w", callErr)
		}
		a.powerDisplaySet = true
	} else if !preventDisplay && a.powerDisplaySet {
		procPowerClearRequest.Call(a.powerHandle, powerRequestDisplayRequired)
		a.powerDisplaySet = false
	}

	return nil
}
