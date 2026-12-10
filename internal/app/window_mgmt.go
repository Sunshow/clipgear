package app

import (
	"errors"
	"fmt"

	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

var (
	errWindowMgmtDisabled     = errors.New("窗口管理功能未启用，请先在偏好设置「窗口管理」中开启")
	errWindowMgmtNotSupported = errors.New("当前平台不支持窗口管理")
)

type WindowShortcutSpec struct {
	Action    model.WindowAction
	Label     string
	MenuTitle string
	Separator bool
	GetRaw    func(config.AppConfig) string
}

var windowShortcutSpecs = []WindowShortcutSpec{
	{
		Action:    model.WindowActionMinimizeAllToggle,
		Label:     "最小化全部窗口 / 恢复",
		MenuTitle: "最小化全部窗口 / 恢复",
		GetRaw:    func(c config.AppConfig) string { return c.WinMinimizeAllShortcut },
	},
	{
		Action:    model.WindowActionMaximize,
		Label:     "最大化当前窗口",
		MenuTitle: "最大化当前窗口",
		GetRaw:    func(c config.AppConfig) string { return c.WinMaximizeShortcut },
	},
	{
		Action:    model.WindowActionCenter,
		Label:     "居中当前窗口",
		MenuTitle: "居中当前窗口",
		Separator: true,
		GetRaw:    func(c config.AppConfig) string { return c.WinCenterShortcut },
	},
	{
		Action:    model.WindowActionLeftHalf,
		Label:     "窗口左半屏",
		MenuTitle: "左半边",
		GetRaw:    func(c config.AppConfig) string { return c.WinLeftHalfShortcut },
	},
	{
		Action:    model.WindowActionRightHalf,
		Label:     "窗口右半屏",
		MenuTitle: "右半边",
		GetRaw:    func(c config.AppConfig) string { return c.WinRightHalfShortcut },
	},
	{
		Action:    model.WindowActionTopHalf,
		Label:     "窗口上半屏",
		MenuTitle: "上半边",
		GetRaw:    func(c config.AppConfig) string { return c.WinTopHalfShortcut },
	},
	{
		Action:    model.WindowActionBottomHalf,
		Label:     "窗口下半屏",
		MenuTitle: "下半边",
		Separator: true,
		GetRaw:    func(c config.AppConfig) string { return c.WinBottomHalfShortcut },
	},
	{
		Action:    model.WindowActionTopLeft,
		Label:     "窗口左上角",
		MenuTitle: "左上角",
		GetRaw:    func(c config.AppConfig) string { return c.WinTopLeftShortcut },
	},
	{
		Action:    model.WindowActionTopRight,
		Label:     "窗口右上角",
		MenuTitle: "右上角",
		GetRaw:    func(c config.AppConfig) string { return c.WinTopRightShortcut },
	},
	{
		Action:    model.WindowActionBottomLeft,
		Label:     "窗口左下角",
		MenuTitle: "左下角",
		GetRaw:    func(c config.AppConfig) string { return c.WinBottomLeftShortcut },
	},
	{
		Action:    model.WindowActionBottomRight,
		Label:     "窗口右下角",
		MenuTitle: "右下角",
		Separator: true,
		GetRaw:    func(c config.AppConfig) string { return c.WinBottomRightShortcut },
	},
	{
		Action:    model.WindowActionPrevMonitor,
		Label:     "移至上一屏幕",
		MenuTitle: "移至上一屏幕",
		GetRaw:    func(c config.AppConfig) string { return c.WinPrevMonitorShortcut },
	},
	{
		Action:    model.WindowActionNextMonitor,
		Label:     "移至下一屏幕",
		MenuTitle: "移至下一屏幕",
		GetRaw:    func(c config.AppConfig) string { return c.WinNextMonitorShortcut },
	},
}

func WindowShortcutSpecs() []WindowShortcutSpec {
	return windowShortcutSpecs
}

func FindWindowShortcutSpec(action model.WindowAction) (WindowShortcutSpec, bool) {
	for _, s := range windowShortcutSpecs {
		if s.Action == action {
			return s, true
		}
	}
	return WindowShortcutSpec{}, false
}

func IsValidWindowAction(action model.WindowAction) bool {
	_, ok := FindWindowShortcutSpec(action)
	return ok
}

func effectiveWindowActionShortcut(c config.AppConfig, spec WindowShortcutSpec) string {
	if !c.WindowMgmtEnabled {
		return ""
	}
	return spec.GetRaw(c)
}

func formatWindowActionMenuLabelForOS(goos string, spec WindowShortcutSpec, sc string) string {
	formatted := formatShortcutForOS(goos, sc)
	if formatted == "" {
		return spec.MenuTitle
	}
	return fmt.Sprintf("%s (%s)", spec.MenuTitle, formatted)
}

type WindowLayoutManager struct {
	cfgMgr config.Manager
	ctrl   platform.WindowLayoutController
	winInt platform.WindowIntegration
}

func NewWindowLayoutManager(
	cfgMgr config.Manager,
	ctrl platform.WindowLayoutController,
	winInt platform.WindowIntegration,
) *WindowLayoutManager {
	return &WindowLayoutManager{
		cfgMgr: cfgMgr,
		ctrl:   ctrl,
		winInt: winInt,
	}
}

func (m *WindowLayoutManager) IsTrusted() bool {
	if m == nil || m.winInt == nil {
		return true
	}
	return m.winInt.IsAccessibilityTrusted(false)
}

func (m *WindowLayoutManager) Execute(action model.WindowAction) (model.WindowActionResult, error) {
	if m == nil || m.ctrl == nil {
		return model.WindowActionResult{}, errWindowMgmtNotSupported
	}
	if !IsValidWindowAction(action) {
		return model.WindowActionResult{}, fmt.Errorf("不支持的窗口操作: %s", action)
	}
	cfg := config.DefaultConfig()
	if m.cfgMgr != nil {
		cfg = m.cfgMgr.Get()
	}
	if m.cfgMgr != nil && !cfg.WindowMgmtEnabled {
		return model.WindowActionResult{}, errWindowMgmtDisabled
	}
	wPct, hPct := platform.NormalizeWindowCenterOptions(model.WindowActionOptions{
		CenterWidthPct:  cfg.WindowCenterWidthPct,
		CenterHeightPct: cfg.WindowCenterHeightPct,
	})
	return m.ctrl.PerformWindowAction(action, model.WindowActionOptions{
		CenterWidthPct:  wPct,
		CenterHeightPct: hPct,
	})
}
