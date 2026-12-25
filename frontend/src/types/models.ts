export type PrimaryType = 'text' | 'richtext' | 'link' | 'color' | 'image' | 'file'
export type FilterTab =
  | 'all'
  | 'pinned'
  | 'favorite'
  | 'today'
  | 'text'
  | 'image'
  | 'link'
  | 'file'
  | 'color'
export type PasteMode = 'original' | 'plaintext'

export interface ListQuery {
  filter: FilterTab
  collectionId?: string
  keyword?: string
  cursor?: string
  beforeCursor?: string
  limit: number
  includeTotal?: boolean
}

export interface ClipItemSummary {
  id: string
  primaryType: PrimaryType
  snippet: string
  truncated: boolean
  charCount: number
  byteSize: number
  previewMeta: string
  sourceAppId: string
  sourceAppName: string
  isPinned: boolean
  isFavorite?: boolean
  note?: string
  collectionIds: string[]
  copyCount: number
  lastCopiedAt: number
}

export interface ListResult {
  items: ClipItemSummary[]
  prevCursor?: string
  hasPrev?: boolean
  nextCursor: string
  hasMore: boolean
  totalCount: number
}

export interface LocateResult {
  items: ClipItemSummary[]
  targetIndex: number
  prevCursor: string
  hasPrev: boolean
  nextCursor: string
  hasMore: boolean
  totalCount: number
}

export interface FileEntryStatus {
  path: string
  name: string
  byteSize?: number
  isDir: boolean
  exists: boolean
  synced?: boolean
  cached?: boolean
}

export interface ClipItemDetail extends ClipItemSummary {
  plainText: string
  files?: FileEntryStatus[]
  createdAt: number
}

export interface Collection {
  id: string
  name: string
  icon: string
  sortOrder: number
  itemCount: number
}

export interface PhraseSlot {
  groupId: string
  slotNum: number
  title: string
  content: string
  updatedAt: number
}

export interface PhraseGroup {
  id: string
  name: string
  sortOrder: number
  slots: PhraseSlot[]
  createdAt: number
  updatedAt: number
}

export interface ScratchNote {
  id: string
  title: string
  content: string
  sortOrder: number
  createdAt: number
  updatedAt: number
}

export type KeepAwakeMode = 'display' | 'system'
export type ColorFormat = 'hex' | 'rgb' | 'hsl'

export type WindowAction =
  | 'minimize_all_toggle'
  | 'maximize'
  | 'center'
  | 'prev_monitor'
  | 'next_monitor'
  | 'left_half'
  | 'right_half'
  | 'top_half'
  | 'bottom_half'
  | 'top_left'
  | 'top_right'
  | 'bottom_left'
  | 'bottom_right'

export interface WindowActionResult {
  action: WindowAction
  minimizedCount?: number
  restoredCount?: number
}

export interface KeepAwakeStatus {
  active: boolean
  mode: KeepAwakeMode
}

export interface AppConfig {
  globalShortcut: string
  quickPhraseShortcut?: string
  scratchpadShortcut?: string
  prevTabShortcut: string
  nextTabShortcut: string
  plainPasteShortcut: string
  screenshotEnabled?: boolean
  screenshotShortcut?: string
  colorPickerEnabled?: boolean
  colorPickerFormat?: ColorFormat
  colorPickerShortcut?: string
  keepAwakeEnabled?: boolean
  keepAwakeMode?: KeepAwakeMode
  keepAwakeShortcut?: string
  windowMgmtEnabled?: boolean
  windowCenterWidthPct?: number
  windowCenterHeightPct?: number
  winMinimizeAllShortcut?: string
  winMaximizeShortcut?: string
  winCenterShortcut?: string
  winPrevMonitorShortcut?: string
  winNextMonitorShortcut?: string
  winLeftHalfShortcut?: string
  winRightHalfShortcut?: string
  winTopHalfShortcut?: string
  winBottomHalfShortcut?: string
  winTopLeftShortcut?: string
  winTopRightShortcut?: string
  winBottomLeftShortcut?: string
  winBottomRightShortcut?: string
  forcePopupInputSource?: boolean
  popupInputSourceId?: string
  popupPosition: 'tray' | 'cursor' | 'center'
  popupCustomPos?: boolean
  popupPosX?: number
  popupPosY?: number
  phrasesCustomPos?: boolean
  phrasesPosX?: number
  phrasesPosY?: number
  scratchpadCustomPos?: boolean
  scratchpadPosX?: number
  scratchpadPosY?: number
  launchAtLogin: boolean
  moveToTopOnPaste: boolean
  theme: 'system' | 'light' | 'dark'
  popupOpacity?: number
  phrasesOpacity?: number
  scratchpadOpacity?: number
  popupFontScale?: number
  phrasesFontScale?: number
  scratchpadFontScale?: number
  pauseCapture: boolean
  retentionDays: number
  maxItems: number
  maxBlobSizeMB: number
  maxTextSizeMB: number
  ignoreConcealed: boolean
  ignoredAppBundleIDs: string[]
  deviceId: string
  syncEnabled: boolean
  syncServerUrl: string
  syncUserId: string
  syncUsername: string
  deviceName: string
  autoRelayClipboard: boolean
  autoPrefetchMaxMB: number
  syncFilesEnabled?: boolean
  maxFileSyncSizeMB?: number
  autoPrefetchFileMaxMB?: number
  syncSettingsEnabled?: boolean
  autoCheckUpdates?: boolean
}

export type SyncState =
  | 'disabled'
  | 'vault_locked'
  | 'idle'
  | 'syncing'
  | 'offline'
  | 'quota_exceeded'
  | 'auth_expired'

export interface SyncStatus {
  state: SyncState
  enabled: boolean
  serverUrl: string
  userId: string
  username: string
  vaultInitialized: boolean
  vaultEpoch: number
  forwardSecrecy?: boolean
  keyGen?: number
  usedBytes: number
  quotaBytes: number
  lastSyncAt: number
  pendingOutboxCount: number
  lastError?: string
}

export interface SyncAuthInput {
  serverUrl: string
  username: string
  password: string
  inviteCode?: string
  deviceName?: string
  clearLocalOnSwitch?: boolean
}

export interface SyncAccountSwitchCheck {
  needsConfirm: boolean
  boundServerUrl?: string
  boundUsername?: string
}

export interface DeviceInfo {
  deviceId: string
  deviceName: string
  platform: string
  lastSeenAt: number
  isCurrent: boolean
}

export interface StorageStats {
  totalItems: number
  pinnedItems: number
  favoriteItems?: number
  benchmarkItems: number
  dbBytes: number
  blobsBytes: number
  thumbsBytes: number
}

export interface SourceAppSummary {
  bundleId: string
  name: string
}

export interface BenchmarkReport {
  generatedCount: number
  trigramSearchP95Ms: number
  shortSearchP95Ms: number
  firstPageP95Ms: number
}

export type UpdateState =
  | 'idle'
  | 'checking'
  | 'up_to_date'
  | 'available'
  | 'downloading'
  | 'verifying'
  | 'installing'
  | 'error'

export interface UpdateStatus {
  state: UpdateState
  currentVersion: string
  latestVersion?: string
  releaseNotes?: string
  releaseUrl?: string
  publishedAt?: string
  assetName?: string
  assetSize?: number
  downloadedBytes?: number
  totalBytes?: number
  progressPercent?: number
  canAutoInstall: boolean
  lastCheckedAt?: number
  lastError?: string
}

export interface ScreenshotWindowRect {
  id: number
  appName?: string
  title?: string
  x: number
  y: number
  w: number
  h: number
}

export interface ScreenshotSessionInfo {
  sessionId: string
  displayUrl: string
  pixelWidth: number
  pixelHeight: number
  scaleFactor: number
  windows: ScreenshotWindowRect[]
}

export interface ScreenshotWindowLayerInfo {
  windowId: number
  layerUrl: string
  pixelWidth: number
  pixelHeight: number
}

export interface ScreenshotSelectionInput {
  sessionId: string
  mode: 'region' | 'window' | 'fullscreen'
  windowId?: number
  x: number
  y: number
  w: number
  h: number
}

export interface ColorPickerSessionInfo {
  sessionId: string
  displayUrl: string
  pixelWidth: number
  pixelHeight: number
  scaleFactor: number
  format: ColorFormat
}

export interface ColorSample {
  x: number
  y: number
  r: number
  g: number
  b: number
  hex: string
  rgb: string
  hsl: string
  formatted?: string
}

export interface ColorPickInput {
  sessionId: string
  x: number
  y: number
  format: ColorFormat
}

export interface InputSourceInfo {
  id: string
  name: string
  isAscii?: boolean
}

export interface GlobalShortcutBindingInfo {
  id: string
  fullId: string
  description: string
  triggerDescription: string
}

export interface GlobalShortcutsPortalStatus {
  managedByPortal: boolean
  appId?: string
  portalVersion?: number
  canConfigureShortcuts: boolean
  isHyprland: boolean
  shortcuts?: GlobalShortcutBindingInfo[]
}
