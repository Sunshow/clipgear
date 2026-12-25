<script setup lang="ts">
import { computed, onActivated, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { detectHostPlatform, isDesktopCtrlPlatform } from '../utils/shortcuts'
import PasswordInput from './PasswordInput.vue'
import type {
  AppConfig,
  DeviceInfo,
  SyncAccountSwitchCheck,
  SyncAuthInput,
  SyncStatus,
} from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const hostPlatform = detectHostPlatform()
const isWin = isDesktopCtrlPlatform()
const deviceNamePlaceholder =
  hostPlatform === 'windows'
    ? 'Windows PC'
    : hostPlatform === 'linux'
      ? 'Omarchy Workstation'
      : 'MacBook Pro'
const credentialStoreLabel =
  hostPlatform === 'windows'
    ? ' Windows 凭据管理器'
    : hostPlatform === 'linux'
      ? '系统密钥环'
      : '系统钥匙串'

const emit = defineEmits<{
  (e: 'configUpdated', cfg: AppConfig): void
}>()

const syncStatus = ref<SyncStatus>({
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
})
const cfg = ref<AppConfig | null>(null)
const devices = ref<DeviceInfo[]>([])

const busy = ref(false)
const devicesLoading = ref(false)
const noticeMsg = ref('')
const errorMsg = ref('')

// 状态 1：未登录表单
const authMode = ref<'login' | 'register'>('login')
const serverInput = ref('')
const usernameInput = ref('')
const passwordInput = ref('')
const inviteCodeInput = ref('')
const deviceNameInput = ref('')
const deviceNameTouched = ref(false)
const switchConfirmInfo = ref<SyncAccountSwitchCheck | null>(null)

// 状态 2：会话失效重登表单
const reauthServerInput = ref('')
const reauthServerTouched = ref(false)
const reauthPassword = ref('')

// 状态 3 & 4：在线无损切换服务端地址
const editingServerUrl = ref(false)
const serverUrlDraft = ref('')

// 状态 3：保险库初始化 / 解锁 / 重置
const initPass = ref('')
const initConfirm = ref('')
const unlockPass = ref('')
const showResetBox = ref(false)
const resetPass = ref('')
const resetConfirm = ref('')

// 状态 4：修改同步主密码 & 在线设备改名
const showChangePass = ref(false)
const oldPass = ref('')
const newPass = ref('')
const confirmNewPass = ref('')
const editingDeviceId = ref('')
const editingDeviceName = ref('')
const passwordMaskResetKey = ref(0)

type SyncViewMode = 'unauth' | 'expired' | 'vault' | 'panel'

let unmounted = false
let noticeTimer: ReturnType<typeof setTimeout> | null = null
let statusSeq = 0
let cfgSeq = 0
let devicesSeq = 0
let loadedDevicesAccountKey = ''
let devicesInFlightKey = ''
let devicesInFlightSeq = 0
let devicesInFlightPromise: Promise<void> | null = null

function resolveViewMode(st: SyncStatus): SyncViewMode {
  if (!st.userId) {
    return 'unauth'
  }
  if (st.state === 'auth_expired') {
    return 'expired'
  }
  if (st.state === 'vault_locked') {
    return 'vault'
  }
  return 'panel'
}

function accountKeyOf(st: SyncStatus): string {
  return st.userId ? `${st.serverUrl}|${st.userId}` : ''
}

function isAutoDeviceFetchEligible(st: SyncStatus): boolean {
  return Boolean(
    st.userId &&
      st.state !== 'auth_expired' &&
      st.state !== 'vault_locked' &&
      st.state !== 'offline' &&
      st.state !== 'disabled',
  )
}

const viewMode = computed<SyncViewMode>(() => resolveViewMode(syncStatus.value))

const panelStateMeta = computed(() => {
  switch (syncStatus.value.state) {
    case 'syncing':
      return {
        label: '同步中...',
        badgeClass: 'bg-blue-500/15 text-blue-700 dark:text-blue-300',
      }
    case 'idle':
      return {
        label: '已同步',
        badgeClass: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300',
      }
    case 'offline':
      return {
        label: '离线待重连',
        badgeClass: 'bg-amber-500/15 text-amber-700 dark:text-amber-300',
      }
    case 'quota_exceeded':
      return {
        label: '空间已满',
        badgeClass: 'bg-red-500/15 text-red-700 dark:text-red-300',
      }
    case 'disabled':
    default:
      return {
        label: '已暂停云同步',
        badgeClass: 'bg-neutral-500/15 text-neutral-600 dark:text-neutral-300',
      }
  }
})

const quotaPercent = computed(() => {
  const quota = syncStatus.value.quotaBytes
  if (!quota || quota <= 0) return 0
  return Math.min(100, Math.max(0, (syncStatus.value.usedBytes / quota) * 100))
})

function normalizeConfig(raw: AppConfig): AppConfig {
  const maxFileSync = Number(raw.maxFileSyncSizeMB)
  const prefetchFile = Number(raw.autoPrefetchFileMaxMB)
  return {
    ...raw,
    syncFilesEnabled: raw.syncFilesEnabled !== false,
    syncSettingsEnabled: raw.syncSettingsEnabled !== false,
    maxFileSyncSizeMB:
      Number.isFinite(maxFileSync) && maxFileSync > 0 ? Math.trunc(maxFileSync) : 20,
    autoPrefetchFileMaxMB:
      Number.isFinite(prefetchFile) && prefetchFile >= 0 ? Math.trunc(prefetchFile) : 10,
    ignoredAppBundleIDs: Array.isArray(raw.ignoredAppBundleIDs)
      ? [...raw.ignoredAppBundleIDs]
      : [],
  }
}

function formatMB(bytes: number): string {
  return (Math.max(0, bytes) / (1024 * 1024)).toFixed(2) + ' MB'
}

function formatTimestamp(ms: number): string {
  if (!ms || ms <= 0) return '尚未同步'
  try {
    return new Date(ms).toLocaleString()
  } catch {
    return '刚刚'
  }
}

function showNotice(msg: string) {
  if (unmounted) return
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  errorMsg.value = ''
  noticeMsg.value = msg
  if (msg) {
    noticeTimer = setTimeout(() => {
      noticeTimer = null
      noticeMsg.value = ''
    }, 2500)
  }
}

function showError(err: unknown) {
  if (unmounted) return
  noticeMsg.value = ''
  errorMsg.value = err instanceof Error ? err.message : String(err)
}

function clearResetVaultInputs() {
  resetPass.value = ''
  resetConfirm.value = ''
  showResetBox.value = false
  passwordMaskResetKey.value++
}

function toggleResetVaultBox() {
  if (showResetBox.value) {
    clearResetVaultInputs()
  } else {
    showResetBox.value = true
  }
}

function clearChangePassInputs() {
  oldPass.value = ''
  newPass.value = ''
  confirmNewPass.value = ''
  showChangePass.value = false
  passwordMaskResetKey.value++
}

function clearSensitiveInputs() {
  passwordInput.value = ''
  reauthPassword.value = ''
  initPass.value = ''
  initConfirm.value = ''
  unlockPass.value = ''
  clearResetVaultInputs()
  clearChangePassInputs()
  switchConfirmInfo.value = null
  passwordMaskResetKey.value++
}

function resetDeviceFetchState(clearList: boolean) {
  ++devicesSeq
  loadedDevicesAccountKey = ''
  devicesInFlightKey = ''
  devicesInFlightSeq = 0
  devicesInFlightPromise = null
  devicesLoading.value = false
  if (clearList) {
    devices.value = []
  }
}

function syncFormDefaultsFromLoaded(st: SyncStatus, loadedCfg: AppConfig | null) {
  const effectiveServer = st.serverUrl || loadedCfg?.syncServerUrl || ''
  if (!serverInput.value) {
    serverInput.value = effectiveServer
  }
  if (!reauthServerTouched.value) {
    reauthServerInput.value = effectiveServer
  }
  if (!deviceNameTouched.value && loadedCfg?.deviceName) {
    deviceNameInput.value = loadedCfg.deviceName
  }
}

function applySyncStatus(next: SyncStatus) {
  const prevKey = accountKeyOf(syncStatus.value)
  const nextMode = resolveViewMode(next)
  syncStatus.value = next
  if (nextMode !== 'expired') {
    reauthServerTouched.value = false
  }
  syncFormDefaultsFromLoaded(next, cfg.value)

  if (nextMode !== 'unauth') {
    passwordInput.value = ''
    switchConfirmInfo.value = null
  }
  if (nextMode !== 'expired') {
    reauthPassword.value = ''
  }
  if (nextMode !== 'vault' && nextMode !== 'panel') {
    editingServerUrl.value = false
    serverUrlDraft.value = ''
  }
  if (nextMode !== 'vault') {
    initPass.value = ''
    initConfirm.value = ''
    unlockPass.value = ''
    clearResetVaultInputs()
  }
  if (nextMode !== 'panel') {
    clearChangePassInputs()
    editingDeviceId.value = ''
    editingDeviceName.value = ''
  }

  if (!next.userId || next.state === 'auth_expired') {
    resetDeviceFetchState(!next.userId)
    return
  }

  const key = accountKeyOf(next)
  if (prevKey && prevKey !== key) {
    resetDeviceFetchState(true)
  }

  if (isAutoDeviceFetchEligible(next) && key !== loadedDevicesAccountKey) {
    void refreshDevices({ force: false })
  }
}

async function refreshSyncStatus() {
  const seq = ++statusSeq
  const latest = await props.api.getSyncStatus()
  if (unmounted || seq !== statusSeq || !latest) return
  applySyncStatus(latest)
}

async function refreshConfig(): Promise<AppConfig | null> {
  const seq = ++cfgSeq
  const latest = await props.api.getConfig()
  if (unmounted || seq !== cfgSeq || !latest) return null
  const norm = normalizeConfig(latest)
  cfg.value = norm
  syncFormDefaultsFromLoaded(syncStatus.value, norm)
  return norm
}

async function refreshAndEmitConfig() {
  const fresh = await refreshConfig()
  if (fresh && !unmounted) {
    emit('configUpdated', fresh)
  }
}

function refreshDevices(opts: { force?: boolean; afterMutation?: boolean } = {}): Promise<void> {
  const { force = false, afterMutation = false } = opts
  const st = syncStatus.value
  if (!st.userId || st.state === 'auth_expired') {
    return Promise.resolve()
  }
  const key = accountKeyOf(st)

  if (!afterMutation && devicesInFlightPromise && devicesInFlightKey === key) {
    return devicesInFlightPromise
  }
  if (!force && !afterMutation && key === loadedDevicesAccountKey) {
    return Promise.resolve()
  }

  const seq = ++devicesSeq
  devicesLoading.value = true
  devicesInFlightKey = key
  devicesInFlightSeq = seq

  const reqPromise = (async () => {
    try {
      const list = await props.api.listSyncDevices()
      if (unmounted || seq !== devicesSeq) return
      devices.value = list ?? []
      loadedDevicesAccountKey = key
    } catch {
      if (!unmounted && seq === devicesSeq) {
        loadedDevicesAccountKey = ''
      }
      // 设备列表拉取失败（如暂时离线）不阻断主面板其他配置项交互
    } finally {
      if (devicesInFlightSeq === seq) {
        devicesInFlightKey = ''
        devicesInFlightSeq = 0
        devicesInFlightPromise = null
      }
      if (!unmounted && seq === devicesSeq) {
        devicesLoading.value = false
      }
    }
  })()

  devicesInFlightPromise = reqPromise
  return reqPromise
}

async function loadInitial() {
  const myStatusSeq = ++statusSeq
  const myCfgSeq = ++cfgSeq
  try {
    const [loadedCfg, loadedStatus] = await Promise.all([
      props.api.getConfig(),
      props.api.getSyncStatus(),
    ])
    if (unmounted) return
    if (myCfgSeq === cfgSeq && loadedCfg) {
      cfg.value = normalizeConfig(loadedCfg)
    }
    if (myStatusSeq === statusSeq && loadedStatus) {
      applySyncStatus(loadedStatus)
    }
  } catch (err) {
    showError(err)
  }
}

function switchAuthMode(mode: 'login' | 'register') {
  if (busy.value) return
  authMode.value = mode
  switchConfirmInfo.value = null
  errorMsg.value = ''
}

async function onSubmitAuth(forceClearLocal = false) {
  if (busy.value) return
  const serverUrl = serverInput.value.trim()
  const username = usernameInput.value.trim()
  const password = passwordInput.value
  if (!serverUrl || !username || !password) {
    showError('请完整填写服务端地址、用户名与登录密码')
    return
  }

  const isRegister = authMode.value === 'register'
  busy.value = true
  errorMsg.value = ''
  try {
    if (!forceClearLocal) {
      const check = await props.api.checkSyncAccountSwitch(serverUrl, username)
      if (unmounted) return
      if (check?.needsConfirm) {
        switchConfirmInfo.value = check
        return
      }
    }

    const payload: SyncAuthInput = {
      serverUrl,
      username,
      password,
    }
    if (isRegister) {
      if (inviteCodeInput.value.trim()) {
        payload.inviteCode = inviteCodeInput.value.trim()
      }
      if (deviceNameInput.value.trim()) {
        payload.deviceName = deviceNameInput.value.trim()
      }
    }
    if (forceClearLocal) {
      payload.clearLocalOnSwitch = true
    }

    const nextStatus = isRegister
      ? await props.api.syncRegister(payload)
      : await props.api.syncLogin(payload)
    if (unmounted) return

    ++statusSeq
    switchConfirmInfo.value = null
    passwordInput.value = ''
    inviteCodeInput.value = ''
    serverInput.value = nextStatus.serverUrl || serverUrl
    applySyncStatus(nextStatus)
    await refreshAndEmitConfig()
    showNotice(isRegister ? '注册成功，请设置同步主密码' : '登录成功')
  } catch (err) {
    const rawErr = err instanceof Error ? err.message : String(err)
    if (!forceClearLocal && rawErr.includes('ClearLocalOnSwitch')) {
      const m = rawErr.match(/previous account:\s*([^)]+)/i)
      switchConfirmInfo.value = {
        needsConfirm: true,
        boundUsername: m?.[1]?.trim() || username,
      }
      errorMsg.value = ''
      return
    }
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onReauthenticate() {
  if (busy.value) return
  const targetServer = reauthServerInput.value.trim() || syncStatus.value.serverUrl
  if (!targetServer) {
    showError('请填写同步服务端地址')
    return
  }
  if (!reauthPassword.value) {
    showError('请输入账号登录密码')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncLogin({
      serverUrl: targetServer,
      username: syncStatus.value.username,
      password: reauthPassword.value,
    })
    if (unmounted) return
    ++statusSeq
    reauthPassword.value = ''
    reauthServerTouched.value = false
    applySyncStatus(nextStatus)
    await refreshAndEmitConfig()
    showNotice('已恢复登录会话')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

function startEditServerUrl() {
  if (busy.value) return
  serverUrlDraft.value = syncStatus.value.serverUrl
  editingServerUrl.value = true
  errorMsg.value = ''
}

function cancelEditServerUrl() {
  if (busy.value) return
  editingServerUrl.value = false
  serverUrlDraft.value = ''
}

async function saveServerUrl() {
  if (busy.value) return
  const trimmed = serverUrlDraft.value.trim()
  if (!trimmed) {
    showError('请填写同步服务端地址')
    return
  }
  if (!props.api.syncUpdateServerURL) {
    showError('当前运行环境不支持在线切换服务端地址')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncUpdateServerURL(trimmed)
    if (unmounted) return
    ++statusSeq
    editingServerUrl.value = false
    serverUrlDraft.value = ''
    serverInput.value = nextStatus.serverUrl
    applySyncStatus(nextStatus)
    await refreshAndEmitConfig()
    showNotice('已更新同步服务端地址')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onLogout() {
  if (busy.value) return
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncLogout()
    if (unmounted) return
    ++statusSeq
    clearSensitiveInputs()
    inviteCodeInput.value = ''
    editingServerUrl.value = false
    serverUrlDraft.value = ''
    reauthServerTouched.value = false
    editingDeviceId.value = ''
    editingDeviceName.value = ''
    resetDeviceFetchState(true)
    applySyncStatus(nextStatus)
    await refreshAndEmitConfig()
    showNotice('已退出登录')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onInitVault() {
  if (busy.value) return
  if (!initPass.value) {
    showError('请输入端到端同步主密码')
    return
  }
  if (initPass.value !== initConfirm.value) {
    showError('两次输入的同步主密码不一致')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncInitVault(initPass.value)
    if (unmounted) return
    ++statusSeq
    initPass.value = ''
    initConfirm.value = ''
    applySyncStatus(nextStatus)
    showNotice('已初始化零知识加密保险库')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onUnlockVault() {
  if (busy.value) return
  if (!unlockPass.value) {
    showError('请输入端到端同步主密码')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncUnlockVault(unlockPass.value)
    if (unmounted) return
    ++statusSeq
    unlockPass.value = ''
    clearResetVaultInputs()
    applySyncStatus(nextStatus)
    showNotice('已解锁加密保险库')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onResetVault() {
  if (busy.value) return
  if (!resetPass.value) {
    showError('请输入新的同步主密码')
    return
  }
  if (resetPass.value !== resetConfirm.value) {
    showError('两次输入的新同步主密码不一致')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncResetVault(resetPass.value)
    if (unmounted) return
    ++statusSeq
    clearResetVaultInputs()
    applySyncStatus(nextStatus)
    showNotice('云端保险库已重置并重新建立加密同步')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onUpdateSyncConfig() {
  if (!cfg.value) return
  errorMsg.value = ''
  const seq = ++cfgSeq
  const maxFileSync = Number(cfg.value.maxFileSyncSizeMB)
  const prefetchFile = Number(cfg.value.autoPrefetchFileMaxMB)
  const payload: AppConfig = {
    ...cfg.value,
    autoPrefetchMaxMB: Math.trunc(Number(cfg.value.autoPrefetchMaxMB) || 0),
    syncFilesEnabled: cfg.value.syncFilesEnabled !== false,
    maxFileSyncSizeMB:
      Number.isFinite(maxFileSync) && maxFileSync > 0 ? Math.trunc(maxFileSync) : 20,
    autoPrefetchFileMaxMB:
      Number.isFinite(prefetchFile) && prefetchFile >= 0 ? Math.trunc(prefetchFile) : 10,
    ignoredAppBundleIDs: [...cfg.value.ignoredAppBundleIDs],
  }
  try {
    const updated = await props.api.updateConfig(payload)
    if (unmounted) return
    const norm = normalizeConfig(updated)
    if (seq === cfgSeq) {
      cfg.value = norm
      emit('configUpdated', norm)
    }
    await refreshSyncStatus()
    showNotice('已更新同步设置')
  } catch (err) {
    showError(err)
    void refreshConfig().catch(() => {})
  }
}

async function onTriggerSyncNow() {
  if (busy.value) return
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.triggerSyncNow()
    if (unmounted) return
    ++statusSeq
    applySyncStatus(nextStatus)
    showNotice('已完成手动同步')
  } catch (err) {
    showError(err)
    void refreshSyncStatus().catch(() => {})
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onRotateSyncKeys() {
  if (busy.value || !props.api.syncRotateKeys) return
  busy.value = true
  errorMsg.value = ''
  try {
    const nextStatus = await props.api.syncRotateKeys()
    if (unmounted) return
    ++statusSeq
    applySyncStatus(nextStatus)
    showNotice(`已完成前向安全密钥棘轮演进（当前代数 #${nextStatus.keyGen ?? 1}）`)
  } catch (err) {
    showError(err)
    void refreshSyncStatus().catch(() => {})
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onChangePassphrase() {
  if (busy.value) return
  if (!oldPass.value || !newPass.value) {
    showError('请填写当前同步主密码与新同步主密码')
    return
  }
  if (newPass.value !== confirmNewPass.value) {
    showError('两次输入的新同步主密码不一致')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    await props.api.syncChangePassphrase(oldPass.value, newPass.value)
    if (unmounted) return
    clearChangePassInputs()
    showNotice('同步主密码已更新')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

function startRenameDevice(dev: DeviceInfo) {
  if (busy.value) return
  editingDeviceId.value = dev.deviceId
  editingDeviceName.value = dev.deviceName
}

function cancelRenameDevice() {
  if (busy.value) return
  editingDeviceId.value = ''
  editingDeviceName.value = ''
}

async function saveRenameDevice(dev: DeviceInfo) {
  if (busy.value) return
  const trimmed = editingDeviceName.value.trim()
  if (!trimmed) {
    showError('设备名称不能为空')
    return
  }
  busy.value = true
  errorMsg.value = ''
  try {
    await props.api.renameSyncDevice(dev.deviceId, trimmed)
    if (unmounted) return
    editingDeviceId.value = ''
    editingDeviceName.value = ''
    await refreshDevices({ force: true, afterMutation: true })
    if (dev.isCurrent) {
      await refreshAndEmitConfig()
    }
    showNotice('设备名称已更新')
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

async function onRevokeDevice(dev: DeviceInfo) {
  if (busy.value) return
  busy.value = true
  errorMsg.value = ''
  try {
    await props.api.revokeSyncDevice(dev.deviceId)
    if (unmounted) return
    await refreshDevices({ force: true, afterMutation: true })
    showNotice(`已移除设备 ${dev.deviceName}`)
  } catch (err) {
    showError(err)
  } finally {
    if (!unmounted) {
      busy.value = false
    }
  }
}

const unsubs: Array<() => void> = []

onMounted(() => {
  unsubs.push(
    props.api.onEvent('sync:status', (next: SyncStatus) => {
      if (unmounted || !next) return
      ++statusSeq
      applySyncStatus(next)
    }),
    props.api.onEvent('config:changed', (next: AppConfig) => {
      if (unmounted || !next) return
      ++cfgSeq
      const norm = normalizeConfig(next)
      cfg.value = norm
      syncFormDefaultsFromLoaded(syncStatus.value, norm)
    }),
    props.api.onEvent('settings:shown', () => {
      if (unmounted) return
      if (!devicesInFlightPromise) {
        loadedDevicesAccountKey = ''
      }
      void loadInitial()
    }),
    props.api.onEvent('settings:hidden', () => {
      if (unmounted) return
      clearSensitiveInputs()
      editingServerUrl.value = false
      serverUrlDraft.value = ''
      reauthServerTouched.value = false
      editingDeviceId.value = ''
      editingDeviceName.value = ''
      errorMsg.value = ''
    }),
  )
  void loadInitial()
})

onActivated(() => {
  if (unmounted) return
  void refreshSyncStatus().catch(() => {})
})

onUnmounted(() => {
  unmounted = true
  clearSensitiveInputs()
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <section data-testid="sync-settings-panel" class="space-y-3.5">
    <div
      v-if="noticeMsg"
      class="px-3 py-1.5 rounded-lg bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
    >
      {{ noticeMsg }}
    </div>
    <div
      v-if="errorMsg"
      class="px-3 py-1.5 rounded-lg bg-red-500/15 text-red-700 dark:text-red-300"
    >
      {{ errorMsg }}
    </div>

    <!-- 状态 1：未登录 (!userId) -->
    <div v-if="viewMode === 'unauth'" data-testid="sync-state-unauth" class="space-y-3">
      <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-1">
        <div class="font-medium">零知识端到端加密云同步</div>
        <div class="text-neutral-500 text-[11px]">
          连接自托管同步服务端后，剪贴板记录、收藏分组与图片均在本地经端到端加密后再上传，服务端零明文可见。
        </div>
      </div>

      <div class="inline-flex p-0.5 rounded-lg bg-black/5 dark:bg-white/10">
        <button
          type="button"
          data-testid="sync-mode-login"
          class="px-3 py-1 rounded-md transition-colors"
          :class="
            authMode === 'login'
              ? 'bg-white dark:bg-neutral-700 font-medium shadow-xs'
              : 'text-neutral-500'
          "
          @click="switchAuthMode('login')"
        >
          登录已有账号
        </button>
        <button
          type="button"
          data-testid="sync-mode-register"
          class="px-3 py-1 rounded-md transition-colors"
          :class="
            authMode === 'register'
              ? 'bg-white dark:bg-neutral-700 font-medium shadow-xs'
              : 'text-neutral-500'
          "
          @click="switchAuthMode('register')"
        >
          注册新账号
        </button>
      </div>

      <form class="space-y-2.5" @submit.prevent="onSubmitAuth(false)">
        <div>
          <label class="block font-medium mb-1">同步服务端地址</label>
          <input
            v-model="serverInput"
            data-testid="sync-input-server"
            type="text"
            placeholder="https://sync.example.com 或 http://192.168.1.10:8090"
            spellcheck="false"
            autocorrect="off"
            autocapitalize="off"
            autocomplete="off"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
          />
        </div>

        <div class="grid grid-cols-2 gap-2.5">
          <div>
            <label class="block font-medium mb-1">用户名</label>
            <input
              v-model="usernameInput"
              data-testid="sync-input-username"
              type="text"
              placeholder="输入账号用户名"
              spellcheck="false"
              autocorrect="off"
              autocapitalize="off"
              autocomplete="off"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
            />
          </div>
          <div>
            <label class="block font-medium mb-1">账号登录密码</label>
            <PasswordInput
              v-model="passwordInput"
              input-test-id="sync-input-password"
              placeholder="仅用于服务端身份鉴权"
              :reset-mask-key="passwordMaskResetKey"
            />
          </div>
        </div>

        <div v-if="authMode === 'register'" class="grid grid-cols-2 gap-2.5">
          <div>
            <label class="block font-medium mb-1">邀请码（按服务端策略选填）</label>
            <input
              v-model="inviteCodeInput"
              data-testid="sync-input-invite"
              type="text"
              placeholder="如启用邀请码注册请填写"
              spellcheck="false"
              autocorrect="off"
              autocapitalize="off"
              autocomplete="off"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 font-mono select-text"
            />
          </div>
          <div>
            <label class="block font-medium mb-1">本机设备名称</label>
            <input
              v-model="deviceNameInput"
              data-testid="sync-input-device-name"
              type="text"
              :placeholder="deviceNamePlaceholder"
              spellcheck="false"
              autocorrect="off"
              autocapitalize="off"
              autocomplete="off"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
              @input="deviceNameTouched = true"
            />
          </div>
        </div>

        <!-- 切换不同账号二次确认提示框 -->
        <div
          v-if="switchConfirmInfo"
          data-testid="sync-switch-confirm"
          class="p-3 rounded-xl border border-amber-500/40 bg-amber-500/10 space-y-2"
        >
          <div class="font-medium text-amber-800 dark:text-amber-300">
            检测到切换同步账号确认
          </div>
          <div class="text-[11px] text-amber-700 dark:text-amber-200/90">
            本机此前曾绑定账号
            <span class="font-mono font-semibold">{{ switchConfirmInfo.boundUsername || '旧账号' }}</span>
            <span v-if="switchConfirmInfo.boundServerUrl">
              （{{ switchConfirmInfo.boundServerUrl }}）
            </span>
            。为避免不同账号间的剪贴板隐私记录相互串扰，继续登录新账号前将先清空本机现有历史记录与缓存。
          </div>
          <div class="flex gap-2">
            <button
              type="button"
              data-testid="sync-switch-confirm-btn"
              :disabled="busy"
              class="px-3 py-1.5 rounded-lg bg-amber-600 text-white disabled:opacity-50"
              @click="onSubmitAuth(true)"
            >
              清空本机旧历史并继续
            </button>
            <button
              type="button"
              data-testid="sync-switch-cancel-btn"
              :disabled="busy"
              class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
              @click="switchConfirmInfo = null"
            >
              取消
            </button>
          </div>
        </div>

        <button
          v-else
          type="submit"
          data-testid="sync-auth-submit"
          :disabled="busy"
          class="px-4 py-1.5 rounded-lg bg-blue-600 text-white font-medium disabled:opacity-50"
          @click.prevent="onSubmitAuth(false)"
        >
          {{ busy ? '连接中...' : authMode === 'register' ? '注册并绑定账号' : '登录并绑定账号' }}
        </button>
      </form>
    </div>

    <!-- 状态 2：登录过期 / 设备被远程踢下线 (userId && state === 'auth_expired') -->
    <div v-else-if="viewMode === 'expired'" data-testid="sync-state-expired" class="space-y-3">
      <div class="p-3 rounded-xl border border-amber-500/40 bg-amber-500/10 space-y-1">
        <div class="font-medium text-amber-800 dark:text-amber-300">
          登录会话已失效或当前设备已被远程移除
        </div>
        <div class="text-[11px] text-amber-700 dark:text-amber-200/90">
          账号 <span class="font-mono font-medium">{{ syncStatus.username }}</span>（{{
            syncStatus.serverUrl
          }}）需要重新验证登录密码以恢复云同步会话。
        </div>
        <div v-if="syncStatus.lastError" class="text-[11px] font-mono text-amber-700/80 dark:text-amber-300/80">
          原因：{{ syncStatus.lastError }}
        </div>
      </div>

      <form class="space-y-2.5 p-3 rounded-xl border border-black/10 dark:border-white/10" @submit.prevent="onReauthenticate">
        <div>
          <label class="block font-medium mb-1">同步服务端地址</label>
          <input
            v-model="reauthServerInput"
            data-testid="sync-reauth-server"
            type="text"
            placeholder="https://sync.example.com 或 http://192.168.1.10:8090"
            spellcheck="false"
            autocorrect="off"
            autocapitalize="off"
            autocomplete="off"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
            @input="reauthServerTouched = true"
          />
        </div>
        <div>
          <label class="block font-medium mb-1">重新输入账号登录密码</label>
          <PasswordInput
            v-model="reauthPassword"
            input-test-id="sync-reauth-password"
            placeholder="输入登录密码恢复本机设备会话"
            :reset-mask-key="passwordMaskResetKey"
          />
        </div>
        <div class="flex gap-2">
          <button
            type="submit"
            data-testid="sync-reauth-submit"
            :disabled="busy"
            class="px-3.5 py-1.5 rounded-lg bg-blue-600 text-white font-medium disabled:opacity-50"
            @click.prevent="onReauthenticate"
          >
            {{ busy ? '验证中...' : '重新登录恢复会话' }}
          </button>
          <button
            type="button"
            data-testid="sync-logout-btn"
            :disabled="busy"
            class="px-3.5 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700 text-red-600 dark:text-red-400"
            @click="onLogout"
          >
            退出登录
          </button>
        </div>
      </form>
    </div>

    <!-- 状态 3：零知识保险库待初始化 / 待解锁 (userId && state === 'vault_locked') -->
    <div v-else-if="viewMode === 'vault'" data-testid="sync-state-vault" class="space-y-3">
      <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2">
        <div class="flex items-center justify-between gap-2">
          <div class="min-w-0">
            <div class="font-medium truncate">{{ syncStatus.username }}</div>
            <div class="text-[11px] text-neutral-500 font-mono flex items-center gap-1.5 flex-wrap">
              <span class="truncate">{{ syncStatus.serverUrl }}</span>
              <button
                v-if="!editingServerUrl && props.api.syncUpdateServerURL"
                type="button"
                data-testid="sync-edit-server-btn"
                :disabled="busy"
                class="font-sans text-blue-600 dark:text-blue-400 hover:underline disabled:opacity-50"
                @click="startEditServerUrl"
              >
                修改地址
              </button>
            </div>
          </div>
          <button
            type="button"
            data-testid="sync-logout-btn"
            :disabled="busy"
            class="px-3 py-1 rounded-lg bg-neutral-200 dark:bg-neutral-700 text-red-600 dark:text-red-400 shrink-0"
            @click="onLogout"
          >
            退出登录
          </button>
        </div>

        <form
          v-if="editingServerUrl"
          data-testid="sync-edit-server-form"
          class="pt-2 border-t border-black/6 dark:border-white/8 space-y-1.5"
          @submit.prevent="saveServerUrl"
        >
          <div class="flex items-center gap-1.5">
            <input
              v-model="serverUrlDraft"
              data-testid="sync-edit-server-input"
              type="text"
              placeholder="https://sync.example.com 或 http://192.168.1.10:8090"
              spellcheck="false"
              autocorrect="off"
              autocapitalize="off"
              autocomplete="off"
              class="flex-1 px-2.5 py-1 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 font-mono select-text"
            />
            <button
              type="submit"
              data-testid="sync-edit-server-save"
              :disabled="busy"
              class="px-2.5 py-1 rounded-lg bg-blue-600 text-white disabled:opacity-50"
              @click.prevent="saveServerUrl"
            >
              保存
            </button>
            <button
              type="button"
              data-testid="sync-edit-server-cancel"
              :disabled="busy"
              class="px-2.5 py-1 rounded-lg bg-neutral-200 dark:bg-neutral-700 disabled:opacity-50"
              @click="cancelEditServerUrl"
            >
              取消
            </button>
          </div>
          <div class="text-[11px] text-neutral-500">
            切换至同一服务端的局域网 IP 或公网域名时，本机历史记录与加密会话将完整保留。
          </div>
        </form>
      </div>

      <!-- 3A：首次初始化保险库 -->
      <form
        v-if="!syncStatus.vaultInitialized"
        class="p-3 rounded-xl border border-blue-500/30 bg-blue-500/5 space-y-2.5"
        @submit.prevent="onInitVault"
      >
        <div class="font-medium">初始化端到端同步主密码</div>
        <div class="text-[11px] text-neutral-500">
          同步主密码仅在本机内存派生零知识加密密钥，绝不发送至服务器。请设置独立于登录密码的强密码并妥善牢记。
        </div>
        <div class="grid grid-cols-2 gap-2.5">
          <div>
            <label class="block font-medium mb-1">设置同步主密码</label>
            <PasswordInput
              v-model="initPass"
              input-test-id="sync-vault-init-pass"
              placeholder="输入端到端同步主密码"
              :reset-mask-key="passwordMaskResetKey"
            />
          </div>
          <div>
            <label class="block font-medium mb-1">确认同步主密码</label>
            <PasswordInput
              v-model="initConfirm"
              input-test-id="sync-vault-init-confirm"
              placeholder="再次输入同步主密码"
              :reset-mask-key="passwordMaskResetKey"
            />
          </div>
        </div>
        <button
          type="submit"
          data-testid="sync-vault-init-submit"
          :disabled="busy"
          class="px-3.5 py-1.5 rounded-lg bg-blue-600 text-white font-medium disabled:opacity-50"
          @click.prevent="onInitVault"
        >
          {{ busy ? '初始化中...' : '初始化加密保险库' }}
        </button>
      </form>

      <!-- 3B：已存在保险库，输入同步主密码解锁或重置 -->
      <div v-else class="space-y-2.5">
        <form
          class="p-3 rounded-xl border border-amber-500/30 bg-amber-500/5 space-y-2.5"
          @submit.prevent="onUnlockVault"
        >
          <div class="font-medium">解锁端到端加密保险库</div>
          <div v-if="syncStatus.lastError" class="text-[11px] text-amber-700 dark:text-amber-300">
            {{ syncStatus.lastError }}
          </div>
          <div class="text-[11px] text-neutral-500">
            请输入该账号的端到端同步主密码以解封云端密钥环（Epoch #{{ syncStatus.vaultEpoch }}），解锁后将安全保存在{{
              credentialStoreLabel
            }}中。
          </div>
          <div class="flex gap-2">
            <PasswordInput
              v-model="unlockPass"
              input-test-id="sync-vault-unlock-pass"
              placeholder="输入端到端同步主密码"
              wrapper-class="flex-1"
              :reset-mask-key="passwordMaskResetKey"
            />
            <button
              type="submit"
              data-testid="sync-vault-unlock-submit"
              :disabled="busy"
              class="px-3.5 py-1.5 rounded-lg bg-blue-600 text-white font-medium disabled:opacity-50"
              @click.prevent="onUnlockVault"
            >
              {{ busy ? '解锁中...' : '解锁保险库' }}
            </button>
          </div>
        </form>

        <div>
          <button
            type="button"
            data-testid="sync-vault-reset-toggle"
            class="text-[11px] text-neutral-500 hover:text-red-600 dark:hover:text-red-400 underline"
            @click="toggleResetVaultBox"
          >
            忘记同步密码？重置云端保险库
          </button>

          <form
            v-if="showResetBox"
            data-testid="sync-vault-reset-box"
            class="mt-2 p-3 rounded-xl border border-red-500/40 bg-red-500/10 space-y-2.5"
            @submit.prevent="onResetVault"
          >
            <div class="font-medium text-red-700 dark:text-red-300">
              危险操作确认：清空并重置云端保险库
            </div>
            <div class="text-[11px] text-red-700/90 dark:text-red-200/90">
              由于服务端零知识不保存主密码，重置将永久清空云端现有的全部旧加密数据，并使用新密码将本机当前存活的剪贴板记录重新加密上传（其他在线设备需输入新密码重新解锁）。
            </div>
            <div class="grid grid-cols-2 gap-2">
              <PasswordInput
                v-model="resetPass"
                input-test-id="sync-vault-reset-pass"
                placeholder="设置新同步主密码"
                :reset-mask-key="passwordMaskResetKey"
              />
              <PasswordInput
                v-model="resetConfirm"
                input-test-id="sync-vault-reset-confirm"
                placeholder="确认新同步主密码"
                :reset-mask-key="passwordMaskResetKey"
              />
            </div>
            <div class="flex gap-2">
              <button
                type="submit"
                data-testid="sync-vault-reset-submit"
                :disabled="busy"
                class="px-3 py-1.5 rounded-lg bg-red-600 text-white font-medium disabled:opacity-50"
                @click.prevent="onResetVault"
              >
                确认清空云端并重置保险库
              </button>
              <button
                type="button"
                data-testid="sync-vault-reset-cancel"
                :disabled="busy"
                class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
                @click="clearResetVaultInputs"
              >
                取消
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>

    <!-- 状态 4：已绑定控制面板 (userId && state in {idle, syncing, offline, quota_exceeded, disabled}) -->
    <div v-else data-testid="sync-state-panel" class="space-y-3.5">
      <!-- 账号与同步状态卡片 -->
      <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5">
        <div class="flex items-center justify-between gap-2">
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <span class="font-semibold text-sm truncate">{{ syncStatus.username }}</span>
              <span class="px-2 py-0.5 rounded-full text-[11px] font-medium" :class="panelStateMeta.badgeClass">
                {{ panelStateMeta.label }}
              </span>
            </div>
            <div class="text-[11px] text-neutral-500 truncate mt-0.5">
              {{ syncStatus.serverUrl }}
              <button
                v-if="!editingServerUrl && props.api.syncUpdateServerURL"
                type="button"
                data-testid="sync-edit-server-btn"
                :disabled="busy"
                class="ml-1 text-blue-600 dark:text-blue-400 hover:underline disabled:opacity-50"
                @click="startEditServerUrl"
              >
                修改地址
              </button>
              · 最近同步：{{ formatTimestamp(syncStatus.lastSyncAt) }}
              <span v-if="syncStatus.pendingOutboxCount > 0">
                · 待推送 {{ syncStatus.pendingOutboxCount }} 项
              </span>
            </div>
          </div>

          <div class="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              data-testid="sync-trigger-now"
              :disabled="busy || !cfg?.syncEnabled || syncStatus.state === 'syncing'"
              class="px-3 py-1.5 rounded-lg bg-blue-600 text-white disabled:opacity-50"
              @click="onTriggerSyncNow"
            >
              {{ syncStatus.state === 'syncing' ? '同步中...' : '立即同步' }}
            </button>
            <button
              type="button"
              data-testid="sync-logout-btn"
              :disabled="busy"
              class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700 text-red-600 dark:text-red-400 disabled:opacity-50"
              @click="onLogout"
            >
              退出登录
            </button>
          </div>
        </div>

        <form
          v-if="editingServerUrl"
          data-testid="sync-edit-server-form"
          class="pt-2 border-t border-black/6 dark:border-white/8 space-y-1.5"
          @submit.prevent="saveServerUrl"
        >
          <div class="flex items-center gap-1.5">
            <input
              v-model="serverUrlDraft"
              data-testid="sync-edit-server-input"
              type="text"
              placeholder="https://sync.example.com 或 http://192.168.1.10:8090"
              spellcheck="false"
              autocorrect="off"
              autocapitalize="off"
              autocomplete="off"
              class="flex-1 px-2.5 py-1 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 font-mono select-text"
            />
            <button
              type="submit"
              data-testid="sync-edit-server-save"
              :disabled="busy"
              class="px-2.5 py-1 rounded-lg bg-blue-600 text-white disabled:opacity-50"
              @click.prevent="saveServerUrl"
            >
              保存
            </button>
            <button
              type="button"
              data-testid="sync-edit-server-cancel"
              :disabled="busy"
              class="px-2.5 py-1 rounded-lg bg-neutral-200 dark:bg-neutral-700 disabled:opacity-50"
              @click="cancelEditServerUrl"
            >
              取消
            </button>
          </div>
          <div class="text-[11px] text-neutral-500">
            切换至同一服务端的局域网 IP 或公网域名时，本机历史记录与加密会话将完整保留。
          </div>
        </form>

        <div
          v-if="syncStatus.state === 'quota_exceeded'"
          class="px-2.5 py-1.5 rounded-lg bg-red-500/10 text-red-700 dark:text-red-300 text-[11px]"
        >
          云端存储配额已满，自动上传已暂停。删除不需要的大图记录或联系管理员扩容后，点击「立即同步」即可恢复。
        </div>
        <div
          v-else-if="syncStatus.state === 'offline' && syncStatus.lastError"
          class="px-2.5 py-1.5 rounded-lg bg-amber-500/10 text-amber-700 dark:text-amber-300 text-[11px]"
        >
          网络连接暂不可用（{{ syncStatus.lastError }}），后台将自动按指数退避重连。
        </div>

        <!-- 云端存储配额条 -->
        <div data-testid="sync-quota-bar" class="space-y-1 pt-1">
          <div class="flex justify-between text-[11px] text-neutral-500">
            <span>云端加密存储占用</span>
            <span>
              {{ formatMB(syncStatus.usedBytes) }} /
              {{ syncStatus.quotaBytes > 0 ? formatMB(syncStatus.quotaBytes) : '不限配额' }}
            </span>
          </div>
          <div class="h-1.5 w-full rounded-full bg-black/8 dark:bg-white/10 overflow-hidden">
            <div
              class="h-full rounded-full transition-all"
              :class="
                syncStatus.state === 'quota_exceeded' || quotaPercent >= 90
                  ? 'bg-red-500'
                  : 'bg-blue-600'
              "
              :style="{ width: `${quotaPercent}%` }"
            />
          </div>
        </div>
      </div>

      <!-- 同步策略配置 -->
      <div v-if="cfg" class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5">
        <label class="flex items-center justify-between gap-2">
          <div>
            <div class="font-medium">开启云同步</div>
            <div class="text-[11px] text-neutral-500">关闭后暂停后台自动同步与实时连接，保留当前账号绑定</div>
          </div>
          <input
            v-model="cfg.syncEnabled"
            data-testid="sync-toggle-enabled"
            type="checkbox"
            @change="onUpdateSyncConfig"
          />
        </label>

        <label class="flex items-center justify-between gap-2 border-t border-black/6 dark:border-white/8 pt-2.5">
          <div>
            <div class="font-medium">跨设备实时接力剪贴板</div>
            <div class="text-[11px] text-neutral-500">其他设备刚复制的新内容在 15 秒内到达时自动写入本机系统剪贴板</div>
          </div>
          <input
            v-model="cfg.autoRelayClipboard"
            data-testid="sync-toggle-relay"
            type="checkbox"
            @change="onUpdateSyncConfig"
          />
        </label>

        <label class="flex items-center justify-between gap-2 border-t border-black/6 dark:border-white/8 pt-2.5">
          <div>
            <div class="font-medium">同步应用偏好设置</div>
            <div class="text-[11px] text-neutral-500">
              加密同步主题、保留策略与过滤列表；快捷键与输入法按 macOS / Windows / Linux 独立同步，开机自启等本机项不同步
            </div>
          </div>
          <input
            v-model="cfg.syncSettingsEnabled"
            data-testid="sync-toggle-settings"
            type="checkbox"
            @change="onUpdateSyncConfig"
          />
        </label>

        <div class="flex items-center justify-between gap-3 border-t border-black/6 dark:border-white/8 pt-2.5">
          <div>
            <div class="font-medium">自动预下载原图与大对象上限</div>
            <div class="text-[11px] text-neutral-500">
              超出上限的大体积图片仅在按 Space 预览或 {{ isWin ? 'Enter' : '↩' }} 粘贴时按需拉取
            </div>
          </div>
          <select
            v-model.number="cfg.autoPrefetchMaxMB"
            data-testid="sync-select-prefetch"
            class="px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
            @change="onUpdateSyncConfig"
          >
            <option :value="0">0 MB（仅按需下载）</option>
            <option :value="2">2 MB（默认推荐）</option>
            <option :value="10">10 MB</option>
            <option
              v-if="![0, 2, 10].includes(cfg.autoPrefetchMaxMB)"
              :value="cfg.autoPrefetchMaxMB"
            >
              {{ cfg.autoPrefetchMaxMB }} MB
            </option>
          </select>
        </div>

        <label class="flex items-center justify-between gap-2 border-t border-black/6 dark:border-white/8 pt-2.5">
          <div>
            <div class="font-medium">同步复制的文件</div>
            <div class="text-[11px] text-neutral-500">
              开启后在复制普通文件且不超过大小上限时端到端加密上传（自动跳过文件夹）
            </div>
          </div>
          <input
            v-model="cfg.syncFilesEnabled"
            data-testid="sync-toggle-files"
            type="checkbox"
            @change="onUpdateSyncConfig"
          />
        </label>

        <div class="flex items-center justify-between gap-3 border-t border-black/6 dark:border-white/8 pt-2.5">
          <div>
            <div class="font-medium">单次同步文件最大总大小</div>
            <div class="text-[11px] text-neutral-500">
              超过此上限的文件仅保留在本机剪贴板历史中，不上传云端
            </div>
          </div>
          <select
            v-model.number="cfg.maxFileSyncSizeMB"
            data-testid="sync-select-file-max"
            :disabled="!cfg.syncFilesEnabled"
            class="px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 disabled:opacity-50"
            @change="onUpdateSyncConfig"
          >
            <option :value="5">5 MB</option>
            <option :value="10">10 MB</option>
            <option :value="20">20 MB（默认推荐）</option>
            <option :value="50">50 MB</option>
            <option :value="64">64 MB</option>
            <option
              v-if="cfg.maxFileSyncSizeMB !== undefined && ![5, 10, 20, 50, 64].includes(cfg.maxFileSyncSizeMB)"
              :value="cfg.maxFileSyncSizeMB"
            >
              {{ cfg.maxFileSyncSizeMB }} MB
            </option>
          </select>
        </div>

        <div class="flex items-center justify-between gap-3 border-t border-black/6 dark:border-white/8 pt-2.5">
          <div>
            <div class="font-medium">自动预下载远端文件上限</div>
            <div class="text-[11px] text-neutral-500">
              上限内的远端同步文件将自动预下载至本机缓存，支持直接粘贴；超出上限则在粘贴或另存为时按需下载
            </div>
          </div>
          <select
            v-model.number="cfg.autoPrefetchFileMaxMB"
            data-testid="sync-select-file-prefetch"
            class="px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
            @change="onUpdateSyncConfig"
          >
            <option :value="0">0 MB（仅按需下载）</option>
            <option :value="2">2 MB</option>
            <option :value="5">5 MB</option>
            <option :value="10">10 MB（默认推荐）</option>
            <option :value="20">20 MB</option>
            <option :value="50">50 MB</option>
            <option :value="64">64 MB</option>
            <option
              v-if="cfg.autoPrefetchFileMaxMB !== undefined && ![0, 2, 5, 10, 20, 50, 64].includes(cfg.autoPrefetchFileMaxMB)"
              :value="cfg.autoPrefetchFileMaxMB"
            >
              {{ cfg.autoPrefetchFileMaxMB }} MB
            </option>
          </select>
        </div>
      </div>

      <!-- 前向安全密钥棘轮与同步主密码 -->
      <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5">
        <div class="flex items-center justify-between gap-2">
          <div>
            <div class="flex items-center gap-1.5 flex-wrap">
              <span class="font-medium">端到端同步主密码（Epoch #{{ syncStatus.vaultEpoch }}）</span>
              <span
                v-if="syncStatus.forwardSecrecy"
                data-testid="sync-fs-badge"
                class="px-2 py-0.5 rounded-full text-[10px] font-medium bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
              >
                前向安全 · 代数 #{{ syncStatus.keyGen || 1 }}
              </span>
            </div>
            <div class="text-[11px] text-neutral-500">
              修改同步主密码仅重新包裹密钥信封，无需重传云端历史数据；删除敏感记录后轮换棘轮密钥可永久擦除旧代数解密能力
            </div>
          </div>
          <div class="flex items-center gap-1.5 shrink-0">
            <button
              v-if="syncStatus.forwardSecrecy && props.api.syncRotateKeys"
              type="button"
              data-testid="sync-rotate-keys-btn"
              :disabled="busy || syncStatus.state === 'syncing'"
              class="px-2.5 py-1.5 rounded-lg bg-emerald-600/15 text-emerald-700 dark:text-emerald-300 hover:bg-emerald-600/25 disabled:opacity-50"
              @click="onRotateSyncKeys"
            >
              轮换棘轮密钥
            </button>
            <button
              v-if="!showChangePass"
              type="button"
              data-testid="sync-change-pass-toggle"
              class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
              @click="showChangePass = true"
            >
              修改同步主密码
            </button>
          </div>
        </div>

        <form
          v-if="showChangePass"
          data-testid="sync-change-pass-form"
          class="space-y-2 pt-2 border-t border-black/6 dark:border-white/8"
          @submit.prevent="onChangePassphrase"
        >
          <PasswordInput
            v-model="oldPass"
            input-test-id="sync-change-old-pass"
            placeholder="当前同步主密码"
            :reset-mask-key="passwordMaskResetKey"
          />
          <div class="grid grid-cols-2 gap-2">
            <PasswordInput
              v-model="newPass"
              input-test-id="sync-change-new-pass"
              placeholder="新同步主密码"
              :reset-mask-key="passwordMaskResetKey"
            />
            <PasswordInput
              v-model="confirmNewPass"
              input-test-id="sync-change-confirm-pass"
              placeholder="确认新同步主密码"
              :reset-mask-key="passwordMaskResetKey"
            />
          </div>
          <div class="flex gap-2">
            <button
              type="submit"
              data-testid="sync-change-pass-submit"
              :disabled="busy"
              class="px-3 py-1.5 rounded-lg bg-blue-600 text-white disabled:opacity-50"
              @click.prevent="onChangePassphrase"
            >
              确认修改
            </button>
            <button
              type="button"
              data-testid="sync-change-pass-cancel"
              :disabled="busy"
              class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
              @click="clearChangePassInputs"
            >
              取消
            </button>
          </div>
        </form>
      </div>

      <!-- 在线设备管理列表 -->
      <div
        data-testid="sync-devices-section"
        class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2"
      >
        <div class="flex items-center justify-between">
          <div class="font-medium">已授权设备列表 ({{ devices.length }})</div>
          <button
            type="button"
            data-testid="sync-devices-refresh"
            :disabled="devicesLoading"
            class="text-[11px] text-blue-600 dark:text-blue-400 hover:underline disabled:opacity-50"
            @click="refreshDevices({ force: true })"
          >
            {{ devicesLoading ? '刷新中...' : '刷新列表' }}
          </button>
        </div>

        <div v-if="devices.length === 0" class="text-[11px] text-neutral-500">
          暂无在线设备信息
        </div>

        <ul v-else class="space-y-1.5">
          <li
            v-for="dev in devices"
            :key="dev.deviceId"
            data-testid="sync-device-item"
            class="px-3 py-2 rounded-lg bg-black/4 dark:bg-white/5 flex items-center justify-between gap-2"
          >
            <div v-if="editingDeviceId === dev.deviceId" class="flex-1 flex items-center gap-1.5">
              <input
                v-model="editingDeviceName"
                data-testid="sync-device-rename-input"
                type="text"
                spellcheck="false"
                autocorrect="off"
                autocapitalize="off"
                autocomplete="off"
                class="flex-1 px-2 py-1 rounded border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
              />
              <button
                type="button"
                data-testid="sync-device-rename-save"
                :disabled="busy"
                class="px-2.5 py-1 rounded bg-blue-600 text-white"
                @click="saveRenameDevice(dev)"
              >
                保存
              </button>
              <button
                type="button"
                data-testid="sync-device-rename-cancel"
                :disabled="busy"
                class="px-2.5 py-1 rounded bg-neutral-200 dark:bg-neutral-700"
                @click="cancelRenameDevice"
              >
                取消
              </button>
            </div>

            <template v-else>
              <div class="min-w-0">
                <div class="flex items-center gap-1.5">
                  <span class="font-medium truncate">{{ dev.deviceName }}</span>
                  <span
                    v-if="dev.isCurrent"
                    class="px-1.5 py-0.2 rounded bg-blue-500/15 text-blue-600 dark:text-blue-400 text-[10px]"
                  >
                    本机
                  </span>
                </div>
                <div class="text-[10px] text-neutral-500">
                  {{ dev.platform }} · 最近活跃 {{ formatTimestamp(dev.lastSeenAt) }}
                </div>
              </div>

              <div class="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  data-testid="sync-device-rename-btn"
                  :disabled="busy"
                  class="text-blue-600 dark:text-blue-400 hover:underline"
                  @click="startRenameDevice(dev)"
                >
                  改名
                </button>
                <button
                  v-if="!dev.isCurrent"
                  type="button"
                  data-testid="sync-device-revoke-btn"
                  :disabled="busy"
                  class="text-red-600 dark:text-red-400 hover:underline"
                  @click="onRevokeDevice(dev)"
                >
                  踢下线
                </button>
              </div>
            </template>
          </li>
        </ul>
      </div>
    </div>
  </section>
</template>
