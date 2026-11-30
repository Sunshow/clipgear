package app

import (
	"context"
	"database/sql"
	"errors"
	"os/exec"
	stdsync "sync"
	"time"

	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/sync"
	"clipgear/pkg/model"
)

const pasteEnsureBlobTimeout = 12 * time.Second

var errSyncControllerUnavailable = errors.New("sync controller is not initialized")

type WindowController interface {
	HidePopup()
	OpenSettings()
	OpenSettingsTab(tab string)
	ConsumePendingSettingsTab() string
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

	syncMu   stdsync.RWMutex
	syncCtrl sync.Controller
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

func (b *ClipGearBinding) SetSyncController(ctrl sync.Controller) {
	b.syncMu.Lock()
	b.syncCtrl = ctrl
	b.syncMu.Unlock()
}

func (b *ClipGearBinding) getSyncController() sync.Controller {
	b.syncMu.RLock()
	defer b.syncMu.RUnlock()
	return b.syncCtrl
}

func (b *ClipGearBinding) requireSyncController() (sync.Controller, error) {
	ctrl := b.getSyncController()
	if ctrl == nil {
		return nil, errSyncControllerUnavailable
	}
	return ctrl, nil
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
	ensureCtx, cancel := context.WithTimeout(context.Background(), pasteEnsureBlobTimeout)
	err := b.svc.EnsureItemBlobs(ensureCtx, id, mode)
	cancel()
	if err != nil {
		if b.emitter != nil {
			msg := "云端内容尚未缓存到本地，请联网后重试"
			if errors.Is(err, sql.ErrNoRows) {
				msg = "粘贴失败: " + err.Error()
			}
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": msg})
		}
		return err
	}
	if b.winCtrl != nil {
		b.winCtrl.HidePopup()
	}
	err = b.svc.PasteItem(context.Background(), id, mode)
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
	var syncEnabledChanged bool
	updated, err := b.cfgMgr.Update(func(c *config.AppConfig) error {
		syncEnabledChanged = next.SyncEnabled != c.SyncEnabled
		next.DeviceID = c.DeviceID
		next.SyncServerURL = c.SyncServerURL
		next.SyncUserID = c.SyncUserID
		next.SyncUsername = c.SyncUsername
		*c = next
		return nil
	})
	if err != nil {
		return updated, err
	}
	if syncEnabledChanged {
		if ctrl := b.getSyncController(); ctrl != nil {
			ctrl.OnConfigChanged()
		}
	}
	return updated, nil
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

func (b *ClipGearBinding) OpenSettingsTab(tab string) {
	if b.winCtrl != nil {
		b.winCtrl.OpenSettingsTab(tab)
	}
}

func (b *ClipGearBinding) ConsumePendingSettingsTab() (string, error) {
	if b.winCtrl == nil {
		return "", nil
	}
	return b.winCtrl.ConsumePendingSettingsTab(), nil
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

func (b *ClipGearBinding) GetSyncStatus() (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.GetStatus(context.Background())
}

func (b *ClipGearBinding) CheckSyncAccountSwitch(serverURL, username string) (*model.SyncAccountSwitchCheck, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.CheckAccountSwitch(context.Background(), serverURL, username)
}

func (b *ClipGearBinding) SyncRegister(input model.SyncAuthInput) (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.Register(context.Background(), input)
}

func (b *ClipGearBinding) SyncLogin(input model.SyncAuthInput) (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.Login(context.Background(), input)
}

func (b *ClipGearBinding) SyncLogout() (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.Logout(context.Background())
}

func (b *ClipGearBinding) SyncInitVault(syncPassphrase string) (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.InitVault(context.Background(), syncPassphrase)
}

func (b *ClipGearBinding) SyncUnlockVault(syncPassphrase string) (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.UnlockVault(context.Background(), syncPassphrase)
}

func (b *ClipGearBinding) SyncChangePassphrase(oldPassphrase, newPassphrase string) error {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return err
	}
	return ctrl.ChangePassphrase(context.Background(), oldPassphrase, newPassphrase)
}

func (b *ClipGearBinding) SyncResetVault(newPassphrase string) (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.ResetVault(context.Background(), newPassphrase)
}

func (b *ClipGearBinding) TriggerSyncNow() (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.TriggerSyncNow(context.Background())
}

func (b *ClipGearBinding) ListSyncDevices() ([]model.DeviceInfo, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.ListDevices(context.Background())
}

func (b *ClipGearBinding) RenameSyncDevice(deviceID, newName string) error {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return err
	}
	return ctrl.RenameDevice(context.Background(), deviceID, newName)
}

func (b *ClipGearBinding) RevokeSyncDevice(deviceID string) error {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return err
	}
	return ctrl.RevokeDevice(context.Background(), deviceID)
}

type accessibilityResetter interface {
	ResetAccessibilityPermission() error
}

func (b *ClipGearBinding) GetAccessibilityStatus() bool {
	return b.winInt.IsAccessibilityTrusted(false)
}

func (b *ClipGearBinding) RequestAccessibilityPermission() bool {
	if b.winInt.IsAccessibilityTrusted(false) {
		return true
	}
	if resetter, ok := b.winInt.(accessibilityResetter); ok {
		_ = resetter.ResetAccessibilityPermission()
	}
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
