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
	"strconv"
	"strings"
	"sync/atomic"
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
	luaMode    atomic.Bool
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

func isHyprlandLuaDispatchError(msg string) bool {
	return strings.Contains(msg, "hl.dispatch(") ||
		strings.Contains(msg, "dispatch in lua is a shorthand")
}

func quoteLuaString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case 0:
			b.WriteString(`\000`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func normalizeHyprAddressSpec(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "address:") {
		return trimmed
	}
	return "address:" + trimmed
}

// dispatchDual executes legacyCmd first by default (compatible with Hyprland <= 0.56 .conf mode).
// On Hyprland 0.57+ in Lua config mode, IPC `dispatch <arg>` evaluates `return hl.dispatch(<arg>)`;
// upon seeing the Lua dispatch error once, hyprlandClient switches to Lua `hl.dsp.*` expressions.
func (c *hyprlandClient) dispatchDual(legacyCmd, luaExpr string) error {
	if c == nil {
		return errors.New("hyprland client is nil")
	}
	if c.luaMode.Load() {
		return c.Dispatch(luaExpr)
	}
	err := c.Dispatch(legacyCmd)
	if err != nil && isHyprlandLuaDispatchError(err.Error()) {
		c.luaMode.Store(true)
		return c.Dispatch(luaExpr)
	}
	return err
}

func (c *hyprlandClient) FocusWindow(addr string) error {
	spec := normalizeHyprAddressSpec(addr)
	if spec == "" {
		return nil
	}
	return c.dispatchDual(
		"focuswindow "+spec,
		fmt.Sprintf("hl.dsp.focus({ window = %s })", quoteLuaString(spec)),
	)
}

func (c *hyprlandClient) SetFloating(addr string, floating bool) error {
	spec := normalizeHyprAddressSpec(addr)
	if spec == "" {
		return nil
	}
	legacy := "setfloating " + spec
	action := "set"
	if !floating {
		legacy = "settiled " + spec
		action = "unset"
	}
	return c.dispatchDual(
		legacy,
		fmt.Sprintf("hl.dsp.window.float({ action = %s, window = %s })", quoteLuaString(action), quoteLuaString(spec)),
	)
}

func (c *hyprlandClient) SetPinned(addr string, pinned bool) error {
	spec := normalizeHyprAddressSpec(addr)
	if spec == "" {
		return nil
	}
	action := "set"
	if !pinned {
		action = "unset"
	}
	return c.dispatchDual(
		"pin "+spec,
		fmt.Sprintf("hl.dsp.window.pin({ action = %s, window = %s })", quoteLuaString(action), quoteLuaString(spec)),
	)
}

func (c *hyprlandClient) ResizeWindowExact(addr string, w, h int) error {
	spec := normalizeHyprAddressSpec(addr)
	if spec == "" {
		return nil
	}
	return c.dispatchDual(
		fmt.Sprintf("resizewindowpixel exact %d %d,%s", w, h, spec),
		fmt.Sprintf("hl.dsp.window.resize({ x = %d, y = %d, relative = false, window = %s })", w, h, quoteLuaString(spec)),
	)
}

func (c *hyprlandClient) MoveWindowExact(addr string, x, y int) error {
	spec := normalizeHyprAddressSpec(addr)
	if spec == "" {
		return nil
	}
	return c.dispatchDual(
		fmt.Sprintf("movewindowpixel exact %d %d,%s", x, y, spec),
		fmt.Sprintf("hl.dsp.window.move({ x = %d, y = %d, relative = false, window = %s })", x, y, quoteLuaString(spec)),
	)
}

func (c *hyprlandClient) ExitFullscreen(addr string) error {
	spec := normalizeHyprAddressSpec(addr)
	luaExpr := `hl.dsp.window.fullscreen({ action = "unset" })`
	if spec != "" {
		luaExpr = fmt.Sprintf(`hl.dsp.window.fullscreen({ action = "unset", window = %s })`, quoteLuaString(spec))
	}
	return c.dispatchDual("fullscreen 0", luaExpr)
}

func (c *hyprlandClient) MoveToWorkspaceSilent(addr, wsSpec string) error {
	spec := normalizeHyprAddressSpec(addr)
	ws := strings.TrimSpace(wsSpec)
	if spec == "" || ws == "" {
		return nil
	}
	var luaWS string
	if wsID, err := strconv.Atoi(ws); err == nil && wsID > 0 {
		luaWS = strconv.Itoa(wsID)
	} else {
		luaWS = quoteLuaString(ws)
	}
	return c.dispatchDual(
		fmt.Sprintf("movetoworkspacesilent %s,%s", ws, spec),
		fmt.Sprintf("hl.dsp.window.move({ workspace = %s, silent = true, window = %s })", luaWS, quoteLuaString(spec)),
	)
}

func (c *hyprlandClient) MoveWindowToMonitor(addr, monitorName string) error {
	spec := normalizeHyprAddressSpec(addr)
	mon := strings.TrimSpace(monitorName)
	if mon == "" {
		return nil
	}
	var luaExpr string
	if spec != "" {
		luaExpr = fmt.Sprintf("hl.dsp.window.move({ monitor = %s, window = %s })", quoteLuaString(mon), quoteLuaString(spec))
	} else {
		luaExpr = fmt.Sprintf("hl.dsp.window.move({ monitor = %s })", quoteLuaString(mon))
	}
	return c.dispatchDual("movewindow mon:"+mon, luaExpr)
}

func (c *hyprlandClient) SendShortcut(legacyMods, luaMods, key, addr string) error {
	spec := normalizeHyprAddressSpec(addr)
	legacy := fmt.Sprintf("sendshortcut %s, %s, %s", legacyMods, key, spec)
	var luaExpr string
	if spec != "" {
		luaExpr = fmt.Sprintf("hl.dsp.send_shortcut({ mods = %s, key = %s, window = %s })",
			quoteLuaString(legacyOrLuaMods(legacyMods, luaMods)),
			quoteLuaString(key),
			quoteLuaString(spec),
		)
	} else {
		luaExpr = fmt.Sprintf("hl.dsp.send_shortcut({ mods = %s, key = %s })",
			quoteLuaString(legacyOrLuaMods(legacyMods, luaMods)),
			quoteLuaString(key),
		)
	}
	return c.dispatchDual(legacy, luaExpr)
}

func legacyOrLuaMods(legacyMods, luaMods string) string {
	if luaMods != "" || legacyMods == "" {
		return luaMods
	}
	return legacyMods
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
