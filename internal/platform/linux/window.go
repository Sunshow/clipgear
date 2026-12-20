//go:build linux

package linux

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

const autostartDesktopFileName = "com.sunshow.clipgear.desktop"

func (a *Adapter) IsWindowVisible(nativeWindowPtr uintptr) bool {
	vis, _ := checkNativeGTKWindowVisible(nativeWindowPtr)
	return vis
}

func (a *Adapter) PreconfigureFloatingPanel(nativeWindowPtr uintptr, title string, w, h int) {
	if nativeWindowPtr == 0 {
		return
	}
	configureNativeGTKFloatingWindow(nativeWindowPtr, title, w, h)
	a.focusMu.Lock()
	prev := a.panelSpecs[nativeWindowPtr]
	if title != "" {
		prev.Title = title
	}
	if w > 0 && h > 0 {
		prev.W = w
		prev.H = h
	}
	a.panelSpecs[nativeWindowPtr] = prev
	a.focusMu.Unlock()
}

func (a *Adapter) ConfigureFloatingPanel(nativeWindowPtr uintptr) error {
	var title string
	var w, h int
	a.focusMu.Lock()
	prev := a.panelSpecs[nativeWindowPtr]
	if a.nextPanelPos {
		prev.HasPos = true
		prev.X = a.nextPanelX
		prev.Y = a.nextPanelY
		prev.W = a.nextPanelW
		prev.H = a.nextPanelH
		a.nextPanelPos = false
	}
	prev.Seq++
	title = prev.Title
	w, h = prev.W, prev.H
	if nativeWindowPtr != 0 {
		a.panelSpecs[nativeWindowPtr] = prev
	}
	a.focusMu.Unlock()

	if nativeWindowPtr != 0 {
		configureNativeGTKFloatingWindow(nativeWindowPtr, title, w, h)
	}
	return nil
}

// ConfigureFloatingPanelNamed sets an explicit title and fixed size on frameless GTK4 windows and records
// target geometry so Hyprland can float, position, and focus the Wayland surface immediately upon Show().
func (a *Adapter) ConfigureFloatingPanelNamed(nativeWindowPtr uintptr, title string, x, y, w, h int) error {
	a.focusMu.Lock()
	a.nextPanelPos = false
	prev := a.panelSpecs[nativeWindowPtr]
	if title == "" {
		title = prev.Title
	}
	spec := floatingPanelSpec{
		Title:  title,
		HasPos: true,
		X:      x,
		Y:      y,
		W:      w,
		H:      h,
		Seq:    prev.Seq + 1,
	}
	if nativeWindowPtr != 0 {
		a.panelSpecs[nativeWindowPtr] = spec
	}
	a.focusMu.Unlock()

	if nativeWindowPtr != 0 {
		configureNativeGTKFloatingWindow(nativeWindowPtr, title, w, h)
	}
	return nil
}

// FocusFloatingPanel dispatches Hyprland float/pin/position/focus asynchronously off the GTK main thread
// so GTK's GLib main loop can immediately commit the Wayland xdg_toplevel surface without deadlocking.
func (a *Adapter) FocusFloatingPanel(nativeWindowPtr uintptr) {
	a.focusMu.Lock()
	spec := a.panelSpecs[nativeWindowPtr]
	if !spec.HasPos && a.nextPanelPos {
		spec.HasPos = true
		spec.X = a.nextPanelX
		spec.Y = a.nextPanelY
		spec.W = a.nextPanelW
		spec.H = a.nextPanelH
		a.nextPanelPos = false
	}
	spec.Seq++
	if nativeWindowPtr != 0 {
		a.panelSpecs[nativeWindowPtr] = spec
	}
	a.focusMu.Unlock()

	if a.hypr == nil || !a.hypr.Available() {
		return
	}

	go a.focusFloatingPanelAsync(nativeWindowPtr, spec)
}

func (a *Adapter) focusFloatingPanelAsync(nativeWindowPtr uintptr, spec floatingPanelSpec) {
	wantTitle := strings.TrimSpace(spec.Title)
	if wantTitle == "" {
		wantTitle = strings.TrimSpace(queryNativeGTKWindowTitle(nativeWindowPtr))
	}
	selfPID := os.Getpid()
	startedAt := time.Now()
	deadline := startedAt.Add(650 * time.Millisecond)

	var target *hyprWindow
	for {
		if nativeWindowPtr != 0 {
			a.focusMu.Lock()
			curSeq := a.panelSpecs[nativeWindowPtr].Seq
			a.focusMu.Unlock()
			if curSeq != spec.Seq {
				return
			}
			if time.Since(startedAt) > 120*time.Millisecond {
				if vis, supported := checkNativeGTKWindowVisible(nativeWindowPtr); supported && !vis {
					return
				}
			}
		}

		if clients, err := a.hypr.Clients(); err == nil {
			for i := range clients {
				c := &clients[i]
				if c.PID != selfPID || !c.Mapped || c.Hidden {
					continue
				}
				if c.Title == "ClipGear 偏好设置" {
					continue
				}
				if wantTitle != "" {
					// Strictly match the requested panel title so we never accidentally grab a sibling panel.
					if c.Title == wantTitle || c.InitialTitle == wantTitle {
						target = c
						break
					}
					continue
				}
				if spec.W > 0 && spec.H > 0 && absInt(c.Size[0]-spec.W) <= 8 && absInt(c.Size[1]-spec.H) <= 8 {
					target = c
					break
				}
				if target == nil {
					target = c
				}
			}
		}
		if target != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(8 * time.Millisecond)
	}

	if target == nil || target.Address == "" {
		return
	}

	addrSpec := "address:" + target.Address
	if !target.Floating {
		_ = a.hypr.Dispatch("setfloating " + addrSpec)
	}
	if !target.Pinned {
		_ = a.hypr.Dispatch("pin " + addrSpec)
	}
	if spec.HasPos {
		if spec.W > 0 && spec.H > 0 && (target.Size[0] != spec.W || target.Size[1] != spec.H) {
			_ = a.hypr.Dispatch(fmt.Sprintf("resizewindowpixel exact %d %d,%s", spec.W, spec.H, addrSpec))
		}
		_ = a.hypr.Dispatch(fmt.Sprintf("movewindowpixel exact %d %d,%s", spec.X, spec.Y, addrSpec))
	}
	_ = a.hypr.Dispatch("focuswindow " + addrSpec)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// QueryWindowPosition inspects live Hyprland client geometry so user-dragged Wayland
// floating panels report accurate global coordinates even when GTK4 lacks root coordinates.
func (a *Adapter) QueryWindowPosition(nativeWindowPtr uintptr) (int, int, bool) {
	if nativeWindowPtr == 0 || a.hypr == nil || !a.hypr.Available() {
		return 0, 0, false
	}
	wantTitle := queryNativeGTKWindowTitle(nativeWindowPtr)
	if wantTitle == "" {
		return 0, 0, false
	}
	selfPID := os.Getpid()
	clients, err := a.hypr.Clients()
	if err != nil {
		return 0, 0, false
	}
	for i := range clients {
		c := &clients[i]
		if c.PID != selfPID || !c.Mapped || c.Hidden {
			continue
		}
		if c.Title == wantTitle || c.InitialTitle == wantTitle {
			return c.At[0], c.At[1], true
		}
	}
	return 0, 0, false
}

func (a *Adapter) SetSettingsWindowOpen(nativeWindowPtr uintptr, open bool) error {
	a.focusMu.Lock()
	if nativeWindowPtr != 0 {
		a.settingsWindowPtr = nativeWindowPtr
	}
	a.settingsOpen = open
	if !open {
		a.pasteTargetIsSettings = false
	}
	a.focusMu.Unlock()

	if open && a.hypr != nil && a.hypr.Available() {
		selfPID := os.Getpid()
		if clients, err := a.hypr.Clients(); err == nil {
			for _, c := range clients {
				if c.PID == selfPID && c.Title == "ClipGear 偏好设置" && c.Address != "" {
					_ = a.hypr.Dispatch("focuswindow address:" + c.Address)
					break
				}
			}
		}
	}
	return nil
}

func (a *Adapter) CapturePreviousApp(_ string) error {
	selfPID := os.Getpid()

	if a.hypr != nil && a.hypr.Available() {
		win, err := a.hypr.ActiveWindow()
		if err != nil || win == nil {
			return nil
		}
		a.focusMu.Lock()
		defer a.focusMu.Unlock()
		if win.PID == selfPID {
			if a.settingsOpen && win.Title == "ClipGear 偏好设置" {
				a.pasteTargetIsSettings = true
			}
			return nil
		}
		a.pasteTargetIsSettings = false
		a.previousWindowAddr = strings.TrimSpace(win.Address)
		cls := strings.TrimSpace(win.Class)
		if cls == "" {
			cls = strings.TrimSpace(win.InitialClass)
		}
		a.previousWindowClass = cls
		a.previousWindowPID = win.PID
		return nil
	}

	if a.isX11Session() && a.hasCommand("xdotool") {
		rawWin, err := a.runCmd("xdotool", nil, "getactivewindow")
		if err != nil {
			return nil
		}
		winID := strings.TrimSpace(string(rawWin))
		if winID == "" {
			return nil
		}
		var pid int
		if rawPID, pErr := a.runCmd("xdotool", nil, "getwindowpid", winID); pErr == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(rawPID)))
		}
		var cls string
		if rawCls, cErr := a.runCmd("xdotool", nil, "getwindowclassname", winID); cErr == nil {
			cls = strings.TrimSpace(string(rawCls))
		}
		a.focusMu.Lock()
		defer a.focusMu.Unlock()
		if pid == selfPID {
			if a.settingsOpen {
				a.pasteTargetIsSettings = true
			}
			return nil
		}
		a.pasteTargetIsSettings = false
		a.previousX11WindowID = winID
		a.previousWindowClass = cls
		a.previousWindowPID = pid
	}
	return nil
}

func clampPopupToWorkArea(x, y, winW, winH, workX, workY, workW, workH int) (int, int) {
	const margin = 8
	minX := workX + margin
	maxX := workX + workW - winW - margin
	minY := workY + margin
	maxY := workY + workH - winH - margin

	if x > maxX {
		x = maxX
	}
	if x < minX {
		x = minX
	}
	if y > maxY {
		y = maxY
	}
	if y < minY {
		y = minY
	}
	return x, y
}

func (a *Adapter) queryActiveMonitorWorkAreaAndCursor() (workX, workY, workW, workH, curX, curY int, barEdge string) {
	barEdge = "top" // Omarchy Waybar/Quickshell defaults to top bar.

	if a.hypr != nil && a.hypr.Available() {
		mons, mErr := a.hypr.Monitors()
		pos, cErr := a.hypr.CursorPos()
		if cErr == nil {
			curX, curY = pos.X, pos.Y
		}
		if mErr == nil && len(mons) > 0 {
			selected := &mons[0]
			for i := range mons {
				m := &mons[i]
				lw, lh := m.LogicalSize()
				if cErr == nil && curX >= m.X && curX < m.X+lw && curY >= m.Y && curY < m.Y+lh {
					selected = m
					break
				}
				if m.Focused {
					selected = m
				}
			}
			workX, workY, workW, workH = selected.LogicalWorkArea()
			if cErr != nil {
				curX = workX + workW/2
				curY = workY + workH/2
			}
			// Detect bar edge from Hyprland reserved insets [left, top, right, bottom].
			l, t, r, b := selected.Reserved[0], selected.Reserved[1], selected.Reserved[2], selected.Reserved[3]
			switch {
			case b > t && b >= l && b >= r:
				barEdge = "bottom"
			case l > t && l > b && l >= r:
				barEdge = "left"
			case r > t && r > b && r > l:
				barEdge = "right"
			default:
				barEdge = "top"
			}
			return
		}
	}

	if a.isX11Session() && a.hasCommand("xdotool") {
		if rawLoc, err := a.runCmd("xdotool", nil, "getmouselocation", "--shell"); err == nil {
			for _, line := range strings.Split(string(rawLoc), "\n") {
				if strings.HasPrefix(line, "X=") {
					curX, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "X=")))
				} else if strings.HasPrefix(line, "Y=") {
					curY, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Y=")))
				}
			}
		}
	}

	return 0, 0, 1920, 1080, curX, curY, barEdge
}

func (a *Adapter) ComputePopupOrigin(pos platform.PopupPosition, winWidth, winHeight int) (int, int, error) {
	workX, workY, workW, workH, curX, curY, barEdge := a.queryActiveMonitorWorkAreaAndCursor()

	var x, y int
	switch pos {
	case platform.PositionCursor:
		x = curX + 12
		y = curY + 12
	case platform.PositionCenter:
		x = workX + (workW-winWidth)/2
		y = workY + int(float64(workH-winHeight)/2.4)
	default: // PositionTray
		switch barEdge {
		case "bottom":
			x = workX + workW - winWidth - 12
			y = workY + workH - winHeight - 12
		case "left":
			x = workX + 12
			y = workY + 12
		default: // top or right (Omarchy Waybar/Quickshell top-right tray)
			x = workX + workW - winWidth - 12
			y = workY + 12
		}
	}

	x, y = clampPopupToWorkArea(x, y, winWidth, winHeight, workX, workY, workW, workH)

	a.focusMu.Lock()
	a.nextPanelPos = true
	a.nextPanelX = x
	a.nextPanelY = y
	a.nextPanelW = winWidth
	a.nextPanelH = winHeight
	a.focusMu.Unlock()

	return x, y, nil
}

func (a *Adapter) ComputeTrayPopupOrigin(fromTrayClick bool, winWidth, winHeight int) (int, int, error) {
	if !fromTrayClick {
		return a.ComputePopupOrigin(platform.PositionTray, winWidth, winHeight)
	}
	workX, workY, workW, workH, curX, curY, barEdge := a.queryActiveMonitorWorkAreaAndCursor()

	var x, y int
	switch barEdge {
	case "bottom":
		x = curX - winWidth/2
		y = workY + workH - winHeight - 8
	case "left":
		x = workX + 8
		y = curY - winHeight/2
	case "right":
		x = workX + workW - winWidth - 8
		y = curY - winHeight/2
	default: // top bar
		x = curX - winWidth/2
		y = workY + 8
	}

	x, y = clampPopupToWorkArea(x, y, winWidth, winHeight, workX, workY, workW, workH)

	a.focusMu.Lock()
	a.nextPanelPos = true
	a.nextPanelX = x
	a.nextPanelY = y
	a.nextPanelW = winWidth
	a.nextPanelH = winHeight
	a.focusMu.Unlock()

	return x, y, nil
}

func (a *Adapter) IsAccessibilityTrusted(_ bool) bool {
	if a.hypr != nil && a.hypr.Available() {
		return true
	}
	if a.isWaylandSession() {
		return a.hasCommand("wtype") || a.hasCommand("ydotool")
	}
	if a.isX11Session() {
		return a.hasCommand("xdotool")
	}
	return false
}

func (a *Adapter) OpenAccessibilitySettings() error {
	return nil
}

func formatAutostartDesktopEntry(exePath string) string {
	quoted := exePath
	if strings.ContainsAny(exePath, " \t\"") {
		quoted = `"` + strings.ReplaceAll(exePath, `"`, `\"`) + `"`
	}
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Version=1.0
Name=ClipGear
GenericName=Clipboard Manager
Comment=Cross-platform Local-first Clipboard Manager
Exec=%s
Icon=%s
Terminal=false
Categories=Utility;
StartupNotify=false
StartupWMClass=%s
X-GNOME-Autostart-enabled=true
`, quoted, model.AppBundleID, model.AppBundleID)
}

func (a *Adapter) resolveAutostartDir() (string, error) {
	if a.autostartDir != "" {
		return a.autostartDir, nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "autostart"), nil
}

func (a *Adapter) SetLaunchAtLogin(enabled bool) error {
	dir, err := a.resolveAutostartDir()
	if err != nil {
		return fmt.Errorf("resolve XDG autostart directory: %w", err)
	}
	desktopPath := filepath.Join(dir, autostartDesktopFileName)

	if !enabled {
		if err := os.Remove(desktopPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	exe := strings.TrimSpace(a.resolveExecutablePath())
	if exe == "" {
		return errors.New("empty executable path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	content := formatAutostartDesktopEntry(exe)
	return os.WriteFile(desktopPath, []byte(content), 0o644)
}

// IsLinuxTerminalWindowClass detects Linux terminal emulators (such as Alacritty, Ghostty, Kitty,
// Foot, WezTerm, GNOME Terminal, Konsole, Ptyxis) where Ctrl+V sends literal ^V and clipboard paste uses Ctrl+Shift+V.
func IsLinuxTerminalWindowClass(windowClass string) bool {
	cls := strings.ToLower(strings.TrimSpace(windowClass))
	if cls == "" {
		return false
	}
	switch cls {
	case "alacritty",
		"kitty",
		"foot",
		"footclient",
		"ghostty",
		"com.mitchellh.ghostty",
		"wezterm",
		"org.wezfurlong.wezterm",
		"konsole",
		"org.kde.konsole",
		"gnome-terminal",
		"gnome-terminal-server",
		"org.gnome.terminal",
		"ptyxis",
		"org.gnome.ptyxis",
		"kgx",
		"org.gnome.console",
		"xterm",
		"uxterm",
		"urxvt",
		"rxvt",
		"st",
		"st-256color",
		"tilix",
		"com.gexperts.tilix",
		"terminator",
		"xfce4-terminal",
		"lxterminal",
		"mate-terminal",
		"qterminal",
		"sakura",
		"guake",
		"yakuake",
		"tilda",
		"rio",
		"warp",
		"dev.warp.warp",
		"tabby",
		"hyper",
		"cool-retro-term",
		"blackbox",
		"com.raggesilver.blackbox",
		"cosmic-term",
		"com.system76.cosmicterm":
		return true
	}
	return strings.HasSuffix(cls, "-terminal") || strings.HasSuffix(cls, ".terminal")
}

func (a *Adapter) RestoreFocusAndPaste(simulateCmdV bool) error {
	return a.RestoreFocusAndPasteWithOptions(simulateCmdV, false)
}

func (a *Adapter) RestoreFocusAndPasteWithOptions(simulatePaste bool, autoSubmit bool) error {
	a.focusMu.Lock()
	prevAddr := a.previousWindowAddr
	prevClass := a.previousWindowClass
	prevX11 := a.previousX11WindowID
	pasteToSettings := a.pasteTargetIsSettings && a.settingsOpen
	a.focusMu.Unlock()

	isTerm := !pasteToSettings && IsLinuxTerminalWindowClass(prevClass)

	// 1. Hyprland native focus & sendshortcut (zero root / uinput / external packages needed!)
	if a.hypr != nil && a.hypr.Available() {
		targetSpec := ""
		if pasteToSettings {
			selfPID := os.Getpid()
			if clients, err := a.hypr.Clients(); err == nil {
				for _, c := range clients {
					if c.PID == selfPID && c.Title == "ClipGear 偏好设置" && c.Address != "" {
						targetSpec = "address:" + c.Address
						break
					}
				}
			}
		} else if prevAddr != "" {
			targetSpec = "address:" + prevAddr
		}

		if targetSpec != "" {
			_ = a.hypr.Dispatch("focuswindow " + targetSpec)
		}
		if !simulatePaste {
			return nil
		}

		time.Sleep(35 * time.Millisecond)

		modSpec := "CTRL"
		if isTerm {
			modSpec = "CTRL_SHIFT"
		}
		pasteCmd := fmt.Sprintf("sendshortcut %s, V, %s", modSpec, targetSpec)
		if err := a.hypr.Dispatch(pasteCmd); err != nil {
			return err
		}
		if autoSubmit {
			time.Sleep(30 * time.Millisecond)
			if err := a.hypr.Dispatch(fmt.Sprintf("sendshortcut , Return, %s", targetSpec)); err != nil {
				return err
			}
		}
		return nil
	}

	// 2. Generic Wayland fallback via wtype / ydotool
	if a.isWaylandSession() {
		if !simulatePaste {
			return nil
		}
		time.Sleep(45 * time.Millisecond)
		if a.hasCommand("wtype") {
			var args []string
			if isTerm {
				args = []string{"-M", "ctrl", "-M", "shift", "-k", "v", "-m", "shift", "-m", "ctrl"}
			} else {
				args = []string{"-M", "ctrl", "-k", "v", "-m", "ctrl"}
			}
			if _, err := a.runCmd("wtype", nil, args...); err != nil {
				return err
			}
			if autoSubmit {
				time.Sleep(25 * time.Millisecond)
				_, err := a.runCmd("wtype", nil, "-k", "Return")
				return err
			}
			return nil
		}
		if a.hasCommand("ydotool") {
			// Linux input event keycodes: LEFTCTRL=29, LEFTSHIFT=42, V=47, ENTER=28
			var args []string
			if isTerm {
				args = []string{"key", "29:1", "42:1", "47:1", "47:0", "42:0", "29:0"}
			} else {
				args = []string{"key", "29:1", "47:1", "47:0", "29:0"}
			}
			if _, err := a.runCmd("ydotool", nil, args...); err != nil {
				return err
			}
			if autoSubmit {
				time.Sleep(25 * time.Millisecond)
				_, err := a.runCmd("ydotool", nil, "key", "28:1", "28:0")
				return err
			}
			return nil
		}
		return nil
	}

	// 3. X11 fallback via xdotool
	if a.isX11Session() && a.hasCommand("xdotool") {
		if !pasteToSettings && prevX11 != "" {
			_, _ = a.runCmd("xdotool", nil, "windowactivate", "--sync", prevX11)
		}
		if !simulatePaste {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
		combo := "ctrl+v"
		if isTerm {
			combo = "ctrl+shift+v"
		}
		if _, err := a.runCmd("xdotool", nil, "key", "--clearmodifiers", combo); err != nil {
			return err
		}
		if autoSubmit {
			time.Sleep(20 * time.Millisecond)
			_, err := a.runCmd("xdotool", nil, "key", "--clearmodifiers", "Return")
			return err
		}
	}

	return nil
}

// TryTypePhrase returns (false, nil) on Hyprland/Wayland so PastePhrase uses temporary
// clipboard write + sendshortcut paste + automatic original clipboard restoration (100% safe for CJK, emoji, and terminals).
// On X11 with xdotool, short single-line Unicode phrases can be typed directly without touching the clipboard.
func (a *Adapter) TryTypePhrase(text string, autoSubmit bool) (bool, error) {
	if !platform.CanTypePhraseAsUnicode(text, 120) {
		return false, nil
	}
	if a.isWaylandSession() {
		return false, nil
	}
	if a.isX11Session() && a.hasCommand("xdotool") {
		a.focusMu.Lock()
		prevX11 := a.previousX11WindowID
		pasteToSettings := a.pasteTargetIsSettings && a.settingsOpen
		a.focusMu.Unlock()

		if !pasteToSettings && prevX11 != "" {
			_, _ = a.runCmd("xdotool", nil, "windowactivate", "--sync", prevX11)
		}
		time.Sleep(25 * time.Millisecond)
		cmd := exec.Command("xdotool", "type", "--clearmodifiers", "--delay", "0", "--", text)
		if err := cmd.Run(); err != nil {
			return false, err
		}
		if autoSubmit {
			time.Sleep(15 * time.Millisecond)
			if _, err := a.runCmd("xdotool", nil, "key", "--clearmodifiers", "Return"); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	return false, nil
}
