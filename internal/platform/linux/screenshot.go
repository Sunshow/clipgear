//go:build linux

package linux

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func decodeBytesToNRGBA(raw []byte) (*image.NRGBA, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty screenshot image output")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		img, _, err = image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("decode screenshot image: %w", err)
		}
	}
	if nrgba, ok := img.(*image.NRGBA); ok && nrgba.Rect.Min.X == 0 && nrgba.Rect.Min.Y == 0 {
		return nrgba, nil
	}
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst, nil
}

func (a *Adapter) IsScreenCaptureTrusted() bool {
	if a.isWaylandSession() {
		return a.hasCommand("grim") || a.hasCommand("spectacle") || a.hasCommand("gnome-screenshot")
	}
	if a.isX11Session() {
		return a.hasCommand("maim") || a.hasCommand("import") || a.hasCommand("scrot") || a.hasCommand("ffmpeg")
	}
	return false
}

func (a *Adapter) RequestScreenCapturePermission() bool {
	return a.IsScreenCaptureTrusted()
}

func (a *Adapter) OpenScreenCaptureSettings() error {
	return nil
}

func parseHyprWindowID(addr string) uint64 {
	clean := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(addr)), "0x")
	if clean == "" {
		return 0
	}
	v, err := strconv.ParseUint(clean, 16, 64)
	if err != nil {
		return 0
	}
	return v
}

func (a *Adapter) selectActiveHyprMonitor() (*hyprMonitor, error) {
	if a.hypr == nil || !a.hypr.Available() {
		return nil, errors.New("hyprland IPC unavailable")
	}
	mons, err := a.hypr.Monitors()
	if err != nil || len(mons) == 0 {
		return nil, errors.New("no Hyprland monitors detected")
	}
	pos, posErr := a.hypr.CursorPos()
	selected := &mons[0]
	for i := range mons {
		m := &mons[i]
		lw, lh := m.LogicalSize()
		if posErr == nil && pos.X >= m.X && pos.X < m.X+lw && pos.Y >= m.Y && pos.Y < m.Y+lh {
			selected = m
			break
		}
		if m.Focused {
			selected = m
		}
	}
	return selected, nil
}

func (a *Adapter) enumerateHyprMonitorWindows(mon *hyprMonitor, physW, physH int) []model.ScreenshotWindowRect {
	if a.hypr == nil || mon == nil {
		return nil
	}
	clients, err := a.hypr.Clients()
	if err != nil || len(clients) == 0 {
		return nil
	}

	scale := mon.Scale
	if scale <= 0 {
		scale = 1.0
	}
	selfPID := os.Getpid()

	type candidate struct {
		win  hyprWindow
		rect model.ScreenshotWindowRect
	}
	var cands []candidate

	for _, c := range clients {
		if !c.Mapped || c.Hidden {
			continue
		}
		if !c.Pinned && c.Workspace.ID != mon.ActiveWorkspace.ID {
			continue
		}
		if c.PID == selfPID && c.Title != "ClipGear 偏好设置" {
			continue
		}
		if c.Size[0] < 32 || c.Size[1] < 24 {
			continue
		}

		// Convert monitor-relative logical coordinates to physical image pixel coordinates.
		relPhysX := int(math.Round(float64(c.At[0]-mon.X) * scale))
		relPhysY := int(math.Round(float64(c.At[1]-mon.Y) * scale))
		winPhysW := int(math.Round(float64(c.Size[0]) * scale))
		winPhysH := int(math.Round(float64(c.Size[1]) * scale))

		interL := max(0, relPhysX)
		interT := max(0, relPhysY)
		interR := min(physW, relPhysX+winPhysW)
		interB := min(physH, relPhysY+winPhysH)
		if interR-interL < 12 || interB-interT < 12 {
			continue
		}

		winID := parseHyprWindowID(c.Address)
		if winID == 0 {
			continue
		}
		appInfo := a.resolveAppInfo(c.Class, c.PID)
		cands = append(cands, candidate{
			win: c,
			rect: model.ScreenshotWindowRect{
				ID:      winID,
				AppName: appInfo.Name,
				Title:   strings.TrimSpace(c.Title),
				X:       relPhysX,
				Y:       relPhysY,
				W:       winPhysW,
				H:       winPhysH,
			},
		})
	}

	// Front-to-back ordering: pinned > floating > lower FocusHistoryID (most recently focused first).
	slices.SortStableFunc(cands, func(a, b candidate) int {
		if a.win.Pinned != b.win.Pinned {
			if a.win.Pinned {
				return -1
			}
			return 1
		}
		if a.win.Floating != b.win.Floating {
			if a.win.Floating {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.win.FocusHistoryID, b.win.FocusHistoryID)
	})

	out := make([]model.ScreenshotWindowRect, len(cands))
	for i, c := range cands {
		out[i] = c.rect
	}
	return out
}

func (a *Adapter) captureTempFileWithTool(buildArgs func(tmpPath string) (string, []string)) (*image.NRGBA, error) {
	tmpFile, err := os.CreateTemp("", "clipgear-shot-*.png")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	bin, args := buildArgs(tmpPath)
	if _, err := a.runCmd(bin, nil, args...); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, err
	}
	return decodeBytesToNRGBA(raw)
}

func (a *Adapter) CaptureActiveDisplay() (*platform.CapturedDisplay, error) {
	// 1. Hyprland + grim (Omarchy native path: zero temp files, HiDPI scale & window hover rects)
	if mon, err := a.selectActiveHyprMonitor(); err == nil && mon != nil && a.hasCommand("grim") {
		rawPNG, gErr := a.runCmd("grim", nil, "-o", mon.Name, "-t", "png", "-")
		if gErr != nil {
			return nil, fmt.Errorf("grim capture output %s failed: %w", mon.Name, gErr)
		}
		img, decErr := decodeBytesToNRGBA(rawPNG)
		if decErr != nil {
			return nil, decErr
		}
		scale := mon.Scale
		if scale <= 0 {
			scale = 1.0
		}
		logicalW, logicalH := mon.LogicalSize()
		if logicalW <= 0 {
			logicalW = max(1, int(math.Round(float64(img.Bounds().Dx())/scale)))
		}
		if logicalH <= 0 {
			logicalH = max(1, int(math.Round(float64(img.Bounds().Dy())/scale)))
		}
		physX := int(math.Round(float64(mon.X) * scale))
		physY := int(math.Round(float64(mon.Y) * scale))

		return &platform.CapturedDisplay{
			LogicalX:    mon.X,
			LogicalY:    mon.Y,
			LogicalW:    logicalW,
			LogicalH:    logicalH,
			PhysX:       physX,
			PhysY:       physY,
			ScaleFactor: scale,
			Image:       img,
			Windows:     a.enumerateHyprMonitorWindows(mon, img.Bounds().Dx(), img.Bounds().Dy()),
		}, nil
	}

	// 2. Generic wlroots Wayland + grim (full screen)
	if a.isWaylandSession() && a.hasCommand("grim") {
		rawPNG, err := a.runCmd("grim", nil, "-t", "png", "-")
		if err != nil {
			return nil, fmt.Errorf("grim capture failed: %w", err)
		}
		img, err := decodeBytesToNRGBA(rawPNG)
		if err != nil {
			return nil, err
		}
		return &platform.CapturedDisplay{
			LogicalX:    0,
			LogicalY:    0,
			LogicalW:    img.Bounds().Dx(),
			LogicalH:    img.Bounds().Dy(),
			ScaleFactor: 1.0,
			Image:       img,
		}, nil
	}

	// 3. KDE / GNOME / X11 fallbacks
	var img *image.NRGBA
	var err error
	switch {
	case a.isWaylandSession() && a.hasCommand("spectacle"):
		img, err = a.captureTempFileWithTool(func(p string) (string, []string) {
			return "spectacle", []string{"-b", "-n", "-f", "-o", p}
		})
	case a.isWaylandSession() && a.hasCommand("gnome-screenshot"):
		img, err = a.captureTempFileWithTool(func(p string) (string, []string) {
			return "gnome-screenshot", []string{"-f", p}
		})
	case a.isX11Session() && a.hasCommand("maim"):
		var raw []byte
		raw, err = a.runCmd("maim", nil, "--format=png")
		if err == nil {
			img, err = decodeBytesToNRGBA(raw)
		}
	case a.isX11Session() && a.hasCommand("import"):
		var raw []byte
		raw, err = a.runCmd("import", nil, "-window", "root", "png:-")
		if err == nil {
			img, err = decodeBytesToNRGBA(raw)
		}
	case a.isX11Session() && a.hasCommand("scrot"):
		img, err = a.captureTempFileWithTool(func(p string) (string, []string) {
			return "scrot", []string{"--overwrite", p}
		})
	default:
		return nil, errors.New("未检测到截图后端工具（Omarchy / Wayland 请安装 grim，X11 请安装 maim 或 scrot）")
	}
	if err != nil {
		return nil, err
	}
	return &platform.CapturedDisplay{
		LogicalX:    0,
		LogicalY:    0,
		LogicalW:    img.Bounds().Dx(),
		LogicalH:    img.Bounds().Dy(),
		ScaleFactor: 1.0,
		Image:       img,
	}, nil
}

func (a *Adapter) CaptureWindow(windowID uint64) (*platform.CapturedWindow, error) {
	if windowID == 0 {
		return nil, errors.New("invalid window ID")
	}
	if a.hypr != nil && a.hypr.Available() && a.hasCommand("grim") {
		clients, err := a.hypr.Clients()
		if err != nil {
			return nil, err
		}
		var target *hyprWindow
		for i := range clients {
			if parseHyprWindowID(clients[i].Address) == windowID {
				target = &clients[i]
				break
			}
		}
		if target == nil || target.Size[0] <= 0 || target.Size[1] <= 0 {
			return nil, errors.New("target window not found")
		}

		scale := 1.0
		if mons, mErr := a.hypr.Monitors(); mErr == nil {
			for _, m := range mons {
				if m.ID == target.Monitor && m.Scale > 0 {
					scale = m.Scale
					break
				}
			}
		}

		geom := fmt.Sprintf("%d,%d %dx%d", target.At[0], target.At[1], target.Size[0], target.Size[1])
		rawPNG, err := a.runCmd("grim", nil, "-g", geom, "-t", "png", "-")
		if err != nil {
			return nil, err
		}
		img, err := decodeBytesToNRGBA(rawPNG)
		if err != nil {
			return nil, err
		}
		return &platform.CapturedWindow{
			ID:          windowID,
			ScaleFactor: scale,
			Image:       img,
		}, nil
	}
	return nil, errors.New("standalone window capture unsupported without Hyprland + grim")
}

func (a *Adapter) ConfigureScreenshotWindow(nativeWindowPtr uintptr, display *platform.CapturedDisplay) error {
	if display == nil {
		return errors.New("nil display")
	}
	if nativeWindowPtr != 0 {
		configureNativeGTKFloatingWindow(nativeWindowPtr, "ClipGear Overlay")
	}
	if a.hypr != nil && a.hypr.Available() {
		a.focusMu.Lock()
		a.pendingPanelPos = true
		a.pendingPanelX = display.LogicalX
		a.pendingPanelY = display.LogicalY
		a.pendingPanelW = display.LogicalW
		a.pendingPanelH = display.LogicalH
		a.focusMu.Unlock()

		// Async dispatch right after Wails Show() maps the overlay surface on Wayland.
		go func() {
			a.FocusFloatingPanel(nativeWindowPtr)
		}()
		// Return error=false? Returning an error tells DesktopApp to ALSO call win.SetPosition/win.SetSize on Wails GTK window
		// so the GTK surface requests the exact LogicalW x LogicalH buffer size!
	}
	return errors.New("delegate GTK buffer size to Wails SetSize")
}
