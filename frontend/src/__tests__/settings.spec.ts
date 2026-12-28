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
import App from '../App.vue'
import PopupView from '../views/PopupView.vue'
import PhrasesView from '../views/PhrasesView.vue'
import ScratchpadView from '../views/ScratchpadView.vue'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, SourceAppSummary, StorageStats } from '../types/models'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

function makeDefaultConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: 'Shift+Super+V',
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
    ignoredAppBundleIDs: ['com.apple.keychainaccess'],
    deviceId: 'dev-settings-test',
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

function createSettingsMockAPI() {
  let currentCfg = makeDefaultConfig()
  let currentStats: StorageStats = {
    totalItems: 128,
    pinnedItems: 4,
    benchmarkItems: 0,
    dbBytes: 2 * 1024 * 1024,
    blobsBytes: 5 * 1024 * 1024,
    thumbsBytes: 512 * 1024,
  }
  let currentTrusted = false
  let currentRecentApps: SourceAppSummary[] = [
    { bundleId: 'com.1password.1password', name: '1Password' },
    { bundleId: 'com.apple.Terminal', name: 'Terminal' },
  ]
  let pendingSettingsTab = ''
  let currentSyncStatus: any = {
    state: 'disabled',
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
  }
  let currentDevices: any[] = [
    {
      deviceId: 'dev-settings-test',
      deviceName: 'MacBook Pro',
      platform: 'darwin',
      lastSeenAt: 1700000000000,
      isCurrent: true,
    },
    {
      deviceId: 'dev-office-mac',
      deviceName: 'Office Mac Studio',
      platform: 'darwin',
      lastSeenAt: 1700000050000,
      isCurrent: false,
    },
  ]
  const listenerSets = new Map<string, Set<(data: any) => void>>()
  const eventHandlers = {
    get(name: string) {
      const set = listenerSets.get(name)
      if (!set || set.size === 0) return undefined
      return (data: any) => {
        for (const fn of Array.from(set)) {
          fn(data)
        }
      }
    },
  }

  const api: BackendAPI = {
    listItems: vi.fn(async () => ({
      items: [],
      nextCursor: '',
      hasMore: false,
      totalCount: 0,
    })),
    getItemDetail: vi.fn(async () => {
      throw new Error('unused')
    }),
    updateItemText: vi.fn(async () => {
      throw new Error('unused')
    }),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => {
      currentStats = { ...currentStats, totalItems: 4 }
      return 124
    }),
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
      ...currentCfg,
      ignoredAppBundleIDs: [...currentCfg.ignoredAppBundleIDs],
    })),
    updateConfig: vi.fn(async (next: AppConfig) => {
      const prevSyncEnabled = currentCfg.syncEnabled
      currentCfg = {
        ...next,
        deviceId: currentCfg.deviceId,
        syncServerUrl: currentCfg.syncServerUrl,
        syncUserId: currentCfg.syncUserId,
        syncUsername: currentCfg.syncUsername,
        ignoredAppBundleIDs: [...next.ignoredAppBundleIDs],
      }
      if (prevSyncEnabled !== currentCfg.syncEnabled) {
        currentSyncStatus = {
          ...currentSyncStatus,
          enabled: currentCfg.syncEnabled,
          state: currentCfg.syncEnabled
            ? currentSyncStatus.vaultInitialized
              ? 'idle'
              : 'vault_locked'
            : 'disabled',
        }
      }
      return {
        ...currentCfg,
        ignoredAppBundleIDs: [...currentCfg.ignoredAppBundleIDs],
      }
    }),
    setPauseCapture: vi.fn(async (paused: boolean) => {
      currentCfg = { ...currentCfg, pauseCapture: paused }
      return { ...currentCfg }
    }),
    hidePopup: vi.fn(async () => {}),
    openSettingsWindow: vi.fn(async () => {}),
    openSettingsTab: vi.fn(async (tab: string) => {
      pendingSettingsTab = tab
    }),
    consumePendingSettingsTab: vi.fn(async () => {
      const t = pendingSettingsTab
      pendingSettingsTab = ''
      return t
    }),
    setContextMenuOpen: vi.fn(async () => {}),
    setShortcutRecording: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
    getSyncStatus: vi.fn(async () => ({ ...currentSyncStatus })),
    checkSyncAccountSwitch: vi.fn(async () => ({ needsConfirm: false })),
    syncRegister: vi.fn(async (input: any) => {
      currentCfg = {
        ...currentCfg,
        syncEnabled: true,
        syncServerUrl: input.serverUrl,
        syncUserId: 'user-reg-1',
        syncUsername: input.username,
        deviceName: input.deviceName || currentCfg.deviceName,
      }
      currentSyncStatus = {
        state: 'vault_locked',
        enabled: true,
        serverUrl: input.serverUrl,
        userId: 'user-reg-1',
        username: input.username,
        vaultInitialized: false,
        vaultEpoch: 0,
        usedBytes: 0,
        quotaBytes: 1024 * 1024 * 1024,
        lastSyncAt: 0,
        pendingOutboxCount: 0,
      }
      return { ...currentSyncStatus }
    }),
    syncLogin: vi.fn(async (input: any) => {
      currentCfg = {
        ...currentCfg,
        syncEnabled: true,
        syncServerUrl: input.serverUrl,
        syncUserId: 'user-login-1',
        syncUsername: input.username,
        deviceName: input.deviceName || currentCfg.deviceName,
      }
      currentSyncStatus = {
        state: 'vault_locked',
        enabled: true,
        serverUrl: input.serverUrl,
        userId: 'user-login-1',
        username: input.username,
        vaultInitialized: true,
        vaultEpoch: 1,
        usedBytes: 12 * 1024 * 1024,
        quotaBytes: 1024 * 1024 * 1024,
        lastSyncAt: 0,
        pendingOutboxCount: 0,
      }
      return { ...currentSyncStatus }
    }),
    syncUpdateServerURL: vi.fn(async (serverUrl: string) => {
      const normalized = serverUrl.includes('://') ? serverUrl : `http://${serverUrl}`
      currentCfg = {
        ...currentCfg,
        syncServerUrl: normalized,
      }
      currentSyncStatus = {
        ...currentSyncStatus,
        serverUrl: normalized,
      }
      return { ...currentSyncStatus }
    }),
    syncLogout: vi.fn(async () => {
      currentCfg = {
        ...currentCfg,
        syncEnabled: false,
        syncUserId: '',
        syncUsername: '',
      }
      currentSyncStatus = {
        state: 'disabled',
        enabled: false,
        serverUrl: currentCfg.syncServerUrl,
        userId: '',
        username: '',
        vaultInitialized: false,
        vaultEpoch: 0,
        usedBytes: 0,
        quotaBytes: 0,
        lastSyncAt: 0,
        pendingOutboxCount: 0,
      }
      return { ...currentSyncStatus }
    }),
    syncInitVault: vi.fn(async () => {
      currentSyncStatus = {
        ...currentSyncStatus,
        state: 'idle',
        vaultInitialized: true,
        vaultEpoch: 1,
      }
      return { ...currentSyncStatus }
    }),
    syncUnlockVault: vi.fn(async () => {
      currentSyncStatus = {
        ...currentSyncStatus,
        state: 'idle',
        vaultInitialized: true,
        lastError: '',
      }
      return { ...currentSyncStatus }
    }),
    syncChangePassphrase: vi.fn(async () => {}),
    syncResetVault: vi.fn(async () => {
      currentSyncStatus = {
        ...currentSyncStatus,
        state: 'idle',
        vaultInitialized: true,
        vaultEpoch: (currentSyncStatus.vaultEpoch || 1) + 1,
        usedBytes: 0,
        lastError: '',
      }
      return { ...currentSyncStatus }
    }),
    triggerSyncNow: vi.fn(async () => {
      currentSyncStatus = {
        ...currentSyncStatus,
        state: 'idle',
        lastSyncAt: Date.now(),
        pendingOutboxCount: 0,
      }
      return { ...currentSyncStatus }
    }),
    syncRotateKeys: vi.fn(async () => {
      currentSyncStatus = {
        ...currentSyncStatus,
        state: 'idle',
        forwardSecrecy: true,
        keyGen: (currentSyncStatus.keyGen || 1) + 1,
        lastSyncAt: Date.now(),
      }
      return { ...currentSyncStatus }
    }),
    listSyncDevices: vi.fn(async () => currentDevices.map((d) => ({ ...d }))),
    renameSyncDevice: vi.fn(async (deviceId: string, newName: string) => {
      currentDevices = currentDevices.map((d) =>
        d.deviceId === deviceId ? { ...d, deviceName: newName } : d,
      )
      if (deviceId === currentCfg.deviceId) {
        currentCfg = { ...currentCfg, deviceName: newName }
      }
    }),
    revokeSyncDevice: vi.fn(async (deviceId: string) => {
      currentDevices = currentDevices.filter((d) => d.deviceId !== deviceId)
    }),
    getAccessibilityStatus: vi.fn(async () => currentTrusted),
    requestAccessibilityPermission: vi.fn(async () => true),
    openDataDirectory: vi.fn(async () => {}),
    getStorageStats: vi.fn(async () => ({ ...currentStats })),
    listRecentSourceApps: vi.fn(async () => [...currentRecentApps]),
    runMaintenanceNow: vi.fn(async () => {
      currentStats = { ...currentStats, blobsBytes: 1024 * 1024 }
    }),
    runBenchmark: vi.fn(async (count: number) => {
      currentStats = {
        ...currentStats,
        totalItems: currentStats.totalItems + count,
        benchmarkItems: count,
      }
      return {
        generatedCount: count,
        trigramSearchP95Ms: 14,
        shortSearchP95Ms: 8,
        firstPageP95Ms: 2,
      }
    }),
    clearBenchmarkData: vi.fn(async () => {
      const removed = currentStats.benchmarkItems
      currentStats = {
        ...currentStats,
        totalItems: currentStats.totalItems - removed,
        benchmarkItems: 0,
      }
      return removed
    }),
    onEvent: vi.fn((name: string, cb: (data: any) => void) => {
      let set = listenerSets.get(name)
      if (!set) {
        set = new Set()
        listenerSets.set(name, set)
      }
      set.add(cb)
      return () => {
        set?.delete(cb)
      }
    }),
  }

  return {
    api,
    eventHandlers,
    setStats(next: StorageStats) {
      currentStats = next
    },
    setTrusted(next: boolean) {
      currentTrusted = next
    },
    setRecentApps(next: SourceAppSummary[]) {
      currentRecentApps = next
    },
    setPendingTab(tab: string) {
      pendingSettingsTab = tab
    },
    setConfig(next: Partial<AppConfig>) {
      currentCfg = { ...currentCfg, ...next }
    },
    setSyncStatus(next: any) {
      currentSyncStatus = { ...currentSyncStatus, ...next }
    },
  }
}

describe('SettingsView four tabs & interactions', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark')
    window.history.replaceState({}, '', '/')
  })

  it('handles General and dedicated Shortcuts tabs: multi-shortcut recording, conflicts, clear/reset, events, theme, accessibility, and Cmd+Q', async () => {
    const { api, eventHandlers } = createSettingsMockAPI()
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 1. 默认进入「通用」标签页：验证权限授权、弹窗位置、深色主题、开机自启
    expect(wrapper.text()).toContain('未授权：当前仅写回剪贴板，需手动 ⌘V')
    expect(wrapper.find('[data-testid="shortcuts-settings-panel"]').exists()).toBe(false)

    const authBtn = wrapper.findAll('button').find((b) => b.text() === '前往系统设置授权')!
    await authBtn.trigger('click')
    await flushPromises()
    expect(api.requestAccessibilityPermission).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('已授权：支持自动发送 ⌘V 粘贴')

    const selects = wrapper.findAll('select')
    await selects[0].setValue('cursor')
    await selects[1].setValue('dark')
    await flushPromises()
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ popupPosition: 'cursor', theme: 'dark' }),
    )

    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    await checkboxes[0].setValue(true)
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ launchAtLogin: true }),
    )

    // 启动时若收到全局快捷键冲突事件，在「通用」页顶部显示告警且点击「前往设置」可直达独立「快捷键」页
    eventHandlers.get('shortcut:conflict')?.({ message: '启动时快捷键冲突' })
    await flushPromises()
    expect(wrapper.text()).toContain('启动时快捷键冲突')
    await wrapper.findAll('button').find((b) => b.text() === '前往设置')!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="shortcuts-settings-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="shortcut-error"]').text()).toBe('启动时快捷键冲突')

    // 2. 独立「快捷键」标签页：默认展示 ⇧⌘V、⌘↩、⇧⌘[、⇧⌘]，且「恢复默认」初始禁用
    const globalBtn = wrapper.find('[data-testid="shortcut-record-globalShortcut"]')
    const plainBtn = wrapper.find('[data-testid="shortcut-record-plainPasteShortcut"]')
    const prevTabBtn = wrapper.find('[data-testid="shortcut-record-prevTabShortcut"]')
    const nextTabBtn = wrapper.find('[data-testid="shortcut-record-nextTabShortcut"]')
    const resetBtn = wrapper.find('[data-testid="shortcuts-reset-defaults"]')

    expect(globalBtn.text()).toBe('⇧⌘V')
    expect(plainBtn.text()).toBe('⌘↩')
    expect(prevTabBtn.text()).toBe('⇧⌘[')
    expect(nextTabBtn.text()).toBe('⇧⌘]')
    expect((resetBtn.element as HTMLButtonElement).disabled).toBe(true)

    // 快捷键录制：点击进入录制 -> Esc 取消录制
    const callsBeforeEsc = vi.mocked(api.updateConfig).mock.calls.length
    await globalBtn.trigger('click')
    expect(globalBtn.text()).toBe('请按下组合键...')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(globalBtn.text()).toBe('⇧⌘V')
    expect(api.updateConfig).toHaveBeenCalledTimes(callsBeforeEsc)

    // 单修饰键或无修饰键不触发保存，Ctrl+Alt+KeyC 保存为 Ctrl+Alt+C (显示 ⌃⌥C)
    await globalBtn.trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Meta', metaKey: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'v', code: 'KeyV' }))
    expect(api.updateConfig).toHaveBeenCalledTimes(callsBeforeEsc)

    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'ç',
        code: 'KeyC',
        ctrlKey: true,
        altKey: true,
      }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ globalShortcut: 'Ctrl+Alt+C' }),
    )
    expect(globalBtn.text()).toBe('⌃⌥C')
    expect((resetBtn.element as HTMLButtonElement).disabled).toBe(false)

    // 录制支持 Alt+Space 组合键
    await globalBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: ' ',
        code: 'Space',
        altKey: true,
      }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ globalShortcut: 'Alt+Space' }),
    )
    expect(globalBtn.text()).toBe('⌥Space')

    // 自定义纯文本粘贴与左右切换标签快捷键
    await plainBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', altKey: true }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ plainPasteShortcut: 'Alt+Enter' }),
    )
    expect(plainBtn.text()).toBe('⌥↩')

    await prevTabBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: '“', code: 'BracketLeft', altKey: true }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ prevTabShortcut: 'Alt+[' }),
    )
    expect(prevTabBtn.text()).toBe('⌥[')

    // 重复冲突拦截：尝试将「切换到右侧标签」也录为 Alt+[ 时提示冲突且不发请求
    const callsBeforeDup = vi.mocked(api.updateConfig).mock.calls.length
    await nextTabBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: '“', code: 'BracketLeft', altKey: true }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenCalledTimes(callsBeforeDup)
    expect(wrapper.find('[data-testid="shortcut-error"]').text()).toContain('切换到左侧标签')
    expect(nextTabBtn.text()).toBe('⇧⌘]')

    // 弹窗保留快捷键拦截：尝试录制 ⌘F 提示已被「聚焦搜索框」占用
    await plainBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'f', code: 'KeyF', metaKey: true }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenCalledTimes(callsBeforeDup)
    expect(wrapper.find('[data-testid="shortcut-error"]').text()).toContain('聚焦搜索框')

    // 后端全局快捷键冲突回滚：updateConfig 抛错时显示红字报错并回滚为原快捷键
    vi.mocked(api.updateConfig).mockRejectedValueOnce(new Error('全局快捷键 Super+Space 已被占用'))
    await globalBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: ' ',
        code: 'Space',
        metaKey: true,
      }),
    )
    await flushPromises()
    expect(wrapper.find('[data-testid="shortcut-error"]').text()).toContain(
      '全局快捷键 Super+Space 已被占用',
    )
    expect(globalBtn.text()).toBe('⌥Space')

    // 单项清除快捷键 (✕) -> 显示「未设置」，点击「恢复默认」一键还原全部 4 项默认快捷键
    await wrapper.find('[data-testid="shortcut-clear-nextTabShortcut"]').trigger('click')
    await flushPromises()
    expect(nextTabBtn.text()).toBe('未设置')
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ nextTabShortcut: '' }),
    )

    await resetBtn.trigger('click')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        globalShortcut: 'Shift+Super+V',
        plainPasteShortcut: 'Super+Enter',
        prevTabShortcut: 'Shift+Super+[',
        nextTabShortcut: 'Shift+Super+]',
      }),
    )
    expect(globalBtn.text()).toBe('⇧⌘V')
    expect(plainBtn.text()).toBe('⌘↩')
    expect(prevTabBtn.text()).toBe('⇧⌘[')
    expect(nextTabBtn.text()).toBe('⇧⌘]')
    expect((resetBtn.element as HTMLButtonElement).disabled).toBe(true)

    // Wails 事件同步：config:changed
    eventHandlers.get('config:changed')?.(
      makeDefaultConfig({ globalShortcut: 'Shift+Alt+V', theme: 'light' }),
    )
    await flushPromises()
    expect(globalBtn.text()).toBe('⌥⇧V')
    expect(document.documentElement.classList.contains('dark')).toBe(false)

    // 非录制态按 ⌘Q 与点击左下角「退出 ClipGear」均调用 quitApp
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'q', metaKey: true }))
    const quitBtn = wrapper.findAll('button').find((b) => b.text() === '退出 ClipGear')!
    await quitBtn.trigger('click')
    expect(api.quitApp).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })

  it('handles Storage, Privacy, and About/Benchmark tabs end-to-end', async () => {
    const { api } = createSettingsMockAPI()
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 若在「快捷键」标签页录制中途切换标签页，应自动退出录制态，不拦截后续表单输入
    await wrapper.find('[data-testid="settings-tab-shortcuts"]').trigger('click')
    await flushPromises()
    const recordBtn = wrapper.find('[data-testid="shortcut-record-globalShortcut"]')
    await recordBtn.trigger('click')

    // 切换到「存储与清理」标签页
    await wrapper.find('[data-testid="settings-tab-storage"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('活跃总记录：128 条（置顶 4 条）')
    expect(wrapper.text()).toContain('数据库 2.00 MB')
    expect(wrapper.text()).toContain('原图/大负载 5.00 MB')
    expect(wrapper.text()).toContain('缩略图 0.50 MB')

    const storageSelects = wrapper.findAll('select')
    await storageSelects[0].setValue('30')
    await storageSelects[1].setValue('50000')
    const numInputs = wrapper.findAll('input[type="number"]')
    await numInputs[0].setValue('100')
    await numInputs[1].setValue('10')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        retentionDays: 30,
        maxItems: 50000,
        maxBlobSizeMB: 100,
        maxTextSizeMB: 10,
      }),
    )

    // 立即维护与清空未收藏历史
    await wrapper
      .findAll('button')
      .find((b) => b.text().includes('立即执行维护'))!
      .trigger('click')
    await flushPromises()
    expect(api.runMaintenanceNow).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('原图/大负载 1.00 MB')

    await wrapper
      .findAll('button')
      .find((b) => b.text() === '清空未收藏历史')!
      .trigger('click')
    await flushPromises()
    expect(api.clearUnprotectedHistory).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('活跃总记录：4 条')

    // 切换到「隐私与过滤」标签页
    await wrapper.find('[data-testid="settings-tab-privacy"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('com.apple.keychainaccess')

    // 从最近来源应用下拉点选添加
    const recentSelect = wrapper.find('select')
    await recentSelect.setValue('com.1password.1password')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        ignoredAppBundleIDs: ['com.apple.keychainaccess', 'com.1password.1password'],
      }),
    )
    expect((recentSelect.element as HTMLSelectElement).value).toBe('')

    // 手动输入 Bundle ID 添加 + 去重校验 + 移除
    const bundleInput = wrapper.find('input[placeholder*="Bundle ID"]')
    await bundleInput.setValue('  com.bitwarden.desktop  ')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        ignoredAppBundleIDs: [
          'com.apple.keychainaccess',
          'com.1password.1password',
          'com.bitwarden.desktop',
        ],
      }),
    )
    expect((bundleInput.element as HTMLInputElement).value).toBe('')

    // 移除第一项黑名单
    const removeBtn = wrapper.findAll('li button').find((b) => b.text() === '移除')!
    await removeBtn.trigger('click')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        ignoredAppBundleIDs: ['com.1password.1password', 'com.bitwarden.desktop'],
      }),
    )

    // 切换到「关于与压测」标签页
    await wrapper.find('[data-testid="settings-tab-about"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toMatch(/ClipGear v\d+\.\d+\.\d+/)

    await wrapper
      .findAll('button')
      .find((b) => b.text() === '打开本地数据目录')!
      .trigger('click')
    expect(api.openDataDirectory).toHaveBeenCalledTimes(1)

    // 触发 50,000 条压测并渲染 P95 报告
    await wrapper
      .findAll('button')
      .find((b) => b.text().includes('50,000'))!
      .trigger('click')
    await flushPromises()
    expect(api.runBenchmark).toHaveBeenCalledWith(50000)
    expect(wrapper.text()).toContain('50,000')
    expect(wrapper.text()).toContain('14 ms')
    expect(wrapper.text()).toContain('8 ms')
    expect(wrapper.text()).toContain('2 ms')
    expect(wrapper.text()).toContain('一键清除压测数据 (50,000 条)')

    // 一键清除压测数据
    await wrapper
      .findAll('button')
      .find((b) => b.text().includes('一键清除压测数据'))!
      .trigger('click')
    await flushPromises()
    expect(api.clearBenchmarkData).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('已清除 50,000 条压测记录')
    expect(wrapper.text()).toContain('一键清除压测数据 (0 条)')

    wrapper.unmount()
  })

  it('syncs stats, recent source apps, and accessibility status via settings:shown, window focus, and debounced clip:changed when visible', async () => {
    vi.useFakeTimers()
    try {
      const { api, eventHandlers, setStats, setTrusted, setRecentApps } = createSettingsMockAPI()
      vi.mocked(api.requestAccessibilityPermission).mockResolvedValueOnce(false)

      const wrapper = mount(SettingsView, { props: { api } })
      await flushPromises()

      expect(api.getStorageStats).toHaveBeenCalledTimes(1)
      expect(api.listRecentSourceApps).toHaveBeenCalledTimes(1)
      expect(api.getAccessibilityStatus).toHaveBeenCalledTimes(1)
      expect(wrapper.text()).toContain('未授权：当前仅写回剪贴板，需手动 ⌘V')

      // 1. 可见态下多次连续触发 clip:changed：应防抖合并为单次 stats + recentApps 刷新
      setStats({
        totalItems: 135,
        pinnedItems: 5,
        benchmarkItems: 0,
        dbBytes: 3 * 1024 * 1024,
        blobsBytes: 6 * 1024 * 1024,
        thumbsBytes: 512 * 1024,
      })
      setRecentApps([
        { bundleId: 'com.figma.Desktop', name: 'Figma' },
        { bundleId: 'com.1password.1password', name: '1Password' },
        { bundleId: 'com.apple.Terminal', name: 'Terminal' },
      ])

      eventHandlers.get('clip:changed')?.({ reason: 'ingested', itemId: 'n1' })
      vi.advanceTimersByTime(50)
      eventHandlers.get('clip:changed')?.({ reason: 'ingested', itemId: 'n2' })
      vi.advanceTimersByTime(50)
      eventHandlers.get('clip:changed')?.({ reason: 'thumb_ready', itemId: 'n2' })
      expect(api.getStorageStats).toHaveBeenCalledTimes(1)

      vi.advanceTimersByTime(150)
      await flushPromises()
      expect(api.getStorageStats).toHaveBeenCalledTimes(2)
      expect(api.listRecentSourceApps).toHaveBeenCalledTimes(2)

      // 切到「存储与清理」与「隐私与过滤」验证新复制记录已反映
      await wrapper.find('[data-testid="settings-tab-storage"]').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('活跃总记录：135 条（置顶 5 条）')

      await wrapper.find('[data-testid="settings-tab-privacy"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('select').text()).toContain('Figma (com.figma.Desktop)')

      // 2. 隐藏态（关闭设置窗口触发 settings:hidden）收到 clip:changed 不发起后台刷新，重开 settings:shown 时立即同步
      eventHandlers.get('settings:hidden')?.(null)
      setStats({
        totalItems: 142,
        pinnedItems: 5,
        benchmarkItems: 0,
        dbBytes: 3 * 1024 * 1024,
        blobsBytes: 6 * 1024 * 1024,
        thumbsBytes: 512 * 1024,
      })
      eventHandlers.get('clip:changed')?.({ reason: 'ingested', itemId: 'n3' })
      vi.advanceTimersByTime(300)
      await flushPromises()
      expect(api.getStorageStats).toHaveBeenCalledTimes(2)

      eventHandlers.get('settings:shown')?.({ accessibilityTrusted: false })
      await flushPromises()
      await wrapper.find('[data-testid="settings-tab-storage"]').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('活跃总记录：142 条（置顶 5 条）')

      // 3. 用户点击「前往系统设置授权」（首次返回 false 跳转系统设置），开启权限后切回窗口触发 focus -> 立即更新为「已授权」
      await wrapper.findAll('aside nav button')[0].trigger('click')
      await flushPromises()
      const authBtn = wrapper.findAll('button').find((b) => b.text() === '前往系统设置授权')!
      await authBtn.trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('未授权：当前仅写回剪贴板，需手动 ⌘V')

      setTrusted(true)
      window.dispatchEvent(new Event('focus'))
      await flushPromises()
      expect(wrapper.text()).toContain('已授权：支持自动发送 ⌘V 粘贴')
      expect(
        wrapper.findAll('button').find((b) => b.text() === '前往系统设置授权'),
      ).toBeUndefined()

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('activates Sync tab via consumePendingSettingsTab or settings:shown({ tab }) and preserves current tab when tab is omitted', async () => {
    const { api, eventHandlers, setPendingTab } = createSettingsMockAPI()
    setPendingTab('sync')

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 1. 冷启动消费 pending tab === 'sync' 自动定位到「云同步」标签页
    expect(api.consumePendingSettingsTab).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="sync-settings-panel"]').exists()).toBe(true)

    // 2. 手动切到「隐私与过滤」，收到不含 tab 的 settings:shown 时保持当前标签页不重置
    await wrapper.find('[data-testid="settings-tab-privacy"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-settings-panel"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('忽略的应用黑名单')

    eventHandlers.get('settings:shown')?.({ accessibilityTrusted: true })
    await flushPromises()
    expect(wrapper.text()).toContain('忽略的应用黑名单')
    expect(wrapper.find('[data-testid="sync-settings-panel"]').exists()).toBe(false)

    // 3. 收到带 { tab: 'shortcuts' } 或 { tab: 'sync' } 的 settings:shown 时立即切换到目标标签页
    eventHandlers.get('settings:shown')?.({ accessibilityTrusted: true, tab: 'shortcuts' })
    await flushPromises()
    expect(wrapper.find('[data-testid="shortcuts-settings-panel"]').exists()).toBe(true)

    eventHandlers.get('settings:shown')?.({ accessibilityTrusted: true, tab: 'sync' })
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-settings-panel"]').exists()).toBe(true)

    wrapper.unmount()
  })

  it('covers Cloud Sync State 1 (unauthenticated login/register & account switch confirmation) and State 2 (auth_expired recovery/logout)', async () => {
    const { api, eventHandlers, setPendingTab } = createSettingsMockAPI()
    setPendingTab('sync')

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 状态 1：未登录表单（登录 / 注册切换、邀请码输入、跨账号切换清空确认）
    expect(wrapper.find('[data-testid="sync-state-unauth"]').exists()).toBe(true)

    await wrapper.find('[data-testid="sync-mode-register"]').trigger('click')
    await wrapper.find('[data-testid="sync-input-server"]').setValue('https://sync.example.com')
    await wrapper.find('[data-testid="sync-input-username"]').setValue('bob')
    await wrapper.find('[data-testid="sync-input-password"]').setValue('pass-bob-123')
    await wrapper.find('[data-testid="sync-input-invite"]').setValue('INV-2026')
    await wrapper.find('[data-testid="sync-input-device-name"]').setValue('Bob MacBook Air')

    // 模拟本机曾绑定 alice，checkSyncAccountSwitch 返回 needsConfirm: true
    vi.mocked(api.checkSyncAccountSwitch).mockResolvedValueOnce({
      needsConfirm: true,
      boundServerUrl: 'https://old.example.com',
      boundUsername: 'alice',
    })
    await wrapper.find('[data-testid="sync-auth-submit"]').trigger('click')
    await flushPromises()

    expect(api.checkSyncAccountSwitch).toHaveBeenCalledWith('https://sync.example.com', 'bob')
    expect(api.syncRegister).not.toHaveBeenCalled()
    const confirmBox = wrapper.find('[data-testid="sync-switch-confirm"]')
    expect(confirmBox.exists()).toBe(true)
    expect(confirmBox.text()).toContain('alice')

    // 点取消不提交，再次提交并确认以 clearLocalOnSwitch: true 注册
    await wrapper.find('[data-testid="sync-switch-cancel-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="sync-switch-confirm"]').exists()).toBe(false)

    vi.mocked(api.checkSyncAccountSwitch).mockResolvedValueOnce({
      needsConfirm: true,
      boundServerUrl: 'https://old.example.com',
      boundUsername: 'alice',
    })
    await wrapper.find('[data-testid="sync-auth-submit"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="sync-switch-confirm-btn"]').trigger('click')
    await flushPromises()

    expect(api.syncRegister).toHaveBeenCalledWith({
      serverUrl: 'https://sync.example.com',
      username: 'bob',
      password: 'pass-bob-123',
      inviteCode: 'INV-2026',
      deviceName: 'Bob MacBook Air',
      clearLocalOnSwitch: true,
    })
    expect(wrapper.find('[data-testid="sync-state-vault"]').exists()).toBe(true)

    // 状态 2：收到 sync:status 进入 auth_expired（会话过期 / 设备被踢）
    eventHandlers.get('sync:status')?.({
      state: 'auth_expired',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-reg-1',
      username: 'bob',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
      lastError: 'ERR_DEVICE_REVOKED',
    })
    await flushPromises()

    const expiredSec = wrapper.find('[data-testid="sync-state-expired"]')
    expect(expiredSec.exists()).toBe(true)
    expect(expiredSec.text()).toContain('bob')

    // 重新输入登录密码恢复会话
    await wrapper.find('[data-testid="sync-reauth-password"]').setValue('pass-bob-123')
    await wrapper.find('[data-testid="sync-reauth-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncLogin).toHaveBeenCalledWith(
      expect.objectContaining({
        serverUrl: 'https://sync.example.com',
        username: 'bob',
        password: 'pass-bob-123',
      }),
    )
    expect(wrapper.find('[data-testid="sync-state-vault"]').exists()).toBe(true)

    // 再次进入 auth_expired 后点击「退出登录」回到未登录表单
    eventHandlers.get('sync:status')?.({
      state: 'auth_expired',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-login-1',
      username: 'bob',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 0,
      pendingOutboxCount: 0,
    })
    await flushPromises()
    await wrapper.find('[data-testid="sync-logout-btn"]').trigger('click')
    await flushPromises()
    expect(api.syncLogout).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="sync-state-unauth"]').exists()).toBe(true)

    wrapper.unmount()
  })

  it('covers Cloud Sync State 3 (vault init/unlock/reset) and State 4 (bound control panel, disabled toggle retention, preferences, passphrase change, devices, logout)', async () => {
    const { api, eventHandlers, setPendingTab, setConfig, setSyncStatus } = createSettingsMockAPI()
    setPendingTab('sync')
    setConfig({
      syncEnabled: true,
      syncServerUrl: 'https://sync.example.com',
      syncUserId: 'user-1',
      syncUsername: 'alice',
    })
    setSyncStatus({
      state: 'vault_locked',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: false,
      vaultEpoch: 0,
      usedBytes: 256 * 1024 * 1024,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1700000000000,
      pendingOutboxCount: 3,
    })

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 状态 3A：保险库待初始化（校验两次输入一致 -> syncInitVault）
    expect(wrapper.find('[data-testid="sync-state-vault"]').exists()).toBe(true)
    await wrapper.find('[data-testid="sync-vault-init-pass"]').setValue('vault-pass-1')
    await wrapper.find('[data-testid="sync-vault-init-confirm"]').setValue('vault-pass-mismatch')
    await wrapper.find('[data-testid="sync-vault-init-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncInitVault).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('不一致')

    await wrapper.find('[data-testid="sync-vault-init-confirm"]').setValue('vault-pass-1')
    await wrapper.find('[data-testid="sync-vault-init-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncInitVault).toHaveBeenCalledWith('vault-pass-1')
    expect(wrapper.find('[data-testid="sync-state-panel"]').exists()).toBe(true)

    // 模拟远端重置保险库使状态回到 vault_locked (vaultInitialized: true)，测试解锁与二次确认重置
    eventHandlers.get('sync:status')?.({
      state: 'vault_locked',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 2,
      usedBytes: 256 * 1024 * 1024,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1700000000000,
      pendingOutboxCount: 0,
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-state-vault"]').exists()).toBe(true)

    // 测试二次确认重置云端保险库（先展开确认框 -> 校验密码一致 -> syncResetVault）
    await wrapper.find('[data-testid="sync-vault-reset-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="sync-vault-reset-box"]').exists()).toBe(true)
    await wrapper.find('[data-testid="sync-vault-reset-pass"]').setValue('reset-pass-new')
    await wrapper.find('[data-testid="sync-vault-reset-confirm"]').setValue('reset-pass-new')
    await wrapper.find('[data-testid="sync-vault-reset-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncResetVault).toHaveBeenCalledWith('reset-pass-new')
    expect(wrapper.find('[data-testid="sync-state-panel"]').exists()).toBe(true)

    // 再测一次常规密码解锁 syncUnlockVault
    const lockedWithQuota = {
      state: 'vault_locked' as const,
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 3,
      usedBytes: 256 * 1024 * 1024,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1700000000000,
      pendingOutboxCount: 0,
    }
    setSyncStatus(lockedWithQuota)
    eventHandlers.get('sync:status')?.(lockedWithQuota)
    await flushPromises()
    await wrapper.find('[data-testid="sync-vault-unlock-pass"]').setValue('unlock-pass-ok')
    await wrapper.find('[data-testid="sync-vault-unlock-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncUnlockVault).toHaveBeenCalledWith('unlock-pass-ok')

    // 状态 4：已绑定控制面板（配额条、关闭开启云同步不跳回登录页、立即同步、接力开关、预下载上限、改密、设备管理、退登）
    const panel = wrapper.find('[data-testid="sync-state-panel"]')
    expect(panel.exists()).toBe(true)
    expect(wrapper.find('[data-testid="sync-quota-bar"]').text()).toContain('256.00 MB')
    expect(wrapper.find('[data-testid="sync-quota-bar"]').text()).toContain('1024.00 MB')

    // 关键约束：已登录用户仅关闭「开启云同步」开关使 state === 'disabled' 时，保持停留在控制面板！
    await wrapper.find('[data-testid="sync-toggle-enabled"]').setValue(false)
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ syncEnabled: false }),
    )
    eventHandlers.get('sync:status')?.({
      state: 'disabled',
      enabled: false,
      serverUrl: 'https://sync.example.com',
      userId: 'user-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 3,
      usedBytes: 256 * 1024 * 1024,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1700000000000,
      pendingOutboxCount: 0,
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-state-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="sync-state-unauth"]').exists()).toBe(false)

    // 重新开启云同步，切换实时接力与原图预下载上限，触发立即同步
    await wrapper.find('[data-testid="sync-toggle-enabled"]').setValue(true)
    await flushPromises()
    await wrapper.find('[data-testid="sync-toggle-relay"]').setValue(true)
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ autoRelayClipboard: true }),
    )
    await wrapper.find('[data-testid="sync-select-prefetch"]').setValue('10')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ autoPrefetchMaxMB: 10 }),
    )

    await wrapper.find('[data-testid="sync-trigger-now"]').trigger('click')
    await flushPromises()
    expect(api.triggerSyncNow).toHaveBeenCalledTimes(1)

    // 修改同步主密码
    await wrapper.find('[data-testid="sync-change-pass-toggle"]').trigger('click')
    await wrapper.find('[data-testid="sync-change-old-pass"]').setValue('unlock-pass-ok')
    await wrapper.find('[data-testid="sync-change-new-pass"]').setValue('next-vault-pass')
    await wrapper.find('[data-testid="sync-change-confirm-pass"]').setValue('next-vault-pass')
    await wrapper.find('[data-testid="sync-change-pass-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncChangePassphrase).toHaveBeenCalledWith('unlock-pass-ok', 'next-vault-pass')
    expect(wrapper.find('[data-testid="sync-change-pass-form"]').exists()).toBe(false)

    // 在线设备列表：改名本机 & 踢下线其他设备
    const deviceRows = wrapper.findAll('[data-testid="sync-device-item"]')
    expect(deviceRows).toHaveLength(2)
    expect(deviceRows[0].text()).toContain('MacBook Pro')
    expect(deviceRows[0].text()).toContain('本机')
    expect(deviceRows[1].text()).toContain('Office Mac Studio')

    await deviceRows[0].find('[data-testid="sync-device-rename-btn"]').trigger('click')
    await wrapper.find('[data-testid="sync-device-rename-input"]').setValue('Home MacBook Pro')
    await wrapper.find('[data-testid="sync-device-rename-save"]').trigger('click')
    await flushPromises()
    expect(api.renameSyncDevice).toHaveBeenCalledWith('dev-settings-test', 'Home MacBook Pro')
    expect(wrapper.text()).toContain('Home MacBook Pro')

    await wrapper.find('[data-testid="sync-device-revoke-btn"]').trigger('click')
    await flushPromises()
    expect(api.revokeSyncDevice).toHaveBeenCalledWith('dev-office-mac')
    expect(wrapper.findAll('[data-testid="sync-device-item"]')).toHaveLength(1)

    // 退出登录回到未登录表单
    await wrapper.find('[data-testid="sync-logout-btn"]').trigger('click')
    await flushPromises()
    expect(api.syncLogout).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="sync-state-unauth"]').exists()).toBe(true)

    wrapper.unmount()
  })

  it('enforces single-flight device loading, offline->idle recovery, busy re-entrancy guards, secret cleanup, and out-of-order config guard', async () => {
    const { api, eventHandlers, setPendingTab, setConfig, setSyncStatus } = createSettingsMockAPI()
    setPendingTab('sync')
    setConfig({
      syncEnabled: true,
      syncServerUrl: 'https://sync.example.com',
      syncUserId: 'user-1',
      syncUsername: 'alice',
    })
    setSyncStatus({
      state: 'vault_locked',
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
    })

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 1. vault_locked 状态下设备列表未渲染，绝不提前浪费请求调用 listSyncDevices
    expect(wrapper.find('[data-testid="sync-state-vault"]').exists()).toBe(true)
    expect(api.listSyncDevices).not.toHaveBeenCalled()

    // 2. 重置保险库展开后输入主密码并点击「取消」，再次展开时主密码输入必须已被清空
    await wrapper.find('[data-testid="sync-vault-reset-toggle"]').trigger('click')
    await wrapper.find('[data-testid="sync-vault-reset-pass"]').setValue('residual-reset-secret')
    await wrapper.find('[data-testid="sync-vault-reset-confirm"]').setValue('residual-reset-secret')
    await wrapper.find('[data-testid="sync-vault-reset-cancel"]').trigger('click')
    await wrapper.find('[data-testid="sync-vault-reset-toggle"]').trigger('click')
    expect(
      (wrapper.find('[data-testid="sync-vault-reset-pass"]').element as HTMLInputElement).value,
    ).toBe('')
    expect(
      (wrapper.find('[data-testid="sync-vault-reset-confirm"]').element as HTMLInputElement).value,
    ).toBe('')

    // 3. 关闭窗口收到 settings:hidden 时必须清空残留密码输入并收起危险重置框
    await wrapper.find('[data-testid="sync-vault-unlock-pass"]').setValue('lingering-unlock-pass')
    await wrapper.find('[data-testid="sync-vault-reset-pass"]').setValue('lingering-reset-pass')
    eventHandlers.get('settings:hidden')?.(null)
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-vault-reset-box"]').exists()).toBe(false)
    expect(
      (wrapper.find('[data-testid="sync-vault-unlock-pass"]').element as HTMLInputElement).value,
    ).toBe('')

    // 4. 同步防重入守卫 + sync:status 与 RPC 返回并发到达时的单飞去重 + 离线恢复自动重试
    let resolveUnlock!: (st: any) => void
    vi.mocked(api.syncUnlockVault).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveUnlock = resolve
        }),
    )
    // 第一次拉取设备模拟网络抖动失败，验证后续 offline -> idle 能自动重试恢复
    let rejectFirstDevices!: (err: Error) => void
    vi.mocked(api.listSyncDevices).mockImplementationOnce(
      () =>
        new Promise((_resolve, reject) => {
          rejectFirstDevices = reject
        }),
    )

    await wrapper.find('[data-testid="sync-vault-unlock-pass"]').setValue('unlock-once')
    const unlockForm = wrapper.find('[data-testid="sync-state-vault"] form')
    await unlockForm.trigger('submit')
    // Argon2id 解锁进行中再次触发回车提交或点击，防重入守卫必须拦截第二次请求
    await unlockForm.trigger('submit')
    expect(api.syncUnlockVault).toHaveBeenCalledTimes(1)

    const unlockedIdle = {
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
    }
    setSyncStatus(unlockedIdle)
    // 模拟后端在返回 RPC 结果前先广播了 sync:status(idle)，紧接着 RPC resolve，同时 settings:shown 重叠触发
    eventHandlers.get('sync:status')?.(unlockedIdle)
    resolveUnlock(unlockedIdle)
    eventHandlers.get('settings:shown')?.({ accessibilityTrusted: true })
    await flushPromises()

    // 三路并发信号重叠下，在途 listSyncDevices 严格只发出 1 次请求
    expect(api.listSyncDevices).toHaveBeenCalledTimes(1)

    // 首次设备拉取因断网失败，且状态先后经历 disabled 与 offline（两者均不盲目自动重刷）
    rejectFirstDevices(new Error('network down'))
    await flushPromises()
    expect(wrapper.findAll('[data-testid="sync-device-item"]')).toHaveLength(0)

    eventHandlers.get('sync:status')?.({
      ...unlockedIdle,
      state: 'disabled',
      enabled: false,
    })
    await flushPromises()
    expect(api.listSyncDevices).toHaveBeenCalledTimes(1)

    eventHandlers.get('sync:status')?.({
      ...unlockedIdle,
      state: 'offline',
      lastError: 'dial tcp timeout',
    })
    await flushPromises()
    expect(api.listSyncDevices).toHaveBeenCalledTimes(1)

    // 网络恢复收到 sync:status(idle) 时自动补拉设备列表成功
    eventHandlers.get('sync:status')?.(unlockedIdle)
    await flushPromises()
    expect(api.listSyncDevices).toHaveBeenCalledTimes(2)
    expect(wrapper.findAll('[data-testid="sync-device-item"]')).toHaveLength(2)

    // 5. 修改同步主密码展开输入后点「取消」，再次展开必须已清空
    await wrapper.find('[data-testid="sync-change-pass-toggle"]').trigger('click')
    await wrapper.find('[data-testid="sync-change-old-pass"]').setValue('old-secret')
    await wrapper.find('[data-testid="sync-change-new-pass"]').setValue('new-secret')
    await wrapper.find('[data-testid="sync-change-confirm-pass"]').setValue('new-secret')
    await wrapper.find('[data-testid="sync-change-pass-cancel"]').trigger('click')
    await wrapper.find('[data-testid="sync-change-pass-toggle"]').trigger('click')
    expect(
      (wrapper.find('[data-testid="sync-change-old-pass"]').element as HTMLInputElement).value,
    ).toBe('')
    expect(
      (wrapper.find('[data-testid="sync-change-new-pass"]').element as HTMLInputElement).value,
    ).toBe('')

    // 6. 乱序 updateConfig 返回保护：慢旧请求晚于快新请求返回时，不得污染父组件 SettingsView.cfg
    let resolveSlowCfg!: (c: AppConfig) => void
    vi.mocked(api.updateConfig).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveSlowCfg = resolve
        }),
    )
    // 请求 #1（慢）：autoRelayClipboard = true
    await wrapper.find('[data-testid="sync-toggle-relay"]').setValue(true)
    // 请求 #2（快，立即返回）：autoRelayClipboard = false
    await wrapper.find('[data-testid="sync-toggle-relay"]').setValue(false)
    await flushPromises()

    // 此时慢请求 #1 才延迟返回旧快照 (autoRelayClipboard: true)
    resolveSlowCfg(
      makeDefaultConfig({
        syncEnabled: true,
        syncServerUrl: 'https://sync.example.com',
        syncUserId: 'user-1',
        syncUsername: 'alice',
        autoRelayClipboard: true,
      }),
    )
    await flushPromises()

    // 切到「通用与快捷键」修改主题触发父组件 saveConfig，验证父组件持有的 autoRelayClipboard 仍为最新的 false
    await wrapper.findAll('aside nav button')[0].trigger('click')
    await flushPromises()
    await wrapper.findAll('select')[1].setValue('dark')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({ theme: 'dark', autoRelayClipboard: false }),
    )

    wrapper.unmount()
  })

  it('disables spellcheck/autocorrect on inputs, supports password show/hide toggle, and preserves half-typed registration across tab switches', async () => {
    const { api, eventHandlers, setPendingTab } = createSettingsMockAPI()
    setPendingTab('sync')

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    await wrapper.find('[data-testid="sync-mode-register"]').trigger('click')
    await flushPromises()

    const regTestIds = [
      'sync-input-server',
      'sync-input-username',
      'sync-input-password',
      'sync-input-invite',
      'sync-input-device-name',
    ]
    for (const tid of regTestIds) {
      const el = wrapper.find(`[data-testid="${tid}"]`).element as HTMLInputElement
      expect(el.getAttribute('spellcheck')).toBe('false')
      expect(el.getAttribute('autocorrect')).toBe('off')
      expect(el.getAttribute('autocapitalize')).toBe('off')
      expect(el.getAttribute('autocomplete')).toBe('off')
    }

    await wrapper.find('[data-testid="sync-input-server"]').setValue('https://clip.example.com')
    await wrapper.find('[data-testid="sync-input-username"]').setValue('sunshow')
    await wrapper.find('[data-testid="sync-input-password"]').setValue('S3cret!Pass')
    await wrapper.find('[data-testid="sync-input-invite"]').setValue('INV-9988')

    // 密码显隐眼睛图标切换
    const passInput = wrapper.find('[data-testid="sync-input-password"]')
    const passToggle = wrapper.find('[data-testid="sync-input-password-toggle"]')
    expect((passInput.element as HTMLInputElement).type).toBe('password')
    await passToggle.trigger('click')
    expect((passInput.element as HTMLInputElement).type).toBe('text')
    await passToggle.trigger('click')
    expect((passInput.element as HTMLInputElement).type).toBe('password')
    await passToggle.trigger('click')
    expect((passInput.element as HTMLInputElement).type).toBe('text')

    // 中途切到其他标签页再切回「云同步」，或从外部重唤设置窗口（不含 tab 覆盖），已填表单内容均完整保留
    await wrapper.find('[data-testid="settings-tab-general"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-settings-panel"]').exists()).toBe(false)

    await wrapper.find('[data-testid="settings-tab-sync"]').trigger('click')
    await flushPromises()
    eventHandlers.get('settings:shown')?.({ accessibilityTrusted: true })
    await flushPromises()

    expect(
      (wrapper.find('[data-testid="sync-input-server"]').element as HTMLInputElement).value,
    ).toBe('https://clip.example.com')
    expect(
      (wrapper.find('[data-testid="sync-input-username"]').element as HTMLInputElement).value,
    ).toBe('sunshow')
    expect(
      (wrapper.find('[data-testid="sync-input-password"]').element as HTMLInputElement).value,
    ).toBe('S3cret!Pass')
    expect(
      (wrapper.find('[data-testid="sync-input-invite"]').element as HTMLInputElement).value,
    ).toBe('INV-9988')

    // 关闭设置窗口收到 settings:hidden 时，密码值清空且显隐状态自动恢复掩码模式
    eventHandlers.get('settings:hidden')?.(null)
    await flushPromises()
    expect(
      (wrapper.find('[data-testid="sync-input-password"]').element as HTMLInputElement).value,
    ).toBe('')
    expect(
      (wrapper.find('[data-testid="sync-input-password"]').element as HTMLInputElement).type,
    ).toBe('password')

    wrapper.unmount()
  })

  it('configures file sync toggle, max upload size, and auto-prefetch file limit in SyncSettingsPanel', async () => {
    const { api, setSyncStatus } = createSettingsMockAPI()
    setSyncStatus({
      state: 'idle',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'u-file-1',
      username: 'alice',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 1024,
      quotaBytes: 64 * 1024 * 1024,
      lastSyncAt: Date.now(),
      pendingOutboxCount: 0,
    })

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 切换到「云同步」标签页
    await wrapper.find('[data-testid="settings-tab-sync"]').trigger('click')
    await flushPromises()

    const fileToggle = wrapper.find('[data-testid="sync-toggle-files"]')
    const maxSelect = wrapper.find('[data-testid="sync-select-file-max"]')
    const prefetchSelect = wrapper.find('[data-testid="sync-select-file-prefetch"]')

    expect((fileToggle.element as HTMLInputElement).checked).toBe(true)
    expect((maxSelect.element as HTMLSelectElement).value).toBe('20')
    expect((prefetchSelect.element as HTMLSelectElement).value).toBe('10')

    // 将自动预下载远端文件上限改为 0 MB（仅按需下载），验证 0 不会被默认值覆盖
    await prefetchSelect.setValue('0')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        syncFilesEnabled: true,
        maxFileSyncSizeMB: 20,
        autoPrefetchFileMaxMB: 0,
      }),
    )
    expect((prefetchSelect.element as HTMLSelectElement).value).toBe('0')

    // 关闭「同步复制的文件」后，上传上限下拉框置灰禁用
    await fileToggle.setValue(false)
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        syncFilesEnabled: false,
      }),
    )
    expect((maxSelect.element as HTMLSelectElement).disabled).toBe(true)

    wrapper.unmount()
  })

  it('configures per-panel background opacity and font scale in Appearance tab, resets defaults, and applies independent CSS vars without root backdrop-blur', async () => {
    const { api } = createSettingsMockAPI()
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    await wrapper.find('[data-testid="settings-tab-appearance"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="appearance-settings-panel"]').exists()).toBe(true)

    const resetBtn = wrapper.find('[data-testid="appearance-reset-defaults"]')
    expect((resetBtn.element as HTMLButtonElement).disabled).toBe(true)
    expect(wrapper.find('[data-testid="appearance-opacity-val-popup"]').text()).toContain('100%')

    // 分别调整三个功能面板的不透明度与字体缩放
    await wrapper.find('[data-testid="appearance-opacity-popup"]').setValue('75')
    await wrapper.find('[data-testid="appearance-fontscale-popup"]').setValue('120')
    await wrapper.find('[data-testid="appearance-opacity-phrases"]').setValue('85')
    await wrapper.find('[data-testid="appearance-fontscale-phrases"]').setValue('90')
    await wrapper.find('[data-testid="appearance-opacity-scratchpad"]').setValue('60')
    await wrapper.find('[data-testid="appearance-fontscale-scratchpad"]').setValue('135')
    await flushPromises()

    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        popupOpacity: 75,
        popupFontScale: 120,
        phrasesOpacity: 85,
        phrasesFontScale: 90,
        scratchpadOpacity: 60,
        scratchpadFontScale: 135,
      }),
    )
    expect((resetBtn.element as HTMLButtonElement).disabled).toBe(false)

    // 挂载三个悬浮面板，验证各自独立应用对应的背景不透明度与字体缩放变量，且根节点不含 backdrop-blur-xl
    const popupWrap = mount(PopupView, { props: { api } })
    const phrasesWrap = mount(PhrasesView, { props: { api } })
    const scratchWrap = mount(ScratchpadView, { props: { api } })
    await flushPromises()

    const popupRoot = popupWrap.find('[data-testid="popup-root"]')
    const phrasesRoot = phrasesWrap.find('[data-testid="phrases-popup-root"]')
    const scratchRoot = scratchWrap.find('[data-testid="scratchpad-root"]')

    expect(popupRoot.classes()).not.toContain('backdrop-blur-xl')
    expect(phrasesRoot.classes()).not.toContain('backdrop-blur-xl')
    expect(scratchRoot.classes()).not.toContain('backdrop-blur-xl')

    expect(popupRoot.attributes('style')).toContain('--cg-bg-alpha: 0.75')
    expect(popupRoot.attributes('style')).toContain('--cg-font-scale: 1.2')
    expect(phrasesRoot.attributes('style')).toContain('--cg-bg-alpha: 0.85')
    expect(phrasesRoot.attributes('style')).toContain('--cg-font-scale: 0.9')
    expect(scratchRoot.attributes('style')).toContain('--cg-bg-alpha: 0.6')
    expect(scratchRoot.attributes('style')).toContain('--cg-font-scale: 1.35')

    popupWrap.unmount()
    phrasesWrap.unmount()
    scratchWrap.unmount()

    // 一键恢复默认外观（全部回到 100%）
    await resetBtn.trigger('click')
    await flushPromises()
    expect(api.updateConfig).toHaveBeenLastCalledWith(
      expect.objectContaining({
        popupOpacity: 100,
        popupFontScale: 100,
        phrasesOpacity: 100,
        phrasesFontScale: 100,
        scratchpadOpacity: 100,
        scratchpadFontScale: 100,
      }),
    )
    expect((resetBtn.element as HTMLButtonElement).disabled).toBe(true)

    wrapper.unmount()
  })

  it('displays remembered custom panel positions in General tab and supports individual or batch reset to default', async () => {
    const { api } = createSettingsMockAPI()
    api.getConfig = vi.fn(async () =>
      makeDefaultConfig({
        popupCustomPos: true,
        popupPosX: 280,
        popupPosY: 160,
        phrasesCustomPos: true,
        phrasesPosX: 620,
        phrasesPosY: 220,
        scratchpadCustomPos: true,
        scratchpadPosX: 900,
        scratchpadPosY: 300,
      }),
    )
    api.resetPopupPosition = vi.fn(async () => {})
    api.resetPhrasesPosition = vi.fn(async () => {})
    api.resetScratchpadPosition = vi.fn(async () => {})

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    expect(wrapper.find('[data-testid="custom-panel-pos-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-reset-popup-pos"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-reset-phrases-pos"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-reset-scratchpad-pos"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-reset-all-pos"]').exists()).toBe(true)

    // 单独重置剪贴板位置：仅调用 resetPopupPosition，其余两个面板仍保持自定义状态
    await wrapper.find('[data-testid="settings-reset-popup-pos"]').trigger('click')
    await flushPromises()
    expect(api.resetPopupPosition).toHaveBeenCalledTimes(1)
    expect(api.resetPhrasesPosition).toHaveBeenCalledTimes(0)
    expect(wrapper.find('[data-testid="settings-reset-popup-pos"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="settings-reset-phrases-pos"]').exists()).toBe(true)

    // 点击「全部恢复默认」一键重置剩余自定义位置面板，卡片自动收起隐藏
    await wrapper.find('[data-testid="settings-reset-all-pos"]').trigger('click')
    await flushPromises()
    expect(api.resetPhrasesPosition).toHaveBeenCalledTimes(1)
    expect(api.resetScratchpadPosition).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="custom-panel-pos-card"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('supports in-place LAN/public server URL switching, expired-session URL edit, and post-login UserID mismatch confirm dialog', async () => {
    const { api, eventHandlers, setPendingTab, setConfig, setSyncStatus } = createSettingsMockAPI()
    setPendingTab('sync')
    setConfig({
      syncEnabled: true,
      syncServerUrl: 'https://clip.evyla.net:8443',
      syncUserId: 'user-1',
      syncUsername: 'dengni',
    })
    setSyncStatus({
      state: 'idle',
      enabled: true,
      serverUrl: 'https://clip.evyla.net:8443',
      userId: 'user-1',
      username: 'dengni',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 1024,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1700000000000,
      pendingOutboxCount: 0,
    })

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // 1. 已绑定控制面板内联切换为局域网裸 IP:Port（保留本地历史与会话）
    expect(wrapper.find('[data-testid="sync-state-panel"]').exists()).toBe(true)
    await wrapper.find('[data-testid="sync-edit-server-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="sync-edit-server-form"]').exists()).toBe(true)
    await wrapper.find('[data-testid="sync-edit-server-input"]').setValue('192.168.9.6:8090')
    await wrapper.find('[data-testid="sync-edit-server-save"]').trigger('click')
    await flushPromises()

    expect(api.syncUpdateServerURL).toHaveBeenCalledWith('192.168.9.6:8090')
    expect(wrapper.find('[data-testid="sync-edit-server-form"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="sync-state-panel"]').text()).toContain(
      'http://192.168.9.6:8090',
    )

    // 2. 会话过期（auth_expired）界面支持直接修改服务端地址并输入密码重登
    eventHandlers.get('sync:status')?.({
      state: 'auth_expired',
      enabled: true,
      serverUrl: 'https://clip.evyla.net:8443',
      userId: 'user-1',
      username: 'dengni',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 1024,
      quotaBytes: 1024 * 1024 * 1024,
      lastSyncAt: 1700000000000,
      pendingOutboxCount: 0,
    })
    await flushPromises()
    await wrapper.find('[data-testid="sync-reauth-server"]').setValue('http://192.168.9.6:8090')
    await wrapper.find('[data-testid="sync-reauth-password"]').setValue('pw-123')
    await wrapper.find('[data-testid="sync-reauth-submit"]').trigger('click')
    await flushPromises()
    expect(api.syncLogin).toHaveBeenCalledWith({
      serverUrl: 'http://192.168.9.6:8090',
      username: 'dengni',
      password: 'pw-123',
    })

    // 3. 退登后连接另一台独立服务端上的同名不同 UserID 账号：checkSyncAccountSwitch 放行后，
    //    后端 syncLogin 返回 ClearLocalOnSwitch 错误时自动弹出二次确认黄框
    await wrapper.find('[data-testid="sync-logout-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sync-state-unauth"]').exists()).toBe(true)

    await wrapper.find('[data-testid="sync-input-server"]').setValue('http://10.0.0.99:8090')
    await wrapper.find('[data-testid="sync-input-username"]').setValue('dengni')
    await wrapper.find('[data-testid="sync-input-password"]').setValue('other-pw')
    vi.mocked(api.syncLogin).mockRejectedValueOnce(
      new Error(
        'switching to a different sync account requires ClearLocalOnSwitch confirmation (previous account: dengni)',
      ),
    )
    await wrapper.find('[data-testid="sync-auth-submit"]').trigger('click')
    await flushPromises()

    const confirmBox = wrapper.find('[data-testid="sync-switch-confirm"]')
    expect(confirmBox.exists()).toBe(true)
    expect(confirmBox.text()).toContain('dengni')

    await wrapper.find('[data-testid="sync-switch-confirm-btn"]').trigger('click')
    await flushPromises()
    expect(api.syncLogin).toHaveBeenLastCalledWith({
      serverUrl: 'http://10.0.0.99:8090',
      username: 'dengni',
      password: 'other-pw',
      clearLocalOnSwitch: true,
    })

    wrapper.unmount()
  })

  it('displays forward secrecy generation badge and triggers ratchet key rotation', async () => {
    const { api, setConfig, setSyncStatus, setPendingTab } = createSettingsMockAPI()
    setPendingTab('sync')
    setConfig({
      syncEnabled: true,
      syncServerUrl: 'https://sync.example.com',
      syncUserId: 'user-fs',
      syncUsername: 'alice_fs',
    })
    setSyncStatus({
      state: 'idle',
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'user-fs',
      username: 'alice_fs',
      vaultInitialized: true,
      vaultEpoch: 1,
      forwardSecrecy: true,
      keyGen: 2,
      usedBytes: 1024,
      quotaBytes: 64 * 1024 * 1024,
      lastSyncAt: 1700000100000,
      pendingOutboxCount: 0,
    })

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    const badge = wrapper.find('[data-testid="sync-fs-badge"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toContain('前向安全')
    expect(badge.text()).toContain('#2')

    const rotateBtn = wrapper.find('[data-testid="sync-rotate-keys-btn"]')
    expect(rotateBtn.exists()).toBe(true)
    await rotateBtn.trigger('click')
    await flushPromises()

    expect(api.syncRotateKeys).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="sync-fs-badge"]').text()).toContain('#3')

    wrapper.unmount()
  })

  it('supports recording double-tap left/right modifiers, sided combos, native Fn, preset menu, and side relaxation', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    try {
      const { api, eventHandlers } = createSettingsMockAPI()
      const wrapper = mount(SettingsView, { props: { api } })
      await flushPromises()

      await wrapper
        .findAll('aside nav button')
        .find((b) => b.text().includes('快捷键'))!
        .trigger('click')
      await flushPromises()

      // 1. 物理双击左 Option -> 录为 DoubleTap+LeftAlt (显示 双击 左⌥)，且通知后端开启/关闭录制态
      const globalBtn = wrapper.find('[data-testid="shortcut-record-globalShortcut"]')
      await globalBtn.trigger('click')
      expect(api.setShortcutRecording).toHaveBeenLastCalledWith(true)

      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Alt', code: 'AltLeft', altKey: true }),
      )
      vi.advanceTimersByTime(50)
      window.dispatchEvent(
        new KeyboardEvent('keyup', { key: 'Alt', code: 'AltLeft', altKey: false }),
      )
      await flushPromises()
      expect(globalBtn.text()).toContain('左⌥')

      vi.advanceTimersByTime(110)
      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Alt', code: 'AltLeft', altKey: true }),
      )
      vi.advanceTimersByTime(50)
      window.dispatchEvent(
        new KeyboardEvent('keyup', { key: 'Alt', code: 'AltLeft', altKey: false }),
      )
      await flushPromises()

      expect(api.setShortcutRecording).toHaveBeenLastCalledWith(false)
      expect(api.updateConfig).toHaveBeenLastCalledWith(
        expect.objectContaining({ globalShortcut: 'DoubleTap+LeftAlt' }),
      )
      expect(globalBtn.text()).toBe('双击 左⌥')

      // 2. 点击旁侧 ▾ 预设菜单可一键「切换为不区分左右」-> DoubleTap+Alt (双击 ⌥)
      const presetBtn = wrapper.find('[data-testid="shortcut-preset-btn-globalShortcut"]')
      expect(presetBtn.exists()).toBe(true)
      await presetBtn.trigger('click')
      expect(wrapper.find('[data-testid="shortcut-preset-menu-globalShortcut"]').exists()).toBe(true)
      const relaxBtn = wrapper.find('[data-testid="shortcut-relax-side-globalShortcut"]')
      expect(relaxBtn.exists()).toBe(true)
      await relaxBtn.trigger('click')
      await flushPromises()
      expect(api.updateConfig).toHaveBeenLastCalledWith(
        expect.objectContaining({ globalShortcut: 'DoubleTap+Alt' }),
      )
      expect(globalBtn.text()).toBe('双击 ⌥')

      // 3. 分别将快捷短语绑为 右⌥+K、随手记绑为 左⌥+K（互不冲突），并在未授予辅助功能权限时提示授权引导
      const phraseBtn = wrapper.find('[data-testid="shortcut-record-quickPhraseShortcut"]')
      await phraseBtn.trigger('click')
      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Alt', code: 'AltRight', altKey: true }),
      )
      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: '˚', code: 'KeyK', altKey: true }),
      )
      window.dispatchEvent(
        new KeyboardEvent('keyup', { key: 'Alt', code: 'AltRight', altKey: false }),
      )
      await flushPromises()
      expect(phraseBtn.text()).toBe('右⌥K')
      expect(wrapper.find('[data-testid="shortcuts-sided-ax-warning"]').exists()).toBe(true)

      const scratchBtn = wrapper.find('[data-testid="shortcut-record-scratchpadShortcut"]')
      await scratchBtn.trigger('click')
      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Alt', code: 'AltLeft', altKey: true }),
      )
      window.dispatchEvent(
        new KeyboardEvent('keydown', { key: '˚', code: 'KeyK', altKey: true }),
      )
      window.dispatchEvent(
        new KeyboardEvent('keyup', { key: 'Alt', code: 'AltLeft', altKey: false }),
      )
      await flushPromises()
      expect(scratchBtn.text()).toBe('左⌥K')

      // 4. 通过原生 shortcut:fn-key 事件录制单击 Fn，并展示 macOS 系统 Fn 冲突提示
      await scratchBtn.trigger('click')
      vi.advanceTimersByTime(100)
      eventHandlers.get('shortcut:fn-key')?.({ down: true })
      vi.advanceTimersByTime(50)
      eventHandlers.get('shortcut:fn-key')?.({ down: false })
      vi.advanceTimersByTime(350)
      await flushPromises()

      expect(scratchBtn.text()).toBe('Fn')
      expect(wrapper.find('[data-testid="shortcuts-fn-system-tip"]').exists()).toBe(true)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('App.vue query routing and main.ts entrypoint', () => {
  afterEach(() => {
    window.history.replaceState({}, '', '/')
    document.body.innerHTML = ''
  })

  it('routes to PopupView by default and SettingsView when ?view=settings', async () => {
    const { api } = createSettingsMockAPI()

    window.history.replaceState({}, '', '/?view=popup')
    const popupApp = mount(App, { props: { api } })
    await flushPromises()
    expect(popupApp.findComponent(PopupView).exists()).toBe(true)
    expect(popupApp.findComponent(SettingsView).exists()).toBe(false)
    popupApp.unmount()

    window.history.replaceState({}, '', '/?view=settings')
    const settingsApp = mount(App, { props: { api } })
    await flushPromises()
    expect(settingsApp.findComponent(SettingsView).exists()).toBe(true)
    expect(settingsApp.findComponent(PopupView).exists()).toBe(false)
    settingsApp.unmount()
  })

  it('mounts application onto #app via main.ts', async () => {
    window.history.replaceState({}, '', '/?view=settings')
    document.body.innerHTML = '<div id="app"></div>'
    await import('../main')
    await flushPromises()
    expect(document.querySelector('#app')?.innerHTML).not.toBe('')
  })
})
