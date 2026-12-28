package shortcut

import (
	"sync"
	"time"
)

const (
	DefaultMaxTapHold = 350 * time.Millisecond
	DefaultMaxTapGap  = 320 * time.Millisecond
)

type PhysMod uint16

const (
	PhysNone       PhysMod = 0
	PhysLeftCtrl   PhysMod = 1 << 0
	PhysRightCtrl  PhysMod = 1 << 1
	PhysLeftAlt    PhysMod = 1 << 2
	PhysRightAlt   PhysMod = 1 << 3
	PhysLeftShift  PhysMod = 1 << 4
	PhysRightShift PhysMod = 1 << 5
	PhysLeftSuper  PhysMod = 1 << 6
	PhysRightSuper PhysMod = 1 << 7
	PhysFn         PhysMod = 1 << 8
)

func (m PhysMod) FamilyAndSide() (ModifierFamily, ModifierSide, bool) {
	switch m {
	case PhysLeftCtrl:
		return ModCtrl, SideLeft, true
	case PhysRightCtrl:
		return ModCtrl, SideRight, true
	case PhysLeftAlt:
		return ModAlt, SideLeft, true
	case PhysRightAlt:
		return ModAlt, SideRight, true
	case PhysLeftShift:
		return ModShift, SideLeft, true
	case PhysRightShift:
		return ModShift, SideRight, true
	case PhysLeftSuper:
		return ModSuper, SideLeft, true
	case PhysRightSuper:
		return ModSuper, SideRight, true
	case PhysFn:
		return ModFn, SideAny, true
	default:
		return 0, SideNone, false
	}
}

// ComboMatchesHeld checks whether a parsed combination shortcut's modifiers match the currently held physical modifiers.
func (p Parsed) ComboMatchesHeld(held PhysMod) bool {
	if p.Kind != TriggerCombo {
		return false
	}
	return p.Ctrl.MatchesPhysicalSides(held&PhysLeftCtrl != 0, held&PhysRightCtrl != 0) &&
		p.Alt.MatchesPhysicalSides(held&PhysLeftAlt != 0, held&PhysRightAlt != 0) &&
		p.Shift.MatchesPhysicalSides(held&PhysLeftShift != 0, held&PhysRightShift != 0) &&
		p.Super.MatchesPhysicalSides(held&PhysLeftSuper != 0, held&PhysRightSuper != 0)
}

type tapBinding struct {
	actionID string
	parsed   Parsed
	callback func()
}

// TapTracker tracks modifier and Fn press/release sequences to detect clean double-taps
// (with Left/Right/Any side distinction) and single-tap Fn without false positives during
// regular shortcut combinations (e.g. Cmd+C followed by Cmd+V) or long holds.
type TapTracker struct {
	mu      sync.Mutex
	maxHold time.Duration
	maxGap  time.Duration
	afterFn func(d time.Duration, f func()) TimerHandle

	bindings map[string]tapBinding // keyed by actionID

	heldMask         PhysMod
	activeDownMod    PhysMod
	activeDownAt     time.Time
	contaminated     bool
	lastCleanMod     PhysMod
	lastCleanUpAt    time.Time
	pendingFnSeq     uint64
	pendingFnTimer   TimerHandle
	pendingFnAction  func()
}

type TimerHandle interface {
	Stop() bool
}

type stdTimer struct {
	*time.Timer
}

func NewTapTracker() *TapTracker {
	return &TapTracker{
		maxHold:  DefaultMaxTapHold,
		maxGap:   DefaultMaxTapGap,
		bindings: make(map[string]tapBinding),
		afterFn: func(d time.Duration, f func()) TimerHandle {
			return stdTimer{time.AfterFunc(d, f)}
		},
	}
}

func (t *TapTracker) SetClockConfig(maxHold, maxGap time.Duration, afterFn func(d time.Duration, f func()) TimerHandle) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if maxHold > 0 {
		t.maxHold = maxHold
	}
	if maxGap > 0 {
		t.maxGap = maxGap
	}
	if afterFn != nil {
		t.afterFn = afterFn
	}
}

func (t *TapTracker) UpsertBinding(actionID string, p Parsed, cb func()) {
	if cb == nil || (p.Kind != TriggerDoubleTap && p.Kind != TriggerSingleFn) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bindings[actionID] = tapBinding{
		actionID: actionID,
		parsed:   p,
		callback: cb,
	}
}

func (t *TapTracker) RemoveBinding(actionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bindings, actionID)
	if len(t.bindings) == 0 {
		t.resetStateLocked()
	}
}

func (t *TapTracker) Count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.bindings)
}

func (t *TapTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resetStateLocked()
}

func (t *TapTracker) resetStateLocked() {
	t.heldMask = 0
	t.activeDownMod = 0
	t.activeDownAt = time.Time{}
	t.contaminated = false
	t.lastCleanMod = 0
	t.lastCleanUpAt = time.Time{}
	t.cancelPendingFnLocked()
}

func (t *TapTracker) cancelPendingFnLocked() {
	t.pendingFnSeq++
	if t.pendingFnTimer != nil {
		t.pendingFnTimer.Stop()
		t.pendingFnTimer = nil
	}
	t.pendingFnAction = nil
}

// NotifyOtherActivity must be called whenever any non-modifier key press or mouse press/scroll occurs.
// It contaminates any in-progress modifier hold and clears any half-completed double-tap or pending single-Fn.
func (t *TapTracker) NotifyOtherActivity() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.contaminated = true
	t.lastCleanMod = 0
	t.lastCleanUpAt = time.Time{}
	t.cancelPendingFnLocked()
}

// SyncHeldMask reconciles the tracker's heldMask against OS high-level modifier flags so missed key-up
// events (for example across lock screen or sleep transitions) never leave stale bits set.
func (t *TapTracker) SyncHeldMask(allowedMask PhysMod) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.heldMask &= allowedMask
	if t.activeDownMod != 0 && (t.heldMask&t.activeDownMod) == 0 {
		t.activeDownMod = 0
	}
}

func (t *TapTracker) HeldMask() PhysMod {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.heldMask
}

func (t *TapTracker) findDoubleTapCallbackLocked(prevMod, curMod PhysMod) func() {
	curFam, curSide, okCur := curMod.FamilyAndSide()
	prevFam, _, okPrev := prevMod.FamilyAndSide()
	if !okCur || !okPrev || curFam != prevFam {
		return nil
	}
	samePhysicalKey := prevMod == curMod
	for _, b := range t.bindings {
		if b.parsed.Kind != TriggerDoubleTap || b.parsed.TapTarget != curFam {
			continue
		}
		if curFam == ModFn {
			return b.callback
		}
		switch b.parsed.TapSide {
		case SideAny:
			return b.callback
		case SideLeft, SideRight:
			if samePhysicalKey && b.parsed.TapSide == curSide {
				return b.callback
			}
		}
	}
	return nil
}

func (t *TapTracker) findSingleFnCallbackLocked() func() {
	for _, b := range t.bindings {
		if b.parsed.Kind == TriggerSingleFn {
			return b.callback
		}
	}
	return nil
}

func (t *TapTracker) hasDoubleTapFnLocked() bool {
	for _, b := range t.bindings {
		if b.parsed.Kind == TriggerDoubleTap && b.parsed.TapTarget == ModFn {
			return true
		}
	}
	return false
}

// OnModifier processes a physical modifier or Fn transition and invokes any matched callback asynchronously.
func (t *TapTracker) OnModifier(mod PhysMod, down bool, now time.Time) {
	if _, _, ok := mod.FamilyAndSide(); !ok {
		return
	}

	var toFire func()

	t.mu.Lock()
	if down {
		// Ignore OS key auto-repeat while the same physical modifier is already held down.
		if (t.heldMask & mod) != 0 {
			t.mu.Unlock()
			return
		}
		t.heldMask |= mod

		if mod == PhysFn {
			// A second Fn press cancels any delayed single-Fn timer so DoubleTap+Fn can take over.
			t.cancelPendingFnLocked()
		} else {
			t.cancelPendingFnLocked()
		}

		if (t.heldMask &^ mod) != 0 {
			// Another modifier is simultaneously held: contaminate all taps.
			t.contaminated = true
			t.activeDownMod = 0
			t.lastCleanMod = 0
			t.lastCleanUpAt = time.Time{}
		} else {
			// Check whether too much time elapsed since the previous clean tap.
			if t.lastCleanMod != 0 && now.Sub(t.lastCleanUpAt) > t.maxGap {
				t.lastCleanMod = 0
				t.lastCleanUpAt = time.Time{}
			}
			t.activeDownMod = mod
			t.activeDownAt = now
			t.contaminated = false
		}
		t.mu.Unlock()
		return
	}

	// Key release
	wasHeld := (t.heldMask & mod) != 0
	t.heldMask &^= mod
	if !wasHeld {
		t.mu.Unlock()
		return
	}

	downAt := t.activeDownAt
	isCleanTap := !t.contaminated &&
		t.activeDownMod == mod &&
		t.heldMask == 0 &&
		!downAt.IsZero() &&
		now.Sub(downAt) <= t.maxHold

	t.activeDownMod = 0
	t.activeDownAt = time.Time{}
	if !isCleanTap {
		t.lastCleanMod = 0
		t.lastCleanUpAt = time.Time{}
		t.mu.Unlock()
		return
	}

	// Check if this clean tap completes a 2nd tap whose press started within maxGap after the 1st release!
	gap := downAt.Sub(t.lastCleanUpAt)
	if t.lastCleanMod != 0 && gap >= 0 && gap <= t.maxGap {
		if cb := t.findDoubleTapCallbackLocked(t.lastCleanMod, mod); cb != nil {
			t.lastCleanMod = 0
			t.lastCleanUpAt = time.Time{}
			t.cancelPendingFnLocked()
			toFire = cb
		}
	}

	if toFire == nil {
		if mod == PhysFn {
			singleCb := t.findSingleFnCallbackLocked()
			hasDoubleFn := t.hasDoubleTapFnLocked()
			if singleCb != nil && !hasDoubleFn {
				// Immediate zero-delay firing when only single-tap Fn is bound!
				t.lastCleanMod = 0
				t.lastCleanUpAt = time.Time{}
				toFire = singleCb
			} else if singleCb != nil && hasDoubleFn {
				// Both Fn and DoubleTap+Fn are bound: wait maxGap to disambiguate.
				t.lastCleanMod = mod
				t.lastCleanUpAt = now
				t.cancelPendingFnLocked()
				seq := t.pendingFnSeq
				t.pendingFnAction = singleCb
				gap := t.maxGap
				afterFn := t.afterFn
				t.pendingFnTimer = afterFn(gap, func() {
					t.firePendingFn(seq)
				})
			} else {
				t.lastCleanMod = mod
				t.lastCleanUpAt = now
			}
		} else {
			t.lastCleanMod = mod
			t.lastCleanUpAt = now
		}
	}
	t.mu.Unlock()

	if toFire != nil {
		go toFire()
	}
}

func (t *TapTracker) firePendingFn(seq uint64) {
	t.mu.Lock()
	if t.pendingFnSeq != seq || t.pendingFnAction == nil {
		t.mu.Unlock()
		return
	}
	cb := t.pendingFnAction
	t.pendingFnAction = nil
	t.pendingFnTimer = nil
	t.lastCleanMod = 0
	t.lastCleanUpAt = time.Time{}
	t.mu.Unlock()

	go cb()
}
