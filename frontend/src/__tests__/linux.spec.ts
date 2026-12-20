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

import PopupView from '../views/PopupView.vue'
import SettingsView from '../views/SettingsView.vue'
import {
  LINUX_DEFAULT_SHORTCUTS,
  detectHostPlatform,
  formatShortcutDisplay,
  getDefaultShortcuts,
  isDesktopCtrlPlatform,
  isLinuxPlatform,
  setPlatformOverrideForTest,
  validateShortcutCandidate,
} from '../utils/shortcuts'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, ClipItemSummary } from '../types/models'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

function makeLinuxConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: LINUX_DEFAULT_SHORTCUTS.globalShortcut,
    quickPhraseShortcut: LINUX_DEFAULT_SHORTCUTS.quickPhraseShortcut,
    prevTabShortcut: LINUX_DEFAULT_SHORTCUTS.prevTabShortcut,
    nextTabShortcut: LINUX_DEFAULT_SHORTCUTS.nextTabShortcut,
    plainPasteShortcut: LINUX_DEFAULT_SHORTCUTS.plainPasteShortcut,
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
    ignoredAppBundleIDs: ['1password', 'org.keepassxc.KeePassXC'],
    deviceId: 'dev-linux-1',
    syncEnabled: false,
    syncServerUrl: '',
    syncUserId: '',
    syncUsername: '',
    deviceName: 'omarchy-dev',
    autoRelayClipboard: false,
    autoPrefetchMaxMB: 2,
    ...overrides,
  }
}

function createLinuxMockAPI(items: ClipItemSummary[]): BackendAPI {
  let currentCfg = makeLinuxConfig()
  return {
    listItems: vi.fn(async () => ({
      items,
      nextCursor: '',
      hasMore: false,
      totalCount: items.length,
    })),
    getItemDetail: vi.fn(async (id: string) => {
      const found = items.find((i) => i.id === id) ?? items[0]
      return { ...found, id, plainText: `${found.snippet} DETAIL`, createdAt: found.lastCopiedAt }
    }),
    updateItemText: vi.fn(async (id: string, txt: string) => ({
      ...items[0],
      id,
      snippet: txt,
      plainText: txt,
      createdAt: 1000,
    })),
    pasteItem: vi.fn(async () => {}),
    revealItemInFolder: vi.fn(async () => {}),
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
    getConfig: vi.fn(async () => ({ ...currentCfg })),
    updateConfig: vi.fn(async (next: AppConfig) => {
      currentCfg = { ...next }
      return { ...currentCfg }
    }),
    setPauseCapture: vi.fn(async (paused: boolean) => {
      currentCfg = { ...currentCfg, pauseCapture: paused }
      return { ...currentCfg }
    }),
    hidePopup: vi.fn(async () => {}),
    openSettingsWindow: vi.fn(async () => {}),
    openSettingsTab: vi.fn(async () => {}),
    consumePendingSettingsTab: vi.fn(async () => ''),
    setContextMenuOpen: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
    getSyncStatus: vi.fn(async () => ({
      state: 'vault_locked' as const,
      enabled: true,
      serverUrl: 'https://sync.example.com',
      userId: 'u-linux',
      username: 'dhh',
      vaultInitialized: true,
      vaultEpoch: 1,
      usedBytes: 0,
      quotaBytes: 1024 * 1024,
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
      totalItems: items.length,
      pinnedItems: 0,
      benchmarkItems: 0,
      dbBytes: 1024,
      blobsBytes: 0,
      thumbsBytes: 0,
    })),
    listRecentSourceApps: vi.fn(async () => [
      { bundleId: 'com.mitchellh.ghostty', name: 'Ghostty' },
    ]),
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

describe('Linux / Omarchy platform UI and shortcut adaptation', () => {
  beforeEach(() => {
    setPlatformOverrideForTest('linux')
  })

  afterEach(() => {
    setPlatformOverrideForTest(null)
  })

  it('auto-detects Linux even when WebKitGTK 2.46+ spoofs macOS userAgent, and formats Super key as Super (not Win)', () => {
    setPlatformOverrideForTest(null)
    const origUA = navigator.userAgent
    const origPlatform = navigator.platform
    const origInjected = window.__CLIPGEAR_PLATFORM__
    try {
      delete window.__CLIPGEAR_PLATFORM__

      // 1. Classic WebKitGTK X11/Wayland Linux UA
      Object.defineProperty(window.navigator, 'userAgent', {
        value: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15',
        configurable: true,
      })
      expect(detectHostPlatform()).toBe('linux')
      expect(isLinuxPlatform()).toBe(true)
      expect(isDesktopCtrlPlatform()).toBe(true)

      // 2. WebKitGTK 2.46+ (webkitgtk-6.0) spoofs Macintosh in userAgent ("Ubuntu; Macintosh; Intel Mac OS X 10_15")
      Object.defineProperty(window.navigator, 'userAgent', {
        value: 'Mozilla/5.0 (Ubuntu; Macintosh; Intel Mac OS X 10_15) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/60.5 Safari/605.1.15',
        configurable: true,
      })
      expect(detectHostPlatform()).toBe('linux')

      // 3. Even pure Macintosh UA without distro tag is caught by navigator.platform ("Linux aarch64") or injected runtime.GOOS
      Object.defineProperty(window.navigator, 'userAgent', {
        value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/60.5 Safari/605.1.15',
        configurable: true,
      })
      Object.defineProperty(window.navigator, 'platform', {
        value: 'Linux aarch64',
        configurable: true,
      })
      expect(detectHostPlatform()).toBe('linux')

      Object.defineProperty(window.navigator, 'platform', {
        value: 'MacIntel',
        configurable: true,
      })
      window.__CLIPGEAR_PLATFORM__ = 'linux'
      expect(detectHostPlatform()).toBe('linux')
      delete window.__CLIPGEAR_PLATFORM__

      // 4. jsdom default falls back to darwin for cross-platform unit tests
      Object.defineProperty(window.navigator, 'userAgent', {
        value: 'Mozilla/5.0 (linux) AppleWebKit/537.36 (KHTML, like Gecko) jsdom/25.0.1',
        configurable: true,
      })
      expect(detectHostPlatform()).toBe('darwin')
    } finally {
      if (origInjected === undefined) {
        delete window.__CLIPGEAR_PLATFORM__
      } else {
        window.__CLIPGEAR_PLATFORM__ = origInjected
      }
      Object.defineProperty(window.navigator, 'userAgent', {
        value: origUA,
        configurable: true,
      })
      Object.defineProperty(window.navigator, 'platform', {
        value: origPlatform,
        configurable: true,
      })
      setPlatformOverrideForTest('linux')
    }

    const linuxDefaults = getDefaultShortcuts()
    expect(linuxDefaults.globalShortcut).toBe('Alt+Shift+V')
    expect(linuxDefaults.plainPasteShortcut).toBe('Ctrl+Enter')
    expect(formatShortcutDisplay('Shift+Super+V')).toBe('Shift+Super+V')
    expect(formatShortcutDisplay('Super+V')).toBe('Super+V')

    // Unlike Windows (where Win+V is hardcoded OS clipboard), Linux allows Super+V / Shift+Super+V
    expect(validateShortcutCandidate('globalShortcut', 'Shift+Super+V', linuxDefaults)).toBeNull()
    expect(validateShortcutCandidate('globalShortcut', 'Super+V', linuxDefaults)).toBeNull()
    expect(validateShortcutCandidate('globalShortcut', 'Ctrl+Q', linuxDefaults)).toContain('退出应用')
  })

  it('renders Linux file manager context menu and Ctrl shortcuts in PopupView', async () => {
    const fileItem: ClipItemSummary = {
      id: 'l-file-1',
      primaryType: 'file',
      snippet: '/home/dev/project/README.md',
      truncated: false,
      charCount: 27,
      previewMeta: '{"count":1,"firstName":"README.md","firstPath":"/home/dev/project/README.md"}',
      sourceAppId: 'org.gnome.Nautilus',
      sourceAppName: 'Files',
      byteSize: 128,
      copyCount: 1,
      isPinned: false,
      lastCopiedAt: 2000,
      collectionIds: [],
    }
    const api = createLinuxMockAPI([fileItem])
    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    expect(wrapper.text()).toContain('Ctrl+1')
    await wrapper.find('.group').trigger('contextmenu', { clientX: 80, clientY: 80 })
    await flushPromises()
    expect(wrapper.text()).toContain('在文件管理器中显示')
    wrapper.unmount()
  })

  it('renders Omarchy / Hyprland Linux labels, class blacklist hints, and keyring copy in SettingsView', async () => {
    const api = createLinuxMockAPI([])
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    expect(wrapper.text()).toContain('系统托盘附近')
    expect(wrapper.text()).toContain('登录 Linux 桌面时自动启动')
    expect(wrapper.text()).toContain('自动粘贴（Hyprland / 输入模拟）')
    expect(wrapper.text()).toContain('Ctrl+Shift+V')
    // Switching theme updates documentElement.style.colorScheme so WebKitGTK native <select>/<option>/checkbox popups match dark/light theme
    const themeSelect = wrapper
      .findAll('select')
      .find((s) => s.text().includes('深色模式'))!
    await themeSelect.setValue('dark')
    await flushPromises()
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(document.documentElement.style.colorScheme).toBe('dark')
    await themeSelect.setValue('light')
    await flushPromises()
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(document.documentElement.style.colorScheme).toBe('light')
    // Must not render macOS TCC screen recording permission rows on Linux
    expect(wrapper.find('[data-testid="screencapture-permission-row"]').exists()).toBe(false)

    // Privacy tab shows Linux window Class / Desktop ID hint
    await wrapper
      .findAll('aside button')
      .find((b) => b.text() === '隐私与过滤')!
      .trigger('click')
    await flushPromises()
    expect(wrapper.find('input[placeholder*="org.keepassxc.KeePassXC"]').exists()).toBe(true)

    // Sync tab shows Linux system keyring wording
    await wrapper
      .findAll('aside button')
      .find((b) => b.text() === '云同步')!
      .trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('系统密钥环')

    wrapper.unmount()
  })

  it('renders WeChat-style XDG GlobalShortcuts Portal IDs, Hyprland hl.dsp.global snippet, and in-app popup shortcut recorders', async () => {
    const api = createLinuxMockAPI([])
    api.getGlobalShortcutsPortalStatus = vi.fn(async () => ({
      managedByPortal: true,
      appId: 'com.sunshow.clipgear',
      portalVersion: 1,
      canConfigureShortcuts: false,
      isHyprland: true,
      shortcuts: [
        {
          id: 'toggle_popup',
          fullId: 'com.sunshow.clipgear:toggle_popup',
          description: 'Show/Hide Clipboard',
          triggerDescription: 'Alt+Shift+V',
        },
        {
          id: 'quick_phrases',
          fullId: 'com.sunshow.clipgear:quick_phrases',
          description: 'Show/Hide Quick Phrases',
          triggerDescription: 'Alt+Shift+K',
        },
        {
          id: 'scratchpad',
          fullId: 'com.sunshow.clipgear:scratchpad',
          description: 'Show/Hide Scratchpad',
          triggerDescription: '',
        },
        {
          id: 'screenshot',
          fullId: 'com.sunshow.clipgear:screenshot',
          description: 'Screenshot',
          triggerDescription: '',
        },
        {
          id: 'color_picker',
          fullId: 'com.sunshow.clipgear:color_picker',
          description: 'Color Picker',
          triggerDescription: '',
        },
        {
          id: 'keep_awake',
          fullId: 'com.sunshow.clipgear:keep_awake',
          description: 'Toggle Keep Awake',
          triggerDescription: '',
        },
      ],
    }))

    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    await wrapper.find('[data-testid="settings-tab-shortcuts"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="portal-global-shortcuts-list"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="portal-id-toggle_popup"]').text()).toBe(
      'com.sunshow.clipgear:toggle_popup',
    )
    expect(wrapper.find('[data-testid="portal-id-quick_phrases"]').text()).toBe(
      'com.sunshow.clipgear:quick_phrases',
    )
    expect(wrapper.find('[data-testid="portal-id-screenshot"]').text()).toBe(
      'com.sunshow.clipgear:screenshot',
    )
    // Active Hyprland global bindings show live key combos; unbound ones show "请在系统设置中设置"
    expect(wrapper.find('[data-testid="portal-trigger-globalShortcut"]').text()).toBe(
      'Alt+Shift+V',
    )
    expect(wrapper.find('[data-testid="portal-trigger-quickPhraseShortcut"]').text()).toBe(
      'Alt+Shift+K',
    )
    expect(wrapper.find('[data-testid="portal-trigger-screenshotShortcut"]').text()).toBe(
      '请在系统设置中设置',
    )
    // Hyprland Lua hl.dsp.global(...) guide is shown
    expect(wrapper.find('[data-testid="hyprland-portal-guide"]').text()).toContain(
      'hl.dsp.global("com.sunshow.clipgear:quick_phrases")',
    )
    // Popup-scoped shortcuts remain directly recordable inside the app
    expect(wrapper.find('[data-testid="shortcut-record-plainPasteShortcut"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="shortcut-record-globalShortcut"]').exists()).toBe(false)

    wrapper.unmount()
  })
})
