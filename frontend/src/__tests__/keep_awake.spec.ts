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

import PopupView from '../views/PopupView.vue'
import SettingsView from '../views/SettingsView.vue'
import { setPlatformOverrideForTest } from '../utils/shortcuts'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, KeepAwakeStatus } from '../types/models'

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
    keepAwakeEnabled: false,
    keepAwakeMode: 'display',
    keepAwakeShortcut: '',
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
    deviceId: 'dev-ka-test',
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
  let status: KeepAwakeStatus = {
    active: false,
    mode: cfg.keepAwakeMode ?? 'display',
  }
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
      if (!cfg.keepAwakeEnabled && status.active) {
        status = { active: false, mode: cfg.keepAwakeMode ?? 'display' }
        emit('keepawake:status', { ...status })
      } else {
        status = { ...status, mode: cfg.keepAwakeMode ?? 'display' }
      }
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
    getKeepAwakeStatus: vi.fn(async () => ({ ...status })),
    setKeepAwake: vi.fn(async (active: boolean) => {
      status = { active, mode: cfg.keepAwakeMode ?? 'display' }
      emit('keepawake:status', { ...status })
      return { ...status }
    }),
    toggleKeepAwake: vi.fn(async () => {
      status = { active: !status.active, mode: cfg.keepAwakeMode ?? 'display' }
      emit('keepawake:status', { ...status })
      return { ...status }
    }),
    onEvent: vi.fn((name: string, cb: (data: any) => void) => {
      if (!listeners.has(name)) {
        listeners.set(name, new Set())
      }
      const set = listeners.get(name)!
      set.add(cb)
      return () => set.delete(cb)
    }),
  }

  return { api, emit }
}

describe('Keep Awake Feature (Opt-in Settings, Mode Sub-option, Shortcut & Popup Toggle)', () => {
  afterEach(() => {
    setPlatformOverrideForTest(null)
  })

  it('hides popup button by default, reveals mode sub-option on opt-in, and toggles sleep prevention', async () => {
    setPlatformOverrideForTest('darwin')
    const { api, emit } = createMockAPI({
      screenshotEnabled: true,
      keepAwakeEnabled: false,
      keepAwakeMode: 'display',
      keepAwakeShortcut: '',
    })

    const popup = mount(PopupView, { props: { api } })
    await flushPromises()
    expect(popup.find('[data-testid="popup-screenshot-btn"]').exists()).toBe(true)
    expect(popup.find('[data-testid="popup-keep-awake-btn"]').exists()).toBe(false)

    const settings = mount(SettingsView, { props: { api } })
    await flushPromises()
    expect(settings.find('[data-testid="keep-awake-mode-row"]').exists()).toBe(false)

    // 1. 用户在设置里手动开启阻止休眠功能 -> 显示模式下拉选择（默认为 display）且主弹窗出现按钮
    const enableCheckbox = settings.get('[data-testid="toggle-keep-awake-enabled"]')
    await enableCheckbox.setValue(true)
    await flushPromises()

    expect(api.updateConfig).toHaveBeenCalledWith(
      expect.objectContaining({
        keepAwakeEnabled: true,
        keepAwakeMode: 'display',
      }),
    )
    expect(settings.find('[data-testid="keep-awake-mode-row"]').exists()).toBe(true)

    const modeSelect = settings.get('[data-testid="select-keep-awake-mode"]')
    expect((modeSelect.element as HTMLSelectElement).value).toBe('display')

    // 2. 切换子选项为「仅阻止系统休眠」
    await modeSelect.setValue('system')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        keepAwakeEnabled: true,
        keepAwakeMode: 'system',
      }),
    )

    // 3. 快捷键页存在「切换阻止休眠（可选）」且默认未设置
    await settings
      .findAll('aside nav button')
      .find((b) => b.text().includes('快捷键'))!
      .trigger('click')
    expect(settings.get('[data-testid="shortcut-record-keepAwakeShortcut"]').text()).toBe('未设置')

    // 4. 主弹窗点击防休眠按钮切换激活态、高亮样式与提示文案
    const btn = popup.get('[data-testid="popup-keep-awake-btn"]')
    expect(btn.attributes('aria-pressed')).toBe('false')
    expect(btn.attributes('title')).toBe('开启阻止休眠')

    await btn.trigger('click')
    await flushPromises()
    expect(api.toggleKeepAwake).toHaveBeenCalledTimes(1)
    expect(btn.attributes('aria-pressed')).toBe('true')
    expect(btn.attributes('title')).toBe('正在阻止系统休眠（点击关闭）')
    expect(btn.classes()).toContain('text-amber-600')

    // 5. 配置了快捷键后悬停提示同步展示格式化组合键
    emit(
      'config:changed',
      makeConfig({
        screenshotEnabled: true,
        keepAwakeEnabled: true,
        keepAwakeMode: 'display',
        keepAwakeShortcut: 'Alt+Shift+M',
      }),
    )
    await flushPromises()
    expect(btn.attributes('title')).toBe('正在阻止息屏与休眠（点击关闭） (⌥⇧M)')

    // 6. 在设置中关闭功能开关后：主弹窗立即隐藏该按钮并重置激活态
    emit(
      'config:changed',
      makeConfig({
        screenshotEnabled: true,
        keepAwakeEnabled: false,
      }),
    )
    await flushPromises()
    expect(popup.find('[data-testid="popup-keep-awake-btn"]').exists()).toBe(false)

    popup.unmount()
    settings.unmount()
  })
})
