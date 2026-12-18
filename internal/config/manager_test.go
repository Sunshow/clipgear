package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"clipgear/internal/config"
	"clipgear/pkg/syncproto"
)

var _ config.Manager = (*config.FileManager)(nil)

func TestResolveDataPaths_EnvOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CLIPGEAR_DATA_DIR", tmp)

	paths, err := config.ResolveDataPaths()
	if err != nil {
		t.Fatalf("ResolveDataPaths() error = %v", err)
	}
	if paths.Root != tmp {
		t.Fatalf("expected Root=%q, got %q", tmp, paths.Root)
	}
	if paths.DBPath != filepath.Join(tmp, "clipgear.db") {
		t.Fatalf("expected DBPath=%q, got %q", filepath.Join(tmp, "clipgear.db"), paths.DBPath)
	}
	if paths.ConfigPath != filepath.Join(tmp, "config.json") {
		t.Fatalf("expected ConfigPath=%q, got %q", filepath.Join(tmp, "config.json"), paths.ConfigPath)
	}
	for _, dir := range []string{paths.BlobsDir, paths.ThumbsDir, paths.IconsDir, paths.StagedFilesDir, paths.LogsDir} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			t.Fatalf("expected subdir %q to exist, err=%v", dir, err)
		}
	}
}

func TestResolveDataPaths_DefaultUserConfigDir(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("CLIPGEAR_DATA_DIR", "   ")
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", tmpHome)
	t.Setenv("APPDATA", tmpHome)

	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("os.UserConfigDir() error = %v", err)
	}

	paths, err := config.ResolveDataPaths()
	if err != nil {
		t.Fatalf("ResolveDataPaths() error = %v", err)
	}
	wantRoot := filepath.Join(base, "ClipGear")
	if paths.Root != wantRoot {
		t.Fatalf("expected Root=%q, got %q", wantRoot, paths.Root)
	}
}

func TestFileManager_MalformedJSON(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte("{broken json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := config.NewFileManager(cfgPath); err == nil {
		t.Fatal("expected error for malformed JSON config, got nil")
	}
}

func TestFileManager_DefaultsPersistenceAndSubscribe(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}

	def := config.DefaultConfig()
	got := mgr.Get()
	if !got.AutoCheckUpdates || got.GlobalShortcut != def.GlobalShortcut || got.PrevTabShortcut != def.PrevTabShortcut || got.NextTabShortcut != def.NextTabShortcut || got.PlainPasteShortcut != def.PlainPasteShortcut || got.MaxBlobSizeMB != 50 || got.DeviceID == "" {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	macDef := config.DefaultConfigForOS("darwin")
	if macDef.GlobalShortcut != "Shift+Super+V" || macDef.PlainPasteShortcut != "Super+Enter" || macDef.PrevTabShortcut != "Shift+Super+[" || macDef.NextTabShortcut != "Shift+Super+]" || macDef.ScreenshotEnabled || macDef.ScreenshotShortcut != "" || macDef.KeepAwakeEnabled || macDef.KeepAwakeMode != "display" || macDef.KeepAwakeShortcut != "" || macDef.ForcePopupInputSource || macDef.PopupInputSourceID != "" {
		t.Fatalf("unexpected darwin defaults: %+v", macDef)
	}
	winDef := config.DefaultConfigForOS("windows")
	if winDef.GlobalShortcut != "Alt+Shift+V" || winDef.PlainPasteShortcut != "Ctrl+Enter" || winDef.PrevTabShortcut != "Ctrl+Shift+[" || winDef.NextTabShortcut != "Ctrl+Shift+]" || winDef.ScreenshotEnabled || winDef.ScreenshotShortcut != "" || winDef.KeepAwakeEnabled || winDef.KeepAwakeMode != "display" || winDef.KeepAwakeShortcut != "" || winDef.ForcePopupInputSource || winDef.PopupInputSourceID != "" {
		t.Fatalf("unexpected windows defaults: %+v", winDef)
	}

	var notified atomic.Int32
	unsub := mgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
		if !oldCfg.PauseCapture && newCfg.PauseCapture {
			notified.Add(1)
		}
	})
	defer unsub()

	updated, err := mgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = true
		c.RetentionDays = 30
		return nil
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !updated.PauseCapture || notified.Load() != 1 {
		t.Fatalf("expected PauseCapture=true and listener called once, got notified=%d", notified.Load())
	}

	// 重新加载验证磁盘持久化且 DeviceID 保持稳定
	mgr2, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("reload NewFileManager() error = %v", err)
	}
	reloaded := mgr2.Get()
	if reloaded.DeviceID != got.DeviceID || reloaded.RetentionDays != 30 || !reloaded.PauseCapture {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}

func TestFileManager_NormalizeRollbackUnsubscribeAndCloneIsolation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "nested", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	// Write partial/invalid fields to verify normalization on load
	raw := `{"popupPosition":"invalid","theme":"neon","keepAwakeMode":"bogus","maxBlobSizeMB":-1,"maxTextSizeMB":0,"retentionDays":-5,"maxItems":-10,"deviceId":"","ignoredAppBundleIDs":null}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}

	got := mgr.Get()
	if got.PopupPosition != "tray" || got.Theme != "system" || got.KeepAwakeMode != "display" || got.MaxBlobSizeMB != 50 || got.MaxTextSizeMB != 5 {
		t.Fatalf("normalization failed: %+v", got)
	}
	if got.RetentionDays != 0 || got.MaxItems != 0 || got.DeviceID == "" || got.IgnoredAppBundleIDs == nil {
		t.Fatalf("normalization failed on bounds/deviceId/slice: %+v", got)
	}

	// Mutating returned slice must not mutate internal state
	got.IgnoredAppBundleIDs = append(got.IgnoredAppBundleIDs, "com.example.mutated")
	if len(mgr.Get().IgnoredAppBundleIDs) != 0 {
		t.Fatalf("expected slice clone isolation, got %v", mgr.Get().IgnoredAppBundleIDs)
	}

	var calls atomic.Int32
	unsub := mgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
		calls.Add(1)
	})

	// Mutator returning error must roll back and not notify listeners
	wantErr := errors.New("shortcut conflict")
	_, err = mgr.Update(func(c *config.AppConfig) error {
		c.Theme = "dark"
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
	if mgr.Get().Theme != "system" || calls.Load() != 0 {
		t.Fatalf("expected rollback and 0 notifications, got theme=%q calls=%d", mgr.Get().Theme, calls.Load())
	}

	// Unsubscribe must stop future notifications
	unsub()
	if _, err := mgr.Update(func(c *config.AppConfig) error {
		c.Theme = "dark"
		return nil
	}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected unsubscribed listener not to be called, got %d", calls.Load())
	}
}

func TestFileManager_ConcurrentAccess(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				unsub := mgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
					_ = mgr.Get()
				})
				_, _ = mgr.Update(func(c *config.AppConfig) error {
					c.MaxItems = worker*100 + j
					return nil
				})
				_ = mgr.Get()
				unsub()
			}
		}(i)
	}
	wg.Wait()
}

func TestFileManager_SyncConfigDefaultsAndNormalization(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}

	got := mgr.Get()
	if got.SyncEnabled {
		t.Fatalf("expected SyncEnabled=false by default, got true")
	}
	if got.AutoRelayClipboard {
		t.Fatalf("expected AutoRelayClipboard=false by default, got true")
	}
	if got.AutoPrefetchMaxMB != 2 {
		t.Fatalf("expected AutoPrefetchMaxMB=2 by default, got %d", got.AutoPrefetchMaxMB)
	}
	if strings.TrimSpace(got.DeviceName) == "" {
		t.Fatalf("expected non-empty default DeviceName, got %q", got.DeviceName)
	}
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		if got.DeviceName != strings.TrimSpace(host) {
			t.Fatalf("expected default DeviceName=%q, got %q", strings.TrimSpace(host), got.DeviceName)
		}
	}

	// 1. 旧版 JSON 缺失同步相关字段时，AutoPrefetchMaxMB 默认解码为 2，DeviceName 自动回填主机名
	legacyPath := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(legacyPath, []byte(`{"globalShortcut":"Shift+Super+V","popupPosition":"tray"}`), 0o600); err != nil {
		t.Fatalf("WriteFile(legacy) error = %v", err)
	}
	legacyMgr, err := config.NewFileManager(legacyPath)
	if err != nil {
		t.Fatalf("NewFileManager(legacy) error = %v", err)
	}
	legacyCfg := legacyMgr.Get()
	if legacyCfg.SyncEnabled || legacyCfg.AutoRelayClipboard || legacyCfg.AutoPrefetchMaxMB != 2 || strings.TrimSpace(legacyCfg.DeviceName) == "" {
		t.Fatalf("unexpected legacy decoded config: %+v", legacyCfg)
	}
	def := config.DefaultConfig()
	if legacyCfg.PrevTabShortcut != def.PrevTabShortcut || legacyCfg.NextTabShortcut != def.NextTabShortcut || legacyCfg.PlainPasteShortcut != def.PlainPasteShortcut {
		t.Fatalf("expected legacy config to backfill new shortcut defaults, got %+v", legacyCfg)
	}

	// 1b. 显式清空快捷键 ("") 应保留为空而非被默认值覆盖
	clearedScPath := filepath.Join(t.TempDir(), "cleared_sc.json")
	if err := os.WriteFile(clearedScPath, []byte(`{"prevTabShortcut":"","plainPasteShortcut":"   "}`), 0o600); err != nil {
		t.Fatalf("WriteFile(cleared_sc) error = %v", err)
	}
	clearedScMgr, err := config.NewFileManager(clearedScPath)
	if err != nil {
		t.Fatalf("NewFileManager(cleared_sc) error = %v", err)
	}
	clearedScCfg := clearedScMgr.Get()
	if clearedScCfg.PrevTabShortcut != "" || clearedScCfg.PlainPasteShortcut != "" || clearedScCfg.NextTabShortcut != def.NextTabShortcut {
		t.Fatalf("expected explicit empty shortcuts preserved, got %+v", clearedScCfg)
	}

	// 2. 显式设为 0 保持 0（仅自动拉取缩略图）
	zeroPath := filepath.Join(t.TempDir(), "zero.json")
	if err := os.WriteFile(zeroPath, []byte(`{"autoPrefetchMaxMB":0,"deviceName":"   "}`), 0o600); err != nil {
		t.Fatalf("WriteFile(zero) error = %v", err)
	}
	zeroMgr, err := config.NewFileManager(zeroPath)
	if err != nil {
		t.Fatalf("NewFileManager(zero) error = %v", err)
	}
	zeroCfg := zeroMgr.Get()
	if zeroCfg.AutoPrefetchMaxMB != 0 {
		t.Fatalf("expected explicit AutoPrefetchMaxMB=0 preserved, got %d", zeroCfg.AutoPrefetchMaxMB)
	}
	if strings.TrimSpace(zeroCfg.DeviceName) == "" {
		t.Fatalf("expected empty DeviceName backfilled with hostname, got %q", zeroCfg.DeviceName)
	}

	// 3. < 0 修正为 2，> 50 钳制为 50
	updated, err := zeroMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = -3
		c.DeviceName = ""
		return nil
	})
	if err != nil {
		t.Fatalf("Update(<0) error = %v", err)
	}
	if updated.AutoPrefetchMaxMB != 2 || strings.TrimSpace(updated.DeviceName) == "" {
		t.Fatalf("expected AutoPrefetchMaxMB=2 and non-empty DeviceName, got %+v", updated)
	}

	updated, err = zeroMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = 120
		c.SyncEnabled = true
		c.SyncServerURL = "https://sync.example.com"
		c.SyncUserID = "u-123"
		c.SyncUsername = "alice"
		c.AutoRelayClipboard = true
		c.DeviceName = "Work MacBook"
		return nil
	})
	if err != nil {
		t.Fatalf("Update(>50) error = %v", err)
	}
	if updated.AutoPrefetchMaxMB != 50 {
		t.Fatalf("expected AutoPrefetchMaxMB clamped to 50, got %d", updated.AutoPrefetchMaxMB)
	}
	if !updated.SyncEnabled || !updated.AutoRelayClipboard || updated.SyncServerURL != "https://sync.example.com" || updated.SyncUserID != "u-123" || updated.SyncUsername != "alice" || updated.DeviceName != "Work MacBook" {
		t.Fatalf("unexpected updated sync fields: %+v", updated)
	}

	// 4. 文件同步默认配置与显式关闭 / 0 MB 按需预下载 / 越界钳制
	if !updated.SyncFilesEnabled || updated.MaxFileSyncSizeMB != 20 || updated.AutoPrefetchFileMaxMB != 10 {
		t.Fatalf("expected default SyncFilesEnabled=true MaxFileSyncSizeMB=20 AutoPrefetchFileMaxMB=10, got %+v", updated)
	}
	fileCustomPath := filepath.Join(t.TempDir(), "file_sync.json")
	if err := os.WriteFile(fileCustomPath, []byte(`{"syncFilesEnabled":false,"maxFileSyncSizeMB":0,"autoPrefetchFileMaxMB":0}`), 0o600); err != nil {
		t.Fatalf("WriteFile(file_sync) error = %v", err)
	}
	fileMgr, err := config.NewFileManager(fileCustomPath)
	if err != nil {
		t.Fatalf("NewFileManager(file_sync) error = %v", err)
	}
	fileCfg := fileMgr.Get()
	if fileCfg.SyncFilesEnabled || fileCfg.MaxFileSyncSizeMB != 20 || fileCfg.AutoPrefetchFileMaxMB != 0 {
		t.Fatalf("expected SyncFilesEnabled=false, MaxFileSyncSizeMB->20, AutoPrefetchFileMaxMB=0 preserved, got %+v", fileCfg)
	}
	clampedFileCfg, err := fileMgr.Update(func(c *config.AppConfig) error {
		c.SyncFilesEnabled = true
		c.MaxFileSyncSizeMB = 9999
		c.AutoPrefetchFileMaxMB = -5
		return nil
	})
	if err != nil {
		t.Fatalf("Update(clampedFileCfg) error = %v", err)
	}
	if !clampedFileCfg.SyncFilesEnabled || clampedFileCfg.MaxFileSyncSizeMB != 512 || clampedFileCfg.AutoPrefetchFileMaxMB != 10 {
		t.Fatalf("expected MaxFileSyncSizeMB=512 and AutoPrefetchFileMaxMB=10, got %+v", clampedFileCfg)
	}
}

func TestSyncedSettingsExtractApplyAndOSIsolation(t *testing.T) {
	macCfg := config.DefaultConfigForOS("darwin")
	macCfg.Theme = "dark"
	macCfg.PopupPosition = "cursor"
	macCfg.QuickPhraseShortcut = "Shift+Super+J"
	macCfg.LaunchAtLogin = true
	macCfg.PauseCapture = true
	macCfg.DeviceName = "MacBook Pro"

	common, macOSPart := macCfg.ExtractSyncedSettings("darwin")
	if macOSPart.QuickPhraseShortcut != "Shift+Super+J" || common.Theme != "dark" {
		t.Fatalf("unexpected extracted settings: common=%+v os=%+v", common, macOSPart)
	}

	// Changing local-only fields must NOT change EqualSyncedSettingsForOS
	macLocalChanged := macCfg
	macLocalChanged.PauseCapture = false
	macLocalChanged.LaunchAtLogin = false
	macLocalChanged.DeviceName = "Renamed Mac"
	macLocalChanged.SyncEnabled = true
	macLocalChanged.PopupCustomPos = true
	macLocalChanged.PopupPosX = 320
	macLocalChanged.PopupPosY = 140
	macLocalChanged.PhrasesCustomPos = true
	macLocalChanged.PhrasesPosX = 640
	macLocalChanged.PhrasesPosY = 260
	macLocalChanged.ScratchpadCustomPos = true
	macLocalChanged.ScratchpadPosX = 480
	macLocalChanged.ScratchpadPosY = 220
	if !config.EqualSyncedSettingsForOS(macCfg, macLocalChanged, "darwin") {
		t.Fatal("expected EqualSyncedSettingsForOS=true when only local-only fields differ")
	}
	onlyPosChanged := macCfg
	onlyPosChanged.ScratchpadCustomPos = true
	onlyPosChanged.ScratchpadPosX = 480
	onlyPosChanged.ScratchpadPosY = 220
	if !macCfg.EqualExceptScratchpadPos(onlyPosChanged) {
		t.Fatal("expected EqualExceptScratchpadPos=true when only scratchpad coordinates differ")
	}
	allPanelsPosChanged := macCfg
	allPanelsPosChanged.PopupCustomPos = true
	allPanelsPosChanged.PopupPosX = 320
	allPanelsPosChanged.PopupPosY = 140
	allPanelsPosChanged.PhrasesCustomPos = true
	allPanelsPosChanged.PhrasesPosX = 640
	allPanelsPosChanged.PhrasesPosY = 260
	allPanelsPosChanged.ScratchpadCustomPos = true
	allPanelsPosChanged.ScratchpadPosX = 480
	allPanelsPosChanged.ScratchpadPosY = 220
	if !macCfg.EqualExceptFloatingPanelPos(allPanelsPosChanged) {
		t.Fatal("expected EqualExceptFloatingPanelPos=true when only floating panel coordinates differ")
	}
	if macCfg.EqualExceptFloatingPanelPos(macLocalChanged) {
		t.Fatal("expected EqualExceptFloatingPanelPos=false when other local settings also differ")
	}
	if macCfg.EqualExceptScratchpadPos(macLocalChanged) {
		t.Fatal("expected EqualExceptScratchpadPos=false when other local settings also differ")
	}

	// Applying darwin-only payload onto a Windows config must apply Common but preserve Windows shortcuts!
	winCfg := config.DefaultConfigForOS("windows")
	winCfg.LaunchAtLogin = false
	winCfg.DeviceName = "Win Workstation"
	payload := syncproto.UserSettingsPayload{
		Common: common,
		ByOS: map[string]syncproto.OSSpecificSettings{
			"darwin": macOSPart,
		},
	}
	winCfg.ApplySyncedSettings(payload, "windows")
	if winCfg.Theme != "dark" || winCfg.PopupPosition != "cursor" {
		t.Fatalf("expected Common settings applied to windows, got %+v", winCfg)
	}
	if winCfg.GlobalShortcut != "Alt+Shift+V" || winCfg.QuickPhraseShortcut != "Alt+Shift+K" {
		t.Fatalf("expected Windows shortcuts preserved when darwin branch applied, got %+v", winCfg)
	}
	if winCfg.LaunchAtLogin || winCfg.PauseCapture || winCfg.DeviceName != "Win Workstation" {
		t.Fatalf("expected local-only fields preserved, got %+v", winCfg)
	}

	// Verify Linux settings sync branch ("linux") is isolated from both darwin and windows
	if gotKey := config.NormalizeSettingsOSKey("linux"); gotKey != "linux" {
		t.Fatalf("NormalizeSettingsOSKey(linux) = %q, want linux", gotKey)
	}
	linuxCfg := config.DefaultConfigForOS("linux")
	if linuxCfg.GlobalShortcut != "Alt+Shift+V" || linuxCfg.PlainPasteShortcut != "Ctrl+Enter" {
		t.Fatalf("unexpected linux default shortcuts: %+v", linuxCfg)
	}
	linuxCfg.GlobalShortcut = "Shift+Super+V"
	linuxCfg.PopupInputSourceID = "fcitx:en"
	_, linuxOSPart := linuxCfg.ExtractSyncedSettings("linux")

	triPayload := syncproto.UserSettingsPayload{
		Common: common,
		ByOS: map[string]syncproto.OSSpecificSettings{
			"darwin": macOSPart,
			"linux":  linuxOSPart,
		},
	}
	freshLinux := config.DefaultConfigForOS("linux")
	freshLinux.ApplySyncedSettings(triPayload, "linux")
	if freshLinux.GlobalShortcut != "Shift+Super+V" || freshLinux.PopupInputSourceID != "fcitx:en" || freshLinux.Theme != "dark" {
		t.Fatalf("expected linux branch & common applied cleanly, got %+v", freshLinux)
	}
}

func TestWindowMgmtConfigDefaultsNormalizationAndSync(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	raw := `{"windowMgmtEnabled":true,"windowCenterWidthPct":10,"windowCenterHeightPct":150,"winLeftHalfShortcut":"  Ctrl+Alt+Super+ArrowLeft  "}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	got := mgr.Get()
	if !got.WindowMgmtEnabled || got.WindowCenterWidthPct != 20 || got.WindowCenterHeightPct != 100 {
		t.Fatalf("expected center percentages clamped to [20, 100], got %+v", got)
	}
	if got.WinLeftHalfShortcut != "Ctrl+Alt+Super+ArrowLeft" {
		t.Fatalf("expected trimmed winLeftHalfShortcut, got %q", got.WinLeftHalfShortcut)
	}

	def := config.DefaultConfigForOS("darwin")
	if def.WindowMgmtEnabled || def.WindowCenterWidthPct != 70 || def.WindowCenterHeightPct != 70 || def.WinMaximizeShortcut != "" {
		t.Fatalf("unexpected window mgmt defaults: %+v", def)
	}

	def.WindowMgmtEnabled = true
	def.WindowCenterWidthPct = 65
	def.WindowCenterHeightPct = 75
	def.WinMaximizeShortcut = "Ctrl+Alt+Super+M"
	def.WinCenterShortcut = "Ctrl+Alt+Super+C"
	def.WinMinimizeAllShortcut = "Ctrl+Alt+Super+D"

	common, macOSPart := def.ExtractSyncedSettings("darwin")
	if !common.WindowMgmtEnabled || common.WindowCenterWidthPct != 65 || common.WindowCenterHeightPct != 75 {
		t.Fatalf("unexpected common synced window mgmt settings: %+v", common)
	}
	if macOSPart.WinMaximizeShortcut != "Ctrl+Alt+Super+M" || macOSPart.WinCenterShortcut != "Ctrl+Alt+Super+C" || macOSPart.WinMinimizeAllShortcut != "Ctrl+Alt+Super+D" {
		t.Fatalf("unexpected darwin synced window mgmt shortcuts: %+v", macOSPart)
	}

	same := def
	if !config.EqualSyncedSettingsForOS(def, same, "darwin") {
		t.Fatal("expected EqualSyncedSettingsForOS=true for identical window mgmt config")
	}
	diffPct := def
	diffPct.WindowCenterWidthPct = 80
	if config.EqualSyncedSettingsForOS(def, diffPct, "darwin") {
		t.Fatal("expected EqualSyncedSettingsForOS=false when WindowCenterWidthPct differs")
	}

	target := config.DefaultConfigForOS("darwin")
	target.ApplySyncedSettings(syncproto.UserSettingsPayload{
		Common: common,
		ByOS:   map[string]syncproto.OSSpecificSettings{"darwin": macOSPart},
	}, "darwin")
	if !target.WindowMgmtEnabled || target.WindowCenterWidthPct != 65 || target.WindowCenterHeightPct != 75 || target.WinMaximizeShortcut != "Ctrl+Alt+Super+M" {
		t.Fatalf("expected window mgmt synced settings applied, got %+v", target)
	}
}

func TestAppearanceConfigDefaultsNormalizationAndSync(t *testing.T) {
	def := config.DefaultConfigForOS("darwin")
	if def.PopupOpacity != 100 || def.PhrasesOpacity != 100 || def.ScratchpadOpacity != 100 ||
		def.PopupFontScale != 100 || def.PhrasesFontScale != 100 || def.ScratchpadFontScale != 100 {
		t.Fatalf("expected all panel opacity & font scale defaults to be 100, got %+v", def)
	}

	// Legacy JSON without appearance fields backfills 100; out-of-range positive values clamp to [40..100] / [80..150]
	cfgPath := filepath.Join(t.TempDir(), "appearance.json")
	raw := `{"popupOpacity":15,"phrasesOpacity":120,"scratchpadOpacity":0,"popupFontScale":50,"phrasesFontScale":200,"scratchpadFontScale":-10}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	got := mgr.Get()
	if got.PopupOpacity != 40 || got.PhrasesOpacity != 100 || got.ScratchpadOpacity != 100 {
		t.Fatalf("unexpected clamped opacity values: %+v", got)
	}
	if got.PopupFontScale != 80 || got.PhrasesFontScale != 150 || got.ScratchpadFontScale != 100 {
		t.Fatalf("unexpected clamped font scale values: %+v", got)
	}

	// Sync extraction, equality, and apply (including zero-value omission from older clients)
	src := config.DefaultConfigForOS("darwin")
	src.PopupOpacity = 78
	src.PhrasesOpacity = 88
	src.ScratchpadOpacity = 65
	src.PopupFontScale = 115
	src.PhrasesFontScale = 95
	src.ScratchpadFontScale = 130

	common, osPart := src.ExtractSyncedSettings("darwin")
	if common.PopupOpacity != 78 || common.PhrasesOpacity != 88 || common.ScratchpadOpacity != 65 ||
		common.PopupFontScale != 115 || common.PhrasesFontScale != 95 || common.ScratchpadFontScale != 130 {
		t.Fatalf("unexpected extracted appearance settings: %+v", common)
	}

	diff := src
	diff.ScratchpadFontScale = 120
	if config.EqualSyncedSettingsForOS(src, diff, "darwin") {
		t.Fatal("expected EqualSyncedSettingsForOS=false when ScratchpadFontScale differs")
	}

	dst := config.DefaultConfigForOS("windows")
	dst.ApplySyncedSettings(syncproto.UserSettingsPayload{
		Common: common,
		ByOS:   map[string]syncproto.OSSpecificSettings{"darwin": osPart},
	}, "windows")
	if dst.PopupOpacity != 78 || dst.PhrasesOpacity != 88 || dst.ScratchpadOpacity != 65 ||
		dst.PopupFontScale != 115 || dst.PhrasesFontScale != 95 || dst.ScratchpadFontScale != 130 {
		t.Fatalf("expected appearance settings applied across OS, got %+v", dst)
	}

	// Older sync payload with 0 appearance fields must preserve valid non-zero config rather than resetting to 40/80
	oldClientCommon := common
	oldClientCommon.PopupOpacity = 0
	oldClientCommon.PopupFontScale = 0
	dst.ApplySyncedSettings(syncproto.UserSettingsPayload{Common: oldClientCommon}, "windows")
	if dst.PopupOpacity != 78 || dst.PopupFontScale != 115 {
		t.Fatalf("expected zero omitted fields from older client not to clobber appearance, got %+v", dst)
	}
}
