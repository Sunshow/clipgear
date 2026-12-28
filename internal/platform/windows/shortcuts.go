//go:build windows

package windows

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"clipgear/internal/shortcut"
)

type winComboBinding struct {
	vk       uint32
	parsed   shortcut.Parsed
	callback func()
}

type kbdllHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type hookWinMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
	Private uint32
}

var (
	winLLHookOnce     sync.Once
	winLLHookCallback uintptr
	winLLActiveOwner  atomic.Pointer[Adapter]
)

func ensureWinLLHookCallback() uintptr {
	winLLHookOnce.Do(func() {
		winLLHookCallback = syscall.NewCallback(func(nCode int, wParam uintptr, lParam uintptr) uintptr {
			if nCode >= 0 && lParam != 0 {
				if owner := winLLActiveOwner.Load(); owner != nil {
					if owner.handleLowLevelKey(uint32(wParam), (*kbdllHookStruct)(unsafe.Pointer(lParam))) {
						return 1
					}
				}
			}
			ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
			return ret
		})
	})
	return winLLHookCallback
}

var winKeyCodes = map[string]uint32{
	"a": 0x41, "b": 0x42, "c": 0x43, "d": 0x44, "e": 0x45, "f": 0x46,
	"g": 0x47, "h": 0x48, "i": 0x49, "j": 0x4A, "k": 0x4B, "l": 0x4C,
	"m": 0x4D, "n": 0x4E, "o": 0x4F, "p": 0x50, "q": 0x51, "r": 0x52,
	"s": 0x53, "t": 0x54, "u": 0x55, "v": 0x56, "w": 0x57, "x": 0x58,
	"y": 0x59, "z": 0x5A,
	"0": 0x30, "1": 0x31, "2": 0x32, "3": 0x33, "4": 0x34,
	"5": 0x35, "6": 0x36, "7": 0x37, "8": 0x38, "9": 0x39,
	";": 0xBA, "=": 0xBB, ",": 0xBC, "-": 0xBD, ".": 0xBE, "/": 0xBF,
	"`": 0xC0, "[": 0xDB, `\`: 0xDC, "]": 0xDD, "'": 0xDE, "+": 0xBB,
	"backspace":  0x08,
	"tab":        0x09,
	"return":     0x0D,
	"enter":      0x0D,
	"escape":     0x1B,
	"space":      0x20,
	"pageup":     0x21,
	"page up":    0x21,
	"pagedown":   0x22,
	"page down":  0x22,
	"end":        0x23,
	"home":       0x24,
	"arrowleft":  0x25,
	"left":       0x25,
	"arrowup":    0x26,
	"up":         0x26,
	"arrowright": 0x27,
	"right":      0x27,
	"arrowdown":  0x28,
	"down":       0x28,
	"delete":     0x2E,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"f13": 0x7C, "f14": 0x7D, "f15": 0x7E, "f16": 0x7F, "f17": 0x80, "f18": 0x81,
	"f19": 0x82, "f20": 0x83, "f21": 0x84, "f22": 0x85, "f23": 0x86, "f24": 0x87,
}

func resolveWindowsVK(canonicalKey string) (uint32, error) {
	lower := strings.ToLower(strings.TrimSpace(canonicalKey))
	if vk, ok := winKeyCodes[lower]; ok {
		return vk, nil
	}
	return 0, fmt.Errorf("不支持的 Windows 快捷键按键: %s", canonicalKey)
}

func mapWinModifierVK(vk uint32) (shortcut.PhysMod, bool) {
	switch vk {
	case vkLControl:
		return shortcut.PhysLeftCtrl, true
	case vkRControl:
		return shortcut.PhysRightCtrl, true
	case vkLMenu:
		return shortcut.PhysLeftAlt, true
	case vkRMenu:
		return shortcut.PhysRightAlt, true
	case vkLShift:
		return shortcut.PhysLeftShift, true
	case vkRShift:
		return shortcut.PhysRightShift, true
	case vkLWin:
		return shortcut.PhysLeftSuper, true
	case vkRWin:
		return shortcut.PhysRightSuper, true
	default:
		return shortcut.PhysNone, false
	}
}

func sampleLiveWinHeldMask() shortcut.PhysMod {
	var m shortcut.PhysMod
	if isKeyDown(vkLControl) {
		m |= shortcut.PhysLeftCtrl
	}
	if isKeyDown(vkRControl) {
		m |= shortcut.PhysRightCtrl
	}
	if isKeyDown(vkLMenu) {
		m |= shortcut.PhysLeftAlt
	}
	if isKeyDown(vkRMenu) {
		m |= shortcut.PhysRightAlt
	}
	if isKeyDown(vkLShift) {
		m |= shortcut.PhysLeftShift
	}
	if isKeyDown(vkRShift) {
		m |= shortcut.PhysRightShift
	}
	if isKeyDown(vkLWin) {
		m |= shortcut.PhysLeftSuper
	}
	if isKeyDown(vkRWin) {
		m |= shortcut.PhysRightSuper
	}
	return m
}

func (a *Adapter) initSpecialShortcuts() {
	a.scOnce.Do(func() {
		a.tapTracker = shortcut.NewTapTracker()
		a.sidedCombos = make(map[string]winComboBinding)
	})
}

func (a *Adapter) closeSpecialShortcuts() {
	a.scMu.Lock()
	if a.tapTracker != nil {
		a.tapTracker.Reset()
	}
	a.sidedCombos = make(map[string]winComboBinding)
	a.recordingActive.Store(false)
	stopDone, tid := a.detachHookThreadLocked()
	a.scMu.Unlock()

	waitWinHookStop(tid, stopDone)
}

func (a *Adapter) CanHandleGlobalShortcut(raw string) bool {
	p, ok := shortcut.Parse(raw)
	if !ok || !p.IsSpecial() {
		return false
	}
	return shortcut.ValidateForOS("windows", false, p) == nil
}

func (a *Adapter) handleLowLevelKey(msg uint32, info *kbdllHookStruct) bool {
	if info == nil || (info.Flags&llkhfInjected) != 0 {
		return false
	}
	isDown := msg == wmKeyDown || msg == wmSysKeyDown
	isUp := msg == wmKeyUp || msg == wmSysKeyUp
	if !isDown && !isUp {
		return false
	}

	if mod, isMod := mapWinModifierVK(info.VkCode); isMod {
		a.scMu.Lock()
		if isDown {
			a.winPhysHeld |= mod
		} else {
			a.winPhysHeld &^= mod
		}
		tr := a.tapTracker
		a.scMu.Unlock()

		if a.recordingActive.Load() {
			if tr != nil {
				tr.Reset()
			}
			return false
		}
		if tr != nil {
			tr.OnModifier(mod, isDown, time.Now())
		}
		return false
	}

	if isDown {
		var matchedCb func()
		swallow := false

		a.scMu.Lock()
		tr := a.tapTracker
		if !a.recordingActive.Load() && len(a.sidedCombos) > 0 {
			liveMask := sampleLiveWinHeldMask()
			// Union low-level tracked state with GetAsyncKeyState and prune any modifier definitely not held
			held := a.winPhysHeld | liveMask
			if liveMask == 0 && a.winPhysHeld != 0 {
				// Keep winPhysHeld for the synchronous WH_KEYBOARD_LL frame (before async state updates)
				held = a.winPhysHeld
			}
			for _, rule := range a.sidedCombos {
				if rule.vk == info.VkCode && rule.parsed.ComboMatchesHeld(held) {
					swallow = true
					if a.swallowedVK != info.VkCode {
						a.swallowedVK = info.VkCode
						matchedCb = rule.callback
					}
					break
				}
			}
		}
		a.scMu.Unlock()

		if tr != nil {
			tr.NotifyOtherActivity()
		}
		if matchedCb != nil {
			go matchedCb()
		}
		return swallow
	}

	// Key up for non-modifier
	a.scMu.Lock()
	if a.swallowedVK == info.VkCode {
		a.swallowedVK = 0
		a.scMu.Unlock()
		return true
	}
	a.scMu.Unlock()
	return false
}

func (a *Adapter) ensureHookThreadLocked() error {
	needHook := (a.tapTracker != nil && a.tapTracker.Count() > 0) || len(a.sidedCombos) > 0
	if !needHook {
		return nil
	}
	if a.hookThreadID != 0 {
		return nil
	}

	cb := ensureWinLLHookCallback()
	winLLActiveOwner.Store(a)

	type startRes struct {
		tid uint32
		err error
	}
	readyCh := make(chan startRes, 1)
	doneCh := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(doneCh)

		tidRaw, _, _ := procGetCurrentTID.Call()
		tid := uint32(tidRaw)

		// Force creation of the thread message queue before installing the hook or receiving WM_QUIT.
		var initMsg hookWinMsg
		procPostThreadMessageW.Call(uintptr(tid), 0, 0, 0)
		procGetMessageW.Call(uintptr(unsafe.Pointer(&initMsg)), 0, 0, 0)

		hHook, _, hookErr := procSetWindowsHookExW.Call(whKeyboardLL, cb, 0, 0)
		if hHook == 0 {
			readyCh <- startRes{err: fmt.Errorf("SetWindowsHookExW(WH_KEYBOARD_LL) failed: %v", hookErr)}
			return
		}
		defer procUnhookWindowsHookEx.Call(hHook)

		readyCh <- startRes{tid: tid}

		var m hookWinMsg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 || m.Message == wmQuit {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	res := <-readyCh
	if res.err != nil {
		return res.err
	}
	a.hookThreadID = res.tid
	a.hookStopDone = doneCh
	return nil
}

func (a *Adapter) detachHookThreadLocked() (chan struct{}, uint32) {
	tid := a.hookThreadID
	done := a.hookStopDone
	a.hookThreadID = 0
	a.hookStopDone = nil
	a.winPhysHeld = 0
	a.swallowedVK = 0
	if winLLActiveOwner.Load() == a {
		winLLActiveOwner.Store(nil)
	}
	return done, tid
}

func waitWinHookStop(tid uint32, done chan struct{}) {
	if tid == 0 || done == nil {
		return
	}
	procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}
}

func (a *Adapter) RegisterSpecialGlobalShortcut(raw string, actionID string, callback func()) error {
	if callback == nil {
		return fmt.Errorf("shortcut callback must not be nil")
	}
	p, ok := shortcut.Parse(raw)
	if !ok || !p.IsSpecial() {
		return fmt.Errorf("无效的特殊快捷键: %s", raw)
	}
	if err := shortcut.ValidateForOS("windows", false, p); err != nil {
		return err
	}

	a.initSpecialShortcuts()
	a.scMu.Lock()
	defer a.scMu.Unlock()

	for existingAction, existingCombo := range a.sidedCombos {
		if existingAction != actionID && shortcut.Overlap(p, existingCombo.parsed) {
			return fmt.Errorf("快捷键 %s 已被注册", raw)
		}
	}

	a.tapTracker.RemoveBinding(actionID)
	delete(a.sidedCombos, actionID)

	if p.Kind == shortcut.TriggerDoubleTap {
		a.tapTracker.UpsertBinding(actionID, p, callback)
	} else if p.IsSidedCombo() {
		vk, err := resolveWindowsVK(p.Key)
		if err != nil {
			return err
		}
		a.sidedCombos[actionID] = winComboBinding{
			vk:       vk,
			parsed:   p,
			callback: callback,
		}
	}

	if err := a.ensureHookThreadLocked(); err != nil {
		a.tapTracker.RemoveBinding(actionID)
		delete(a.sidedCombos, actionID)
		return err
	}
	return nil
}

func (a *Adapter) UnregisterSpecialGlobalShortcut(_ string, actionID string) error {
	a.initSpecialShortcuts()
	a.scMu.Lock()
	a.tapTracker.RemoveBinding(actionID)
	delete(a.sidedCombos, actionID)
	needHook := (a.tapTracker != nil && a.tapTracker.Count() > 0) || len(a.sidedCombos) > 0
	var stopDone chan struct{}
	var tid uint32
	if !needHook && a.hookThreadID != 0 {
		stopDone, tid = a.detachHookThreadLocked()
	}
	a.scMu.Unlock()

	waitWinHookStop(tid, stopDone)
	return nil
}

func (a *Adapter) SetShortcutRecordingMode(active bool, _ func(down bool)) {
	a.initSpecialShortcuts()
	a.recordingActive.Store(active)
	if a.tapTracker != nil {
		a.tapTracker.Reset()
	}
}
