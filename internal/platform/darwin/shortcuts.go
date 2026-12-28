//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"clipgear/internal/shortcut"
)

var (
	darwinSpecialRegistryMu   sync.RWMutex
	darwinActiveTapTracker    *shortcut.TapTracker
	darwinComboCallbackByID   = make(map[int]func())
	darwinFnRecordingObserver func(down bool)
	darwinRecordingMode       bool
)

//export cgGoSpecialComboTriggered
func cgGoSpecialComboTriggered(comboID C.int) {
	darwinSpecialRegistryMu.RLock()
	rec := darwinRecordingMode
	cb := darwinComboCallbackByID[int(comboID)]
	darwinSpecialRegistryMu.RUnlock()
	if !rec && cb != nil {
		go cb()
	}
}

//export cgGoSpecialModifierEvent
func cgGoSpecialModifierEvent(physMod C.int, isDown C.int, allowedMask C.int) {
	mod := shortcut.PhysMod(physMod)
	down := isDown != 0
	allowed := shortcut.PhysMod(allowedMask)

	darwinSpecialRegistryMu.RLock()
	tr := darwinActiveTapTracker
	rec := darwinRecordingMode
	fnObs := darwinFnRecordingObserver
	darwinSpecialRegistryMu.RUnlock()

	if tr != nil {
		tr.SyncHeldMask(allowed)
	}
	if rec {
		if mod == shortcut.PhysFn && fnObs != nil {
			go fnObs(down)
		}
		if tr != nil {
			tr.Reset()
		}
		return
	}
	if tr != nil {
		tr.OnModifier(mod, down, time.Now())
	}
}

//export cgGoSpecialOtherActivity
func cgGoSpecialOtherActivity() {
	darwinSpecialRegistryMu.RLock()
	tr := darwinActiveTapTracker
	darwinSpecialRegistryMu.RUnlock()
	if tr != nil {
		tr.NotifyOtherActivity()
	}
}

func (a *Adapter) initSpecialShortcuts() {
	a.scOnce.Do(func() {
		a.tapTracker = shortcut.NewTapTracker()
		a.sidedCombos = make(map[string]darwinComboBinding)
		a.nextComboID = 1

		darwinSpecialRegistryMu.Lock()
		darwinActiveTapTracker = a.tapTracker
		darwinSpecialRegistryMu.Unlock()
	})
}

func (a *Adapter) closeSpecialShortcuts() {
	a.scOpMu.Lock()
	defer a.scOpMu.Unlock()

	if a.tapTracker != nil {
		a.tapTracker.Reset()
	}
	a.sidedCombos = make(map[string]darwinComboBinding)
	a.recordingActive = false

	darwinSpecialRegistryMu.Lock()
	darwinComboCallbackByID = make(map[int]func())
	darwinFnRecordingObserver = nil
	darwinRecordingMode = false
	if darwinActiveTapTracker == a.tapTracker {
		darwinActiveTapTracker = nil
	}
	darwinSpecialRegistryMu.Unlock()

	C.cg_shutdown_special_shortcut_monitors()
}

func (a *Adapter) CanHandleGlobalShortcut(raw string) bool {
	p, ok := shortcut.Parse(raw)
	return ok && p.IsSpecial()
}

func encodeCSideSpec(s shortcut.ModifierSide) C.uint8_t {
	switch s {
	case shortcut.SideLeft:
		return 1
	case shortcut.SideRight:
		return 2
	case shortcut.SideBoth:
		return 3
	case shortcut.SideAny:
		return 4
	default:
		return 0
	}
}

var darwinPositionalKeyCodes = map[string]uint16{
	// Letters (ANSI QWERTY fallback)
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7,
	"c": 8, "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16,
	"t": 17, "o": 31, "u": 32, "i": 34, "p": 35, "l": 37, "j": 38, "k": 40,
	"n": 45, "m": 46,
	// Number row
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26,
	"8": 28, "0": 29,
	// Punctuation
	"=": 24, "-": 27, "]": 30, "[": 33, "'": 39, ";": 41, `\`: 42,
	",": 43, "/": 44, ".": 47, "`": 50, "+": 24,
	// Named keys
	"return":    36,
	"enter":     36,
	"tab":       48,
	"space":     49,
	"backspace": 51,
	"delete":    117,
	"escape":    53,
	"home":      115,
	"pageup":    116,
	"page up":   116,
	"end":       119,
	"pagedown":  121,
	"page down": 121,
	"arrowleft": 123,
	"left":      123,
	"arrowright": 124,
	"right":     124,
	"arrowdown": 125,
	"down":      125,
	"arrowup":   126,
	"up":        126,
	// Function keys
	"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97,
	"f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111,
	"f13": 105, "f14": 107, "f15": 113, "f16": 106, "f17": 64, "f18": 79,
	"f19": 80, "f20": 90,
}

func resolveDarwinVirtualKeyCode(canonicalKey string) (uint16, error) {
	lower := strings.ToLower(strings.TrimSpace(canonicalKey))
	if len(lower) == 1 && lower[0] >= 'a' && lower[0] <= 'z' {
		if code := int(C.cg_keycode_for_ascii_letter(C.ushort(lower[0]))); code >= 0 && code < 128 {
			return uint16(code), nil
		}
	}
	if code, ok := darwinPositionalKeyCodes[lower]; ok {
		return code, nil
	}
	return 0, fmt.Errorf("不支持的 macOS 快捷键按键: %s", canonicalKey)
}

func (a *Adapter) syncDarwinSpecialMonitorsLocked() {
	needTap := 0
	if a.tapTracker != nil && a.tapTracker.Count() > 0 {
		needTap = 1
	}
	rec := 0
	if a.recordingActive {
		rec = 1
	}

	comboCount := len(a.sidedCombos)
	var cCombos *C.CGSidedComboSpec
	if comboCount > 0 {
		rawPtr := C.calloc(C.size_t(comboCount), C.size_t(unsafe.Sizeof(C.CGSidedComboSpec{})))
		defer C.free(rawPtr)
		cCombos = (*C.CGSidedComboSpec)(rawPtr)
		slice := unsafe.Slice(cCombos, comboCount)
		idx := 0
		for _, b := range a.sidedCombos {
			slice[idx] = C.CGSidedComboSpec{
				id:         C.int(b.id),
				key_code:   C.uint16_t(b.keyCode),
				ctrl_side:  encodeCSideSpec(b.parsed.Ctrl),
				alt_side:   encodeCSideSpec(b.parsed.Alt),
				shift_side: encodeCSideSpec(b.parsed.Shift),
				super_side: encodeCSideSpec(b.parsed.Super),
			}
			idx++
		}
	}

	// Update Go callback lookup map under leaf lock before syncing C monitors.
	cbMap := make(map[int]func(), comboCount)
	for _, b := range a.sidedCombos {
		cbMap[b.id] = b.callback
	}
	darwinSpecialRegistryMu.Lock()
	darwinActiveTapTracker = a.tapTracker
	darwinComboCallbackByID = cbMap
	darwinRecordingMode = a.recordingActive
	darwinSpecialRegistryMu.Unlock()

	C.cg_sync_special_shortcut_monitors(
		C.int(needTap),
		C.int(rec),
		cCombos,
		C.size_t(comboCount),
	)
}

func (a *Adapter) RegisterSpecialGlobalShortcut(raw string, actionID string, callback func()) error {
	if callback == nil {
		return fmt.Errorf("shortcut callback must not be nil")
	}
	p, ok := shortcut.Parse(raw)
	if !ok || !p.IsSpecial() {
		return fmt.Errorf("无效的特殊快捷键: %s", raw)
	}
	if err := shortcut.ValidateForOS("darwin", false, p); err != nil {
		return err
	}

	a.initSpecialShortcuts()
	a.scOpMu.Lock()
	defer a.scOpMu.Unlock()

	// Ensure no intra-process overlap with another already-bound special shortcut
	for existingAction, existingCombo := range a.sidedCombos {
		if existingAction != actionID && shortcut.Overlap(p, existingCombo.parsed) {
			return fmt.Errorf("快捷键 %s 已被注册", raw)
		}
	}

	// Clean any prior binding for the same actionID first
	a.tapTracker.RemoveBinding(actionID)
	delete(a.sidedCombos, actionID)

	if p.Kind == shortcut.TriggerDoubleTap || p.Kind == shortcut.TriggerSingleFn {
		a.tapTracker.UpsertBinding(actionID, p, callback)
	} else if p.IsSidedCombo() {
		kc, err := resolveDarwinVirtualKeyCode(p.Key)
		if err != nil {
			return err
		}
		id := a.nextComboID
		a.nextComboID++
		a.sidedCombos[actionID] = darwinComboBinding{
			id:       id,
			keyCode:  kc,
			parsed:   p,
			callback: callback,
		}
	}

	a.syncDarwinSpecialMonitorsLocked()
	return nil
}

func (a *Adapter) UnregisterSpecialGlobalShortcut(_ string, actionID string) error {
	a.initSpecialShortcuts()
	a.scOpMu.Lock()
	defer a.scOpMu.Unlock()

	a.tapTracker.RemoveBinding(actionID)
	delete(a.sidedCombos, actionID)
	a.syncDarwinSpecialMonitorsLocked()
	return nil
}

func (a *Adapter) SetShortcutRecordingMode(active bool, onFnTransition func(down bool)) {
	a.initSpecialShortcuts()
	a.scOpMu.Lock()
	defer a.scOpMu.Unlock()

	a.recordingActive = active
	if a.tapTracker != nil {
		a.tapTracker.Reset()
	}

	darwinSpecialRegistryMu.Lock()
	darwinRecordingMode = active
	if active {
		darwinFnRecordingObserver = onFnTransition
	} else {
		darwinFnRecordingObserver = nil
	}
	darwinSpecialRegistryMu.Unlock()

	a.syncDarwinSpecialMonitorsLocked()
}
