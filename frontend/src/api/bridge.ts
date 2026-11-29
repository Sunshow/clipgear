import { Call, Events } from '@wailsio/runtime'
import type {
  AppConfig,
  BenchmarkReport,
  ClipItemDetail,
  Collection,
  ListQuery,
  ListResult,
  PasteMode,
  SourceAppSummary,
  StorageStats,
} from '../types/models'

const BINDING_PREFIX = 'clipgear/internal/app.ClipGearBinding.'

export interface BackendAPI {
  listItems(q: ListQuery): Promise<ListResult>
  getItemDetail(id: string): Promise<ClipItemDetail>
  updateItemText(id: string, newText: string): Promise<ClipItemDetail>
  pasteItem(id: string, mode: PasteMode): Promise<void>
  setPinned(id: string, pinned: boolean): Promise<void>
  deleteItem(id: string): Promise<void>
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
  openSettingsWindow(): Promise<void>
  setContextMenuOpen(open: boolean): Promise<void>
  quitApp(): Promise<void>
  getAccessibilityStatus(): Promise<boolean>
  requestAccessibilityPermission(): Promise<boolean>
  openDataDirectory(): Promise<void>
  getStorageStats(): Promise<StorageStats>
  listRecentSourceApps(): Promise<SourceAppSummary[]>
  runMaintenanceNow(): Promise<void>
  runBenchmark(count: number): Promise<BenchmarkReport>
  clearBenchmarkData(): Promise<number>
  onEvent(name: string, cb: (data: any) => void): () => void
}

export const defaultBackendAPI: BackendAPI = {
  listItems: (q) => Call.ByName(BINDING_PREFIX + 'ListItems', q),
  getItemDetail: (id) => Call.ByName(BINDING_PREFIX + 'GetItemDetail', id),
  updateItemText: (id, newText) => Call.ByName(BINDING_PREFIX + 'UpdateItemText', id, newText),
  pasteItem: (id, mode) => Call.ByName(BINDING_PREFIX + 'PasteItem', id, mode),
  setPinned: (id, pinned) => Call.ByName(BINDING_PREFIX + 'SetPinned', id, pinned),
  deleteItem: (id) => Call.ByName(BINDING_PREFIX + 'DeleteItem', id),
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
  openSettingsWindow: () => Call.ByName(BINDING_PREFIX + 'OpenSettingsWindow'),
  setContextMenuOpen: (open) => Call.ByName(BINDING_PREFIX + 'SetContextMenuOpen', open),
  quitApp: () => Call.ByName(BINDING_PREFIX + 'QuitApp'),
  getAccessibilityStatus: () => Call.ByName(BINDING_PREFIX + 'GetAccessibilityStatus'),
  requestAccessibilityPermission: () => Call.ByName(BINDING_PREFIX + 'RequestAccessibilityPermission'),
  openDataDirectory: () => Call.ByName(BINDING_PREFIX + 'OpenDataDirectory'),
  getStorageStats: () => Call.ByName(BINDING_PREFIX + 'GetStorageStats'),
  listRecentSourceApps: () => Call.ByName(BINDING_PREFIX + 'ListRecentSourceApps'),
  runMaintenanceNow: () => Call.ByName(BINDING_PREFIX + 'RunMaintenanceNow'),
  runBenchmark: (count) => Call.ByName(BINDING_PREFIX + 'RunBenchmark', count),
  clearBenchmarkData: () => Call.ByName(BINDING_PREFIX + 'ClearBenchmarkData'),
  onEvent: (name, cb) => Events.On(name, (ev: any) => cb(ev?.data ?? ev)),
}
