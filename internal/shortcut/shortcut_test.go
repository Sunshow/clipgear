package shortcut

import (
	"sync/atomic"
	"testing"
	"time"
)

type manualTimer struct {
	stopped atomic.Bool
	fn      func()
}

func (m *manualTimer) Stop() bool {
	return m.stopped.CompareAndSwap(false, true)
}

func (m *manualTimer) Fire() {
	if !m.stopped.Load() && m.fn != nil {
		m.fn()
	}
}

func TestParseCanonicalizeAndFormat(t *testing.T) {
	cases := []struct {
		raw       string
		canonical string
		mac       string
		win       string
		linux     string
		special   bool
	}{
		{
			raw:       "Shift+Super+V",
			canonical: "Shift+Super+V",
			mac:       "⇧⌘V",
			win:       "Shift+Win+V",
			linux:     "Shift+Super+V",
			special:   false,
		},
		{
			raw:       "rightoption+v",
			canonical: "RightAlt+V",
			mac:       "右⌥V",
			win:       "右Alt+V",
			linux:     "右Alt+V",
			special:   true,
		},
		{
			raw:       "LeftShift+LeftCmd+K",
			canonical: "LeftShift+LeftSuper+K",
			mac:       "左⇧左⌘K",
			win:       "左Shift+左Win+K",
			linux:     "左Shift+左Super+K",
			special:   true,
		},
		{
			raw:       "doubletap+leftoption",
			canonical: "DoubleTap+LeftAlt",
			mac:       "双击 左⌥",
			win:       "双击 左Alt",
			linux:     "双击 左Alt",
			special:   true,
		},
		{
			raw:       "DoubleTap+RightCmd",
			canonical: "DoubleTap+RightSuper",
			mac:       "双击 右⌘",
			win:       "双击 右Win",
			linux:     "双击 右Super",
			special:   true,
		},
		{
			raw:       "DoubleTap+Alt",
			canonical: "DoubleTap+Alt",
			mac:       "双击 ⌥",
			win:       "双击 Alt",
			linux:     "双击 Alt",
			special:   true,
		},
		{
			raw:       "fn",
			canonical: "Fn",
			mac:       "Fn",
			win:       "Fn",
			linux:     "Fn",
			special:   true,
		},
		{
			raw:       "DoubleTap+Fn",
			canonical: "DoubleTap+Fn",
			mac:       "双击 Fn",
			win:       "双击 Fn",
			linux:     "双击 Fn",
			special:   true,
		},
		{
			raw:       "F5",
			canonical: "F5",
			mac:       "F5",
			win:       "F5",
			linux:     "F5",
			special:   false,
		},
	}

	for _, tc := range cases {
		p, ok := Parse(tc.raw)
		if !ok {
			t.Fatalf("Parse(%q) failed", tc.raw)
		}
		if got := p.Canonical(); got != tc.canonical {
			t.Fatalf("Parse(%q).Canonical() = %q, want %q", tc.raw, got, tc.canonical)
		}
		if got := p.IsSpecial(); got != tc.special {
			t.Fatalf("Parse(%q).IsSpecial() = %v, want %v", tc.raw, got, tc.special)
		}
		if got := FormatForOS("darwin", tc.raw); got != tc.mac {
			t.Fatalf("FormatForOS(darwin, %q) = %q, want %q", tc.raw, got, tc.mac)
		}
		if got := FormatForOS("windows", tc.raw); got != tc.win {
			t.Fatalf("FormatForOS(windows, %q) = %q, want %q", tc.raw, got, tc.win)
		}
		if got := FormatForOS("linux", tc.raw); got != tc.linux {
			t.Fatalf("FormatForOS(linux, %q) = %q, want %q", tc.raw, got, tc.linux)
		}
	}

	for _, bad := range []string{"", "   ", "V", "DoubleTap+V", "Fn+V", "UnknownMod+V", "Super"} {
		if _, ok := Parse(bad); ok {
			t.Fatalf("expected Parse(%q) to fail", bad)
		}
	}
}

func TestOverlapAndToGeneric(t *testing.T) {
	// Sided left vs right do NOT overlap
	if RawOverlap("LeftAlt+V", "RightAlt+V") {
		t.Fatal("expected LeftAlt+V and RightAlt+V NOT to overlap")
	}
	if RawOverlap("DoubleTap+LeftAlt", "DoubleTap+RightAlt") {
		t.Fatal("expected DoubleTap+LeftAlt and DoubleTap+RightAlt NOT to overlap")
	}
	if RawOverlap("Fn", "DoubleTap+Fn") {
		t.Fatal("expected Fn and DoubleTap+Fn NOT to overlap")
	}

	// Sided overlaps with generic (Any)
	if !RawOverlap("LeftAlt+V", "Alt+V") {
		t.Fatal("expected LeftAlt+V and Alt+V to overlap")
	}
	if !RawOverlap("RightSuper+Q", "Super+Q") {
		t.Fatal("expected RightSuper+Q and Super+Q to overlap")
	}
	if !RawOverlap("DoubleTap+RightSuper", "DoubleTap+Super") {
		t.Fatal("expected DoubleTap+RightSuper and DoubleTap+Super to overlap")
	}

	p, ok := Parse("LeftShift+RightSuper+V")
	if !ok {
		t.Fatal("Parse failed")
	}
	if got := p.ToGeneric().Canonical(); got != "Shift+Super+V" {
		t.Fatalf("ToGeneric() = %q, want Shift+Super+V", got)
	}
	dt, _ := Parse("DoubleTap+LeftAlt")
	if got := dt.ToGeneric().Canonical(); got != "DoubleTap+Alt" {
		t.Fatalf("DoubleTap ToGeneric() = %q, want DoubleTap+Alt", got)
	}
}

func TestComboMatchesHeld(t *testing.T) {
	leftAltV, _ := Parse("LeftAlt+V")
	rightAltV, _ := Parse("RightAlt+V")
	anyAltV, _ := Parse("Alt+V")

	if !leftAltV.ComboMatchesHeld(PhysLeftAlt) || leftAltV.ComboMatchesHeld(PhysRightAlt) || leftAltV.ComboMatchesHeld(PhysLeftAlt|PhysRightAlt) {
		t.Fatal("LeftAlt+V side matching mismatch")
	}
	if !rightAltV.ComboMatchesHeld(PhysRightAlt) || rightAltV.ComboMatchesHeld(PhysLeftAlt) {
		t.Fatal("RightAlt+V side matching mismatch")
	}
	if !anyAltV.ComboMatchesHeld(PhysLeftAlt) || !anyAltV.ComboMatchesHeld(PhysRightAlt) || anyAltV.ComboMatchesHeld(PhysLeftAlt|PhysLeftCtrl) {
		t.Fatal("Alt+V side matching mismatch")
	}
}

func waitCount(t *testing.T, cnt *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if cnt.Load() == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("got count %d, want %d", cnt.Load(), want)
}

func TestTapTracker_LeftRightDoubleTapAndDirtyCancellation(t *testing.T) {
	tr := NewTapTracker()
	var leftOptHits, rightOptHits, rightCmdHits atomic.Int32

	pLeftOpt, _ := Parse("DoubleTap+LeftAlt")
	pRightOpt, _ := Parse("DoubleTap+RightAlt")
	pRightCmd, _ := Parse("DoubleTap+RightSuper")

	tr.UpsertBinding("global", pLeftOpt, func() { leftOptHits.Add(1) })
	tr.UpsertBinding("phrases", pRightOpt, func() { rightOptHits.Add(1) })
	tr.UpsertBinding("scratch", pRightCmd, func() { rightCmdHits.Add(1) })

	t0 := time.Unix(1000, 0)

	// 1. Double-tap Left Option -> triggers leftOptHits only
	tr.OnModifier(PhysLeftAlt, true, t0)
	tr.OnModifier(PhysLeftAlt, false, t0.Add(50*time.Millisecond))
	tr.OnModifier(PhysLeftAlt, true, t0.Add(160*time.Millisecond))
	tr.OnModifier(PhysLeftAlt, false, t0.Add(210*time.Millisecond))
	waitCount(t, &leftOptHits, 1)
	if rightOptHits.Load() != 0 {
		t.Fatalf("unexpected rightOptHits = %d", rightOptHits.Load())
	}

	// 2. Immediate 3rd tap of Left Option should NOT double-fire
	tr.OnModifier(PhysLeftAlt, true, t0.Add(290*time.Millisecond))
	tr.OnModifier(PhysLeftAlt, false, t0.Add(340*time.Millisecond))
	time.Sleep(15 * time.Millisecond)
	if leftOptHits.Load() != 1 {
		t.Fatalf("expected 3rd tap not to re-fire, got %d", leftOptHits.Load())
	}

	// 3. Alternating Left Option -> Right Option does NOT trigger sided bindings
	t1 := t0.Add(2 * time.Second)
	tr.OnModifier(PhysLeftAlt, true, t1)
	tr.OnModifier(PhysLeftAlt, false, t1.Add(40*time.Millisecond))
	tr.OnModifier(PhysRightAlt, true, t1.Add(120*time.Millisecond))
	tr.OnModifier(PhysRightAlt, false, t1.Add(160*time.Millisecond))
	time.Sleep(15 * time.Millisecond)
	if leftOptHits.Load() != 1 || rightOptHits.Load() != 0 {
		t.Fatalf("mixed left/right should not trigger sided bindings: left=%d right=%d", leftOptHits.Load(), rightOptHits.Load())
	}

	// 4. Right Cmd + C followed quickly by Right Cmd + V -> dirty taps must NOT trigger DoubleTap+RightSuper!
	t2 := t1.Add(2 * time.Second)
	tr.OnModifier(PhysRightSuper, true, t2)
	tr.NotifyOtherActivity() // 'C' pressed
	tr.OnModifier(PhysRightSuper, false, t2.Add(60*time.Millisecond))
	tr.OnModifier(PhysRightSuper, true, t2.Add(140*time.Millisecond))
	tr.NotifyOtherActivity() // 'V' pressed
	tr.OnModifier(PhysRightSuper, false, t2.Add(200*time.Millisecond))
	time.Sleep(15 * time.Millisecond)
	if rightCmdHits.Load() != 0 {
		t.Fatalf("Cmd+C -> Cmd+V falsely triggered DoubleTap+RightSuper: %d", rightCmdHits.Load())
	}

	// 5. Clean tap 1 of Right Cmd, then Right Cmd + V -> must NOT trigger!
	t3 := t2.Add(2 * time.Second)
	tr.OnModifier(PhysRightSuper, true, t3)
	tr.OnModifier(PhysRightSuper, false, t3.Add(45*time.Millisecond))
	tr.OnModifier(PhysRightSuper, true, t3.Add(130*time.Millisecond))
	tr.NotifyOtherActivity() // 'V' pressed before 2nd release
	tr.OnModifier(PhysRightSuper, false, t3.Add(190*time.Millisecond))
	time.Sleep(15 * time.Millisecond)
	if rightCmdHits.Load() != 0 {
		t.Fatalf("Tap Cmd -> Cmd+V falsely triggered: %d", rightCmdHits.Load())
	}

	// 6. Auto-repeat keydown during long hold (Windows WH_KEYBOARD_LL behavior) must NOT look like short tap
	t4 := t3.Add(2 * time.Second)
	tr.OnModifier(PhysRightAlt, true, t4)
	tr.OnModifier(PhysRightAlt, false, t4.Add(40*time.Millisecond))
	tr.OnModifier(PhysRightAlt, true, t4.Add(120*time.Millisecond))
	// Simulated Windows auto-repeat keydowns while holding RightAlt for 600ms:
	tr.OnModifier(PhysRightAlt, true, t4.Add(500*time.Millisecond))
	tr.OnModifier(PhysRightAlt, true, t4.Add(700*time.Millisecond))
	tr.OnModifier(PhysRightAlt, false, t4.Add(720*time.Millisecond))
	time.Sleep(15 * time.Millisecond)
	if rightOptHits.Load() != 0 {
		t.Fatalf("long hold with auto-repeat falsely triggered: %d", rightOptHits.Load())
	}
}

func TestTapTracker_SingleFnAndDoubleTapFnDisambiguation(t *testing.T) {
	tr := NewTapTracker()
	var timers []*manualTimer
	tr.SetClockConfig(350*time.Millisecond, 320*time.Millisecond, func(_ time.Duration, f func()) TimerHandle {
		mt := &manualTimer{fn: f}
		timers = append(timers, mt)
		return mt
	})

	var singleFnHits, doubleFnHits atomic.Int32
	pSingleFn, _ := Parse("Fn")
	pDoubleFn, _ := Parse("DoubleTap+Fn")

	// Case 1: Only Single Fn bound -> fires immediately on 1st release with zero timer delay!
	tr.UpsertBinding("global", pSingleFn, func() { singleFnHits.Add(1) })
	t0 := time.Unix(2000, 0)
	tr.OnModifier(PhysFn, true, t0)
	tr.OnModifier(PhysFn, false, t0.Add(50*time.Millisecond))
	waitCount(t, &singleFnHits, 1)
	if len(timers) != 0 {
		t.Fatalf("expected immediate firing without timer when DoubleTap+Fn is unbound, got %d timers", len(timers))
	}

	// Case 2: Both Fn and DoubleTap+Fn bound -> single tap waits for timer, double tap fires DoubleTap+Fn and cancels single Fn
	tr.UpsertBinding("phrases", pDoubleFn, func() { doubleFnHits.Add(1) })
	t1 := t0.Add(2 * time.Second)
	tr.OnModifier(PhysFn, true, t1)
	tr.OnModifier(PhysFn, false, t1.Add(50*time.Millisecond))
	if len(timers) != 1 {
		t.Fatalf("expected 1 disambiguation timer, got %d", len(timers))
	}
	// User completes 2nd Fn tap within window:
	tr.OnModifier(PhysFn, true, t1.Add(150*time.Millisecond))
	tr.OnModifier(PhysFn, false, t1.Add(200*time.Millisecond))
	waitCount(t, &doubleFnHits, 1)
	timers[0].Fire() // Firing cancelled timer should be a no-op
	time.Sleep(15 * time.Millisecond)
	if singleFnHits.Load() != 1 {
		t.Fatalf("expected singleFnHits to remain 1 when double-tapped, got %d", singleFnHits.Load())
	}

	// Single Fn tap when both are bound -> fires after timer expires
	t2 := t1.Add(2 * time.Second)
	tr.OnModifier(PhysFn, true, t2)
	tr.OnModifier(PhysFn, false, t2.Add(50*time.Millisecond))
	timers[len(timers)-1].Fire()
	waitCount(t, &singleFnHits, 2)
}
