package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

type AppConfig struct {
	GlobalShortcut        string   `json:"globalShortcut"`
	QuickPhraseShortcut   string   `json:"quickPhraseShortcut"`
	ScratchpadShortcut    string   `json:"scratchpadShortcut"`
	PrevTabShortcut       string   `json:"prevTabShortcut"`
	NextTabShortcut       string   `json:"nextTabShortcut"`
	PlainPasteShortcut    string   `json:"plainPasteShortcut"`
	ScreenshotEnabled     bool     `json:"screenshotEnabled"`
	ScreenshotShortcut    string   `json:"screenshotShortcut"`
	ColorPickerEnabled    bool     `json:"colorPickerEnabled"`
	ColorPickerFormat     string   `json:"colorPickerFormat"`
	ColorPickerShortcut   string   `json:"colorPickerShortcut"`
	KeepAwakeEnabled       bool     `json:"keepAwakeEnabled"`
	KeepAwakeMode          string   `json:"keepAwakeMode"`
	KeepAwakeShortcut      string   `json:"keepAwakeShortcut"`
	WindowMgmtEnabled      bool     `json:"windowMgmtEnabled"`
	WindowCenterWidthPct   int      `json:"windowCenterWidthPct"`
	WindowCenterHeightPct  int      `json:"windowCenterHeightPct"`
	WinMinimizeAllShortcut string   `json:"winMinimizeAllShortcut"`
	WinMaximizeShortcut    string   `json:"winMaximizeShortcut"`
	WinCenterShortcut      string   `json:"winCenterShortcut"`
	WinPrevMonitorShortcut string   `json:"winPrevMonitorShortcut"`
	WinNextMonitorShortcut string   `json:"winNextMonitorShortcut"`
	WinLeftHalfShortcut    string   `json:"winLeftHalfShortcut"`
	WinRightHalfShortcut   string   `json:"winRightHalfShortcut"`
	WinTopHalfShortcut     string   `json:"winTopHalfShortcut"`
	WinBottomHalfShortcut  string   `json:"winBottomHalfShortcut"`
	WinTopLeftShortcut     string   `json:"winTopLeftShortcut"`
	WinTopRightShortcut    string   `json:"winTopRightShortcut"`
	WinBottomLeftShortcut  string   `json:"winBottomLeftShortcut"`
	WinBottomRightShortcut string   `json:"winBottomRightShortcut"`
	ForcePopupInputSource  bool     `json:"forcePopupInputSource"`
	PopupInputSourceID    string   `json:"popupInputSourceId"`
	PopupPosition         string   `json:"popupPosition"`
	PopupCustomPos        bool     `json:"popupCustomPos,omitempty"`
	PopupPosX             int      `json:"popupPosX,omitempty"`
	PopupPosY             int      `json:"popupPosY,omitempty"`
	PhrasesCustomPos      bool     `json:"phrasesCustomPos,omitempty"`
	PhrasesPosX           int      `json:"phrasesPosX,omitempty"`
	PhrasesPosY           int      `json:"phrasesPosY,omitempty"`
	ScratchpadCustomPos   bool     `json:"scratchpadCustomPos,omitempty"`
	ScratchpadPosX        int      `json:"scratchpadPosX,omitempty"`
	ScratchpadPosY        int      `json:"scratchpadPosY,omitempty"`
	LaunchAtLogin         bool     `json:"launchAtLogin"`
	MoveToTopOnPaste      bool     `json:"moveToTopOnPaste"`
	Theme                 string   `json:"theme"`
	PopupOpacity          int      `json:"popupOpacity"`
	PhrasesOpacity        int      `json:"phrasesOpacity"`
	ScratchpadOpacity     int      `json:"scratchpadOpacity"`
	PopupFontScale        int      `json:"popupFontScale"`
	PhrasesFontScale      int      `json:"phrasesFontScale"`
	ScratchpadFontScale   int      `json:"scratchpadFontScale"`
	PauseCapture          bool     `json:"pauseCapture"`
	RetentionDays         int      `json:"retentionDays"`
	MaxItems              int      `json:"maxItems"`
	MaxBlobSizeMB         int      `json:"maxBlobSizeMB"`
	MaxTextSizeMB         int      `json:"maxTextSizeMB"`
	IgnoreConcealed       bool     `json:"ignoreConcealed"`
	IgnoredAppBundleIDs   []string `json:"ignoredAppBundleIDs"`
	DeviceID              string   `json:"deviceId"`
	SyncEnabled           bool     `json:"syncEnabled"`
	SyncServerURL         string   `json:"syncServerUrl"`
	SyncUserID            string   `json:"syncUserId"`
	SyncUsername          string   `json:"syncUsername"`
	DeviceName            string   `json:"deviceName"`
	AutoRelayClipboard    bool     `json:"autoRelayClipboard"`
	AutoPrefetchMaxMB     int      `json:"autoPrefetchMaxMB"`
	SyncFilesEnabled      bool     `json:"syncFilesEnabled"`
	MaxFileSyncSizeMB     int      `json:"maxFileSyncSizeMB"`
	AutoPrefetchFileMaxMB int      `json:"autoPrefetchFileMaxMB"`
	SyncSettingsEnabled   bool     `json:"syncSettingsEnabled"`
	AutoCheckUpdates      bool     `json:"autoCheckUpdates"`
}

func defaultDeviceName() string {
	if host, err := os.Hostname(); err == nil {
		if trimmed := strings.TrimSpace(host); trimmed != "" {
			return trimmed
		}
	}
	return "ClipGear Desktop"
}

func DefaultConfigForOS(goos string) AppConfig {
	globalSc := "Shift+Super+V"
	quickPhraseSc := "Shift+Super+K"
	prevTabSc := "Shift+Super+["
	nextTabSc := "Shift+Super+]"
	plainPasteSc := "Super+Enter"
	if goos == "windows" || goos == "linux" {
		globalSc = "Alt+Shift+V"
		quickPhraseSc = "Alt+Shift+K"
		prevTabSc = "Ctrl+Shift+["
		nextTabSc = "Ctrl+Shift+]"
		plainPasteSc = "Ctrl+Enter"
	}

	ignoredApps := []string{
		"com.apple.keychainaccess",
		"com.1password.1password",
		"com.bitwarden.desktop",
		"1password.exe",
		"bitwarden.exe",
		"keepassxc.exe",
		"keepass.exe",
	}
	if goos == "linux" {
		ignoredApps = append(ignoredApps,
			"1password",
			"bitwarden",
			"org.keepassxc.KeePassXC",
			"keepassxc",
			"org.gnome.seahorse.Application",
		)
	}

	return AppConfig{
		GlobalShortcut:        globalSc,
		QuickPhraseShortcut:   quickPhraseSc,
		ScratchpadShortcut:    "",
		PrevTabShortcut:       prevTabSc,
		NextTabShortcut:       nextTabSc,
		PlainPasteShortcut:    plainPasteSc,
		ScreenshotEnabled:     false,
		ScreenshotShortcut:    "",
		ColorPickerEnabled:    false,
		ColorPickerFormat:     model.ColorFormatHEX,
		ColorPickerShortcut:   "",
		KeepAwakeEnabled:       false,
		KeepAwakeMode:          model.KeepAwakeModeDisplay,
		KeepAwakeShortcut:      "",
		WindowMgmtEnabled:      false,
		WindowCenterWidthPct:   model.DefaultWindowCenterWidthPct,
		WindowCenterHeightPct:  model.DefaultWindowCenterHeightPct,
		WinMinimizeAllShortcut: "",
		WinMaximizeShortcut:    "",
		WinCenterShortcut:      "",
		WinPrevMonitorShortcut: "",
		WinNextMonitorShortcut: "",
		WinLeftHalfShortcut:    "",
		WinRightHalfShortcut:   "",
		WinTopHalfShortcut:     "",
		WinBottomHalfShortcut:  "",
		WinTopLeftShortcut:     "",
		WinTopRightShortcut:    "",
		WinBottomLeftShortcut:  "",
		WinBottomRightShortcut: "",
		ForcePopupInputSource:  false,
		PopupInputSourceID:    "",
		PopupPosition:         "tray",
		LaunchAtLogin:         false,
		MoveToTopOnPaste:      true,
		Theme:                 "system",
		PopupOpacity:          model.DefaultPanelOpacity,
		PhrasesOpacity:        model.DefaultPanelOpacity,
		ScratchpadOpacity:     model.DefaultPanelOpacity,
		PopupFontScale:        model.DefaultPanelFontScale,
		PhrasesFontScale:      model.DefaultPanelFontScale,
		ScratchpadFontScale:   model.DefaultPanelFontScale,
		PauseCapture:          false,
		RetentionDays:         0,
		MaxItems:              0,
		MaxBlobSizeMB:         50,
		MaxTextSizeMB:         5,
		IgnoreConcealed:     true,
		IgnoredAppBundleIDs: ignoredApps,
		DeviceID:              model.NewDeviceID(),
		SyncEnabled:           false,
		DeviceName:            defaultDeviceName(),
		AutoRelayClipboard:    false,
		AutoPrefetchMaxMB:     2,
		SyncFilesEnabled:      true,
		MaxFileSyncSizeMB:     20,
		AutoPrefetchFileMaxMB: 10,
		SyncSettingsEnabled:   true,
		AutoCheckUpdates:      true,
	}
}

func DefaultConfig() AppConfig {
	return DefaultConfigForOS(runtime.GOOS)
}

type Manager interface {
	Get() AppConfig
	Update(mutator func(*AppConfig) error) (AppConfig, error)
	Subscribe(listener func(oldCfg, newCfg AppConfig)) (unsubscribe func())
}

type FileManager struct {
	path      string
	mu        sync.RWMutex
	cfg       AppConfig
	nextSubID int
	subs      map[int]func(oldCfg, newCfg AppConfig)
}

var _ Manager = (*FileManager)(nil)

func NewFileManager(path string) (*FileManager, error) {
	m := &FileManager{
		path: path,
		cfg:  DefaultConfig(),
		subs: make(map[int]func(oldCfg, newCfg AppConfig)),
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := m.saveLocked(); err != nil {
			return nil, err
		}
		return m, nil
	}

	loaded := DefaultConfig()
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	var rawFields map[string]json.RawMessage
	if json.Unmarshal(raw, &rawFields) == nil {
		if _, hasQP := rawFields["quickPhraseShortcut"]; !hasQP && loaded.QuickPhraseShortcut != "" {
			if strings.EqualFold(loaded.QuickPhraseShortcut, loaded.GlobalShortcut) ||
				strings.EqualFold(loaded.QuickPhraseShortcut, loaded.ScratchpadShortcut) ||
				strings.EqualFold(loaded.QuickPhraseShortcut, loaded.ScreenshotShortcut) ||
				strings.EqualFold(loaded.QuickPhraseShortcut, loaded.ColorPickerShortcut) ||
				strings.EqualFold(loaded.QuickPhraseShortcut, loaded.KeepAwakeShortcut) {
				loaded.QuickPhraseShortcut = ""
			}
		}
	}
	normalizeConfig(&loaded)
	m.cfg = loaded
	if err := m.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func clampPanelSetting(val, defVal, minVal, maxVal int) int {
	if val <= 0 {
		return defVal
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func normalizeConfig(c *AppConfig) {
	c.GlobalShortcut = strings.TrimSpace(c.GlobalShortcut)
	c.QuickPhraseShortcut = strings.TrimSpace(c.QuickPhraseShortcut)
	c.ScratchpadShortcut = strings.TrimSpace(c.ScratchpadShortcut)
	c.PrevTabShortcut = strings.TrimSpace(c.PrevTabShortcut)
	c.NextTabShortcut = strings.TrimSpace(c.NextTabShortcut)
	c.PlainPasteShortcut = strings.TrimSpace(c.PlainPasteShortcut)
	c.ScreenshotShortcut = strings.TrimSpace(c.ScreenshotShortcut)
	c.ColorPickerShortcut = strings.TrimSpace(c.ColorPickerShortcut)
	switch strings.ToLower(strings.TrimSpace(c.ColorPickerFormat)) {
	case model.ColorFormatRGB:
		c.ColorPickerFormat = model.ColorFormatRGB
	case model.ColorFormatHSL:
		c.ColorPickerFormat = model.ColorFormatHSL
	default:
		c.ColorPickerFormat = model.ColorFormatHEX
	}
	c.KeepAwakeShortcut = strings.TrimSpace(c.KeepAwakeShortcut)
	if c.KeepAwakeMode != model.KeepAwakeModeDisplay && c.KeepAwakeMode != model.KeepAwakeModeSystem {
		c.KeepAwakeMode = model.KeepAwakeModeDisplay
	}
	if c.WindowCenterWidthPct <= 0 {
		c.WindowCenterWidthPct = model.DefaultWindowCenterWidthPct
	} else if c.WindowCenterWidthPct < model.MinWindowCenterPct {
		c.WindowCenterWidthPct = model.MinWindowCenterPct
	} else if c.WindowCenterWidthPct > model.MaxWindowCenterPct {
		c.WindowCenterWidthPct = model.MaxWindowCenterPct
	}
	if c.WindowCenterHeightPct <= 0 {
		c.WindowCenterHeightPct = model.DefaultWindowCenterHeightPct
	} else if c.WindowCenterHeightPct < model.MinWindowCenterPct {
		c.WindowCenterHeightPct = model.MinWindowCenterPct
	} else if c.WindowCenterHeightPct > model.MaxWindowCenterPct {
		c.WindowCenterHeightPct = model.MaxWindowCenterPct
	}
	c.WinMinimizeAllShortcut = strings.TrimSpace(c.WinMinimizeAllShortcut)
	c.WinMaximizeShortcut = strings.TrimSpace(c.WinMaximizeShortcut)
	c.WinCenterShortcut = strings.TrimSpace(c.WinCenterShortcut)
	c.WinPrevMonitorShortcut = strings.TrimSpace(c.WinPrevMonitorShortcut)
	c.WinNextMonitorShortcut = strings.TrimSpace(c.WinNextMonitorShortcut)
	c.WinLeftHalfShortcut = strings.TrimSpace(c.WinLeftHalfShortcut)
	c.WinRightHalfShortcut = strings.TrimSpace(c.WinRightHalfShortcut)
	c.WinTopHalfShortcut = strings.TrimSpace(c.WinTopHalfShortcut)
	c.WinBottomHalfShortcut = strings.TrimSpace(c.WinBottomHalfShortcut)
	c.WinTopLeftShortcut = strings.TrimSpace(c.WinTopLeftShortcut)
	c.WinTopRightShortcut = strings.TrimSpace(c.WinTopRightShortcut)
	c.WinBottomLeftShortcut = strings.TrimSpace(c.WinBottomLeftShortcut)
	c.WinBottomRightShortcut = strings.TrimSpace(c.WinBottomRightShortcut)
	c.PopupInputSourceID = strings.TrimSpace(c.PopupInputSourceID)
	if c.PopupPosition != "tray" && c.PopupPosition != "cursor" && c.PopupPosition != "center" {
		c.PopupPosition = "tray"
	}
	if !c.PopupCustomPos {
		c.PopupPosX = 0
		c.PopupPosY = 0
	}
	if !c.PhrasesCustomPos {
		c.PhrasesPosX = 0
		c.PhrasesPosY = 0
	}
	if !c.ScratchpadCustomPos {
		c.ScratchpadPosX = 0
		c.ScratchpadPosY = 0
	}
	if c.Theme != "system" && c.Theme != "light" && c.Theme != "dark" {
		c.Theme = "system"
	}
	c.PopupOpacity = clampPanelSetting(c.PopupOpacity, model.DefaultPanelOpacity, model.MinPanelOpacity, model.MaxPanelOpacity)
	c.PhrasesOpacity = clampPanelSetting(c.PhrasesOpacity, model.DefaultPanelOpacity, model.MinPanelOpacity, model.MaxPanelOpacity)
	c.ScratchpadOpacity = clampPanelSetting(c.ScratchpadOpacity, model.DefaultPanelOpacity, model.MinPanelOpacity, model.MaxPanelOpacity)
	c.PopupFontScale = clampPanelSetting(c.PopupFontScale, model.DefaultPanelFontScale, model.MinPanelFontScale, model.MaxPanelFontScale)
	c.PhrasesFontScale = clampPanelSetting(c.PhrasesFontScale, model.DefaultPanelFontScale, model.MinPanelFontScale, model.MaxPanelFontScale)
	c.ScratchpadFontScale = clampPanelSetting(c.ScratchpadFontScale, model.DefaultPanelFontScale, model.MinPanelFontScale, model.MaxPanelFontScale)
	if c.MaxBlobSizeMB <= 0 {
		c.MaxBlobSizeMB = 50
	}
	if c.MaxTextSizeMB <= 0 {
		c.MaxTextSizeMB = 5
	}
	if c.RetentionDays < 0 {
		c.RetentionDays = 0
	}
	if c.MaxItems < 0 {
		c.MaxItems = 0
	}
	if c.DeviceID == "" {
		c.DeviceID = model.NewDeviceID()
	}
	if c.IgnoredAppBundleIDs == nil {
		c.IgnoredAppBundleIDs = []string{}
	}
	c.DeviceName = strings.TrimSpace(c.DeviceName)
	if c.DeviceName == "" {
		c.DeviceName = defaultDeviceName()
	}
	c.SyncServerURL = strings.TrimSpace(c.SyncServerURL)
	c.SyncUserID = strings.TrimSpace(c.SyncUserID)
	c.SyncUsername = strings.TrimSpace(c.SyncUsername)
	if c.AutoPrefetchMaxMB < 0 {
		c.AutoPrefetchMaxMB = 2
	} else if c.AutoPrefetchMaxMB > 50 {
		c.AutoPrefetchMaxMB = 50
	}
	if c.MaxFileSyncSizeMB <= 0 {
		c.MaxFileSyncSizeMB = 20
	} else if c.MaxFileSyncSizeMB > 512 {
		c.MaxFileSyncSizeMB = 512
	}
	if c.AutoPrefetchFileMaxMB < 0 {
		c.AutoPrefetchFileMaxMB = 10
	} else if c.AutoPrefetchFileMaxMB > 512 {
		c.AutoPrefetchFileMaxMB = 512
	}
}

func cloneConfig(c AppConfig) AppConfig {
	c.IgnoredAppBundleIDs = slices.Clone(c.IgnoredAppBundleIDs)
	return c
}

// EqualExceptFloatingPanelPos reports whether two configs are identical apart from
// local floating window coordinates (Clipboard, Quick Phrases, and Scratchpad).
func (c AppConfig) EqualExceptFloatingPanelPos(other AppConfig) bool {
	if !slices.Equal(c.IgnoredAppBundleIDs, other.IgnoredAppBundleIDs) {
		return false
	}
	a := c
	b := other
	a.IgnoredAppBundleIDs = nil
	b.IgnoredAppBundleIDs = nil
	a.PopupCustomPos = false
	a.PopupPosX = 0
	a.PopupPosY = 0
	a.PhrasesCustomPos = false
	a.PhrasesPosX = 0
	a.PhrasesPosY = 0
	a.ScratchpadCustomPos = false
	a.ScratchpadPosX = 0
	a.ScratchpadPosY = 0
	b.PopupCustomPos = false
	b.PopupPosX = 0
	b.PopupPosY = 0
	b.PhrasesCustomPos = false
	b.PhrasesPosX = 0
	b.PhrasesPosY = 0
	b.ScratchpadCustomPos = false
	b.ScratchpadPosX = 0
	b.ScratchpadPosY = 0
	return reflect.DeepEqual(a, b)
}

// EqualExceptScratchpadPos reports whether two configs are identical apart from
// local scratchpad floating window coordinates.
func (c AppConfig) EqualExceptScratchpadPos(other AppConfig) bool {
	if !slices.Equal(c.IgnoredAppBundleIDs, other.IgnoredAppBundleIDs) {
		return false
	}
	a := c
	b := other
	a.IgnoredAppBundleIDs = nil
	b.IgnoredAppBundleIDs = nil
	a.ScratchpadCustomPos = false
	a.ScratchpadPosX = 0
	a.ScratchpadPosY = 0
	b.ScratchpadCustomPos = false
	b.ScratchpadPosX = 0
	b.ScratchpadPosY = 0
	return reflect.DeepEqual(a, b)
}

func NormalizeSettingsOSKey(goos string) string {
	switch goos {
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return "darwin"
	}
}

func (c AppConfig) ExtractSyncedSettings(goos string) (syncproto.CommonSyncedSettings, syncproto.OSSpecificSettings) {
	norm := cloneConfig(c)
	normalizeConfig(&norm)
	common := syncproto.CommonSyncedSettings{
		Theme:                 norm.Theme,
		PopupOpacity:          norm.PopupOpacity,
		PhrasesOpacity:        norm.PhrasesOpacity,
		ScratchpadOpacity:     norm.ScratchpadOpacity,
		PopupFontScale:        norm.PopupFontScale,
		PhrasesFontScale:      norm.PhrasesFontScale,
		ScratchpadFontScale:   norm.ScratchpadFontScale,
		PopupPosition:         norm.PopupPosition,
		MoveToTopOnPaste:      norm.MoveToTopOnPaste,
		ScreenshotEnabled:     norm.ScreenshotEnabled,
		ColorPickerEnabled:    norm.ColorPickerEnabled,
		ColorPickerFormat:     norm.ColorPickerFormat,
		KeepAwakeEnabled:      norm.KeepAwakeEnabled,
		KeepAwakeMode:         norm.KeepAwakeMode,
		WindowMgmtEnabled:     norm.WindowMgmtEnabled,
		WindowCenterWidthPct:  norm.WindowCenterWidthPct,
		WindowCenterHeightPct: norm.WindowCenterHeightPct,
		RetentionDays:         norm.RetentionDays,
		MaxItems:              norm.MaxItems,
		MaxBlobSizeMB:         norm.MaxBlobSizeMB,
		MaxTextSizeMB:         norm.MaxTextSizeMB,
		IgnoreConcealed:       norm.IgnoreConcealed,
		IgnoredAppBundleIDs:   slices.Clone(norm.IgnoredAppBundleIDs),
		AutoRelayClipboard:    norm.AutoRelayClipboard,
		AutoPrefetchMaxMB:     norm.AutoPrefetchMaxMB,
		SyncFilesEnabled:      norm.SyncFilesEnabled,
		MaxFileSyncSizeMB:     norm.MaxFileSyncSizeMB,
		AutoPrefetchFileMaxMB: norm.AutoPrefetchFileMaxMB,
		AutoCheckUpdates:      norm.AutoCheckUpdates,
	}
	osPart := syncproto.OSSpecificSettings{
		GlobalShortcut:         norm.GlobalShortcut,
		QuickPhraseShortcut:    norm.QuickPhraseShortcut,
		ScratchpadShortcut:     norm.ScratchpadShortcut,
		ScreenshotShortcut:     norm.ScreenshotShortcut,
		ColorPickerShortcut:    norm.ColorPickerShortcut,
		KeepAwakeShortcut:      norm.KeepAwakeShortcut,
		WinMinimizeAllShortcut: norm.WinMinimizeAllShortcut,
		WinMaximizeShortcut:    norm.WinMaximizeShortcut,
		WinCenterShortcut:      norm.WinCenterShortcut,
		WinPrevMonitorShortcut: norm.WinPrevMonitorShortcut,
		WinNextMonitorShortcut: norm.WinNextMonitorShortcut,
		WinLeftHalfShortcut:    norm.WinLeftHalfShortcut,
		WinRightHalfShortcut:   norm.WinRightHalfShortcut,
		WinTopHalfShortcut:     norm.WinTopHalfShortcut,
		WinBottomHalfShortcut:  norm.WinBottomHalfShortcut,
		WinTopLeftShortcut:     norm.WinTopLeftShortcut,
		WinTopRightShortcut:    norm.WinTopRightShortcut,
		WinBottomLeftShortcut:  norm.WinBottomLeftShortcut,
		WinBottomRightShortcut: norm.WinBottomRightShortcut,
		PlainPasteShortcut:     norm.PlainPasteShortcut,
		PrevTabShortcut:        norm.PrevTabShortcut,
		NextTabShortcut:        norm.NextTabShortcut,
		ForcePopupInputSource:  norm.ForcePopupInputSource,
		PopupInputSourceID:     norm.PopupInputSourceID,
	}
	return common, osPart
}

func EqualSyncedSettingsForOS(a, b AppConfig, goos string) bool {
	ca, oa := a.ExtractSyncedSettings(goos)
	cb, ob := b.ExtractSyncedSettings(goos)
	if oa != ob {
		return false
	}
	return ca.Theme == cb.Theme &&
		ca.PopupOpacity == cb.PopupOpacity &&
		ca.PhrasesOpacity == cb.PhrasesOpacity &&
		ca.ScratchpadOpacity == cb.ScratchpadOpacity &&
		ca.PopupFontScale == cb.PopupFontScale &&
		ca.PhrasesFontScale == cb.PhrasesFontScale &&
		ca.ScratchpadFontScale == cb.ScratchpadFontScale &&
		ca.PopupPosition == cb.PopupPosition &&
		ca.MoveToTopOnPaste == cb.MoveToTopOnPaste &&
		ca.ScreenshotEnabled == cb.ScreenshotEnabled &&
		ca.ColorPickerEnabled == cb.ColorPickerEnabled &&
		ca.ColorPickerFormat == cb.ColorPickerFormat &&
		ca.KeepAwakeEnabled == cb.KeepAwakeEnabled &&
		ca.KeepAwakeMode == cb.KeepAwakeMode &&
		ca.WindowMgmtEnabled == cb.WindowMgmtEnabled &&
		ca.WindowCenterWidthPct == cb.WindowCenterWidthPct &&
		ca.WindowCenterHeightPct == cb.WindowCenterHeightPct &&
		ca.RetentionDays == cb.RetentionDays &&
		ca.MaxItems == cb.MaxItems &&
		ca.MaxBlobSizeMB == cb.MaxBlobSizeMB &&
		ca.MaxTextSizeMB == cb.MaxTextSizeMB &&
		ca.IgnoreConcealed == cb.IgnoreConcealed &&
		slices.Equal(ca.IgnoredAppBundleIDs, cb.IgnoredAppBundleIDs) &&
		ca.AutoRelayClipboard == cb.AutoRelayClipboard &&
		ca.AutoPrefetchMaxMB == cb.AutoPrefetchMaxMB &&
		ca.SyncFilesEnabled == cb.SyncFilesEnabled &&
		ca.MaxFileSyncSizeMB == cb.MaxFileSyncSizeMB &&
		ca.AutoPrefetchFileMaxMB == cb.AutoPrefetchFileMaxMB &&
		ca.AutoCheckUpdates == cb.AutoCheckUpdates
}

func (c *AppConfig) ApplySyncedSettings(p syncproto.UserSettingsPayload, goos string) {
	c.Theme = p.Common.Theme
	if p.Common.PopupOpacity > 0 {
		c.PopupOpacity = p.Common.PopupOpacity
	}
	if p.Common.PhrasesOpacity > 0 {
		c.PhrasesOpacity = p.Common.PhrasesOpacity
	}
	if p.Common.ScratchpadOpacity > 0 {
		c.ScratchpadOpacity = p.Common.ScratchpadOpacity
	}
	if p.Common.PopupFontScale > 0 {
		c.PopupFontScale = p.Common.PopupFontScale
	}
	if p.Common.PhrasesFontScale > 0 {
		c.PhrasesFontScale = p.Common.PhrasesFontScale
	}
	if p.Common.ScratchpadFontScale > 0 {
		c.ScratchpadFontScale = p.Common.ScratchpadFontScale
	}
	c.PopupPosition = p.Common.PopupPosition
	c.MoveToTopOnPaste = p.Common.MoveToTopOnPaste
	c.ScreenshotEnabled = p.Common.ScreenshotEnabled
	c.ColorPickerEnabled = p.Common.ColorPickerEnabled
	if strings.TrimSpace(p.Common.ColorPickerFormat) != "" {
		c.ColorPickerFormat = p.Common.ColorPickerFormat
	}
	c.KeepAwakeEnabled = p.Common.KeepAwakeEnabled
	c.KeepAwakeMode = p.Common.KeepAwakeMode
	c.WindowMgmtEnabled = p.Common.WindowMgmtEnabled
	if p.Common.WindowCenterWidthPct > 0 {
		c.WindowCenterWidthPct = p.Common.WindowCenterWidthPct
	}
	if p.Common.WindowCenterHeightPct > 0 {
		c.WindowCenterHeightPct = p.Common.WindowCenterHeightPct
	}
	c.RetentionDays = p.Common.RetentionDays
	c.MaxItems = p.Common.MaxItems
	c.MaxBlobSizeMB = p.Common.MaxBlobSizeMB
	c.MaxTextSizeMB = p.Common.MaxTextSizeMB
	c.IgnoreConcealed = p.Common.IgnoreConcealed
	if p.Common.IgnoredAppBundleIDs != nil {
		c.IgnoredAppBundleIDs = slices.Clone(p.Common.IgnoredAppBundleIDs)
	} else {
		c.IgnoredAppBundleIDs = []string{}
	}
	c.AutoRelayClipboard = p.Common.AutoRelayClipboard
	c.AutoPrefetchMaxMB = p.Common.AutoPrefetchMaxMB
	c.SyncFilesEnabled = p.Common.SyncFilesEnabled
	c.MaxFileSyncSizeMB = p.Common.MaxFileSyncSizeMB
	c.AutoPrefetchFileMaxMB = p.Common.AutoPrefetchFileMaxMB
	c.AutoCheckUpdates = p.Common.AutoCheckUpdates

	osKey := NormalizeSettingsOSKey(goos)
	if osPart, ok := p.ByOS[osKey]; ok {
		c.GlobalShortcut = osPart.GlobalShortcut
		c.QuickPhraseShortcut = osPart.QuickPhraseShortcut
		c.ScratchpadShortcut = osPart.ScratchpadShortcut
		c.ScreenshotShortcut = osPart.ScreenshotShortcut
		c.ColorPickerShortcut = osPart.ColorPickerShortcut
		c.KeepAwakeShortcut = osPart.KeepAwakeShortcut
		c.WinMinimizeAllShortcut = osPart.WinMinimizeAllShortcut
		c.WinMaximizeShortcut = osPart.WinMaximizeShortcut
		c.WinCenterShortcut = osPart.WinCenterShortcut
		c.WinPrevMonitorShortcut = osPart.WinPrevMonitorShortcut
		c.WinNextMonitorShortcut = osPart.WinNextMonitorShortcut
		c.WinLeftHalfShortcut = osPart.WinLeftHalfShortcut
		c.WinRightHalfShortcut = osPart.WinRightHalfShortcut
		c.WinTopHalfShortcut = osPart.WinTopHalfShortcut
		c.WinBottomHalfShortcut = osPart.WinBottomHalfShortcut
		c.WinTopLeftShortcut = osPart.WinTopLeftShortcut
		c.WinTopRightShortcut = osPart.WinTopRightShortcut
		c.WinBottomLeftShortcut = osPart.WinBottomLeftShortcut
		c.WinBottomRightShortcut = osPart.WinBottomRightShortcut
		c.PlainPasteShortcut = osPart.PlainPasteShortcut
		c.PrevTabShortcut = osPart.PrevTabShortcut
		c.NextTabShortcut = osPart.NextTabShortcut
		c.ForcePopupInputSource = osPart.ForcePopupInputSource
		c.PopupInputSourceID = osPart.PopupInputSourceID
	}
	normalizeConfig(c)
}

func (m *FileManager) Get() AppConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}

func (m *FileManager) Update(mutator func(*AppConfig) error) (AppConfig, error) {
	m.mu.Lock()
	oldCfg := cloneConfig(m.cfg)
	nextCfg := cloneConfig(m.cfg)
	if err := mutator(&nextCfg); err != nil {
		m.mu.Unlock()
		return oldCfg, err
	}
	normalizeConfig(&nextCfg)
	m.cfg = nextCfg
	if err := m.saveLocked(); err != nil {
		m.cfg = oldCfg
		m.mu.Unlock()
		return oldCfg, err
	}

	listeners := make([]func(AppConfig, AppConfig), 0, len(m.subs))
	for _, fn := range m.subs {
		listeners = append(listeners, fn)
	}
	m.mu.Unlock()

	for _, fn := range listeners {
		fn(cloneConfig(oldCfg), cloneConfig(nextCfg))
	}
	return cloneConfig(nextCfg), nil
}

func (m *FileManager) Subscribe(listener func(oldCfg, newCfg AppConfig)) func() {
	if listener == nil {
		return func() {}
	}
	m.mu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subs[id] = listener
	m.mu.Unlock()

	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *FileManager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return fmt.Errorf("mkdir config dir: %w", err)
	}
	data, err := json.MarshalIndent(m.cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmpPath := m.path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 6
	}
	var renameErr error
	for i := 0; i < attempts; i++ {
		if renameErr = os.Rename(tmpPath, m.path); renameErr == nil {
			return nil
		}
		if i+1 < attempts && isTransientConfigLockErr(renameErr) {
			time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
			continue
		}
		break
	}
	_ = os.Remove(tmpPath)
	return fmt.Errorf("rename config: %w", renameErr)
}

func isTransientConfigLockErr(err error) bool {
	if runtime.GOOS != "windows" || err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == 5 || errno == 32 || errno == 33
	}
	return false
}
