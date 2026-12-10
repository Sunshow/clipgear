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

import App from '../App.vue'
import PopupView from '../views/PopupView.vue'
import ScreenshotView from '../views/ScreenshotView.vue'
import SettingsView from '../views/SettingsView.vue'
import { setPlatformOverrideForTest } from '../utils/shortcuts'
import type { BackendAPI } from '../api/bridge'
import type {
  AppConfig,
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

function makeConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: 'Shift+Super+V',
    screenshotEnabled: false,
    screenshotShortcut: '',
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
    deviceId: 'dev-sc-test',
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

function createMockAPI(initialCfg: Partial<AppConfig> = {}) {
  let cfg = makeConfig(initialCfg)
  let scTrusted = false
  let activeSession: ScreenshotSessionInfo | null = null
  const listeners = new Map<string, Set<(data: any) => void>>()

  const emit = (name: string, payload?: any) => {
    const set = listeners.get(name)
    if (!set) return
    for (const fn of Array.from(set)) {
      fn(payload)
    }
  }

  const api: BackendAPI = {
    listItems: vi.fn(async () => ({ items: [], nextCursor: '', hasMore: false, totalCount: 0 })),
    getItemDetail: vi.fn(async () => ({}) as any),
    updateItemText: vi.fn(async () => ({}) as any),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => 0),
    listCollections: vi.fn(async () => []),
    createCollection: vi.fn(async (name) => ({ id: 'c1', name, icon: '', sortOrder: 0, itemCount: 0 })),
    renameCollection: vi.fn(async () => {}),
    deleteCollection: vi.fn(async () => {}),
    setItemCollections: vi.fn(async () => {}),
    getConfig: vi.fn(async () => ({ ...cfg })),
    updateConfig: vi.fn(async (next) => {
      cfg = { ...next }
      emit('config:changed', { ...cfg })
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
    restartApp: vi.fn(async () => {}),
    listInputSources: vi.fn(async () => [
      { id: 'com.apple.inputmethod.SCIM.ITABC', name: '简体拼音', isAscii: false },
      { id: 'com.apple.keylayout.ABC', name: 'ABC', isAscii: true },
    ]),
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
    resetPermissionAndRestart: vi.fn(async () => {}),
    getScreenCaptureStatus: vi.fn(async () => scTrusted),
    requestScreenCapturePermission: vi.fn(async () => scTrusted),
    startScreenshot: vi.fn(async () => {}),
    getActiveScreenshotSession: vi.fn(async () => activeSession),
    prepareScreenshotWindowLayer: vi.fn(async (_sid, windowId) => ({
      windowId,
      layerUrl: `/local-assets/screenshot/s1/window/${windowId}.png`,
      pixelWidth: 400,
      pixelHeight: 300,
    })),
    finishScreenshot: vi.fn(async () => {}),
    cancelScreenshot: vi.fn(async () => {}),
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
    onEvent: vi.fn((name: string, cb: (data: any) => void) => {
      if (!listeners.has(name)) {
        listeners.set(name, new Set())
      }
      const set = listeners.get(name)!
      set.add(cb)
      return () => set.delete(cb)
    }),
  }

  return {
    api,
    emit,
    setScreenCaptureTrusted: (v: boolean) => {
      scTrusted = v
    },
    setActiveSession: (s: ScreenshotSessionInfo | null) => {
      activeSession = s
    },
  }
}

describe('Screenshot Feature (Opt-in Permission, Entry Points & Overlay)', () => {
  const origLocationSearch = window.location.search

  afterEach(() => {
    setPlatformOverrideForTest(null)
    window.history.replaceState({}, '', origLocationSearch || '/')
    vi.useRealTimers()
  })

  it('keeps screenshot entry hidden and makes zero screen-capture permission calls by default', async () => {
    setPlatformOverrideForTest('darwin')
    const { api, emit } = createMockAPI({ screenshotEnabled: false, screenshotShortcut: '' })

    const popup = mount(PopupView, { props: { api } })
    await flushPromises()
    expect(popup.find('[data-testid="popup-screenshot-btn"]').exists()).toBe(false)

    const settings = mount(SettingsView, { props: { api } })
    await flushPromises()
    expect(api.getScreenCaptureStatus).not.toHaveBeenCalled()
    expect(api.requestScreenCapturePermission).not.toHaveBeenCalled()
    expect(settings.find('[data-testid="screencapture-permission-row"]').exists()).toBe(false)

    // 用户主动勾选「启用应急截图功能」后：保存配置、发起权限检测与引导，并在主界面实时显示截图按钮
    const toggle = settings.get('[data-testid="toggle-screenshot-enabled"]')
    await toggle.setValue(true)
    await flushPromises()

    expect(api.updateConfig).toHaveBeenCalledTimes(1)
    expect(api.getScreenCaptureStatus).toHaveBeenCalledTimes(1)
    expect(api.requestScreenCapturePermission).toHaveBeenCalledTimes(1)
    expect(settings.find('[data-testid="screencapture-permission-row"]').exists()).toBe(true)
    expect(settings.find('[data-testid="restart-for-screencapture-btn"]').exists()).toBe(true)
    const resetBtn = settings.get('[data-testid="reset-sc-permission-btn"]')
    await resetBtn.trigger('click')
    expect(api.resetPermissionAndRestart).toHaveBeenCalledWith('ScreenCapture')

    // 快捷键页默认截图快捷键为空（未设置），不抢占常用软件快捷键
    await settings
      .findAll('aside nav button')
      .find((b) => b.text().includes('快捷键'))!
      .trigger('click')
    expect(settings.get('[data-testid="shortcut-record-screenshotShortcut"]').text()).toBe('未设置')

    // 主界面收到配置更新后立即出现截图按钮，点击可触发 startScreenshot
    emit('config:changed', makeConfig({ screenshotEnabled: true, screenshotShortcut: '' }))
    await flushPromises()
    const popupBtn = popup.get('[data-testid="popup-screenshot-btn"]')
    expect(popupBtn.attributes('title')).toBe('截图')
    await popupBtn.trigger('click')
    expect(api.startScreenshot).toHaveBeenCalledTimes(1)

    popup.unmount()
    settings.unmount()
  })

  it('routes ?view=screenshot and supports window layer capture, fine-tuning, region drag, and fullscreen', async () => {
    vi.useFakeTimers()
    setPlatformOverrideForTest('darwin')
    window.history.replaceState({}, '', '/?view=screenshot')

    const { api, setActiveSession } = createMockAPI({ screenshotEnabled: true })
    const sess: ScreenshotSessionInfo = {
      sessionId: 'sess-100',
      displayUrl: '/local-assets/screenshot/sess-100/display.png',
      pixelWidth: 1000,
      pixelHeight: 800,
      scaleFactor: 2,
      windows: [
        { id: 77, appName: 'Safari', title: 'ClipGear', x: 100, y: 100, w: 400, h: 300 },
      ],
    }
    setActiveSession(sess)

    Object.defineProperty(window, 'innerWidth', { value: 1000, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 800, configurable: true })

    const wrapper = mount(App, { props: { api }, attachTo: document.body })
    await flushPromises()
    vi.advanceTimersByTime(50)
    await flushPromises()

    const overlay = wrapper.get('[data-testid="screenshot-overlay"]')

    // 1. 悬停在窗口上方：自动高亮该窗体
    window.dispatchEvent(new MouseEvent('mousemove', { clientX: 200, clientY: 200 }))
    await flushPromises()
    expect(wrapper.get('[data-testid="screenshot-size-badge"]').text()).toContain('Safari · 400 × 300')

    // 2. 单击该窗口：进入微调态并加载无遮挡独立窗口图层预览
    await overlay.trigger('mousedown', { button: 0, clientX: 200, clientY: 200 })
    window.dispatchEvent(new MouseEvent('mouseup', { button: 0, clientX: 200, clientY: 200 }))
    await flushPromises()

    expect(api.prepareScreenshotWindowLayer).toHaveBeenCalledWith('sess-100', 77)
    expect(wrapper.find('[data-testid="screenshot-window-layer-img"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="screenshot-toolbar"]').exists()).toBe(true)

    // 3. 在窗口内部拖动右下角控制点微调选区（500,400 -> 450,350）：保持 window 独立图层裁切模式
    const seHandle = wrapper.get('[data-testid="screenshot-handle-se"]')
    await seHandle.trigger('mousedown', { button: 0, clientX: 500, clientY: 400 })
    window.dispatchEvent(new MouseEvent('mousemove', { clientX: 450, clientY: 350 }))
    window.dispatchEvent(new MouseEvent('mouseup', { button: 0, clientX: 450, clientY: 350 }))
    await flushPromises()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await flushPromises()

    expect(api.finishScreenshot).toHaveBeenCalledTimes(1)
    expect((api.finishScreenshot as any).mock.calls[0][0]).toEqual<ScreenshotSelectionInput>({
      sessionId: 'sess-100',
      mode: 'window',
      windowId: 77,
      x: 100,
      y: 100,
      w: 350,
      h: 250,
    })

    wrapper.unmount()

    // 4. 验证自由框选微调 + 右键重选 + 全屏截取
    const sub = mount(ScreenshotView, { props: { api }, attachTo: document.body })
    await flushPromises()
    vi.advanceTimersByTime(50)
    await flushPromises()

    const root = sub.get('[data-testid="screenshot-overlay"]')
    await root.trigger('mousedown', { button: 0, clientX: 600, clientY: 500 })
    window.dispatchEvent(new MouseEvent('mousemove', { clientX: 800, clientY: 700 }))
    window.dispatchEvent(new MouseEvent('mouseup', { button: 0, clientX: 800, clientY: 700 }))
    await flushPromises()

    expect(sub.get('[data-testid="screenshot-size-badge"]').text()).toBe('200 × 200')

    // 右键重置回悬停态，然后点击「截取全屏」并确认
    await root.trigger('contextmenu')
    await flushPromises()
    expect(sub.find('[data-testid="screenshot-hover-bar"]').exists()).toBe(true)

    await sub.get('[data-testid="screenshot-hover-fullscreen-btn"]').trigger('click')
    await sub.get('[data-testid="screenshot-confirm-btn"]').trigger('click')
    await flushPromises()

    expect((api.finishScreenshot as any).mock.calls[1][0]).toEqual<ScreenshotSelectionInput>({
      sessionId: 'sess-100',
      mode: 'fullscreen',
      windowId: undefined,
      x: 0,
      y: 0,
      w: 1000,
      h: 800,
    })

    sub.unmount()
  })

  it('prevents SearchBar focus race on button click and supports opt-in wakeup input source selection', async () => {
    setPlatformOverrideForTest('darwin')
    const { api, emit } = createMockAPI()

    // 1. 搜索框聚焦状态下点击设置按钮：mousedown 阻止默认失焦竞态，单次点击直接触发打开设置
    const popup = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    const searchInput = popup.get('input[placeholder="Type to Search..."]')
    ;(searchInput.element as HTMLInputElement).focus()
    expect(document.activeElement).toBe(searchInput.element)

    const settingsBtn = popup.findAll('button').find((b) => b.text().includes('⚙️'))!
    const mdEvent = new MouseEvent('mousedown', { bubbles: true, cancelable: true })
    settingsBtn.element.dispatchEvent(mdEvent)
    expect(mdEvent.defaultPrevented).toBe(true)

    await settingsBtn.trigger('click')
    expect(api.openSettingsWindow).toHaveBeenCalledTimes(1)

    // 再次唤起且搜索词为空时，主动清理残留搜索框焦点以避免意外激活中文输入法气泡
    ;(searchInput.element as HTMLInputElement).focus()
    emit('popup:shown', { accessibilityTrusted: true })
    await flushPromises()
    expect(document.activeElement).not.toBe(searchInput.element)
    popup.unmount()

    // 2. 偏好设置「通用」：唤醒强制输入法默认关闭，开启后自动预选首个 ASCII 输入法并支持切换指定输入法
    const settings = mount(SettingsView, { props: { api } })
    await flushPromises()

    expect(settings.find('[data-testid="select-popup-input-source"]').exists()).toBe(false)
    const forceToggle = settings.get('[data-testid="toggle-force-input-source"]')
    await forceToggle.setValue(true)
    await flushPromises()

    const selectEl = settings.get('[data-testid="select-popup-input-source"]')
    expect((selectEl.element as HTMLSelectElement).value).toBe('com.apple.keylayout.ABC')
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        forcePopupInputSource: true,
        popupInputSourceId: 'com.apple.keylayout.ABC',
      }),
    )

    await selectEl.setValue('com.apple.inputmethod.SCIM.ITABC')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        forcePopupInputSource: true,
        popupInputSourceId: 'com.apple.inputmethod.SCIM.ITABC',
      }),
    )

    settings.unmount()
  })
})
