import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'

vi.mock('@wailsio/runtime', () => ({
  Call: {
    ByName: vi.fn(),
  },
  Events: {
    On: vi.fn(() => () => {}),
  },
}))

import ColorPickerView from '../views/ColorPickerView.vue'
import PhrasesView from '../views/PhrasesView.vue'
import PopupView from '../views/PopupView.vue'
import ScratchpadView from '../views/ScratchpadView.vue'
import ScreenshotView from '../views/ScreenshotView.vue'
import type { BackendAPI } from '../api/bridge'
import type {
  AppConfig,
  ClipItemDetail,
  ClipItemSummary,
  ColorPickerSessionInfo,
  PhraseGroup,
  ScreenshotSelectionInput,
  ScreenshotSessionInfo,
} from '../types/models'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

interface FakeTouchInit {
  identifier?: number
  clientX: number
  clientY: number
  target?: EventTarget | null
}

function makeTouch(init: FakeTouchInit): Touch {
  return {
    identifier: init.identifier ?? 1,
    clientX: init.clientX,
    clientY: init.clientY,
    screenX: init.clientX,
    screenY: init.clientY,
    pageX: init.clientX,
    pageY: init.clientY,
    radiusX: 12,
    radiusY: 12,
    rotationAngle: 0,
    force: 1,
    target: (init.target ?? document.body) as EventTarget,
  }
}

function dispatchTouch(
  target: EventTarget,
  type: 'touchstart' | 'touchmove' | 'touchend' | 'touchcancel',
  activeTouches: FakeTouchInit[],
  changedTouches?: FakeTouchInit[],
): Event {
  const ev = new Event(type, { bubbles: true, cancelable: true })
  const touchesArr = activeTouches.map((t) => makeTouch({ ...t, target: t.target ?? target }))
  const changedArr = (changedTouches ?? activeTouches).map((t) =>
    makeTouch({ ...t, target: t.target ?? target }),
  )
  Object.defineProperty(ev, 'touches', { value: touchesArr })
  Object.defineProperty(ev, 'targetTouches', { value: touchesArr })
  Object.defineProperty(ev, 'changedTouches', { value: changedArr })
  target.dispatchEvent(ev)
  return ev
}

function makeConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: 'Shift+Super+V',
    quickPhraseShortcut: 'Shift+Super+K',
    scratchpadShortcut: 'Shift+Super+N',
    prevTabShortcut: 'Shift+Super+[',
    nextTabShortcut: 'Shift+Super+]',
    plainPasteShortcut: 'Super+Enter',
    screenshotEnabled: true,
    screenshotShortcut: '',
    colorPickerEnabled: true,
    colorPickerFormat: 'hex',
    colorPickerShortcut: '',
    keepAwakeEnabled: false,
    keepAwakeMode: 'display',
    keepAwakeShortcut: '',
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
    deviceId: 'dev-touch-test',
    syncEnabled: false,
    syncServerUrl: '',
    syncUserId: '',
    syncUsername: '',
    deviceName: 'Touch Tablet',
    autoRelayClipboard: false,
    autoPrefetchMaxMB: 2,
    ...overrides,
  }
}

function makeClipItem(id: string, snippet: string): ClipItemSummary {
  const now = Date.now()
  return {
    id,
    primaryType: 'text',
    snippet,
    truncated: false,
    charCount: snippet.length,
    byteSize: snippet.length,
    sourceAppId: 'foot',
    sourceAppName: 'Foot Terminal',
    isPinned: false,
    isFavorite: false,
    note: '',
    copyCount: 1,
    lastCopiedAt: now,
    previewMeta: '{}',
    collectionIds: [],
  }
}

function createTouchMockAPI() {
  let activeScreenshot: ScreenshotSessionInfo | null = null
  let activeColorPicker: ColorPickerSessionInfo | null = null
  const cfg = makeConfig()
  const items: ClipItemSummary[] = [
    makeClipItem('clip-1', 'first touch clip'),
    makeClipItem('clip-2', 'second touch clip'),
  ]
  const groups: PhraseGroup[] = [
    {
      id: 'grp-1',
      name: '常用指令',
      sortOrder: 1,
      createdAt: Date.now(),
      updatedAt: Date.now(),
      slots: Array.from({ length: 10 }, (_, idx) => ({
        groupId: 'grp-1',
        slotNum: idx + 1,
        title: idx === 0 ? '构建验证' : '',
        content: idx === 0 ? 'pnpm test && pnpm build' : '',
        updatedAt: Date.now(),
      })),
    },
    {
      id: 'grp-2',
      name: '代码审查',
      sortOrder: 2,
      createdAt: Date.now(),
      updatedAt: Date.now(),
      slots: [],
    },
  ]

  const api: BackendAPI = {
    listItems: vi.fn(async () => ({
      items,
      nextCursor: '',
      hasMore: false,
      totalCount: items.length,
    })),
    getItemDetail: vi.fn(
      async (id: string): Promise<ClipItemDetail> => ({
        ...items.find((i) => i.id === id)!,
        plainText: items.find((i) => i.id === id)?.snippet ?? '',
        createdAt: Date.now(),
      }),
    ),
    updateItemText: vi.fn(async () => ({}) as any),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    setFavorite: vi.fn(async () => {}),
    updateItemNote: vi.fn(async () => ({}) as any),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => 0),
    listCollections: vi.fn(async () => [
      { id: 'col-touch', name: '触控收藏', icon: '', sortOrder: 1, itemCount: 1 },
    ]),
    createCollection: vi.fn(async (name) => ({
      id: 'col-new',
      name,
      icon: '',
      sortOrder: 2,
      itemCount: 0,
    })),
    renameCollection: vi.fn(async () => {}),
    deleteCollection: vi.fn(async () => {}),
    setItemCollections: vi.fn(async () => {}),
    getConfig: vi.fn(async () => ({ ...cfg })),
    updateConfig: vi.fn(async (next) => ({ ...next })),
    setPauseCapture: vi.fn(async () => ({ ...cfg })),
    hidePopup: vi.fn(async () => {}),
    startPopupDrag: vi.fn(async () => {}),
    resetPopupPosition: vi.fn(async () => {}),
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
    syncRegister: vi.fn(async () => ({}) as any),
    syncLogin: vi.fn(async () => ({}) as any),
    syncLogout: vi.fn(async () => ({}) as any),
    syncInitVault: vi.fn(async () => ({}) as any),
    syncUnlockVault: vi.fn(async () => ({}) as any),
    syncChangePassphrase: vi.fn(async () => {}),
    syncResetVault: vi.fn(async () => ({}) as any),
    triggerSyncNow: vi.fn(async () => ({}) as any),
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
    getActiveScreenshotSession: vi.fn(async () => activeScreenshot),
    prepareScreenshotWindowLayer: vi.fn(async (_sid, windowId) => ({
      windowId,
      layerUrl: `/local-assets/screenshot/s1/window/${windowId}.png`,
      pixelWidth: 400,
      pixelHeight: 300,
    })),
    finishScreenshot: vi.fn(async () => {}),
    cancelScreenshot: vi.fn(async () => {}),
    getActiveColorPickerSession: vi.fn(async () => activeColorPicker),
    sampleColorPickerPixel: vi.fn(async (_sid, x, y) => ({
      x,
      y,
      r: 34,
      g: 139,
      b: 230,
      hex: '#228BE6',
      rgb: 'rgb(34, 139, 230)',
      hsl: 'hsl(208, 80%, 52%)',
    })),
    finishColorPicker: vi.fn(async (input) => ({
      x: input.x,
      y: input.y,
      r: 34,
      g: 139,
      b: 230,
      hex: '#228BE6',
      rgb: 'rgb(34, 139, 230)',
      hsl: 'hsl(208, 80%, 52%)',
      formatted: '#228BE6',
    })),
    cancelColorPicker: vi.fn(async () => {}),
    listPhraseGroups: vi.fn(async () => groups),
    pastePhrase: vi.fn(async () => {}),
    startPhrasesDrag: vi.fn(async () => {}),
    resetPhrasesPosition: vi.fn(async () => {}),
    listScratchNotes: vi.fn(async () => [
      {
        id: 'note-1',
        title: '随手记',
        content: 'touch draft',
        sortOrder: 1,
        createdAt: Date.now(),
        updatedAt: Date.now(),
      },
    ]),
    startScratchpadDrag: vi.fn(async () => {}),
    resetScratchpadPosition: vi.fn(async () => {}),
    onEvent: vi.fn(() => () => {}),
  }

  return {
    api,
    setScreenshotSession(s: ScreenshotSessionInfo | null) {
      activeScreenshot = s
    },
    setColorPickerSession(s: ColorPickerSessionInfo | null) {
      activeColorPicker = s
    },
  }
}

describe('Touchscreen Support & Optimizations', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('supports touch region selection, handle resize, box move, accidental outside-tap guard, window tap with jitter, and double-tap confirm in ScreenshotView', async () => {
    vi.useFakeTimers()
    const { api, setScreenshotSession } = createTouchMockAPI()
    setScreenshotSession({
      sessionId: 'sc-touch-1',
      displayUrl: '/local-assets/screenshot/sc-touch-1/display.png',
      pixelWidth: 2000,
      pixelHeight: 1200,
      scaleFactor: 2,
      windows: [{ id: 88, appName: 'Foot', title: 'Terminal', x: 200, y: 200, w: 600, h: 400 }],
    })

    Object.defineProperty(window, 'innerWidth', { value: 1000, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 600, configurable: true })

    const wrapper = mount(ScreenshotView, { props: { api }, attachTo: document.body })
    await flushPromises()
    vi.advanceTimersByTime(50)
    await flushPromises()

    const overlayEl = wrapper.get('[data-testid="screenshot-overlay"]').element

    // 1. 触控框选自由区域：CSS 坐标 (300, 150) -> (550, 350)，对应 2x 物理像素 (600, 300, 500x400)
    const ts = dispatchTouch(overlayEl, 'touchstart', [{ identifier: 7, clientX: 300, clientY: 150 }])
    expect(ts.defaultPrevented).toBe(true)
    dispatchTouch(window, 'touchmove', [{ identifier: 7, clientX: 550, clientY: 350 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 7, clientX: 550, clientY: 350 }])
    await flushPromises()

    expect(wrapper.get('[data-testid="screenshot-size-badge"]').text()).toBe('500 × 400')
    expect(wrapper.find('[data-testid="screenshot-toolbar"]').exists()).toBe(true)

    // 模拟浏览器可能滞后派发的合成鼠标点击，确认不会破坏当前选区
    await wrapper
      .get('[data-testid="screenshot-overlay"]')
      .trigger('mousedown', { button: 0, clientX: 10, clientY: 10 })
    window.dispatchEvent(new MouseEvent('mouseup', { button: 0, clientX: 10, clientY: 10 }))
    await flushPromises()
    expect(wrapper.get('[data-testid="screenshot-size-badge"]').text()).toBe('500 × 400')

    // 2. 触控拖拽右下角控制锚点缩放：(550, 350) -> (600, 400)，尺寸变为 600 x 500
    const seHandleEl = wrapper.get('[data-testid="screenshot-handle-se"]').element
    dispatchTouch(seHandleEl, 'touchstart', [{ identifier: 8, clientX: 550, clientY: 350 }])
    dispatchTouch(window, 'touchmove', [{ identifier: 8, clientX: 600, clientY: 400 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 8, clientX: 600, clientY: 400 }])
    await flushPromises()
    expect(wrapper.get('[data-testid="screenshot-size-badge"]').text()).toBe('600 × 500')

    // 3. 触控在选区内部拖动整体平移：(400, 250) -> (450, 275)，左上角平移 (+100, +50) -> (700, 350)
    dispatchTouch(overlayEl, 'touchstart', [{ identifier: 9, clientX: 400, clientY: 250 }])
    dispatchTouch(window, 'touchmove', [{ identifier: 9, clientX: 450, clientY: 275 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 9, clientX: 450, clientY: 275 }])
    await flushPromises()

    // 4. 在选区外部轻微误触（未拖动）不会丢失当前选区
    dispatchTouch(overlayEl, 'touchstart', [{ identifier: 10, clientX: 50, clientY: 50 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 10, clientX: 52, clientY: 51 }])
    await flushPromises()
    expect(wrapper.get('[data-testid="screenshot-size-badge"]').text()).toBe('600 × 500')

    // 5. 在选区内部双击触控确认完成截图
    dispatchTouch(overlayEl, 'touchstart', [{ identifier: 11, clientX: 480, clientY: 300 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 11, clientX: 480, clientY: 300 }])
    vi.advanceTimersByTime(120)
    dispatchTouch(overlayEl, 'touchstart', [{ identifier: 12, clientX: 484, clientY: 302 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 12, clientX: 484, clientY: 302 }])
    await flushPromises()

    expect(api.finishScreenshot).toHaveBeenCalledTimes(1)
    expect((api.finishScreenshot as any).mock.calls[0][0]).toEqual<ScreenshotSelectionInput>({
      sessionId: 'sc-touch-1',
      mode: 'region',
      windowId: undefined,
      x: 700,
      y: 350,
      w: 600,
      h: 500,
    })
    wrapper.unmount()

    // 6. 验证 HiDPI 触控轻点窗体（含 4px 自然手指抖动，即 8 物理像素）依然精准识别为点选窗体而非误建碎框
    const winWrapper = mount(ScreenshotView, { props: { api }, attachTo: document.body })
    await flushPromises()
    vi.advanceTimersByTime(50)
    await flushPromises()

    const winOverlayEl = winWrapper.get('[data-testid="screenshot-overlay"]').element
    dispatchTouch(winOverlayEl, 'touchstart', [{ identifier: 21, clientX: 200, clientY: 180 }])
    dispatchTouch(window, 'touchmove', [{ identifier: 21, clientX: 204, clientY: 183 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 21, clientX: 204, clientY: 183 }])
    await flushPromises()

    expect(api.prepareScreenshotWindowLayer).toHaveBeenCalledWith('sc-touch-1', 88)
    await winWrapper.get('[data-testid="screenshot-confirm-btn"]').trigger('click')
    await flushPromises()

    expect(api.finishScreenshot).toHaveBeenCalledTimes(2)
    expect((api.finishScreenshot as any).mock.calls[1][0]).toEqual<ScreenshotSelectionInput>({
      sessionId: 'sc-touch-1',
      mode: 'window',
      windowId: 88,
      x: 200,
      y: 200,
      w: 600,
      h: 400,
    })
    winWrapper.unmount()
  })

  it('supports touch drag-to-aim loupe reticle, format switching, and HUD confirm/cancel in ColorPickerView', async () => {
    const { api, setColorPickerSession } = createTouchMockAPI()
    setColorPickerSession({
      sessionId: 'cp-touch-1',
      displayUrl: '/local-assets/screenshot/cp-touch-1/display.png',
      pixelWidth: 1000,
      pixelHeight: 500,
      scaleFactor: 1,
      format: 'hex',
    })

    Object.defineProperty(window, 'innerWidth', { value: 1000, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 500, configurable: true })

    const wrapper = mount(ColorPickerView, { props: { api }, attachTo: document.body })
    await flushPromises()

    const overlayEl = wrapper.get('[data-testid="color-picker-overlay"]').element

    // 1. 触控按下并拖动瞄准像素，不因首次落指或抬手立即关闭取色器
    const ts = dispatchTouch(overlayEl, 'touchstart', [{ identifier: 3, clientX: 200, clientY: 120 }])
    expect(ts.defaultPrevented).toBe(true)
    dispatchTouch(window, 'touchmove', [{ identifier: 3, clientX: 340, clientY: 260 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 3, clientX: 340, clientY: 260 }])
    await flushPromises()

    expect(wrapper.find('[data-testid="color-picker-reticle"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="color-picker-coords"]').text()).toBe('X: 340 · Y: 260')
    expect(api.finishColorPicker).not.toHaveBeenCalled()

    // 2. 点击 HUD 格式按钮切换为 RGB，点击「复制」按钮提交当前瞄准像素
    await wrapper.get('[data-testid="color-format-rgb"]').trigger('click')
    await wrapper.get('[data-testid="color-picker-confirm-btn"]').trigger('click')
    await flushPromises()

    expect(api.finishColorPicker).toHaveBeenCalledWith({
      sessionId: 'cp-touch-1',
      x: 340,
      y: 260,
      format: 'rgb',
    })

    // 3. 点击 HUD「取消」按钮可无键盘直接退出取色
    await wrapper.get('[data-testid="color-picker-cancel-btn"]').trigger('click')
    expect(api.cancelColorPicker).toHaveBeenCalledWith('cp-touch-1')

    wrapper.unmount()
  })

  it('supports touch double-tap paste, long-press context menu without lift-click close, card more button, preview paste button, and touch drag in PopupView', async () => {
    vi.useFakeTimers()
    const { api } = createTouchMockAPI()
    const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    const cards = wrapper.findAllComponents({ name: 'ClipCard' })
    expect(cards.length).toBe(2)
    const firstCardEl = cards[0].element

    // 1. 触控双击卡片直接触发粘贴
    dispatchTouch(firstCardEl, 'touchstart', [{ identifier: 1, clientX: 120, clientY: 140 }])
    dispatchTouch(firstCardEl, 'touchend', [], [{ identifier: 1, clientX: 120, clientY: 140 }])
    vi.advanceTimersByTime(140)
    dispatchTouch(firstCardEl, 'touchstart', [{ identifier: 2, clientX: 124, clientY: 142 }])
    dispatchTouch(firstCardEl, 'touchend', [], [{ identifier: 2, clientX: 124, clientY: 142 }])
    await flushPromises()

    expect(api.pasteItem).toHaveBeenCalledTimes(1)
    expect(api.pasteItem).toHaveBeenCalledWith('clip-1', 'original')

    // 2. 触控滑动列表时自动取消长按，不会误弹右键菜单
    vi.advanceTimersByTime(600)
    const secondCardEl = cards[1].element
    dispatchTouch(secondCardEl, 'touchstart', [{ identifier: 3, clientX: 120, clientY: 200 }])
    dispatchTouch(secondCardEl, 'touchmove', [{ identifier: 3, clientX: 120, clientY: 235 }])
    vi.advanceTimersByTime(550)
    dispatchTouch(secondCardEl, 'touchend', [], [{ identifier: 3, clientX: 120, clientY: 235 }])
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-context-menu"]').exists()).toBe(false)

    // 3. 触控长按卡片弹出操作菜单，且抬手后伴随的合成 click 不会立刻把菜单关掉
    dispatchTouch(secondCardEl, 'touchstart', [{ identifier: 4, clientX: 130, clientY: 210 }])
    vi.advanceTimersByTime(500)
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-context-menu"]').exists()).toBe(true)

    dispatchTouch(secondCardEl, 'touchend', [], [{ identifier: 4, clientX: 130, clientY: 210 }])
    secondCardEl.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-context-menu"]').exists()).toBe(true)

    // 从菜单进入预览，验证预览顶栏新增的「粘贴」触控按钮可直接粘贴
    const previewMenuBtn = wrapper
      .get('[data-testid="popup-context-menu"]')
      .findAll('button')
      .find((b) => b.text().includes('预览'))!
    await previewMenuBtn.trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="preview-paste-btn"]').trigger('click')
    await flushPromises()
    expect(api.pasteItem).toHaveBeenLastCalledWith('clip-2', 'original')

    // 4. 卡片右下角「⋯」更多按钮支持单次轻点呼出菜单
    await cards[0].get('[data-testid="card-more-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-context-menu"]').exists()).toBe(true)

    // 5. 标题栏触控拖动与拖拽手柄触控双击复位
    const titlebarEl = wrapper.get('[data-testid="popup-titlebar"]').element
    dispatchTouch(titlebarEl, 'touchstart', [{ identifier: 5, clientX: 20, clientY: 18 }])
    dispatchTouch(window, 'touchmove', [{ identifier: 5, clientX: 45, clientY: 25 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 5, clientX: 45, clientY: 25 }])
    expect(api.startPopupDrag).toHaveBeenCalledTimes(1)

    vi.advanceTimersByTime(500)
    const handleEl = wrapper.get('[data-testid="popup-drag-handle"]').element
    dispatchTouch(handleEl, 'touchstart', [{ identifier: 6, clientX: 16, clientY: 16 }])
    dispatchTouch(handleEl, 'touchend', [], [{ identifier: 6, clientX: 16, clientY: 16 }])
    vi.advanceTimersByTime(120)
    dispatchTouch(handleEl, 'touchstart', [{ identifier: 7, clientX: 17, clientY: 16 }])
    dispatchTouch(handleEl, 'touchend', [], [{ identifier: 7, clientX: 17, clientY: 16 }])
    await flushPromises()
    expect(api.resetPopupPosition).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })

  it('supports touch long-press slot editing & group menu in PhrasesView and touch drag in ScratchpadView', async () => {
    vi.useFakeTimers()
    const { api } = createTouchMockAPI()
    const phrases = mount(PhrasesView, { props: { api }, attachTo: document.body })
    await flushPromises()

    // 长按非空短语槽位直接进入就地编辑器（而非误触发粘贴发送）
    const slot1El = phrases.get('[data-testid="phrase-slot-1"]').element
    dispatchTouch(slot1El, 'touchstart', [{ identifier: 1, clientX: 100, clientY: 90 }])
    vi.advanceTimersByTime(500)
    await flushPromises()
    dispatchTouch(slot1El, 'touchend', [], [{ identifier: 1, clientX: 100, clientY: 90 }])
    slot1El.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flushPromises()

    expect(phrases.find('[data-testid="phrase-slot-editor"]').exists()).toBe(true)
    expect(api.pastePhrase).not.toHaveBeenCalled()

    phrases.unmount()

    // Scratchpad 触控拖动底部状态栏触发窗口拖拽
    const scratchpad = mount(ScratchpadView, { props: { api }, attachTo: document.body })
    await flushPromises()

    const statusbarEl = scratchpad.get('[data-testid="scratchpad-statusbar"]').element
    dispatchTouch(statusbarEl, 'touchstart', [{ identifier: 2, clientX: 80, clientY: 420 }])
    dispatchTouch(window, 'touchmove', [{ identifier: 2, clientX: 110, clientY: 430 }])
    dispatchTouch(window, 'touchend', [], [{ identifier: 2, clientX: 110, clientY: 430 }])
    expect(api.startScratchpadDrag).toHaveBeenCalledTimes(1)

    scratchpad.unmount()
  })
})
