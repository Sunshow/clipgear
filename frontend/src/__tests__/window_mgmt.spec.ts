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

import SettingsView from '../views/SettingsView.vue'
import {
  setPlatformOverrideForTest,
  SIZEUP_PRESET_SHORTCUTS,
  WINDOW_SHORTCUT_FIELDS,
} from '../utils/shortcuts'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig } from '../types/models'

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
    deviceId: 'dev-winmgmt-test',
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

function createMockAPI(initialCfg: Partial<AppConfig> = {}, initialAxTrusted = false) {
  let cfg = makeConfig(initialCfg)
  let axTrusted = initialAxTrusted
  let pendingTab = ''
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
    openSettingsTab: vi.fn(async (tab: string) => {
      pendingTab = tab
    }),
    consumePendingSettingsTab: vi.fn(async () => {
      const t = pendingTab
      pendingTab = ''
      return t
    }),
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
    getAccessibilityStatus: vi.fn(async () => axTrusted),
    requestAccessibilityPermission: vi.fn(async () => {
      axTrusted = true
      return true
    }),
    resetPermissionAndRestart: vi.fn(async () => {}),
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
    onEvent: vi.fn((name, cb) => {
      if (!listeners.has(name)) {
        listeners.set(name, new Set())
      }
      listeners.get(name)!.add(cb)
      return () => {
        listeners.get(name)?.delete(cb)
      }
    }),
  }

  return {
    api,
    emit,
    getCfg: () => cfg,
    setPendingTab: (t: string) => {
      pendingTab = t
    },
  }
}

describe('Window Management (SizeUp) Settings UI', () => {
  afterEach(() => {
    setPlatformOverrideForTest(null)
  })

  it('supports enabling window mgmt, macOS accessibility flow, center ratio presets, and SizeUp preset / clear', async () => {
    setPlatformOverrideForTest('darwin')
    const { api, getCfg, setPendingTab } = createMockAPI({}, false)
    setPendingTab('winmgmt')

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 1. 通过 pendingSettingsTab 直接进入「窗口管理」标签页，默认未开启、70%x70%、快捷键为空
    expect(wrapper.find('[data-testid="winmgmt-settings-panel"]').exists()).toBe(true)
    const toggle = wrapper.find('[data-testid="toggle-window-mgmt-enabled"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.find('[data-testid="winmgmt-center-width-input"]').element as HTMLInputElement).value).toBe('70')
    expect((wrapper.find('[data-testid="winmgmt-center-height-input"]').element as HTMLInputElement).value).toBe('70')

    // 2. 开启总开关后，macOS 未授权时显示辅助功能权限提示并支持一键授权与重置
    await toggle.trigger('change')
    await flushPromises()
    expect(getCfg().windowMgmtEnabled).toBe(true)
    expect(wrapper.find('[data-testid="winmgmt-ax-permission-row"]').text()).toContain('需要辅助功能权限')

    await wrapper.find('[data-testid="winmgmt-reset-ax-btn"]').trigger('click')
    expect(api.resetPermissionAndRestart).toHaveBeenCalledWith('Accessibility')

    await wrapper.find('[data-testid="winmgmt-request-ax-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="winmgmt-ax-permission-row"]').text()).toContain('辅助功能权限已就绪')

    // 3. 调整居中窗口比例（快捷按钮与自定义输入越界钳制）
    await wrapper.find('[data-testid="winmgmt-center-preset-50"]').trigger('click')
    await flushPromises()
    expect(getCfg().windowCenterWidthPct).toBe(50)
    expect(getCfg().windowCenterHeightPct).toBe(50)

    const widthInput = wrapper.find('[data-testid="winmgmt-center-width-input"]')
    await widthInput.setValue('15')
    await widthInput.trigger('change')
    await flushPromises()
    expect(getCfg().windowCenterWidthPct).toBe(20)

    // 4. 一键套用 SizeUp 经典预设：填满全部 13 个窗口快捷键
    await wrapper.find('[data-testid="winmgmt-apply-sizeup-preset"]').trigger('click')
    await flushPromises()
    for (const field of WINDOW_SHORTCUT_FIELDS) {
      expect(getCfg()[field]).toBe(SIZEUP_PRESET_SHORTCUTS[field])
    }
    expect(wrapper.find('[data-testid="shortcut-record-winLeftHalfShortcut"]').text()).toBe('⌃⌥⌘←')
    expect(wrapper.find('[data-testid="shortcut-record-winTopRightShortcut"]').text()).toBe('⌃⌥⇧↑')
    expect(wrapper.find('[data-testid="shortcut-record-winMaximizeShortcut"]').text()).toBe('⌃⌥⌘M')
    expect(wrapper.find('[data-testid="shortcut-record-winMinimizeAllShortcut"]').text()).toBe('⌃⌥⌘D')

    // 5. 切到「快捷键」页点击「恢复默认」，不应误清空「窗口管理」已配置的 SizeUp 键位
    const shortcutsTabBtn = wrapper.findAll('aside nav button').find((b) => b.text().includes('快捷键'))!
    await shortcutsTabBtn.trigger('click')
    await flushPromises()
    const customGlobalBtn = wrapper.find('[data-testid="shortcut-record-globalShortcut"]')
    await customGlobalBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'J',
        code: 'KeyJ',
        metaKey: true,
        shiftKey: true,
        bubbles: true,
      }),
    )
    await flushPromises()
    expect(getCfg().globalShortcut).toBe('Shift+Super+J')

    await wrapper.find('[data-testid="shortcuts-reset-defaults"]').trigger('click')
    await flushPromises()
    expect(getCfg().globalShortcut).toBe('Shift+Super+V')
    expect(getCfg().winLeftHalfShortcut).toBe('Ctrl+Alt+Super+ArrowLeft')

    // 6. 切回「窗口管理」测试冲突拦截与「清空全部」
    const winMgmtTabBtn = wrapper.findAll('aside nav button').find((b) => b.text().includes('窗口管理'))!
    await winMgmtTabBtn.trigger('click')
    await flushPromises()

    await wrapper.find('[data-testid="shortcut-record-winMaximizeShortcut"]').trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'V',
        code: 'KeyV',
        metaKey: true,
        shiftKey: true,
        bubbles: true,
      }),
    )
    await flushPromises()
    expect(wrapper.find('[data-testid="winmgmt-shortcut-error"]').text()).toContain('全局唤起弹窗')
    expect(getCfg().winMaximizeShortcut).toBe('Ctrl+Alt+Super+M')

    await wrapper.find('[data-testid="winmgmt-clear-all-shortcuts"]').trigger('click')
    await flushPromises()
    for (const field of WINDOW_SHORTCUT_FIELDS) {
      expect(getCfg()[field]).toBe('')
    }

    wrapper.unmount()
  })
})
