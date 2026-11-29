package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"clipgear/internal/config"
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
	for _, dir := range []string{paths.BlobsDir, paths.ThumbsDir, paths.IconsDir, paths.LogsDir} {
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

	got := mgr.Get()
	if got.GlobalShortcut != "Shift+Super+V" || got.MaxBlobSizeMB != 50 || got.DeviceID == "" {
		t.Fatalf("unexpected defaults: %+v", got)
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
	raw := `{"popupPosition":"invalid","theme":"neon","maxBlobSizeMB":-1,"maxTextSizeMB":0,"retentionDays":-5,"maxItems":-10,"deviceId":"","ignoredAppBundleIDs":null}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}

	got := mgr.Get()
	if got.PopupPosition != "tray" || got.Theme != "system" || got.MaxBlobSizeMB != 50 || got.MaxTextSizeMB != 5 {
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
