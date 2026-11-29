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
  const eventHandlers = new Map<string, (data: any) => void>()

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
      currentCfg = {
        ...next,
        ignoredAppBundleIDs: [...next.ignoredAppBundleIDs],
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
    setContextMenuOpen: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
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
      eventHandlers.set(name, cb)
      return () => eventHandlers.delete(name)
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
  }
}

describe('SettingsView four tabs & interactions', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark')
    window.history.replaceState({}, '', '/')
  })

  it('handles General tab: shortcut recording, conflict rollback, events, theme, accessibility, and Cmd+Q', async () => {
    const { api, eventHandlers } = createSettingsMockAPI()
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    expect(wrapper.text()).toContain('Shift+Super+V')
    expect(wrapper.text()).toContain('未授权：当前仅写回剪贴板，需手动 ⌘V')

    // 点击授权按钮 -> 更新为已授权状态
    const authBtn = wrapper.findAll('button').find((b) => b.text() === '前往系统设置授权')!
    await authBtn.trigger('click')
    await flushPromises()
    expect(api.requestAccessibilityPermission).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('已授权：支持自动发送 ⌘V 粘贴')

    // 快捷键录制：点击进入录制 -> Esc 取消录制
    const recordBtn = wrapper.findAll('button').find((b) => b.text() === 'Shift+Super+V')!
    await recordBtn.trigger('click')
    expect(recordBtn.text()).toBe('请按下组合键...')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(recordBtn.text()).toBe('Shift+Super+V')
    expect(api.updateConfig).not.toHaveBeenCalled()

    // 快捷键录制：单修饰键或无修饰键不触发保存，Ctrl+Alt+KeyC 保存为 Ctrl+Alt+C
    await recordBtn.trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Meta', metaKey: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'v', code: 'KeyV' }))
    expect(api.updateConfig).not.toHaveBeenCalled()

    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'ç',
        code: 'KeyC',
        ctrlKey: true,
        altKey: true,
      }),
    )
    await flushPromises()
    expect(api.updateConfig).toHaveBeenCalledWith(
      expect.objectContaining({ globalShortcut: 'Ctrl+Alt+C' }),
    )
    expect(wrapper.text()).toContain('Ctrl+Alt+C')
    expect(wrapper.text()).toContain('已保存设置')

    // 快捷键录制支持 Alt+Space 组合键
    await recordBtn.trigger('click')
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

    // 快捷键冲突：updateConfig 抛错时显示红字报错并回滚为原快捷键
    vi.mocked(api.updateConfig).mockRejectedValueOnce(new Error('全局快捷键 Super+Space 已被占用'))
    await recordBtn.trigger('click')
    window.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: ' ',
        code: 'Space',
        metaKey: true,
      }),
    )
    await flushPromises()
    expect(wrapper.text()).toContain('全局快捷键 Super+Space 已被占用')
    expect(recordBtn.text()).toBe('Alt+Space')

    // 外观主题切换至 dark 与开机自启勾选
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

    // Wails 事件同步：config:changed 与 shortcut:conflict
    eventHandlers.get('config:changed')?.(
      makeDefaultConfig({ globalShortcut: 'Shift+Alt+V', theme: 'light' }),
    )
    eventHandlers.get('shortcut:conflict')?.({ message: '启动时快捷键冲突' })
    await flushPromises()
    expect(wrapper.text()).toContain('Shift+Alt+V')
    expect(wrapper.text()).toContain('启动时快捷键冲突')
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

    // 若录制快捷键中途切换标签页，应自动退出录制态，不拦截后续表单输入
    const recordBtn = wrapper.findAll('button').find((b) => b.text() === 'Shift+Super+V')!
    await recordBtn.trigger('click')

    // 切换到「存储与清理」标签页
    await wrapper.findAll('aside nav button')[1].trigger('click')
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
    await wrapper.findAll('aside nav button')[2].trigger('click')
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
    await wrapper.findAll('aside nav button')[3].trigger('click')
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
      await wrapper.findAll('aside nav button')[1].trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('活跃总记录：135 条（置顶 5 条）')

      await wrapper.findAll('aside nav button')[2].trigger('click')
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
      await wrapper.findAll('aside nav button')[1].trigger('click')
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
