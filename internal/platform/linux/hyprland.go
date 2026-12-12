//go:build linux

package linux

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Hyprland modifier bitmasks (matching Hyprland eHyprlanModifier).
const (
	hyprModShift uint32 = 1 << 0 // 1
	hyprModCaps  uint32 = 1 << 1 // 2
	hyprModCtrl  uint32 = 1 << 2 // 4
	hyprModAlt   uint32 = 1 << 3 // 8
	hyprModSuper uint32 = 1 << 6 // 64
)

type hyprWorkspaceRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type hyprWindow struct {
	Address        string           `json:"address"`
	Mapped         bool             `json:"mapped"`
	Hidden         bool             `json:"hidden"`
	At             [2]int           `json:"at"`
	Size           [2]int           `json:"size"`
	Workspace      hyprWorkspaceRef `json:"workspace"`
	Floating       bool             `json:"floating"`
	Pseudo         bool             `json:"pseudo"`
	Monitor        int              `json:"monitor"`
	Class          string           `json:"class"`
	Title          string           `json:"title"`
	InitialClass   string           `json:"initialClass"`
	InitialTitle   string           `json:"initialTitle"`
	PID            int              `json:"pid"`
	XWayland       bool             `json:"xwayland"`
	Pinned         bool             `json:"pinned"`
	Fullscreen     any              `json:"fullscreen"`
	FocusHistoryID int              `json:"focusHistoryID"`
}

func (w hyprWindow) IsFullscreen() bool {
	switch v := w.Fullscreen.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	default:
		return false
	}
}

type hyprMonitor struct {
	ID              int              `json:"id"`
	Name            string           `json:"name"`
	Width           int              `json:"width"`
	Height          int              `json:"height"`
	Scale           float64          `json:"scale"`
	X               int              `json:"x"`
	Y               int              `json:"y"`
	ActiveWorkspace hyprWorkspaceRef `json:"activeWorkspace"`
	Reserved        [4]int           `json:"reserved"` // [left, top, right, bottom] in logical pixels
	Transform       int              `json:"transform"`
	Focused         bool             `json:"focused"`
}

func (m hyprMonitor) LogicalSize() (int, int) {
	scale := m.Scale
	if scale <= 0 {
		scale = 1.0
	}
	w, h := m.Width, m.Height
	// Hyprland transform 1, 3, 5, 7 rotate the output 90 or 270 degrees.
	if m.Transform%2 == 1 {
		w, h = h, w
	}
	return int(math.Round(float64(w) / scale)), int(math.Round(float64(h) / scale))
}

func (m hyprMonitor) LogicalWorkArea() (x, y, w, h int) {
	lw, lh := m.LogicalSize()
	left, top, right, bottom := m.Reserved[0], m.Reserved[1], m.Reserved[2], m.Reserved[3]
	x = m.X + left
	y = m.Y + top
	w = lw - left - right
	h = lh - top - bottom
	if w <= 0 {
		x = m.X
		w = lw
	}
	if h <= 0 {
		y = m.Y
		h = lh
	}
	return x, y, w, h
}

type hyprCursorPos struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type hyprBind struct {
	Modmask     uint32 `json:"modmask"`
	Submap      string `json:"submap"`
	Key         string `json:"key"`
	Keycode     int    `json:"keycode"`
	CatchAll    bool   `json:"catch_all"`
	Description string `json:"description"`
	Dispatcher  string `json:"dispatcher"`
	Arg         string `json:"arg"`
}

type hyprKeyboard struct {
	Name         string `json:"name"`
	Layout       string `json:"layout"`
	ActiveKeymap string `json:"active_keymap"`
	Main         bool   `json:"main"`
}

type hyprDevices struct {
	Keyboards []hyprKeyboard `json:"keyboards"`
}

type hyprlandClient struct {
	socketPath string
}

func resolveHyprlandSocketFromEnv() string {
	sig := strings.TrimSpace(os.Getenv("HYPRLAND_INSTANCE_SIGNATURE"))
	if sig == "" {
		return ""
	}
	var candidates []string
	if xdgRun := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdgRun != "" {
		candidates = append(candidates, filepath.Join(xdgRun, "hypr", sig, ".socket.sock"))
	}
	candidates = append(candidates, filepath.Join("/tmp", "hypr", sig, ".socket.sock"))
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && (st.Mode()&os.ModeSocket) != 0 {
			return p
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

func newHyprlandClientFromEnv() *hyprlandClient {
	return &hyprlandClient{socketPath: resolveHyprlandSocketFromEnv()}
}

func newHyprlandClientWithSocket(sockPath string) *hyprlandClient {
	return &hyprlandClient{socketPath: strings.TrimSpace(sockPath)}
}

func (c *hyprlandClient) Available() bool {
	if c == nil || c.socketPath == "" {
		return false
	}
	st, err := os.Stat(c.socketPath)
	return err == nil && (st.Mode()&os.ModeSocket) != 0
}

func (c *hyprlandClient) Request(cmd string) ([]byte, error) {
	if c == nil || c.socketPath == "" {
		return nil, errors.New("hyprland IPC socket not configured")
	}
	conn, err := net.DialTimeout("unix", c.socketPath, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))

	if _, err := io.WriteString(conn, cmd); err != nil {
		return nil, err
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	return io.ReadAll(io.LimitReader(conn, 8<<20))
}

func (c *hyprlandClient) Dispatch(args string) error {
	resp, err := c.Request("dispatch " + args)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(string(resp))
	if trimmed != "" && !strings.EqualFold(trimmed, "ok") {
		return fmt.Errorf("hyprland dispatch %q: %s", args, trimmed)
	}
	return nil
}

func (c *hyprlandClient) Keyword(args string) error {
	resp, err := c.Request("keyword " + args)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(string(resp))
	if trimmed != "" && !strings.EqualFold(trimmed, "ok") {
		return fmt.Errorf("hyprland keyword %q: %s", args, trimmed)
	}
	return nil
}

func (c *hyprlandClient) ActiveWindow() (*hyprWindow, error) {
	raw, err := c.Request("j/activewindow")
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var w hyprWindow
	if err := json.Unmarshal(trimmed, &w); err != nil {
		return nil, err
	}
	if w.Address == "" && w.PID == 0 && w.Class == "" {
		return nil, nil
	}
	return &w, nil
}

func (c *hyprlandClient) Clients() ([]hyprWindow, error) {
	raw, err := c.Request("j/clients")
	if err != nil {
		return nil, err
	}
	var wins []hyprWindow
	if err := json.Unmarshal(bytes.TrimSpace(raw), &wins); err != nil {
		return nil, err
	}
	return wins, nil
}

func (c *hyprlandClient) Monitors() ([]hyprMonitor, error) {
	raw, err := c.Request("j/monitors")
	if err != nil {
		return nil, err
	}
	var mons []hyprMonitor
	if err := json.Unmarshal(bytes.TrimSpace(raw), &mons); err != nil {
		return nil, err
	}
	return mons, nil
}

func (c *hyprlandClient) CursorPos() (hyprCursorPos, error) {
	raw, err := c.Request("j/cursorpos")
	if err != nil {
		return hyprCursorPos{}, err
	}
	var pos hyprCursorPos
	if err := json.Unmarshal(bytes.TrimSpace(raw), &pos); err != nil {
		return hyprCursorPos{}, err
	}
	return pos, nil
}

func (c *hyprlandClient) Binds() ([]hyprBind, error) {
	raw, err := c.Request("j/binds")
	if err != nil {
		return nil, err
	}
	var binds []hyprBind
	if err := json.Unmarshal(bytes.TrimSpace(raw), &binds); err != nil {
		return nil, err
	}
	return binds, nil
}

func (c *hyprlandClient) Devices() (*hyprDevices, error) {
	raw, err := c.Request("j/devices")
	if err != nil {
		return nil, err
	}
	var dev hyprDevices
	if err := json.Unmarshal(bytes.TrimSpace(raw), &dev); err != nil {
		return nil, err
	}
	return &dev, nil
}

type hyprBoundShortcut struct {
	RawShortcut string
	Mods        string
	ModMask     uint32
	Key         string
}

func canonicalToHyprlandBind(shortcut string) (mods string, modMask uint32, key string, err error) {
	trimmed := strings.TrimSpace(shortcut)
	if trimmed == "" {
		return "", 0, "", errors.New("empty shortcut")
	}
	parts := strings.Split(trimmed, "+")
	var modTokens []string
	for i := 0; i < len(parts)-1; i++ {
		switch strings.ToLower(strings.TrimSpace(parts[i])) {
		case "ctrl", "control", "cmdorctrl":
			if (modMask & hyprModCtrl) == 0 {
				modMask |= hyprModCtrl
				modTokens = append(modTokens, "CTRL")
			}
		case "alt", "option", "optionoralt":
			if (modMask & hyprModAlt) == 0 {
				modMask |= hyprModAlt
				modTokens = append(modTokens, "ALT")
			}
		case "shift":
			if (modMask & hyprModShift) == 0 {
				modMask |= hyprModShift
				modTokens = append(modTokens, "SHIFT")
			}
		case "super", "cmd", "command", "win", "logo":
			if (modMask & hyprModSuper) == 0 {
				modMask |= hyprModSuper
				modTokens = append(modTokens, "SUPER")
			}
		default:
			return "", 0, "", fmt.Errorf("unsupported modifier %q", parts[i])
		}
	}
	rawKey := strings.TrimSpace(parts[len(parts)-1])
	hyprKey := mapKeyToHyprlandXKB(rawKey)
	if hyprKey == "" {
		return "", 0, "", fmt.Errorf("unsupported shortcut key %q", rawKey)
	}
	return strings.Join(modTokens, " "), modMask, hyprKey, nil
}

func mapKeyToHyprlandXKB(rawKey string) string {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "enter", "return":
		return "Return"
	case "space":
		return "space"
	case "tab":
		return "Tab"
	case "backspace":
		return "BackSpace"
	case "delete", "del":
		return "Delete"
	case "escape", "esc":
		return "Escape"
	case "arrowup", "up":
		return "Up"
	case "arrowdown", "down":
		return "Down"
	case "arrowleft", "left":
		return "Left"
	case "arrowright", "right":
		return "Right"
	case "home":
		return "Home"
	case "end":
		return "End"
	case "pageup", "page up", "prior":
		return "Prior"
	case "pagedown", "page down", "next":
		return "Next"
	case "[", "bracketleft":
		return "bracketleft"
	case "]", "bracketright":
		return "bracketright"
	case `\`, "backslash":
		return "backslash"
	case ";", "semicolon":
		return "semicolon"
	case "'", "apostrophe":
		return "apostrophe"
	case ",", "comma":
		return "comma"
	case ".", "period":
		return "period"
	case "/", "slash":
		return "slash"
	case "-", "minus":
		return "minus"
	case "=", "equal":
		return "equal"
	case "`", "grave":
		return "grave"
	}
	if len(trimmed) == 1 {
		c := trimmed[0]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			return string(c)
		}
		if c >= 'A' && c <= 'Z' {
			return strings.ToLower(trimmed)
		}
	}
	if (trimmed[0] == 'F' || trimmed[0] == 'f') && len(trimmed) <= 3 {
		return strings.ToUpper(trimmed)
	}
	return trimmed
}

func quoteHyprExecExe(exe string) string {
	if !strings.ContainsAny(exe, " \t'\"\\") {
		return exe
	}
	return "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
}

func isClipGearHyprBindArg(arg string) bool {
	lower := strings.ToLower(strings.TrimSpace(arg))
	return strings.Contains(lower, "--ipc=") && strings.Contains(lower, "clipgear")
}

func (a *Adapter) HandlesGlobalShortcuts() bool {
	return a.hypr != nil && a.hypr.Available()
}

func (a *Adapter) RegisterGlobalShortcut(shortcut string, actionID string, callback func()) error {
	if !a.HandlesGlobalShortcuts() {
		return errors.New("hyprland IPC unavailable")
	}
	mods, modMask, key, err := canonicalToHyprlandBind(shortcut)
	if err != nil {
		return err
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return errors.New("empty shortcut actionID")
	}

	// Check existing Hyprland binds for external conflicts.
	if binds, bErr := a.hypr.Binds(); bErr == nil {
		normWantKey := strings.ToLower(mapKeyToHyprlandXKB(key))
		for _, b := range binds {
			if b.Submap != "" || b.Modmask != modMask {
				continue
			}
			if strings.ToLower(mapKeyToHyprlandXKB(b.Key)) != normWantKey {
				continue
			}
			if isClipGearHyprBindArg(b.Arg) {
				// Clean up stale ClipGear bind from an earlier session before re-registering.
				_ = a.hypr.Keyword(fmt.Sprintf("unbind %s, %s", mods, key))
				continue
			}
			desc := strings.TrimSpace(b.Description)
			if desc == "" {
				desc = strings.TrimSpace(b.Dispatcher + " " + b.Arg)
			}
			return fmt.Errorf("已被 Hyprland 绑定占用 (%s)", desc)
		}
	}

	exe := quoteHyprExecExe(a.resolveExecutablePath())
	bindSpec := fmt.Sprintf("bind %s, %s, exec, %s --ipc=%s", mods, key, exe, actionID)
	if err := a.hypr.Keyword(bindSpec); err != nil {
		return err
	}

	a.shortcutMu.Lock()
	if prev, hadPrev := a.hyprBoundActions[actionID]; hadPrev && (prev.Mods != mods || prev.Key != key) {
		_ = a.hypr.Keyword(fmt.Sprintf("unbind %s, %s", prev.Mods, prev.Key))
	}
	a.hyprBoundActions[actionID] = hyprBoundShortcut{
		RawShortcut: shortcut,
		Mods:        mods,
		ModMask:     modMask,
		Key:         key,
	}
	if callback != nil {
		a.ipcCallbacks[actionID] = callback
	}
	a.shortcutMu.Unlock()
	return nil
}

func (a *Adapter) UnregisterGlobalShortcut(shortcut string, actionID string) error {
	a.shortcutMu.Lock()
	actionID = strings.TrimSpace(actionID)
	bound, hasBound := a.hyprBoundActions[actionID]
	delete(a.hyprBoundActions, actionID)
	delete(a.ipcCallbacks, actionID)
	a.shortcutMu.Unlock()

	if !a.HandlesGlobalShortcuts() {
		return nil
	}
	if hasBound {
		return a.hypr.Keyword(fmt.Sprintf("unbind %s, %s", bound.Mods, bound.Key))
	}
	if strings.TrimSpace(shortcut) != "" {
		if mods, _, key, err := canonicalToHyprlandBind(shortcut); err == nil {
			return a.hypr.Keyword(fmt.Sprintf("unbind %s, %s", mods, key))
		}
	}
	return nil
}

func (a *Adapter) DispatchShortcutAction(actionID string) bool {
	a.shortcutMu.Lock()
	cb := a.ipcCallbacks[strings.TrimSpace(actionID)]
	a.shortcutMu.Unlock()
	if cb == nil {
		return false
	}
	go cb()
	return true
}

func (a *Adapter) unbindAllHyprlandShortcuts() {
	a.shortcutMu.Lock()
	snapshot := make([]hyprBoundShortcut, 0, len(a.hyprBoundActions))
	for _, b := range a.hyprBoundActions {
		snapshot = append(snapshot, b)
	}
	a.hyprBoundActions = make(map[string]hyprBoundShortcut)
	a.ipcCallbacks = make(map[string]func())
	a.shortcutMu.Unlock()

	if !a.HandlesGlobalShortcuts() {
		return
	}
	for _, b := range snapshot {
		_ = a.hypr.Keyword(fmt.Sprintf("unbind %s, %s", b.Mods, b.Key))
	}
}
