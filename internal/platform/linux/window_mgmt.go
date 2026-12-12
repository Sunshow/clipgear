//go:build linux

package linux

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

const hyprSpecialMinimizeWorkspace = "special:clipgear_min"

var errLinuxNoActiveWindow = errors.New("未找到可调整的当前活动窗口")

func (a *Adapter) collectHyprDisplays() ([]platform.DisplayBounds, []hyprMonitor, error) {
	mons, err := a.hypr.Monitors()
	if err != nil || len(mons) == 0 {
		return nil, nil, errors.New("无法读取 Hyprland 显示器拓扑")
	}
	displays := make([]platform.DisplayBounds, 0, len(mons))
	for _, m := range mons {
		lw, lh := m.LogicalSize()
		wx, wy, ww, wh := m.LogicalWorkArea()
		displays = append(displays, platform.DisplayBounds{
			ID: m.ID,
			Frame: platform.Rect{
				X: m.X,
				Y: m.Y,
				W: lw,
				H: lh,
			},
			WorkArea: platform.Rect{
				X: wx,
				Y: wy,
				W: ww,
				H: wh,
			},
		})
	}
	return displays, mons, nil
}

func (a *Adapter) resolveTargetHyprWindow() (*hyprWindow, error) {
	selfPID := os.Getpid()
	if win, err := a.hypr.ActiveWindow(); err == nil && win != nil && win.Address != "" {
		if win.PID != selfPID || win.Title == "ClipGear 偏好设置" {
			return win, nil
		}
	}

	a.focusMu.Lock()
	prevAddr := a.previousWindowAddr
	a.focusMu.Unlock()

	if prevAddr != "" {
		if clients, err := a.hypr.Clients(); err == nil {
			for i := range clients {
				if clients[i].Address == prevAddr && clients[i].Mapped {
					return &clients[i], nil
				}
			}
		}
	}
	return nil, errLinuxNoActiveWindow
}

func (a *Adapter) toggleHyprMinimizeAll() (model.WindowActionResult, error) {
	a.winMgmtMu.Lock()
	defer a.winMgmtMu.Unlock()

	clients, err := a.hypr.Clients()
	if err != nil {
		return model.WindowActionResult{}, err
	}
	byAddr := make(map[string]hyprWindow, len(clients))
	for _, c := range clients {
		byAddr[c.Address] = c
	}

	// Check if our previously stashed batch still has windows living in special:clipgear_min -> restore them!
	var restorable []minimizedWinRecord
	for _, rec := range a.minimizedBatch {
		if cur, exists := byAddr[rec.Address]; exists && cur.Workspace.Name == hyprSpecialMinimizeWorkspace {
			restorable = append(restorable, rec)
		}
	}
	if len(restorable) > 0 {
		restored := 0
		for _, rec := range restorable {
			wsID := rec.WorkspaceID
			if wsID <= 0 {
				wsID = 1
			}
			if err := a.hypr.Dispatch(fmt.Sprintf("movetoworkspacesilent %d,address:%s", wsID, rec.Address)); err == nil {
				restored++
			}
		}
		if a.savedActiveWin != "" {
			_ = a.hypr.Dispatch("focuswindow address:" + a.savedActiveWin)
		}
		a.minimizedBatch = nil
		a.savedActiveWin = ""
		return model.WindowActionResult{
			Action:        model.WindowActionMinimizeAllToggle,
			RestoredCount: restored,
		}, nil
	}

	// Otherwise, stash all visible windows across active monitor workspaces into special:clipgear_min.
	mons, err := a.hypr.Monitors()
	if err != nil || len(mons) == 0 {
		return model.WindowActionResult{Action: model.WindowActionMinimizeAllToggle}, nil
	}
	activeWS := make(map[int]bool, len(mons))
	for _, m := range mons {
		if m.ActiveWorkspace.ID > 0 {
			activeWS[m.ActiveWorkspace.ID] = true
		}
	}

	selfPID := os.Getpid()
	var activeAddr string
	if act, aErr := a.hypr.ActiveWindow(); aErr == nil && act != nil && act.PID != selfPID {
		activeAddr = act.Address
	}

	var stashed []minimizedWinRecord
	for _, c := range clients {
		if !c.Mapped || c.Hidden || c.Pinned {
			continue
		}
		if c.PID == selfPID && c.Title != "ClipGear 偏好设置" {
			continue
		}
		if !activeWS[c.Workspace.ID] {
			continue
		}
		if err := a.hypr.Dispatch(fmt.Sprintf("movetoworkspacesilent %s,address:%s", hyprSpecialMinimizeWorkspace, c.Address)); err == nil {
			stashed = append(stashed, minimizedWinRecord{
				Address:     c.Address,
				WorkspaceID: c.Workspace.ID,
				WasFloating: c.Floating,
			})
		}
	}

	a.minimizedBatch = stashed
	a.savedActiveWin = activeAddr
	a.minimizedAt = time.Now()
	return model.WindowActionResult{
		Action:         model.WindowActionMinimizeAllToggle,
		MinimizedCount: len(stashed),
	}, nil
}

func isSupportedWindowAction(action model.WindowAction) bool {
	switch action {
	case model.WindowActionMinimizeAllToggle,
		model.WindowActionMaximize,
		model.WindowActionCenter,
		model.WindowActionPrevMonitor,
		model.WindowActionNextMonitor,
		model.WindowActionLeftHalf,
		model.WindowActionRightHalf,
		model.WindowActionTopHalf,
		model.WindowActionBottomHalf,
		model.WindowActionTopLeft,
		model.WindowActionTopRight,
		model.WindowActionBottomLeft,
		model.WindowActionBottomRight:
		return true
	default:
		return false
	}
}

func (a *Adapter) PerformWindowAction(action model.WindowAction, opts model.WindowActionOptions) (model.WindowActionResult, error) {
	if !isSupportedWindowAction(action) {
		return model.WindowActionResult{}, fmt.Errorf("不支持的窗口操作: %s", action)
	}

	// 1. Hyprland native window layout engine
	if a.hypr != nil && a.hypr.Available() {
		if action == model.WindowActionMinimizeAllToggle {
			return a.toggleHyprMinimizeAll()
		}

		displays, mons, err := a.collectHyprDisplays()
		if err != nil {
			return model.WindowActionResult{}, err
		}
		if (action == model.WindowActionPrevMonitor || action == model.WindowActionNextMonitor) && len(displays) <= 1 {
			return model.WindowActionResult{Action: action}, nil
		}

		win, err := a.resolveTargetHyprWindow()
		if err != nil {
			return model.WindowActionResult{}, err
		}
		addrSpec := "address:" + win.Address

		// Exit fullscreen first so floating geometry changes take effect cleanly.
		if win.IsFullscreen() {
			_ = a.hypr.Dispatch("fullscreen 0")
		}

		curRect := platform.Rect{
			X: win.At[0],
			Y: win.At[1],
			W: max(1, win.Size[0]),
			H: max(1, win.Size[1]),
		}
		targetRect, targetWork, ok := platform.ComputeWindowActionRect(displays, curRect, action, opts)
		if !ok {
			return model.WindowActionResult{Action: action}, nil
		}

		// If moving a tiled window across monitors on Hyprland, keep its native tiling behavior on the target monitor's active workspace!
		if !win.Floating && (action == model.WindowActionPrevMonitor || action == model.WindowActionNextMonitor) {
			dstDispIdx := platform.SelectDisplayForWindow(displays, targetRect)
			if dstDispIdx >= 0 && dstDispIdx < len(displays) {
				dstID := displays[dstDispIdx].ID
				for _, m := range mons {
					if m.ID == dstID && m.Name != "" {
						_ = a.hypr.Dispatch("focuswindow " + addrSpec)
						if err := a.hypr.Dispatch("movewindow mon:" + m.Name); err != nil {
							return model.WindowActionResult{}, err
						}
						return model.WindowActionResult{Action: action}, nil
					}
				}
			}
		}

		if !win.Floating {
			if err := a.hypr.Dispatch("setfloating " + addrSpec); err != nil {
				return model.WindowActionResult{}, err
			}
		}

		if err := a.hypr.Dispatch(fmt.Sprintf("resizewindowpixel exact %d %d,%s", targetRect.W, targetRect.H, addrSpec)); err != nil {
			return model.WindowActionResult{}, err
		}
		if err := a.hypr.Dispatch(fmt.Sprintf("movewindowpixel exact %d %d,%s", targetRect.X, targetRect.Y, addrSpec)); err != nil {
			return model.WindowActionResult{}, err
		}

		// Re-check actual constrained window size (e.g. min-size dialog or terminal grid) and align edge cleanly.
		if updatedClients, cErr := a.hypr.Clients(); cErr == nil {
			for _, c := range updatedClients {
				if c.Address == win.Address {
					adjX, adjY := platform.AdjustPositionForConstrainedSize(action, targetWork, targetRect, c.Size[0], c.Size[1])
					if adjX != targetRect.X || adjY != targetRect.Y {
						_ = a.hypr.Dispatch(fmt.Sprintf("movewindowpixel exact %d %d,%s", adjX, adjY, addrSpec))
					}
					break
				}
			}
		}

		_ = a.hypr.Dispatch("focuswindow " + addrSpec)
		return model.WindowActionResult{Action: action}, nil
	}

	// 2. X11 fallback via wmctrl / xdotool
	if a.isX11Session() && a.hasCommand("xdotool") {
		if action == model.WindowActionMinimizeAllToggle && a.hasCommand("wmctrl") {
			_, err := a.runCmd("wmctrl", nil, "-k", "on")
			return model.WindowActionResult{Action: action}, err
		}
		workX, workY, workW, workH, _, _, _ := a.queryActiveMonitorWorkAreaAndCursor()
		displays := []platform.DisplayBounds{{
			ID:       1,
			Frame:    platform.Rect{X: workX, Y: workY, W: workW, H: workH},
			WorkArea: platform.Rect{X: workX, Y: workY, W: workW, H: workH},
		}}
		rawWin, err := a.runCmd("xdotool", nil, "getactivewindow")
		if err != nil {
			return model.WindowActionResult{}, errLinuxNoActiveWindow
		}
		winID := strings.TrimSpace(string(rawWin))
		if winID == "" {
			return model.WindowActionResult{}, errLinuxNoActiveWindow
		}
		targetRect, _, ok := platform.ComputeWindowActionRect(
			displays,
			platform.Rect{X: workX, Y: workY, W: workW / 2, H: workH / 2},
			action,
			opts,
		)
		if !ok {
			return model.WindowActionResult{Action: action}, nil
		}
		if a.hasCommand("wmctrl") {
			_, _ = a.runCmd("wmctrl", nil, "-i", "-r", winID, "-b", "remove,maximized_vert,maximized_horz,fullscreen")
		}
		_, _ = a.runCmd("xdotool", nil, "windowsize", winID, strconv.Itoa(targetRect.W), strconv.Itoa(targetRect.H))
		_, err = a.runCmd("xdotool", nil, "windowmove", winID, strconv.Itoa(targetRect.X), strconv.Itoa(targetRect.Y))
		return model.WindowActionResult{Action: action}, err
	}

	return model.WindowActionResult{}, errors.New("当前 Linux 桌面会话未检测到可用的窗口管理接口（支持 Hyprland IPC 或 X11 xdotool/wmctrl）")
}
