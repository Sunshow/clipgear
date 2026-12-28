import { Call, Events } from '@wailsio/runtime'
import type {
  AppConfig,
  BenchmarkReport,
  ClipItemDetail,
  ColorPickInput,
  ColorPickerSessionInfo,
  ColorSample,
  Collection,
  DeviceInfo,
  GlobalShortcutsPortalStatus,
  InputSourceInfo,
  KeepAwakeStatus,
  ListQuery,
  ListResult,
  LocateResult,
  PasteMode,
  PhraseGroup,
  PhraseSlot,
  ScratchNote,
  ScreenshotSelectionInput,
  ScreenshotSessionInfo,
  ScreenshotWindowLayerInfo,
  SourceAppSummary,
  StorageStats,
  SyncAccountSwitchCheck,
  SyncAuthInput,
  SyncStatus,
  UpdateStatus,
  WindowAction,
  WindowActionResult,
} from '../types/models'

const BINDING_PREFIX = 'clipgear/internal/app.ClipGearBinding.'

export interface BackendAPI {
  listItems(q: ListQuery): Promise<ListResult>
  locateItem?(id: string): Promise<LocateResult>
  getItemDetail(id: string): Promise<ClipItemDetail>
  updateItemText(id: string, newText: string): Promise<ClipItemDetail>
  pasteItem(id: string, mode: PasteMode): Promise<void>
  pasteItems?(ids: string[], mode: PasteMode): Promise<void>
  saveItemAs?(id: string): Promise<string>
  openItem?(id: string, fileIndex?: number): Promise<void>
  revealItemInFolder?(id: string, fileIndex?: number): Promise<void>
  setPinned(id: string, pinned: boolean): Promise<void>
  setFavorite?(id: string, favorite: boolean): Promise<void>
  updateItemNote?(id: string, note: string): Promise<ClipItemDetail>
  deleteItem(id: string): Promise<void>
  deleteItems?(ids: string[]): Promise<void>
  clearUnprotectedHistory(): Promise<number>
  listCollections(): Promise<Collection[]>
  createCollection(name: string): Promise<Collection>
  renameCollection(id: string, name: string): Promise<void>
  deleteCollection(id: string): Promise<void>
  setItemCollections(itemId: string, collectionIds: string[]): Promise<void>
  getConfig(): Promise<AppConfig>
  updateConfig(cfg: AppConfig): Promise<AppConfig>
  setPauseCapture(paused: boolean): Promise<AppConfig>
  hidePopup(): Promise<void>
  setPopupPinned?(pinned: boolean): Promise<void>
  startPopupDrag?(): Promise<void>
  resetPopupPosition?(): Promise<void>
  openSettingsWindow(): Promise<void>
  openSettingsTab(tab: string): Promise<void>
  consumePendingSettingsTab(): Promise<string>
  setContextMenuOpen(open: boolean): Promise<void>
  setShortcutRecording?(active: boolean): Promise<void>
  quitApp(): Promise<void>
  getSyncStatus(): Promise<SyncStatus>
  checkSyncAccountSwitch(serverUrl: string, username: string): Promise<SyncAccountSwitchCheck>
  syncRegister(input: SyncAuthInput): Promise<SyncStatus>
  syncLogin(input: SyncAuthInput): Promise<SyncStatus>
  syncUpdateServerURL?(serverUrl: string): Promise<SyncStatus>
  syncLogout(): Promise<SyncStatus>
  syncInitVault(syncPassphrase: string): Promise<SyncStatus>
  syncUnlockVault(syncPassphrase: string): Promise<SyncStatus>
  syncChangePassphrase(oldPassphrase: string, newPassphrase: string): Promise<void>
  syncResetVault(newPassphrase: string): Promise<SyncStatus>
  syncRotateKeys?(): Promise<SyncStatus>
  triggerSyncNow(): Promise<SyncStatus>
  listSyncDevices(): Promise<DeviceInfo[]>
  renameSyncDevice(deviceId: string, newName: string): Promise<void>
  revokeSyncDevice(deviceId: string): Promise<void>
  getAccessibilityStatus(): Promise<boolean>
  requestAccessibilityPermission(): Promise<boolean>
  openDataDirectory(): Promise<void>
  getStorageStats(): Promise<StorageStats>
  listRecentSourceApps(): Promise<SourceAppSummary[]>
  runMaintenanceNow(): Promise<void>
  runBenchmark(count: number): Promise<BenchmarkReport>
  clearBenchmarkData(): Promise<number>
  getUpdateStatus?(): Promise<UpdateStatus>
  checkForUpdates?(): Promise<UpdateStatus>
  downloadAndInstallUpdate?(): Promise<UpdateStatus>
  cancelUpdateDownload?(): Promise<UpdateStatus>
  openExternalURL?(url: string): Promise<void>
  restartApp?(): Promise<void>
  resetPermissionAndRestart?(service: 'Accessibility' | 'ScreenCapture'): Promise<void>
  listInputSources?(): Promise<InputSourceInfo[]>
  getScreenCaptureStatus?(): Promise<boolean>
  requestScreenCapturePermission?(): Promise<boolean>
  startScreenshot?(): Promise<void>
  getActiveScreenshotSession?(): Promise<ScreenshotSessionInfo | null>
  prepareScreenshotWindowLayer?(
    sessionId: string,
    windowId: number,
  ): Promise<ScreenshotWindowLayerInfo>
  finishScreenshot?(input: ScreenshotSelectionInput): Promise<void>
  cancelScreenshot?(sessionId: string): Promise<void>
  startColorPicker?(): Promise<void>
  getActiveColorPickerSession?(): Promise<ColorPickerSessionInfo | null>
  sampleColorPickerPixel?(sessionId: string, x: number, y: number): Promise<ColorSample>
  finishColorPicker?(input: ColorPickInput): Promise<ColorSample>
  cancelColorPicker?(sessionId: string): Promise<void>
  getKeepAwakeStatus?(): Promise<KeepAwakeStatus>
  setKeepAwake?(active: boolean): Promise<KeepAwakeStatus>
  toggleKeepAwake?(): Promise<KeepAwakeStatus>
  triggerWindowAction?(action: WindowAction): Promise<WindowActionResult>
  getGlobalShortcutsPortalStatus?(): Promise<GlobalShortcutsPortalStatus>
  configureGlobalShortcuts?(): Promise<void>
  showPhrasesPopup?(): Promise<void>
  hidePhrasesPopup?(): Promise<void>
  startPhrasesDrag?(): Promise<void>
  resetPhrasesPosition?(): Promise<void>
  listPhraseGroups?(): Promise<PhraseGroup[]>
  createPhraseGroup?(name: string): Promise<PhraseGroup>
  renamePhraseGroup?(id: string, name: string): Promise<void>
  reorderPhraseGroups?(orderedIds: string[]): Promise<void>
  deletePhraseGroup?(id: string): Promise<void>
  upsertPhraseSlot?(slot: PhraseSlot, title: string, content: string): Promise<PhraseSlot>
  swapPhraseSlots?(groupId: string, slotA: number, slotB: number): Promise<void>
  saveClipItemToPhraseSlot?(
    itemId: string,
    slot: PhraseSlot,
    title: string,
  ): Promise<PhraseSlot>
  pastePhrase?(groupId: string, slotNum: number, autoSubmit: boolean): Promise<void>
  showScratchpadPopup?(): Promise<void>
  hideScratchpadPopup?(): Promise<void>
  setScratchpadPinned?(pinned: boolean): Promise<void>
  startScratchpadDrag?(): Promise<void>
  resetScratchpadPosition?(): Promise<void>
  listScratchNotes?(): Promise<ScratchNote[]>
  createScratchNote?(title: string, content: string): Promise<ScratchNote>
  updateScratchNote?(id: string, title: string, content: string): Promise<ScratchNote>
  reorderScratchNotes?(orderedIds: string[]): Promise<void>
  deleteScratchNote?(id: string): Promise<void>
  copyScratchText?(text: string): Promise<void>
  onEvent(name: string, cb: (data: any) => void): () => void
}

export const defaultBackendAPI: BackendAPI = {
  listItems: (q) => Call.ByName(BINDING_PREFIX + 'ListItems', q),
  locateItem: (id) => Call.ByName(BINDING_PREFIX + 'LocateItem', id),
  getItemDetail: (id) => Call.ByName(BINDING_PREFIX + 'GetItemDetail', id),
  updateItemText: (id, newText) => Call.ByName(BINDING_PREFIX + 'UpdateItemText', id, newText),
  pasteItem: (id, mode) => Call.ByName(BINDING_PREFIX + 'PasteItem', id, mode),
  pasteItems: (ids, mode) => Call.ByName(BINDING_PREFIX + 'PasteItems', ids, mode),
  saveItemAs: (id) => Call.ByName(BINDING_PREFIX + 'SaveItemAs', id),
  openItem: (id, fileIndex = -1) => Call.ByName(BINDING_PREFIX + 'OpenItem', id, fileIndex),
  revealItemInFolder: (id, fileIndex = -1) =>
    Call.ByName(BINDING_PREFIX + 'RevealItemInFolder', id, fileIndex),
  setPinned: (id, pinned) => Call.ByName(BINDING_PREFIX + 'SetPinned', id, pinned),
  setFavorite: (id, favorite) => Call.ByName(BINDING_PREFIX + 'SetFavorite', id, favorite),
  updateItemNote: (id, note) => Call.ByName(BINDING_PREFIX + 'UpdateItemNote', id, note),
  deleteItem: (id) => Call.ByName(BINDING_PREFIX + 'DeleteItem', id),
  deleteItems: (ids) => Call.ByName(BINDING_PREFIX + 'DeleteItems', ids),
  clearUnprotectedHistory: () => Call.ByName(BINDING_PREFIX + 'ClearUnprotectedHistory'),
  listCollections: () => Call.ByName(BINDING_PREFIX + 'ListCollections'),
  createCollection: (name) => Call.ByName(BINDING_PREFIX + 'CreateCollection', name),
  renameCollection: (id, name) => Call.ByName(BINDING_PREFIX + 'RenameCollection', id, name),
  deleteCollection: (id) => Call.ByName(BINDING_PREFIX + 'DeleteCollection', id),
  setItemCollections: (itemId, collectionIds) =>
    Call.ByName(BINDING_PREFIX + 'SetItemCollections', itemId, collectionIds),
  getConfig: () => Call.ByName(BINDING_PREFIX + 'GetConfig'),
  updateConfig: (cfg) => Call.ByName(BINDING_PREFIX + 'UpdateConfig', cfg),
  setPauseCapture: (paused) => Call.ByName(BINDING_PREFIX + 'SetPauseCapture', paused),
  hidePopup: () => Call.ByName(BINDING_PREFIX + 'HidePopup'),
  setPopupPinned: (pinned) => Call.ByName(BINDING_PREFIX + 'SetPopupPinned', pinned),
  startPopupDrag: () => Call.ByName(BINDING_PREFIX + 'StartPopupDrag'),
  resetPopupPosition: () => Call.ByName(BINDING_PREFIX + 'ResetPopupPosition'),
  openSettingsWindow: () => Call.ByName(BINDING_PREFIX + 'OpenSettingsWindow'),
  openSettingsTab: (tab) => Call.ByName(BINDING_PREFIX + 'OpenSettingsTab', tab),
  consumePendingSettingsTab: () => Call.ByName(BINDING_PREFIX + 'ConsumePendingSettingsTab'),
  setContextMenuOpen: (open) => Call.ByName(BINDING_PREFIX + 'SetContextMenuOpen', open),
  setShortcutRecording: (active) => Call.ByName(BINDING_PREFIX + 'SetShortcutRecording', active),
  quitApp: () => Call.ByName(BINDING_PREFIX + 'QuitApp'),
  getSyncStatus: () => Call.ByName(BINDING_PREFIX + 'GetSyncStatus'),
  checkSyncAccountSwitch: (serverUrl, username) =>
    Call.ByName(BINDING_PREFIX + 'CheckSyncAccountSwitch', serverUrl, username),
  syncRegister: (input) => Call.ByName(BINDING_PREFIX + 'SyncRegister', input),
  syncLogin: (input) => Call.ByName(BINDING_PREFIX + 'SyncLogin', input),
  syncUpdateServerURL: (serverUrl) =>
    Call.ByName(BINDING_PREFIX + 'SyncUpdateServerURL', serverUrl),
  syncLogout: () => Call.ByName(BINDING_PREFIX + 'SyncLogout'),
  syncInitVault: (syncPassphrase) => Call.ByName(BINDING_PREFIX + 'SyncInitVault', syncPassphrase),
  syncUnlockVault: (syncPassphrase) =>
    Call.ByName(BINDING_PREFIX + 'SyncUnlockVault', syncPassphrase),
  syncChangePassphrase: (oldPassphrase, newPassphrase) =>
    Call.ByName(BINDING_PREFIX + 'SyncChangePassphrase', oldPassphrase, newPassphrase),
  syncResetVault: (newPassphrase) => Call.ByName(BINDING_PREFIX + 'SyncResetVault', newPassphrase),
  syncRotateKeys: () => Call.ByName(BINDING_PREFIX + 'SyncRotateKeys'),
  triggerSyncNow: () => Call.ByName(BINDING_PREFIX + 'TriggerSyncNow'),
  listSyncDevices: () => Call.ByName(BINDING_PREFIX + 'ListSyncDevices'),
  renameSyncDevice: (deviceId, newName) =>
    Call.ByName(BINDING_PREFIX + 'RenameSyncDevice', deviceId, newName),
  revokeSyncDevice: (deviceId) => Call.ByName(BINDING_PREFIX + 'RevokeSyncDevice', deviceId),
  getAccessibilityStatus: () => Call.ByName(BINDING_PREFIX + 'GetAccessibilityStatus'),
  requestAccessibilityPermission: () => Call.ByName(BINDING_PREFIX + 'RequestAccessibilityPermission'),
  openDataDirectory: () => Call.ByName(BINDING_PREFIX + 'OpenDataDirectory'),
  getStorageStats: () => Call.ByName(BINDING_PREFIX + 'GetStorageStats'),
  listRecentSourceApps: () => Call.ByName(BINDING_PREFIX + 'ListRecentSourceApps'),
  runMaintenanceNow: () => Call.ByName(BINDING_PREFIX + 'RunMaintenanceNow'),
  runBenchmark: (count) => Call.ByName(BINDING_PREFIX + 'RunBenchmark', count),
  clearBenchmarkData: () => Call.ByName(BINDING_PREFIX + 'ClearBenchmarkData'),
  getUpdateStatus: () => Call.ByName(BINDING_PREFIX + 'GetUpdateStatus'),
  checkForUpdates: () => Call.ByName(BINDING_PREFIX + 'CheckForUpdates'),
  downloadAndInstallUpdate: () => Call.ByName(BINDING_PREFIX + 'DownloadAndInstallUpdate'),
  cancelUpdateDownload: () => Call.ByName(BINDING_PREFIX + 'CancelUpdateDownload'),
  openExternalURL: (url) => Call.ByName(BINDING_PREFIX + 'OpenExternalURL', url),
  restartApp: () => Call.ByName(BINDING_PREFIX + 'RestartApp'),
  resetPermissionAndRestart: (service) =>
    Call.ByName(BINDING_PREFIX + 'ResetPermissionAndRestart', service),
  listInputSources: () => Call.ByName(BINDING_PREFIX + 'ListInputSources'),
  getScreenCaptureStatus: () => Call.ByName(BINDING_PREFIX + 'GetScreenCaptureStatus'),
  requestScreenCapturePermission: () =>
    Call.ByName(BINDING_PREFIX + 'RequestScreenCapturePermission'),
  startScreenshot: () => Call.ByName(BINDING_PREFIX + 'StartScreenshot'),
  getActiveScreenshotSession: () => Call.ByName(BINDING_PREFIX + 'GetActiveScreenshotSession'),
  prepareScreenshotWindowLayer: (sessionId, windowId) =>
    Call.ByName(BINDING_PREFIX + 'PrepareScreenshotWindowLayer', sessionId, windowId),
  finishScreenshot: (input) => Call.ByName(BINDING_PREFIX + 'FinishScreenshot', input),
  cancelScreenshot: (sessionId) => Call.ByName(BINDING_PREFIX + 'CancelScreenshot', sessionId),
  startColorPicker: () => Call.ByName(BINDING_PREFIX + 'StartColorPicker'),
  getActiveColorPickerSession: () => Call.ByName(BINDING_PREFIX + 'GetActiveColorPickerSession'),
  sampleColorPickerPixel: (sessionId, x, y) =>
    Call.ByName(BINDING_PREFIX + 'SampleColorPickerPixel', sessionId, x, y),
  finishColorPicker: (input) => Call.ByName(BINDING_PREFIX + 'FinishColorPicker', input),
  cancelColorPicker: (sessionId) => Call.ByName(BINDING_PREFIX + 'CancelColorPicker', sessionId),
  getKeepAwakeStatus: () => Call.ByName(BINDING_PREFIX + 'GetKeepAwakeStatus'),
  setKeepAwake: (active) => Call.ByName(BINDING_PREFIX + 'SetKeepAwake', active),
  toggleKeepAwake: () => Call.ByName(BINDING_PREFIX + 'ToggleKeepAwake'),
  triggerWindowAction: (action) => Call.ByName(BINDING_PREFIX + 'TriggerWindowAction', action),
  getGlobalShortcutsPortalStatus: () =>
    Call.ByName(BINDING_PREFIX + 'GetGlobalShortcutsPortalStatus'),
  configureGlobalShortcuts: () => Call.ByName(BINDING_PREFIX + 'ConfigureGlobalShortcuts'),
  showPhrasesPopup: () => Call.ByName(BINDING_PREFIX + 'ShowPhrasesPopup'),
  hidePhrasesPopup: () => Call.ByName(BINDING_PREFIX + 'HidePhrasesPopup'),
  startPhrasesDrag: () => Call.ByName(BINDING_PREFIX + 'StartPhrasesDrag'),
  resetPhrasesPosition: () => Call.ByName(BINDING_PREFIX + 'ResetPhrasesPosition'),
  listPhraseGroups: () => Call.ByName(BINDING_PREFIX + 'ListPhraseGroups'),
  createPhraseGroup: (name) => Call.ByName(BINDING_PREFIX + 'CreatePhraseGroup', name),
  renamePhraseGroup: (id, name) => Call.ByName(BINDING_PREFIX + 'RenamePhraseGroup', id, name),
  reorderPhraseGroups: (orderedIds) =>
    Call.ByName(BINDING_PREFIX + 'ReorderPhraseGroups', orderedIds),
  deletePhraseGroup: (id) => Call.ByName(BINDING_PREFIX + 'DeletePhraseGroup', id),
  upsertPhraseSlot: (slot, title, content) =>
    Call.ByName(BINDING_PREFIX + 'SaveEditedPhraseSlot', slot, title, content),
  swapPhraseSlots: (groupId, slotA, slotB) =>
    Call.ByName(BINDING_PREFIX + 'SwapPhraseSlots', groupId, slotA, slotB),
  saveClipItemToPhraseSlot: (itemId, slot, title) =>
    Call.ByName(BINDING_PREFIX + 'SaveClipItemToEditedPhraseSlot', itemId, slot, title),
  pastePhrase: (groupId, slotNum, autoSubmit) =>
    Call.ByName(BINDING_PREFIX + 'PastePhrase', groupId, slotNum, autoSubmit),
  showScratchpadPopup: () => Call.ByName(BINDING_PREFIX + 'ShowScratchpadPopup'),
  hideScratchpadPopup: () => Call.ByName(BINDING_PREFIX + 'HideScratchpadPopup'),
  setScratchpadPinned: (pinned) => Call.ByName(BINDING_PREFIX + 'SetScratchpadPinned', pinned),
  startScratchpadDrag: () => Call.ByName(BINDING_PREFIX + 'StartScratchpadDrag'),
  resetScratchpadPosition: () => Call.ByName(BINDING_PREFIX + 'ResetScratchpadPosition'),
  listScratchNotes: () => Call.ByName(BINDING_PREFIX + 'ListScratchNotes'),
  createScratchNote: (title, content) =>
    Call.ByName(BINDING_PREFIX + 'CreateScratchNote', title, content),
  updateScratchNote: (id, title, content) =>
    Call.ByName(BINDING_PREFIX + 'UpdateScratchNote', id, title, content),
  reorderScratchNotes: (orderedIds) =>
    Call.ByName(BINDING_PREFIX + 'ReorderScratchNotes', orderedIds),
  deleteScratchNote: (id) => Call.ByName(BINDING_PREFIX + 'DeleteScratchNote', id),
  copyScratchText: (text) => Call.ByName(BINDING_PREFIX + 'CopyScratchText', text),
  onEvent: (name, cb) => Events.On(name, (ev: any) => cb(ev?.data ?? ev)),
}
