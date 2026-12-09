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
import ColorPickerView from '../views/ColorPickerView.vue'
import PopupView from '../views/PopupView.vue'
import SettingsView from '../views/SettingsView.vue'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, ColorPickerSessionInfo, ColorSample } from '../types/models'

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
    prevTabShortcut: 'Shift+Super+[',
    nextTabShortcut: 'Shift+Super+]',
    plainPasteShortcut: 'Super+Enter',
    screenshotEnabled: false,
    screenshotShortcut: '',
    colorPickerEnabled: false,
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
    deviceId: 'dev-cp-test',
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

function createMockColorPickerAPI(initialCfg: Partial<AppConfig> = {}) {
  let cfg = makeConfig(initialCfg)
  let activeSession: ColorPickerSessionInfo | null = null
  const listeners = new Map<string, Set<(payload: any) => void>>()

  function emit(eventName: string, payload?: any) {
    const set = listeners.get(eventName)
    if (!set) return
    for (const fn of Array.from(set)) {
      fn(payload)
    }
  }

  const sampleFn = vi.fn(async (_sid: string, x: number, y: number): Promise<ColorSample> => ({
    x,
    y,
    r: 255,
    g: 85,
    b: 0,
    hex: '#FF5500',
    rgb: 'rgb(255, 85, 0)',
    hsl: 'hsl(20, 100%, 50%)',
  }))

  const api: BackendAPI = {
    listItems: vi.fn(async () => ({ items: [], nextCursor: '', hasMore: false, totalCount: 0 })),
    getItemDetail: vi.fn(async () => {
      throw new Error('unused')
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
    getScreenCaptureStatus: vi.fn(async () => true),
    requestScreenCapturePermission: vi.fn(async () => true),
    startColorPicker: vi.fn(async () => {}),
    getActiveColorPickerSession: vi.fn(async () => activeSession),
    sampleColorPickerPixel: sampleFn,
    finishColorPicker: vi.fn(async (input) => ({
      x: input.x,
      y: input.y,
      r: 255,
      g: 85,
      b: 0,
      hex: '#FF5500',
      rgb: 'rgb(255, 85, 0)',
      hsl: 'hsl(20, 100%, 50%)',
      formatted: '#FF5500',
    })),
    cancelColorPicker: vi.fn(async () => {}),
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
    setActiveSession(s: ColorPickerSessionInfo | null) {
      activeSession = s
    },
  }
}

describe('Screen Color Picker (Opt-in Settings, Popup Entry & Overlay Interaction)', () => {
  it('hides color picker button by default and enables it via SettingsView with format selection', async () => {
    const { api } = createMockColorPickerAPI({ colorPickerEnabled: false })

    const popup = mount(PopupView, { props: { api } })
    await flushPromises()
    expect(popup.find('[data-testid="popup-color-picker-btn"]').exists()).toBe(false)

    const settings = mount(SettingsView, { props: { api } })
    await flushPromises()

    const toggle = settings.find('[data-testid="toggle-color-picker-enabled"]')
    expect(toggle.exists()).toBe(true)
    await toggle.setValue(true)
    await flushPromises()

    expect(api.updateConfig).toHaveBeenCalled()
    expect(popup.find('[data-testid="popup-color-picker-btn"]').exists()).toBe(true)

    const fmtSelect = settings.find('[data-testid="select-color-picker-format"]')
    expect(fmtSelect.exists()).toBe(true)
    await fmtSelect.setValue('hsl')
    await flushPromises()

    await popup.find('[data-testid="popup-color-picker-btn"]').trigger('click')
    expect(api.startColorPicker).toHaveBeenCalledTimes(1)

    settings.unmount()
    popup.unmount()
  })

  it('routes ?view=colorpicker and supports arrow key 1px nudging, Tab format cycling, Enter confirm, and Esc cancel', async () => {
    const origLocation = window.location.href
    window.history.replaceState({}, '', '/?view=colorpicker')

    const { api, setActiveSession } = createMockColorPickerAPI({ colorPickerEnabled: true })
    setActiveSession({
      sessionId: 'cp-sess-1',
      displayUrl: '/local-assets/screenshot/cp-sess-1/display.png',
      pixelWidth: 200,
      pixelHeight: 100,
      scaleFactor: 2,
      format: 'hex',
    })

    const appWrapper = mount(App, { props: { api } })
    await flushPromises()
    expect(appWrapper.findComponent(ColorPickerView).exists()).toBe(true)
    expect(appWrapper.find('[data-testid="color-picker-value"]').text()).toBe('#FF5500')

    // 方向键 1px 微调（中心 99, 49 -> 右移 1px 变 100, 49）
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight' }))
    await flushPromises()
    expect(appWrapper.find('[data-testid="color-picker-coords"]').text()).toContain('X: 100')

    // Tab 切换格式 hex -> rgb -> hsl
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab' }))
    await flushPromises()
    expect(appWrapper.find('[data-testid="color-picker-value"]').text()).toBe('rgb(255, 85, 0)')

    // Enter 确认取色
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await flushPromises()
    expect(api.finishColorPicker).toHaveBeenCalledWith({
      sessionId: 'cp-sess-1',
      x: 100,
      y: 49,
      format: 'rgb',
    })

    // Esc 取消会话
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.cancelColorPicker).toHaveBeenCalledWith('cp-sess-1')

    appWrapper.unmount()
    window.history.replaceState({}, '', origLocation)
  })
})
