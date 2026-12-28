package shortcut

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type TriggerKind int

const (
	TriggerCombo TriggerKind = iota
	TriggerDoubleTap
	TriggerSingleFn
)

type ModifierSide uint8

const (
	SideNone  ModifierSide = 0
	SideLeft  ModifierSide = 1 << 0
	SideRight ModifierSide = 1 << 1
	SideBoth  ModifierSide = SideLeft | SideRight
	SideAny   ModifierSide = 1 << 2
)

func (s ModifierSide) IsActive() bool {
	return s != SideNone
}

func (s ModifierSide) IsSided() bool {
	return s == SideLeft || s == SideRight || s == SideBoth
}

func sidesOverlap(a, b ModifierSide) bool {
	if a == SideNone || b == SideNone {
		return a == b
	}
	if a == SideAny || b == SideAny {
		return true
	}
	return a == b
}

func mergeModifierSide(cur, next ModifierSide) ModifierSide {
	if cur == SideAny || next == SideAny {
		return SideAny
	}
	return cur | next
}

// MatchesPhysicalSides checks whether the currently held left/right state of a modifier family
// satisfies the required ModifierSide specification.
func (s ModifierSide) MatchesPhysicalSides(leftHeld, rightHeld bool) bool {
	switch s {
	case SideNone:
		return !leftHeld && !rightHeld
	case SideAny:
		return leftHeld || rightHeld
	case SideLeft:
		return leftHeld && !rightHeld
	case SideRight:
		return !leftHeld && rightHeld
	case SideBoth:
		return leftHeld && rightHeld
	default:
		return false
	}
}

type ModifierFamily int

const (
	ModCtrl ModifierFamily = iota
	ModAlt
	ModShift
	ModSuper
	ModFn
)

type Parsed struct {
	Kind      TriggerKind
	Ctrl      ModifierSide
	Alt       ModifierSide
	Shift     ModifierSide
	Super     ModifierSide
	Key       string
	TapTarget ModifierFamily
	TapSide   ModifierSide
}

func (p Parsed) HasSidedModifiers() bool {
	switch p.Kind {
	case TriggerCombo:
		return p.Ctrl.IsSided() || p.Alt.IsSided() || p.Shift.IsSided() || p.Super.IsSided()
	case TriggerDoubleTap:
		return p.TapTarget != ModFn && p.TapSide.IsSided()
	default:
		return false
	}
}

func (p Parsed) IsSidedCombo() bool {
	return p.Kind == TriggerCombo && p.HasSidedModifiers()
}

// IsSpecial reports whether the shortcut requires the native platform hook/monitor
// (Fn, DoubleTap+*, or left/right-specific modifier combinations) rather than
// standard Wails Carbon RegisterEventHotKey / Win32 RegisterHotKey.
func (p Parsed) IsSpecial() bool {
	return p.Kind != TriggerCombo || p.HasSidedModifiers()
}

// ToGeneric relaxes any left/right modifier constraints to SideAny while preserving the trigger kind and key.
func (p Parsed) ToGeneric() Parsed {
	out := p
	switch out.Kind {
	case TriggerCombo:
		if out.Ctrl != SideNone {
			out.Ctrl = SideAny
		}
		if out.Alt != SideNone {
			out.Alt = SideAny
		}
		if out.Shift != SideNone {
			out.Shift = SideAny
		}
		if out.Super != SideNone {
			out.Super = SideAny
		}
	case TriggerDoubleTap:
		if out.TapTarget != ModFn {
			out.TapSide = SideAny
		}
	}
	return out
}

var functionKeyRe = regexp.MustCompile(`(?i)^F([1-9]|1\d|2[0-4])$`)

func IsFunctionKey(key string) bool {
	return functionKeyRe.MatchString(strings.TrimSpace(key))
}

var shiftedKeyFallback = map[string]string{
	"{": "[",
	"}": "]",
	"|": `\`,
	":": ";",
	`"`: "'",
	"<": ",",
	">": ".",
	"?": "/",
	"_": "-",
	"+": "=",
	"~": "`",
	"!": "1",
	"@": "2",
	"#": "3",
	"$": "4",
	"%": "5",
	"^": "6",
	"&": "7",
	"*": "8",
	"(": "9",
	")": "0",
}

func parseModifierToken(raw string) (ModifierFamily, ModifierSide, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ctrl", "control":
		return ModCtrl, SideAny, true
	case "leftctrl", "leftcontrol", "lctrl", "controlleft":
		return ModCtrl, SideLeft, true
	case "rightctrl", "rightcontrol", "rctrl", "controlright":
		return ModCtrl, SideRight, true

	case "alt", "option", "optionoralt":
		return ModAlt, SideAny, true
	case "leftalt", "leftoption", "lalt", "loption", "altleft":
		return ModAlt, SideLeft, true
	case "rightalt", "rightoption", "ralt", "roption", "altright":
		return ModAlt, SideRight, true

	case "shift":
		return ModShift, SideAny, true
	case "leftshift", "lshift", "shiftleft":
		return ModShift, SideLeft, true
	case "rightshift", "rshift", "shiftright":
		return ModShift, SideRight, true

	case "super", "cmd", "command", "cmdorctrl", "win", "meta":
		return ModSuper, SideAny, true
	case "leftsuper", "leftcmd", "leftcommand", "leftwin", "leftmeta", "lcmd", "lwin", "lsuper", "metaleft":
		return ModSuper, SideLeft, true
	case "rightsuper", "rightcmd", "rightcommand", "rightwin", "rightmeta", "rcmd", "rwin", "rsuper", "metaright":
		return ModSuper, SideRight, true

	case "fn", "globe":
		return ModFn, SideAny, true
	default:
		return 0, SideNone, false
	}
}

func NormalizeKeyToken(rawKey string) string {
	if rawKey == " " {
		return "Space"
	}
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "return", "enter":
		return "Enter"
	case "space":
		return "Space"
	case "tab":
		return "Tab"
	case "backspace":
		return "Backspace"
	case "delete", "del":
		return "Delete"
	case "escape", "esc":
		return "Escape"
	case "home":
		return "Home"
	case "end":
		return "End"
	case "up", "arrowup":
		return "ArrowUp"
	case "down", "arrowdown":
		return "ArrowDown"
	case "left", "arrowleft":
		return "ArrowLeft"
	case "right", "arrowright":
		return "ArrowRight"
	case "pageup", "page up":
		return "PageUp"
	case "pagedown", "page down":
		return "PageDown"
	}
	if mapped, ok := shiftedKeyFallback[trimmed]; ok {
		return mapped
	}
	if functionKeyRe.MatchString(trimmed) {
		return strings.ToUpper(trimmed)
	}
	if len(trimmed) == 1 {
		return strings.ToUpper(trimmed)
	}
	return trimmed
}

func isDisallowedMainKey(key string) bool {
	if key == "" {
		return true
	}
	if _, _, isMod := parseModifierToken(key); isMod {
		return true
	}
	switch strings.ToLower(key) {
	case "doubletap", "double_tap", "double-tap", "capslock", "dead", "unidentified":
		return true
	default:
		return false
	}
}

func Parse(raw string) (Parsed, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Parsed{}, false
	}

	lower := strings.ToLower(trimmed)
	if lower == "fn" || lower == "globe" {
		return Parsed{Kind: TriggerSingleFn}, true
	}

	endsWithPlusKey := strings.HasSuffix(trimmed, "++") || trimmed == "+"
	var tokens []string
	if endsWithPlusKey {
		modPart := ""
		if len(trimmed) >= 2 {
			modPart = trimmed[:len(trimmed)-2]
		}
		if modPart != "" {
			tokens = append(strings.Split(modPart, "+"), "=")
		} else {
			tokens = []string{"="}
		}
	} else {
		tokens = strings.Split(trimmed, "+")
	}

	if len(tokens) == 2 {
		firstLower := strings.ToLower(strings.TrimSpace(tokens[0]))
		if firstLower == "doubletap" || firstLower == "double_tap" || firstLower == "double-tap" {
			fam, side, ok := parseModifierToken(tokens[1])
			if !ok {
				return Parsed{}, false
			}
			if fam == ModFn {
				side = SideAny
			}
			return Parsed{
				Kind:      TriggerDoubleTap,
				TapTarget: fam,
				TapSide:   side,
			}, true
		}
	}

	var p Parsed
	p.Kind = TriggerCombo
	for i := 0; i < len(tokens)-1; i++ {
		fam, side, ok := parseModifierToken(tokens[i])
		if !ok || fam == ModFn {
			return Parsed{}, false
		}
		switch fam {
		case ModCtrl:
			p.Ctrl = mergeModifierSide(p.Ctrl, side)
		case ModAlt:
			p.Alt = mergeModifierSide(p.Alt, side)
		case ModShift:
			p.Shift = mergeModifierSide(p.Shift, side)
		case ModSuper:
			p.Super = mergeModifierSide(p.Super, side)
		}
	}

	key := NormalizeKeyToken(tokens[len(tokens)-1])
	if isDisallowedMainKey(key) {
		return Parsed{}, false
	}
	if !p.Ctrl.IsActive() && !p.Alt.IsActive() && !p.Shift.IsActive() && !p.Super.IsActive() {
		if !IsFunctionKey(key) {
			return Parsed{}, false
		}
	}
	p.Key = key
	return p, true
}

func appendCanonicalModifierTokens(parts []string, base string, side ModifierSide) []string {
	switch side {
	case SideAny:
		return append(parts, base)
	case SideLeft:
		return append(parts, "Left"+base)
	case SideRight:
		return append(parts, "Right"+base)
	case SideBoth:
		return append(parts, "Left"+base, "Right"+base)
	default:
		return parts
	}
}

func (p Parsed) Canonical() string {
	switch p.Kind {
	case TriggerSingleFn:
		return "Fn"
	case TriggerDoubleTap:
		switch p.TapTarget {
		case ModFn:
			return "DoubleTap+Fn"
		case ModCtrl:
			return "DoubleTap+" + canonicalSingleSideName("Ctrl", p.TapSide)
		case ModAlt:
			return "DoubleTap+" + canonicalSingleSideName("Alt", p.TapSide)
		case ModShift:
			return "DoubleTap+" + canonicalSingleSideName("Shift", p.TapSide)
		case ModSuper:
			return "DoubleTap+" + canonicalSingleSideName("Super", p.TapSide)
		default:
			return ""
		}
	case TriggerCombo:
		if p.Key == "" {
			return ""
		}
		parts := make([]string, 0, 6)
		parts = appendCanonicalModifierTokens(parts, "Ctrl", p.Ctrl)
		parts = appendCanonicalModifierTokens(parts, "Alt", p.Alt)
		parts = appendCanonicalModifierTokens(parts, "Shift", p.Shift)
		parts = appendCanonicalModifierTokens(parts, "Super", p.Super)
		parts = append(parts, p.Key)
		return strings.Join(parts, "+")
	default:
		return ""
	}
}

func canonicalSingleSideName(base string, side ModifierSide) string {
	switch side {
	case SideLeft:
		return "Left" + base
	case SideRight:
		return "Right" + base
	default:
		return base
	}
}

func Canonicalize(raw string) string {
	p, ok := Parse(raw)
	if !ok {
		return ""
	}
	return p.Canonical()
}

// Overlap reports whether two parsed shortcuts can be triggered by the same physical input
// (for example, LeftAlt+V overlaps with Alt+V, and DoubleTap+LeftSuper overlaps with DoubleTap+Super,
// whereas LeftAlt+V does NOT overlap with RightAlt+V and Fn does NOT overlap with DoubleTap+Fn).
func Overlap(a, b Parsed) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case TriggerSingleFn:
		return true
	case TriggerDoubleTap:
		if a.TapTarget != b.TapTarget {
			return false
		}
		if a.TapTarget == ModFn {
			return true
		}
		return sidesOverlap(a.TapSide, b.TapSide)
	case TriggerCombo:
		if !strings.EqualFold(a.Key, b.Key) {
			return false
		}
		return sidesOverlap(a.Ctrl, b.Ctrl) &&
			sidesOverlap(a.Alt, b.Alt) &&
			sidesOverlap(a.Shift, b.Shift) &&
			sidesOverlap(a.Super, b.Super)
	default:
		return false
	}
}

func RawOverlap(rawA, rawB string) bool {
	pa, okA := Parse(rawA)
	pb, okB := Parse(rawB)
	if !okA || !okB {
		return false
	}
	return Overlap(pa, pb)
}

func ValidateForOS(goos string, isPopupScoped bool, p Parsed) error {
	if isPopupScoped && p.Kind != TriggerCombo {
		return errors.New("弹窗内快捷键需使用组合键或功能键，不支持双击修饰键或 Fn 单独触发")
	}
	if p.Kind == TriggerSingleFn || (p.Kind == TriggerDoubleTap && p.TapTarget == ModFn) {
		if goos != "darwin" {
			return errors.New("Fn 键快捷触发仅支持 macOS")
		}
	}
	if goos == "linux" && !isPopupScoped && p.IsSpecial() {
		return errors.New("Linux 平台请使用标准组合键或通过 XDG GlobalShortcuts Portal 配置全局热键")
	}
	return nil
}

func FormatForOS(goos, raw string) string {
	p, ok := Parse(raw)
	if !ok {
		return ""
	}
	switch goos {
	case "darwin":
		return formatMac(p)
	case "linux":
		return formatDesktop(p, "Super")
	default:
		return formatDesktop(p, "Win")
	}
}

func formatMacSideSymbol(sym string, side ModifierSide) string {
	switch side {
	case SideAny:
		return sym
	case SideLeft:
		return "左" + sym
	case SideRight:
		return "右" + sym
	case SideBoth:
		return "左" + sym + "右" + sym
	default:
		return ""
	}
}

func formatMac(p Parsed) string {
	switch p.Kind {
	case TriggerSingleFn:
		return "Fn"
	case TriggerDoubleTap:
		switch p.TapTarget {
		case ModFn:
			return "双击 Fn"
		case ModCtrl:
			return "双击 " + formatMacSideSymbol("⌃", p.TapSide)
		case ModAlt:
			return "双击 " + formatMacSideSymbol("⌥", p.TapSide)
		case ModShift:
			return "双击 " + formatMacSideSymbol("⇧", p.TapSide)
		case ModSuper:
			return "双击 " + formatMacSideSymbol("⌘", p.TapSide)
		default:
			return ""
		}
	case TriggerCombo:
		var b strings.Builder
		b.WriteString(formatMacSideSymbol("⌃", p.Ctrl))
		b.WriteString(formatMacSideSymbol("⌥", p.Alt))
		b.WriteString(formatMacSideSymbol("⇧", p.Shift))
		b.WriteString(formatMacSideSymbol("⌘", p.Super))
		switch p.Key {
		case "Enter":
			b.WriteString("↩")
		case "Backspace":
			b.WriteString("⌫")
		case "Delete":
			b.WriteString("⌦")
		case "Tab":
			b.WriteString("⇥")
		case "Escape":
			b.WriteString("⎋")
		case "ArrowUp":
			b.WriteString("↑")
		case "ArrowDown":
			b.WriteString("↓")
		case "ArrowLeft":
			b.WriteString("←")
		case "ArrowRight":
			b.WriteString("→")
		case "Space":
			b.WriteString("Space")
		default:
			b.WriteString(p.Key)
		}
		return b.String()
	default:
		return ""
	}
}

func appendDesktopSideTokens(tokens []string, label string, side ModifierSide) []string {
	switch side {
	case SideAny:
		return append(tokens, label)
	case SideLeft:
		return append(tokens, "左"+label)
	case SideRight:
		return append(tokens, "右"+label)
	case SideBoth:
		return append(tokens, "左"+label, "右"+label)
	default:
		return tokens
	}
}

func formatDesktopSingleSide(label string, side ModifierSide) string {
	switch side {
	case SideLeft:
		return "左" + label
	case SideRight:
		return "右" + label
	default:
		return label
	}
}

func formatDesktop(p Parsed, superLabel string) string {
	switch p.Kind {
	case TriggerSingleFn:
		return "Fn"
	case TriggerDoubleTap:
		switch p.TapTarget {
		case ModFn:
			return "双击 Fn"
		case ModCtrl:
			return fmt.Sprintf("双击 %s", formatDesktopSingleSide("Ctrl", p.TapSide))
		case ModAlt:
			return fmt.Sprintf("双击 %s", formatDesktopSingleSide("Alt", p.TapSide))
		case ModShift:
			return fmt.Sprintf("双击 %s", formatDesktopSingleSide("Shift", p.TapSide))
		case ModSuper:
			return fmt.Sprintf("双击 %s", formatDesktopSingleSide(superLabel, p.TapSide))
		default:
			return ""
		}
	case TriggerCombo:
		tokens := make([]string, 0, 6)
		tokens = appendDesktopSideTokens(tokens, "Ctrl", p.Ctrl)
		tokens = appendDesktopSideTokens(tokens, "Alt", p.Alt)
		tokens = appendDesktopSideTokens(tokens, "Shift", p.Shift)
		tokens = appendDesktopSideTokens(tokens, superLabel, p.Super)
		switch p.Key {
		case "Enter":
			tokens = append(tokens, "Enter")
		case "Backspace":
			tokens = append(tokens, "Backspace")
		case "Delete":
			tokens = append(tokens, "Del")
		case "Tab":
			tokens = append(tokens, "Tab")
		case "Escape":
			tokens = append(tokens, "Esc")
		case "ArrowUp":
			tokens = append(tokens, "↑")
		case "ArrowDown":
			tokens = append(tokens, "↓")
		case "ArrowLeft":
			tokens = append(tokens, "←")
		case "ArrowRight":
			tokens = append(tokens, "→")
		case "Space":
			tokens = append(tokens, "Space")
		default:
			tokens = append(tokens, p.Key)
		}
		return strings.Join(tokens, "+")
	default:
		return ""
	}
}
