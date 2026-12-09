import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

vi.mock('@wailsio/runtime', () => ({
  Call: {
    ByName: vi.fn(),
  },
  Events: {
    On: vi.fn(() => () => {}),
  },
}))

import App from '../App.vue'
import PopupView from '../views/PopupView.vue'
import ScratchpadView from '../views/ScratchpadView.vue'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, ClipItemSummary, ScratchNote } from '../types/models'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

function makeConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: 'Shift+Super+V',
    quickPhraseShortcut: 'Shift+Super+K',
    scratchpadShortcut: '',
    prevTabShortcut: 'Shift+Super+[',
    nextTabShortcut: 'Shift+Super+]',
    plainPasteShortcut: 'Super+Enter',
    popupPosition: 'tray',
    launchAtLogin: false,
    moveToTopOnPaste: true,
    theme: 'system',
    pauseCapture: false,
    retentionDays: 0,
    maxItems: 0,
    maxBlobSizeMB: 50,
    maxTextSizeMB: 5,
    ignoreConcealed: true,
    ignoredAppBundleIDs: [],
    deviceId: 'dev-scratch-test',
    syncEnabled: false,
    syncServerUrl: '',
    syncUserId: '',
    syncUsername: '',
    deviceName: 'MacBook Pro',
    autoRelayClipboard: false,
    autoPrefetchMaxMB: 2,
    ...overrides,
  }
}

function createMockScratchpadAPI(seedClips: ClipItemSummary[] = []) {
  let cfg = makeConfig()
  let seq = 1
  let notes: ScratchNote[] = [
    {
      id: 'default-scratch',
      title: '随手记',
      content: '初始草稿',
      sortOrder: 1,
      createdAt: 1000,
      updatedAt: 1000,
    },
  ]
  const listeners = new Map<string, Set<(payload: any) => void>>()

  function emit(eventName: string, payload?: any) {
    const set = listeners.get(eventName)
    if (!set) return
    for (const fn of Array.from(set)) {
      fn(payload)
    }
  }

  const api: BackendAPI = {
    listItems: vi.fn(async () => ({
      items: seedClips,
      nextCursor: '',
      hasMore: false,
      totalCount: seedClips.length,
    })),
    getItemDetail: vi.fn(async (id: string) => {
      const found = seedClips.find((i) => i.id === id)
      return {
        ...(found ?? seedClips[0]),
        plainText: found?.snippet ?? '',
        createdAt: Date.now(),
      }
    }),
    updateItemText: vi.fn(async () => {
      throw new Error('unused')
    }),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => 0),
    listCollections: vi.fn(async () => []),
    createCollection: vi.fn(async () => ({ id: 'c1', name: 'c', icon: '', sortOrder: 1, itemCount: 0 })),
    renameCollection: vi.fn(async () => {}),
    deleteCollection: vi.fn(async () => {}),
    setItemCollections: vi.fn(async () => {}),
    getConfig: vi.fn(async () => ({ ...cfg })),
    updateConfig: vi.fn(async (next: AppConfig) => {
      cfg = { ...next }
      emit('config:changed', { ...cfg })
      return { ...cfg }
    }),
    setPauseCapture: vi.fn(async () => cfg),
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
    syncRegister: vi.fn(async () => {
      throw new Error('unused')
    }),
    syncLogin: vi.fn(async () => {
      throw new Error('unused')
    }),
    syncLogout: vi.fn(async () => {
      throw new Error('unused')
    }),
    syncInitVault: vi.fn(async () => {
      throw new Error('unused')
    }),
    syncUnlockVault: vi.fn(async () => {
      throw new Error('unused')
    }),
    syncChangePassphrase: vi.fn(async () => {}),
    syncResetVault: vi.fn(async () => {
      throw new Error('unused')
    }),
    triggerSyncNow: vi.fn(async () => {
      throw new Error('unused')
    }),
    listSyncDevices: vi.fn(async () => []),
    renameSyncDevice: vi.fn(async () => {}),
    revokeSyncDevice: vi.fn(async () => {}),
    getAccessibilityStatus: vi.fn(async () => true),
    requestAccessibilityPermission: vi.fn(async () => true),
    openDataDirectory: vi.fn(async () => {}),
    getStorageStats: vi.fn(async () => ({
      totalItems: 0,
      pinnedItems: 0,
      benchmarkItems: 0,
      dbBytes: 0,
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
    showScratchpadPopup: vi.fn(async () => {}),
    hideScratchpadPopup: vi.fn(async () => {}),
    setScratchpadPinned: vi.fn(async () => {}),
    startScratchpadDrag: vi.fn(async () => {}),
    resetScratchpadPosition: vi.fn(async () => {}),
    listScratchNotes: vi.fn(async () => notes.map((n) => ({ ...n }))),
    createScratchNote: vi.fn(async (title: string, content: string) => {
      const idx = notes.length + 1
      const created: ScratchNote = {
        id: `note-${++seq}`,
        title: title.trim() || `便签 ${idx}`,
        content,
        sortOrder: idx,
        createdAt: Date.now(),
        updatedAt: Date.now(),
      }
      notes.push(created)
      return { ...created }
    }),
    updateScratchNote: vi.fn(async (id: string, title: string, content: string) => {
      const found = notes.find((n) => n.id === id)
      if (!found) throw new Error('not found')
      found.title = title.trim() || found.title
      found.content = content
      found.updatedAt = Date.now()
      return { ...found }
    }),
    reorderScratchNotes: vi.fn(async (orderedIds: string[]) => {
      const map = new Map(notes.map((n) => [n.id, n]))
      notes = orderedIds
        .map((id, idx) => {
          const item = map.get(id)!
          return { ...item, sortOrder: idx + 1 }
        })
        .filter(Boolean)
    }),
    deleteScratchNote: vi.fn(async (id: string) => {
      notes = notes.filter((n) => n.id !== id)
    }),
    copyScratchText: vi.fn(async () => {}),
    onEvent(name: string, cb: (data: any) => void) {
      let set = listeners.get(name)
      if (!set) {
        set = new Set()
        listeners.set(name, set)
      }
      set.add(cb)
      return () => set!.delete(cb)
    },
  }

  return {
    api,
    emit,
    getNotes: () => notes,
    setRemoteNotes(next: ScratchNote[]) {
      notes = next
    },
  }
}

describe('Scratchpad Floating Window & Popup Integration', () => {
  it('routes ?view=scratchpad and supports multi-tab creation, auto-save flush, pin toggle, copy, delete, and dirty-draft sync guard', async () => {
    const origLocation = window.location.href
    window.history.replaceState({}, '', '/?view=scratchpad')
    window.localStorage.removeItem('clipgear:lastScratchNoteId')

    const { api, emit, getNotes, setRemoteNotes } = createMockScratchpadAPI()
    const wrapper = mount(App, { props: { api } })
    await flushPromises()

    expect(wrapper.findComponent(ScratchpadView).exists()).toBe(true)
    const editor = wrapper.find('[data-testid="scratchpad-editor"]')
    expect((editor.element as HTMLTextAreaElement).value).toBe('初始草稿')

    // 1. 编辑内容并接收远端同步事件时保留未刷盘的本地输入，按 ⌘S 立即刷盘
    await editor.setValue('正在输入中的草稿...\n第二行')
    setRemoteNotes([
      {
        id: 'default-scratch',
        title: '随手记',
        content: '远端旧版本',
        sortOrder: 1,
        createdAt: 1000,
        updatedAt: 1500,
      },
      {
        id: 'remote-note-2',
        title: '远端便签',
        content: '来自 Windows 的便签',
        sortOrder: 2,
        createdAt: 1600,
        updatedAt: 1600,
      },
    ])
    emit('scratchpad:changed', { reason: 'synced' })
    await flushPromises()
    expect((editor.element as HTMLTextAreaElement).value).toBe('正在输入中的草稿...\n第二行')
    expect(wrapper.find('[data-testid="scratchpad-tab-1"]').text()).toBe('远端便签')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', metaKey: true }))
    await flushPromises()
    expect(api.updateScratchNote).toHaveBeenCalledWith(
      'default-scratch',
      '随手记',
      '正在输入中的草稿...\n第二行',
    )

    // 2. 一键复制与钉住置顶开关
    await wrapper.find('[data-testid="scratchpad-copy-btn"]').trigger('click')
    await flushPromises()
    expect(api.copyScratchText).toHaveBeenCalledWith('正在输入中的草稿...\n第二行')

    await wrapper.find('[data-testid="scratchpad-pin-btn"]').trigger('click')
    expect(api.setScratchpadPinned).toHaveBeenCalledWith(true)

    // 3. 新建便签页、删除便签页与 Esc 自动刷盘关闭
    await wrapper.find('[data-testid="scratchpad-add-btn"]').trigger('click')
    await flushPromises()
    expect(api.createScratchNote).toHaveBeenCalledTimes(1)
    expect(getNotes().length).toBe(3)

    await wrapper.find('[data-testid="scratchpad-delete-btn"]').trigger('click')
    await flushPromises()
    expect(api.deleteScratchNote).toHaveBeenCalledTimes(1)
    expect(getNotes().length).toBe(2)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.hideScratchpadPopup).toHaveBeenCalledTimes(1)

    wrapper.unmount()
    window.history.replaceState({}, '', origLocation)
  })

  it('opens Scratchpad from SearchBar button and appends clipboard text from context menu', async () => {
    const seed: ClipItemSummary[] = [
      {
        id: 'clip-note-1',
        primaryType: 'text',
        snippet: 'TODO: 升级 clipgear-server 容器镜像',
        truncated: false,
        charCount: 30,
        byteSize: 42,
        previewMeta: '{}',
        sourceAppId: 'com.apple.Terminal',
        sourceAppName: 'Terminal',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now(),
      },
    ]
    const { api } = createMockScratchpadAPI(seed)
    const popup = mount(PopupView, { props: { api } })
    await flushPromises()

    // 顶部按钮打开随手记
    const btn = popup.find('[data-testid="popup-scratchpad-btn"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(api.showScratchpadPopup).toHaveBeenCalledTimes(1)

    // 右键「追加到随手记」
    const card = popup.findComponent({ name: 'ClipCard' })
    await card.find('.group').trigger('contextmenu', { clientX: 80, clientY: 100 })
    const appendBtn = popup.find('[data-testid="context-append-scratchpad"]')
    expect(appendBtn.exists()).toBe(true)
    await appendBtn.trigger('click')
    await flushPromises()

    expect(api.updateScratchNote).toHaveBeenCalledWith(
      'default-scratch',
      '随手记',
      '初始草稿\n\nTODO: 升级 clipgear-server 容器镜像',
    )
    expect(api.showScratchpadPopup).toHaveBeenCalledTimes(2)

    popup.unmount()
  })

  it('supports dragging from grip handle, top titlebar blank area, and bottom statusbar while excluding interactive controls and resetting position on handle double-click', async () => {
    const { api, emit } = createMockScratchpadAPI()
    const wrapper = mount(ScratchpadView, { props: { api } })
    await flushPromises()

    const handle = wrapper.find('[data-testid="scratchpad-drag-handle"]')
    const titlebar = wrapper.find('[data-testid="scratchpad-titlebar"]')
    const statusbar = wrapper.find('[data-testid="scratchpad-statusbar"]')
    expect(handle.exists()).toBe(true)
    expect(titlebar.exists()).toBe(true)
    expect(statusbar.exists()).toBe(true)

    // 1. 按住拖拽手柄：微小抖动 (<2px) 不误触发拖拽，超过阈值触发一次原生窗口拖拽
    await handle.trigger('mousedown', { button: 0, detail: 1, clientX: 20, clientY: 16 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 21, clientY: 16 }))
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(0)

    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 28, clientY: 20 }))
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(1)

    // 同一轮手势已移交系统原生拖拽后，后续 mousemove 不会重复调用
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 60, clientY: 45 }))
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(1)

    // 2. 顶部标签栏空白区与底部状态栏同样支持按住拖动
    await titlebar.trigger('mousedown', { button: 0, detail: 1, clientX: 220, clientY: 16 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 232, clientY: 24 }))
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(2)

    await statusbar.trigger('mousedown', { button: 0, detail: 1, clientX: 120, clientY: 505 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 130, clientY: 505 }))
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(3)

    // 3. 在标签按钮、钉住按钮、标题输入框、正文编辑器上按住拖动绝不误触发窗口移动
    for (const sel of [
      '[data-testid="scratchpad-tab-0"]',
      '[data-testid="scratchpad-add-btn"]',
      '[data-testid="scratchpad-pin-btn"]',
      '[data-testid="scratchpad-close-btn"]',
      '[data-testid="scratchpad-title-input"]',
      '[data-testid="scratchpad-editor"]',
    ]) {
      await wrapper.find(sel).trigger('mousedown', { button: 0, detail: 1, clientX: 50, clientY: 50 })
      window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 90, clientY: 90 }))
      window.dispatchEvent(new MouseEvent('mouseup', { button: 0 }))
    }
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(3)

    // 4. 双击左侧拖拽手柄重置回默认位置并提示状态
    await handle.trigger('dblclick')
    await flushPromises()
    expect(api.resetScratchpadPosition).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="scratchpad-save-status"]').text()).toBe('已恢复默认位置')

    // 5. 快捷键从外部收起时同步复位 pinned 状态
    await wrapper.find('[data-testid="scratchpad-pin-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="scratchpad-pin-btn"]').attributes('aria-pressed')).toBe('true')
    emit('scratchpad:hidden')
    await flushPromises()
    expect(wrapper.find('[data-testid="scratchpad-pin-btn"]').attributes('aria-pressed')).toBe('false')

    wrapper.unmount()
  })
})
