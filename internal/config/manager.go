package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"clipgear/pkg/model"
)

type AppConfig struct {
	GlobalShortcut      string   `json:"globalShortcut"`
	PrevTabShortcut     string   `json:"prevTabShortcut"`
	NextTabShortcut     string   `json:"nextTabShortcut"`
	PlainPasteShortcut  string   `json:"plainPasteShortcut"`
	ScreenshotEnabled     bool     `json:"screenshotEnabled"`
	ScreenshotShortcut    string   `json:"screenshotShortcut"`
	KeepAwakeEnabled      bool     `json:"keepAwakeEnabled"`
	KeepAwakeMode         string   `json:"keepAwakeMode"`
	KeepAwakeShortcut     string   `json:"keepAwakeShortcut"`
	ForcePopupInputSource bool     `json:"forcePopupInputSource"`
	PopupInputSourceID    string   `json:"popupInputSourceId"`
	PopupPosition         string   `json:"popupPosition"`
	LaunchAtLogin       bool     `json:"launchAtLogin"`
	MoveToTopOnPaste    bool     `json:"moveToTopOnPaste"`
	Theme               string   `json:"theme"`
	PauseCapture        bool     `json:"pauseCapture"`
	RetentionDays       int      `json:"retentionDays"`
	MaxItems            int      `json:"maxItems"`
	MaxBlobSizeMB       int      `json:"maxBlobSizeMB"`
	MaxTextSizeMB       int      `json:"maxTextSizeMB"`
	IgnoreConcealed     bool     `json:"ignoreConcealed"`
	IgnoredAppBundleIDs []string `json:"ignoredAppBundleIDs"`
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
	prevTabSc := "Shift+Super+["
	nextTabSc := "Shift+Super+]"
	plainPasteSc := "Super+Enter"
	if goos == "windows" {
		globalSc = "Alt+Shift+V"
		prevTabSc = "Ctrl+Shift+["
		nextTabSc = "Ctrl+Shift+]"
		plainPasteSc = "Ctrl+Enter"
	}

	return AppConfig{
		GlobalShortcut:     globalSc,
		PrevTabShortcut:    prevTabSc,
		NextTabShortcut:    nextTabSc,
		PlainPasteShortcut: plainPasteSc,
		ScreenshotEnabled:     false,
		ScreenshotShortcut:    "",
		KeepAwakeEnabled:      false,
		KeepAwakeMode:         model.KeepAwakeModeDisplay,
		KeepAwakeShortcut:     "",
		ForcePopupInputSource: false,
		PopupInputSourceID:    "",
		PopupPosition:         "tray",
		LaunchAtLogin:      false,
		MoveToTopOnPaste:   true,
		Theme:              "system",
		PauseCapture:       false,
		RetentionDays:      0,
		MaxItems:           0,
		MaxBlobSizeMB:      50,
		MaxTextSizeMB:      5,
		IgnoreConcealed:    true,
		IgnoredAppBundleIDs: []string{
			"com.apple.keychainaccess",
			"com.1password.1password",
			"com.bitwarden.desktop",
			"1password.exe",
			"bitwarden.exe",
			"keepassxc.exe",
			"keepass.exe",
		},
		DeviceID:              model.NewDeviceID(),
		SyncEnabled:           false,
		DeviceName:            defaultDeviceName(),
		AutoRelayClipboard:    false,
		AutoPrefetchMaxMB:     2,
		SyncFilesEnabled:      true,
		MaxFileSyncSizeMB:     20,
		AutoPrefetchFileMaxMB: 10,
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
	normalizeConfig(&loaded)
	m.cfg = loaded
	if err := m.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func normalizeConfig(c *AppConfig) {
	c.GlobalShortcut = strings.TrimSpace(c.GlobalShortcut)
	c.PrevTabShortcut = strings.TrimSpace(c.PrevTabShortcut)
	c.NextTabShortcut = strings.TrimSpace(c.NextTabShortcut)
	c.PlainPasteShortcut = strings.TrimSpace(c.PlainPasteShortcut)
	c.ScreenshotShortcut = strings.TrimSpace(c.ScreenshotShortcut)
	c.KeepAwakeShortcut = strings.TrimSpace(c.KeepAwakeShortcut)
	if c.KeepAwakeMode != model.KeepAwakeModeDisplay && c.KeepAwakeMode != model.KeepAwakeModeSystem {
		c.KeepAwakeMode = model.KeepAwakeModeDisplay
	}
	c.PopupInputSourceID = strings.TrimSpace(c.PopupInputSourceID)
	if c.PopupPosition != "tray" && c.PopupPosition != "cursor" && c.PopupPosition != "center" {
		c.PopupPosition = "tray"
	}
	if c.Theme != "system" && c.Theme != "light" && c.Theme != "dark" {
		c.Theme = "system"
	}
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
