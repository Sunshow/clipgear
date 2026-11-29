package app

import (
	"context"
	"os/exec"

	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type WindowController interface {
	HidePopup()
	OpenSettings()
	SetContextMenuOpen(open bool)
	RebindGlobalShortcut(oldShortcut, newShortcut string) error
	Quit()
}

type ClipGearBinding struct {
	dataDir string
	openCmd string
	cfgMgr  config.Manager
	svc     history.Service
	winInt  platform.WindowIntegration
	winCtrl WindowController
	emitter history.EventEmitter
}

func NewClipGearBinding(
	dataDir string,
	cfgMgr config.Manager,
	svc history.Service,
	winInt platform.WindowIntegration,
	winCtrl WindowController,
	emitter history.EventEmitter,
) *ClipGearBinding {
	return &ClipGearBinding{
		dataDir: dataDir,
		cfgMgr:  cfgMgr,
		svc:     svc,
		winInt:  winInt,
		winCtrl: winCtrl,
		emitter: emitter,
	}
}

func (b *ClipGearBinding) ListItems(q model.ListQuery) (*model.ListResult, error) {
	return b.svc.ListItems(context.Background(), q)
}

func (b *ClipGearBinding) GetItemDetail(id string) (*model.ClipItemDetail, error) {
	return b.svc.GetItemDetail(context.Background(), id)
}

func (b *ClipGearBinding) UpdateItemText(id string, newText string) (*model.ClipItemDetail, error) {
	return b.svc.UpdateItemText(context.Background(), id, newText)
}

func (b *ClipGearBinding) PasteItem(id string, mode model.PasteMode) error {
	if b.winCtrl != nil {
		b.winCtrl.HidePopup()
	}
	err := b.svc.PasteItem(context.Background(), id, mode)
	if err != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "粘贴失败: " + err.Error()})
	}
	return err
}

func (b *ClipGearBinding) SetPinned(id string, pinned bool) error {
	return b.svc.SetPinned(context.Background(), id, pinned)
}

func (b *ClipGearBinding) DeleteItem(id string) error {
	return b.svc.DeleteItem(context.Background(), id)
}

func (b *ClipGearBinding) ClearUnprotectedHistory() (int64, error) {
	return b.svc.ClearUnprotectedHistory(context.Background())
}

func (b *ClipGearBinding) ListCollections() ([]model.Collection, error) {
	return b.svc.ListCollections(context.Background())
}

func (b *ClipGearBinding) CreateCollection(name string) (*model.Collection, error) {
	return b.svc.CreateCollection(context.Background(), name)
}

func (b *ClipGearBinding) RenameCollection(id, name string) error {
	return b.svc.RenameCollection(context.Background(), id, name)
}

func (b *ClipGearBinding) DeleteCollection(id string) error {
	return b.svc.DeleteCollection(context.Background(), id)
}

func (b *ClipGearBinding) SetItemCollections(itemID string, collectionIDs []string) error {
	return b.svc.SetItemCollections(context.Background(), itemID, collectionIDs)
}

func (b *ClipGearBinding) GetConfig() config.AppConfig {
	return b.cfgMgr.Get()
}

func (b *ClipGearBinding) UpdateConfig(next config.AppConfig) (config.AppConfig, error) {
	prev := b.cfgMgr.Get()
	if b.winCtrl != nil && next.GlobalShortcut != prev.GlobalShortcut {
		if err := b.winCtrl.RebindGlobalShortcut(prev.GlobalShortcut, next.GlobalShortcut); err != nil {
			return prev, err
		}
	}
	if next.LaunchAtLogin != prev.LaunchAtLogin {
		if err := b.winInt.SetLaunchAtLogin(next.LaunchAtLogin); err != nil && b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "warn", "message": "开机自启设置未生效: " + err.Error()})
		}
	}
	return b.cfgMgr.Update(func(c *config.AppConfig) error {
		next.DeviceID = c.DeviceID
		*c = next
		return nil
	})
}

func (b *ClipGearBinding) SetPauseCapture(paused bool) (config.AppConfig, error) {
	return b.cfgMgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = paused
		return nil
	})
}

func (b *ClipGearBinding) HidePopup() {
	if b.winCtrl != nil {
		b.winCtrl.HidePopup()
	}
}

func (b *ClipGearBinding) OpenSettingsWindow() {
	if b.winCtrl != nil {
		b.winCtrl.OpenSettings()
	}
}

func (b *ClipGearBinding) SetContextMenuOpen(open bool) {
	if b.winCtrl != nil {
		b.winCtrl.SetContextMenuOpen(open)
	}
}

func (b *ClipGearBinding) QuitApp() {
	if b.winCtrl != nil {
		b.winCtrl.Quit()
	}
}

func (b *ClipGearBinding) GetAccessibilityStatus() bool {
	return b.winInt.IsAccessibilityTrusted(false)
}

func (b *ClipGearBinding) RequestAccessibilityPermission() bool {
	if b.winInt.IsAccessibilityTrusted(true) {
		return true
	}
	_ = b.winInt.OpenAccessibilitySettings()
	return false
}

func startAndReapCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func (b *ClipGearBinding) OpenDataDirectory() error {
	openCmd := b.openCmd
	if openCmd == "" {
		openCmd = "open"
	}
	return startAndReapCommand(openCmd, b.dataDir)
}

func (b *ClipGearBinding) GetStorageStats() (*model.StorageStats, error) {
	return b.svc.GetStorageStats(context.Background())
}

func (b *ClipGearBinding) ListRecentSourceApps() ([]model.SourceAppSummary, error) {
	return b.svc.ListRecentSourceApps(context.Background())
}

func (b *ClipGearBinding) RunMaintenanceNow() error {
	return b.svc.RunMaintenanceNow(context.Background())
}

func (b *ClipGearBinding) RunBenchmark(count int) (*model.BenchmarkReport, error) {
	return b.svc.RunBenchmark(context.Background(), count)
}

func (b *ClipGearBinding) ClearBenchmarkData() (int64, error) {
	return b.svc.ClearBenchmarkData(context.Background())
}
