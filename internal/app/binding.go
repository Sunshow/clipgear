package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	stdsync "sync"
	"time"

	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/sync"
	"clipgear/internal/updater"
	"clipgear/pkg/model"
)

const (
	pasteEnsureBlobTimeout = 45 * time.Second
	saveEnsureBlobTimeout  = 60 * time.Second
)

var (
	errSyncControllerUnavailable   = errors.New("sync controller is not initialized")
	errUpdateControllerUnavailable = errors.New("update controller is not initialized")
)

type WindowController interface {
	HidePopup()
	SetPopupPinned(pinned bool)
	IsPopupPinned() bool
	StartPopupDrag()
	ResetPopupPosition()
	ShowPhrasesPopup()
	HidePhrasesPopup()
	TogglePhrasesPopup()
	StartPhrasesDrag()
	ResetPhrasesPosition()
	ShowScratchpadPopup()
	HideScratchpadPopup()
	ToggleScratchpadPopup()
	SetScratchpadPinned(pinned bool)
	StartScratchpadDrag()
	ResetScratchpadPosition()
	HideScreenshotOverlay()
	TriggerScreenshotFromUI() error
	HideColorPickerOverlay()
	TriggerColorPickerFromUI() error
	OpenSettings()
	OpenSettingsTab(tab string)
	ConsumePendingSettingsTab() string
	SetContextMenuOpen(open bool)
	PromptSaveFile(defaultFilename string) (string, error)
	PromptSelectDirectory(message string) (string, error)
	RebindGlobalShortcut(oldShortcut, newShortcut string) error
	RebindQuickPhraseShortcut(oldShortcut, newShortcut string) error
	RebindScratchpadShortcut(oldShortcut, newShortcut string) error
	RebindScreenshotShortcut(oldShortcut, newShortcut string) error
	RebindColorPickerShortcut(oldShortcut, newShortcut string) error
	RebindKeepAwakeShortcut(oldShortcut, newShortcut string) error
	RebindWindowActionShortcut(action model.WindowAction, oldShortcut, newShortcut string) error
	RestartApp() error
	ResetPermissionAndRestart(service string) error
	Quit()
}

type ClipGearBinding struct {
	dataDir       string
	openCmd       string
	shellOpenHook func(action string, targets []string) error
	cfgMgr        config.Manager
	svc           history.Service
	winInt        platform.WindowIntegration
	screenshotMgr *ScreenshotManager
	keepAwakeMgr  *KeepAwakeManager
	winLayoutMgr  *WindowLayoutManager
	winCtrl       WindowController
	emitter       history.EventEmitter

	syncMu   stdsync.RWMutex
	syncCtrl sync.Controller

	updateMu   stdsync.RWMutex
	updateCtrl updater.Controller
}

func NewClipGearBinding(
	dataDir string,
	cfgMgr config.Manager,
	svc history.Service,
	winInt platform.WindowIntegration,
	winCtrl WindowController,
	emitter history.EventEmitter,
) *ClipGearBinding {
	var scMgr *ScreenshotManager
	if capturer, ok := winInt.(platform.ScreenCapturer); ok {
		clip, _ := winInt.(platform.ClipboardProvider)
		scMgr = NewScreenshotManager(cfgMgr, capturer, clip, svc)
	}
	var kaMgr *KeepAwakeManager
	if inhibitor, ok := winInt.(platform.SleepInhibitor); ok {
		kaMgr = NewKeepAwakeManager(cfgMgr, inhibitor, emitter)
	}
	var wlMgr *WindowLayoutManager
	if layoutCtrl, ok := winInt.(platform.WindowLayoutController); ok {
		wlMgr = NewWindowLayoutManager(cfgMgr, layoutCtrl, winInt)
	}
	return &ClipGearBinding{
		dataDir:       dataDir,
		cfgMgr:        cfgMgr,
		svc:           svc,
		winInt:        winInt,
		screenshotMgr: scMgr,
		keepAwakeMgr:  kaMgr,
		winLayoutMgr:  wlMgr,
		winCtrl:       winCtrl,
		emitter:       emitter,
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

func (b *ClipGearBinding) SetUpdateController(ctrl updater.Controller) {
	b.updateMu.Lock()
	b.updateCtrl = ctrl
	b.updateMu.Unlock()
}

func (b *ClipGearBinding) getUpdateController() updater.Controller {
	b.updateMu.RLock()
	defer b.updateMu.RUnlock()
	return b.updateCtrl
}

func (b *ClipGearBinding) requireUpdateController() (updater.Controller, error) {
	ctrl := b.getUpdateController()
	if ctrl == nil {
		return nil, errUpdateControllerUnavailable
	}
	return ctrl, nil
}

func (b *ClipGearBinding) ListItems(q model.ListQuery) (*model.ListResult, error) {
	return b.svc.ListItems(context.Background(), q)
}

func (b *ClipGearBinding) LocateItem(id string) (*model.LocateResult, error) {
	return b.svc.LocateItem(context.Background(), id, 100)
}

func (b *ClipGearBinding) GetItemDetail(id string) (*model.ClipItemDetail, error) {
	return b.svc.GetItemDetail(context.Background(), id)
}

func (b *ClipGearBinding) UpdateItemText(id string, newText string) (*model.ClipItemDetail, error) {
	return b.svc.UpdateItemText(context.Background(), id, newText)
}

type globalShortcutSuppressor interface {
	SuppressGlobalShortcuts(dur time.Duration)
}

func (b *ClipGearBinding) hidePopupIfUnpinned() {
	if b.winCtrl == nil {
		return
	}
	if b.winCtrl.IsPopupPinned() {
		if b.winInt != nil {
			_ = b.winInt.CapturePreviousApp(model.AppBundleID)
		}
		return
	}
	b.winCtrl.HidePopup()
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
		if sup, ok := b.winCtrl.(globalShortcutSuppressor); ok {
			sup.SuppressGlobalShortcuts(200 * time.Millisecond)
		}
		b.hidePopupIfUnpinned()
	}
	err = b.svc.PasteItem(context.Background(), id, mode)
	if err != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "粘贴失败: " + err.Error()})
	}
	return err
}

func (b *ClipGearBinding) PasteItems(ids []string, mode model.PasteMode) error {
	seen := make(map[string]struct{}, len(ids))
	clean := make([]string, 0, len(ids))
	for _, raw := range ids {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		clean = append(clean, trimmed)
	}
	if len(clean) == 0 {
		return nil
	}
	if len(clean) == 1 {
		return b.PasteItem(clean[0], mode)
	}

	ensureCtx, cancel := context.WithTimeout(context.Background(), pasteEnsureBlobTimeout)
	var ensureErr error
	for _, id := range clean {
		if err := b.svc.EnsureItemBlobs(ensureCtx, id, mode); err != nil {
			ensureErr = err
			break
		}
	}
	cancel()
	if ensureErr != nil {
		if b.emitter != nil {
			msg := "云端内容尚未缓存到本地，请联网后重试"
			if errors.Is(ensureErr, sql.ErrNoRows) {
				msg = "粘贴失败: " + ensureErr.Error()
			}
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": msg})
		}
		return ensureErr
	}

	if b.winCtrl != nil {
		if sup, ok := b.winCtrl.(globalShortcutSuppressor); ok {
			sup.SuppressGlobalShortcuts(200 * time.Millisecond)
		}
		b.hidePopupIfUnpinned()
	}
	return b.svc.PasteItems(context.Background(), clean, mode)
}

func (b *ClipGearBinding) SaveItemAs(id string) (string, error) {
	plan, err := b.svc.PrepareSaveAs(context.Background(), id)
	if err != nil {
		if b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "另存为失败: " + err.Error()})
		}
		return "", err
	}
	if b.winCtrl == nil {
		return "", errors.New("window controller is unavailable")
	}
	b.hidePopupIfUnpinned()

	var (
		destPath  string
		promptErr error
	)
	if plan.Mode == model.SaveAsDirectory {
		title := "选择目标保存文件夹"
		if plan.FileCount > 1 {
			title = fmt.Sprintf("选择保存 %d 个文件的目标文件夹", plan.FileCount)
		}
		destPath, promptErr = b.winCtrl.PromptSelectDirectory(title)
	} else {
		destPath, promptErr = b.winCtrl.PromptSaveFile(plan.DefaultFileName)
	}
	if promptErr != nil {
		return "", promptErr
	}
	if strings.TrimSpace(destPath) == "" {
		return "", nil
	}

	saveCtx, cancel := context.WithTimeout(context.Background(), saveEnsureBlobTimeout)
	savedPath, saveErr := b.svc.SaveItemToPath(saveCtx, id, destPath)
	cancel()
	if saveErr != nil {
		if b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "另存为失败: " + saveErr.Error()})
		}
		return "", saveErr
	}
	return savedPath, nil
}

func (b *ClipGearBinding) SetPinned(id string, pinned bool) error {
	return b.svc.SetPinned(context.Background(), id, pinned)
}

func (b *ClipGearBinding) SetFavorite(id string, favorite bool) error {
	return b.svc.SetFavorite(context.Background(), id, favorite)
}

func (b *ClipGearBinding) UpdateItemNote(id string, note string) (*model.ClipItemDetail, error) {
	return b.svc.UpdateItemNote(context.Background(), id, note)
}

func (b *ClipGearBinding) DeleteItem(id string) error {
	return b.svc.DeleteItem(context.Background(), id)
}

func (b *ClipGearBinding) DeleteItems(ids []string) error {
	return b.svc.DeleteItems(context.Background(), ids)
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

func (b *ClipGearBinding) SetPopupPinned(pinned bool) {
	if b.winCtrl != nil {
		b.winCtrl.SetPopupPinned(pinned)
	}
}

func (b *ClipGearBinding) StartPopupDrag() {
	if b.winCtrl != nil {
		b.winCtrl.StartPopupDrag()
	}
}

func (b *ClipGearBinding) ResetPopupPosition() {
	if b.winCtrl != nil {
		b.winCtrl.ResetPopupPosition()
	}
}

func (b *ClipGearBinding) ShowPhrasesPopup() {
	if b.winCtrl != nil {
		b.winCtrl.ShowPhrasesPopup()
	}
}

func (b *ClipGearBinding) HidePhrasesPopup() {
	if b.winCtrl != nil {
		b.winCtrl.HidePhrasesPopup()
	}
}

func (b *ClipGearBinding) StartPhrasesDrag() {
	if b.winCtrl != nil {
		b.winCtrl.StartPhrasesDrag()
	}
}

func (b *ClipGearBinding) ResetPhrasesPosition() {
	if b.winCtrl != nil {
		b.winCtrl.ResetPhrasesPosition()
	}
}

func (b *ClipGearBinding) ListPhraseGroups() ([]model.PhraseGroup, error) {
	return b.svc.ListPhraseGroups(context.Background())
}

func (b *ClipGearBinding) CreatePhraseGroup(name string) (*model.PhraseGroup, error) {
	return b.svc.CreatePhraseGroup(context.Background(), name)
}

func (b *ClipGearBinding) RenamePhraseGroup(id, name string) error {
	return b.svc.RenamePhraseGroup(context.Background(), id, name)
}

func (b *ClipGearBinding) ReorderPhraseGroups(orderedIDs []string) error {
	return b.svc.ReorderPhraseGroups(context.Background(), orderedIDs)
}

func (b *ClipGearBinding) DeletePhraseGroup(id string) error {
	return b.svc.DeletePhraseGroup(context.Background(), id)
}

func (b *ClipGearBinding) UpsertPhraseSlot(groupID string, slotNum int, title, content string) (*model.PhraseSlot, error) {
	return b.svc.UpsertPhraseSlot(context.Background(), groupID, slotNum, title, content)
}

func (b *ClipGearBinding) SaveEditedPhraseSlot(slot model.PhraseSlot, title, content string) (*model.PhraseSlot, error) {
	return b.svc.UpsertPhraseSlot(context.Background(), slot.GroupID, slot.SlotNum, title, content, slot)
}

func (b *ClipGearBinding) SaveClipItemToEditedPhraseSlot(itemID string, slot model.PhraseSlot, title string) (*model.PhraseSlot, error) {
	return b.svc.SaveClipItemToPhraseSlot(context.Background(), itemID, slot.GroupID, slot.SlotNum, title, slot)
}

func (b *ClipGearBinding) ClearPhraseSlot(groupID string, slotNum int) error {
	return b.svc.ClearPhraseSlot(context.Background(), groupID, slotNum)
}

func (b *ClipGearBinding) SwapPhraseSlots(groupID string, slotA, slotB int) error {
	return b.svc.SwapPhraseSlots(context.Background(), groupID, slotA, slotB)
}

func (b *ClipGearBinding) SaveClipItemToPhraseSlot(itemID string, groupID string, slotNum int, title string) (*model.PhraseSlot, error) {
	return b.svc.SaveClipItemToPhraseSlot(context.Background(), itemID, groupID, slotNum, title)
}

func (b *ClipGearBinding) PastePhrase(groupID string, slotNum int, autoSubmit bool) error {
	if b.winCtrl != nil {
		if sup, ok := b.winCtrl.(globalShortcutSuppressor); ok {
			sup.SuppressGlobalShortcuts(200 * time.Millisecond)
		}
		b.winCtrl.HidePhrasesPopup()
	}
	err := b.svc.PastePhrase(context.Background(), groupID, slotNum, autoSubmit)
	if err != nil && b.winCtrl != nil {
		b.winCtrl.ShowPhrasesPopup()
	}
	if err != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "发送快捷短语失败: " + err.Error()})
	}
	return err
}

func (b *ClipGearBinding) ShowScratchpadPopup() {
	if b.winCtrl != nil {
		b.winCtrl.ShowScratchpadPopup()
	}
}

func (b *ClipGearBinding) HideScratchpadPopup() {
	if b.winCtrl != nil {
		b.winCtrl.HideScratchpadPopup()
	}
}

func (b *ClipGearBinding) SetScratchpadPinned(pinned bool) {
	if b.winCtrl != nil {
		b.winCtrl.SetScratchpadPinned(pinned)
	}
}

func (b *ClipGearBinding) StartScratchpadDrag() {
	if b.winCtrl != nil {
		b.winCtrl.StartScratchpadDrag()
	}
}

func (b *ClipGearBinding) ResetScratchpadPosition() {
	if b.winCtrl != nil {
		b.winCtrl.ResetScratchpadPosition()
	}
}

func (b *ClipGearBinding) ListScratchNotes() ([]model.ScratchNote, error) {
	return b.svc.ListScratchNotes(context.Background())
}

func (b *ClipGearBinding) CreateScratchNote(title, content string) (*model.ScratchNote, error) {
	return b.svc.CreateScratchNote(context.Background(), title, content)
}

func (b *ClipGearBinding) UpdateScratchNote(id, title, content string) (*model.ScratchNote, error) {
	return b.svc.UpdateScratchNote(context.Background(), id, title, content)
}

func (b *ClipGearBinding) ReorderScratchNotes(orderedIDs []string) error {
	return b.svc.ReorderScratchNotes(context.Background(), orderedIDs)
}

func (b *ClipGearBinding) DeleteScratchNote(id string) error {
	return b.svc.DeleteScratchNote(context.Background(), id)
}

func (b *ClipGearBinding) CopyScratchText(text string) error {
	return b.svc.CopyScratchText(context.Background(), text)
}

func (b *ClipGearBinding) GetConfig() config.AppConfig {
	return b.cfgMgr.Get()
}

var reservedSystemShortcutsMac = map[string]string{
	"Super+Q": "退出应用",
	"Super+,": "打开偏好设置",
}

var reservedPopupShortcutsMac = map[string]string{
	"Super+O":         "打开链接或文件",
	"Super+Y":         "预览 / 编辑",
	"Super+P":         "置顶 / 取消置顶",
	"Super+D":         "收藏 / 取消收藏",
	"Super+Backspace": "删除记录",
	"Super+F":         "聚焦搜索框",
	"Super+1":         "快速粘贴第 1 项",
	"Super+2":         "快速粘贴第 2 项",
	"Super+3":         "快速粘贴第 3 项",
	"Super+4":         "快速粘贴第 4 项",
	"Super+5":         "快速粘贴第 5 项",
	"Super+6":         "快速粘贴第 6 项",
	"Super+7":         "快速粘贴第 7 项",
	"Super+8":         "快速粘贴第 8 项",
	"Super+9":         "快速粘贴第 9 项",
}

var reservedSystemShortcutsWin = map[string]string{
	"Ctrl+Q":  "退出应用",
	"Ctrl+,":  "打开偏好设置",
	"Super+V": "Windows 系统剪贴板历史",
}

var reservedPopupShortcutsWin = map[string]string{
	"Ctrl+O":         "打开链接或文件",
	"Ctrl+Y":         "预览 / 编辑",
	"Ctrl+P":         "置顶 / 取消置顶",
	"Ctrl+D":         "收藏 / 取消收藏",
	"Ctrl+Backspace": "删除记录",
	"Ctrl+Delete":    "删除记录",
	"Ctrl+F":         "聚焦搜索框",
	"Ctrl+1":         "快速粘贴第 1 项",
	"Ctrl+2":         "快速粘贴第 2 项",
	"Ctrl+3":         "快速粘贴第 3 项",
	"Ctrl+4":         "快速粘贴第 4 项",
	"Ctrl+5":         "快速粘贴第 5 项",
	"Ctrl+6":         "快速粘贴第 6 项",
	"Ctrl+7":         "快速粘贴第 7 项",
	"Ctrl+8":         "快速粘贴第 8 项",
	"Ctrl+9":         "快速粘贴第 9 项",
}

var reservedSystemShortcutsLinux = map[string]string{
	"Ctrl+Q": "退出应用",
	"Ctrl+,": "打开偏好设置",
}

func reservedShortcutsForOS(goos string) (sys map[string]string, popup map[string]string) {
	switch goos {
	case "windows":
		return reservedSystemShortcutsWin, reservedPopupShortcutsWin
	case "linux":
		return reservedSystemShortcutsLinux, reservedPopupShortcutsWin
	default:
		return reservedSystemShortcutsMac, reservedPopupShortcutsMac
	}
}

func canonicalizeShortcut(raw string) string {
	trimmed := strings.TrimSpace(raw)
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
	key := strings.TrimSpace(parts[len(parts)-1])
	switch strings.ToLower(key) {
	case "return", "enter":
		key = "Enter"
	case "space":
		key = "Space"
	case "tab":
		key = "Tab"
	case "backspace":
		key = "Backspace"
	case "delete":
		key = "Delete"
	case "home":
		key = "Home"
	case "end":
		key = "End"
	case "up", "arrowup":
		key = "ArrowUp"
	case "down", "arrowdown":
		key = "ArrowDown"
	case "left", "arrowleft":
		key = "ArrowLeft"
	case "right", "arrowright":
		key = "ArrowRight"
	case "pageup", "page up":
		key = "PageUp"
	case "pagedown", "page down":
		key = "PageDown"
	default:
		if len(key) == 1 {
			key = strings.ToUpper(key)
		} else if len(key) >= 2 && (key[0] == 'f' || key[0] == 'F') {
			key = strings.ToUpper(key)
		}
	}
	out := make([]string, 0, 5)
	if hasCtrl {
		out = append(out, "Ctrl")
	}
	if hasAlt {
		out = append(out, "Alt")
	}
	if hasShift {
		out = append(out, "Shift")
	}
	if hasSuper {
		out = append(out, "Super")
	}
	out = append(out, key)
	return strings.Join(out, "+")
}

func validateAndNormalizeShortcutsForOS(goos string, c *config.AppConfig) error {
	c.GlobalShortcut = canonicalizeShortcut(c.GlobalShortcut)
	c.QuickPhraseShortcut = canonicalizeShortcut(c.QuickPhraseShortcut)
	c.ScratchpadShortcut = canonicalizeShortcut(c.ScratchpadShortcut)
	c.ScreenshotShortcut = canonicalizeShortcut(c.ScreenshotShortcut)
	c.ColorPickerShortcut = canonicalizeShortcut(c.ColorPickerShortcut)
	c.KeepAwakeShortcut = canonicalizeShortcut(c.KeepAwakeShortcut)
	c.WinMinimizeAllShortcut = canonicalizeShortcut(c.WinMinimizeAllShortcut)
	c.WinMaximizeShortcut = canonicalizeShortcut(c.WinMaximizeShortcut)
	c.WinCenterShortcut = canonicalizeShortcut(c.WinCenterShortcut)
	c.WinPrevMonitorShortcut = canonicalizeShortcut(c.WinPrevMonitorShortcut)
	c.WinNextMonitorShortcut = canonicalizeShortcut(c.WinNextMonitorShortcut)
	c.WinLeftHalfShortcut = canonicalizeShortcut(c.WinLeftHalfShortcut)
	c.WinRightHalfShortcut = canonicalizeShortcut(c.WinRightHalfShortcut)
	c.WinTopHalfShortcut = canonicalizeShortcut(c.WinTopHalfShortcut)
	c.WinBottomHalfShortcut = canonicalizeShortcut(c.WinBottomHalfShortcut)
	c.WinTopLeftShortcut = canonicalizeShortcut(c.WinTopLeftShortcut)
	c.WinTopRightShortcut = canonicalizeShortcut(c.WinTopRightShortcut)
	c.WinBottomLeftShortcut = canonicalizeShortcut(c.WinBottomLeftShortcut)
	c.WinBottomRightShortcut = canonicalizeShortcut(c.WinBottomRightShortcut)
	c.PlainPasteShortcut = canonicalizeShortcut(c.PlainPasteShortcut)
	c.PrevTabShortcut = canonicalizeShortcut(c.PrevTabShortcut)
	c.NextTabShortcut = canonicalizeShortcut(c.NextTabShortcut)

	sysReserved, popupReserved := reservedShortcutsForOS(goos)

	type entry struct {
		label string
		val   string
		popup bool
	}
	entries := []entry{
		{label: "全局唤起弹窗", val: c.GlobalShortcut, popup: false},
		{label: "快捷短语面板", val: c.QuickPhraseShortcut, popup: false},
		{label: "随手记面板", val: c.ScratchpadShortcut, popup: false},
		{label: "全局截图", val: c.ScreenshotShortcut, popup: false},
		{label: "屏幕取色", val: c.ColorPickerShortcut, popup: false},
		{label: "切换阻止休眠", val: c.KeepAwakeShortcut, popup: false},
		{label: "纯文本粘贴", val: c.PlainPasteShortcut, popup: true},
		{label: "切换到左侧标签", val: c.PrevTabShortcut, popup: true},
		{label: "切换到右侧标签", val: c.NextTabShortcut, popup: true},
	}
	for _, spec := range windowShortcutSpecs {
		entries = append(entries, entry{
			label: spec.Label,
			val:   spec.GetRaw(*c),
			popup: false,
		})
	}

	seen := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.val == "" {
			continue
		}
		if reservedLabel, exists := sysReserved[e.val]; exists {
			return fmt.Errorf("快捷键 %s 已被系统功能「%s」保留", formatShortcutForOS(goos, e.val), reservedLabel)
		}
		if e.popup {
			if reservedLabel, exists := popupReserved[e.val]; exists {
				return fmt.Errorf("快捷键 %s 已被弹窗内置功能「%s」占用", formatShortcutForOS(goos, e.val), reservedLabel)
			}
		}
		if prevLabel, dup := seen[e.val]; dup {
			return fmt.Errorf("快捷键冲突：「%s」与「%s」不能绑定相同的组合键 (%s)", prevLabel, e.label, formatShortcutForOS(goos, e.val))
		}
		seen[e.val] = e.label
	}
	return nil
}

func validateAndNormalizeShortcuts(c *config.AppConfig) error {
	return validateAndNormalizeShortcutsForOS(runtime.GOOS, c)
}

func effectiveScreenshotShortcut(c config.AppConfig) string {
	if !c.ScreenshotEnabled {
		return ""
	}
	return c.ScreenshotShortcut
}

func effectiveColorPickerShortcut(c config.AppConfig) string {
	if !c.ColorPickerEnabled {
		return ""
	}
	return c.ColorPickerShortcut
}

func effectiveKeepAwakeShortcut(c config.AppConfig) string {
	if !c.KeepAwakeEnabled {
		return ""
	}
	return c.KeepAwakeShortcut
}

func (b *ClipGearBinding) UpdateConfig(next config.AppConfig) (config.AppConfig, error) {
	prev := b.cfgMgr.Get()
	if err := validateAndNormalizeShortcuts(&next); err != nil {
		return prev, err
	}
	if b.winCtrl != nil {
		type rebindStep struct {
			oldSc  string
			newSc  string
			rebind func(oldShortcut, newShortcut string) error
		}
		steps := make([]rebindStep, 0, 6+len(windowShortcutSpecs))
		steps = append(steps,
			rebindStep{prev.GlobalShortcut, next.GlobalShortcut, b.winCtrl.RebindGlobalShortcut},
			rebindStep{prev.QuickPhraseShortcut, next.QuickPhraseShortcut, b.winCtrl.RebindQuickPhraseShortcut},
			rebindStep{prev.ScratchpadShortcut, next.ScratchpadShortcut, b.winCtrl.RebindScratchpadShortcut},
			rebindStep{effectiveScreenshotShortcut(prev), effectiveScreenshotShortcut(next), b.winCtrl.RebindScreenshotShortcut},
			rebindStep{effectiveColorPickerShortcut(prev), effectiveColorPickerShortcut(next), b.winCtrl.RebindColorPickerShortcut},
			rebindStep{effectiveKeepAwakeShortcut(prev), effectiveKeepAwakeShortcut(next), b.winCtrl.RebindKeepAwakeShortcut},
		)
		for _, spec := range windowShortcutSpecs {
			action := spec.Action
			steps = append(steps, rebindStep{
				oldSc: effectiveWindowActionShortcut(prev, spec),
				newSc: effectiveWindowActionShortcut(next, spec),
				rebind: func(oldShortcut, newShortcut string) error {
					return b.winCtrl.RebindWindowActionShortcut(action, oldShortcut, newShortcut)
				},
			})
		}

		applied := make([]rebindStep, 0, len(steps))
		for _, st := range steps {
			if st.newSc == st.oldSc {
				continue
			}
			if err := st.rebind(st.oldSc, st.newSc); err != nil {
				for i := len(applied) - 1; i >= 0; i-- {
					_ = applied[i].rebind(applied[i].newSc, applied[i].oldSc)
				}
				return prev, err
			}
			applied = append(applied, st)
		}
	}
	if next.LaunchAtLogin != prev.LaunchAtLogin {
		if err := b.winInt.SetLaunchAtLogin(next.LaunchAtLogin); err != nil && b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "warn", "message": "开机自启设置未生效: " + err.Error()})
		}
	}
	var syncPolicyChanged bool
	var autoUpdateChanged bool
	updated, err := b.cfgMgr.Update(func(c *config.AppConfig) error {
		syncPolicyChanged = next.SyncEnabled != c.SyncEnabled ||
			next.AutoPrefetchMaxMB != c.AutoPrefetchMaxMB ||
			next.AutoPrefetchFileMaxMB != c.AutoPrefetchFileMaxMB
		autoUpdateChanged = next.AutoCheckUpdates != c.AutoCheckUpdates
		popupPosChanged := next.PopupPosition != c.PopupPosition
		next.DeviceID = c.DeviceID
		next.SyncServerURL = c.SyncServerURL
		next.SyncUserID = c.SyncUserID
		next.SyncUsername = c.SyncUsername
		if popupPosChanged {
			next.PopupCustomPos = false
			next.PopupPosX = 0
			next.PopupPosY = 0
			next.PhrasesCustomPos = false
			next.PhrasesPosX = 0
			next.PhrasesPosY = 0
			next.ScratchpadCustomPos = false
			next.ScratchpadPosX = 0
			next.ScratchpadPosY = 0
		} else {
			next.PopupCustomPos = c.PopupCustomPos
			next.PopupPosX = c.PopupPosX
			next.PopupPosY = c.PopupPosY
			next.PhrasesCustomPos = c.PhrasesCustomPos
			next.PhrasesPosX = c.PhrasesPosX
			next.PhrasesPosY = c.PhrasesPosY
			next.ScratchpadCustomPos = c.ScratchpadCustomPos
			next.ScratchpadPosX = c.ScratchpadPosX
			next.ScratchpadPosY = c.ScratchpadPosY
		}
		*c = next
		return nil
	})
	if err != nil {
		return updated, err
	}
	if syncPolicyChanged {
		if ctrl := b.getSyncController(); ctrl != nil {
			ctrl.OnConfigChanged()
		}
	}
	if autoUpdateChanged {
		if uCtrl := b.getUpdateController(); uCtrl != nil {
			uCtrl.OnConfigChanged()
		}
	}
	if b.keepAwakeMgr != nil {
		b.keepAwakeMgr.SyncWithConfig(updated)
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
		if sup, ok := b.winCtrl.(globalShortcutSuppressor); ok {
			sup.SuppressGlobalShortcuts(200 * time.Millisecond)
		}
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

func (b *ClipGearBinding) RestartApp() error {
	if b.winCtrl == nil {
		return errors.New("window controller is unavailable")
	}
	return b.winCtrl.RestartApp()
}

func (b *ClipGearBinding) ResetPermissionAndRestart(service string) error {
	cleanSvc, err := validateTCCResetService(service)
	if err != nil {
		return err
	}
	if b.winCtrl == nil {
		return errors.New("window controller is unavailable")
	}
	return b.winCtrl.ResetPermissionAndRestart(cleanSvc)
}

func (b *ClipGearBinding) ListInputSources() ([]model.InputSourceInfo, error) {
	if imMgr, ok := b.winInt.(platform.InputSourceManager); ok {
		return imMgr.ListInputSources()
	}
	return []model.InputSourceInfo{}, nil
}

func (b *ClipGearBinding) GetScreenCaptureStatus() bool {
	if b.screenshotMgr == nil {
		return false
	}
	return b.screenshotMgr.IsTrusted()
}

func (b *ClipGearBinding) RequestScreenCapturePermission() bool {
	if b.screenshotMgr == nil {
		return false
	}
	return b.screenshotMgr.RequestPermission()
}

func (b *ClipGearBinding) StartScreenshot() error {
	if !b.cfgMgr.Get().ScreenshotEnabled {
		return errScreenshotDisabled
	}
	if b.winCtrl == nil {
		return errors.New("window controller is unavailable")
	}
	return b.winCtrl.TriggerScreenshotFromUI()
}

func (b *ClipGearBinding) GetActiveScreenshotSession() *model.ScreenshotSessionInfo {
	if b.screenshotMgr == nil {
		return nil
	}
	return b.screenshotMgr.GetActiveSession()
}

func (b *ClipGearBinding) PrepareScreenshotWindowLayer(sessionID string, windowID uint64) (*model.ScreenshotWindowLayerInfo, error) {
	if b.screenshotMgr == nil {
		return nil, errScreenshotNotAllowed
	}
	return b.screenshotMgr.PrepareWindowLayer(sessionID, windowID)
}

func (b *ClipGearBinding) FinishScreenshot(input model.ScreenshotSelectionInput) error {
	if b.screenshotMgr == nil {
		return errScreenshotNotAllowed
	}
	err := b.screenshotMgr.FinishScreenshotAndHide(context.Background(), input, b.winCtrl)
	if err != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "完成截图失败: " + err.Error()})
	}
	return err
}

func (b *ClipGearBinding) CancelScreenshot(sessionID string) {
	if b.screenshotMgr != nil {
		b.screenshotMgr.CancelSession(sessionID)
	}
	if b.winCtrl != nil {
		b.winCtrl.HideScreenshotOverlay()
	}
}

func (b *ClipGearBinding) StartColorPicker() error {
	if !b.cfgMgr.Get().ColorPickerEnabled {
		return errColorPickerDisabled
	}
	if b.winCtrl == nil {
		return errors.New("window controller is unavailable")
	}
	return b.winCtrl.TriggerColorPickerFromUI()
}

func (b *ClipGearBinding) GetActiveColorPickerSession() *model.ColorPickerSessionInfo {
	if b.screenshotMgr == nil {
		return nil
	}
	return b.screenshotMgr.GetActiveColorPickerSession()
}

func (b *ClipGearBinding) SampleColorPickerPixel(sessionID string, x, y int) (*model.ColorSample, error) {
	if b.screenshotMgr == nil {
		return nil, errScreenshotNotAllowed
	}
	return b.screenshotMgr.SampleColorPixel(sessionID, x, y)
}

func (b *ClipGearBinding) FinishColorPicker(input model.ColorPickInput) (*model.ColorSample, error) {
	if b.screenshotMgr == nil {
		return nil, errScreenshotNotAllowed
	}
	sample, err := b.screenshotMgr.FinishColorPickAndHide(context.Background(), input, b.winCtrl)
	if err != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "屏幕取色失败: " + err.Error()})
	}
	return sample, err
}

func (b *ClipGearBinding) CancelColorPicker(sessionID string) {
	if b.screenshotMgr != nil {
		b.screenshotMgr.CancelColorPickerSession(sessionID)
	}
	if b.winCtrl != nil {
		b.winCtrl.HideColorPickerOverlay()
	}
}

func (b *ClipGearBinding) GetKeepAwakeStatus() model.KeepAwakeStatus {
	if b.keepAwakeMgr == nil {
		mode := model.KeepAwakeModeDisplay
		if b.cfgMgr != nil {
			mode = normalizeKeepAwakeMode(b.cfgMgr.Get().KeepAwakeMode)
		}
		return model.KeepAwakeStatus{Active: false, Mode: mode}
	}
	return b.keepAwakeMgr.GetStatus()
}

func (b *ClipGearBinding) SetKeepAwake(active bool) (model.KeepAwakeStatus, error) {
	if b.keepAwakeMgr == nil {
		return model.KeepAwakeStatus{Active: false, Mode: model.KeepAwakeModeDisplay}, errKeepAwakeNotSupported
	}
	return b.keepAwakeMgr.SetActive(active)
}

func (b *ClipGearBinding) ToggleKeepAwake() (model.KeepAwakeStatus, error) {
	if b.keepAwakeMgr == nil {
		return model.KeepAwakeStatus{Active: false, Mode: model.KeepAwakeModeDisplay}, errKeepAwakeNotSupported
	}
	return b.keepAwakeMgr.Toggle()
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

func (b *ClipGearBinding) SyncUpdateServerURL(serverURL string) (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.UpdateServerURL(context.Background(), serverURL)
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

func (b *ClipGearBinding) SyncRotateKeys() (*model.SyncStatus, error) {
	ctrl, err := b.requireSyncController()
	if err != nil {
		return nil, err
	}
	return ctrl.RotateSyncKeys(context.Background())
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

func (b *ClipGearBinding) GetAccessibilityStatus() bool {
	return b.winInt.IsAccessibilityTrusted(false)
}

func (b *ClipGearBinding) RequestAccessibilityPermission() bool {
	if b.winInt.IsAccessibilityTrusted(false) {
		return true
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

func defaultOpenDirCommand() string {
	switch runtime.GOOS {
	case "windows":
		return "explorer"
	case "darwin":
		return "open"
	default:
		return "xdg-open"
	}
}

func (b *ClipGearBinding) OpenDataDirectory() error {
	openCmd := b.openCmd
	if openCmd == "" {
		openCmd = defaultOpenDirCommand()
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

func (b *ClipGearBinding) GetUpdateStatus() (*model.UpdateStatus, error) {
	ctrl := b.getUpdateController()
	if ctrl == nil {
		return &model.UpdateStatus{
			State:          model.UpdateStateIdle,
			CurrentVersion: updater.NormalizeVersion(model.Version),
			ReleaseURL:     updater.DefaultReleasesPageURL,
		}, nil
	}
	st := ctrl.GetStatus()
	return &st, nil
}

func (b *ClipGearBinding) CheckForUpdates() (*model.UpdateStatus, error) {
	ctrl, err := b.requireUpdateController()
	if err != nil {
		return nil, err
	}
	st, err := ctrl.CheckForUpdates(context.Background())
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (b *ClipGearBinding) DownloadAndInstallUpdate() (*model.UpdateStatus, error) {
	ctrl, err := b.requireUpdateController()
	if err != nil {
		return nil, err
	}
	st, err := ctrl.StartDownloadAndInstall()
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (b *ClipGearBinding) CancelUpdateDownload() (*model.UpdateStatus, error) {
	ctrl, err := b.requireUpdateController()
	if err != nil {
		return nil, err
	}
	st := ctrl.CancelDownload()
	return &st, nil
}

func validateExternalHTTPSURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return "", errors.New("仅允许打开安全的 HTTPS 外部链接")
	}
	return u.String(), nil
}

func validateBrowserHTTPURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("无效的网页链接")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return "", errors.New("仅允许打开 HTTP / HTTPS 网页链接")
	}
	return u.String(), nil
}

func (b *ClipGearBinding) OpenExternalURL(rawURL string) error {
	cleanURL, err := validateExternalHTTPSURL(rawURL)
	if err != nil {
		return err
	}
	if b.shellOpenHook != nil {
		return b.shellOpenHook("url", []string{cleanURL})
	}
	return platformOpenBrowserURL(b.openCmd, cleanURL)
}

func (b *ClipGearBinding) OpenItem(id string, fileIndex int) error {
	detail, err := b.svc.GetItemDetail(context.Background(), id)
	if err != nil {
		if b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "打开失败: " + err.Error()})
		}
		return err
	}

	switch detail.PrimaryType {
	case model.TypeLink:
		cleanURL, urlErr := validateBrowserHTTPURL(detail.PlainText)
		if urlErr != nil {
			if b.emitter != nil {
				b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "打开链接失败: " + urlErr.Error()})
			}
			return urlErr
		}
		if b.winCtrl != nil {
			b.hidePopupIfUnpinned()
		}
		var openErr error
		if b.shellOpenHook != nil {
			openErr = b.shellOpenHook("url", []string{cleanURL})
		} else {
			openErr = platformOpenBrowserURL(b.openCmd, cleanURL)
		}
		if openErr != nil && b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "打开链接失败: " + openErr.Error()})
		}
		return openErr

	case model.TypeFile:
		resolveCtx, cancel := context.WithTimeout(context.Background(), saveEnsureBlobTimeout)
		paths, resolveErr := b.svc.ResolveItemFilePaths(resolveCtx, id, fileIndex)
		cancel()
		if resolveErr != nil {
			if b.emitter != nil {
				b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "打开文件失败: " + resolveErr.Error()})
			}
			return resolveErr
		}
		if b.winCtrl != nil {
			b.hidePopupIfUnpinned()
		}
		var openErr error
		if fileIndex >= 0 || len(paths) == 1 {
			if b.shellOpenHook != nil {
				openErr = b.shellOpenHook("file", []string{paths[0]})
			} else {
				openErr = platformOpenLocalPath(b.openCmd, paths[0])
			}
		} else {
			if b.shellOpenHook != nil {
				openErr = b.shellOpenHook("reveal", paths)
			} else {
				openErr = platformRevealLocalPaths(b.openCmd, paths)
			}
		}
		if openErr != nil && b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "打开文件失败: " + openErr.Error()})
		}
		return openErr

	default:
		unsupportedErr := errors.New("当前记录类型不支持直接打开")
		if b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": unsupportedErr.Error()})
		}
		return unsupportedErr
	}
}

func (b *ClipGearBinding) RevealItemInFolder(id string, fileIndex int) error {
	resolveCtx, cancel := context.WithTimeout(context.Background(), saveEnsureBlobTimeout)
	paths, resolveErr := b.svc.ResolveItemFilePaths(resolveCtx, id, fileIndex)
	cancel()
	if resolveErr != nil {
		if b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "定位文件失败: " + resolveErr.Error()})
		}
		return resolveErr
	}
	if b.winCtrl != nil {
		b.hidePopupIfUnpinned()
	}
	var revealErr error
	if b.shellOpenHook != nil {
		revealErr = b.shellOpenHook("reveal", paths)
	} else {
		revealErr = platformRevealLocalPaths(b.openCmd, paths)
	}
	if revealErr != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "定位文件失败: " + revealErr.Error()})
	}
	return revealErr
}

func (b *ClipGearBinding) TriggerWindowAction(action model.WindowAction) (model.WindowActionResult, error) {
	if b.winLayoutMgr == nil {
		return model.WindowActionResult{}, errWindowMgmtNotSupported
	}
	if b.winCtrl != nil {
		b.winCtrl.HidePopup()
		b.winCtrl.HidePhrasesPopup()
		b.winCtrl.HideScratchpadPopup()
	}
	return b.winLayoutMgr.Execute(action)
}

func (b *ClipGearBinding) GetGlobalShortcutsPortalStatus() model.GlobalShortcutsPortalStatus {
	if pMgr, ok := b.winInt.(platform.PortalGlobalShortcutManager); ok && pMgr.UsesPortalGlobalShortcuts() {
		return pMgr.GetGlobalShortcutsPortalStatus()
	}
	return model.GlobalShortcutsPortalStatus{ManagedByPortal: false}
}

func (b *ClipGearBinding) ConfigureGlobalShortcuts() error {
	if pMgr, ok := b.winInt.(platform.PortalGlobalShortcutManager); ok && pMgr.UsesPortalGlobalShortcuts() {
		return pMgr.ConfigurePortalGlobalShortcuts()
	}
	return errors.New("当前平台未使用 XDG GlobalShortcuts Portal")
}
