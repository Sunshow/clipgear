package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"clipgear/internal/blob"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/sync"
	"clipgear/internal/updater"
	"clipgear/pkg/model"
)

const (
	PopupWidth            = 420
	PopupHeight           = 760
	PhrasesPopupWidth     = 420
	PhrasesPopupHeight    = 500
	ScratchpadPopupWidth  = 460
	ScratchpadPopupHeight = 520
	SettingsWidth         = 640
	SettingsHeight        = 480
)

type DesktopApp struct {
	wailsApp      *application.App
	cfgMgr        config.Manager
	winInt        platform.WindowIntegration
	capturer      platform.ScreenCapturer
	screenshotMgr *ScreenshotManager
	keepAwakeMgr  *KeepAwakeManager
	winLayoutMgr  *WindowLayoutManager
	binding       *ClipGearBinding
	syncCtrl      sync.Controller
	updateCtrl    updater.Controller
	onShutdown    func()
	unsubCfg      func()
	quitWails            func()
	preShowPopupFn       func()
	initialStartupFn     func()
	emitFn               func(eventName string, payload any)
	setPopupPosFn        func(x, y int)
	getPopupPosFn        func() (int, int, bool)
	isPopupVisFn         func() bool
	setPhrasesPosFn      func(x, y int)
	getPhrasesPosFn      func() (int, int, bool)
	isPhrasesVisFn       func() bool
	setScratchpadPosFn   func(x, y int)
	getScratchpadPosFn   func() (int, int, bool)
	isScratchpadVisFn    func() bool
	getScreenWorkAreasFn func() []application.Rect

	tray              *application.SystemTray
	normalTrayIcon    []byte
	keepAwakeTrayIcon []byte
	popupWin          *application.WebviewWindow
	phrasesWin     *application.WebviewWindow
	scratchpadWin  *application.WebviewWindow
	settingsWin     *application.WebviewWindow
	screenshotWin   *application.WebviewWindow
	colorPickerWin  *application.WebviewWindow
	showItem        *application.MenuItem
	phrasesItem     *application.MenuItem
	scratchpadItem  *application.MenuItem
	screenshotItem  *application.MenuItem
	colorPickerItem    *application.MenuItem
	keepAwakeItem      *application.MenuItem
	winMgmtMenuItem    *application.MenuItem
	winMgmtActionItems map[model.WindowAction]*application.MenuItem
	pauseItem          *application.MenuItem
	updateItem     *application.MenuItem

	mu                          stdsync.Mutex
	shutdownOnce                stdsync.Once
	shuttingDown                atomic.Bool
	quitStarted                 atomic.Bool
	screenshotStarting           atomic.Bool
	colorPickerStarting          atomic.Bool
	shortcutConflict             string
	boundGlobalShortcut          string
	boundQuickPhraseShortcut     string
	boundScratchpadShortcut      string
	boundScreenshotShortcut      string
	boundColorPickerShortcut     string
	boundKeepAwakeShortcut       string
	boundWindowShortcuts         map[model.WindowAction]string
	pendingSettingsTab           string
	savedPopupInputSource        string
	settingsCentered             bool
	popupPosLoaded               bool
	popupCustomPos               bool
	popupPosX                    int
	popupPosY                    int
	popupPosDirty                bool
	popupPosSaveTimer            *time.Timer
	popupUserDragArmed           bool
	phrasesPosLoaded             bool
	phrasesCustomPos             bool
	phrasesPosX                  int
	phrasesPosY                  int
	phrasesPosDirty              bool
	phrasesPosSaveTimer          *time.Timer
	phrasesUserDragArmed         bool
	scratchpadPosLoaded          bool
	scratchpadCustomPos          bool
	scratchpadPosX               int
	scratchpadPosY               int
	scratchpadPosDirty           bool
	scratchpadPosSaveTimer       *time.Timer
	scratchpadUserDragArmed      bool
	contextMenuOpen              atomic.Bool
	popupShown                   atomic.Bool
	phrasesShown                 atomic.Bool
	popupPinned                  atomic.Bool
	popupMoving                  atomic.Bool
	phrasesMoving                atomic.Bool
	scratchpadPinned             atomic.Bool
	scratchpadMoving             atomic.Bool
	suppressBlurUntil            atomic.Int64
	suppressPhrasesBlurUntil     atomic.Int64
	suppressScratchpadBlurUntil  atomic.Int64
	suppressScreenshotBlurUntil  atomic.Int64
	suppressColorPickerBlurUntil atomic.Int64
	suppressShortcutsUntil      atomic.Int64
	lastBlurHideAt              atomic.Int64
}

var (
	_ WindowController     = (*DesktopApp)(nil)
	_ history.EventEmitter = (*DesktopApp)(nil)
)

func (d *DesktopApp) SetSyncController(ctrl sync.Controller) {
	d.mu.Lock()
	d.syncCtrl = ctrl
	binding := d.binding
	d.mu.Unlock()
	if binding != nil {
		binding.SetSyncController(ctrl)
	}
}

func (d *DesktopApp) SetPreShowPopupHook(fn func()) {
	d.mu.Lock()
	d.preShowPopupFn = fn
	d.mu.Unlock()
}

func (d *DesktopApp) SetInitialStartupAction(fn func()) {
	d.mu.Lock()
	d.initialStartupFn = fn
	d.mu.Unlock()
}

func formatUpdateMenuLabel(st model.UpdateStatus) string {
	switch st.State {
	case model.UpdateStateAvailable:
		if st.LatestVersion != "" {
			return fmt.Sprintf("发现新版本 v%s...", st.LatestVersion)
		}
		return "发现新版本..."
	case model.UpdateStateDownloading:
		return fmt.Sprintf("正在下载更新 (%d%%)...", st.ProgressPercent)
	case model.UpdateStateVerifying, model.UpdateStateInstalling:
		return "正在安装更新..."
	default:
		return "检查更新..."
	}
}

func (d *DesktopApp) SetUpdateController(ctrl updater.Controller) {
	d.mu.Lock()
	d.updateCtrl = ctrl
	binding := d.binding
	updItem := d.updateItem
	d.mu.Unlock()
	if binding != nil {
		binding.SetUpdateController(ctrl)
	}
	if updItem != nil && ctrl != nil {
		updItem.SetLabel(formatUpdateMenuLabel(ctrl.GetStatus()))
	}
}

func isRemoteSyncClipChange(payload any) bool {
	switch m := payload.(type) {
	case map[string]any:
		reason, _ := m["reason"].(string)
		return reason == "synced" || reason == "remote_thumb_ready" || reason == "remote_blob_ready"
	case map[string]string:
		reason := m["reason"]
		return reason == "synced" || reason == "remote_thumb_ready" || reason == "remote_blob_ready"
	default:
		return false
	}
}

func (d *DesktopApp) Emit(eventName string, payload any) {
	if d.shuttingDown.Load() {
		return
	}
	if eventName == "clip:changed" || eventName == "phrases:changed" || eventName == "scratchpad:changed" {
		d.mu.Lock()
		ctrl := d.syncCtrl
		d.mu.Unlock()
		if ctrl != nil && !isRemoteSyncClipChange(payload) {
			ctrl.NotifyLocalChange()
		}
	}
	if eventName == "update:status" {
		d.mu.Lock()
		updItem := d.updateItem
		d.mu.Unlock()
		if updItem != nil {
			switch st := payload.(type) {
			case model.UpdateStatus:
				updItem.SetLabel(formatUpdateMenuLabel(st))
			case *model.UpdateStatus:
				if st != nil {
					updItem.SetLabel(formatUpdateMenuLabel(*st))
				}
			}
		}
	}
	if d.emitFn != nil {
		d.emitFn(eventName, payload)
		return
	}
	if d.wailsApp == nil {
		return
	}
	d.wailsApp.Event.Emit(eventName, payload)
}

func (d *DesktopApp) runShutdown() {
	d.shuttingDown.Store(true)
	d.shutdownOnce.Do(func() {
		if d.keepAwakeMgr != nil {
			d.keepAwakeMgr.Shutdown()
		}
		d.finalizePopupDragAndFlush()
		d.finalizePhrasesDragAndFlush()
		d.finalizeScratchpadDragAndFlush()
		d.restorePopupInputSource()
		if d.unsubCfg != nil {
			d.unsubCfg()
		}
		if d.onShutdown != nil {
			d.onShutdown()
		}
	})
}

func normalizeWailsAcceleratorForOS(goos, sc string) string {
	trimmed := strings.TrimSpace(sc)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "+")
	for i := 0; i < len(parts)-1; i++ {
		mod := strings.TrimSpace(parts[i])
		if goos == "darwin" && strings.EqualFold(mod, "Super") {
			parts[i] = "CmdOrCtrl"
		} else {
			parts[i] = mod
		}
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	switch last {
	case "ArrowUp":
		parts[len(parts)-1] = "Up"
	case "ArrowDown":
		parts[len(parts)-1] = "Down"
	case "ArrowLeft":
		parts[len(parts)-1] = "Left"
	case "ArrowRight":
		parts[len(parts)-1] = "Right"
	case "PageUp":
		parts[len(parts)-1] = "Page Up"
	case "PageDown":
		parts[len(parts)-1] = "Page Down"
	default:
		parts[len(parts)-1] = last
	}
	return strings.Join(parts, "+")
}

func normalizeWailsAccelerator(sc string) string {
	return normalizeWailsAcceleratorForOS(runtime.GOOS, sc)
}

func formatShortcutDesktop(sc string, superLabel string) string {
	trimmed := strings.TrimSpace(sc)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "+")
	var hasCtrl, hasAlt, hasShift, hasSuper bool
	for i := 0; i < len(parts)-1; i++ {
		switch strings.ToLower(strings.TrimSpace(parts[i])) {
		case "ctrl", "control":
			hasCtrl = true
		case "alt", "option", "optionoralt":
			hasAlt = true
		case "shift":
			hasShift = true
		case "super", "cmd", "command", "cmdorctrl", "win":
			hasSuper = true
		}
	}
	var tokens []string
	if hasCtrl {
		tokens = append(tokens, "Ctrl")
	}
	if hasAlt {
		tokens = append(tokens, "Alt")
	}
	if hasShift {
		tokens = append(tokens, "Shift")
	}
	if hasSuper {
		tokens = append(tokens, superLabel)
	}
	key := strings.TrimSpace(parts[len(parts)-1])
	switch strings.ToLower(key) {
	case "enter", "return":
		tokens = append(tokens, "Enter")
	case "backspace":
		tokens = append(tokens, "Backspace")
	case "delete":
		tokens = append(tokens, "Del")
	case "tab":
		tokens = append(tokens, "Tab")
	case "escape", "esc":
		tokens = append(tokens, "Esc")
	case "arrowup", "up":
		tokens = append(tokens, "↑")
	case "arrowdown", "down":
		tokens = append(tokens, "↓")
	case "arrowleft", "left":
		tokens = append(tokens, "←")
	case "arrowright", "right":
		tokens = append(tokens, "→")
	case "space":
		tokens = append(tokens, "Space")
	default:
		if len(key) == 1 {
			tokens = append(tokens, strings.ToUpper(key))
		} else {
			tokens = append(tokens, key)
		}
	}
	return strings.Join(tokens, "+")
}

func formatShortcutWin(sc string) string {
	return formatShortcutDesktop(sc, "Win")
}

func formatShortcutForOS(goos, sc string) string {
	switch goos {
	case "darwin":
		return formatShortcutMac(sc)
	case "linux":
		return formatShortcutDesktop(sc, "Super")
	default:
		return formatShortcutWin(sc)
	}
}

func formatShortcutMac(sc string) string {
	trimmed := strings.TrimSpace(sc)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "+")
	var hasCtrl, hasAlt, hasShift, hasSuper bool
	for i := 0; i < len(parts)-1; i++ {
		switch strings.ToLower(strings.TrimSpace(parts[i])) {
		case "ctrl", "control":
			hasCtrl = true
		case "alt", "option", "optionoralt":
			hasAlt = true
		case "shift":
			hasShift = true
		case "super", "cmd", "command", "cmdorctrl":
			hasSuper = true
		}
	}
	var b strings.Builder
	if hasCtrl {
		b.WriteString("⌃")
	}
	if hasAlt {
		b.WriteString("⌥")
	}
	if hasShift {
		b.WriteString("⇧")
	}
	if hasSuper {
		b.WriteString("⌘")
	}
	key := strings.TrimSpace(parts[len(parts)-1])
	switch strings.ToLower(key) {
	case "enter", "return":
		b.WriteString("↩")
	case "backspace":
		b.WriteString("⌫")
	case "delete":
		b.WriteString("⌦")
	case "tab":
		b.WriteString("⇥")
	case "escape", "esc":
		b.WriteString("⎋")
	case "arrowup", "up":
		b.WriteString("↑")
	case "arrowdown", "down":
		b.WriteString("↓")
	case "arrowleft", "left":
		b.WriteString("←")
	case "arrowright", "right":
		b.WriteString("→")
	case "space":
		b.WriteString("Space")
	default:
		if len(key) == 1 {
			b.WriteString(strings.ToUpper(key))
		} else {
			b.WriteString(key)
		}
	}
	return b.String()
}

func makeFallbackTrayIconPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 36, 36))
	for y := 6; y < 30; y++ {
		for x := 8; x < 28; x++ {
			onBorder := x < 11 || x >= 25 || y < 9 || y >= 27
			onLines := (y == 15 || y == 21) && x >= 13 && x <= 23
			if onBorder || onLines {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 235})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func sdRoundedBoxTray(px, py, cx, cy, halfW, halfH, radius float64) float64 {
	dx := math.Abs(px-cx) - halfW + radius
	dy := math.Abs(py-cy) - halfH + radius
	outside := math.Hypot(math.Max(dx, 0), math.Max(dy, 0))
	inside := math.Min(math.Max(dx, dy), 0)
	return outside + inside - radius
}

func smoothStepTray(edge0, edge1, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-edge0)/(edge1-edge0)))
	return t * t * (3 - 2*t)
}

func sdSegmentTray(px, py, ax, ay, bx, by float64) float64 {
	pax, pay := px-ax, py-ay
	bax, bay := bx-ax, by-ay
	denom := bax*bax + bay*bay
	h := 0.0
	if denom > 0 {
		h = math.Max(0, math.Min(1, (pax*bax+pay*bay)/denom))
	}
	return math.Hypot(pax-bax*h, pay-bay*h)
}

func sdCircleTray(px, py, cx, cy, r float64) float64 {
	return math.Hypot(px-cx, py-cy) - r
}

func makeKeepAwakeMacTrayIconPNG() []byte {
	const size = 64
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	const aa = 0.75
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5

			// 实心高亮剪贴板主体 + 内部双横线镂空（与默认空心线框形成显著轮廓差异）
			board := sdRoundedBoxTray(px, py, 0.44*s, 0.47*s, 0.255*s, 0.31*s, 0.065*s)
			line1 := sdRoundedBoxTray(px, py, 0.44*s, 0.36*s, 0.14*s, 0.032*s, 0.032*s)
			line2 := sdRoundedBoxTray(px, py, 0.39*s, 0.49*s, 0.09*s, 0.032*s, 0.032*s)
			solidBoard := math.Max(board, -math.Min(line1, line2))

			// 右下角镂空隔离间隙 + 冒热气咖啡杯防休眠角标
			haloCup := sdRoundedBoxTray(px, py, 0.71*s, 0.71*s, 0.21*s, 0.215*s, 0.11*s)
			boardMasked := math.Max(solidBoard, -haloCup)

			cupLower := sdRoundedBoxTray(px, py, 0.685*s, 0.755*s, 0.13*s, 0.105*s, 0.055*s)
			cupUpper := sdRoundedBoxTray(px, py, 0.685*s, 0.695*s, 0.13*s, 0.045*s, 0.016*s)
			cup := math.Min(cupLower, cupUpper)

			hOuter := sdCircleTray(px, py, 0.815*s, 0.75*s, 0.07*s)
			hInner := sdCircleTray(px, py, 0.815*s, 0.75*s, 0.033*s)
			handle := math.Max(math.Max(hOuter, -hInner), -(px - 0.795*s))

			st1 := sdSegmentTray(px, py, 0.635*s, 0.56*s, 0.635*s, 0.608*s) - 0.025*s
			st2 := sdSegmentTray(px, py, 0.735*s, 0.56*s, 0.735*s, 0.608*s) - 0.025*s
			cupAll := math.Min(math.Min(cup, handle), math.Min(st1, st2))

			d := math.Min(boardMasked, cupAll)
			cov := 1.0 - smoothStepTray(-aa, aa, d)
			if cov > 0 {
				img.SetNRGBA(x, y, color.NRGBA{
					R: 245,
					G: 158,
					B: 11,
					A: uint8(math.Round(cov * 255)),
				})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func makeWindowsTrayIconPNG() []byte {
	const size = 64
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5

			bgDist := sdRoundedBoxTray(px, py, 0.5*s, 0.5*s, 0.45*s, 0.45*s, 0.2*s)
			if bgDist > 1.0 {
				continue
			}
			bgAlpha := math.Max(0, math.Min(1, 0.5-bgDist/2.0))
			col := color.NRGBA{R: 30, G: 104, B: 230, A: uint8(math.Round(bgAlpha * 255))}

			boardDist := sdRoundedBoxTray(px, py, 0.5*s, 0.54*s, 0.25*s, 0.28*s, 0.055*s)
			if boardDist < 0.5 {
				col = color.NRGBA{R: 250, G: 252, B: 255, A: uint8(math.Round(bgAlpha * 255))}
				// Three horizontal lines inside clipboard card
				for idx, ly := range []float64{0.44 * s, 0.55 * s, 0.66 * s} {
					hw := 0.16 * s
					cx := 0.5 * s
					if idx == 2 {
						hw = 0.11 * s
						cx = 0.45 * s
					}
					if sdRoundedBoxTray(px, py, cx, ly, hw, 0.028*s, 0.028*s) < 0 {
						if idx == 0 {
							col = color.NRGBA{R: 37, G: 99, B: 235, A: 255}
						} else {
							col = color.NRGBA{R: 148, G: 163, B: 184, A: 255}
						}
					}
				}
			}
			claspDist := sdRoundedBoxTray(px, py, 0.5*s, 0.25*s, 0.11*s, 0.045*s, 0.022*s)
			if claspDist < 0.5 {
				col = color.NRGBA{R: 255, G: 255, B: 255, A: uint8(math.Round(bgAlpha * 255))}
			}
			img.SetNRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func makeKeepAwakeWindowsTrayIconPNG() []byte {
	const size = 64
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5

			bgDist := sdRoundedBoxTray(px, py, 0.5*s, 0.5*s, 0.45*s, 0.45*s, 0.2*s)
			if bgDist > 1.0 {
				continue
			}
			bgAlpha := math.Max(0, math.Min(1, 0.5-bgDist/2.0))
			col := color.NRGBA{R: 226, G: 120, B: 8, A: uint8(math.Round(bgAlpha * 255))}

			boardDist := sdRoundedBoxTray(px, py, 0.46*s, 0.53*s, 0.23*s, 0.27*s, 0.055*s)
			if boardDist < 0.5 {
				col = color.NRGBA{R: 255, G: 251, B: 245, A: uint8(math.Round(bgAlpha * 255))}
				for idx, ly := range []float64{0.43 * s, 0.54 * s} {
					hw := 0.14 * s
					cx := 0.46 * s
					if idx == 1 {
						hw = 0.095 * s
						cx = 0.415 * s
					}
					if sdRoundedBoxTray(px, py, cx, ly, hw, 0.028*s, 0.028*s) < 0 {
						col = color.NRGBA{R: 217, G: 119, B: 6, A: 255}
					}
				}
			}
			claspDist := sdRoundedBoxTray(px, py, 0.46*s, 0.25*s, 0.105*s, 0.045*s, 0.022*s)
			if claspDist < 0.5 {
				col = color.NRGBA{R: 255, G: 255, B: 255, A: uint8(math.Round(bgAlpha * 255))}
			}

			bx, by, br := 0.73*s, 0.73*s, 0.215*s
			if sdCircleTray(px, py, bx, by, br) < 0.5 {
				col = color.NRGBA{R: 146, G: 64, B: 14, A: 255}
				cupLower := sdRoundedBoxTray(px, py, 0.71*s, 0.78*s, 0.085*s, 0.068*s, 0.036*s)
				cupUpper := sdRoundedBoxTray(px, py, 0.71*s, 0.742*s, 0.085*s, 0.03*s, 0.01*s)
				cup := math.Min(cupLower, cupUpper)
				hOuter := sdCircleTray(px, py, 0.798*s, 0.775*s, 0.046*s)
				hInner := sdCircleTray(px, py, 0.798*s, 0.775*s, 0.022*s)
				handle := math.Max(math.Max(hOuter, -hInner), -(px - 0.782*s))
				st1 := sdSegmentTray(px, py, 0.675*s, 0.605*s, 0.675*s, 0.645*s) - 0.017*s
				st2 := sdSegmentTray(px, py, 0.745*s, 0.605*s, 0.745*s, 0.645*s) - 0.017*s
				if math.Min(math.Min(cup, handle), math.Min(st1, st2)) < 0.25 {
					col = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
				}
			}

			img.SetNRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func formatKeepAwakeTrayTooltip(st model.KeepAwakeStatus) string {
	if !st.Active {
		return "ClipGear"
	}
	if st.Mode == model.KeepAwakeModeSystem {
		return "ClipGear - 正在阻止系统休眠"
	}
	return "ClipGear - 正在阻止休眠与息屏"
}

func formatShowMenuLabelForOS(goos, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return "显示 ClipGear"
	}
	return fmt.Sprintf("显示 ClipGear (%s)", formatted)
}

func formatShowMenuLabel(sc string) string {
	return formatShowMenuLabelForOS(runtime.GOOS, sc)
}

func formatPhrasesMenuLabelForOS(goos, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return "快捷短语"
	}
	return fmt.Sprintf("快捷短语 (%s)", formatted)
}

func formatPhrasesMenuLabel(sc string) string {
	return formatPhrasesMenuLabelForOS(runtime.GOOS, sc)
}

func formatScratchpadMenuLabelForOS(goos, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return "随手记"
	}
	return fmt.Sprintf("随手记 (%s)", formatted)
}

func formatScratchpadMenuLabel(sc string) string {
	return formatScratchpadMenuLabelForOS(runtime.GOOS, sc)
}

func formatScreenshotMenuLabelForOS(goos, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return "截图"
	}
	return fmt.Sprintf("截图 (%s)", formatted)
}

func formatScreenshotMenuLabel(sc string) string {
	return formatScreenshotMenuLabelForOS(runtime.GOOS, sc)
}

func formatColorPickerMenuLabelForOS(goos, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return "屏幕取色"
	}
	return fmt.Sprintf("屏幕取色 (%s)", formatted)
}

func formatColorPickerMenuLabel(sc string) string {
	return formatColorPickerMenuLabelForOS(runtime.GOOS, sc)
}

func formatKeepAwakeMenuLabelForOS(goos, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return "阻止休眠"
	}
	return fmt.Sprintf("阻止休眠 (%s)", formatted)
}

func formatKeepAwakeMenuLabel(sc string) string {
	return formatKeepAwakeMenuLabelForOS(runtime.GOOS, sc)
}

func NewDesktopApp(
	frontendFS fs.FS,
	trayIcon []byte,
	dataDir string,
	cfgMgr config.Manager,
	blobs blob.Manager,
	winInt platform.WindowIntegration,
	onShutdown func(),
	buildService func(emitter history.EventEmitter) history.Service,
) *DesktopApp {
	capturer, _ := winInt.(platform.ScreenCapturer)
	d := &DesktopApp{
		cfgMgr:               cfgMgr,
		winInt:               winInt,
		capturer:             capturer,
		onShutdown:           onShutdown,
		winMgmtActionItems:   make(map[model.WindowAction]*application.MenuItem, len(windowShortcutSpecs)),
		boundWindowShortcuts: make(map[model.WindowAction]string, len(windowShortcutSpecs)),
	}
	svc := buildService(d)
	binding := NewClipGearBinding(dataDir, cfgMgr, svc, winInt, d, d)
	d.binding = binding
	d.screenshotMgr = binding.screenshotMgr
	d.keepAwakeMgr = binding.keepAwakeMgr
	d.winLayoutMgr = binding.winLayoutMgr
	if d.keepAwakeMgr != nil {
		d.keepAwakeMgr.SetOnChange(func(st model.KeepAwakeStatus) {
			d.applyKeepAwakeStatusToTray(st)
		})
	}

	baseFileServer := application.AssetFileServerFS(frontendFS)

	winOpts := application.WindowsOptions{
		DisableQuitOnLastWindowClosed: true,
	}
	if runtime.GOOS == "windows" && strings.TrimSpace(dataDir) != "" {
		wvDir := filepath.Join(dataDir, "webview2")
		if err := os.MkdirAll(wvDir, 0o755); err == nil {
			winOpts.WebviewUserDataPath = wvDir
		}
	}

	d.wailsApp = application.New(application.Options{
		Name:        "ClipGear",
		Description: "Cross-platform Local-first Clipboard Manager",
		Services: []application.Service{
			application.NewService(binding),
		},
		Assets: application.AssetOptions{
			Handler: baseFileServer,
			Middleware: func(next http.Handler) http.Handler {
				return NewLocalAssetMiddlewareWithScreenshot(blobs, d.screenshotMgr, next)
			},
		},
		KeyBindings: map[string]func(window application.Window){
			"CmdOrCtrl+Q": func(_ application.Window) {
				d.Quit()
			},
		},
		OnShutdown: func() {
			d.runShutdown()
		},
		Mac: application.MacOptions{
			ActivationPolicy: application.ActivationPolicyAccessory,
		},
		Windows: winOpts,
		Linux: application.LinuxOptions{
			DisableQuitOnLastWindowClosed: true,
			ApplicationID:                 model.AppBundleID,
			ProgramName:                   model.AppBundleID,
		},
	})
	d.quitWails = func() {
		if d.wailsApp != nil {
			d.wailsApp.Quit()
		}
	}

	d.setupWindows()
	d.setupTray(trayIcon)
	d.setupConfigSync()
	d.setupInitialShortcut()
	return d
}

func (d *DesktopApp) setupWindows() {
	d.popupWin = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "popup",
		Title:            "ClipGear",
		Width:            PopupWidth,
		Height:           PopupHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		URL:              "/?view=popup",
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			Backdrop:     application.MacBackdropTransparent,
			CornerRadius: 16,
			WindowLevel:  application.MacWindowLevelPopUpMenu,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorTransient,
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
			DisableMenu:                       true,
		},
		Linux: application.LinuxWindow{
			WindowIsTranslucent: true,
		},
	})

	d.popupWin.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() || d.popupMoving.Load() || time.Now().UnixMilli() < d.suppressBlurUntil.Load() {
			return
		}
		if d.popupPinned.Load() {
			d.onPinnedPopupBlur()
			return
		}
		d.hidePopupOnBlur()
	})
	d.popupWin.OnWindowEvent(events.Common.WindowDidMove, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() {
			return
		}
		d.onPopupWindowMoved()
	})
	if runtime.GOOS == "windows" {
		d.popupWin.OnWindowEvent(events.Windows.WindowStartMove, func(_ *application.WindowEvent) {
			d.popupMoving.Store(true)
			d.suppressBlurUntil.Store(time.Now().Add(400 * time.Millisecond).UnixMilli())
		})
		d.popupWin.OnWindowEvent(events.Windows.WindowEndMove, func(_ *application.WindowEvent) {
			d.popupMoving.Store(false)
			d.suppressBlurUntil.Store(time.Now().Add(250 * time.Millisecond).UnixMilli())
			d.onPopupWindowMoved()
			d.flushPopupCustomPosition()
		})
	}

	d.phrasesWin = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "phrases",
		Title:            "ClipGear Quick Phrases",
		Width:            PhrasesPopupWidth,
		Height:           PhrasesPopupHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		URL:              "/?view=phrases",
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			Backdrop:     application.MacBackdropTransparent,
			CornerRadius: 16,
			WindowLevel:  application.MacWindowLevelPopUpMenu,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorTransient,
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
			DisableMenu:                       true,
		},
		Linux: application.LinuxWindow{
			WindowIsTranslucent: true,
		},
	})

	d.phrasesWin.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() || d.phrasesMoving.Load() || time.Now().UnixMilli() < d.suppressPhrasesBlurUntil.Load() {
			return
		}
		d.hidePhrasesPopupOnBlur()
	})
	d.phrasesWin.OnWindowEvent(events.Common.WindowDidMove, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() {
			return
		}
		d.onPhrasesWindowMoved()
	})
	if runtime.GOOS == "windows" {
		d.phrasesWin.OnWindowEvent(events.Windows.WindowStartMove, func(_ *application.WindowEvent) {
			d.phrasesMoving.Store(true)
			d.suppressPhrasesBlurUntil.Store(time.Now().Add(400 * time.Millisecond).UnixMilli())
		})
		d.phrasesWin.OnWindowEvent(events.Windows.WindowEndMove, func(_ *application.WindowEvent) {
			d.phrasesMoving.Store(false)
			d.suppressPhrasesBlurUntil.Store(time.Now().Add(250 * time.Millisecond).UnixMilli())
			d.onPhrasesWindowMoved()
			d.flushPhrasesCustomPosition()
		})
	}

	d.scratchpadWin = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "scratchpad",
		Title:            "ClipGear Scratchpad",
		Width:            ScratchpadPopupWidth,
		Height:           ScratchpadPopupHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		URL:              "/?view=scratchpad",
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			Backdrop:     application.MacBackdropTransparent,
			CornerRadius: 16,
			WindowLevel:  application.MacWindowLevelPopUpMenu,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorTransient,
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
			DisableMenu:                       true,
		},
		Linux: application.LinuxWindow{
			WindowIsTranslucent: true,
		},
	})

	d.scratchpadWin.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() || d.scratchpadPinned.Load() || d.scratchpadMoving.Load() || time.Now().UnixMilli() < d.suppressScratchpadBlurUntil.Load() {
			return
		}
		d.hideScratchpadPopupOnBlur()
	})
	d.scratchpadWin.OnWindowEvent(events.Common.WindowDidMove, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() {
			return
		}
		d.onScratchpadWindowMoved()
	})
	if runtime.GOOS == "windows" {
		d.scratchpadWin.OnWindowEvent(events.Windows.WindowStartMove, func(_ *application.WindowEvent) {
			d.scratchpadMoving.Store(true)
			d.suppressScratchpadBlurUntil.Store(time.Now().Add(400 * time.Millisecond).UnixMilli())
		})
		d.scratchpadWin.OnWindowEvent(events.Windows.WindowEndMove, func(_ *application.WindowEvent) {
			d.scratchpadMoving.Store(false)
			d.suppressScratchpadBlurUntil.Store(time.Now().Add(250 * time.Millisecond).UnixMilli())
			d.onScratchpadWindowMoved()
			d.flushScratchpadCustomPosition()
		})
	}

	d.settingsWin = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "settings",
		Title:  "ClipGear 偏好设置",
		Width:  SettingsWidth,
		Height: SettingsHeight,
		Hidden: true,
		URL:    "/?view=settings",
		Windows: application.WindowsWindow{
			DisableMenu: true,
		},
	})
	d.settingsWin.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		d.closeSettingsWindow()
		e.Cancel()
	})

	if runtime.GOOS == "darwin" {
		d.wailsApp.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(_ *application.ApplicationEvent) {
			if d.shuttingDown.Load() {
				return
			}
			if d.settingsWin != nil && (d.settingsWin.IsVisible() || d.settingsWin.IsMinimised()) {
				d.OpenSettings()
			}
		})
	}
}

func (d *DesktopApp) closeSettingsWindow() {
	if d.settingsWin != nil {
		d.settingsWin.Hide()
	}
	if d.winInt != nil {
		var nwPtr uintptr
		if d.settingsWin != nil {
			if nw := d.settingsWin.NativeWindow(); nw != nil {
				nwPtr = uintptr(nw)
			}
		}
		_ = d.winInt.SetSettingsWindowOpen(nwPtr, false)
	}
	d.Emit("settings:hidden", nil)
}

func (d *DesktopApp) applyKeepAwakeStatusToTray(st model.KeepAwakeStatus) {
	if d.shuttingDown.Load() {
		return
	}
	if d.keepAwakeItem != nil {
		d.keepAwakeItem.SetChecked(st.Active)
	}
	tooltip := formatKeepAwakeTrayTooltip(st)
	if d.tray != nil {
		if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
			icon := d.normalTrayIcon
			if st.Active {
				icon = d.keepAwakeTrayIcon
			}
			if len(icon) > 0 {
				d.tray.SetIcon(icon)
				d.tray.SetDarkModeIcon(icon)
			}
		} else {
			icon := d.normalTrayIcon
			if st.Active {
				icon = d.keepAwakeTrayIcon
			}
			if len(icon) > 0 {
				d.tray.SetTemplateIcon(icon)
			}
		}
		d.tray.SetTooltip(tooltip)
	}
	if tv, ok := d.winInt.(interface {
		SetTrayKeepAwakeState(active bool, tooltip string)
	}); ok {
		tv.SetTrayKeepAwakeState(st.Active, tooltip)
	}
}

func (d *DesktopApp) setupTray(iconBytes []byte) {
	tray := d.wailsApp.SystemTray.New()
	d.tray = tray
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		if len(iconBytes) == 0 {
			iconBytes = makeWindowsTrayIconPNG()
		}
		d.normalTrayIcon = iconBytes
		d.keepAwakeTrayIcon = makeKeepAwakeWindowsTrayIconPNG()
	} else {
		if len(iconBytes) == 0 {
			iconBytes = makeFallbackTrayIconPNG()
		}
		d.normalTrayIcon = iconBytes
		d.keepAwakeTrayIcon = makeKeepAwakeMacTrayIconPNG()
	}
	initKeepAwake := model.KeepAwakeStatus{Active: false, Mode: model.KeepAwakeModeDisplay}
	if d.keepAwakeMgr != nil {
		initKeepAwake = d.keepAwakeMgr.GetStatus()
	}
	d.applyKeepAwakeStatusToTray(initKeepAwake)

	cfg := d.cfgMgr.Get()
	menu := d.wailsApp.NewMenu()
	d.showItem = menu.Add(formatShowMenuLabel(cfg.GlobalShortcut))
	d.showItem.OnClick(func(_ *application.Context) {
		d.ShowPopup()
	})
	d.phrasesItem = menu.Add(formatPhrasesMenuLabel(cfg.QuickPhraseShortcut))
	d.phrasesItem.OnClick(func(_ *application.Context) {
		d.ShowPhrasesPopup()
	})
	d.scratchpadItem = menu.Add(formatScratchpadMenuLabel(cfg.ScratchpadShortcut))
	d.scratchpadItem.OnClick(func(_ *application.Context) {
		d.ShowScratchpadPopup()
	})
	d.screenshotItem = menu.Add(formatScreenshotMenuLabel(cfg.ScreenshotShortcut))
	d.screenshotItem.SetHidden(!cfg.ScreenshotEnabled)
	d.screenshotItem.OnClick(func(_ *application.Context) {
		_ = d.TriggerScreenshotFromUI()
	})
	d.colorPickerItem = menu.Add(formatColorPickerMenuLabel(cfg.ColorPickerShortcut))
	d.colorPickerItem.SetHidden(!cfg.ColorPickerEnabled)
	d.colorPickerItem.OnClick(func(_ *application.Context) {
		_ = d.TriggerColorPickerFromUI()
	})
	d.keepAwakeItem = menu.AddCheckbox(
		formatKeepAwakeMenuLabel(cfg.KeepAwakeShortcut),
		d.keepAwakeMgr != nil && d.keepAwakeMgr.GetStatus().Active,
	)
	d.keepAwakeItem.SetHidden(!cfg.KeepAwakeEnabled)
	d.keepAwakeItem.OnClick(func(ctx *application.Context) {
		checked := ctx.ClickedMenuItem().Checked()
		if d.keepAwakeMgr == nil {
			return
		}
		if _, err := d.keepAwakeMgr.SetActive(checked); err != nil {
			d.keepAwakeItem.SetChecked(d.keepAwakeMgr.GetStatus().Active)
			d.Emit("app:toast", map[string]any{"level": "error", "message": "切换阻止休眠失败: " + err.Error()})
		}
	})
	winSubmenu := menu.AddSubmenu("窗口管理")
	d.winMgmtMenuItem = menu.FindByLabel("窗口管理")
	if d.winMgmtMenuItem != nil {
		d.winMgmtMenuItem.SetHidden(!cfg.WindowMgmtEnabled)
	}
	for _, spec := range windowShortcutSpecs {
		action := spec.Action
		item := winSubmenu.Add(formatWindowActionMenuLabelForOS(runtime.GOOS, spec, spec.GetRaw(cfg)))
		item.OnClick(func(_ *application.Context) {
			d.TriggerWindowAction(action, true)
		})
		d.winMgmtActionItems[action] = item
		if spec.Separator {
			winSubmenu.AddSeparator()
		}
	}
	d.pauseItem = menu.AddCheckbox("暂停剪贴板记录", cfg.PauseCapture)
	d.pauseItem.OnClick(func(ctx *application.Context) {
		checked := ctx.ClickedMenuItem().Checked()
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.PauseCapture = checked
			return nil
		})
	})
	menu.AddSeparator()
	menu.Add("偏好设置...").OnClick(func(_ *application.Context) {
		d.OpenSettings()
	})
	d.updateItem = menu.Add("检查更新...")
	d.updateItem.OnClick(func(_ *application.Context) {
		d.OpenSettingsTab("about")
		go func() {
			d.mu.Lock()
			ctrl := d.updateCtrl
			d.mu.Unlock()
			if ctrl != nil {
				_, _ = ctrl.CheckForUpdates(context.Background())
			}
		}()
	})
	menu.AddSeparator()
	menu.Add("退出 ClipGear").OnClick(func(_ *application.Context) {
		d.Quit()
	})

	tray.SetMenu(menu)
	tray.OnClick(func() {
		if ctrlChecker, ok := d.winInt.(interface{ IsControlPressed() bool }); ok && ctrlChecker.IsControlPressed() {
			if d.winInt != nil {
				_ = d.winInt.CapturePreviousApp(model.AppBundleID)
			}
			if !d.popupPinned.Load() {
				d.HidePopup()
			}
			d.HidePhrasesPopup()
			tray.OpenMenu()
			return
		}
		d.togglePopupInternal(true)
	})
	tray.OnRightClick(func() {
		if d.winInt != nil {
			_ = d.winInt.CapturePreviousApp(model.AppBundleID)
		}
		if d.cfgMgr != nil {
			d.refreshTrayMenuLabelsForConfig(d.cfgMgr.Get())
		}
		if !d.popupPinned.Load() {
			d.HidePopup()
		}
		d.HidePhrasesPopup()
		tray.OpenMenu()
	})
}

func (d *DesktopApp) setupConfigSync() {
	d.unsubCfg = d.cfgMgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
		if d.shuttingDown.Load() {
			return
		}
		if oldCfg.PopupPosition != newCfg.PopupPosition {
			d.mu.Lock()
			if !newCfg.PopupCustomPos {
				if d.popupPosSaveTimer != nil {
					d.popupPosSaveTimer.Stop()
					d.popupPosSaveTimer = nil
				}
				d.popupUserDragArmed = false
				d.popupCustomPos = false
				d.popupPosX = 0
				d.popupPosY = 0
				d.popupPosDirty = false
				d.popupPosLoaded = true
			}
			if !newCfg.PhrasesCustomPos {
				if d.phrasesPosSaveTimer != nil {
					d.phrasesPosSaveTimer.Stop()
					d.phrasesPosSaveTimer = nil
				}
				d.phrasesUserDragArmed = false
				d.phrasesCustomPos = false
				d.phrasesPosX = 0
				d.phrasesPosY = 0
				d.phrasesPosDirty = false
				d.phrasesPosLoaded = true
			}
			if !newCfg.ScratchpadCustomPos {
				if d.scratchpadPosSaveTimer != nil {
					d.scratchpadPosSaveTimer.Stop()
					d.scratchpadPosSaveTimer = nil
				}
				d.scratchpadUserDragArmed = false
				d.scratchpadCustomPos = false
				d.scratchpadPosX = 0
				d.scratchpadPosY = 0
				d.scratchpadPosDirty = false
				d.scratchpadPosLoaded = true
			}
			d.mu.Unlock()
		}
		if oldCfg.EqualExceptFloatingPanelPos(newCfg) {
			return
		}
		d.refreshTrayMenuLabelsForConfig(newCfg)
		if d.keepAwakeMgr != nil {
			d.keepAwakeMgr.SyncWithConfig(newCfg)
		}
		if d.pauseItem != nil {
			d.pauseItem.SetChecked(newCfg.PauseCapture)
		}
		if d.wailsApp != nil {
			application.InvokeAsync(func() {
				if newCfg.ScreenshotEnabled {
					d.ensureScreenshotWindow()
				}
				if newCfg.ColorPickerEnabled {
					d.ensureColorPickerWindow()
				}
				d.syncBoundShortcutsWithConfig(newCfg)
			})
		}
		d.Emit("config:changed", newCfg)
	})
}

type floatingPanelPreconfigurer interface {
	PreconfigureFloatingPanel(nativeWindowPtr uintptr, title string, w, h int)
}

func formatMenuLabelWithRawTrigger(base, trigger string) string {
	t := strings.TrimSpace(trigger)
	if t == "" {
		return base
	}
	return fmt.Sprintf("%s (%s)", base, t)
}

func portalWindowActionID(action model.WindowAction) string {
	if action == model.WindowActionMinimizeAllToggle {
		return "win_minimize_all"
	}
	return "win_" + string(action)
}

func (d *DesktopApp) RunOnMainThread(fn func()) {
	if fn == nil || d.shuttingDown.Load() {
		return
	}
	if d.wailsApp != nil {
		application.InvokeAsync(func() {
			if !d.shuttingDown.Load() {
				fn()
			}
		})
		return
	}
	fn()
}

func (d *DesktopApp) portalShortcutManager() (platform.PortalGlobalShortcutManager, bool) {
	pMgr, ok := d.winInt.(platform.PortalGlobalShortcutManager)
	if !ok || !pMgr.UsesPortalGlobalShortcuts() {
		return nil, false
	}
	return pMgr, true
}

func (d *DesktopApp) buildPortalShortcutSpecs(cfg config.AppConfig) []platform.PortalShortcutSpec {
	specs := []platform.PortalShortcutSpec{
		{
			PortalID:         "toggle_popup",
			Description:      "Show/Hide Clipboard",
			PreferredTrigger: cfg.GlobalShortcut,
			Callback:         func() { d.RunOnMainThread(d.TogglePopup) },
		},
		{
			PortalID:         "quick_phrases",
			Description:      "Show/Hide Quick Phrases",
			PreferredTrigger: cfg.QuickPhraseShortcut,
			Callback:         func() { d.RunOnMainThread(d.TogglePhrasesPopup) },
		},
		{
			PortalID:         "scratchpad",
			Description:      "Show/Hide Scratchpad",
			PreferredTrigger: cfg.ScratchpadShortcut,
			Callback:         func() { d.RunOnMainThread(d.ToggleScratchpadPopup) },
		},
		{
			PortalID:         "screenshot",
			Description:      "Screenshot",
			PreferredTrigger: cfg.ScreenshotShortcut,
			Callback:         func() { d.RunOnMainThread(func() { d.StartScreenshot(false) }) },
		},
		{
			PortalID:         "color_picker",
			Description:      "Color Picker",
			PreferredTrigger: cfg.ColorPickerShortcut,
			Callback:         func() { d.RunOnMainThread(func() { d.StartColorPicker(false) }) },
		},
		{
			PortalID:         "keep_awake",
			Description:      "Toggle Keep Awake",
			PreferredTrigger: cfg.KeepAwakeShortcut,
			Callback:         func() { d.RunOnMainThread(d.ToggleKeepAwakeFromShortcut) },
		},
	}
	if cfg.WindowMgmtEnabled {
		for _, ws := range windowShortcutSpecs {
			act := ws.Action
			specs = append(specs, platform.PortalShortcutSpec{
				PortalID:         portalWindowActionID(act),
				Description:      ws.Label,
				PreferredTrigger: ws.GetRaw(cfg),
				Callback:         func() { d.RunOnMainThread(func() { d.TriggerWindowAction(act, false) }) },
			})
		}
	}
	return specs
}

func (d *DesktopApp) refreshTrayMenuLabelsForConfig(cfg config.AppConfig) {
	if pMgr, ok := d.portalShortcutManager(); ok {
		st := pMgr.GetGlobalShortcutsPortalStatus()
		trigs := make(map[string]string, len(st.Shortcuts))
		for _, s := range st.Shortcuts {
			trigs[s.ID] = strings.TrimSpace(s.TriggerDescription)
		}
		if d.showItem != nil {
			d.showItem.SetLabel(formatMenuLabelWithRawTrigger("显示 ClipGear", trigs["toggle_popup"]))
		}
		if d.phrasesItem != nil {
			d.phrasesItem.SetLabel(formatMenuLabelWithRawTrigger("快捷短语", trigs["quick_phrases"]))
		}
		if d.scratchpadItem != nil {
			d.scratchpadItem.SetLabel(formatMenuLabelWithRawTrigger("随手记", trigs["scratchpad"]))
		}
		if d.screenshotItem != nil {
			d.screenshotItem.SetLabel(formatMenuLabelWithRawTrigger("截图", trigs["screenshot"]))
			d.screenshotItem.SetHidden(!cfg.ScreenshotEnabled)
		}
		if d.colorPickerItem != nil {
			d.colorPickerItem.SetLabel(formatMenuLabelWithRawTrigger("屏幕取色", trigs["color_picker"]))
			d.colorPickerItem.SetHidden(!cfg.ColorPickerEnabled)
		}
		if d.keepAwakeItem != nil {
			d.keepAwakeItem.SetLabel(formatMenuLabelWithRawTrigger("阻止休眠", trigs["keep_awake"]))
			d.keepAwakeItem.SetHidden(!cfg.KeepAwakeEnabled)
		}
		if d.winMgmtMenuItem != nil {
			d.winMgmtMenuItem.SetHidden(!cfg.WindowMgmtEnabled)
		}
		for _, spec := range windowShortcutSpecs {
			if item, exists := d.winMgmtActionItems[spec.Action]; exists && item != nil {
				item.SetLabel(formatMenuLabelWithRawTrigger(spec.MenuTitle, trigs[portalWindowActionID(spec.Action)]))
			}
		}
		return
	}

	if d.showItem != nil {
		d.showItem.SetLabel(formatShowMenuLabel(cfg.GlobalShortcut))
	}
	if d.phrasesItem != nil {
		d.phrasesItem.SetLabel(formatPhrasesMenuLabel(cfg.QuickPhraseShortcut))
	}
	if d.scratchpadItem != nil {
		d.scratchpadItem.SetLabel(formatScratchpadMenuLabel(cfg.ScratchpadShortcut))
	}
	if d.screenshotItem != nil {
		d.screenshotItem.SetLabel(formatScreenshotMenuLabel(cfg.ScreenshotShortcut))
		d.screenshotItem.SetHidden(!cfg.ScreenshotEnabled)
	}
	if d.colorPickerItem != nil {
		d.colorPickerItem.SetLabel(formatColorPickerMenuLabel(cfg.ColorPickerShortcut))
		d.colorPickerItem.SetHidden(!cfg.ColorPickerEnabled)
	}
	if d.keepAwakeItem != nil {
		d.keepAwakeItem.SetLabel(formatKeepAwakeMenuLabel(cfg.KeepAwakeShortcut))
		d.keepAwakeItem.SetHidden(!cfg.KeepAwakeEnabled)
	}
	if d.winMgmtMenuItem != nil {
		d.winMgmtMenuItem.SetHidden(!cfg.WindowMgmtEnabled)
	}
	for _, spec := range windowShortcutSpecs {
		if item, exists := d.winMgmtActionItems[spec.Action]; exists && item != nil {
			item.SetLabel(formatWindowActionMenuLabelForOS(runtime.GOOS, spec, spec.GetRaw(cfg)))
		}
	}
}

func (d *DesktopApp) syncPortalShortcuts(cfg config.AppConfig) {
	pMgr, ok := d.portalShortcutManager()
	if !ok {
		return
	}
	_ = pMgr.SyncPortalGlobalShortcuts(d.buildPortalShortcutSpecs(cfg))
	d.refreshTrayMenuLabelsForConfig(cfg)
}

func (d *DesktopApp) setupInitialShortcut() {
	d.wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(_ *application.ApplicationEvent) {
		preCfg, hasPreCfg := d.winInt.(floatingPanelPreconfigurer)
		if d.popupWin != nil && d.winInt != nil {
			if nw := d.popupWin.NativeWindow(); nw != nil {
				if hasPreCfg {
					preCfg.PreconfigureFloatingPanel(uintptr(nw), "ClipGear", PopupWidth, PopupHeight)
				} else {
					_ = d.winInt.ConfigureFloatingPanel(uintptr(nw))
				}
			}
		}
		if d.phrasesWin != nil && d.winInt != nil {
			if nw := d.phrasesWin.NativeWindow(); nw != nil {
				if hasPreCfg {
					preCfg.PreconfigureFloatingPanel(uintptr(nw), "ClipGear Quick Phrases", PhrasesPopupWidth, PhrasesPopupHeight)
				} else {
					_ = d.winInt.ConfigureFloatingPanel(uintptr(nw))
				}
			}
		}
		if d.scratchpadWin != nil && d.winInt != nil {
			if nw := d.scratchpadWin.NativeWindow(); nw != nil {
				if hasPreCfg {
					preCfg.PreconfigureFloatingPanel(uintptr(nw), "ClipGear Scratchpad", ScratchpadPopupWidth, ScratchpadPopupHeight)
				} else {
					_ = d.winInt.ConfigureFloatingPanel(uintptr(nw))
				}
			}
		}
		cfg := d.cfgMgr.Get()
		if cfg.ScreenshotEnabled {
			d.ensureScreenshotWindow()
		}
		if cfg.ColorPickerEnabled {
			d.ensureColorPickerWindow()
		}
		if pMgr, ok := d.portalShortcutManager(); ok {
			pMgr.SetOnPortalShortcutsChanged(func() {
				d.RunOnMainThread(func() {
					if d.cfgMgr != nil {
						d.refreshTrayMenuLabelsForConfig(d.cfgMgr.Get())
					}
					d.Emit("shortcuts:portal-changed", pMgr.GetGlobalShortcutsPortalStatus())
				})
			})
			d.syncPortalShortcuts(cfg)
		} else {
			if cfg.GlobalShortcut != "" {
				if err := d.RebindGlobalShortcut("", cfg.GlobalShortcut); err != nil {
					d.mu.Lock()
					d.shortcutConflict = err.Error()
					d.mu.Unlock()
					d.Emit("shortcut:conflict", map[string]any{
						"shortcut": cfg.GlobalShortcut,
						"message":  err.Error(),
					})
				}
			}
			if cfg.QuickPhraseShortcut != "" {
				if err := d.RebindQuickPhraseShortcut("", cfg.QuickPhraseShortcut); err != nil {
					d.mu.Lock()
					if d.shortcutConflict == "" {
						d.shortcutConflict = err.Error()
					}
					d.mu.Unlock()
					d.Emit("shortcut:conflict", map[string]any{
						"shortcut": cfg.QuickPhraseShortcut,
						"message":  err.Error(),
					})
				}
			}
			if cfg.ScratchpadShortcut != "" {
				if err := d.RebindScratchpadShortcut("", cfg.ScratchpadShortcut); err != nil {
					d.mu.Lock()
					if d.shortcutConflict == "" {
						d.shortcutConflict = err.Error()
					}
					d.mu.Unlock()
					d.Emit("shortcut:conflict", map[string]any{
						"shortcut": cfg.ScratchpadShortcut,
						"message":  err.Error(),
					})
				}
			}
			if cfg.ScreenshotEnabled && cfg.ScreenshotShortcut != "" {
				if err := d.RebindScreenshotShortcut("", cfg.ScreenshotShortcut); err != nil {
					d.mu.Lock()
					if d.shortcutConflict == "" {
						d.shortcutConflict = err.Error()
					}
					d.mu.Unlock()
					d.Emit("shortcut:conflict", map[string]any{
						"shortcut": cfg.ScreenshotShortcut,
						"message":  err.Error(),
					})
				}
			}
			if cfg.ColorPickerEnabled && cfg.ColorPickerShortcut != "" {
				if err := d.RebindColorPickerShortcut("", cfg.ColorPickerShortcut); err != nil {
					d.mu.Lock()
					if d.shortcutConflict == "" {
						d.shortcutConflict = err.Error()
					}
					d.mu.Unlock()
					d.Emit("shortcut:conflict", map[string]any{
						"shortcut": cfg.ColorPickerShortcut,
						"message":  err.Error(),
					})
				}
			}
			if cfg.KeepAwakeEnabled && cfg.KeepAwakeShortcut != "" {
				if err := d.RebindKeepAwakeShortcut("", cfg.KeepAwakeShortcut); err != nil {
					d.mu.Lock()
					if d.shortcutConflict == "" {
						d.shortcutConflict = err.Error()
					}
					d.mu.Unlock()
					d.Emit("shortcut:conflict", map[string]any{
						"shortcut": cfg.KeepAwakeShortcut,
						"message":  err.Error(),
					})
				}
			}
			if cfg.WindowMgmtEnabled {
				for _, spec := range windowShortcutSpecs {
					sc := spec.GetRaw(cfg)
					if sc == "" {
						continue
					}
					if err := d.RebindWindowActionShortcut(spec.Action, "", sc); err != nil {
						d.mu.Lock()
						if d.shortcutConflict == "" {
							d.shortcutConflict = err.Error()
						}
						d.mu.Unlock()
						d.Emit("shortcut:conflict", map[string]any{
							"shortcut": sc,
							"message":  err.Error(),
						})
					}
				}
			}
		}
		if reqSvc := parseReopenSettingsRequestArg(os.Args[1:]); reqSvc != "" {
			d.handlePostResetPermissionRequest(reqSvc)
		}
		d.mu.Lock()
		initFn := d.initialStartupFn
		d.initialStartupFn = nil
		d.mu.Unlock()
		if initFn != nil {
			initFn()
		}
	})
}

func validateTCCResetService(service string) (string, error) {
	switch strings.TrimSpace(service) {
	case "Accessibility":
		return "Accessibility", nil
	case "ScreenCapture":
		return "ScreenCapture", nil
	default:
		return "", errors.New("不支持的权限重置类型")
	}
}

func parseReopenSettingsRequestArg(args []string) string {
	const prefix = "--reopen-settings-request="
	for _, arg := range args {
		if strings.HasPrefix(arg, prefix) {
			if svc, err := validateTCCResetService(strings.TrimPrefix(arg, prefix)); err == nil {
				return svc
			}
		}
	}
	return ""
}

func (d *DesktopApp) handlePostResetPermissionRequest(service string) {
	// 在刚重启的全新进程（尚未执行过任何 Preflight 缓存）中直接发起原生授权申请，
	// 确保 macOS 正常弹出授权提示并将新签名的 ClipGear 自动写入系统设置权限列表。
	switch service {
	case "ScreenCapture":
		if d.screenshotMgr != nil {
			_ = d.screenshotMgr.RequestPermission()
		}
	case "Accessibility":
		if d.winInt != nil && !d.winInt.IsAccessibilityTrusted(true) {
			_ = d.winInt.OpenAccessibilitySettings()
		}
	}
	d.OpenSettingsTab("general")
}

func (d *DesktopApp) ToggleKeepAwakeFromShortcut() {
	if d.shuttingDown.Load() || d.keepAwakeMgr == nil {
		return
	}
	if d.cfgMgr != nil && !d.cfgMgr.Get().KeepAwakeEnabled {
		return
	}
	if _, err := d.keepAwakeMgr.Toggle(); err != nil {
		d.Emit("app:toast", map[string]any{"level": "error", "message": "切换阻止休眠失败: " + err.Error()})
	}
}

func (d *DesktopApp) registerGlobalShortcut(rawSc string, actionID string, fn func()) error {
	if _, ok := d.portalShortcutManager(); ok {
		return nil
	}
	if gsp, ok := d.winInt.(platform.GlobalShortcutProvider); ok && gsp.HandlesGlobalShortcuts() {
		return gsp.RegisterGlobalShortcut(rawSc, actionID, fn)
	}
	return d.wailsApp.GlobalShortcut.Register(normalizeWailsAccelerator(rawSc), fn)
}

func (d *DesktopApp) unregisterGlobalShortcut(rawSc string, actionID string) {
	if _, ok := d.portalShortcutManager(); ok {
		return
	}
	if gsp, ok := d.winInt.(platform.GlobalShortcutProvider); ok && gsp.HandlesGlobalShortcuts() {
		_ = gsp.UnregisterGlobalShortcut(rawSc, actionID)
		return
	}
	_ = d.wailsApp.GlobalShortcut.Unregister(normalizeWailsAccelerator(rawSc))
}

func (d *DesktopApp) RebindKeepAwakeShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, "keepawake")
	}
	if strings.TrimSpace(newSc) == "" {
		d.boundKeepAwakeShortcut = ""
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, "keepawake", func() {
		d.ToggleKeepAwakeFromShortcut()
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, "keepawake", func() {
				d.ToggleKeepAwakeFromShortcut()
			})
		}
		return fmt.Errorf("阻止休眠快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.boundKeepAwakeShortcut = newSc
	return nil
}

func (d *DesktopApp) TriggerWindowAction(action model.WindowAction, fromUI bool) {
	if d.shuttingDown.Load() || d.winLayoutMgr == nil {
		return
	}
	if !fromUI && time.Now().UnixMilli() < d.suppressShortcutsUntil.Load() {
		return
	}
	if d.cfgMgr != nil && !d.cfgMgr.Get().WindowMgmtEnabled {
		return
	}
	if d.isPopupVisible() || d.isPhrasesPopupVisible() || d.isScratchpadPopupVisible() {
		d.HidePopup()
		d.HidePhrasesPopup()
		d.HideScratchpadPopup()
	}

	go func() {
		if !d.winLayoutMgr.IsTrusted() {
			msg := "需要开启辅助功能权限才能控制窗口位置与大小"
			if d.wailsApp != nil {
				application.InvokeAsync(func() {
					d.OpenSettingsTab("winmgmt")
					d.Emit("app:toast", map[string]any{"level": "warn", "message": msg})
				})
			} else {
				d.OpenSettingsTab("winmgmt")
				d.Emit("app:toast", map[string]any{"level": "warn", "message": msg})
			}
			return
		}
		if _, err := d.winLayoutMgr.Execute(action); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}()
}

func (d *DesktopApp) RebindWindowActionShortcut(action model.WindowAction, oldSc, newSc string) error {
	spec, ok := FindWindowShortcutSpec(action)
	if !ok {
		return fmt.Errorf("不支持的窗口操作: %s", action)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.boundWindowShortcuts == nil {
		d.boundWindowShortcuts = make(map[model.WindowAction]string, len(windowShortcutSpecs))
	}

	actionID := "win:" + string(action)
	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, actionID)
	}
	if strings.TrimSpace(newSc) == "" {
		delete(d.boundWindowShortcuts, action)
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, actionID, func() {
		d.TriggerWindowAction(action, false)
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, actionID, func() {
				d.TriggerWindowAction(action, false)
			})
		}
		return fmt.Errorf("%s快捷键 %s 已被占用或无效: %w", spec.Label, newSc, err)
	}
	d.boundWindowShortcuts[action] = newSc
	return nil
}

func (d *DesktopApp) RebindScreenshotShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, "screenshot")
	}
	if strings.TrimSpace(newSc) == "" {
		d.boundScreenshotShortcut = ""
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, "screenshot", func() {
		d.StartScreenshot(false)
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, "screenshot", func() {
				d.StartScreenshot(false)
			})
		}
		return fmt.Errorf("截图快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.boundScreenshotShortcut = newSc
	return nil
}

func (d *DesktopApp) RebindColorPickerShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, "colorpicker")
	}
	if strings.TrimSpace(newSc) == "" {
		d.boundColorPickerShortcut = ""
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, "colorpicker", func() {
		d.StartColorPicker(false)
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, "colorpicker", func() {
				d.StartColorPicker(false)
			})
		}
		return fmt.Errorf("屏幕取色快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.boundColorPickerShortcut = newSc
	return nil
}

func (d *DesktopApp) RebindQuickPhraseShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, "phrases")
	}
	if strings.TrimSpace(newSc) == "" {
		d.boundQuickPhraseShortcut = ""
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, "phrases", func() {
		d.TogglePhrasesPopup()
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, "phrases", func() {
				d.TogglePhrasesPopup()
			})
		}
		return fmt.Errorf("快捷短语快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.boundQuickPhraseShortcut = newSc
	return nil
}

func (d *DesktopApp) RebindScratchpadShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, "scratchpad")
	}
	if strings.TrimSpace(newSc) == "" {
		d.boundScratchpadShortcut = ""
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, "scratchpad", func() {
		d.ToggleScratchpadPopup()
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, "scratchpad", func() {
				d.ToggleScratchpadPopup()
			})
		}
		return fmt.Errorf("随手记快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.boundScratchpadShortcut = newSc
	return nil
}

func (d *DesktopApp) syncBoundShortcutsWithConfig(cfg config.AppConfig) {
	if d.shuttingDown.Load() || d.wailsApp == nil {
		return
	}
	if _, ok := d.portalShortcutManager(); ok {
		d.syncPortalShortcuts(cfg)
		return
	}
	d.mu.Lock()
	curGlobal := d.boundGlobalShortcut
	curPhrase := d.boundQuickPhraseShortcut
	curScratch := d.boundScratchpadShortcut
	curSc := d.boundScreenshotShortcut
	curCp := d.boundColorPickerShortcut
	curKa := d.boundKeepAwakeShortcut
	d.mu.Unlock()

	if cfg.GlobalShortcut != curGlobal {
		if err := d.RebindGlobalShortcut(curGlobal, cfg.GlobalShortcut); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}
	if cfg.QuickPhraseShortcut != curPhrase {
		if err := d.RebindQuickPhraseShortcut(curPhrase, cfg.QuickPhraseShortcut); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}
	if cfg.ScratchpadShortcut != curScratch {
		if err := d.RebindScratchpadShortcut(curScratch, cfg.ScratchpadShortcut); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}
	wantSc := effectiveScreenshotShortcut(cfg)
	if wantSc != curSc {
		if err := d.RebindScreenshotShortcut(curSc, wantSc); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}
	wantCp := effectiveColorPickerShortcut(cfg)
	if wantCp != curCp {
		if err := d.RebindColorPickerShortcut(curCp, wantCp); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}
	wantKa := effectiveKeepAwakeShortcut(cfg)
	if wantKa != curKa {
		if err := d.RebindKeepAwakeShortcut(curKa, wantKa); err != nil {
			d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
		}
	}
	for _, spec := range windowShortcutSpecs {
		d.mu.Lock()
		curWinSc := d.boundWindowShortcuts[spec.Action]
		d.mu.Unlock()
		wantWinSc := effectiveWindowActionShortcut(cfg, spec)
		if wantWinSc != curWinSc {
			if err := d.RebindWindowActionShortcut(spec.Action, curWinSc, wantWinSc); err != nil {
				d.Emit("app:toast", map[string]any{"level": "warn", "message": err.Error()})
			}
		}
	}
}

func (d *DesktopApp) ensureScreenshotWindow() *application.WebviewWindow {
	if d.wailsApp == nil || d.shuttingDown.Load() {
		return nil
	}
	d.mu.Lock()
	if d.screenshotWin != nil {
		win := d.screenshotWin
		d.mu.Unlock()
		return win
	}
	d.mu.Unlock()

	win := d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "screenshot",
		Title:            "ClipGear Screenshot",
		Width:            800,
		Height:           600,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		URL:              "/?view=screenshot",
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			Backdrop:    application.MacBackdropTransparent,
			CornerType:  application.MacWindowCornerTypeSquare,
			WindowLevel: application.MacWindowLevelPopUpMenu,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorTransient,
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
			DisableMenu:                       true,
		},
		Linux: application.LinuxWindow{
			WindowIsTranslucent: true,
		},
	})
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		d.HideScreenshotOverlay()
		e.Cancel()
	})
	win.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() || time.Now().UnixMilli() < d.suppressScreenshotBlurUntil.Load() {
			return
		}
		d.HideScreenshotOverlay()
	})

	d.mu.Lock()
	d.screenshotWin = win
	d.mu.Unlock()
	return win
}

func (d *DesktopApp) HideScreenshotOverlay() {
	if d.screenshotMgr != nil {
		d.screenshotMgr.CancelSession("")
	}
	d.mu.Lock()
	win := d.screenshotWin
	d.mu.Unlock()
	if win != nil {
		win.Hide()
	}
	d.Emit("screenshot:cancelled", nil)
}

func (d *DesktopApp) TriggerScreenshotFromUI() error {
	if d.cfgMgr != nil && !d.cfgMgr.Get().ScreenshotEnabled {
		return errScreenshotDisabled
	}
	d.StartScreenshot(true)
	return nil
}

func screenCaptureUntrustedMessage() string {
	if runtime.GOOS == "linux" {
		return "未检测到屏幕截图工具，请先安装 grim（Wayland / Hyprland）或 maim / scrot（X11）"
	}
	return "请点击「前往授权」开启屏幕录制权限（勾选后需重启 ClipGear 生效）"
}

func initialPopupBlurGrace() time.Duration {
	if runtime.GOOS == "linux" {
		return 550 * time.Millisecond
	}
	return 180 * time.Millisecond
}

func (d *DesktopApp) StartScreenshot(fromUI bool) {
	if d.shuttingDown.Load() || d.screenshotMgr == nil {
		return
	}
	if d.cfgMgr != nil && !d.cfgMgr.Get().ScreenshotEnabled {
		return
	}
	if !d.screenshotStarting.CompareAndSwap(false, true) {
		return
	}

	popupWasVisible := d.isPopupVisible() || d.isPhrasesPopupVisible() || d.isScratchpadPopupVisible()
	if fromUI || popupWasVisible {
		d.HidePopup()
		d.HidePhrasesPopup()
		d.HideScratchpadPopup()
	}

	go func() {
		defer d.screenshotStarting.Store(false)

		if !d.screenshotMgr.IsTrusted() {
			msg := screenCaptureUntrustedMessage()
			if d.wailsApp != nil {
				application.InvokeAsync(func() {
					d.OpenSettingsTab("general")
					d.Emit("app:toast", map[string]any{"level": "warn", "message": msg})
				})
			} else {
				d.OpenSettingsTab("general")
				d.Emit("app:toast", map[string]any{"level": "warn", "message": msg})
			}
			return
		}

		if fromUI || popupWasVisible {
			// 等待悬浮窗或托盘右键菜单淡出动画彻底结束，防止残影进入底图
			time.Sleep(160 * time.Millisecond)
		}

		info, disp, err := d.screenshotMgr.StartSession()
		if err != nil {
			d.Emit("app:toast", map[string]any{"level": "error", "message": "截图失败: " + err.Error()})
			return
		}

		showFn := func() {
			if d.shuttingDown.Load() {
				d.screenshotMgr.CancelSession(info.SessionID)
				return
			}
			win := d.ensureScreenshotWindow()
			if win == nil {
				d.Emit("screenshot:session", info)
				return
			}
			d.suppressScreenshotBlurUntil.Store(time.Now().Add(350 * time.Millisecond).UnixMilli())
			configuredNatively := false
			if d.capturer != nil {
				if nw := win.NativeWindow(); nw != nil {
					if err := d.capturer.ConfigureScreenshotWindow(uintptr(nw), disp); err == nil {
						configuredNatively = true
					}
				}
			}
			if !configuredNatively {
				win.SetPosition(disp.LogicalX, disp.LogicalY)
				win.SetSize(disp.LogicalW, disp.LogicalH)
			}
			win.Show()
			win.Focus()
			d.Emit("screenshot:session", info)
		}

		if d.wailsApp != nil {
			application.InvokeAsync(showFn)
		} else {
			showFn()
		}
	}()
}

func (d *DesktopApp) ensureColorPickerWindow() *application.WebviewWindow {
	if d.wailsApp == nil || d.shuttingDown.Load() {
		return nil
	}
	d.mu.Lock()
	if d.colorPickerWin != nil {
		win := d.colorPickerWin
		d.mu.Unlock()
		return win
	}
	d.mu.Unlock()

	win := d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "colorpicker",
		Title:            "ClipGear Color Picker",
		Width:            800,
		Height:           600,
		Frameless:        true,
		AlwaysOnTop:      true,
		Hidden:           true,
		DisableResize:    true,
		URL:              "/?view=colorpicker",
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			Backdrop:    application.MacBackdropTransparent,
			CornerType:  application.MacWindowCornerTypeSquare,
			WindowLevel: application.MacWindowLevelPopUpMenu,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorTransient,
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
			DisableMenu:                       true,
		},
		Linux: application.LinuxWindow{
			WindowIsTranslucent: true,
		},
	})
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		d.HideColorPickerOverlay()
		e.Cancel()
	})
	win.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		if d.shuttingDown.Load() || time.Now().UnixMilli() < d.suppressColorPickerBlurUntil.Load() {
			return
		}
		d.HideColorPickerOverlay()
	})

	d.mu.Lock()
	d.colorPickerWin = win
	d.mu.Unlock()
	return win
}

func (d *DesktopApp) HideColorPickerOverlay() {
	if d.screenshotMgr != nil {
		d.screenshotMgr.CancelColorPickerSession("")
	}
	d.mu.Lock()
	win := d.colorPickerWin
	d.mu.Unlock()
	if win != nil {
		win.Hide()
	}
	d.Emit("colorpicker:cancelled", nil)
}

func (d *DesktopApp) TriggerColorPickerFromUI() error {
	if d.cfgMgr != nil && !d.cfgMgr.Get().ColorPickerEnabled {
		return errColorPickerDisabled
	}
	d.StartColorPicker(true)
	return nil
}

func (d *DesktopApp) StartColorPicker(fromUI bool) {
	if d.shuttingDown.Load() || d.screenshotMgr == nil {
		return
	}
	if d.cfgMgr != nil && !d.cfgMgr.Get().ColorPickerEnabled {
		return
	}
	if !d.colorPickerStarting.CompareAndSwap(false, true) {
		return
	}

	popupWasVisible := d.isPopupVisible() || d.isPhrasesPopupVisible() || d.isScratchpadPopupVisible()
	if fromUI || popupWasVisible {
		d.HidePopup()
		d.HidePhrasesPopup()
		d.HideScratchpadPopup()
	}

	go func() {
		defer d.colorPickerStarting.Store(false)

		if !d.screenshotMgr.IsTrusted() {
			msg := screenCaptureUntrustedMessage()
			if d.wailsApp != nil {
				application.InvokeAsync(func() {
					d.OpenSettingsTab("general")
					d.Emit("app:toast", map[string]any{"level": "warn", "message": msg})
				})
			} else {
				d.OpenSettingsTab("general")
				d.Emit("app:toast", map[string]any{"level": "warn", "message": msg})
			}
			return
		}

		if fromUI || popupWasVisible {
			time.Sleep(160 * time.Millisecond)
		}

		info, disp, err := d.screenshotMgr.StartColorPickerSession()
		if err != nil {
			d.Emit("app:toast", map[string]any{"level": "error", "message": "屏幕取色失败: " + err.Error()})
			return
		}

		showFn := func() {
			if d.shuttingDown.Load() {
				d.screenshotMgr.CancelColorPickerSession(info.SessionID)
				return
			}
			win := d.ensureColorPickerWindow()
			if win == nil {
				d.Emit("colorpicker:session", info)
				return
			}
			d.suppressColorPickerBlurUntil.Store(time.Now().Add(350 * time.Millisecond).UnixMilli())
			configuredNatively := false
			if d.capturer != nil {
				if nw := win.NativeWindow(); nw != nil {
					if err := d.capturer.ConfigureScreenshotWindow(uintptr(nw), disp); err == nil {
						configuredNatively = true
					}
				}
			}
			if !configuredNatively {
				win.SetPosition(disp.LogicalX, disp.LogicalY)
				win.SetSize(disp.LogicalW, disp.LogicalH)
			}
			win.Show()
			win.Focus()
			d.Emit("colorpicker:session", info)
		}

		if d.wailsApp != nil {
			application.InvokeAsync(showFn)
		} else {
			showFn()
		}
	}()
}

func (d *DesktopApp) RestartApp() error {
	if err := spawnDetachedRelaunch(); err != nil {
		return err
	}
	d.Quit()
	return nil
}

func (d *DesktopApp) ResetPermissionAndRestart(service string) error {
	cleanSvc, err := validateTCCResetService(service)
	if err != nil {
		return err
	}
	if err := spawnDetachedPermissionResetAndRelaunch(cleanSvc); err != nil {
		return err
	}
	d.Quit()
	return nil
}

func (d *DesktopApp) RebindGlobalShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		d.unregisterGlobalShortcut(oldSc, "global")
	}
	if strings.TrimSpace(newSc) == "" {
		d.boundGlobalShortcut = ""
		d.shortcutConflict = ""
		return nil
	}
	if err := d.registerGlobalShortcut(newSc, "global", func() {
		d.TogglePopup()
	}); err != nil {
		if oldSc != "" {
			_ = d.registerGlobalShortcut(oldSc, "global", func() {
				d.TogglePopup()
			})
		}
		return fmt.Errorf("全局快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.boundGlobalShortcut = newSc
	d.shortcutConflict = ""
	return nil
}

type namedFloatingPanelConfigurer interface {
	ConfigureFloatingPanelNamed(nativeWindowPtr uintptr, title string, x, y, w, h int) error
}

type trayPopupOriginComputer interface {
	ComputeTrayPopupOrigin(fromTrayClick bool, winWidth, winHeight int) (int, int, error)
}

type nativeWindowVisibilityChecker interface {
	IsWindowVisible(nativeWindowPtr uintptr) bool
}

type floatingPanelFocuser interface {
	FocusFloatingPanel(nativeWindowPtr uintptr)
}

type nativeWindowDragger interface {
	StartWindowDrag(nativeWindowPtr uintptr) error
}

type nativeWindowPositionQuerier interface {
	QueryWindowPosition(nativeWindowPtr uintptr) (int, int, bool)
}

func (d *DesktopApp) isPopupVisible() bool {
	if d.isPopupVisFn != nil {
		return d.isPopupVisFn()
	}
	if d.popupWin == nil {
		return false
	}
	if visChecker, ok := d.winInt.(nativeWindowVisibilityChecker); ok {
		if nw := d.popupWin.NativeWindow(); nw != nil {
			return visChecker.IsWindowVisible(uintptr(nw))
		}
	}
	return d.popupWin.IsVisible()
}

func (d *DesktopApp) SuppressGlobalShortcuts(dur time.Duration) {
	// macOS posts synthetic keys directly to the captured process. Genuine
	// shortcuts can immediately open the next panel while a send completes.
	if runtime.GOOS == "darwin" || dur <= 0 {
		return
	}
	d.suppressShortcutsUntil.Store(time.Now().Add(dur).UnixMilli())
}

func (d *DesktopApp) TogglePopup() {
	if time.Now().UnixMilli() < d.suppressShortcutsUntil.Load() {
		return
	}
	d.togglePopupInternal(false)
}

func (d *DesktopApp) togglePopupInternal(fromTrayClick bool) {
	if d.isPopupVisible() {
		d.HidePopup()
		return
	}
	// On Windows, clicking the tray icon while the popup is focused fires WindowLostFocus (WM_KILLFOCUS)
	// immediately on mouse-down before WM_LBUTTONUP reaches tray.OnClick; skip re-opening within debounce window.
	if fromTrayClick && runtime.GOOS == "windows" {
		if blurredAt := d.lastBlurHideAt.Load(); blurredAt > 0 && time.Now().UnixMilli()-blurredAt < 280 {
			d.lastBlurHideAt.Store(0)
			return
		}
	}
	d.showPopupInternal(fromTrayClick)
}

func (d *DesktopApp) ShowPopup() {
	d.showPopupInternal(false)
}

func (d *DesktopApp) isPhrasesPopupVisible() bool {
	if d.isPhrasesVisFn != nil {
		return d.isPhrasesVisFn()
	}
	if d.phrasesWin == nil {
		return false
	}
	if visChecker, ok := d.winInt.(nativeWindowVisibilityChecker); ok {
		if nw := d.phrasesWin.NativeWindow(); nw != nil {
			return visChecker.IsWindowVisible(uintptr(nw))
		}
	}
	return d.phrasesWin.IsVisible()
}

func (d *DesktopApp) emitPopupHiddenIfShown() {
	if d.popupShown.Swap(false) {
		d.Emit("popup:hidden", nil)
	}
}

func (d *DesktopApp) emitPhrasesHiddenIfShown() {
	if d.phrasesShown.Swap(false) {
		d.Emit("phrases:hidden", nil)
	}
}

func (d *DesktopApp) showPopupInternal(fromTrayClick bool) {
	d.mu.Lock()
	preShow := d.preShowPopupFn
	d.mu.Unlock()
	if preShow != nil {
		preShow()
	}

	alreadyVisible := d.isPopupVisible()
	d.lastBlurHideAt.Store(0)
	d.contextMenuOpen.Store(false)
	if d.isPhrasesPopupVisible() {
		d.suppressPhrasesBlurUntil.Store(time.Now().Add(200 * time.Millisecond).UnixMilli())
		d.finalizePhrasesDragAndFlush()
		if d.phrasesWin != nil {
			d.phrasesWin.Hide()
		}
		d.emitPhrasesHiddenIfShown()
	} else if d.isScratchpadPopupVisible() && !d.scratchpadPinned.Load() {
		d.suppressScratchpadBlurUntil.Store(time.Now().Add(200 * time.Millisecond).UnixMilli())
		d.finalizeScratchpadDragAndFlush()
		if d.scratchpadWin != nil {
			d.scratchpadWin.Hide()
		}
		d.Emit("scratchpad:hidden", nil)
	} else if d.winInt != nil {
		_ = d.winInt.CapturePreviousApp(model.AppBundleID)
	}
	var cfg config.AppConfig
	if d.cfgMgr != nil {
		cfg = d.cfgMgr.Get()
	}
	d.suppressBlurUntil.Store(time.Now().Add(initialPopupBlurGrace()).UnixMilli())

	targetInputSource := strings.TrimSpace(cfg.PopupInputSourceID)
	var (
		imMgr            platform.InputSourceManager
		prevInputSource  string
		shouldSwitchIM   bool
	)
	if cfg.ForcePopupInputSource && targetInputSource != "" {
		if mgr, ok := d.winInt.(platform.InputSourceManager); ok {
			imMgr = mgr
			cur, err := mgr.CurrentInputSource(0)
			if err == nil && strings.TrimSpace(cur) != "" {
				prevInputSource = strings.TrimSpace(cur)
				if !platform.InputSourcesMatch(prevInputSource, targetInputSource) {
					shouldSwitchIM = true
				}
			} else {
				shouldSwitchIM = true
			}
		}
	}

	var targetX, targetY int
	var haveTargetPos bool
	setPos := func(x, y int) {
		targetX, targetY, haveTargetPos = x, y, true
		d.applyPopupPosition(x, y)
	}

	if !alreadyVisible {
		d.mu.Lock()
		d.ensurePopupPosLoadedLocked()
		d.popupUserDragArmed = false
		hasCustom := d.popupCustomPos
		customX, customY := d.popupPosX, d.popupPosY
		d.mu.Unlock()

		if hasCustom {
			clampedX, clampedY := clampScratchpadPositionToWorkAreas(
				customX,
				customY,
				PopupWidth,
				PopupHeight,
				d.screenWorkAreas(),
			)
			setPos(clampedX, clampedY)
		} else {
			positioned := false
			if cfg.PopupPosition == "tray" && fromTrayClick {
				if runtime.GOOS == "windows" && d.tray != nil && d.popupWin != nil {
					if err := d.tray.PositionWindow(d.popupWin, 8); err == nil {
						positioned = true
					}
				}
				if !positioned {
					if trayPos, ok := d.winInt.(trayPopupOriginComputer); ok {
						if x, y, err := trayPos.ComputeTrayPopupOrigin(true, PopupWidth, PopupHeight); err == nil {
							setPos(x, y)
							positioned = true
						}
					}
				}
			}
			if !positioned && d.winInt != nil {
				if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), PopupWidth, PopupHeight); err == nil {
					setPos(x, y)
				}
			}
		}
	}
	var nwPtr uintptr
	if d.popupWin != nil {
		if nw := d.popupWin.NativeWindow(); nw != nil {
			nwPtr = uintptr(nw)
			if namedCfg, ok := d.winInt.(namedFloatingPanelConfigurer); ok && haveTargetPos {
				_ = namedCfg.ConfigureFloatingPanelNamed(nwPtr, "ClipGear", targetX, targetY, PopupWidth, PopupHeight)
			} else if d.winInt != nil {
				_ = d.winInt.ConfigureFloatingPanel(nwPtr)
			}
		}
		d.popupWin.Show()
		d.popupWin.Focus()
		if nwPtr != 0 {
			if focuser, ok := d.winInt.(floatingPanelFocuser); ok {
				focuser.FocusFloatingPanel(nwPtr)
			}
		}
	}
	if shouldSwitchIM && imMgr != nil {
		if err := imMgr.SelectInputSource(nwPtr, targetInputSource); err == nil && prevInputSource != "" {
			d.mu.Lock()
			if d.savedPopupInputSource == "" {
				d.savedPopupInputSource = prevInputSource
			}
			d.mu.Unlock()
		}
	}
	d.mu.Lock()
	d.ensurePopupPosLoadedLocked()
	popupCustom := d.popupCustomPos
	d.mu.Unlock()
	trusted := false
	if d.winInt != nil {
		trusted = d.winInt.IsAccessibilityTrusted(false)
	}
	d.popupShown.Store(true)
	d.Emit("popup:shown", map[string]any{
		"accessibilityTrusted": trusted,
		"customPosition":       popupCustom,
		"pinned":               d.popupPinned.Load(),
	})
}

func (d *DesktopApp) restorePopupInputSource() {
	d.mu.Lock()
	saved := d.savedPopupInputSource
	d.savedPopupInputSource = ""
	d.mu.Unlock()
	if saved == "" {
		return
	}
	if imMgr, ok := d.winInt.(platform.InputSourceManager); ok {
		if cur, err := imMgr.CurrentInputSource(0); err == nil && platform.InputSourcesMatch(cur, saved) {
			return
		}
		_ = imMgr.SelectInputSource(0, saved)
	}
}

func (d *DesktopApp) SetPopupPinned(pinned bool) {
	d.popupPinned.Store(pinned)
}

func (d *DesktopApp) IsPopupPinned() bool {
	return d.popupPinned.Load()
}

func (d *DesktopApp) onPinnedPopupBlur() {
	d.contextMenuOpen.Store(false)
	d.finalizePopupDragAndFlush()
	if !d.isPhrasesPopupVisible() {
		d.restorePopupInputSource()
	}
	if d.winInt != nil {
		_ = d.winInt.CapturePreviousApp(model.AppBundleID)
	}
}

func (d *DesktopApp) hidePopupOnBlur() {
	if d.popupPinned.Load() {
		d.onPinnedPopupBlur()
		return
	}
	d.lastBlurHideAt.Store(time.Now().UnixMilli())
	d.contextMenuOpen.Store(false)
	d.finalizePopupDragAndFlush()
	if d.popupWin != nil {
		d.popupWin.Hide()
	}
	if !d.isPhrasesPopupVisible() {
		d.restorePopupInputSource()
	}
	d.emitPopupHiddenIfShown()
}

func (d *DesktopApp) HidePopup() {
	d.popupPinned.Store(false)
	d.lastBlurHideAt.Store(0)
	d.contextMenuOpen.Store(false)
	d.finalizePopupDragAndFlush()
	if d.popupWin != nil {
		d.popupWin.Hide()
	}
	if !d.isPhrasesPopupVisible() {
		d.restorePopupInputSource()
	}
	d.emitPopupHiddenIfShown()
}

func (d *DesktopApp) TogglePhrasesPopup() {
	if time.Now().UnixMilli() < d.suppressShortcutsUntil.Load() {
		return
	}
	if d.isPhrasesPopupVisible() {
		d.HidePhrasesPopup()
		return
	}
	d.ShowPhrasesPopup()
}

func (d *DesktopApp) ShowPhrasesPopup() {
	alreadyVisible := d.isPhrasesPopupVisible()
	if d.isPopupVisible() && !d.popupPinned.Load() {
		d.suppressBlurUntil.Store(time.Now().Add(200 * time.Millisecond).UnixMilli())
		d.contextMenuOpen.Store(false)
		d.finalizePopupDragAndFlush()
		if d.popupWin != nil {
			d.popupWin.Hide()
		}
		d.restorePopupInputSource()
		d.emitPopupHiddenIfShown()
	} else if d.isPopupVisible() && d.popupPinned.Load() {
		d.contextMenuOpen.Store(false)
		d.finalizePopupDragAndFlush()
		d.restorePopupInputSource()
		if d.winInt != nil {
			_ = d.winInt.CapturePreviousApp(model.AppBundleID)
		}
	} else if d.isScratchpadPopupVisible() && !d.scratchpadPinned.Load() {
		d.suppressScratchpadBlurUntil.Store(time.Now().Add(200 * time.Millisecond).UnixMilli())
		d.finalizeScratchpadDragAndFlush()
		if d.scratchpadWin != nil {
			d.scratchpadWin.Hide()
		}
		d.Emit("scratchpad:hidden", nil)
	} else if d.winInt != nil {
		_ = d.winInt.CapturePreviousApp(model.AppBundleID)
	}
	var cfg config.AppConfig
	if d.cfgMgr != nil {
		cfg = d.cfgMgr.Get()
	}
	d.suppressPhrasesBlurUntil.Store(time.Now().Add(initialPopupBlurGrace()).UnixMilli())

	// 快捷短语面板无唤醒搜索框（1~0 / 方向键 / 回车直接触发，编辑槽位时用户恰需保留原中文输入法），
	// 不在此处切换输入法，避免关闭面板触发 ⌘V 的瞬间因 TISSelectInputSource 唤醒第三方输入法阻塞目标窗口事件流。
	var phraseX, phraseY int
	var havePhrasePos bool
	if !alreadyVisible {
		d.mu.Lock()
		d.ensurePhrasesPosLoadedLocked()
		d.phrasesUserDragArmed = false
		hasCustom := d.phrasesCustomPos
		customX, customY := d.phrasesPosX, d.phrasesPosY
		d.mu.Unlock()

		if hasCustom {
			clampedX, clampedY := clampScratchpadPositionToWorkAreas(
				customX,
				customY,
				PhrasesPopupWidth,
				PhrasesPopupHeight,
				d.screenWorkAreas(),
			)
			phraseX, phraseY, havePhrasePos = clampedX, clampedY, true
			d.applyPhrasesPosition(clampedX, clampedY)
		} else if d.winInt != nil {
			if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), PhrasesPopupWidth, PhrasesPopupHeight); err == nil {
				phraseX, phraseY, havePhrasePos = x, y, true
				d.applyPhrasesPosition(x, y)
			}
		}
	}
	var nwPtr uintptr
	if d.phrasesWin != nil {
		if nw := d.phrasesWin.NativeWindow(); nw != nil {
			nwPtr = uintptr(nw)
			if namedCfg, ok := d.winInt.(namedFloatingPanelConfigurer); ok && havePhrasePos {
				_ = namedCfg.ConfigureFloatingPanelNamed(nwPtr, "ClipGear Quick Phrases", phraseX, phraseY, PhrasesPopupWidth, PhrasesPopupHeight)
			} else if d.winInt != nil {
				_ = d.winInt.ConfigureFloatingPanel(nwPtr)
			}
		}
		d.phrasesWin.Show()
		d.phrasesWin.Focus()
		if nwPtr != 0 {
			if focuser, ok := d.winInt.(floatingPanelFocuser); ok {
				focuser.FocusFloatingPanel(nwPtr)
			}
		}
	}
	d.mu.Lock()
	d.ensurePhrasesPosLoadedLocked()
	phrasesCustom := d.phrasesCustomPos
	d.mu.Unlock()
	trusted := false
	if d.winInt != nil {
		trusted = d.winInt.IsAccessibilityTrusted(false)
	}
	d.phrasesShown.Store(true)
	d.Emit("phrases:shown", map[string]any{
		"accessibilityTrusted": trusted,
		"customPosition":       phrasesCustom,
	})
}

func (d *DesktopApp) hidePhrasesPopupOnBlur() {
	d.finalizePhrasesDragAndFlush()
	if d.phrasesWin != nil {
		d.phrasesWin.Hide()
	}
	if !d.isPopupVisible() {
		d.restorePopupInputSource()
	}
	d.emitPhrasesHiddenIfShown()
}

func (d *DesktopApp) HidePhrasesPopup() {
	d.finalizePhrasesDragAndFlush()
	if d.phrasesWin != nil {
		d.phrasesWin.Hide()
	}
	if !d.isPopupVisible() {
		d.restorePopupInputSource()
	}
	d.emitPhrasesHiddenIfShown()
}

func (d *DesktopApp) isScratchpadPopupVisible() bool {
	if d.isScratchpadVisFn != nil {
		return d.isScratchpadVisFn()
	}
	if d.scratchpadWin == nil {
		return false
	}
	if visChecker, ok := d.winInt.(nativeWindowVisibilityChecker); ok {
		if nw := d.scratchpadWin.NativeWindow(); nw != nil {
			return visChecker.IsWindowVisible(uintptr(nw))
		}
	}
	return d.scratchpadWin.IsVisible()
}

func (d *DesktopApp) ensurePopupPosLoadedLocked() {
	if d.popupPosLoaded {
		return
	}
	d.popupPosLoaded = true
	if d.cfgMgr != nil {
		cfg := d.cfgMgr.Get()
		if cfg.PopupCustomPos {
			d.popupCustomPos = true
			d.popupPosX = cfg.PopupPosX
			d.popupPosY = cfg.PopupPosY
		}
	}
}

func (d *DesktopApp) ensurePhrasesPosLoadedLocked() {
	if d.phrasesPosLoaded {
		return
	}
	d.phrasesPosLoaded = true
	if d.cfgMgr != nil {
		cfg := d.cfgMgr.Get()
		if cfg.PhrasesCustomPos {
			d.phrasesCustomPos = true
			d.phrasesPosX = cfg.PhrasesPosX
			d.phrasesPosY = cfg.PhrasesPosY
		}
	}
}

func (d *DesktopApp) ensureScratchpadPosLoadedLocked() {
	if d.scratchpadPosLoaded {
		return
	}
	d.scratchpadPosLoaded = true
	if d.cfgMgr != nil {
		cfg := d.cfgMgr.Get()
		if cfg.ScratchpadCustomPos {
			d.scratchpadCustomPos = true
			d.scratchpadPosX = cfg.ScratchpadPosX
			d.scratchpadPosY = cfg.ScratchpadPosY
		}
	}
}

func clampScratchpadPositionToWorkAreas(x, y, winW, winH int, workAreas []application.Rect) (int, int) {
	valid := make([]application.Rect, 0, len(workAreas))
	for _, wa := range workAreas {
		if wa.Width > 0 && wa.Height > 0 {
			valid = append(valid, wa)
		}
	}
	if len(valid) == 0 {
		return x, y
	}

	headerH := 44
	if winH > 0 && winH < headerH {
		headerH = winH
	}
	minVisibleW := 96
	if winW > 0 && winW < minVisibleW {
		minVisibleW = winW
	}

	for _, wa := range valid {
		if y < wa.Y || y+headerH > wa.Y+wa.Height {
			continue
		}
		overlapLeft := max(x, wa.X)
		overlapRight := min(x+winW, wa.X+wa.Width)
		if overlapRight-overlapLeft >= minVisibleW {
			return x, y
		}
	}

	cx := x + winW/2
	cy := y + winH/2
	bestIdx := 0
	bestDistSq := math.MaxFloat64
	for i, wa := range valid {
		var dx, dy float64
		if cx < wa.X {
			dx = float64(wa.X - cx)
		} else if cx > wa.X+wa.Width {
			dx = float64(cx - (wa.X + wa.Width))
		}
		if cy < wa.Y {
			dy = float64(wa.Y - cy)
		} else if cy > wa.Y+wa.Height {
			dy = float64(cy - (wa.Y + wa.Height))
		}
		d2 := dx*dx + dy*dy
		if d2 < bestDistSq {
			bestDistSq = d2
			bestIdx = i
		}
	}

	target := valid[bestIdx]
	const margin = 8
	minX := target.X + margin
	maxX := target.X + target.Width - winW - margin
	minY := target.Y + margin
	maxY := target.Y + target.Height - winH - margin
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

func (d *DesktopApp) screenWorkAreas() []application.Rect {
	if d.getScreenWorkAreasFn != nil {
		return d.getScreenWorkAreasFn()
	}
	if d.wailsApp == nil || d.wailsApp.Screen == nil {
		return nil
	}
	screens := d.wailsApp.Screen.GetAll()
	if len(screens) == 0 {
		return nil
	}
	areas := make([]application.Rect, 0, len(screens))
	for _, s := range screens {
		if s == nil {
			continue
		}
		if s.WorkArea.Width > 0 && s.WorkArea.Height > 0 {
			areas = append(areas, s.WorkArea)
		} else if s.Bounds.Width > 0 && s.Bounds.Height > 0 {
			areas = append(areas, s.Bounds)
		}
	}
	return areas
}

func (d *DesktopApp) queryFloatingWindowPosition(win *application.WebviewWindow, fn func() (int, int, bool)) (int, int, bool) {
	if fn != nil {
		return fn()
	}
	if win == nil {
		return 0, 0, false
	}
	if posQuerier, ok := d.winInt.(nativeWindowPositionQuerier); ok {
		if nw := win.NativeWindow(); nw != nil {
			if x, y, ok := posQuerier.QueryWindowPosition(uintptr(nw)); ok {
				return x, y, true
			}
		}
	}
	x, y := win.Position()
	return x, y, true
}

func (d *DesktopApp) syncVisibleFloatingPanelPosition(win *application.WebviewWindow, isVisible bool, title string, x, y, w, h int) {
	if win == nil || !isVisible || d.winInt == nil {
		return
	}
	nw := win.NativeWindow()
	if nw == nil {
		return
	}
	nwPtr := uintptr(nw)
	if namedCfg, ok := d.winInt.(namedFloatingPanelConfigurer); ok {
		_ = namedCfg.ConfigureFloatingPanelNamed(nwPtr, title, x, y, w, h)
		if focuser, ok := d.winInt.(floatingPanelFocuser); ok {
			focuser.FocusFloatingPanel(nwPtr)
		}
	}
}

func (d *DesktopApp) startFloatingWindowDrag(win *application.WebviewWindow, onAfterNativeDrag func()) {
	startFn := func() {
		if d.shuttingDown.Load() {
			return
		}
		if dragger, ok := d.winInt.(nativeWindowDragger); ok {
			var nwPtr uintptr
			if win != nil {
				if nw := win.NativeWindow(); nw != nil {
					nwPtr = uintptr(nw)
				}
			}
			if nwPtr != 0 || win == nil {
				_ = dragger.StartWindowDrag(nwPtr)
				if onAfterNativeDrag != nil {
					onAfterNativeDrag()
				}
				return
			}
		}
		if win != nil {
			win.HandleMessage("wails:drag")
		}
	}

	if d.wailsApp != nil {
		application.InvokeAsync(startFn)
	} else {
		startFn()
	}
}

func (d *DesktopApp) applyPopupPosition(x, y int) {
	if d.setPopupPosFn != nil {
		d.setPopupPosFn(x, y)
	}
	if d.popupWin != nil {
		d.popupWin.SetPosition(x, y)
	}
}

func (d *DesktopApp) currentPopupPosition() (int, int, bool) {
	return d.queryFloatingWindowPosition(d.popupWin, d.getPopupPosFn)
}

func (d *DesktopApp) recordPopupCustomPosition(x, y int) {
	d.mu.Lock()
	d.ensurePopupPosLoadedLocked()
	if d.popupCustomPos && d.popupPosX == x && d.popupPosY == y {
		d.mu.Unlock()
		return
	}
	d.popupCustomPos = true
	d.popupPosX = x
	d.popupPosY = y
	d.popupPosDirty = true
	if d.popupPosSaveTimer != nil {
		d.popupPosSaveTimer.Stop()
	}
	d.popupPosSaveTimer = time.AfterFunc(280*time.Millisecond, func() {
		d.flushPopupCustomPosition()
	})
	d.mu.Unlock()
}

func (d *DesktopApp) flushPopupCustomPosition() {
	d.mu.Lock()
	if d.popupPosSaveTimer != nil {
		d.popupPosSaveTimer.Stop()
		d.popupPosSaveTimer = nil
	}
	if !d.popupPosDirty {
		d.mu.Unlock()
		return
	}
	custom := d.popupCustomPos
	x, y := d.popupPosX, d.popupPosY
	d.popupPosDirty = false
	d.mu.Unlock()

	if d.cfgMgr != nil {
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.PopupCustomPos = custom
			c.PopupPosX = x
			c.PopupPosY = y
			return nil
		})
	}
}

func (d *DesktopApp) finalizePopupDragAndFlush() {
	d.mu.Lock()
	wasArmed := d.popupUserDragArmed
	d.popupUserDragArmed = false
	d.mu.Unlock()
	if wasArmed {
		if x, y, ok := d.currentPopupPosition(); ok {
			d.recordPopupCustomPosition(x, y)
		}
	}
	d.flushPopupCustomPosition()
}

func (d *DesktopApp) onPopupWindowMoved() {
	d.mu.Lock()
	armed := d.popupUserDragArmed
	d.mu.Unlock()
	if !armed {
		return
	}
	d.suppressBlurUntil.Store(time.Now().Add(250 * time.Millisecond).UnixMilli())
	if x, y, ok := d.currentPopupPosition(); ok {
		d.recordPopupCustomPosition(x, y)
	}
}

func (d *DesktopApp) StartPopupDrag() {
	if d.shuttingDown.Load() {
		return
	}
	d.suppressBlurUntil.Store(time.Now().Add(400 * time.Millisecond).UnixMilli())
	d.mu.Lock()
	d.ensurePopupPosLoadedLocked()
	d.popupUserDragArmed = true
	d.mu.Unlock()

	d.startFloatingWindowDrag(d.popupWin, func() {
		if x, y, ok := d.currentPopupPosition(); ok {
			d.recordPopupCustomPosition(x, y)
		}
	})
}

func (d *DesktopApp) ResetPopupPosition() {
	if d.shuttingDown.Load() {
		return
	}
	d.mu.Lock()
	d.ensurePopupPosLoadedLocked()
	if d.popupPosSaveTimer != nil {
		d.popupPosSaveTimer.Stop()
		d.popupPosSaveTimer = nil
	}
	d.popupUserDragArmed = false
	d.popupCustomPos = false
	d.popupPosX = 0
	d.popupPosY = 0
	d.popupPosDirty = false
	d.mu.Unlock()

	if d.cfgMgr != nil {
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.PopupCustomPos = false
			c.PopupPosX = 0
			c.PopupPosY = 0
			return nil
		})
	}
	if d.winInt != nil && d.cfgMgr != nil {
		cfg := d.cfgMgr.Get()
		if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), PopupWidth, PopupHeight); err == nil {
			d.applyPopupPosition(x, y)
			d.syncVisibleFloatingPanelPosition(d.popupWin, d.isPopupVisible(), "ClipGear", x, y, PopupWidth, PopupHeight)
		}
	}
	d.Emit("panel:position-reset", map[string]any{"panel": "popup"})
}

func (d *DesktopApp) applyPhrasesPosition(x, y int) {
	if d.setPhrasesPosFn != nil {
		d.setPhrasesPosFn(x, y)
	}
	if d.phrasesWin != nil {
		d.phrasesWin.SetPosition(x, y)
	}
}

func (d *DesktopApp) currentPhrasesPosition() (int, int, bool) {
	return d.queryFloatingWindowPosition(d.phrasesWin, d.getPhrasesPosFn)
}

func (d *DesktopApp) recordPhrasesCustomPosition(x, y int) {
	d.mu.Lock()
	d.ensurePhrasesPosLoadedLocked()
	if d.phrasesCustomPos && d.phrasesPosX == x && d.phrasesPosY == y {
		d.mu.Unlock()
		return
	}
	d.phrasesCustomPos = true
	d.phrasesPosX = x
	d.phrasesPosY = y
	d.phrasesPosDirty = true
	if d.phrasesPosSaveTimer != nil {
		d.phrasesPosSaveTimer.Stop()
	}
	d.phrasesPosSaveTimer = time.AfterFunc(280*time.Millisecond, func() {
		d.flushPhrasesCustomPosition()
	})
	d.mu.Unlock()
}

func (d *DesktopApp) flushPhrasesCustomPosition() {
	d.mu.Lock()
	if d.phrasesPosSaveTimer != nil {
		d.phrasesPosSaveTimer.Stop()
		d.phrasesPosSaveTimer = nil
	}
	if !d.phrasesPosDirty {
		d.mu.Unlock()
		return
	}
	custom := d.phrasesCustomPos
	x, y := d.phrasesPosX, d.phrasesPosY
	d.phrasesPosDirty = false
	d.mu.Unlock()

	if d.cfgMgr != nil {
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.PhrasesCustomPos = custom
			c.PhrasesPosX = x
			c.PhrasesPosY = y
			return nil
		})
	}
}

func (d *DesktopApp) finalizePhrasesDragAndFlush() {
	d.mu.Lock()
	wasArmed := d.phrasesUserDragArmed
	d.phrasesUserDragArmed = false
	d.mu.Unlock()
	if wasArmed {
		if x, y, ok := d.currentPhrasesPosition(); ok {
			d.recordPhrasesCustomPosition(x, y)
		}
	}
	d.flushPhrasesCustomPosition()
}

func (d *DesktopApp) onPhrasesWindowMoved() {
	d.mu.Lock()
	armed := d.phrasesUserDragArmed
	d.mu.Unlock()
	if !armed {
		return
	}
	d.suppressPhrasesBlurUntil.Store(time.Now().Add(250 * time.Millisecond).UnixMilli())
	if x, y, ok := d.currentPhrasesPosition(); ok {
		d.recordPhrasesCustomPosition(x, y)
	}
}

func (d *DesktopApp) StartPhrasesDrag() {
	if d.shuttingDown.Load() {
		return
	}
	d.suppressPhrasesBlurUntil.Store(time.Now().Add(400 * time.Millisecond).UnixMilli())
	d.mu.Lock()
	d.ensurePhrasesPosLoadedLocked()
	d.phrasesUserDragArmed = true
	d.mu.Unlock()

	d.startFloatingWindowDrag(d.phrasesWin, func() {
		if x, y, ok := d.currentPhrasesPosition(); ok {
			d.recordPhrasesCustomPosition(x, y)
		}
	})
}

func (d *DesktopApp) ResetPhrasesPosition() {
	if d.shuttingDown.Load() {
		return
	}
	d.mu.Lock()
	d.ensurePhrasesPosLoadedLocked()
	if d.phrasesPosSaveTimer != nil {
		d.phrasesPosSaveTimer.Stop()
		d.phrasesPosSaveTimer = nil
	}
	d.phrasesUserDragArmed = false
	d.phrasesCustomPos = false
	d.phrasesPosX = 0
	d.phrasesPosY = 0
	d.phrasesPosDirty = false
	d.mu.Unlock()

	if d.cfgMgr != nil {
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.PhrasesCustomPos = false
			c.PhrasesPosX = 0
			c.PhrasesPosY = 0
			return nil
		})
	}
	if d.winInt != nil && d.cfgMgr != nil {
		cfg := d.cfgMgr.Get()
		if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), PhrasesPopupWidth, PhrasesPopupHeight); err == nil {
			d.applyPhrasesPosition(x, y)
			d.syncVisibleFloatingPanelPosition(d.phrasesWin, d.isPhrasesPopupVisible(), "ClipGear Quick Phrases", x, y, PhrasesPopupWidth, PhrasesPopupHeight)
		}
	}
	d.Emit("panel:position-reset", map[string]any{"panel": "phrases"})
}

func (d *DesktopApp) applyScratchpadPosition(x, y int) {
	if d.setScratchpadPosFn != nil {
		d.setScratchpadPosFn(x, y)
	}
	if d.scratchpadWin != nil {
		d.scratchpadWin.SetPosition(x, y)
	}
}

func (d *DesktopApp) currentScratchpadPosition() (int, int, bool) {
	return d.queryFloatingWindowPosition(d.scratchpadWin, d.getScratchpadPosFn)
}

func (d *DesktopApp) recordScratchpadCustomPosition(x, y int) {
	d.mu.Lock()
	d.ensureScratchpadPosLoadedLocked()
	if d.scratchpadCustomPos && d.scratchpadPosX == x && d.scratchpadPosY == y {
		d.mu.Unlock()
		return
	}
	d.scratchpadCustomPos = true
	d.scratchpadPosX = x
	d.scratchpadPosY = y
	d.scratchpadPosDirty = true
	if d.scratchpadPosSaveTimer != nil {
		d.scratchpadPosSaveTimer.Stop()
	}
	d.scratchpadPosSaveTimer = time.AfterFunc(280*time.Millisecond, func() {
		d.flushScratchpadCustomPosition()
	})
	d.mu.Unlock()
}

func (d *DesktopApp) flushScratchpadCustomPosition() {
	d.mu.Lock()
	if d.scratchpadPosSaveTimer != nil {
		d.scratchpadPosSaveTimer.Stop()
		d.scratchpadPosSaveTimer = nil
	}
	if !d.scratchpadPosDirty {
		d.mu.Unlock()
		return
	}
	custom := d.scratchpadCustomPos
	x, y := d.scratchpadPosX, d.scratchpadPosY
	d.scratchpadPosDirty = false
	d.mu.Unlock()

	if d.cfgMgr != nil {
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.ScratchpadCustomPos = custom
			c.ScratchpadPosX = x
			c.ScratchpadPosY = y
			return nil
		})
	}
}

func (d *DesktopApp) finalizeScratchpadDragAndFlush() {
	d.mu.Lock()
	wasArmed := d.scratchpadUserDragArmed
	d.scratchpadUserDragArmed = false
	d.mu.Unlock()
	if wasArmed {
		if x, y, ok := d.currentScratchpadPosition(); ok {
			d.recordScratchpadCustomPosition(x, y)
		}
	}
	d.flushScratchpadCustomPosition()
}

func (d *DesktopApp) onScratchpadWindowMoved() {
	d.mu.Lock()
	armed := d.scratchpadUserDragArmed
	d.mu.Unlock()
	if !armed {
		return
	}
	d.suppressScratchpadBlurUntil.Store(time.Now().Add(250 * time.Millisecond).UnixMilli())
	if x, y, ok := d.currentScratchpadPosition(); ok {
		d.recordScratchpadCustomPosition(x, y)
	}
}

func (d *DesktopApp) StartScratchpadDrag() {
	if d.shuttingDown.Load() {
		return
	}
	d.suppressScratchpadBlurUntil.Store(time.Now().Add(400 * time.Millisecond).UnixMilli())
	d.mu.Lock()
	d.ensureScratchpadPosLoadedLocked()
	d.scratchpadUserDragArmed = true
	d.mu.Unlock()

	d.startFloatingWindowDrag(d.scratchpadWin, func() {
		if x, y, ok := d.currentScratchpadPosition(); ok {
			d.recordScratchpadCustomPosition(x, y)
		}
	})
}

func (d *DesktopApp) ResetScratchpadPosition() {
	if d.shuttingDown.Load() {
		return
	}
	d.mu.Lock()
	d.ensureScratchpadPosLoadedLocked()
	if d.scratchpadPosSaveTimer != nil {
		d.scratchpadPosSaveTimer.Stop()
		d.scratchpadPosSaveTimer = nil
	}
	d.scratchpadUserDragArmed = false
	d.scratchpadCustomPos = false
	d.scratchpadPosX = 0
	d.scratchpadPosY = 0
	d.scratchpadPosDirty = false
	d.mu.Unlock()

	if d.cfgMgr != nil {
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.ScratchpadCustomPos = false
			c.ScratchpadPosX = 0
			c.ScratchpadPosY = 0
			return nil
		})
	}
	if d.winInt != nil && d.cfgMgr != nil {
		cfg := d.cfgMgr.Get()
		if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), ScratchpadPopupWidth, ScratchpadPopupHeight); err == nil {
			d.applyScratchpadPosition(x, y)
			d.syncVisibleFloatingPanelPosition(d.scratchpadWin, d.isScratchpadPopupVisible(), "ClipGear Scratchpad", x, y, ScratchpadPopupWidth, ScratchpadPopupHeight)
		}
	}
	d.Emit("panel:position-reset", map[string]any{"panel": "scratchpad"})
}

func (d *DesktopApp) SetScratchpadPinned(pinned bool) {
	d.scratchpadPinned.Store(pinned)
}

func (d *DesktopApp) ToggleScratchpadPopup() {
	if time.Now().UnixMilli() < d.suppressShortcutsUntil.Load() {
		return
	}
	if d.isScratchpadPopupVisible() {
		d.HideScratchpadPopup()
		return
	}
	d.ShowScratchpadPopup()
}

func (d *DesktopApp) ShowScratchpadPopup() {
	alreadyVisible := d.isScratchpadPopupVisible()
	if d.isPopupVisible() && !d.popupPinned.Load() {
		d.suppressBlurUntil.Store(time.Now().Add(200 * time.Millisecond).UnixMilli())
		d.contextMenuOpen.Store(false)
		d.finalizePopupDragAndFlush()
		if d.popupWin != nil {
			d.popupWin.Hide()
		}
		d.restorePopupInputSource()
		d.emitPopupHiddenIfShown()
	} else if d.isPopupVisible() && d.popupPinned.Load() {
		d.contextMenuOpen.Store(false)
		d.finalizePopupDragAndFlush()
		d.restorePopupInputSource()
	}
	if d.isPhrasesPopupVisible() {
		d.suppressPhrasesBlurUntil.Store(time.Now().Add(200 * time.Millisecond).UnixMilli())
		d.finalizePhrasesDragAndFlush()
		if d.phrasesWin != nil {
			d.phrasesWin.Hide()
		}
		d.emitPhrasesHiddenIfShown()
	}
	var cfg config.AppConfig
	if d.cfgMgr != nil {
		cfg = d.cfgMgr.Get()
	}
	d.suppressScratchpadBlurUntil.Store(time.Now().Add(initialPopupBlurGrace()).UnixMilli())

	var scratchX, scratchY int
	var haveScratchPos bool
	if !alreadyVisible {
		d.mu.Lock()
		d.ensureScratchpadPosLoadedLocked()
		d.scratchpadUserDragArmed = false
		hasCustom := d.scratchpadCustomPos
		customX, customY := d.scratchpadPosX, d.scratchpadPosY
		d.mu.Unlock()

		if hasCustom {
			clampedX, clampedY := clampScratchpadPositionToWorkAreas(
				customX,
				customY,
				ScratchpadPopupWidth,
				ScratchpadPopupHeight,
				d.screenWorkAreas(),
			)
			scratchX, scratchY, haveScratchPos = clampedX, clampedY, true
			d.applyScratchpadPosition(clampedX, clampedY)
		} else if d.winInt != nil {
			if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), ScratchpadPopupWidth, ScratchpadPopupHeight); err == nil {
				scratchX, scratchY, haveScratchPos = x, y, true
				d.applyScratchpadPosition(x, y)
			}
		}
	}
	var nwPtr uintptr
	if d.scratchpadWin != nil {
		if nw := d.scratchpadWin.NativeWindow(); nw != nil {
			nwPtr = uintptr(nw)
			if namedCfg, ok := d.winInt.(namedFloatingPanelConfigurer); ok && haveScratchPos {
				_ = namedCfg.ConfigureFloatingPanelNamed(nwPtr, "ClipGear Scratchpad", scratchX, scratchY, ScratchpadPopupWidth, ScratchpadPopupHeight)
			} else {
				_ = d.winInt.ConfigureFloatingPanel(nwPtr)
			}
		}
		d.scratchpadWin.Show()
		d.scratchpadWin.Focus()
		if nwPtr != 0 {
			if focuser, ok := d.winInt.(floatingPanelFocuser); ok {
				focuser.FocusFloatingPanel(nwPtr)
			}
		}
	}
	d.mu.Lock()
	d.ensureScratchpadPosLoadedLocked()
	scratchCustom := d.scratchpadCustomPos
	d.mu.Unlock()
	d.Emit("scratchpad:shown", map[string]any{
		"pinned":         d.scratchpadPinned.Load(),
		"customPosition": scratchCustom,
	})
}

func (d *DesktopApp) hideScratchpadPopupOnBlur() {
	d.finalizeScratchpadDragAndFlush()
	if d.scratchpadWin != nil {
		d.scratchpadWin.Hide()
	}
	d.Emit("scratchpad:hidden", nil)
}

func (d *DesktopApp) HideScratchpadPopup() {
	d.scratchpadPinned.Store(false)
	d.finalizeScratchpadDragAndFlush()
	if d.scratchpadWin != nil {
		d.scratchpadWin.Hide()
	}
	d.Emit("scratchpad:hidden", nil)
}

func (d *DesktopApp) OpenSettings() {
	d.OpenSettingsTab("")
}

func (d *DesktopApp) OpenSettingsTab(tab string) {
	targetTab := strings.TrimSpace(tab)

	d.mu.Lock()
	if targetTab != "" {
		d.pendingSettingsTab = targetTab
	}
	conflictMsg := d.shortcutConflict
	firstShow := !d.settingsCentered
	if d.settingsWin != nil && firstShow {
		d.settingsCentered = true
	}
	d.mu.Unlock()

	d.suppressBlurUntil.Store(time.Now().Add(300 * time.Millisecond).UnixMilli())
	d.suppressPhrasesBlurUntil.Store(time.Now().Add(300 * time.Millisecond).UnixMilli())
	if !d.popupPinned.Load() {
		d.HidePopup()
	} else {
		d.contextMenuOpen.Store(false)
		d.finalizePopupDragAndFlush()
		d.restorePopupInputSource()
	}
	d.HidePhrasesPopup()
	if d.settingsWin != nil {
		if firstShow {
			d.settingsWin.Center()
		}
		d.settingsWin.Show()
		d.settingsWin.Focus()
		if d.winInt != nil {
			var nwPtr uintptr
			if nw := d.settingsWin.NativeWindow(); nw != nil {
				nwPtr = uintptr(nw)
			}
			_ = d.winInt.SetSettingsWindowOpen(nwPtr, true)
		}
	} else if d.winInt != nil {
		_ = d.winInt.SetSettingsWindowOpen(0, true)
	}

	trusted := false
	if d.winInt != nil {
		trusted = d.winInt.IsAccessibilityTrusted(false)
	}
	payload := map[string]any{
		"accessibilityTrusted": trusted,
	}
	if targetTab != "" {
		payload["tab"] = targetTab
	}
	d.Emit("settings:shown", payload)

	if conflictMsg != "" {
		go func() {
			time.Sleep(150 * time.Millisecond)
			d.Emit("shortcut:conflict", map[string]any{"message": conflictMsg})
		}()
	}
}

func (d *DesktopApp) ConsumePendingSettingsTab() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	tab := d.pendingSettingsTab
	d.pendingSettingsTab = ""
	return tab
}

func (d *DesktopApp) SetContextMenuOpen(open bool) {
	d.contextMenuOpen.Store(open)
}

type foregroundActivator interface {
	ActivateAppForeground()
}

func isDialogCancelledErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return msg == "cancelled" || msg == "canceled"
}

func defaultUserDownloadsDir() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		dl := filepath.Join(home, "Downloads")
		if st, statErr := os.Stat(dl); statErr == nil && st.IsDir() {
			return dl
		}
		return home
	}
	return ""
}

func (d *DesktopApp) PromptSaveFile(defaultFilename string) (string, error) {
	if d.wailsApp == nil {
		return "", errors.New("application dialog manager is unavailable")
	}
	if activator, ok := d.winInt.(foregroundActivator); ok {
		activator.ActivateAppForeground()
	}
	dlg := d.wailsApp.Dialog.SaveFile().
		CanCreateDirectories(true).
		AllowsOtherFileTypes(true)
	if dir := defaultUserDownloadsDir(); dir != "" {
		dlg.SetDirectory(dir)
	}
	if strings.TrimSpace(defaultFilename) != "" {
		dlg.SetFilename(strings.TrimSpace(defaultFilename))
	}
	selected, err := dlg.PromptForSingleSelection()
	if isDialogCancelledErr(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(selected), nil
}

func (d *DesktopApp) PromptSelectDirectory(message string) (string, error) {
	if d.wailsApp == nil {
		return "", errors.New("application dialog manager is unavailable")
	}
	if activator, ok := d.winInt.(foregroundActivator); ok {
		activator.ActivateAppForeground()
	}
	dlg := d.wailsApp.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true)
	if dir := defaultUserDownloadsDir(); dir != "" {
		dlg.SetDirectory(dir)
	}
	if strings.TrimSpace(message) != "" {
		dlg.SetTitle(strings.TrimSpace(message))
		dlg.SetMessage(strings.TrimSpace(message))
	}
	selected, err := dlg.PromptForSingleSelection()
	if isDialogCancelledErr(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(selected), nil
}

func (d *DesktopApp) Quit() {
	if !d.quitStarted.CompareAndSwap(false, true) {
		return
	}
	go func() {
		d.runShutdown()
		if d.quitWails != nil {
			d.quitWails()
		} else if d.wailsApp != nil {
			d.wailsApp.Quit()
		}
	}()
}

func (d *DesktopApp) Run() error {
	return d.wailsApp.Run()
}
