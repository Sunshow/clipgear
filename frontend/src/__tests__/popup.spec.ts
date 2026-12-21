import { mount, flushPromises } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

vi.mock('@wailsio/runtime', () => ({
  Call: {
    ByName: vi.fn(),
  },
  Events: {
    On: vi.fn(() => () => {}),
  },
}))

import PopupView from '../views/PopupView.vue'
import QuickPreviewModal from '../components/QuickPreviewModal.vue'
import type { BackendAPI } from '../api/bridge'
import type { ClipItemDetail, ClipItemSummary } from '../types/models'

function createMockAPI(seedItems: ClipItemSummary[]): BackendAPI {
  return {
    listItems: vi.fn(async () => ({
      items: seedItems,
      nextCursor: '',
      hasMore: false,
      totalCount: seedItems.length,
    })),
    getItemDetail: vi.fn(async (id: string) => {
      const found = seedItems.find((i) => i.id === id)!
      return { ...found, plainText: found.snippet + ' FULL', createdAt: found.lastCopiedAt }
    }),
    updateItemText: vi.fn(async (id: string, txt: string) => ({
      ...seedItems[0],
      id,
      snippet: txt,
      plainText: txt,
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
      deviceId: 'dev-test',
      syncEnabled: false,
      syncServerUrl: '',
      syncUserId: '',
      syncUsername: '',
      deviceName: 'MacBook Pro',
      autoRelayClipboard: false,
      autoPrefetchMaxMB: 2,
    })),
    updateConfig: vi.fn(async (c) => c),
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
      deviceId: 'dev-test',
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
      totalItems: 2,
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

const sampleItems: ClipItemSummary[] = [
  {
    id: 'item-1',
    primaryType: 'text',
    snippet: 'git@github.com:Sunshow/clipgear.git',
    truncated: false,
    charCount: 35,
    byteSize: 35,
    previewMeta: '{}',
    sourceAppId: 'com.google.antigravity',
    sourceAppName: 'Antigravity',
    isPinned: false,
    collectionIds: [],
    copyCount: 1,
    lastCopiedAt: Date.now(),
  },
  {
    id: 'item-2',
    primaryType: 'richtext',
    snippet: 'Wails v3',
    truncated: false,
    charCount: 8,
    byteSize: 24,
    previewMeta: '{"bgColor":"#1E1E20","textColor":"#F5F5F7"}',
    sourceAppId: 'com.google.Chrome',
    sourceAppName: 'Chrome',
    isPinned: true,
    collectionIds: [],
    copyCount: 2,
    lastCopiedAt: Date.now() - 1000,
  },
]

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

describe('PopupView keyboard interactions', () => {
  it('handles Space preview, Cmd+Y with keyword, Shift+Enter plain paste, Cmd+2 quick paste and 4-level Esc stack', async () => {
    const api = createMockAPI(sampleItems)
    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    // 1. 搜索框为空时按 Space 打开预览浮层
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ' }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledWith('item-1')
    expect(wrapper.text()).toContain('git@github.com:Sunshow/clipgear.git FULL')

    // 2. 点击「编辑文本」进入编辑态 -> 按 Esc 第 1 级：仅退出编辑态，预览浮层保持打开
    const editBtn = wrapper.findAll('button').find((b) => b.text() === '编辑文本')!
    await editBtn.trigger('click')
    expect(wrapper.find('textarea').exists()).toBe(true)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.text()).toContain('git@github.com:Sunshow/clipgear.git FULL')

    // 3. 按 Esc 第 2 级：关闭预览浮层，不隐藏主窗口
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.hidePopup).not.toHaveBeenCalled()

    // 4. 输入搜索词后按 Space 不应误触打开预览，而按 ⌘Y 仍可打开预览
    const input = wrapper.find('input[type="text"]')
    await input.setValue('Wails')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ' }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledTimes(1)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledTimes(2)

    // Esc 关闭预览 -> Esc 第 3 级清空搜索词 -> Esc 第 4 级隐藏主弹窗
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect((input.element as HTMLInputElement).value).toBe('')
    expect(api.hidePopup).not.toHaveBeenCalled()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.hidePopup).toHaveBeenCalledTimes(1)

    // 5. ⇧↩ 纯文本粘贴当前第 1 项，⌘2 原格式速贴第 2 项
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-1', 'plaintext')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: '2', metaKey: true }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-2', 'original')

    wrapper.unmount()
  })

  it('supports arrow navigation, Tab cycling, Cmd+P/Backspace/comma/Q/F shortcuts, IME guard, and preview text save', async () => {
    const api = createMockAPI(sampleItems)
    const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    // IME 输入法组合态按键不应误触发粘贴或隐藏
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', isComposing: true }))
    await flushPromises()
    expect(api.pasteItem).not.toHaveBeenCalled()

    // ArrowDown 选中第 2 项 -> Enter 原格式粘贴 item-2
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-2', 'original')

    // ⌘P 切换 item-2 置顶状态（item-2 初始 isPinned: true -> false）
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'p', metaKey: true }))
    await flushPromises()
    expect(api.setPinned).toHaveBeenCalledWith('item-2', false)

    // ArrowUp 回到第 1 项 -> ⌘Backspace 删除 item-1
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp' }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', metaKey: true }))
    await flushPromises()
    expect(api.deleteItem).toHaveBeenCalledWith('item-1')

    // Tab 切换到下一个内置标签（pinned）
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab' }))
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'pinned', collectionId: undefined }),
    )

    // ⌘, 打开设置，⌘Q 退出应用
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ',', metaKey: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'q', metaKey: true }))
    await flushPromises()
    expect(api.openSettingsWindow).toHaveBeenCalledTimes(1)
    expect(api.quitApp).toHaveBeenCalledTimes(1)

    // ⌘F 自动聚焦搜索框
    const searchInput = wrapper.find('input[type="text"]').element as HTMLInputElement
    searchInput.blur()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', metaKey: true }))
    expect(document.activeElement).toBe(searchInput)

    // 搜索框聚焦态打开预览浮层：焦点应离开底层搜索框并移入预览内容容器
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    const previewRoot = wrapper.findComponent(QuickPreviewModal).element as HTMLElement
    expect(document.activeElement).not.toBe(searchInput)
    expect(previewRoot.contains(document.activeElement)).toBe(true)

    // 聚焦浮层内按钮（如「编辑文本」）按 Enter 不应被全局拦截为 pasteItem
    const pasteCountBeforeBtnEnter = (api.pasteItem as ReturnType<typeof vi.fn>).mock.calls.length
    const editBtnInPreview = wrapper.findAll('button').find((b) => b.text() === '编辑文本')!
    ;(editBtnInPreview.element as HTMLButtonElement).focus()
    const btnEnterEv = new KeyboardEvent('keydown', {
      key: 'Enter',
      bubbles: true,
      cancelable: true,
    })
    editBtnInPreview.element.dispatchEvent(btnEnterEv)
    await flushPromises()
    expect(btnEnterEv.defaultPrevented).toBe(false)
    expect(api.pasteItem).toHaveBeenCalledTimes(pasteCountBeforeBtnEnter)

    // 进入编辑态聚焦 textarea，取消编辑后焦点回到预览内容容器且草稿重置
    await editBtnInPreview.trigger('click')
    await flushPromises()
    const textarea = wrapper.find('textarea')
    expect(document.activeElement).toBe(textarea.element)
    await textarea.setValue('unsaved dirty text')
    await wrapper.findAll('button').find((b) => b.text() === '取消')!.trigger('click')
    await flushPromises()
    expect(document.activeElement).not.toBe(searchInput)
    expect(previewRoot.contains(document.activeElement)).toBe(true)

    await wrapper.findAll('button').find((b) => b.text() === '编辑文本')!.trigger('click')
    await flushPromises()
    expect((wrapper.find('textarea').element as HTMLTextAreaElement).value).toBe(
      'git@github.com:Sunshow/clipgear.git FULL',
    )

    await wrapper.find('textarea').setValue('https://clipgear.dev')
    await wrapper.findAll('button').find((b) => b.text() === '保存')!.trigger('click')
    await flushPromises()
    expect(api.updateItemText).toHaveBeenCalledWith('item-1', 'https://clipgear.dev')
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.text()).toContain('https://clipgear.dev')
    expect(previewRoot.contains(document.activeElement)).toBe(true)

    // 关闭预览浮层后，焦点应恢复至原先聚焦的搜索框
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.findComponent(QuickPreviewModal).exists()).toBe(false)
    expect(document.activeElement).toBe(searchInput)

    wrapper.unmount()
  })

  it('handles context menu actions, collection toggle, inline collection input focus guard, and Wails events', async () => {
    const eventHandlers = new Map<string, (data: any) => void>()
    const api = createMockAPI(sampleItems)
    api.listCollections = vi.fn(async () => [
      { id: 'col-work', name: '工作常用', icon: 'folder', sortOrder: 1, itemCount: 1 },
    ])
    api.getAccessibilityStatus = vi.fn(async () => false)
    api.onEvent = vi.fn((name: string, cb: (data: any) => void) => {
      eventHandlers.set(name, cb)
      return () => eventHandlers.delete(name)
    })

    const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    // 未授权辅助功能时底部显示快捷授权按钮
    const permBtn = wrapper.findAll('button').find((b) => b.text() === '开启自动粘贴权限')!
    expect(permBtn.exists()).toBe(true)
    await permBtn.trigger('click')
    await flushPromises()
    expect(api.requestAccessibilityPermission).toHaveBeenCalledTimes(1)

    // 右键第 2 张卡片弹出菜单 -> 按 Esc 仅关闭右键菜单，不隐藏主窗口
    const cards = wrapper.findAll('[data-index]')
    await cards[1].find('.group').trigger('contextmenu', { clientX: 120, clientY: 200 })
    expect(api.setContextMenuOpen).toHaveBeenCalledWith(true)
    expect(wrapper.text()).toContain('收藏分组')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.setContextMenuOpen).toHaveBeenCalledWith(false)
    expect(api.hidePopup).not.toHaveBeenCalled()

    // 再次打开右键菜单并切换分组归属
    await cards[0].find('.group').trigger('contextmenu', { clientX: 100, clientY: 160 })
    const colBtn = wrapper
      .find('.fixed.z-40')
      .findAll('button')
      .find((b) => b.text().includes('工作常用'))!
    await colBtn.trigger('click')
    await flushPromises()
    expect(api.setItemCollections).toHaveBeenCalledWith('item-1', ['col-work'])

    // 点击 + 新建分组时，输入框内的回车应提交新建分组而不触发主列表粘贴
    const addColBtn = wrapper.find('button[title="新建收藏分组"]')
    await addColBtn.trigger('click')
    await flushPromises()
    const colInput = wrapper.find('input[placeholder="分组名"]')
    ;(colInput.element as HTMLInputElement).focus()
    await colInput.setValue('代码片段')
    await colInput.trigger('keydown', { key: 'Enter' })
    await colInput.trigger('submit')
    await flushPromises()
    expect(api.createCollection).toHaveBeenCalledWith('代码片段')
    expect(api.pasteItem).not.toHaveBeenCalled()

    // app:toast 与 popup:shown 事件联动
    eventHandlers.get('app:toast')?.({ message: '磁盘空间不足' })
    await flushPromises()
    expect(wrapper.text()).toContain('磁盘空间不足')

    eventHandlers.get('popup:shown')?.({ accessibilityTrusted: false })
    await flushPromises()
    expect(wrapper.text()).toContain('开启自动粘贴权限')

    wrapper.unmount()
  })

  it('refreshes list on clip:changed after maintenance purge and refreshes today tab on popup:shown', async () => {
    const eventHandlers = new Map<string, (data: any) => void>()
    let liveItems = [...sampleItems]
    const api = createMockAPI(liveItems)
    api.listItems = vi.fn(async () => ({
      items: [...liveItems],
      nextCursor: '',
      hasMore: false,
      totalCount: liveItems.length,
    }))
    api.onEvent = vi.fn((name: string, cb: (data: any) => void) => {
      eventHandlers.set(name, cb)
      return () => eventHandlers.delete(name)
    })

    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()
    expect(wrapper.text()).toContain('2 条记录')

    // 模拟后台维护按条数/保留期软删除 item-1 并推送 clip:changed(reason=deleted)
    liveItems = [sampleItems[1]]
    eventHandlers.get('clip:changed')?.({ reason: 'deleted', itemId: '' })
    await flushPromises()

    expect(wrapper.text()).toContain('1 条记录')
    expect(wrapper.text()).not.toContain('git@github.com:Sunshow/clipgear.git')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-2', 'original')

    // 切换到「今天」筛选标签：唤起悬浮窗收到 popup:shown 时主动刷新，保证跨零点即时准确
    const todayBtn = wrapper.findAll('button').find((b) => b.text() === '今天')!
    await todayBtn.trigger('click')
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'today', collectionId: undefined }),
    )

    const callsBeforeTodayShown = vi.mocked(api.listItems).mock.calls.length
    liveItems = []
    eventHandlers.get('popup:shown')?.({ accessibilityTrusted: true })
    await flushPromises()
    expect(vi.mocked(api.listItems).mock.calls.length).toBe(callsBeforeTodayShown + 1)
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'today', collectionId: undefined }),
    )
    expect(wrapper.text()).toContain('0 条记录')

    // 非「今天」筛选标签（如「全部」）唤起时无需重复重查首屏
    const allBtn = wrapper.findAll('button').find((b) => b.text() === '全部')!
    await allBtn.trigger('click')
    await flushPromises()
    const callsBeforeAllShown = vi.mocked(api.listItems).mock.calls.length
    eventHandlers.get('popup:shown')?.({ accessibilityTrusted: true })
    await flushPromises()
    expect(vi.mocked(api.listItems).mock.calls.length).toBe(callsBeforeAllShown)

    wrapper.unmount()
  })

  it('loads sync status non-blockingly, updates status bar badge on sync:status / popup:shown, and opens sync tab on click', async () => {
    const eventHandlers = new Map<string, (data: any) => void>()
    const api = createMockAPI(sampleItems)
    api.onEvent = vi.fn((name: string, cb: (data: any) => void) => {
      eventHandlers.set(name, cb)
      return () => eventHandlers.delete(name)
    })

    let resolveInitialSyncStatus!: (val: any) => void
    vi.mocked(api.getSyncStatus).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveInitialSyncStatus = resolve
        }),
    )

    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    // getSyncStatus 尚未返回时，首屏剪贴板列表绝不阻塞，且默认显示「未开启同步」
    expect(api.listItems).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('git@github.com:Sunshow/clipgear.git')
    const syncBtn = wrapper.find('[data-testid="popup-sync-status"]')
    expect(syncBtn.exists()).toBe(true)
    expect(syncBtn.text()).toContain('未开启同步')

    // 异步返回初始状态后自动更新徽标
    resolveInitialSyncStatus({
      state: 'syncing',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 1024,
      quotaBytes: 1048576,
      lastSyncAt: 1000,
      pendingOutboxCount: 2,
    })
    await flushPromises()
    expect(syncBtn.text()).toContain('同步中...')

    // 响应 sync:status 实时切换各状态徽标文案
    const emitState = async (state: string, lastError = '') => {
      eventHandlers.get('sync:status')?.({
        state,
        enabled: state !== 'disabled',
        serverUrl: 'https://sync.example.com',
        userId: 'user-1',
        username: 'alice',
        vaultInitialized: true,
        vaultEpoch: 1,
        usedBytes: 1024,
        quotaBytes: 1048576,
        lastSyncAt: 2000,
        pendingOutboxCount: 0,
        lastError,
      })
      await flushPromises()
    }

    await emitState('idle')
    expect(syncBtn.text()).toContain('已同步')

    await emitState('vault_locked')
    expect(syncBtn.text()).toContain('待解锁')

    await emitState('quota_exceeded', 'ERR_QUOTA_EXCEEDED')
    expect(syncBtn.text()).toContain('空间已满')

    await emitState('disabled')
    expect(syncBtn.text()).toContain('未开启同步')

    // popup:shown 同样非阻塞刷新同步状态
    vi.mocked(api.getSyncStatus).mockResolvedValueOnce({
      state: 'idle',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 1024,
      quotaBytes: 1048576,
      lastSyncAt: 3000,
      pendingOutboxCount: 0,
    })
    eventHandlers.get('popup:shown')?.({ accessibilityTrusted: true })
    await flushPromises()
    expect(api.getSyncStatus).toHaveBeenCalledTimes(2)
    expect(syncBtn.text()).toContain('已同步')

    // 点击底部同步状态徽标直达偏好设置「云同步」标签页
    await syncBtn.trigger('click')
    await flushPromises()
    expect(api.openSettingsTab).toHaveBeenCalledWith('sync')

    wrapper.unmount()
  })

  it('supports default Cmd+Shift+[] tab switching, Cmd+Enter plain text paste (in list & preview), and custom shortcut overrides', async () => {
    const eventHandlers = new Map<string, (data: any) => void>()
    const api = createMockAPI(sampleItems)
    api.listCollections = vi.fn(async () => [
      { id: 'col-dev', name: '开发片段', icon: 'folder', sortOrder: 1, itemCount: 2 },
    ])
    api.onEvent = vi.fn((name: string, cb: (data: any) => void) => {
      eventHandlers.set(name, cb)
      return () => eventHandlers.delete(name)
    })

    const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    // 1. 搜索框处于聚焦态时，按默认 ⇧⌘] 向右切换到「📌」(pinned)，按默认 ⇧⌘[ 向左回到「全部」再向左循环到「开发片段」分组
    const searchInput = wrapper.find('input[type="text"]').element as HTMLInputElement
    searchInput.focus()

    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: '}',
        code: 'BracketRight',
        metaKey: true,
        shiftKey: true,
      }),
    )
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'pinned', collectionId: undefined }),
    )

    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: '{',
        code: 'BracketLeft',
        metaKey: true,
        shiftKey: true,
      }),
    )
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'all', collectionId: undefined }),
    )

    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: '[',
        metaKey: true,
        shiftKey: true,
      }),
    )
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'all', collectionId: 'col-dev' }),
    )

    // 2. 选中第 2 项后按默认 ⌘↩ 进行 plain text 模式粘贴
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', metaKey: true }),
    )
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-2', 'plaintext')

    // 3. 右键菜单动态展示当前纯文本粘贴快捷键提示 (⌘↩)
    const cards = wrapper.findAll('[data-index]')
    await cards[0].find('.group').trigger('contextmenu', { clientX: 100, clientY: 160 })
    expect(wrapper.text()).toContain('纯文本粘贴 (⌘↩)')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()

    // 4. 在快速预览浮层中按 ⌘↩ 同样执行 plain text 模式粘贴
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    expect(wrapper.findComponent(QuickPreviewModal).exists()).toBe(true)
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', metaKey: true }),
    )
    await flushPromises()
    expect(api.pasteItem).toHaveBeenLastCalledWith('item-1', 'plaintext')

    // 5. 通过 config:changed 动态修改自定义快捷键：prevTab=Alt+[, nextTab=Alt+], plainPaste=Alt+Enter
    const baseCfg = await api.getConfig()
    eventHandlers.get('config:changed')?.({
      ...baseCfg,
      prevTabShortcut: 'Alt+[',
      nextTabShortcut: 'Alt+]',
      plainPasteShortcut: 'Alt+Enter',
    })
    await flushPromises()

    // 旧快捷键 ⌘↩ 不再触发粘贴，新快捷键 ⌥↩ 触发纯文本粘贴
    const pasteCountBefore = vi.mocked(api.pasteItem).mock.calls.length
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', metaKey: true }),
    )
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledTimes(pasteCountBefore)

    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', altKey: true }),
    )
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledTimes(pasteCountBefore + 1)
    expect(api.pasteItem).toHaveBeenLastCalledWith('item-1', 'plaintext')

    // 新快捷键 ⌥] 向右切回第一个内置标签「全部」
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: '“', code: 'BracketRight', altKey: true }),
    )
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'all', collectionId: undefined }),
    )

    // 右键菜单提示同步更新为 (⌥↩)
    await cards[0].find('.group').trigger('contextmenu', { clientX: 100, clientY: 160 })
    expect(wrapper.text()).toContain('纯文本粘贴 (⌥↩)')

    wrapper.unmount()
  })

  it('locates a searched or filtered item in full timeline via card icon button or context menu, clearing search/filter and supporting upward beforeCursor scroll', async () => {
    vi.useFakeTimers()
    try {
      const timelineItems: ClipItemSummary[] = Array.from({ length: 6 }, (_, i) => ({
        id: `tl-${i + 1}`,
        primaryType: i === 3 ? 'link' : 'text',
        snippet: i === 3 ? 'https://target.example.com/secret' : `neighbor clip #${i + 1}`,
        truncated: false,
        charCount: 20,
        byteSize: 20,
        previewMeta: '{}',
        sourceAppId: 'com.google.Chrome',
        sourceAppName: 'Chrome',
        isPinned: i === 3,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: 5000 - i * 100,
      }))

      const newerTopItem: ClipItemSummary = {
        id: 'tl-0',
        primaryType: 'text',
        snippet: 'newest top neighbor #0',
        truncated: false,
        charCount: 22,
        byteSize: 22,
        previewMeta: '{}',
        sourceAppId: 'com.apple.Terminal',
        sourceAppName: 'Terminal',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: 5200,
      }

      const api = createMockAPI(timelineItems)
      api.listItems = vi.fn(async (q) => {
        if (q.beforeCursor) {
          return {
            items: [newerTopItem],
            prevCursor: '',
            hasPrev: false,
            nextCursor: '',
            hasMore: false,
            totalCount: -1,
          }
        }
        let filtered = timelineItems
        if (q.filter === 'pinned') {
          filtered = filtered.filter((i) => i.isPinned)
        }
        if (q.keyword) {
          filtered = filtered.filter((i) =>
            i.snippet.toLowerCase().includes(q.keyword!.toLowerCase()),
          )
        }
        return {
          items: filtered,
          nextCursor: '',
          hasMore: false,
          totalCount: filtered.length,
        }
      })
      api.locateItem = vi.fn(async (id: string) => {
        const idx = timelineItems.findIndex((i) => i.id === id)
        return {
          items: timelineItems,
          targetIndex: idx,
          prevCursor: '5000:tl-1',
          hasPrev: true,
          nextCursor: '',
          hasMore: false,
          totalCount: 7,
        }
      })

      const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
      await flushPromises()

      // 默认「全部」无搜索词状态下不显示定位按钮
      expect(wrapper.find('[data-testid="card-locate-btn"]').exists()).toBe(false)

      // 切到「📌」标签并输入搜索词 target
      const pinnedTab = wrapper.findAll('button').find((b) => b.text() === '📌')!
      await pinnedTab.trigger('click')
      await flushPromises()

      const searchInput = wrapper.find('input[type="text"]')
      await searchInput.setValue('target')
      vi.advanceTimersByTime(150)
      await flushPromises()

      expect(wrapper.findAll('[data-index]')).toHaveLength(1)
      const locateBtn = wrapper.find('[data-testid="card-locate-btn"]')
      expect(locateBtn.exists()).toBe(true)

      // 点击卡片上的定位图标按钮：清空关键词、重置回「全部」标签、加载上下文记录并选中目标项
      await locateBtn.trigger('click')
      await flushPromises()

      expect(api.locateItem).toHaveBeenCalledWith('tl-4')
      expect((searchInput.element as HTMLInputElement).value).toBe('')
      expect(wrapper.text()).toContain('neighbor clip #3')
      expect(wrapper.text()).toContain('neighbor clip #5')
      expect(wrapper.find('[data-testid="card-locate-btn"]').exists()).toBe(false)
      // hasPrev=true（处于时间轴中段）时不展示顶部专用的 ⌘1~⌘9 角标
      expect(wrapper.text()).not.toContain('⌘1')

      // 按 Enter 验证当前选中的正是被定位的 tl-4
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
      await flushPromises()
      expect(api.pasteItem).toHaveBeenLastCalledWith('tl-4', 'original')

      // 连续按 ArrowUp 移至当前窗口第 0 项后继续按 ArrowUp，触发 beforeCursor 向上翻页加载 tl-0
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp' }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp' }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp' }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp' }))
      await flushPromises()

      expect(api.listItems).toHaveBeenCalledWith(
        expect.objectContaining({ beforeCursor: '5000:tl-1' }),
      )
      expect(wrapper.text()).toContain('newest top neighbor #0')

      // 右键菜单同样支持「定位到所在位置」
      await pinnedTab.trigger('click')
      await flushPromises()
      const pinnedCard = wrapper.findAll('[data-index]')[0]
      await pinnedCard.find('.group').trigger('contextmenu', { clientX: 80, clientY: 120 })
      const ctxLocateBtn = wrapper.find('[data-testid="context-locate-item"]')
      expect(ctxLocateBtn.exists()).toBe(true)
      await ctxLocateBtn.trigger('click')
      await flushPromises()
      expect(api.locateItem).toHaveBeenCalledTimes(2)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('supports Cmd+click multi-select, directional Shift+click / Shift+Arrow range select, Escape clear, and batch paste/delete', async () => {
    const fourItems: ClipItemSummary[] = [1, 2, 3, 4].map((n) => ({
      id: `m-${n}`,
      primaryType: 'text',
      snippet: `multi snippet ${n}`,
      truncated: false,
      charCount: 15,
      byteSize: 15,
      previewMeta: '{}',
      sourceAppId: 'com.apple.Notes',
      sourceAppName: 'Notes',
      isPinned: false,
      collectionIds: [],
      copyCount: 1,
      lastCopiedAt: 4000 - n * 100,
    }))

    const api = createMockAPI(fourItems)
    api.pasteItems = vi.fn(async () => {})
    api.deleteItems = vi.fn(async () => {})

    const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    const getCardGroups = () => wrapper.findAll('[data-index] .group')

    // 1. 默认选中 m-1，按住 ⌘ 点击第 3 张卡片 (m-3) 形成离散多选 [m-1, m-3]
    await getCardGroups()[2].trigger('click', { metaKey: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-multiselection-badge"]').text()).toContain('已选 2 项')
    const orderBadges = wrapper.findAll('[data-testid="card-selection-order"]')
    expect(orderBadges.map((b) => b.text())).toEqual(['1', '2'])

    // 按 Enter 原格式合并粘贴 [m-1, m-3]
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await flushPromises()
    expect(api.pasteItems).toHaveBeenLastCalledWith(['m-1', 'm-3'], 'original')

    // 按 ⇧↩ 纯文本合并粘贴 [m-1, m-3]
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true }))
    await flushPromises()
    expect(api.pasteItems).toHaveBeenLastCalledWith(['m-1', 'm-3'], 'plaintext')

    // 2. 按 Esc 第一步仅退出多选状态，不关闭弹窗
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-multiselection-badge"]').exists()).toBe(false)
    expect(api.hidePopup).not.toHaveBeenCalled()

    // 3. 反向连选：先普通点击第 4 张 (m-4)，再按住 Shift 点击第 2 张 (m-2)，粘贴顺序为 [m-4, m-3, m-2]
    await getCardGroups()[3].trigger('click')
    await getCardGroups()[1].trigger('click', { shiftKey: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-multiselection-badge"]').text()).toContain('已选 3 项')

    // 在已选中的卡片上右键保留多选并展示批量菜单
    await getCardGroups()[2].trigger('contextmenu', { clientX: 90, clientY: 140 })
    expect(wrapper.find('[data-testid="context-paste-multi-original"]').text()).toContain(
      '合并粘贴已选 3 项',
    )
    await wrapper.find('[data-testid="context-paste-multi-original"]').trigger('click')
    await flushPromises()
    expect(api.pasteItems).toHaveBeenLastCalledWith(['m-4', 'm-3', 'm-2'], 'original')

    // 4. 键盘 Shift+ArrowDown 连选并使用 ⌘Backspace 批量删除
    await getCardGroups()[0].trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', shiftKey: true }))
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-multiselection-badge"]').text()).toContain('已选 2 项')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', metaKey: true }))
    await flushPromises()
    expect(api.deleteItems).toHaveBeenCalledWith(['m-1', 'm-2'])

    wrapper.unmount()
  })

  it('keeps scrollTop at 0 on background copies when at top, preserves browsing position within 3-minute TTL with jump-to-latest pill, and resets to All/top after 3 minutes', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-10T07:00:00Z'))
    try {
      const eventHandlers = new Map<string, (data: any) => void>()
      const makeClip = (id: string, snippet: string, isPinned = false): ClipItemSummary => ({
        id,
        primaryType: 'text',
        snippet,
        truncated: false,
        charCount: snippet.length,
        byteSize: snippet.length,
        previewMeta: '{}',
        sourceAppId: 'com.apple.Notes',
        sourceAppName: 'Notes',
        isPinned,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now(),
      })

      let liveItems: ClipItemSummary[] = [
        makeClip('base-1', 'initial item 1', true),
        makeClip('base-2', 'initial item 2', false),
        makeClip('base-3', 'initial item 3 target', true),
        makeClip('base-4', 'initial item 4', false),
      ]

      const api = createMockAPI(liveItems)
      api.listItems = vi.fn(async (q) => {
        let filtered = [...liveItems]
        if (q.filter === 'pinned') {
          filtered = filtered.filter((i) => i.isPinned)
        }
        if (q.keyword) {
          filtered = filtered.filter((i) =>
            i.snippet.toLowerCase().includes(q.keyword!.toLowerCase()),
          )
        }
        return {
          items: filtered,
          nextCursor: '',
          hasMore: false,
          totalCount: filtered.length,
        }
      })
      api.onEvent = vi.fn((name: string, cb: (data: any) => void) => {
        eventHandlers.set(name, cb)
        return () => eventHandlers.delete(name)
      })

      const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
      await flushPromises()

      const scroller = wrapper.find('.overflow-y-auto').element as HTMLElement
      expect(scroller.scrollTop).toBe(0)

      // 1. 默认首项顶部状态下收起弹窗，后台连续新复制 2 条记录：scrollTop 绝不向下漂移，唤出即选中最新第 1 条
      eventHandlers.get('popup:hidden')?.(null)
      liveItems = [makeClip('bg-1', 'background copy 1'), ...liveItems]
      eventHandlers.get('clip:changed')?.({ reason: 'ingested', itemId: 'bg-1' })
      await flushPromises()
      liveItems = [makeClip('bg-2', 'background copy 2'), ...liveItems]
      eventHandlers.get('clip:changed')?.({ reason: 'ingested', itemId: 'bg-2' })
      await flushPromises()

      expect(scroller.scrollTop).toBe(0)
      eventHandlers.get('popup:shown')?.({ accessibilityTrusted: true })
      await flushPromises()
      expect(scroller.scrollTop).toBe(0)
      expect(wrapper.find('[data-testid="popup-jump-latest-btn"]').exists()).toBe(false)

      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
      await flushPromises()
      expect(api.pasteItem).toHaveBeenLastCalledWith('bg-2', 'original')

      // 2. 用户手动下移选中 base-2 后收起，2 分钟内（< 3 分钟 TTL）外部新复制 bg-3 再唤出：
      // 应保持选中 base-2 不跳回顶部，同时浮现「↑ 有新复制 · 回到最新」胶囊，点击一键回顶
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
      await flushPromises()
      eventHandlers.get('popup:hidden')?.(null)

      vi.advanceTimersByTime(120_000) // 2 分钟（未满 3 分钟）
      liveItems = [makeClip('bg-3', 'fresh external copy while browsing'), ...liveItems]
      eventHandlers.get('clip:changed')?.({ reason: 'ingested', itemId: 'bg-3' })
      await flushPromises()

      eventHandlers.get('popup:shown')?.({ accessibilityTrusted: true })
      await flushPromises()

      // 外部头部插入 1 条后，原先选中的 base-2 索引自动顺延补偿，按 Enter 仍准确粘贴 base-2
      const jumpBtn = wrapper.find('[data-testid="popup-jump-latest-btn"]')
      expect(jumpBtn.exists()).toBe(true)
      expect(jumpBtn.text()).toContain('↑ 有新复制 · 回到最新')

      // 点击胶囊按钮：立即回到「全部」最新第 1 条 (bg-3)，胶囊消失
      await jumpBtn.trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="popup-jump-latest-btn"]').exists()).toBe(false)
      expect(scroller.scrollTop).toBe(0)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
      await flushPromises()
      expect(api.pasteItem).toHaveBeenLastCalledWith('bg-3', 'original')

      // 3. 用户切换到「📌」分类并输入搜索词 target、滚动列表后收起；超过 3 分钟再唤出时自动清空搜索词并归位到「全部」最顶部
      const pinnedTab = wrapper.findAll('button').find((b) => b.text() === '📌')!
      await pinnedTab.trigger('click')
      await flushPromises()
      const searchInput = wrapper.find('input[type="text"]')
      await searchInput.setValue('target')
      vi.advanceTimersByTime(150)
      await flushPromises()
      scroller.scrollTop = 260
      scroller.dispatchEvent(new Event('scroll'))
      eventHandlers.get('popup:hidden')?.(null)

      // 经过 3 分 10 秒（超过 3 分钟 TTL）
      vi.advanceTimersByTime(190_000)
      liveItems = [makeClip('bg-4', 'newest clip after idle'), ...liveItems]
      eventHandlers.get('popup:shown')?.({ accessibilityTrusted: true })
      await flushPromises()

      expect((searchInput.element as HTMLInputElement).value).toBe('')
      expect(api.listItems).toHaveBeenLastCalledWith(
        expect.objectContaining({ filter: 'all', keyword: '', collectionId: undefined }),
      )
      expect(scroller.scrollTop).toBe(0)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
      await flushPromises()
      expect(api.pasteItem).toHaveBeenLastCalledWith('bg-4', 'original')

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('QuickPreviewModal specialized types', () => {
  it('renders full image preview with dimensions and marks missing files without edit button', () => {
    const imgDetail: ClipItemDetail = {
      id: 'img-1',
      primaryType: 'image',
      snippet: '[Image]',
      plainText: '',
      truncated: false,
      charCount: 0,
      byteSize: 20480,
      previewMeta: JSON.stringify({ blobHash: 'a'.repeat(64), width: 1440, height: 900 }),
      sourceAppId: 'com.apple.Preview',
      sourceAppName: 'Preview',
      isPinned: false,
      collectionIds: [],
      copyCount: 3,
      lastCopiedAt: 1000,
      createdAt: 1000,
    }
    const imgWrapper = mount(QuickPreviewModal, {
      props: { detail: imgDetail, editing: false },
    })
    expect(imgWrapper.find('img').attributes('src')).toBe(`/local-assets/blob/${'a'.repeat(64)}`)
    expect(imgWrapper.text()).toContain('1440 × 900 px')
    expect(imgWrapper.text()).not.toContain('编辑文本')
    imgWrapper.unmount()

    const fileDetail: ClipItemDetail = {
      id: 'file-1',
      primaryType: 'file',
      snippet: 'report.pdf',
      plainText: '/Users/demo/report.pdf\n/Volumes/offline/archive.zip',
      truncated: false,
      charCount: 51,
      byteSize: 51,
      previewMeta: JSON.stringify({ count: 2, firstName: 'report.pdf' }),
      sourceAppId: 'com.apple.finder',
      sourceAppName: 'Finder',
      isPinned: false,
      collectionIds: [],
      copyCount: 1,
      lastCopiedAt: 1000,
      createdAt: 1000,
      files: [
        { path: '/Users/demo/report.pdf', name: 'report.pdf', isDir: false, exists: true },
        { path: '/Volumes/offline/archive.zip', name: 'archive.zip', isDir: false, exists: false },
      ],
    }
    const fileWrapper = mount(QuickPreviewModal, {
      props: { detail: fileDetail, editing: false },
    })
    expect(fileWrapper.text()).toContain('文件已移除')
    expect(fileWrapper.text()).not.toContain('编辑文本')
    const items = fileWrapper.findAll('li')
    expect(items).toHaveLength(2)
    expect(items[1].find('span').classes()).toContain('line-through')
    fileWrapper.unmount()
  })

  it('supports Save As in QuickPreviewModal and PopupView context menu / Cmd+S, and renders synced file badges', async () => {
    const remoteFileDetail: ClipItemDetail = {
      id: 'file-remote-1',
      primaryType: 'file',
      snippet: 'design.fig',
      plainText: 'design.fig\nvideo.mp4',
      truncated: false,
      charCount: 20,
      byteSize: 2048,
      previewMeta: JSON.stringify({
        count: 2,
        firstName: 'design.fig',
        fileSync: true,
        totalBytes: 5 * 1024 * 1024,
      }),
      sourceAppId: 'com.apple.finder',
      sourceAppName: 'Finder',
      isPinned: false,
      collectionIds: [],
      copyCount: 1,
      lastCopiedAt: 2000,
      createdAt: 2000,
      files: [
        {
          path: 'design.fig',
          name: 'design.fig',
          byteSize: 512 * 1024,
          isDir: false,
          exists: true,
          synced: true,
          cached: true,
        },
        {
          path: 'video.mp4',
          name: 'video.mp4',
          byteSize: 4 * 1024 * 1024,
          isDir: false,
          exists: false,
          synced: true,
          cached: false,
        },
      ],
    }

    const modal = mount(QuickPreviewModal, {
      props: { detail: remoteFileDetail, editing: false },
    })
    expect(modal.text()).toContain('已缓存可粘贴')
    expect(modal.text()).toContain('云端按需下载')
    expect(modal.text()).toContain('2 个项目 · 5.00 MB')
    const saveBtn = modal.find('[data-testid="preview-save-as-btn"]')
    expect(saveBtn.exists()).toBe(true)
    await saveBtn.trigger('click')
    expect(modal.emitted('saveAs')).toHaveLength(1)
    modal.unmount()

    // PopupView 右键菜单与 ⌘S 快捷键触发 saveItemAs
    const seed: ClipItemSummary[] = [
      {
        id: 'file-sync-item',
        primaryType: 'file',
        snippet: 'report.pdf',
        truncated: false,
        charCount: 10,
        byteSize: 102400,
        previewMeta: JSON.stringify({
          count: 1,
          firstName: 'report.pdf',
          fileSync: true,
          totalBytes: 102400,
        }),
        sourceAppId: 'com.apple.finder',
        sourceAppName: 'Finder',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now(),
        createdAt: Date.now(),
      } as any,
      {
        id: 'text-item',
        primaryType: 'text',
        snippet: 'plain note',
        truncated: false,
        charCount: 10,
        byteSize: 10,
        previewMeta: '{}',
        sourceAppId: 'com.apple.Notes',
        sourceAppName: 'Notes',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now() - 1000,
      },
    ]
    const api = createMockAPI(seed)
    api.saveItemAs = vi.fn(async () => '/Users/demo/Saved/report.pdf')

    const popup = mount(PopupView, { props: { api } })
    await flushPromises()

    // ClipCard 展示云端同步徽标与文件体积
    expect(popup.text()).toContain('云端')
    expect(popup.text()).toContain('100.0 KB')

    // 文件条目右键菜单包含「另存为...」，文本条目不包含
    const cards = popup.findAllComponents({ name: 'ClipCard' })
    await cards[1].find('.group').trigger('contextmenu', { clientX: 80, clientY: 120 })
    expect(popup.find('[data-testid="context-save-as"]').exists()).toBe(false)

    await cards[0].find('.group').trigger('contextmenu', { clientX: 80, clientY: 100 })
    const ctxSaveBtn = popup.find('[data-testid="context-save-as"]')
    expect(ctxSaveBtn.exists()).toBe(true)
    await ctxSaveBtn.trigger('click')
    await flushPromises()
    expect(api.saveItemAs).toHaveBeenCalledTimes(1)
    expect(api.saveItemAs).toHaveBeenLastCalledWith('file-sync-item')

    // 选中文件条目按 ⌘S 直接触发另存为
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', metaKey: true }))
    await flushPromises()
    expect(api.saveItemAs).toHaveBeenCalledTimes(2)

    popup.unmount()
  })

  it('supports direct link opening and file open / reveal in folder via context menu, ⌘O, and preview modal', async () => {
    const seed: ClipItemSummary[] = [
      {
        id: 'link-item-1',
        primaryType: 'link',
        snippet: 'https://clipgear.example.com/docs',
        truncated: false,
        charCount: 33,
        byteSize: 33,
        previewMeta: JSON.stringify({ host: 'clipgear.example.com', scheme: 'https' }),
        sourceAppId: 'com.apple.Safari',
        sourceAppName: 'Safari',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now(),
      },
      {
        id: 'file-item-1',
        primaryType: 'file',
        snippet: 'design.pdf',
        truncated: false,
        charCount: 10,
        byteSize: 2048,
        previewMeta: JSON.stringify({ count: 1, firstName: 'design.pdf', totalBytes: 2048 }),
        sourceAppId: 'com.apple.finder',
        sourceAppName: 'Finder',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now() - 1000,
      },
    ]
    const api = createMockAPI(seed)
    api.openItem = vi.fn(async () => {})
    api.revealItemInFolder = vi.fn(async () => {})
    const origGetDetail = api.getItemDetail
    api.getItemDetail = vi.fn(async (id: string) => {
      const base = await origGetDetail(id)
      if (id === 'file-item-1') {
        return {
          ...base,
          files: [
            {
              path: '/Users/demo/Docs/design.pdf',
              name: 'design.pdf',
              byteSize: 2048,
              isDir: false,
              exists: true,
            },
          ],
        }
      }
      return base
    })

    const popup = mount(PopupView, { props: { api } })
    await flushPromises()

    // 1. 链接条目按 ⌘O 直接在浏览器打开
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'o', metaKey: true }))
    await flushPromises()
    expect(api.openItem).toHaveBeenCalledTimes(1)
    expect(api.openItem).toHaveBeenLastCalledWith('link-item-1', -1)

    // 2. 链接预览窗顶部按钮支持「在浏览器中打开」
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    const previewOpenLinkBtn = popup.find('[data-testid="preview-open-link-btn"]')
    expect(previewOpenLinkBtn.exists()).toBe(true)
    await previewOpenLinkBtn.trigger('click')
    await flushPromises()
    expect(api.openItem).toHaveBeenCalledTimes(2)

    // 3. 文件条目右键支持「打开文件」与「在 Finder 中显示」
    const cards = popup.findAllComponents({ name: 'ClipCard' })
    await cards[1].find('.group').trigger('contextmenu', { clientX: 80, clientY: 120 })
    const ctxOpenBtn = popup.find('[data-testid="context-open-item"]')
    const ctxRevealBtn = popup.find('[data-testid="context-reveal-item"]')
    expect(ctxOpenBtn.exists()).toBe(true)
    expect(ctxRevealBtn.exists()).toBe(true)
    await ctxRevealBtn.trigger('click')
    await flushPromises()
    expect(api.revealItemInFolder).toHaveBeenCalledTimes(1)
    expect(api.revealItemInFolder).toHaveBeenLastCalledWith('file-item-1', -1)

    // 4. 文件预览窗单行支持按索引打开与定位
    await cards[1].find('.group').trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    const rowOpenBtn = popup.find('[data-testid="preview-file-open-btn"]')
    const rowRevealBtn = popup.find('[data-testid="preview-file-reveal-btn"]')
    expect(rowOpenBtn.exists()).toBe(true)
    expect(rowRevealBtn.exists()).toBe(true)
    await rowOpenBtn.trigger('click')
    await flushPromises()
    expect(api.openItem).toHaveBeenLastCalledWith('file-item-1', 0)

    popup.unmount()
  })

  it('supports favoriting items (⌘D / context menu / ⭐ tab) and adding, displaying, and editing remarks in card, modal, and QuickPreviewModal', async () => {
    const liveItems: ClipItemSummary[] = [
      {
        id: 'fav-1',
        primaryType: 'text',
        snippet: '10.24.8.19:5432',
        truncated: false,
        charCount: 15,
        byteSize: 15,
        previewMeta: '{}',
        sourceAppId: 'com.apple.Terminal',
        sourceAppName: 'Terminal',
        isPinned: false,
        isFavorite: false,
        note: '',
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now(),
      },
      {
        id: 'fav-2',
        primaryType: 'text',
        snippet: 'normal history entry',
        truncated: false,
        charCount: 20,
        byteSize: 20,
        previewMeta: '{}',
        sourceAppId: 'com.apple.Notes',
        sourceAppName: 'Notes',
        isPinned: false,
        isFavorite: false,
        note: '',
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now() - 1000,
      },
    ]

    const api = createMockAPI(liveItems)
    api.listItems = vi.fn(async (q) => {
      let filtered = [...liveItems]
      if (q.filter === 'favorite') {
        filtered = filtered.filter((i) => i.isFavorite)
      }
      return {
        items: filtered.map((i) => ({ ...i })),
        nextCursor: '',
        hasMore: false,
        totalCount: filtered.length,
      }
    })
    api.setFavorite = vi.fn(async (id: string, fav: boolean) => {
      const target = liveItems.find((i) => i.id === id)
      if (target) target.isFavorite = fav
    })
    api.updateItemNote = vi.fn(async (id: string, note: string): Promise<ClipItemDetail> => {
      const target = liveItems.find((i) => i.id === id)!
      target.note = note
      return {
        ...target,
        plainText: target.snippet,
        createdAt: target.lastCopiedAt,
      }
    })
    api.getItemDetail = vi.fn(async (id: string): Promise<ClipItemDetail> => {
      const target = liveItems.find((i) => i.id === id)!
      return {
        ...target,
        plainText: target.snippet,
        createdAt: target.lastCopiedAt,
      }
    })

    const popup = mount(PopupView, { props: { api } })
    await flushPromises()

    // 1. 右键打开「添加备注...」弹窗，默认勾选「同时收藏此条目」，保存后卡片同时显示 ⭐ 与备注
    const cards = popup.findAllComponents({ name: 'ClipCard' })
    await cards[0].find('.group').trigger('contextmenu', { clientX: 80, clientY: 100 })
    const ctxNoteBtn = popup.find('[data-testid="context-edit-note"]')
    expect(ctxNoteBtn.exists()).toBe(true)
    await ctxNoteBtn.trigger('click')
    await flushPromises()

    expect(popup.find('[data-testid="edit-note-modal"]').exists()).toBe(true)
    const autoFavCheckbox = popup.find('[data-testid="note-modal-auto-favorite"]')
    expect((autoFavCheckbox.element as HTMLInputElement).checked).toBe(true)
    await popup.find('[data-testid="note-modal-input"]').setValue('生产订单库只读地址')
    await popup.find('[data-testid="edit-note-modal"] form').trigger('submit')
    await flushPromises()

    expect(api.updateItemNote).toHaveBeenCalledWith('fav-1', '生产订单库只读地址')
    expect(api.setFavorite).toHaveBeenCalledWith('fav-1', true)
    expect(popup.find('[data-testid="card-favorite-badge"]').exists()).toBe(true)
    expect(popup.find('[data-testid="card-note-snippet"]').text()).toContain('生产订单库只读地址')

    // 2. 切换到「⭐」收藏分类标签，仅显示已收藏条目
    await popup.find('[data-testid="filter-tab-favorite"]').trigger('click')
    await flushPromises()
    expect(api.listItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ filter: 'favorite' }),
    )
    expect(popup.findAllComponents({ name: 'ClipCard' }).length).toBe(1)

    // 3. 打开详情预览（Space / ⌘Y）：验证显示备注，并支持在详情页内直接修改备注与切换收藏
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    const noteBox = popup.find('[data-testid="preview-note-box"]')
    expect(noteBox.exists()).toBe(true)
    expect(noteBox.text()).toContain('生产订单库只读地址')
    expect(popup.find('[data-testid="preview-favorite-btn"]').text()).toContain('已收藏')

    await popup.find('[data-testid="preview-edit-note-btn"]').trigger('click')
    await flushPromises()
    await popup.find('[data-testid="preview-note-input"]').setValue('生产订单库只读地址（主备VIP）')
    await popup.find('[data-testid="preview-note-editor"]').trigger('submit')
    await flushPromises()

    expect(api.updateItemNote).toHaveBeenLastCalledWith('fav-1', '生产订单库只读地址（主备VIP）')
    expect(popup.find('[data-testid="preview-note-box"]').text()).toContain(
      '生产订单库只读地址（主备VIP）',
    )

    // 在详情页按 ⌘D 取消收藏
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'd', metaKey: true }))
    await flushPromises()
    expect(api.setFavorite).toHaveBeenLastCalledWith('fav-1', false)
    expect(popup.find('[data-testid="preview-favorite-btn"]').text()).toContain('☆ 收藏')

    popup.unmount()
  })

  it('supports dragging Clipboard popup from handle, search header blank area, and bottom statusbar, remembering custom state, and restoring default position', async () => {
    const listeners = new Map<string, (data: any) => void>()
    const api: BackendAPI = {
      ...createMockAPI(sampleItems),
      startPopupDrag: vi.fn(async () => {}),
      resetPopupPosition: vi.fn(async () => {}),
      onEvent: vi.fn((name: string, cb: (data: any) => void) => {
        listeners.set(name, cb)
        return () => listeners.delete(name)
      }),
    }

    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    const handle = wrapper.find('[data-testid="popup-drag-handle"]')
    const titlebar = wrapper.find('[data-testid="popup-titlebar"]')
    const statusbar = wrapper.find('[data-testid="popup-statusbar"]')
    expect(handle.exists()).toBe(true)
    expect(titlebar.exists()).toBe(true)
    expect(statusbar.exists()).toBe(true)
    expect(wrapper.find('[data-testid="popup-reset-pos-btn"]').exists()).toBe(false)

    // 1. 微小抖动 (<2px) 不误触发拖拽；超过阈值后移交系统原生拖拽并显示「默认位置」恢复入口
    await handle.trigger('mousedown', { button: 0, detail: 1, clientX: 16, clientY: 16 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 17, clientY: 16 }))
    expect(api.startPopupDrag).toHaveBeenCalledTimes(0)

    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 26, clientY: 22 }))
    await flushPromises()
    expect(api.startPopupDrag).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="popup-reset-pos-btn"]').exists()).toBe(true)

    // 2. 顶部搜索栏空白区与底部状态栏同样支持按住拖动
    await titlebar.trigger('mousedown', { button: 0, detail: 1, clientX: 260, clientY: 14 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 270, clientY: 20 }))
    expect(api.startPopupDrag).toHaveBeenCalledTimes(2)

    await statusbar.trigger('mousedown', { button: 0, detail: 1, clientX: 240, clientY: 748 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 252, clientY: 748 }))
    expect(api.startPopupDrag).toHaveBeenCalledTimes(3)

    // 3. 搜索输入框、工具按钮及底部同步徽章点击拖动绝不误触发窗口移动
    for (const sel of [
      'input[placeholder="Type to Search..."]',
      '[data-testid="popup-phrases-btn"]',
      '[data-testid="popup-scratchpad-btn"]',
      '[data-testid="popup-pin-btn"]',
      '[data-testid="popup-sync-status"]',
      '[data-testid="popup-reset-pos-btn"]',
    ]) {
      await wrapper.find(sel).trigger('mousedown', { button: 0, detail: 1, clientX: 40, clientY: 40 })
      window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 90, clientY: 90 }))
      window.dispatchEvent(new MouseEvent('mouseup', { button: 0 }))
    }
    expect(api.startPopupDrag).toHaveBeenCalledTimes(3)

    // 4. 点击状态栏「↺ 默认位置」按钮恢复默认，隐藏按钮并显示绿色状态提示（非红色报错吐司）
    await wrapper.find('[data-testid="popup-reset-pos-btn"]').trigger('click')
    await flushPromises()
    expect(api.resetPopupPosition).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="popup-reset-pos-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="popup-position-notice"]').text()).toBe('已恢复默认位置')

    // 5. 后端再次唤起推送 customPosition=true 时同步显示恢复按钮，双击左上角手柄同样可恢复默认
    listeners.get('popup:shown')?.({ accessibilityTrusted: true, customPosition: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-reset-pos-btn"]').exists()).toBe(true)

    await handle.trigger('dblclick')
    await flushPromises()
    expect(api.resetPopupPosition).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="popup-reset-pos-btn"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('supports Pin to top (default off) to keep clipboard open across app switches and live-compare newly copied items', async () => {
    const liveItems: ClipItemSummary[] = sampleItems.map((i) => ({ ...i }))
    const listeners = new Map<string, Set<(data: any) => void>>()
    const emit = (name: string, payload?: any) => {
      for (const cb of Array.from(listeners.get(name) ?? [])) {
        cb(payload)
      }
    }

    const api: BackendAPI = {
      ...createMockAPI(liveItems),
      listItems: vi.fn(async () => ({
        items: liveItems.map((i) => ({ ...i })),
        nextCursor: '',
        hasMore: false,
        totalCount: liveItems.length,
      })),
      getItemDetail: vi.fn(async (id: string) => {
        const found = liveItems.find((i) => i.id === id)!
        return { ...found, plainText: found.snippet + ' FULL', createdAt: found.lastCopiedAt }
      }),
      setPopupPinned: vi.fn(async () => {}),
      onEvent: vi.fn((name: string, cb: (data: any) => void) => {
        let set = listeners.get(name)
        if (!set) {
          set = new Set()
          listeners.set(name, set)
        }
        set.add(cb)
        return () => set!.delete(cb)
      }),
    }

    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    // 1. 默认不是钉住状态（aria-pressed="false"）
    const pinBtn = wrapper.find('[data-testid="popup-pin-btn"]')
    expect(pinBtn.exists()).toBe(true)
    expect(pinBtn.attributes('aria-pressed')).toBe('false')

    // 2. 点击钉住按钮开启窗口固定置顶
    await pinBtn.trigger('click')
    await flushPromises()
    expect(pinBtn.attributes('aria-pressed')).toBe('true')
    expect(api.setPopupPinned).toHaveBeenCalledWith(true)

    // 3. 钉住状态下右键菜单打开时切换到外部应用（触发 window blur）：右键菜单自动收起，钉住状态保持不变
    const firstCard = wrapper.findAllComponents({ name: 'ClipCard' })[0]
    await firstCard.find('.group').trigger('contextmenu', { clientX: 60, clientY: 90 })
    expect(wrapper.find('[data-testid="popup-context-menu"]').exists()).toBe(true)

    window.dispatchEvent(new Event('blur'))
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-context-menu"]').exists()).toBe(false)
    expect(pinBtn.attributes('aria-pressed')).toBe('true')

    // 4. 用户在外部应用复制新内容做对比：列表实时刷新，新复制项与原条目同屏并列展示
    liveItems.unshift({
      id: 'item-compare-1',
      primaryType: 'text',
      snippet: 'newly copied text for comparison',
      truncated: false,
      charCount: 32,
      byteSize: 32,
      previewMeta: '{}',
      sourceAppId: 'com.google.Chrome',
      sourceAppName: 'Chrome',
      isPinned: false,
      collectionIds: [],
      copyCount: 1,
      lastCopiedAt: Date.now() + 1000,
    })
    emit('clip:changed', { reason: 'ingested', itemId: 'item-compare-1' })
    await flushPromises()

    const cardsAfterFirstCopy = wrapper.findAllComponents({ name: 'ClipCard' })
    expect(cardsAfterFirstCopy.length).toBe(3)
    expect(cardsAfterFirstCopy[0].text()).toContain('newly copied text for comparison')
    expect(cardsAfterFirstCopy[1].text()).toContain('git@github.com:Sunshow/clipgear.git')

    // 5. 用户选中第 2 条作为对比基准，再从外部复制一条：保持基准选中项不跳走，并弹出「↑ 有新复制 · 回到最新」提示
    await cardsAfterFirstCopy[1].trigger('click')
    liveItems.unshift({
      id: 'item-compare-2',
      primaryType: 'text',
      snippet: 'second copied snippet',
      truncated: false,
      charCount: 21,
      byteSize: 21,
      previewMeta: '{}',
      sourceAppId: 'com.apple.Terminal',
      sourceAppName: 'Terminal',
      isPinned: false,
      collectionIds: [],
      copyCount: 1,
      lastCopiedAt: Date.now() + 2000,
    })
    emit('clip:changed', { reason: 'ingested', itemId: 'item-compare-2' })
    await flushPromises()

    expect(wrapper.find('[data-testid="popup-jump-latest-btn"]').exists()).toBe(true)

    // 6. 再次点击可手动取消钉住；或从后端收起（Esc / 快捷键隐藏）时自动复位为未钉住
    await pinBtn.trigger('click')
    await flushPromises()
    expect(pinBtn.attributes('aria-pressed')).toBe('false')
    expect(api.setPopupPinned).toHaveBeenLastCalledWith(false)

    await pinBtn.trigger('click')
    expect(pinBtn.attributes('aria-pressed')).toBe('true')
    emit('popup:hidden')
    await flushPromises()
    expect(pinBtn.attributes('aria-pressed')).toBe('false')

    wrapper.unmount()
  })
})
