import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@wailsio/runtime', () => ({
  Call: {
    ByName: vi.fn(),
  },
  Events: {
    On: vi.fn(() => () => {}),
  },
}))

import PhrasesView from '../views/PhrasesView.vue'
import PopupView from '../views/PopupView.vue'
import SettingsView from '../views/SettingsView.vue'
import { setPlatformOverrideForTest } from '../utils/shortcuts'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, ClipItemSummary, PhraseGroup, PhraseSlot } from '../types/models'

function makeSlots(groupId: string, initial: Record<number, { title?: string; content: string }> = {}): PhraseSlot[] {
  return Array.from({ length: 10 }, (_, idx) => {
    const slotNum = idx + 1
    const seed = initial[slotNum]
    return {
      groupId,
      slotNum,
      title: seed?.title ?? '',
      content: seed?.content ?? '',
      updatedAt: seed ? 1000 : 0,
    }
  })
}

function makeBaseConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: 'Shift+Super+V',
    quickPhraseShortcut: 'Shift+Super+K',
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
    deviceId: 'dev-phrases-test',
    syncEnabled: true,
    syncServerUrl: 'https://sync.example.com',
    syncUserId: 'u-1',
    syncUsername: 'alice',
    deviceName: 'MacBook Pro',
    autoRelayClipboard: false,
    autoPrefetchMaxMB: 2,
    syncFilesEnabled: true,
    maxFileSyncSizeMB: 20,
    autoPrefetchFileMaxMB: 10,
    syncSettingsEnabled: true,
    ...overrides,
  }
}

function createPhrasesMockEnv() {
  let cfg = makeBaseConfig()
  let groups: PhraseGroup[] = [
    {
      id: 'grp-1',
      name: 'Vibe 常用',
      sortOrder: 1,
      createdAt: 100,
      updatedAt: 100,
      slots: makeSlots('grp-1', {
        1: { title: '继续执行', content: '继续，按你的方案修改并跑通测试' },
        10: { title: '提交代码', content: '总结当前改动并生成中文 commit message' },
      }),
    },
    {
      id: 'grp-2',
      name: 'Code Review',
      sortOrder: 2,
      createdAt: 200,
      updatedAt: 200,
      slots: makeSlots('grp-2', {
        3: { title: '并发检查', content: '重点排查锁顺序、竞态与异常分支泄漏' },
      }),
    },
  ]

  const seedItems: ClipItemSummary[] = [
    {
      id: 'clip-1',
      primaryType: 'text',
      snippet: '请先给出交互方案不要直接改代码',
      truncated: false,
      charCount: 15,
      byteSize: 45,
      previewMeta: '{}',
      sourceAppId: 'com.todesktop.230313mzl4w4u92',
      sourceAppName: 'Cursor',
      isPinned: false,
      collectionIds: [],
      copyCount: 1,
      lastCopiedAt: Date.now(),
    },
  ]

  const api: BackendAPI = {
    listItems: vi.fn(async () => ({
      items: seedItems,
      nextCursor: '',
      hasMore: false,
      totalCount: seedItems.length,
    })),
    getItemDetail: vi.fn(async (id: string) => ({
      ...seedItems[0],
      id,
      plainText: seedItems[0].snippet,
      createdAt: Date.now(),
    })),
    updateItemText: vi.fn(async () => ({ ...seedItems[0], plainText: '', createdAt: 1 })),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => 0),
    listCollections: vi.fn(async () => []),
    createCollection: vi.fn(async (name) => ({ id: 'c1', name, icon: 'folder', sortOrder: 1, itemCount: 0 })),
    renameCollection: vi.fn(async () => {}),
    deleteCollection: vi.fn(async () => {}),
    setItemCollections: vi.fn(async () => {}),
    getConfig: vi.fn(async () => ({ ...cfg })),
    updateConfig: vi.fn(async (next) => {
      cfg = { ...next }
      return { ...cfg }
    }),
    setPauseCapture: vi.fn(async (paused) => {
      cfg = { ...cfg, pauseCapture: paused }
      return { ...cfg }
    }),
    hidePopup: vi.fn(async () => {}),
    openSettingsWindow: vi.fn(async () => {}),
    openSettingsTab: vi.fn(async () => {}),
    consumePendingSettingsTab: vi.fn(async () => ''),
    setContextMenuOpen: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
    getSyncStatus: vi.fn(async () => ({
      state: 'idle' as const,
      enabled: cfg.syncEnabled,
      serverUrl: cfg.syncServerUrl,
      userId: cfg.syncUserId,
      username: cfg.syncUsername,
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 1024,
      quotaBytes: 10 * 1024 * 1024,
      lastSyncAt: Date.now(),
      pendingOutboxCount: 0,
    })),
    checkSyncAccountSwitch: vi.fn(async () => ({ needsConfirm: false })),
    syncRegister: vi.fn(),
    syncLogin: vi.fn(),
    syncLogout: vi.fn(),
    syncInitVault: vi.fn(),
    syncUnlockVault: vi.fn(),
    syncChangePassphrase: vi.fn(),
    syncResetVault: vi.fn(),
    triggerSyncNow: vi.fn(),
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
    runBenchmark: vi.fn(),
    clearBenchmarkData: vi.fn(async () => 0),
    showPhrasesPopup: vi.fn(async () => {}),
    hidePhrasesPopup: vi.fn(async () => {}),
    listPhraseGroups: vi.fn(async () => JSON.parse(JSON.stringify(groups))),
    createPhraseGroup: vi.fn(async (name: string) => {
      const created: PhraseGroup = {
        id: `grp-${groups.length + 1}`,
        name,
        sortOrder: groups.length + 1,
        createdAt: 300,
        updatedAt: 300,
        slots: makeSlots(`grp-${groups.length + 1}`),
      }
      groups.push(created)
      return created
    }),
    renamePhraseGroup: vi.fn(async (id: string, name: string) => {
      const g = groups.find((x) => x.id === id)
      if (g) g.name = name
    }),
    reorderPhraseGroups: vi.fn(async () => {}),
    deletePhraseGroup: vi.fn(async (id: string) => {
      groups = groups.filter((x) => x.id !== id)
    }),
    upsertPhraseSlot: vi.fn(async ({ groupId, slotNum }: PhraseSlot, title: string, content: string) => {
      const g = groups.find((x) => x.id === groupId)!
      const nextSlot: PhraseSlot = { groupId, slotNum, title, content, updatedAt: Date.now() }
      g.slots[slotNum - 1] = nextSlot
      return nextSlot
    }),
    swapPhraseSlots: vi.fn(async (groupId: string, slotA: number, slotB: number) => {
      const g = groups.find((x) => x.id === groupId)!
      const a = { ...g.slots[slotA - 1] }
      const b = { ...g.slots[slotB - 1] }
      g.slots[slotA - 1] = { ...b, slotNum: slotA }
      g.slots[slotB - 1] = { ...a, slotNum: slotB }
    }),
    saveClipItemToPhraseSlot: vi.fn(async (itemId: string, { groupId, slotNum }: PhraseSlot, title: string) => {
      const g = groups.find((x) => x.id === groupId)!
      const nextSlot: PhraseSlot = {
        groupId,
        slotNum,
        title,
        content: seedItems.find((i) => i.id === itemId)?.snippet ?? '',
        updatedAt: Date.now(),
      }
      g.slots[slotNum - 1] = nextSlot
      return nextSlot
    }),
    pastePhrase: vi.fn(async () => {}),
    onEvent: vi.fn(() => () => {}),
  }

  return { api }
}

describe('Quick Phrases HUD, Settings Panel, and Popup Integration', () => {
  beforeEach(() => {
    setPlatformOverrideForTest('darwin')
    localStorage.clear()
  })

  afterEach(() => {
    setPlatformOverrideForTest(null)
  })

  it('renders 10 fixed slots (1~9 and 0), tolerates un-released ⌘/⇧ on 1~0 send, supports Option+1~0 paste-only, and switches groups with ⌃2 / [ / ]', async () => {
    const { api } = createPhrasesMockEnv()
    const wrapper = mount(PhrasesView, { props: { api } })
    await flushPromises()

    // 1. 完整渲染 1~10 全部槽位，且未填槽位展示空槽位占位
    for (let s = 1; s <= 10; s++) {
      expect(wrapper.find(`[data-testid="phrase-slot-${s}"]`).exists()).toBe(true)
    }
    expect(wrapper.find('[data-testid="phrase-slot-1"]').text()).toContain('继续执行')
    expect(wrapper.find('[data-testid="phrase-slot-2"]').text()).toContain('空槽位')
    expect(wrapper.find('[data-testid="phrase-slot-10"]').text()).toContain('0')
    expect(wrapper.find('[data-testid="phrase-slot-10"]').text()).toContain('提交代码')

    // 2. 单按数字 1 -> autoSubmit = true；单按数字 0 (槽位 10) -> autoSubmit = true
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '1', code: 'Digit1' }))
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-1', 1, true)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: '0', code: 'Digit0' }))
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-1', 10, true)

    // 2b. 唤起 ⇧⌘K 后手指尚未完全松开 ⇧⌘ / ⌘ / ⇧ 时直接按 1 或 0：依然无冲突触发当前组槽位发送（绝不吞键或误切组）
    vi.mocked(api.pastePhrase!).mockClear()
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: '!', code: 'Digit1', metaKey: true, shiftKey: true }),
    )
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-1', 1, true)

    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: ')', code: 'Digit0', shiftKey: true }),
    )
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-1', 10, true)

    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: '1', code: 'Digit1', metaKey: true }),
    )
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-1', 1, true)

    // 长按自动重复事件 (repeat=true) 不重复触发发送
    const callsBeforeRepeat = vi.mocked(api.pastePhrase!).mock.calls.length
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '1', code: 'Digit1', repeat: true }))
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenCalledTimes(callsBeforeRepeat)

    // 3. macOS 按住 Option + 1（e.key 变为特殊字符 '¡'，依靠 e.code='Digit1' 识别）-> autoSubmit = false（仅粘贴不回车）
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: '¡', code: 'Digit1', altKey: true }),
    )
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-1', 1, false)

    // 4. 零冲突切组：按 ⌃2（Control+2）或 ] 切到第 2 组，随后按 3 直接发送第 2 组槽位 3
    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: '2',
        code: 'Digit2',
        ctrlKey: true,
      }),
    )
    await flushPromises()
    expect(wrapper.find('[data-testid="phrase-slot-3"]').text()).toContain('并发检查')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: '3', code: 'Digit3' }))
    await flushPromises()
    expect(api.pastePhrase).toHaveBeenLastCalledWith('grp-2', 3, true)

    // 方括号 [ / ] 循环切回第 1 组再切到第 2 组
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '[', code: 'BracketLeft' }))
    await flushPromises()
    expect(wrapper.find('[data-testid="phrase-slot-1"]').text()).toContain('继续执行')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ']', code: 'BracketRight' }))
    await flushPromises()
    expect(wrapper.find('[data-testid="phrase-slot-3"]').text()).toContain('并发检查')

    // 5. 点击空槽位弹出就地编辑器并保存
    await wrapper.find('[data-testid="phrase-slot-2"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="phrase-slot-editor"]').exists()).toBe(true)
    await wrapper.find('[data-testid="phrase-editor-title"]').setValue('架构对齐')
    await wrapper.find('[data-testid="phrase-editor-content"]').setValue('先给出架构图再实现')
    await wrapper.find('[data-testid="phrase-editor-save"]').trigger('click')
    await flushPromises()

    expect(api.upsertPhraseSlot).toHaveBeenCalledWith(expect.objectContaining({ groupId: 'grp-2', slotNum: 2, content: '' }), '架构对齐', '先给出架构图再实现')
    expect(wrapper.find('[data-testid="phrase-slot-2"]').text()).toContain('架构对齐')

    wrapper.unmount()
  })

  it('keeps the draft and the originally displayed slot when sync updates an open editor', async () => {
    const { api } = createPhrasesMockEnv()
    let onChanged: (() => void) | undefined
    vi.mocked(api.onEvent).mockImplementation((name, cb) => {
      if (name === 'phrases:changed') onChanged = () => cb({})
      return () => {}
    })
    const wrapper = mount(PhrasesView, { props: { api } })
    await flushPromises()
    const before = (await api.listPhraseGroups!())[0].slots[1]
    await wrapper.get('[data-testid="phrase-slot-2"]').trigger('click')
    await wrapper.get('[data-testid="phrase-editor-content"]').setValue('本机草稿')
    await api.upsertPhraseSlot!(before, '', '另一台设备刚保存')
    onChanged!()
    await flushPromises()
    vi.mocked(api.upsertPhraseSlot!).mockRejectedValueOnce(new Error('该槽位已更改'))
    await wrapper.get('[data-testid="phrase-editor-save"]').trigger('click')
    await flushPromises()
    expect(api.upsertPhraseSlot).toHaveBeenLastCalledWith(before, '', '本机草稿')
    expect((wrapper.get('[data-testid="phrase-editor-content"]').element as HTMLTextAreaElement).value).toBe('本机草稿')
    expect(wrapper.text()).toContain('该槽位已更改')
    wrapper.unmount()
  })

  it('handles a physical slot key during initial load and leaves IME candidate selection in the editor', async () => {
    const { api } = createPhrasesMockEnv()
    const groups = await api.listPhraseGroups!()
    let finishLoad!: (value: PhraseGroup[]) => void
    vi.mocked(api.listPhraseGroups!).mockReturnValueOnce(new Promise(resolve => { finishLoad = resolve }))
    const wrapper = mount(PhrasesView, { props: { api }, attachTo: document.body })
    const imeDigit = () => new KeyboardEvent('keydown', {
      key: 'Process', code: 'Digit1', keyCode: 229, isComposing: true, bubbles: true, cancelable: true,
    })
    try {
      window.dispatchEvent(imeDigit())
      finishLoad(groups)
      await flushPromises()
      expect(api.pastePhrase).toHaveBeenCalledTimes(1)
      expect(api.pastePhrase).toHaveBeenCalledWith('grp-1', 1, true)
      await wrapper.find('[data-testid="phrase-slot-edit-1"]').trigger('click')
      const event = imeDigit()
      wrapper.find('[data-testid="phrase-editor-content"]').element.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(false)
      expect(api.pastePhrase).toHaveBeenCalledTimes(1)
    } finally {
      wrapper.unmount()
    }
  })

  it('supports managing phrase groups/slots, recording quickPhraseShortcut, and toggling syncSettingsEnabled in SettingsView', async () => {
    const { api } = createPhrasesMockEnv()
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 切到「快捷短语」一级菜单
    await wrapper.findAll('aside nav button').find((b) => b.text().includes('快捷短语'))!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="phrases-settings-panel"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('继续执行')

    // 切到「快捷键」页验证默认显示 ⇧⌘K
    await wrapper.findAll('aside nav button').find((b) => b.text().includes('快捷键'))!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="shortcut-record-quickPhraseShortcut"]').text()).toBe('⇧⌘K')

    // 切到「云同步」页验证「同步应用偏好设置」开关存在且可切换
    await wrapper.findAll('aside nav button').find((b) => b.text().includes('云同步'))!.trigger('click')
    await flushPromises()
    const syncSettingsCheckbox = wrapper.find('[data-testid="sync-toggle-settings"]')
    expect(syncSettingsCheckbox.exists()).toBe(true)
    expect((syncSettingsCheckbox.element as HTMLInputElement).checked).toBe(true)
    await syncSettingsCheckbox.setValue(false)
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ syncSettingsEnabled: false }),
    )

    wrapper.unmount()
  })

  it('allows opening Quick Phrases from SearchBar and saving a clipboard item into a phrase slot from context menu', async () => {
    const { api } = createPhrasesMockEnv()
    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    // 顶部栏闪电按钮唤起快捷短语面板
    await wrapper.find('[data-testid="popup-phrases-btn"]').trigger('click')
    expect(api.showPhrasesPopup).toHaveBeenCalledTimes(1)

    // 右键剪贴板卡片 -> 存入快捷短语 -> 默认定位到首个空槽位 (槽位 2) -> 保存
    await wrapper.find('.group').trigger('contextmenu', { clientX: 80, clientY: 100 })
    await flushPromises()
    await wrapper.find('[data-testid="context-save-phrase"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="save-to-phrase-modal"]').exists()).toBe(true)
    await wrapper.find('[data-testid="save-phrase-title-input"]').setValue('先出方案')
    await wrapper.find('[data-testid="save-phrase-confirm-btn"]').trigger('click')
    await flushPromises()

    expect(api.saveClipItemToPhraseSlot).toHaveBeenCalledWith('clip-1', expect.objectContaining({ groupId: 'grp-1', slotNum: 2, content: '' }), '先出方案')
    wrapper.unmount()
  })

  it('supports dragging Quick Phrases popup from handle, header, and bottom bar while excluding interactive controls and restoring default position', async () => {
    const listeners = new Map<string, (data: any) => void>()
    const { api } = createPhrasesMockEnv()
    api.startPhrasesDrag = vi.fn(async () => {})
    api.resetPhrasesPosition = vi.fn(async () => {})
    api.onEvent = vi.fn((name: string, cb: (data: any) => void) => {
      listeners.set(name, cb)
      return () => listeners.delete(name)
    })

    const wrapper = mount(PhrasesView, { props: { api } })
    await flushPromises()

    const handle = wrapper.find('[data-testid="phrases-drag-handle"]')
    const titlebar = wrapper.find('[data-testid="phrases-titlebar"]')
    const statusbar = wrapper.find('[data-testid="phrases-statusbar"]')
    expect(handle.exists()).toBe(true)
    expect(titlebar.exists()).toBe(true)
    expect(statusbar.exists()).toBe(true)
    expect(wrapper.find('[data-testid="phrases-reset-pos-btn"]').exists()).toBe(false)

    // 1. 拖拽手柄、顶部空白处与底部提示栏均可触发原生拖拽，并展示右上角恢复按钮
    await handle.trigger('mousedown', { button: 0, detail: 1, clientX: 18, clientY: 16 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 19, clientY: 16 }))
    expect(api.startPhrasesDrag).toHaveBeenCalledTimes(0)

    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 28, clientY: 22 }))
    await flushPromises()
    expect(api.startPhrasesDrag).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="phrases-reset-pos-btn"]').exists()).toBe(true)

    await titlebar.trigger('mousedown', { button: 0, detail: 1, clientX: 280, clientY: 16 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 295, clientY: 20 }))
    expect(api.startPhrasesDrag).toHaveBeenCalledTimes(2)

    await statusbar.trigger('mousedown', { button: 0, detail: 1, clientX: 160, clientY: 490 })
    window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 175, clientY: 490 }))
    expect(api.startPhrasesDrag).toHaveBeenCalledTimes(3)

    // 2. 分组标签、新建分组、编辑/设置按钮及短语槽位不会误触发窗口拖动
    for (const sel of [
      '[data-testid="phrase-group-tab-1"]',
      '[data-testid="phrase-group-add-btn"]',
      '[data-testid="phrase-edit-selected-btn"]',
      '[data-testid="phrase-open-settings-btn"]',
      '[data-testid="phrase-slot-1"]',
    ]) {
      await wrapper.find(sel).trigger('mousedown', { button: 0, detail: 1, clientX: 50, clientY: 50 })
      window.dispatchEvent(new MouseEvent('mousemove', { buttons: 1, clientX: 100, clientY: 100 }))
      window.dispatchEvent(new MouseEvent('mouseup', { button: 0 }))
    }
    expect(api.startPhrasesDrag).toHaveBeenCalledTimes(3)

    // 3. 点击右上角 ↺ 恢复按钮或双击拖拽手柄均可恢复默认位置
    await wrapper.find('[data-testid="phrases-reset-pos-btn"]').trigger('click')
    await flushPromises()
    expect(api.resetPhrasesPosition).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="phrases-reset-pos-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="phrases-toast"]').text()).toBe('已恢复默认位置')

    listeners.get('phrases:shown')?.({ accessibilityTrusted: true, customPosition: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="phrases-reset-pos-btn"]').exists()).toBe(true)

    await handle.trigger('dblclick')
    await flushPromises()
    expect(api.resetPhrasesPosition).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="phrases-reset-pos-btn"]').exists()).toBe(false)

    wrapper.unmount()
  })
})
