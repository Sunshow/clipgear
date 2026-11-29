export type PrimaryType = 'text' | 'richtext' | 'link' | 'color' | 'image' | 'file'
export type FilterTab = 'all' | 'pinned' | 'today' | 'text' | 'image' | 'link' | 'file' | 'color'
export type PasteMode = 'original' | 'plaintext'

export interface ListQuery {
  filter: FilterTab
  collectionId?: string
  keyword?: string
  cursor?: string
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
  collectionIds: string[]
  copyCount: number
  lastCopiedAt: number
}

export interface ListResult {
  items: ClipItemSummary[]
  nextCursor: string
  hasMore: boolean
  totalCount: number
}

export interface FileEntryStatus {
  path: string
  name: string
  isDir: boolean
  exists: boolean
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

export interface AppConfig {
  globalShortcut: string
  popupPosition: 'tray' | 'cursor' | 'center'
  launchAtLogin: boolean
  moveToTopOnPaste: boolean
  theme: 'system' | 'light' | 'dark'
  pauseCapture: boolean
  retentionDays: number
  maxItems: number
  maxBlobSizeMB: number
  maxTextSizeMB: number
  ignoreConcealed: boolean
  ignoredAppBundleIDs: string[]
  deviceId: string
}

export interface StorageStats {
  totalItems: number
  pinnedItems: number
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
