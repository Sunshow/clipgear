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

import ClipCard from '../components/ClipCard.vue'
import SearchBar from '../components/SearchBar.vue'
import PopupView from '../views/PopupView.vue'
import SettingsView from '../views/SettingsView.vue'
import {
  WINDOWS_DEFAULT_SHORTCUTS,
  formatShortcutDisplay,
  getDefaultShortcuts,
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

function makeWinConfig(overrides: Partial<AppConfig> = {}): AppConfig {
  return {
    globalShortcut: WINDOWS_DEFAULT_SHORTCUTS.globalShortcut,
    prevTabShortcut: WINDOWS_DEFAULT_SHORTCUTS.prevTabShortcut,
    nextTabShortcut: WINDOWS_DEFAULT_SHORTCUTS.nextTabShortcut,
    plainPasteShortcut: WINDOWS_DEFAULT_SHORTCUTS.plainPasteShortcut,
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
    ignoredAppBundleIDs: ['1password.exe', 'bitwarden.exe'],
    deviceId: 'dev-win-1',
    syncEnabled: false,
    syncServerUrl: '',
    syncUserId: '',
    syncUsername: '',
    deviceName: 'DESKTOP-WIN11',
    autoRelayClipboard: false,
    autoPrefetchMaxMB: 2,
    ...overrides,
  }
}

function createWindowsMockAPI(items: ClipItemSummary[]): BackendAPI {
  let currentCfg = makeWinConfig()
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
      userId: 'u-win',
      username: 'alice',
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
      { bundleId: 'code.exe', name: 'Visual Studio Code' },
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

describe('Windows platform UI and shortcut adaptation', () => {
  beforeEach(() => {
    setPlatformOverrideForTest('windows')
  })

  afterEach(() => {
    setPlatformOverrideForTest(null)
  })

  it('formats and validates Windows shortcuts using Ctrl/Alt/Shift/Win conventions', () => {
    const winDefaults = getDefaultShortcuts()
    expect(winDefaults).toMatchObject({
      globalShortcut: 'Alt+Shift+V',
      quickPhraseShortcut: 'Alt+Shift+K',
      scratchpadShortcut: '',
      screenshotShortcut: '',
      colorPickerShortcut: '',
      keepAwakeShortcut: '',
      plainPasteShortcut: 'Ctrl+Enter',
      prevTabShortcut: 'Ctrl+Shift+[',
      nextTabShortcut: 'Ctrl+Shift+]',
      winMinimizeAllShortcut: '',
      winMaximizeShortcut: '',
      winCenterShortcut: '',
    })

    expect(formatShortcutDisplay('Alt+Shift+V')).toBe('Alt+Shift+V')
    expect(formatShortcutDisplay('Ctrl+Enter')).toBe('Ctrl+Enter')
    expect(formatShortcutDisplay('Super+V')).toBe('Win+V')
    expect(formatShortcutDisplay('Ctrl+Delete')).toBe('Ctrl+Del')

    // Rejects Win+V (reserved by Windows OS Clipboard History) and Ctrl+F (reserved by popup search)
    expect(validateShortcutCandidate('globalShortcut', 'Super+V', winDefaults)).toContain(
      'Windows 系统剪贴板历史',
    )
    expect(validateShortcutCandidate('plainPasteShortcut', 'Ctrl+F', winDefaults)).toContain(
      '聚焦搜索框',
    )
    expect(validateShortcutCandidate('globalShortcut', 'Ctrl+Alt+V', winDefaults)).toBeNull()
  })

  it('supports Ctrl-based keyboard navigation in PopupView, ClipCard, and SearchBar on Windows', async () => {
    const items: ClipItemSummary[] = [
      {
        id: 'w-1',
        primaryType: 'text',
        snippet: 'first windows clip',
        truncated: false,
        charCount: 18,
        byteSize: 18,
        previewMeta: '{}',
        sourceAppId: 'code.exe',
        sourceAppName: 'Visual Studio Code',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now(),
      },
      {
        id: 'w-2',
        primaryType: 'text',
        snippet: 'second windows clip',
        truncated: false,
        charCount: 19,
        byteSize: 19,
        previewMeta: '{}',
        sourceAppId: 'notepad.exe',
        sourceAppName: 'Notepad',
        isPinned: false,
        collectionIds: [],
        copyCount: 1,
        lastCopiedAt: Date.now() - 1000,
      },
    ]

    const card = mount(ClipCard, {
      props: { item: items[0], index: 0, selected: true },
    })
    expect(card.text()).toContain('Ctrl+1')
    card.unmount()

    const sb = mount(SearchBar, {
      props: { modelValue: '', paused: false },
    })
    expect(sb.find('button[title="偏好设置 (Ctrl+,)"]').exists()).toBe(true)
    sb.unmount()

    const api = createWindowsMockAPI(items)
    const wrapper = mount(PopupView, { props: { api }, attachTo: document.body })
    await flushPromises()

    // Ctrl+2 quick pastes item #2
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '2', ctrlKey: true }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('w-2', 'original')

    // Ctrl+Enter plain pastes selected item #1
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', ctrlKey: true }),
    )
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('w-1', 'plaintext')

    // Ctrl+P pins item #1, Ctrl+Delete deletes item #1
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'p', ctrlKey: true }))
    await flushPromises()
    expect(api.setPinned).toHaveBeenCalledWith('w-1', true)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', ctrlKey: true }))
    await flushPromises()
    expect(api.deleteItem).toHaveBeenCalledWith('w-1')

    // Ctrl+Y opens preview, Ctrl+Y again closes preview
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', ctrlKey: true }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledWith('w-1')
    expect(wrapper.text()).toContain('first windows clip DETAIL')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', ctrlKey: true }))
    await flushPromises()

    // Context menu shows Windows shortcut hints
    const cards = wrapper.findAll('[data-index]')
    await cards[0].find('.group').trigger('contextmenu', { clientX: 80, clientY: 120 })
    expect(wrapper.text()).toContain('原格式粘贴 (Enter)')
    expect(wrapper.text()).toContain('纯文本粘贴 (Ctrl+Enter)')
    expect(wrapper.text()).toContain('删除记录 (Ctrl+Backspace)')

    // Ctrl+, opens settings, Ctrl+Q quits app
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ',', ctrlKey: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'q', ctrlKey: true }))
    await flushPromises()
    expect(api.openSettingsWindow).toHaveBeenCalledTimes(1)
    expect(api.quitApp).toHaveBeenCalledTimes(1)

    // Ctrl+click multi-select + Ctrl+Enter batch plaintext paste + Ctrl+Delete batch delete on Windows
    api.pasteItems = vi.fn(async () => {})
    api.deleteItems = vi.fn(async () => {})
    await cards[0].find('.group').trigger('click')
    await cards[1].find('.group').trigger('click', { ctrlKey: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-multiselection-badge"]').text()).toContain('已选 2 项')

    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', ctrlKey: true }),
    )
    await flushPromises()
    expect(api.pasteItems).toHaveBeenCalledWith(['w-1', 'w-2'], 'plaintext')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', ctrlKey: true }))
    await flushPromises()
    expect(api.deleteItems).toHaveBeenCalledWith(['w-1', 'w-2'])

    wrapper.unmount()
  })

  it('renders Windows-specific labels, shortcuts, privacy hints, and credential store wording in SettingsView', async () => {
    const api = createWindowsMockAPI([])
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // General tab shows Windows tray option, Windows login autostart, and SendInput auto-paste ready card
    expect(wrapper.text()).toContain('系统托盘附近')
    expect(wrapper.text()).toContain('登录 Windows 时自动启动')
    expect(wrapper.text()).toContain('自动粘贴（系统输入模拟）')
    expect(wrapper.text()).toContain('Ctrl+V')

    // Shortcuts tab shows Windows default shortcuts and resets to Windows defaults
    await wrapper
      .findAll('aside button')
      .find((b) => b.text() === '快捷键')!
      .trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="shortcut-record-globalShortcut"]').text()).toBe(
      'Alt+Shift+V',
    )
    expect(wrapper.find('[data-testid="shortcut-record-plainPasteShortcut"]').text()).toBe(
      'Ctrl+Enter',
    )
    expect(wrapper.text()).toContain('Ctrl+1 ~ Ctrl+9')

    // Privacy tab shows .exe process hint
    await wrapper
      .findAll('aside button')
      .find((b) => b.text() === '隐私与过滤')!
      .trigger('click')
    await flushPromises()
    expect(
      wrapper.find('input[placeholder*="1password.exe"]').exists(),
    ).toBe(true)

    // Sync tab shows Windows Credential Manager wording
    await wrapper
      .findAll('aside button')
      .find((b) => b.text() === '云同步')!
      .trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Windows 凭据管理器')

    // Ctrl+Q inside SettingsView triggers quitApp
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'q', ctrlKey: true }))
    await flushPromises()
    expect(api.quitApp).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })
})
