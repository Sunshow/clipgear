import { effectScope, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { byNameMock, eventsOnMock } = vi.hoisted(() => ({
  byNameMock: vi.fn(),
  eventsOnMock: vi.fn(),
}))

vi.mock('@wailsio/runtime', () => ({
  Call: {
    ByName: byNameMock,
  },
  Events: {
    On: eventsOnMock,
  },
}))

import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useTheme } from '../composables/useTheme'
import { BUILTIN_TABS, useClipboardPopup } from '../composables/useClipboardPopup'
import {
  DEFAULT_SHORTCUTS,
  canonicalizeShortcut,
  createShortcutRecorder,
  formatShortcutDisplay,
  matchesShortcut,
  recordShortcutFromEvent,
  resetGlobalHeldModifiersForTest,
  shortcutsOverlap,
  toGenericShortcut,
  validateShortcutCandidate,
} from '../utils/shortcuts'
import SearchBar from '../components/SearchBar.vue'
import FilterTabs from '../components/FilterTabs.vue'
import ClipCard from '../components/ClipCard.vue'
import VirtualClipList from '../components/VirtualClipList.vue'
import type { ClipItemSummary, Collection } from '../types/models'

const observedElements = new Set<Element>()

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe(el: Element) {
      observedElements.add(el)
    }
    unobserve(el: Element) {
      observedElements.delete(el)
    }
    disconnect() {
      observedElements.clear()
    }
  },
)

function makeItem(overrides: Partial<ClipItemSummary> = {}): ClipItemSummary {
  return {
    id: 'item-1',
    primaryType: 'text',
    snippet: 'hello clipgear',
    truncated: false,
    charCount: 14,
    byteSize: 14,
    previewMeta: '{}',
    sourceAppId: 'com.apple.Terminal',
    sourceAppName: 'Terminal',
    isPinned: false,
    collectionIds: [],
    copyCount: 1,
    lastCopiedAt: Date.now(),
    ...overrides,
  }
}

function createMockAPI(seedItems: ClipItemSummary[] = [makeItem()]): BackendAPI {
  return {
    listItems: vi.fn(async () => ({
      items: seedItems,
      nextCursor: '',
      hasMore: false,
      totalCount: seedItems.length,
    })),
    getItemDetail: vi.fn(async (id: string) => {
      const found = seedItems.find((i) => i.id === id) ?? seedItems[0]
      return {
        ...found,
        id,
        plainText: `${found.snippet} detail`,
        createdAt: found.lastCopiedAt,
      }
    }),
    updateItemText: vi.fn(async (id: string, newText: string) => ({
      ...makeItem({ id, snippet: newText }),
      plainText: newText,
      createdAt: 1000,
    })),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => 0),
    listCollections: vi.fn(async () => []),
    createCollection: vi.fn(async (name: string) => ({
      id: 'col-1',
      name,
      icon: 'folder',
      sortOrder: 1,
      itemCount: 0,
    })),
    renameCollection: vi.fn(async () => {}),
    deleteCollection: vi.fn(async () => {}),
    setItemCollections: vi.fn(async () => {}),
    getConfig: vi.fn(async () => ({
      globalShortcut: 'Shift+Super+V',
      prevTabShortcut: 'Shift+Super+[',
      nextTabShortcut: 'Shift+Super+]',
      plainPasteShortcut: 'Super+Enter',
      popupPosition: 'tray' as const,
      launchAtLogin: false,
      moveToTopOnPaste: true,
      theme: 'system' as const,
      pauseCapture: false,
      retentionDays: 0,
      maxItems: 0,
      maxBlobSizeMB: 50,
      maxTextSizeMB: 5,
      ignoreConcealed: true,
      ignoredAppBundleIDs: [],
      deviceId: 'dev-1',
      syncEnabled: false,
      syncServerUrl: '',
      syncUserId: '',
      syncUsername: '',
      deviceName: 'MacBook Pro',
      autoRelayClipboard: false,
      autoPrefetchMaxMB: 2,
    })),
    updateConfig: vi.fn(async (cfg) => cfg),
    setPauseCapture: vi.fn(async (paused) => ({
      globalShortcut: 'Shift+Super+V',
      prevTabShortcut: 'Shift+Super+[',
      nextTabShortcut: 'Shift+Super+]',
      plainPasteShortcut: 'Super+Enter',
      popupPosition: 'tray' as const,
      launchAtLogin: false,
      moveToTopOnPaste: true,
      theme: 'system' as const,
      pauseCapture: paused,
      retentionDays: 0,
      maxItems: 0,
      maxBlobSizeMB: 50,
      maxTextSizeMB: 5,
      ignoreConcealed: true,
      ignoredAppBundleIDs: [],
      deviceId: 'dev-1',
      syncEnabled: false,
      syncServerUrl: '',
      syncUserId: '',
      syncUsername: '',
      deviceName: 'MacBook Pro',
      autoRelayClipboard: false,
      autoPrefetchMaxMB: 2,
    })),
    hidePopup: vi.fn(async () => {}),
    openSettingsWindow: vi.fn(async () => {}),
    openSettingsTab: vi.fn(async () => {}),
    consumePendingSettingsTab: vi.fn(async () => ''),
    setContextMenuOpen: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
    getSyncStatus: vi.fn(async () => ({
      state: 'disabled' as const,
      enabled: false,
      serverUrl: '',
      userId: '',
      username: '',
      vaultInitialized: false,
      vaultEpoch: 0,
      usedBytes: 0,
      quotaBytes: 0,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    checkSyncAccountSwitch: vi.fn(async () => ({ needsConfirm: false })),
    syncRegister: vi.fn(async (input) => ({
      state: 'vault_locked' as const,
      enabled: true,
      serverUrl: input.serverUrl,
      userId: 'user-1',
      username: input.username,
      vaultInitialized: false,
      vaultEpoch: 0,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    syncLogin: vi.fn(async (input) => ({
      state: 'vault_locked' as const,
      enabled: true,
      serverUrl: input.serverUrl,
      userId: 'user-1',
      username: input.username,
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    syncLogout: vi.fn(async () => ({
      state: 'disabled' as const,
      enabled: false,
      serverUrl: '',
      userId: '',
      username: '',
      vaultInitialized: false,
      vaultEpoch: 0,
      usedBytes: 0,
      quotaBytes: 0,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    syncInitVault: vi.fn(async () => ({
      state: 'idle' as const,
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    syncUnlockVault: vi.fn(async () => ({
      state: 'idle' as const,
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    syncChangePassphrase: vi.fn(async () => {}),
    syncResetVault: vi.fn(async () => ({
      state: 'idle' as const,
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 2,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })),
    triggerSyncNow: vi.fn(async () => ({
      state: 'idle' as const,
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1000,
      pendingOutboxCount: 0,
    })),
    listSyncDevices: vi.fn(async () => []),
    renameSyncDevice: vi.fn(async () => {}),
    revokeSyncDevice: vi.fn(async () => {}),
    getAccessibilityStatus: vi.fn(async () => true),
    requestAccessibilityPermission: vi.fn(async () => true),
    openDataDirectory: vi.fn(async () => {}),
    getStorageStats: vi.fn(async () => ({
      totalItems: 1,
      pinnedItems: 0,
      benchmarkItems: 0,
      dbBytes: 1024,
      blobsBytes: 0,
      thumbsBytes: 0,
    })),
    listRecentSourceApps: vi.fn(async () => []),
    runMaintenanceNow: vi.fn(async () => {}),
    runBenchmark: vi.fn(async () => ({
      generatedCount: 0,
      trigramSearchP95Ms: 0,
      shortSearchP95Ms: 0,
      firstPageP95Ms: 0,
    })),
    clearBenchmarkData: vi.fn(async () => 0),
    onEvent: vi.fn(() => () => {}),
  }
}

describe('defaultBackendAPI Wails runtime bridge', () => {
  beforeEach(() => {
    byNameMock.mockReset()
    eventsOnMock.mockReset()
  })

  it('dispatches RPC calls to ClipGearBinding methods and unwraps Wails events', async () => {
    byNameMock.mockResolvedValueOnce({ items: [], nextCursor: '', hasMore: false, totalCount: 0 })
    await defaultBackendAPI.listItems({ filter: 'all', limit: 50 })
    expect(byNameMock).toHaveBeenCalledWith('clipgear/internal/app.ClipGearBinding.ListItems', {
      filter: 'all',
      limit: 50,
    })

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.pasteItem('item-9', 'plaintext')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.PasteItem',
      'item-9',
      'plaintext',
    )

    byNameMock.mockResolvedValueOnce({
      items: [],
      targetIndex: 0,
      prevCursor: '',
      hasPrev: false,
      nextCursor: '',
      hasMore: false,
      totalCount: 0,
    })
    await defaultBackendAPI.locateItem!('item-9')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.LocateItem',
      'item-9',
    )

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.pasteItems!(['item-1', 'item-2'], 'original')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.PasteItems',
      ['item-1', 'item-2'],
      'original',
    )

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.deleteItems!(['item-1', 'item-2'])
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.DeleteItems',
      ['item-1', 'item-2'],
    )

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.setItemCollections('item-9', ['c1', 'c2'])
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.SetItemCollections',
      'item-9',
      ['c1', 'c2'],
    )

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.openSettingsTab('sync')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.OpenSettingsTab',
      'sync',
    )

    byNameMock.mockResolvedValueOnce('sync')
    expect(await defaultBackendAPI.consumePendingSettingsTab()).toBe('sync')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.ConsumePendingSettingsTab',
    )

    byNameMock.mockResolvedValueOnce({ needsConfirm: true, boundUsername: 'alice' })
    await defaultBackendAPI.checkSyncAccountSwitch('https://sync.example.com', 'bob')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.CheckSyncAccountSwitch',
      'https://sync.example.com',
      'bob',
    )

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.syncChangePassphrase('old-p', 'new-p')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.SyncChangePassphrase',
      'old-p',
      'new-p',
    )

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.renameSyncDevice('dev-2', 'iMac')
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.RenameSyncDevice',
      'dev-2',
      'iMac',
    )

    let capturedHandler: ((ev: any) => void) | null = null
    const offFn = vi.fn()
    eventsOnMock.mockImplementationOnce((_name: string, cb: (ev: any) => void) => {
      capturedHandler = cb
      return offFn
    })

    const received: any[] = []
    const unsub = defaultBackendAPI.onEvent('app:toast', (payload) => received.push(payload))
    capturedHandler!({ data: { message: 'hello' } })
    capturedHandler!('raw-payload')
    expect(received).toEqual([{ message: 'hello' }, 'raw-payload'])
    unsub()
    expect(offFn).toHaveBeenCalledTimes(1)
  })
})

describe('useTheme composable', () => {
  const originalMatchMedia = window.matchMedia

  afterEach(() => {
    window.matchMedia = originalMatchMedia
    document.documentElement.classList.remove('dark')
  })

  it('toggles dark class across light, dark, and reactive system media queries', async () => {
    let mediaMatches = false
    const listeners = new Set<() => void>()
    window.matchMedia = vi.fn().mockImplementation(() => ({
      get matches() {
        return mediaMatches
      },
      addEventListener: (_ev: string, fn: () => void) => listeners.add(fn),
      removeEventListener: (_ev: string, fn: () => void) => listeners.delete(fn),
    })) as any

    const mode = ref<'system' | 'light' | 'dark'>('light')
    const scope = effectScope()
    scope.run(() => {
      useTheme(mode)
    })

    expect(document.documentElement.classList.contains('dark')).toBe(false)

    mode.value = 'dark'
    await nextTick()
    expect(document.documentElement.classList.contains('dark')).toBe(true)

    mode.value = 'system'
    await nextTick()
    expect(document.documentElement.classList.contains('dark')).toBe(false)

    mediaMatches = true
    listeners.forEach((fn) => fn())
    expect(document.documentElement.classList.contains('dark')).toBe(true)

    scope.stop()
    expect(listeners.size).toBe(0)
  })
})

describe('useClipboardPopup composable', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('supports pagination, debounced search, tab cycling, preview toggle, and 4-level Escape stack', async () => {
    vi.useFakeTimers()
    const itemA = makeItem({ id: 'a', snippet: 'alpha' })
    const itemB = makeItem({ id: 'b', snippet: 'beta' })
    const itemC = makeItem({ id: 'c', snippet: 'gamma' })
    const api = createMockAPI([itemA, itemB])

    vi.mocked(api.listItems)
      .mockResolvedValueOnce({
        items: [itemA, itemB],
        nextCursor: 'cur-1',
        hasMore: true,
        totalCount: 3,
      })
      .mockResolvedValueOnce({
        items: [itemC],
        nextCursor: '',
        hasMore: false,
        totalCount: -1,
      })

    const popup = useClipboardPopup(api)
    await popup.refreshFirstPage()
    expect(popup.items.value.map((i) => i.id)).toEqual(['a', 'b'])
    expect(popup.hasMore.value).toBe(true)
    expect(popup.totalCount.value).toBe(3)

    await popup.loadNextPage()
    expect(popup.items.value.map((i) => i.id)).toEqual(['a', 'b', 'c'])
    expect(popup.hasMore.value).toBe(false)

    // Debounced keyword search
    popup.selectedIndex.value = 2
    popup.setKeywordDebounced('clip')
    expect(popup.selectedIndex.value).toBe(0)
    expect(api.listItems).toHaveBeenCalledTimes(2)
    vi.advanceTimersByTime(120)
    await flushPromises()
    expect(api.listItems).toHaveBeenCalledTimes(3)
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ keyword: 'clip', filter: 'all', includeTotal: true }),
    )

    // Cycle through builtin tabs + custom collections
    popup.collections.value = [
      { id: 'col-work', name: '工作', icon: 'folder', sortOrder: 1, itemCount: 2 },
    ]
    popup.selectBuiltinTab('all')
    await flushPromises()
    popup.cycleTab(-1)
    await flushPromises()
    expect(popup.activeCollectionId.value).toBe('col-work')

    popup.cycleTab(1)
    await flushPromises()
    expect(popup.activeCollectionId.value).toBe('')
    expect(popup.activeFilter.value).toBe(BUILTIN_TABS[0].key)

    // Toggle preview and 4-level Escape stack
    await popup.togglePreview()
    expect(popup.previewDetail.value?.id).toBe('a')
    popup.isEditingPreview.value = true

    // Level 1: exit editing mode
    await popup.handleEscape()
    expect(popup.isEditingPreview.value).toBe(false)
    expect(popup.previewDetail.value).not.toBeNull()

    // Level 2: close preview modal
    await popup.handleEscape()
    expect(popup.previewDetail.value).toBeNull()
    expect(popup.keyword.value).toBe('clip')

    // Level 3: clear keyword and refresh
    await popup.handleEscape()
    expect(popup.keyword.value).toBe('')
    expect(api.hidePopup).not.toHaveBeenCalled()

    // Level 4: hide popup window
    await popup.handleEscape()
    expect(api.hidePopup).toHaveBeenCalledTimes(1)

    // Paste clears preview and calls pasteItem
    await popup.togglePreview()
    await popup.triggerPaste(0, 'plaintext')
    expect(popup.previewDetail.value).toBeNull()
    expect(api.pasteItem).toHaveBeenCalledWith('a', 'plaintext')
  })

  it('guards against out-of-order list/preview responses, cleans up on scope dispose, and handles background rejections', async () => {
    vi.useFakeTimers()
    const itemStale = makeItem({ id: 'stale-1', snippet: 'stale result' })
    const itemStalePage2 = makeItem({ id: 'stale-2', snippet: 'stale page 2' })
    const itemFresh = makeItem({ id: 'fresh-1', snippet: 'fresh result' })
    const api = createMockAPI([itemFresh])

    let resolveSlowRefresh!: (val: any) => void
    let resolveStalePage2!: (val: any) => void
    let resolveSlowDetail!: (val: any) => void

    vi.mocked(api.listItems)
      // 1. Initial load with hasMore=true so we can trigger loadNextPage
      .mockResolvedValueOnce({
        items: [itemStale],
        nextCursor: 'cursor-page-2',
        hasMore: true,
        totalCount: 2,
      })
      // 2. In-flight loadNextPage that resolves late
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveStalePage2 = resolve
          }),
      )
      // 3. Slow refreshFirstPage (e.g. 1-char scan)
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveSlowRefresh = resolve
          }),
      )
      // 4. Fast refreshFirstPage (e.g. tab switch) resolving before #2 and #3
      .mockResolvedValueOnce({
        items: [itemFresh],
        nextCursor: '',
        hasMore: false,
        totalCount: 1,
      })

    const popup = useClipboardPopup(api)
    await popup.refreshFirstPage()
    expect(popup.items.value.map((i) => i.id)).toEqual(['stale-1'])

    // Start loadNextPage (call #2, still pending)
    const nextPagePromise = popup.loadNextPage()
    // Start slow tab query (call #3, still pending)
    popup.selectBuiltinTab('text')
    // Start fast tab query (call #4, resolves immediately)
    popup.selectBuiltinTab('image')
    await flushPromises()

    expect(popup.items.value.map((i) => i.id)).toEqual(['fresh-1'])
    expect(popup.hasMore.value).toBe(false)

    // Now resolve the stale page-2 response and slow first-page response
    resolveStalePage2({
      items: [itemStalePage2],
      nextCursor: 'cursor-page-3',
      hasMore: true,
      totalCount: -1,
    })
    resolveSlowRefresh({
      items: [itemStale],
      nextCursor: 'cursor-stale',
      hasMore: true,
      totalCount: 99,
    })
    await nextPagePromise
    await flushPromises()

    // Neither stale response may overwrite or append onto fresh state
    expect(popup.items.value.map((i) => i.id)).toEqual(['fresh-1'])
    expect(popup.hasMore.value).toBe(false)
    expect(popup.totalCount.value).toBe(1)
    const callsAfterStale = vi.mocked(api.listItems).mock.calls.length
    await popup.loadNextPage()
    expect(vi.mocked(api.listItems).mock.calls.length).toBe(callsAfterStale)

    // Guard togglePreview if dismissed before getItemDetail resolves
    vi.mocked(api.getItemDetail).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveSlowDetail = resolve
        }),
    )
    const previewPromise = popup.togglePreview()
    await popup.handleEscape()
    resolveSlowDetail({
      ...itemFresh,
      plainText: 'late detail',
      createdAt: 1000,
    })
    await previewPromise
    expect(popup.previewDetail.value).toBeNull()

    // Fire-and-forget rejection handling + scope disposal timer cleanup
    vi.mocked(api.listItems).mockRejectedValueOnce(new Error('db busy'))
    const scope = effectScope()
    const scopedPopup = scope.run(() => useClipboardPopup(api))!
    scopedPopup.selectBuiltinTab('pinned')
    await flushPromises()
    expect(scopedPopup.toastMessage.value).toContain('db busy')

    const callsBeforeDispose = vi.mocked(api.listItems).mock.calls.length
    scopedPopup.setKeywordDebounced('pending-after-dispose')
    scope.stop()
    vi.advanceTimersByTime(200)
    await flushPromises()
    expect(vi.mocked(api.listItems).mock.calls.length).toBe(callsBeforeDispose)
  })
})

describe('Core Popup Components', () => {
  it('SearchBar emits input, clear, resume, openSettings and exposes focus helpers', async () => {
    const wrapper = mount(SearchBar, {
      attachTo: document.body,
      props: { modelValue: 'abc', paused: true },
    })

    const input = wrapper.find('input')
    await input.setValue('xyz')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['xyz'])

    // Clear button
    await wrapper.findAll('button')[0].trigger('click')
    expect(wrapper.emitted('update:modelValue')?.[1]).toEqual([''])

    // Paused badge
    const resumeBtn = wrapper.findAll('button').find((b) => b.text().includes('已暂停'))!
    await resumeBtn.trigger('click')
    expect(wrapper.emitted('resume')).toHaveLength(1)

    // Settings button
    const settingsBtn = wrapper.find('button[title="偏好设置 (⌘,)"]')
    await settingsBtn.trigger('click')
    expect(wrapper.emitted('openSettings')).toHaveLength(1)

    ;(wrapper.vm as any).focus()
    expect((wrapper.vm as any).isFocused()).toBe(true)
    wrapper.unmount()
  })

  it('FilterTabs handles builtin selection, collection creation, rename, delete, focus, and dark-mode classes', async () => {
    const collections: Collection[] = [
      { id: 'col-1', name: '常用命令', icon: 'folder', sortOrder: 1, itemCount: 3 },
    ]
    const wrapper = mount(FilterTabs, {
      attachTo: document.body,
      props: {
        activeFilter: 'all',
        activeCollectionId: '',
        collections,
      },
    })

    const textTab = wrapper.findAll('button').find((b) => b.text() === '文本')!
    await textTab.trigger('click')
    expect(wrapper.emitted('selectBuiltin')?.[0]).toEqual(['text'])

    // Create collection dynamically focuses input
    await wrapper.find('button[title="新建收藏分组"]').trigger('click')
    await nextTick()
    const createInput = wrapper.find('input[placeholder="分组名"]')
    expect(document.activeElement).toBe(createInput.element)
    await createInput.setValue('灵感片段')
    await createInput.trigger('submit')
    expect(wrapper.emitted('createCollection')?.[0]).toEqual(['灵感片段'])

    // Context menu -> rename collection dynamically focuses input and applies dark-mode text classes
    const colBtn = wrapper.findAll('button').find((b) => b.text() === '常用命令')!
    await colBtn.trigger('contextmenu', { clientX: 100, clientY: 40 })
    const renameBtn = wrapper.findAll('button').find((b) => b.text() === '重命名分组')!
    await renameBtn.trigger('click')
    await nextTick()
    const renameInput = wrapper.find('input')
    expect(document.activeElement).toBe(renameInput.element)
    expect(renameInput.classes()).toContain('text-neutral-900')
    expect(renameInput.classes()).toContain('dark:text-neutral-100')
    expect(renameInput.classes()).toContain('focus:outline-none')
    await renameInput.setValue('终端命令')
    await renameInput.trigger('submit')
    expect(wrapper.emitted('renameCollection')?.[0]).toEqual([
      { id: 'col-1', name: '终端命令' },
    ])

    // Context menu -> delete collection
    const colBtnAgain = wrapper.findAll('button').find((b) => b.text() === '常用命令')!
    await colBtnAgain.trigger('contextmenu', { clientX: 100, clientY: 40 })
    const deleteBtn = wrapper.findAll('button').find((b) => b.text() === '删除分组')!
    await deleteBtn.trigger('click')
    expect(wrapper.emitted('deleteCollection')?.[0]).toEqual(['col-1'])
    wrapper.unmount()
  })

  it('ClipCard renders richtext colors, image thumbnails, color swatches, file counts, and ⌘1-9 badges', () => {
    const richWrapper = mount(ClipCard, {
      props: {
        item: makeItem({
          primaryType: 'richtext',
          snippet: 'styled code',
          isPinned: true,
          previewMeta: JSON.stringify({ bgColor: '#1E1E20', textColor: '#F5F5F7' }),
        }),
        index: 0,
        selected: true,
      },
    })
    expect(richWrapper.text()).toContain('📌')
    expect(richWrapper.text()).toContain('⌘1')
    expect((richWrapper.element as HTMLElement).style.backgroundColor).toBe('rgb(30, 30, 32)')

    const imgWrapper = mount(ClipCard, {
      props: {
        item: makeItem({
          primaryType: 'image',
          previewMeta: JSON.stringify({ thumbReady: true, blobHash: 'abc123', width: 800, height: 600 }),
        }),
        index: 9,
        selected: false,
      },
    })
    expect(imgWrapper.find('img[alt="clipboard image"]').attributes('src')).toBe(
      '/local-assets/thumb/abc123',
    )
    expect(imgWrapper.text()).not.toContain('⌘10')

    const fileWrapper = mount(ClipCard, {
      props: {
        item: makeItem({
          primaryType: 'file',
          snippet: 'report.pdf',
          previewMeta: JSON.stringify({ firstName: 'report.pdf', count: 3 }),
        }),
        index: 2,
        selected: false,
      },
    })
    expect(fileWrapper.text()).toContain('report.pdf')
    expect(fileWrapper.text()).toContain('等 3 个文件')
  })

  it('VirtualClipList renders empty state and emits select, paste, contextMenu, and reachBottom', async () => {
    const emptyWrapper = mount(VirtualClipList, {
      props: { items: [], selectedIndex: 0 },
    })
    expect(emptyWrapper.text()).toContain('暂无匹配的剪贴板记录')

    const items = [makeItem({ id: '1', snippet: 'first' }), makeItem({ id: '2', snippet: 'second' })]
    const listWrapper = mount(VirtualClipList, {
      props: { items, selectedIndex: 0 },
    })
    await nextTick()
    const cards = listWrapper.findAllComponents(ClipCard)
    expect(cards.length).toBeGreaterThanOrEqual(2)

    await cards[1].trigger('click')
    expect(listWrapper.emitted('select')?.[0]).toEqual([1])

    await cards[0].trigger('dblclick')
    expect(listWrapper.emitted('paste')?.[0]).toEqual([0])

    await cards[0].trigger('contextmenu', { clientX: 50, clientY: 60 })
    expect(listWrapper.emitted('contextMenu')?.[0]).toEqual([
      { item: items[0], x: 50, y: 60 },
    ])

    const scrollContainer = listWrapper.element as HTMLElement
    Object.defineProperty(scrollContainer, 'scrollHeight', { value: 500, configurable: true })
    Object.defineProperty(scrollContainer, 'scrollTop', { value: 360, configurable: true })
    Object.defineProperty(scrollContainer, 'clientHeight', { value: 100, configurable: true })
    await listWrapper.trigger('scroll')
    expect(listWrapper.emitted('reachBottom')).toHaveLength(1)
    listWrapper.unmount()
  })

  it('VirtualClipList keys measurements by item id across prepend and unobserves unmounted rows', async () => {
    observedElements.clear()
    const heightBySnippet: Record<string, number> = {
      tall: 130,
      short: 56,
      prepended: 64,
    }
    const offsetHeightSpy = vi
      .spyOn(HTMLElement.prototype, 'offsetHeight', 'get')
      .mockImplementation(function (this: HTMLElement) {
        const text = this.textContent || ''
        for (const [k, h] of Object.entries(heightBySnippet)) {
          if (text.includes(k)) return h
        }
        return 0
      })

    try {
      const tall = makeItem({ id: 'id-tall', snippet: 'tall' })
      const short = makeItem({ id: 'id-short', snippet: 'short' })
      const prepended = makeItem({ id: 'id-prepended', snippet: 'prepended' })

      const wrapper = mount(VirtualClipList, {
        attachTo: document.body,
        props: { items: [tall, short], selectedIndex: 0 },
      })
      await nextTick()
      await nextTick()

      // Prepend a new item at index 0: 'id-tall' moves to index 1, 'id-short' moves to index 2
      await wrapper.setProps({ items: [prepended, tall, short] })
      await nextTick()
      await nextTick()

      const row2 = wrapper.find('[data-index="2"]').element as HTMLElement
      // start of index 2 should equal prepended(64) + tall(130) = 194px
      expect(row2.style.transform).toBe('translateY(194px)')

      // Removing a row must forward null to measureElement so detached row elements are unobserved
      const rowElementsBefore = Array.from(observedElements).filter((el) =>
        el.hasAttribute('data-index'),
      )
      expect(rowElementsBefore.length).toBe(3)

      await wrapper.setProps({ items: [prepended] })
      await nextTick()

      const detachedStillObserved = Array.from(observedElements).filter(
        (el) => el.hasAttribute('data-index') && !el.isConnected,
      )
      expect(detachedStillObserved).toHaveLength(0)
      wrapper.unmount()
    } finally {
      offsetHeightSpy.mockRestore()
    }
  })
})

describe('shortcuts utility', () => {
  it('records, matches, formats, and validates macOS combinations including shifted brackets and Enter', () => {
    // 1. macOS 按下 Cmd+Shift+[ 时，WebKit 汇报 key='{' 且 code='BracketLeft'
    const cmdShiftLeftBracket = new KeyboardEvent('keydown', {
      key: '{',
      code: 'BracketLeft',
      metaKey: true,
      shiftKey: true,
    })
    expect(recordShortcutFromEvent(cmdShiftLeftBracket)).toBe('Shift+Super+[')
    expect(matchesShortcut(cmdShiftLeftBracket, 'Shift+Super+[')).toBe(true)
    expect(matchesShortcut(cmdShiftLeftBracket, 'Super+[')).toBe(false)
    expect(formatShortcutDisplay('Shift+Super+[')).toBe('⇧⌘[')

    // 2. 无 code 的合成键盘事件同样兼容匹配
    const syntheticRightBracket = new KeyboardEvent('keydown', {
      key: ']',
      metaKey: true,
      shiftKey: true,
    })
    expect(matchesShortcut(syntheticRightBracket, 'Shift+Super+]')).toBe(true)
    expect(formatShortcutDisplay('Shift+Super+]')).toBe('⇧⌘]')

    // 3. Cmd+Enter 纯文本粘贴录制与显示
    const cmdEnter = new KeyboardEvent('keydown', {
      key: 'Enter',
      code: 'Enter',
      metaKey: true,
    })
    expect(recordShortcutFromEvent(cmdEnter)).toBe('Super+Enter')
    expect(matchesShortcut(cmdEnter, 'Super+Enter')).toBe(true)
    expect(formatShortcutDisplay('Super+Enter')).toBe('⌘↩')

    // 4. 规范化与冲突检测
    expect(canonicalizeShortcut('cmd+shift+]')).toBe('Shift+Super+]')
    expect(
      validateShortcutCandidate('nextTabShortcut', 'Shift+Super+[', DEFAULT_SHORTCUTS),
    ).toContain('切换到左侧标签')
    expect(
      validateShortcutCandidate('plainPasteShortcut', 'Super+F', DEFAULT_SHORTCUTS),
    ).toContain('聚焦搜索框')
    expect(
      validateShortcutCandidate('globalShortcut', 'Super+Q', DEFAULT_SHORTCUTS),
    ).toContain('退出应用')
    expect(
      validateShortcutCandidate('plainPasteShortcut', 'Alt+Enter', DEFAULT_SHORTCUTS),
    ).toBeNull()
  })

  it('supports double-tap modifiers, Fn single/double tap, and left/right modifier distinction', () => {
    resetGlobalHeldModifiersForTest()
    expect(canonicalizeShortcut('doubletap+leftoption')).toBe('DoubleTap+LeftAlt')
    expect(canonicalizeShortcut('DoubleTap+RightCmd')).toBe('DoubleTap+RightSuper')
    expect(canonicalizeShortcut('fn')).toBe('Fn')
    expect(canonicalizeShortcut('DoubleTap+Fn')).toBe('DoubleTap+Fn')
    expect(canonicalizeShortcut('rightoption+v')).toBe('RightAlt+V')

    expect(formatShortcutDisplay('DoubleTap+LeftAlt', 'darwin')).toBe('双击 左⌥')
    expect(formatShortcutDisplay('DoubleTap+RightSuper', 'darwin')).toBe('双击 右⌘')
    expect(formatShortcutDisplay('DoubleTap+Alt', 'darwin')).toBe('双击 ⌥')
    expect(formatShortcutDisplay('Fn', 'darwin')).toBe('Fn')
    expect(formatShortcutDisplay('DoubleTap+Fn', 'darwin')).toBe('双击 Fn')
    expect(formatShortcutDisplay('RightAlt+V', 'darwin')).toBe('右⌥V')
    expect(formatShortcutDisplay('DoubleTap+LeftSuper', 'windows')).toBe('双击 左Win')
    expect(formatShortcutDisplay('RightAlt+V', 'windows')).toBe('右Alt+V')

    expect(shortcutsOverlap('LeftAlt+V', 'RightAlt+V')).toBe(false)
    expect(shortcutsOverlap('DoubleTap+LeftAlt', 'DoubleTap+RightAlt')).toBe(false)
    expect(shortcutsOverlap('Fn', 'DoubleTap+Fn')).toBe(false)
    expect(shortcutsOverlap('LeftAlt+V', 'Alt+V')).toBe(true)
    expect(shortcutsOverlap('DoubleTap+RightSuper', 'DoubleTap+Super')).toBe(true)
    expect(toGenericShortcut('LeftShift+RightSuper+V')).toBe('Shift+Super+V')
    expect(toGenericShortcut('DoubleTap+LeftAlt')).toBe('DoubleTap+Alt')

    // System reserved Super+Q blocks RightSuper+Q; Windows rejects Fn
    expect(
      validateShortcutCandidate('globalShortcut', 'RightSuper+Q', DEFAULT_SHORTCUTS, 'darwin'),
    ).toContain('退出应用')
    expect(
      validateShortcutCandidate('globalShortcut', 'Fn', DEFAULT_SHORTCUTS, 'windows'),
    ).toContain('仅支持 macOS')
    expect(
      validateShortcutCandidate('plainPasteShortcut', 'DoubleTap+Alt', DEFAULT_SHORTCUTS, 'darwin'),
    ).toContain('弹窗内快捷键')

    // Sided matchesShortcut distinguishes LeftAlt+Enter vs RightAlt+Enter
    const enterWithAlt = new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', altKey: true })
    expect(matchesShortcut(enterWithAlt, 'LeftAlt+Enter', { leftAlt: true })).toBe(true)
    expect(matchesShortcut(enterWithAlt, 'LeftAlt+Enter', { rightAlt: true })).toBe(false)
    expect(matchesShortcut(enterWithAlt, 'RightAlt+Enter', { rightAlt: true })).toBe(true)

    // Stateful recorder: double-tap LeftAlt, RightSuper+V combo, and native Fn double-tap
    const recorded: string[] = []
    const hints: string[] = []
    const rec = createShortcutRecorder(
      {
        onRecorded: (sc) => recorded.push(sc),
        onCancel: () => {},
        onPendingHintChange: (h) => hints.push(h),
      },
      'darwin',
    )

    rec.handleKeyDown(new KeyboardEvent('keydown', { key: 'Alt', code: 'AltLeft', altKey: true }), 100)
    rec.handleKeyUp(new KeyboardEvent('keyup', { key: 'Alt', code: 'AltLeft', altKey: false }), 150)
    expect(hints[hints.length - 1]).toContain('左⌥')
    rec.handleKeyDown(new KeyboardEvent('keydown', { key: 'Alt', code: 'AltLeft', altKey: true }), 240)
    rec.handleKeyUp(new KeyboardEvent('keyup', { key: 'Alt', code: 'AltLeft', altKey: false }), 290)
    expect(recorded).toEqual(['DoubleTap+LeftAlt'])

    rec.handleKeyDown(new KeyboardEvent('keydown', { key: 'Meta', code: 'MetaRight', metaKey: true }), 500)
    rec.handleKeyDown(new KeyboardEvent('keydown', { key: 'v', code: 'KeyV', metaKey: true }), 540)
    expect(recorded).toEqual(['DoubleTap+LeftAlt', 'RightSuper+V'])

    rec.handleNativeFnTransition(true, 1000)
    rec.handleNativeFnTransition(false, 1045)
    rec.handleNativeFnTransition(true, 1140)
    rec.handleNativeFnTransition(false, 1185)
    expect(recorded).toEqual(['DoubleTap+LeftAlt', 'RightSuper+V', 'DoubleTap+Fn'])
  })
})
