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
import SearchBar from '../components/SearchBar.vue'
import FilterTabs from '../components/FilterTabs.vue'
import ClipCard from '../components/ClipCard.vue'
import VirtualClipList from '../components/VirtualClipList.vue'
import type { ClipItemSummary, Collection } from '../types/models'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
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
    })),
    updateConfig: vi.fn(async (cfg) => cfg),
    setPauseCapture: vi.fn(async (paused) => ({
      globalShortcut: 'Shift+Super+V',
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
    })),
    hidePopup: vi.fn(async () => {}),
    openSettingsWindow: vi.fn(async () => {}),
    setContextMenuOpen: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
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

    byNameMock.mockResolvedValueOnce(undefined)
    await defaultBackendAPI.setItemCollections('item-9', ['c1', 'c2'])
    expect(byNameMock).toHaveBeenCalledWith(
      'clipgear/internal/app.ClipGearBinding.SetItemCollections',
      'item-9',
      ['c1', 'c2'],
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

  it('FilterTabs handles builtin selection, collection creation, rename, and delete', async () => {
    const collections: Collection[] = [
      { id: 'col-1', name: '常用命令', icon: 'folder', sortOrder: 1, itemCount: 3 },
    ]
    const wrapper = mount(FilterTabs, {
      props: {
        activeFilter: 'all',
        activeCollectionId: '',
        collections,
      },
    })

    const textTab = wrapper.findAll('button').find((b) => b.text() === '文本')!
    await textTab.trigger('click')
    expect(wrapper.emitted('selectBuiltin')?.[0]).toEqual(['text'])

    // Create collection
    await wrapper.find('button[title="新建收藏分组"]').trigger('click')
    const createInput = wrapper.find('input[placeholder="分组名"]')
    await createInput.setValue('灵感片段')
    await createInput.trigger('submit')
    expect(wrapper.emitted('createCollection')?.[0]).toEqual(['灵感片段'])

    // Context menu -> rename collection
    const colBtn = wrapper.findAll('button').find((b) => b.text() === '常用命令')!
    await colBtn.trigger('contextmenu', { clientX: 100, clientY: 40 })
    const renameBtn = wrapper.findAll('button').find((b) => b.text() === '重命名分组')!
    await renameBtn.trigger('click')
    const renameInput = wrapper.find('input')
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
  })
})
