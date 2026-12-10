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

import PopupView from '../views/PopupView.vue'
import SettingsView from '../views/SettingsView.vue'
import type { BackendAPI } from '../api/bridge'
import type { AppConfig, UpdateStatus } from '../types/models'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

function createUpdateMockAPI() {
  let currentCfg: AppConfig = {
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
    ignoredAppBundleIDs: [],
    deviceId: 'dev-upd-1',
    syncEnabled: false,
    syncServerUrl: '',
    syncUserId: '',
    syncUsername: '',
    deviceName: 'MacBook Pro',
    autoRelayClipboard: false,
    autoPrefetchMaxMB: 2,
    autoCheckUpdates: true,
  }

  let currentUpdate: UpdateStatus = {
    state: 'idle',
    currentVersion: '0.1.1',
    releaseUrl: 'https://github.com/Sunshow/clipgear/releases',
    canAutoInstall: true,
  }

  const listeners = new Map<string, Set<(data: any) => void>>()
  const emit = (name: string, payload: any) => {
    const set = listeners.get(name)
    if (!set) return
    for (const fn of Array.from(set)) {
      fn(payload)
    }
  }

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
    createCollection: vi.fn(async () => ({
      id: 'c1',
      name: 'fav',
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
    getUpdateStatus: vi.fn(async () => ({ ...currentUpdate })),
    checkForUpdates: vi.fn(async () => ({ ...currentUpdate })),
    downloadAndInstallUpdate: vi.fn(async () => {
      currentUpdate = {
        ...currentUpdate,
        state: 'downloading',
        downloadedBytes: 0,
        totalBytes: currentUpdate.assetSize ?? 10 * 1024 * 1024,
        progressPercent: 0,
      }
      return { ...currentUpdate }
    }),
    cancelUpdateDownload: vi.fn(async () => {
      currentUpdate = {
        ...currentUpdate,
        state: 'available',
        downloadedBytes: 0,
        progressPercent: 0,
      }
      return { ...currentUpdate }
    }),
    openExternalURL: vi.fn(async () => {}),
    onEvent: vi.fn((name: string, cb: (data: any) => void) => {
      let set = listeners.get(name)
      if (!set) {
        set = new Set()
        listeners.set(name, set)
      }
      set.add(cb)
      return () => set!.delete(cb)
    }),
  }

  return {
    api,
    emit,
    setUpdateStatus(next: UpdateStatus) {
      currentUpdate = { ...next }
    },
  }
}

describe('Version check and auto-update UI', () => {
  it('shows update badge in PopupView when a new version is available and navigates to About tab', async () => {
    const { api, emit } = createUpdateMockAPI()
    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    expect(wrapper.find('[data-testid="popup-update-badge"]').exists()).toBe(false)

    emit('update:status', {
      state: 'available',
      currentVersion: '0.1.1',
      latestVersion: '0.2.0',
      canAutoInstall: true,
    } satisfies UpdateStatus)
    await flushPromises()

    const badge = wrapper.find('[data-testid="popup-update-badge"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toContain('新版本 v0.2.0')

    await badge.trigger('click')
    expect(api.openSettingsTab).toHaveBeenCalledWith('about')

    emit('update:status', {
      state: 'downloading',
      currentVersion: '0.1.1',
      latestVersion: '0.2.0',
      progressPercent: 58,
      canAutoInstall: true,
    } satisfies UpdateStatus)
    await flushPromises()
    expect(wrapper.find('[data-testid="popup-update-badge"]').text()).toContain('下载更新 58%')

    wrapper.unmount()
  })

  it('supports checking updates, progress streaming, cancel/retry, auto-check toggle, and release page link in SettingsView', async () => {
    const { api, emit, setUpdateStatus } = createUpdateMockAPI()
    const wrapper = mount(SettingsView, { props: { api } })
    await flushPromises()

    // Switch to About & Update tab
    await wrapper.find('[data-testid="settings-tab-about"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('ClipGear v0.1.1')

    // 1. Toggle autoCheckUpdates off and verify config save
    const autoCheckInput = wrapper.find('[data-testid="toggle-auto-check-updates"]')
    await autoCheckInput.setValue(false)
    await flushPromises()
    expect(api.updateConfig).toHaveBeenCalledWith(
      expect.objectContaining({ autoCheckUpdates: false }),
    )

    // 2. Check updates when already up-to-date
    setUpdateStatus({
      state: 'up_to_date',
      currentVersion: '0.1.1',
      latestVersion: '0.1.1',
      canAutoInstall: true,
    })
    await wrapper.find('[data-testid="btn-check-updates"]').trigger('click')
    await flushPromises()
    expect(api.checkForUpdates).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('当前已是最新版本')

    // 3. New version v0.2.0 becomes available -> sidebar dot & release notes card appear
    setUpdateStatus({
      state: 'available',
      currentVersion: '0.1.1',
      latestVersion: '0.2.0',
      releaseNotes: '- 支持自动检查与一键升级重启',
      releaseUrl: 'https://github.com/Sunshow/clipgear/releases/tag/v0.2.0',
      assetName: 'ClipGear_0.2.0_darwin_arm64.dmg',
      assetSize: 8 * 1024 * 1024,
      canAutoInstall: true,
    })
    await wrapper.find('[data-testid="btn-check-updates"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="sidebar-update-dot"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="update-available-card"]').text()).toContain('新版本 v0.2.0')
    expect(wrapper.text()).toContain('支持自动检查与一键升级重启')

    // Open external GitHub release page
    await wrapper.find('[data-testid="btn-open-release-url"]').trigger('click')
    expect(api.openExternalURL).toHaveBeenCalledWith(
      'https://github.com/Sunshow/clipgear/releases/tag/v0.2.0',
    )

    // 4. Start download, stream progress to 65%, then cancel download
    await wrapper.find('[data-testid="btn-install-update"]').trigger('click')
    await flushPromises()
    expect(api.downloadAndInstallUpdate).toHaveBeenCalledTimes(1)

    emit('update:status', {
      state: 'downloading',
      currentVersion: '0.1.1',
      latestVersion: '0.2.0',
      assetSize: 8 * 1024 * 1024,
      downloadedBytes: 5.2 * 1024 * 1024,
      totalBytes: 8 * 1024 * 1024,
      progressPercent: 65,
      canAutoInstall: true,
    } satisfies UpdateStatus)
    await flushPromises()
    expect(wrapper.text()).toContain('65%')

    await wrapper.find('[data-testid="btn-cancel-update"]').trigger('click')
    await flushPromises()
    expect(api.cancelUpdateDownload).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="btn-install-update"]').exists()).toBe(true)

    wrapper.unmount()
  })
})
