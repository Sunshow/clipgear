<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useTheme } from '../composables/useTheme'
import {
  clampPanelFontScale,
  clampPanelOpacity,
  DEFAULT_PANEL_FONT_SCALE,
  DEFAULT_PANEL_OPACITY,
  MAX_PANEL_FONT_SCALE,
  MAX_PANEL_OPACITY,
  MIN_PANEL_FONT_SCALE,
  MIN_PANEL_OPACITY,
} from '../composables/usePanelAppearance'
import PhrasesSettingsPanel from '../components/PhrasesSettingsPanel.vue'
import ShortcutRecorderControl from '../components/ShortcutRecorderControl.vue'
import SyncSettingsPanel from '../components/SyncSettingsPanel.vue'
import WindowMgmtSettingsPanel from '../components/WindowMgmtSettingsPanel.vue'
import {
  CORE_SHORTCUT_FIELDS,
  createShortcutRecorder,
  detectHostPlatform,
  getDefaultShortcuts,
  isDesktopCtrlPlatform,
  isFnRelatedShortcut,
  isPopupScopedShortcutField,
  isPrimaryModifierOnly,
  isSidedComboShortcut,
  PORTAL_SHORTCUT_IDS,
  SIZEUP_PRESET_SHORTCUTS,
  validateShortcutCandidate,
  WINDOW_SHORTCUT_FIELDS,
  withDefaultShortcuts,
  type CoreShortcutField,
  type ShortcutField,
} from '../utils/shortcuts'
import type {
  AppConfig,
  BenchmarkReport,
  GlobalShortcutsPortalStatus,
  InputSourceInfo,
  SourceAppSummary,
  StorageStats,
  UpdateStatus,
} from '../types/models'

type SettingsTab =
  | 'general'
  | 'appearance'
  | 'phrases'
  | 'winmgmt'
  | 'shortcuts'
  | 'sync'
  | 'storage'
  | 'privacy'
  | 'about'

function isValidSettingsTab(val: unknown): val is SettingsTab {
  return (
    val === 'general' ||
    val === 'appearance' ||
    val === 'phrases' ||
    val === 'winmgmt' ||
    val === 'shortcuts' ||
    val === 'sync' ||
    val === 'storage' ||
    val === 'privacy' ||
    val === 'about'
  )
}

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const hostPlatform = detectHostPlatform()
const isWin = isDesktopCtrlPlatform()
const isLinux = hostPlatform === 'linux'
const isMac = hostPlatform === 'darwin'
const defaultShortcuts = getDefaultShortcuts(hostPlatform)

const CUSTOMIZABLE_SHORTCUTS: Array<{
  field: CoreShortcutField
  label: string
  desc: string
}> = [
  {
    field: 'globalShortcut',
    label: '全局唤起 / 隐藏弹窗',
    desc: '在任意应用中快速呼出或收起剪贴板悬浮窗',
  },
  {
    field: 'quickPhraseShortcut',
    label: '快捷短语面板',
    desc: isWin
      ? '快速呼出 1~0 预设短语列表（单按数字粘贴并回车提交，按住 Alt 仅粘贴）'
      : '快速呼出 1~0 预设短语列表（单按数字粘贴并回车提交，按住 Option 仅粘贴）',
  },
  {
    field: 'scratchpadShortcut',
    label: '随手记草稿板（可选）',
    desc: '快速呼出多页随手记悬浮面板（支持自动保存、钉住置顶与端到端加密云同步）',
  },
  {
    field: 'screenshotShortcut',
    label: '全局截图（可选）',
    desc: '默认留空以免与常用办公软件冲突；需先在「通用」中启用截图功能',
  },
  {
    field: 'colorPickerShortcut',
    label: '屏幕取色（可选）',
    desc: '默认留空以免冲突；需先在「通用」中启用屏幕取色器',
  },
  {
    field: 'keepAwakeShortcut',
    label: '切换阻止休眠（可选）',
    desc: '默认留空以免冲突；需先在「通用」中启用阻止休眠快捷功能',
  },
  {
    field: 'plainPasteShortcut',
    label: '纯文本粘贴选中项',
    desc: isWin
      ? '选中记录或预览时剥离富文本样式粘贴（同时保留 Shift+Enter）'
      : '选中记录或预览时剥离富文本样式粘贴（同时保留 ⇧↩）',
  },
  {
    field: 'prevTabShortcut',
    label: '切换到左侧标签',
    desc: '在弹窗顶部筛选标签与收藏分组间向左切换',
  },
  {
    field: 'nextTabShortcut',
    label: '切换到右侧标签',
    desc: '在弹窗顶部筛选标签与收藏分组间向右切换',
  },
]

const BUILTIN_SHORTCUT_HINTS: Array<{ keys: string; label: string }> = isWin
  ? [
      { keys: 'Enter', label: '原格式粘贴选中项' },
      { keys: 'Ctrl+1 ~ Ctrl+9', label: '直接粘贴前 1~9 项' },
      { keys: 'Space / Ctrl+Y', label: '快速预览 / 编辑文本' },
      { keys: 'Ctrl+O', label: '直接打开链接或文件' },
      { keys: 'Tab / Shift+Tab', label: '循环切换顶部标签' },
      { keys: 'Ctrl+P', label: '置顶 / 取消置顶记录' },
      { keys: 'Ctrl+D', label: '收藏 / 取消收藏记录' },
      { keys: 'Ctrl+Backspace', label: '删除当前选中记录' },
      { keys: 'Ctrl+F', label: '聚焦顶部搜索框' },
      { keys: 'Esc', label: '退出编辑 / 预览 / 清空搜索 / 收起' },
    ]
  : [
      { keys: '↩', label: '原格式粘贴选中项' },
      { keys: '⌘1 ~ ⌘9', label: '直接粘贴前 1~9 项' },
      { keys: 'Space / ⌘Y', label: '快速预览 / 编辑文本' },
      { keys: '⌘O', label: '直接打开链接或文件' },
      { keys: 'Tab / ⇧Tab', label: '循环切换顶部标签' },
      { keys: '⌘P', label: '置顶 / 取消置顶记录' },
      { keys: '⌘D', label: '收藏 / 取消收藏记录' },
      { keys: '⌘⌫', label: '删除当前选中记录' },
      { keys: '⌘F', label: '聚焦顶部搜索框' },
      { keys: 'Esc', label: '退出编辑 / 预览 / 清空搜索 / 收起' },
    ]

const GLOBAL_CUSTOMIZABLE_SHORTCUTS = CUSTOMIZABLE_SHORTCUTS.filter(
  (item) => !isPopupScopedShortcutField(item.field),
)
const POPUP_CUSTOMIZABLE_SHORTCUTS = CUSTOMIZABLE_SHORTCUTS.filter((item) =>
  isPopupScopedShortcutField(item.field),
)

const appVersion = typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : '0.9.2'

const activeTab = ref<SettingsTab>('general')
const cfg = ref<AppConfig | null>(null)
const stats = ref<StorageStats | null>(null)
const recentApps = ref<SourceAppSummary[]>([])
const inputSources = ref<InputSourceInfo[]>([])
const portalStatus = ref<GlobalShortcutsPortalStatus | null>(null)
const axTrusted = ref(true)
const scTrusted = ref(true)
const shortcutError = ref('')
const recordingField = ref<ShortcutField | null>(null)
const recordingPendingHint = ref('')
const customBundleInput = ref('')
const benchRunning = ref(false)
const benchReport = ref<BenchmarkReport | null>(null)
const updateStatus = ref<UpdateStatus | null>(null)
const updateBusy = ref(false)
const actionNotice = ref('')
const errorNotice = ref('')

const CLIP_REFRESH_DEBOUNCE_MS = 150

let noticeTimer: ReturnType<typeof setTimeout> | null = null
let clipRefreshTimer: ReturnType<typeof setTimeout> | null = null
let windowHiddenByHost = false
let tabExplicitlySet = false
let cfgSeq = 0
let loadSeq = 0
let clipDataSeq = 0
let updateSeq = 0
let unmounted = false

const themeMode = computed(() => cfg.value?.theme ?? 'system')
useTheme(themeMode)

const isPortalShortcutsManaged = computed(() => Boolean(portalStatus.value?.managedByPortal))
const portalAppId = computed(() => portalStatus.value?.appId || 'com.sunshow.clipgear')

function portalIdForField(field: ShortcutField): string {
  return PORTAL_SHORTCUT_IDS[field] ?? field
}

function fullPortalIdForField(field: ShortcutField): string {
  return `${portalAppId.value}:${portalIdForField(field)}`
}

function portalTriggerForField(field: ShortcutField): string {
  const pid = portalIdForField(field)
  const found = portalStatus.value?.shortcuts?.find((s) => s.id === pid)
  return (found?.triggerDescription ?? '').trim()
}

function isOptionalShortcutDisabled(field: CoreShortcutField): boolean {
  if (!cfg.value) return false
  if (field === 'screenshotShortcut') return !cfg.value.screenshotEnabled
  if (field === 'colorPickerShortcut') return !cfg.value.colorPickerEnabled
  if (field === 'keepAwakeShortcut') return !cfg.value.keepAwakeEnabled
  return false
}

const hyprlandLuaBindingSnippet = computed(
  () =>
    `-- ---- ClipGear ----\n` +
    `bind("ALT + SHIFT + V", hl.dsp.global("${portalAppId.value}:toggle_popup"), "ClipGear clipboard")\n` +
    `bind("ALT + SHIFT + K", hl.dsp.global("${portalAppId.value}:quick_phrases"), "ClipGear quick phrases")\n` +
    `bind("ALT + SHIFT + S", hl.dsp.global("${portalAppId.value}:screenshot"), "ClipGear screenshot")`,
)

const hyprlandConfBindingSnippet = computed(
  () =>
    `# ---- ClipGear ----\n` +
    `bind = ALT SHIFT, V, global, ${portalAppId.value}:toggle_popup\n` +
    `bind = ALT SHIFT, K, global, ${portalAppId.value}:quick_phrases\n` +
    `bind = ALT SHIFT, S, global, ${portalAppId.value}:screenshot`,
)

async function copyTextSnippet(text: string, noticeMsg: string) {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
    } else if (props.api.copyScratchText) {
      await props.api.copyScratchText(text)
    }
    showNotice(noticeMsg)
  } catch {
    if (props.api.copyScratchText) {
      try {
        await props.api.copyScratchText(text)
        showNotice(noticeMsg)
        return
      } catch (err) {
        reportError(err)
        return
      }
    }
  }
}

async function onConfigurePortalShortcuts() {
  if (!props.api.configureGlobalShortcuts) return
  try {
    await props.api.configureGlobalShortcuts()
  } catch (err) {
    reportError(err)
  }
}

const hasCustomShortcutChanges = computed(() => {
  if (!cfg.value) return false
  if (isPortalShortcutsManaged.value) {
    return POPUP_CUSTOMIZABLE_SHORTCUTS.some(
      (item) => cfg.value![item.field] !== defaultShortcuts[item.field],
    )
  }
  return CORE_SHORTCUT_FIELDS.some((k) => cfg.value![k] !== defaultShortcuts[k])
})

const hasCoreFnShortcut = computed(() => {
  if (!cfg.value || !isMac) return false
  return CORE_SHORTCUT_FIELDS.some((k) => isFnRelatedShortcut(cfg.value![k]))
})

const hasCoreSidedComboWithoutAx = computed(() => {
  if (!cfg.value || !isMac || axTrusted.value) return false
  return CORE_SHORTCUT_FIELDS.some(
    (k) => !isPopupScopedShortcutField(k) && isSidedComboShortcut(cfg.value![k]),
  )
})

const APPEARANCE_PANELS: Array<{
  key: 'popup' | 'phrases' | 'scratchpad'
  title: string
  desc: string
  opacityField: 'popupOpacity' | 'phrasesOpacity' | 'scratchpadOpacity'
  fontScaleField: 'popupFontScale' | 'phrasesFontScale' | 'scratchpadFontScale'
}> = [
  {
    key: 'popup',
    title: '剪贴板主弹窗',
    desc: '剪贴板历史列表、搜索栏、分类标签与详情预览面板',
    opacityField: 'popupOpacity',
    fontScaleField: 'popupFontScale',
  },
  {
    key: 'phrases',
    title: '快捷短语面板',
    desc: '1 ~ 0 预设短语悬浮窗与槽位预览编辑界面',
    opacityField: 'phrasesOpacity',
    fontScaleField: 'phrasesFontScale',
  },
  {
    key: 'scratchpad',
    title: '随手记面板',
    desc: '多页随手记悬浮草稿窗与钉住置顶编辑界面',
    opacityField: 'scratchpadOpacity',
    fontScaleField: 'scratchpadFontScale',
  },
]

const hasCustomAppearanceChanges = computed(() => {
  if (!cfg.value) return false
  return (
    clampPanelOpacity(cfg.value.popupOpacity) !== DEFAULT_PANEL_OPACITY ||
    clampPanelOpacity(cfg.value.phrasesOpacity) !== DEFAULT_PANEL_OPACITY ||
    clampPanelOpacity(cfg.value.scratchpadOpacity) !== DEFAULT_PANEL_OPACITY ||
    clampPanelFontScale(cfg.value.popupFontScale) !== DEFAULT_PANEL_FONT_SCALE ||
    clampPanelFontScale(cfg.value.phrasesFontScale) !== DEFAULT_PANEL_FONT_SCALE ||
    clampPanelFontScale(cfg.value.scratchpadFontScale) !== DEFAULT_PANEL_FONT_SCALE
  )
})

const customPanelPosCount = computed(() => {
  if (!cfg.value) return 0
  return (
    (cfg.value.popupCustomPos ? 1 : 0) +
    (cfg.value.phrasesCustomPos ? 1 : 0) +
    (cfg.value.scratchpadCustomPos ? 1 : 0)
  )
})

const hasAnyCustomPanelPos = computed(() => customPanelPosCount.value > 0)

async function onResetPanelPosition(target: 'popup' | 'phrases' | 'scratchpad' | 'all') {
  if (!cfg.value) return
  try {
    const tasks: Array<Promise<unknown>> = []
    if ((target === 'popup' || target === 'all') && cfg.value.popupCustomPos) {
      if (props.api.resetPopupPosition) tasks.push(props.api.resetPopupPosition())
      cfg.value.popupCustomPos = false
      cfg.value.popupPosX = 0
      cfg.value.popupPosY = 0
    }
    if ((target === 'phrases' || target === 'all') && cfg.value.phrasesCustomPos) {
      if (props.api.resetPhrasesPosition) tasks.push(props.api.resetPhrasesPosition())
      cfg.value.phrasesCustomPos = false
      cfg.value.phrasesPosX = 0
      cfg.value.phrasesPosY = 0
    }
    if ((target === 'scratchpad' || target === 'all') && cfg.value.scratchpadCustomPos) {
      if (props.api.resetScratchpadPosition) tasks.push(props.api.resetScratchpadPosition())
      cfg.value.scratchpadCustomPos = false
      cfg.value.scratchpadPosX = 0
      cfg.value.scratchpadPosY = 0
    }
    await Promise.all(tasks)
    if (!unmounted) {
      showNotice('已恢复默认弹窗位置')
    }
  } catch (err) {
    reportError(err)
  }
}

function resetDefaultAppearance() {
  if (!cfg.value) return
  cfg.value.popupOpacity = DEFAULT_PANEL_OPACITY
  cfg.value.phrasesOpacity = DEFAULT_PANEL_OPACITY
  cfg.value.scratchpadOpacity = DEFAULT_PANEL_OPACITY
  cfg.value.popupFontScale = DEFAULT_PANEL_FONT_SCALE
  cfg.value.phrasesFontScale = DEFAULT_PANEL_FONT_SCALE
  cfg.value.scratchpadFontScale = DEFAULT_PANEL_FONT_SCALE
  void saveConfig()
}

function clampCenterPct(val: unknown): number {
  const n = Math.trunc(Number(val))
  if (!Number.isFinite(n) || n <= 0) return 70
  if (n < 20) return 20
  if (n > 100) return 100
  return n
}

function normalizeConfig(raw: AppConfig): AppConfig {
  const maxFileSync = Number(raw.maxFileSyncSizeMB)
  const prefetchFile = Number(raw.autoPrefetchFileMaxMB)
  return {
    ...withDefaultShortcuts(raw, hostPlatform),
    popupCustomPos: Boolean(raw.popupCustomPos),
    phrasesCustomPos: Boolean(raw.phrasesCustomPos),
    scratchpadCustomPos: Boolean(raw.scratchpadCustomPos),
    popupOpacity: clampPanelOpacity(raw.popupOpacity),
    phrasesOpacity: clampPanelOpacity(raw.phrasesOpacity),
    scratchpadOpacity: clampPanelOpacity(raw.scratchpadOpacity),
    popupFontScale: clampPanelFontScale(raw.popupFontScale),
    phrasesFontScale: clampPanelFontScale(raw.phrasesFontScale),
    scratchpadFontScale: clampPanelFontScale(raw.scratchpadFontScale),
    screenshotEnabled: Boolean(raw.screenshotEnabled),
    colorPickerEnabled: Boolean(raw.colorPickerEnabled),
    colorPickerFormat:
      raw.colorPickerFormat === 'rgb' || raw.colorPickerFormat === 'hsl'
        ? raw.colorPickerFormat
        : 'hex',
    keepAwakeEnabled: Boolean(raw.keepAwakeEnabled),
    keepAwakeMode: raw.keepAwakeMode === 'system' ? 'system' : 'display',
    windowMgmtEnabled: Boolean(raw.windowMgmtEnabled),
    windowCenterWidthPct: clampCenterPct(raw.windowCenterWidthPct),
    windowCenterHeightPct: clampCenterPct(raw.windowCenterHeightPct),
    forcePopupInputSource: Boolean(raw.forcePopupInputSource),
    popupInputSourceId: raw.popupInputSourceId ?? '',
    syncFilesEnabled: raw.syncFilesEnabled !== false,
    maxFileSyncSizeMB:
      Number.isFinite(maxFileSync) && maxFileSync > 0 ? Math.trunc(maxFileSync) : 20,
    autoPrefetchFileMaxMB:
      Number.isFinite(prefetchFile) && prefetchFile >= 0 ? Math.trunc(prefetchFile) : 10,
    syncSettingsEnabled: raw.syncSettingsEnabled !== false,
    autoCheckUpdates: raw.autoCheckUpdates !== false,
    ignoredAppBundleIDs: Array.isArray(raw.ignoredAppBundleIDs)
      ? [...raw.ignoredAppBundleIDs]
      : [],
  }
}

function showNotice(msg: string) {
  if (unmounted) return
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  errorNotice.value = ''
  actionNotice.value = msg
  if (msg) {
    noticeTimer = setTimeout(() => {
      noticeTimer = null
      actionNotice.value = ''
    }, 2000)
  }
}

function reportError(err: unknown) {
  if (unmounted) return
  errorNotice.value = err instanceof Error ? err.message : String(err)
}

function selectTab(tab: SettingsTab) {
  tabExplicitlySet = true
  setRecordingField(null)
  activeTab.value = tab
}

function onChildConfigUpdated(next: AppConfig) {
  ++cfgSeq
  cfg.value = normalizeConfig(next)
}

function formatMB(bytes: number) {
  return (bytes / (1024 * 1024)).toFixed(2) + ' MB'
}

function clearClipRefreshTimer() {
  if (clipRefreshTimer) {
    clearTimeout(clipRefreshTimer)
    clipRefreshTimer = null
  }
}

function isViewVisible(): boolean {
  return !windowHiddenByHost && document.visibilityState !== 'hidden'
}

async function refreshClipData() {
  const seq = ++clipDataSeq
  const [loadedStats, apps] = await Promise.all([
    props.api.getStorageStats(),
    props.api.listRecentSourceApps(),
  ])
  if (unmounted || seq !== clipDataSeq) return
  stats.value = loadedStats
  recentApps.value = apps ?? []
}

function scheduleClipDataRefresh() {
  clearClipRefreshTimer()
  clipRefreshTimer = setTimeout(() => {
    clipRefreshTimer = null
    if (unmounted || !isViewVisible()) return
    void refreshClipData().catch(reportError)
  }, CLIP_REFRESH_DEBOUNCE_MS)
}

async function loadAll() {
  clearClipRefreshTimer()
  const myCfgSeq = ++cfgSeq
  const myLoadSeq = ++loadSeq
  const myClipSeq = ++clipDataSeq
  const myUpdSeq = ++updateSeq
  const [loadedCfg, trusted, loadedStats, apps, loadedUpdate, loadedInputs, loadedPortal] =
    await Promise.all([
      props.api.getConfig(),
      props.api.getAccessibilityStatus(),
      props.api.getStorageStats(),
      props.api.listRecentSourceApps(),
      props.api.getUpdateStatus
        ? props.api.getUpdateStatus().catch(() => null)
        : Promise.resolve(null),
      props.api.listInputSources
        ? props.api.listInputSources().catch(() => [])
        : Promise.resolve([]),
      props.api.getGlobalShortcutsPortalStatus
        ? props.api.getGlobalShortcutsPortalStatus().catch(() => null)
        : Promise.resolve(null),
    ])
  if (unmounted) return
  if (myCfgSeq === cfgSeq) {
    cfg.value = normalizeConfig(loadedCfg)
  }
  if (myLoadSeq === loadSeq) {
    axTrusted.value = trusted
    inputSources.value = Array.isArray(loadedInputs) ? loadedInputs : []
    portalStatus.value = loadedPortal
  }
  if (
    (loadedCfg.screenshotEnabled || loadedCfg.colorPickerEnabled) &&
    !isWin &&
    props.api.getScreenCaptureStatus
  ) {
    const scOk = await props.api.getScreenCaptureStatus().catch(() => false)
    if (!unmounted && myLoadSeq === loadSeq) {
      scTrusted.value = scOk
    }
  } else if (isWin && myLoadSeq === loadSeq) {
    scTrusted.value = true
  }
  if (myClipSeq === clipDataSeq) {
    stats.value = loadedStats
    recentApps.value = apps ?? []
  }
  if (myUpdSeq === updateSeq && loadedUpdate) {
    updateStatus.value = loadedUpdate
  }
}

function refreshAllSafe() {
  void loadAll().catch(reportError)
}

async function saveConfig(): Promise<boolean> {
  if (!cfg.value) return false
  shortcutError.value = ''
  errorNotice.value = ''
  const myCfgSeq = ++cfgSeq
  const payload: AppConfig = {
    ...cfg.value,
    popupOpacity: clampPanelOpacity(cfg.value.popupOpacity),
    phrasesOpacity: clampPanelOpacity(cfg.value.phrasesOpacity),
    scratchpadOpacity: clampPanelOpacity(cfg.value.scratchpadOpacity),
    popupFontScale: clampPanelFontScale(cfg.value.popupFontScale),
    phrasesFontScale: clampPanelFontScale(cfg.value.phrasesFontScale),
    scratchpadFontScale: clampPanelFontScale(cfg.value.scratchpadFontScale),
    retentionDays: Math.trunc(Number(cfg.value.retentionDays) || 0),
    maxItems: Math.trunc(Number(cfg.value.maxItems) || 0),
    maxBlobSizeMB: Math.trunc(Number(cfg.value.maxBlobSizeMB) || 0),
    maxTextSizeMB: Math.trunc(Number(cfg.value.maxTextSizeMB) || 0),
    ignoredAppBundleIDs: [...cfg.value.ignoredAppBundleIDs],
  }
  try {
    const updated = await props.api.updateConfig(payload)
    if (unmounted) return false
    if (myCfgSeq === cfgSeq) {
      cfg.value = normalizeConfig(updated)
    }
    showNotice('已保存设置')
    return true
  } catch (err: any) {
    if (unmounted) return false
    const msg = err?.message || String(err)
    if (activeTab.value === 'shortcuts' || activeTab.value === 'winmgmt') {
      shortcutError.value = msg
    } else {
      errorNotice.value = msg
    }
    const reloadSeq = ++cfgSeq
    try {
      const latest = await props.api.getConfig()
      if (!unmounted && reloadSeq === cfgSeq) {
        cfg.value = normalizeConfig(latest)
      }
    } catch (reloadErr) {
      reportError(reloadErr)
    }
    return false
  }
}

const shortcutRecorder = createShortcutRecorder(
  {
    onRecorded(combo: string) {
      const field = recordingField.value
      if (!field) return
      applyShortcutValue(field, combo)
    },
    onCancel() {
      setRecordingField(null)
    },
    onPendingHintChange(hint: string) {
      recordingPendingHint.value = hint
    },
  },
  hostPlatform,
)

function setRecordingField(next: ShortcutField | null) {
  const prev = recordingField.value
  shortcutRecorder.reset()
  recordingPendingHint.value = ''
  recordingField.value = next
  if (prev !== next && props.api.setShortcutRecording) {
    void props.api.setShortcutRecording(next !== null).catch(() => {})
  }
}

function applyShortcutValue(field: ShortcutField, candidate: string) {
  if (!cfg.value) return
  shortcutError.value = ''
  const conflictMsg = validateShortcutCandidate(field, candidate, cfg.value, hostPlatform)
  if (conflictMsg) {
    shortcutError.value = conflictMsg
    setRecordingField(null)
    return
  }
  cfg.value[field] = candidate
  setRecordingField(null)
  void saveConfig()
}

function toggleRecordShortcut(field: ShortcutField) {
  shortcutError.value = ''
  setRecordingField(recordingField.value === field ? null : field)
}

function clearShortcut(field: ShortcutField) {
  if (!cfg.value) return
  setRecordingField(null)
  cfg.value[field] = ''
  void saveConfig()
}

function resetDefaultShortcuts() {
  if (!cfg.value) return
  setRecordingField(null)
  if (isPortalShortcutsManaged.value) {
    for (const item of POPUP_CUSTOMIZABLE_SHORTCUTS) {
      cfg.value[item.field] = defaultShortcuts[item.field]
    }
  } else {
    for (const field of CORE_SHORTCUT_FIELDS) {
      cfg.value[field] = defaultShortcuts[field]
    }
  }
  void saveConfig()
}

async function onToggleWindowMgmtEnabled() {
  if (!cfg.value) return
  cfg.value.windowMgmtEnabled = !cfg.value.windowMgmtEnabled
  const ok = await saveConfig()
  if (!ok || unmounted) return
  if (props.api.getGlobalShortcutsPortalStatus) {
    const nextPortal = await props.api.getGlobalShortcutsPortalStatus().catch(() => null)
    if (!unmounted && nextPortal) {
      portalStatus.value = nextPortal
    }
  }
  if (!cfg.value.windowMgmtEnabled || isWin) return
  try {
    const trusted = await props.api.getAccessibilityStatus()
    if (!unmounted) {
      axTrusted.value = trusted
    }
  } catch (err) {
    reportError(err)
  }
}

function onUpdateWindowCenterSize(widthPct: number, heightPct: number) {
  if (!cfg.value) return
  cfg.value.windowCenterWidthPct = clampCenterPct(widthPct)
  cfg.value.windowCenterHeightPct = clampCenterPct(heightPct)
  void saveConfig()
}

function onApplySizeUpPreset() {
  if (!cfg.value) return
  setRecordingField(null)
  shortcutError.value = ''

  const draft: AppConfig = { ...cfg.value }
  for (const field of WINDOW_SHORTCUT_FIELDS) {
    draft[field] = ''
  }
  for (const field of WINDOW_SHORTCUT_FIELDS) {
    const candidate = SIZEUP_PRESET_SHORTCUTS[field]
    const conflict = validateShortcutCandidate(field, candidate, draft, hostPlatform)
    if (conflict) {
      shortcutError.value = conflict
      return
    }
    draft[field] = candidate
  }

  for (const field of WINDOW_SHORTCUT_FIELDS) {
    cfg.value[field] = draft[field]
  }
  void saveConfig()
}

function onClearAllWindowShortcuts() {
  if (!cfg.value) return
  setRecordingField(null)
  shortcutError.value = ''
  for (const field of WINDOW_SHORTCUT_FIELDS) {
    cfg.value[field] = ''
  }
  void saveConfig()
}

function onRecordKey(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return

  const field = recordingField.value
  if (!field) {
    if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'q') {
      e.preventDefault()
      void onQuitApp()
    }
    return
  }
  if (!cfg.value) return
  shortcutRecorder.handleKeyDown(e)
}

function onRecordKeyUp(e: KeyboardEvent) {
  if (!recordingField.value || !cfg.value) return
  shortcutRecorder.handleKeyUp(e)
}

async function addIgnoredApp(bundleId: string) {
  const bid = bundleId.trim()
  if (!bid || !cfg.value) return
  if (!cfg.value.ignoredAppBundleIDs.includes(bid)) {
    cfg.value.ignoredAppBundleIDs = [...cfg.value.ignoredAppBundleIDs, bid]
    const ok = await saveConfig()
    if (!ok) return
  }
  customBundleInput.value = ''
}

async function removeIgnoredApp(bundleId: string) {
  if (!cfg.value) return
  cfg.value.ignoredAppBundleIDs = cfg.value.ignoredAppBundleIDs.filter((x) => x !== bundleId)
  await saveConfig()
}

async function onRequestAccessibility() {
  try {
    const ok = await props.api.requestAccessibilityPermission()
    if (!unmounted) {
      axTrusted.value = ok
    }
  } catch (err) {
    reportError(err)
  }
}

async function onToggleScreenshotEnabled() {
  const ok = await saveConfig()
  if (!ok || unmounted || !cfg.value?.screenshotEnabled || isWin) return
  await ensureScreenCaptureCheckedOrRequested()
}

async function onToggleColorPickerEnabled() {
  const ok = await saveConfig()
  if (!ok || unmounted || !cfg.value?.colorPickerEnabled || isWin) return
  await ensureScreenCaptureCheckedOrRequested()
}

async function ensureScreenCaptureCheckedOrRequested() {
  try {
    if (props.api.getScreenCaptureStatus) {
      const alreadyOk = await props.api.getScreenCaptureStatus()
      if (unmounted) return
      scTrusted.value = alreadyOk
      if (alreadyOk) return
    }
    if (props.api.requestScreenCapturePermission) {
      const granted = await props.api.requestScreenCapturePermission()
      if (!unmounted) {
        scTrusted.value = granted
      }
    }
  } catch (err) {
    reportError(err)
  }
}

async function onRequestScreenCapture() {
  if (!props.api.requestScreenCapturePermission) return
  try {
    const ok = await props.api.requestScreenCapturePermission()
    if (!unmounted) {
      scTrusted.value = ok
    }
  } catch (err) {
    reportError(err)
  }
}

async function onRestartApp() {
  if (!props.api.restartApp) return
  try {
    await props.api.restartApp()
  } catch (err) {
    reportError(err)
  }
}

async function onResetPermissionAndRestart(service: 'Accessibility' | 'ScreenCapture') {
  if (!props.api.resetPermissionAndRestart) return
  try {
    await props.api.resetPermissionAndRestart(service)
  } catch (err) {
    reportError(err)
  }
}

const hasSavedMissingInputSource = computed(() => {
  const curId = cfg.value?.popupInputSourceId
  if (!curId) return false
  return !inputSources.value.some((s) => s.id === curId)
})

async function onToggleForceInputSource() {
  if (!cfg.value) return
  if (cfg.value.forcePopupInputSource) {
    if (props.api.listInputSources) {
      const latest = await props.api.listInputSources().catch(() => inputSources.value)
      if (!unmounted && Array.isArray(latest)) {
        inputSources.value = latest
      }
    }
    if (!cfg.value.popupInputSourceId && inputSources.value.length > 0) {
      const preferred = inputSources.value.find((s) => s.isAscii) ?? inputSources.value[0]
      cfg.value.popupInputSourceId = preferred.id
    }
  }
  await saveConfig()
}

async function onRunMaintenance() {
  try {
    await props.api.runMaintenanceNow()
    await loadAll()
    showNotice('已完成维护与孤儿文件回收')
  } catch (err) {
    reportError(err)
  }
}

async function onClearUnprotectedHistory() {
  try {
    const removed = await props.api.clearUnprotectedHistory()
    await loadAll()
    showNotice(`已清空 ${removed.toLocaleString()} 条未收藏历史`)
  } catch (err) {
    reportError(err)
  }
}

async function onOpenDataDirectory() {
  try {
    await props.api.openDataDirectory()
  } catch (err) {
    reportError(err)
  }
}

const hasAvailableUpdate = computed(() => {
  const st = updateStatus.value?.state
  return st === 'available' || st === 'downloading' || st === 'verifying' || st === 'installing'
})

const isUpdateActionRunning = computed(() => {
  const st = updateStatus.value?.state
  return (
    updateBusy.value ||
    st === 'checking' ||
    st === 'downloading' ||
    st === 'verifying' ||
    st === 'installing'
  )
})

const updateSubtitleText = computed(() => {
  const st = updateStatus.value
  if (!st || st.state === 'idle') {
    return 'Go + Wails v3 + Vue 3 本地优先剪贴板管理器'
  }
  switch (st.state) {
    case 'checking':
      return '正在连接 GitHub 检查最新版本...'
    case 'up_to_date':
      return '当前已是最新版本'
    case 'available':
      return `发现新版本 v${st.latestVersion}`
    case 'downloading':
      return `正在下载新版本 v${st.latestVersion} (${st.progressPercent ?? 0}%)`
    case 'verifying':
      return '下载完成，正在校验安装包完整性...'
    case 'installing':
      return '校验通过，正在启动安装程序并自动重启...'
    case 'error':
      return st.lastError || '检查或下载更新失败'
  }
})

async function onCheckForUpdates() {
  if (!props.api.checkForUpdates || isUpdateActionRunning.value) return
  updateBusy.value = true
  errorNotice.value = ''
  const seq = ++updateSeq
  try {
    const next = await props.api.checkForUpdates()
    if (!unmounted && seq === updateSeq && next) {
      updateStatus.value = next
      if (next.state === 'up_to_date') {
        showNotice(`当前 v${next.currentVersion} 已是最新版本`)
      }
    }
  } catch (err) {
    if (!unmounted) {
      if (props.api.getUpdateStatus) {
        const latest = await props.api.getUpdateStatus().catch(() => null)
        if (latest && !unmounted) {
          updateStatus.value = latest
        }
      }
      reportError(err)
    }
  } finally {
    if (!unmounted) {
      updateBusy.value = false
    }
  }
}

async function onDownloadAndInstallUpdate() {
  if (!props.api.downloadAndInstallUpdate) return
  updateBusy.value = true
  errorNotice.value = ''
  const seq = ++updateSeq
  try {
    const next = await props.api.downloadAndInstallUpdate()
    if (!unmounted && seq === updateSeq && next) {
      updateStatus.value = next
    }
  } catch (err) {
    reportError(err)
  } finally {
    if (!unmounted) {
      updateBusy.value = false
    }
  }
}

async function onCancelUpdateDownload() {
  if (!props.api.cancelUpdateDownload) return
  const seq = ++updateSeq
  try {
    const next = await props.api.cancelUpdateDownload()
    if (!unmounted && seq === updateSeq && next) {
      updateStatus.value = next
      showNotice('已取消下载更新')
    }
  } catch (err) {
    reportError(err)
  }
}

async function onOpenReleasePage() {
  const url = updateStatus.value?.releaseUrl || 'https://github.com/Sunshow/clipgear/releases'
  if (!props.api.openExternalURL) return
  try {
    await props.api.openExternalURL(url)
  } catch (err) {
    reportError(err)
  }
}

async function onQuitApp() {
  try {
    await props.api.quitApp()
  } catch (err) {
    reportError(err)
  }
}

async function triggerBenchmark(count: number) {
  benchRunning.value = true
  errorNotice.value = ''
  try {
    const report = await props.api.runBenchmark(count)
    clearClipRefreshTimer()
    const seq = ++clipDataSeq
    const latestStats = await props.api.getStorageStats()
    if (!unmounted) {
      benchReport.value = report
      if (seq === clipDataSeq) {
        stats.value = latestStats
      }
    }
  } catch (err) {
    reportError(err)
  } finally {
    if (!unmounted) {
      benchRunning.value = false
    }
  }
}

async function triggerClearBenchmark() {
  benchRunning.value = true
  errorNotice.value = ''
  try {
    const removed = await props.api.clearBenchmarkData()
    clearClipRefreshTimer()
    const seq = ++clipDataSeq
    const latestStats = await props.api.getStorageStats()
    if (!unmounted) {
      showNotice(`已清除 ${removed.toLocaleString()} 条压测记录`)
      benchReport.value = null
      if (seq === clipDataSeq) {
        stats.value = latestStats
      }
    }
  } catch (err) {
    reportError(err)
  } finally {
    if (!unmounted) {
      benchRunning.value = false
    }
  }
}

function onWindowFocus() {
  if (unmounted) return
  windowHiddenByHost = false
  refreshAllSafe()
}

function onVisibilityChange() {
  if (unmounted) return
  if (document.visibilityState === 'hidden') {
    clearClipRefreshTimer()
    return
  }
  windowHiddenByHost = false
  refreshAllSafe()
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onRecordKey)
  window.addEventListener('keyup', onRecordKeyUp)
  window.addEventListener('focus', onWindowFocus)
  document.addEventListener('visibilitychange', onVisibilityChange)
  unsubs.push(
    props.api.onEvent('settings:shown', (payload: any) => {
      if (unmounted) return
      windowHiddenByHost = false
      setRecordingField(null)
      if (isValidSettingsTab(payload?.tab)) {
        selectTab(payload.tab)
      }
      if (typeof payload?.accessibilityTrusted === 'boolean') {
        ++loadSeq
        axTrusted.value = payload.accessibilityTrusted
      }
      refreshAllSafe()
    }),
    props.api.onEvent('settings:hidden', () => {
      if (unmounted) return
      windowHiddenByHost = true
      setRecordingField(null)
      clearClipRefreshTimer()
    }),
    props.api.onEvent('shortcut:fn-key', (payload: any) => {
      if (unmounted || !recordingField.value) return
      shortcutRecorder.handleNativeFnTransition(Boolean(payload?.down))
    }),
    props.api.onEvent('clip:changed', () => {
      if (unmounted || !isViewVisible()) return
      scheduleClipDataRefresh()
    }),
    props.api.onEvent('config:changed', (next: AppConfig) => {
      if (unmounted || !next) return
      ++cfgSeq
      cfg.value = normalizeConfig(next)
    }),
    props.api.onEvent('panel:position-reset', (payload: any) => {
      if (unmounted || !cfg.value) return
      if (payload?.panel === 'popup') {
        cfg.value.popupCustomPos = false
        cfg.value.popupPosX = 0
        cfg.value.popupPosY = 0
      } else if (payload?.panel === 'phrases') {
        cfg.value.phrasesCustomPos = false
        cfg.value.phrasesPosX = 0
        cfg.value.phrasesPosY = 0
      } else if (payload?.panel === 'scratchpad') {
        cfg.value.scratchpadCustomPos = false
        cfg.value.scratchpadPosX = 0
        cfg.value.scratchpadPosY = 0
      }
    }),
    props.api.onEvent('update:status', (next: UpdateStatus) => {
      if (unmounted || !next) return
      ++updateSeq
      updateStatus.value = next
    }),
    props.api.onEvent('shortcut:conflict', (payload: any) => {
      if (unmounted) return
      shortcutError.value = payload?.message || '全局快捷键冲突'
    }),
    props.api.onEvent('shortcuts:portal-changed', (next: GlobalShortcutsPortalStatus) => {
      if (unmounted || !next) return
      portalStatus.value = next
    }),
    props.api.onEvent('app:toast', (payload: any) => {
      if (unmounted) return
      if (payload?.message) {
        errorNotice.value = payload.message
      }
    }),
  )
  void Promise.resolve(props.api.consumePendingSettingsTab())
    .then((pendingTab) => {
      if (!unmounted && !tabExplicitlySet && isValidSettingsTab(pendingTab)) {
        selectTab(pendingTab)
      }
    })
    .catch(() => {})

  try {
    await loadAll()
  } catch (err) {
    reportError(err)
  }
})

onUnmounted(() => {
  setRecordingField(null)
  unmounted = true
  window.removeEventListener('keydown', onRecordKey)
  window.removeEventListener('keyup', onRecordKeyUp)
  window.removeEventListener('focus', onWindowFocus)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  clearClipRefreshTimer()
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div class="w-screen h-screen flex bg-neutral-50 dark:bg-neutral-900 text-neutral-900 dark:text-neutral-100 text-xs select-none">
    <!-- 左侧栏 + 常驻退出按钮 -->
    <aside class="w-40 p-3 flex flex-col justify-between border-r border-black/8 dark:border-white/10 bg-neutral-100/80 dark:bg-neutral-800/60">
      <nav class="space-y-1 overflow-y-auto">
        <button
          v-for="t in [
            { id: 'general', label: '通用' },
            { id: 'appearance', label: '外观' },
            { id: 'phrases', label: '快捷短语' },
            { id: 'winmgmt', label: '窗口管理' },
            { id: 'shortcuts', label: '快捷键' },
            { id: 'sync', label: '云同步' },
            { id: 'storage', label: '存储与清理' },
            { id: 'privacy', label: '隐私与过滤' },
            { id: 'about', label: '关于与更新' },
          ]"
          :key="t.id"
          :data-testid="`settings-tab-${t.id}`"
          type="button"
          class="w-full px-3 py-2 rounded-lg text-left transition-colors flex items-center justify-between"
          :class="
            activeTab === t.id
              ? 'bg-blue-600 text-white font-medium'
              : 'hover:bg-black/5 dark:hover:bg-white/10'
          "
          @click="selectTab(t.id as SettingsTab)"
        >
          <span>{{ t.label }}</span>
          <span
            v-if="t.id === 'about' && hasAvailableUpdate"
            data-testid="sidebar-update-dot"
            class="w-2 h-2 rounded-full shrink-0"
            :class="activeTab === 'about' ? 'bg-white' : 'bg-blue-500'"
          />
        </button>
      </nav>

      <button
        type="button"
        class="w-full px-3 py-1.5 rounded-lg text-left text-red-600 dark:text-red-400 hover:bg-red-500/10"
        @click="onQuitApp"
      >
        退出 ClipGear
      </button>
    </aside>

    <!-- 右侧内容面板 -->
    <main v-if="cfg" class="flex-1 p-5 overflow-y-auto space-y-4">
      <div v-if="actionNotice" class="px-3 py-1.5 rounded-lg bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
        {{ actionNotice }}
      </div>
      <div v-if="errorNotice" class="px-3 py-1.5 rounded-lg bg-red-500/15 text-red-700 dark:text-red-300">
        {{ errorNotice }}
      </div>
      <div
        v-if="shortcutError && activeTab !== 'shortcuts' && activeTab !== 'winmgmt'"
        class="px-3 py-1.5 rounded-lg bg-red-500/15 text-red-700 dark:text-red-300 flex items-center justify-between gap-2"
      >
        <span>{{ shortcutError }}</span>
        <button
          type="button"
          class="shrink-0 underline font-medium"
          @click="selectTab('shortcuts')"
        >
          前往设置
        </button>
      </div>

      <!-- 1. 通用 -->
      <section v-if="activeTab === 'general'" class="space-y-3.5">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="block font-medium mb-1">弹窗唤起位置</label>
            <select
              v-model="cfg.popupPosition"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="tray">{{ isWin ? '系统托盘附近' : '菜单栏下方' }}</option>
              <option value="cursor">跟随鼠标光标</option>
              <option value="center">屏幕居中</option>
            </select>
          </div>
          <div>
            <label class="block font-medium mb-1">外观主题</label>
            <select
              v-model="cfg.theme"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="system">跟随系统</option>
              <option value="light">浅色模式</option>
              <option value="dark">深色模式</option>
            </select>
          </div>
        </div>

        <div
          v-if="hasAnyCustomPanelPos"
          data-testid="custom-panel-pos-card"
          class="px-3 py-2 rounded-xl border border-black/10 dark:border-white/10 bg-black/[0.02] dark:bg-white/[0.03] flex flex-wrap items-center justify-between gap-2"
        >
          <div class="text-[11px] text-neutral-600 dark:text-neutral-300">
            已记住手动拖动位置（优先于默认唤起位置）：
          </div>
          <div class="flex flex-wrap items-center gap-1.5">
            <button
              v-if="cfg.popupCustomPos"
              type="button"
              data-testid="settings-reset-popup-pos"
              class="px-2 py-0.5 rounded-md border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 text-[11px] transition-colors"
              @click="onResetPanelPosition('popup')"
            >
              重置剪贴板 ↺
            </button>
            <button
              v-if="cfg.phrasesCustomPos"
              type="button"
              data-testid="settings-reset-phrases-pos"
              class="px-2 py-0.5 rounded-md border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 text-[11px] transition-colors"
              @click="onResetPanelPosition('phrases')"
            >
              重置快捷短语 ↺
            </button>
            <button
              v-if="cfg.scratchpadCustomPos"
              type="button"
              data-testid="settings-reset-scratchpad-pos"
              class="px-2 py-0.5 rounded-md border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 text-[11px] transition-colors"
              @click="onResetPanelPosition('scratchpad')"
            >
              重置随手记 ↺
            </button>
            <button
              v-if="customPanelPosCount > 1"
              type="button"
              data-testid="settings-reset-all-pos"
              class="px-2 py-0.5 rounded-md bg-blue-600 text-white hover:bg-blue-700 text-[11px] transition-colors"
              @click="onResetPanelPosition('all')"
            >
              全部恢复默认
            </button>
          </div>
        </div>

        <label class="flex items-center gap-2">
          <input v-model="cfg.launchAtLogin" type="checkbox" @change="saveConfig" />
          <span>{{
            isLinux
              ? '登录 Linux 桌面时自动启动'
              : hostPlatform === 'windows'
                ? '登录 Windows 时自动启动'
                : '登录 macOS 时自动启动'
          }}</span>
        </label>

        <label class="flex items-center gap-2">
          <input v-model="cfg.moveToTopOnPaste" type="checkbox" @change="saveConfig" />
          <span>粘贴历史记录后将其移至列表顶部</span>
        </label>

        <div
          data-testid="input-source-settings-card"
          class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5"
        >
          <label class="flex items-start gap-2 cursor-pointer">
            <input
              v-model="cfg.forcePopupInputSource"
              data-testid="toggle-force-input-source"
              type="checkbox"
              class="mt-0.5"
              @change="onToggleForceInputSource"
            />
            <div>
              <div class="font-medium">唤醒主窗口时强制切换至指定输入法</div>
              <div class="text-neutral-500 mt-0.5">
                默认关闭；开启后每次唤起悬浮窗会自动切换至所选输入法（例如固定英文以便快捷键与字母检索）
              </div>
            </div>
          </label>

          <div
            v-if="cfg.forcePopupInputSource"
            class="pt-2 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-3"
          >
            <label class="text-neutral-600 dark:text-neutral-300 shrink-0">目标输入法</label>
            <select
              v-model="cfg.popupInputSourceId"
              data-testid="select-popup-input-source"
              class="min-w-[200px] max-w-[300px] px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="" disabled>请选择输入法...</option>
              <option
                v-for="src in inputSources"
                :key="src.id"
                :value="src.id"
              >
                {{ src.name }}
              </option>
              <option
                v-if="hasSavedMissingInputSource"
                :value="cfg.popupInputSourceId"
              >
                {{ cfg.popupInputSourceId }} (当前未启用)
              </option>
            </select>
          </div>
        </div>

        <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 flex items-center justify-between gap-3">
          <div>
            <div class="font-medium">{{
              isLinux
                ? '自动粘贴（Hyprland / 输入模拟）'
                : hostPlatform === 'windows'
                  ? '自动粘贴（系统输入模拟）'
                  : '自动粘贴（辅助功能权限）'
            }}</div>
            <div class="text-neutral-500 mt-0.5">
              <template v-if="isLinux">
                {{
                  axTrusted
                    ? '已就绪：支持自动切回原窗口粘贴（终端自动发送 Ctrl+Shift+V，常规应用发送 Ctrl+V）'
                    : '未检测到输入模拟后端（Hyprland 原生支持；其他 Wayland 可安装 wtype/ydotool，X11 可安装 xdotool）'
                }}
              </template>
              <template v-else-if="hostPlatform === 'windows'">
                已就绪：支持自动切回原窗口发送 Ctrl+V（管理员提权窗口受系统保护需手动 Ctrl+V）
              </template>
              <template v-else>
                {{ axTrusted ? '已授权：支持自动发送 ⌘V 粘贴' : '未授权：当前仅写回剪贴板，需手动 ⌘V' }}
              </template>
            </div>
            <div v-if="isMac && !axTrusted" class="text-[11px] text-neutral-400 mt-1">
              更换签名升级后已勾选仍不生效？
              <button
                type="button"
                data-testid="reset-ax-permission-btn"
                class="text-blue-600 dark:text-blue-400 hover:underline"
                @click="onResetPermissionAndRestart('Accessibility')"
              >
                重置旧授权记录并重启
              </button>
            </div>
          </div>
          <button
            v-if="isMac && !axTrusted"
            type="button"
            class="px-3 py-1.5 rounded-lg bg-blue-600 text-white shrink-0"
            @click="onRequestAccessibility"
          >
            前往系统设置授权
          </button>
        </div>

        <div
          data-testid="screenshot-settings-card"
          class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5"
        >
          <label class="flex items-start gap-2 cursor-pointer">
            <input
              v-model="cfg.screenshotEnabled"
              data-testid="toggle-screenshot-enabled"
              type="checkbox"
              class="mt-0.5"
              @change="onToggleScreenshotEnabled"
            />
            <div>
              <div class="font-medium">启用应急截图功能</div>
              <div class="text-neutral-500 mt-0.5">
                开启后在主弹窗顶部与托盘右键菜单提供截图入口（支持框选、独立窗体与全屏，默认不占用全局快捷键）
              </div>
            </div>
          </label>

          <div
            v-if="cfg.screenshotEnabled && isMac"
            data-testid="screencapture-permission-row"
            class="pt-2 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-3"
          >
            <div class="min-w-0">
              <div
                class="font-medium"
                :class="scTrusted ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'"
              >
                {{ scTrusted ? '屏幕录制权限已就绪' : '需要屏幕录制权限' }}
              </div>
              <div class="text-[11px] text-neutral-500 mt-0.5">
                <template v-if="scTrusted">
                  已支持全屏、区域框选及无遮挡独立窗体图层捕获
                </template>
                <template v-else>
                  macOS 首次勾选「屏幕录制」授权后，需重启 ClipGear 方可生效。
                  <span class="text-neutral-400">
                    已勾选仍无效？
                    <button
                      type="button"
                      data-testid="reset-sc-permission-btn"
                      class="text-blue-600 dark:text-blue-400 hover:underline"
                      @click="onResetPermissionAndRestart('ScreenCapture')"
                    >
                      重置旧授权记录并重启
                    </button>
                  </span>
                </template>
              </div>
            </div>
            <div v-if="!scTrusted" class="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                data-testid="request-screencapture-btn"
                class="px-2.5 py-1.5 rounded-lg bg-blue-600 text-white"
                @click="onRequestScreenCapture"
              >
                前往授权
              </button>
              <button
                type="button"
                data-testid="restart-for-screencapture-btn"
                class="px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10"
                @click="onRestartApp"
              >
                立即重启
              </button>
            </div>
          </div>
        </div>

        <div
          data-testid="color-picker-settings-card"
          class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5"
        >
          <label class="flex items-start gap-2 cursor-pointer">
            <input
              v-model="cfg.colorPickerEnabled"
              data-testid="toggle-color-picker-enabled"
              type="checkbox"
              class="mt-0.5"
              @change="onToggleColorPickerEnabled"
            />
            <div>
              <div class="font-medium">启用屏幕取色器</div>
              <div class="text-neutral-500 mt-0.5">
                开启后在主弹窗顶部与托盘右键菜单提供像素级放大镜取色入口，点击即可复制颜色并自动存入「颜色」分类
              </div>
            </div>
          </label>

          <div
            v-if="cfg.colorPickerEnabled"
            data-testid="color-picker-format-row"
            class="pt-2 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-3"
          >
            <label class="text-neutral-600 dark:text-neutral-300 shrink-0">默认复制格式</label>
            <select
              v-model="cfg.colorPickerFormat"
              data-testid="select-color-picker-format"
              class="min-w-[200px] max-w-[300px] px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="hex">HEX (#RRGGBB)</option>
              <option value="rgb">RGB (rgb(r, g, b))</option>
              <option value="hsl">HSL (hsl(h, s%, l%))</option>
            </select>
          </div>

          <div
            v-if="cfg.colorPickerEnabled && !cfg.screenshotEnabled && isMac"
            data-testid="colorpicker-permission-row"
            class="pt-2 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-3"
          >
            <div class="min-w-0">
              <div
                class="font-medium"
                :class="scTrusted ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'"
              >
                {{ scTrusted ? '屏幕录制权限已就绪' : '需要屏幕录制权限' }}
              </div>
              <div class="text-[11px] text-neutral-500 mt-0.5">
                <template v-if="scTrusted">
                  已支持读取屏幕像素色值与放大镜实时预览
                </template>
                <template v-else>
                  macOS 首次勾选「屏幕录制」授权后，需重启 ClipGear 方可生效。
                  <span class="text-neutral-400">
                    已勾选仍无效？
                    <button
                      type="button"
                      data-testid="reset-cp-permission-btn"
                      class="text-blue-600 dark:text-blue-400 hover:underline"
                      @click="onResetPermissionAndRestart('ScreenCapture')"
                    >
                      重置旧授权记录并重启
                    </button>
                  </span>
                </template>
              </div>
            </div>
            <div v-if="!scTrusted" class="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                data-testid="request-colorpicker-screencapture-btn"
                class="px-2.5 py-1.5 rounded-lg bg-blue-600 text-white"
                @click="onRequestScreenCapture"
              >
                前往授权
              </button>
              <button
                type="button"
                data-testid="restart-for-colorpicker-btn"
                class="px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10"
                @click="onRestartApp"
              >
                立即重启
              </button>
            </div>
          </div>
        </div>

        <div
          data-testid="keep-awake-settings-card"
          class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5"
        >
          <label class="flex items-start gap-2 cursor-pointer">
            <input
              v-model="cfg.keepAwakeEnabled"
              data-testid="toggle-keep-awake-enabled"
              type="checkbox"
              class="mt-0.5"
              @change="saveConfig"
            />
            <div>
              <div class="font-medium">启用阻止休眠快捷功能</div>
              <div class="text-neutral-500 mt-0.5">
                开启后在主弹窗顶部（截图按钮旁）与托盘右键菜单提供一键防休眠开关（重启应用默认恢复关闭，无需额外系统权限）
              </div>
            </div>
          </label>

          <div
            v-if="cfg.keepAwakeEnabled"
            data-testid="keep-awake-mode-row"
            class="pt-2 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-3"
          >
            <label class="text-neutral-600 dark:text-neutral-300 shrink-0">开启时阻止范围</label>
            <select
              v-model="cfg.keepAwakeMode"
              data-testid="select-keep-awake-mode"
              class="min-w-[200px] max-w-[300px] px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="display">同时阻止屏幕关闭与系统休眠（防锁屏）</option>
              <option value="system">仅阻止系统休眠（允许屏幕正常变暗/锁屏）</option>
            </select>
          </div>
        </div>
      </section>

      <!-- 1a. 外观 -->
      <section
        v-if="activeTab === 'appearance'"
        data-testid="appearance-settings-panel"
        class="space-y-3.5"
      >
        <div class="flex items-center justify-between gap-3">
          <div>
            <div class="font-medium">面板外观与排版</div>
            <div class="text-[11px] text-neutral-500">
              每个功能悬浮窗可独立调节背景不透明度（默认 100% 完全不透明）与字体缩放，文字与图片始终保持清晰锐利
            </div>
          </div>
          <button
            type="button"
            data-testid="appearance-reset-defaults"
            :disabled="!hasCustomAppearanceChanges"
            class="px-2.5 py-1 rounded-lg border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-45 disabled:pointer-events-none shrink-0 transition-opacity"
            @click="resetDefaultAppearance"
          >
            恢复默认
          </button>
        </div>

        <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 bg-white/70 dark:bg-neutral-800/50 flex items-center justify-between gap-3">
          <div>
            <div class="font-medium">外观主题</div>
            <div class="text-[11px] text-neutral-500">切换全局浅色、深色或跟随系统配色模式</div>
          </div>
          <select
            v-model="cfg.theme"
            data-testid="appearance-theme-select"
            class="min-w-[140px] px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
            @change="saveConfig"
          >
            <option value="system">跟随系统</option>
            <option value="light">浅色模式</option>
            <option value="dark">深色模式</option>
          </select>
        </div>

        <div
          v-for="panel in APPEARANCE_PANELS"
          :key="panel.key"
          :data-testid="`appearance-card-${panel.key}`"
          class="p-3.5 rounded-xl border border-black/10 dark:border-white/10 bg-white/70 dark:bg-neutral-800/50 space-y-3"
        >
          <div>
            <div class="font-medium">{{ panel.title }}</div>
            <div class="text-[11px] text-neutral-500">{{ panel.desc }}</div>
          </div>

          <div class="space-y-1">
            <div class="flex items-center justify-between text-[11px]">
              <label class="text-neutral-600 dark:text-neutral-300">背景不透明度</label>
              <span
                :data-testid="`appearance-opacity-val-${panel.key}`"
                class="font-mono font-medium text-neutral-700 dark:text-neutral-200"
              >
                {{ cfg[panel.opacityField] }}%{{ cfg[panel.opacityField] === 100 ? '（不透明）' : '' }}
              </span>
            </div>
            <input
              v-model.number="cfg[panel.opacityField]"
              :data-testid="`appearance-opacity-${panel.key}`"
              type="range"
              :min="MIN_PANEL_OPACITY"
              :max="MAX_PANEL_OPACITY"
              step="1"
              class="w-full accent-blue-600 cursor-pointer"
              @change="saveConfig"
            />
          </div>

          <div class="space-y-1">
            <div class="flex items-center justify-between text-[11px]">
              <label class="text-neutral-600 dark:text-neutral-300">字体缩放</label>
              <span
                :data-testid="`appearance-fontscale-val-${panel.key}`"
                class="font-mono font-medium text-neutral-700 dark:text-neutral-200"
              >
                {{ cfg[panel.fontScaleField] }}%
              </span>
            </div>
            <input
              v-model.number="cfg[panel.fontScaleField]"
              :data-testid="`appearance-fontscale-${panel.key}`"
              type="range"
              :min="MIN_PANEL_FONT_SCALE"
              :max="MAX_PANEL_FONT_SCALE"
              step="5"
              class="w-full accent-blue-600 cursor-pointer"
              @change="saveConfig"
            />
          </div>
        </div>
      </section>

      <!-- 1b. 快捷短语 -->
      <PhrasesSettingsPanel
        v-if="activeTab === 'phrases'"
        :api="props.api"
        @notice="showNotice"
        @error="reportError"
      />

      <!-- 1c. 窗口管理 -->
      <WindowMgmtSettingsPanel
        v-if="activeTab === 'winmgmt'"
        :cfg="cfg"
        :is-win="isWin"
        :platform="hostPlatform"
        :ax-trusted="axTrusted"
        :recording-field="recordingField"
        :recording-hint="recordingPendingHint"
        :shortcut-error="shortcutError"
        :portal-status="portalStatus"
        @toggle-enabled="onToggleWindowMgmtEnabled"
        @update-center-size="onUpdateWindowCenterSize"
        @toggle-record="toggleRecordShortcut"
        @select-shortcut="applyShortcutValue"
        @clear-shortcut="clearShortcut"
        @apply-sizeup-preset="onApplySizeUpPreset"
        @clear-all-shortcuts="onClearAllWindowShortcuts"
        @request-ax="onRequestAccessibility"
        @reset-ax="onResetPermissionAndRestart('Accessibility')"
        @configure-portal="onConfigurePortalShortcuts"
        @copy-snippet="copyTextSnippet"
      />

      <!-- 2. 快捷键 -->
      <section v-if="activeTab === 'shortcuts'" data-testid="shortcuts-settings-panel" class="space-y-3">
        <!-- Linux Wayland XDG GlobalShortcuts Portal 模式（参考微信 Linux 4.x） -->
        <template v-if="isPortalShortcutsManaged">
          <div class="flex items-center justify-between gap-3">
            <div>
              <div class="font-medium">全局快捷键（XDG GlobalShortcuts Portal）</div>
              <div class="text-[11px] text-neutral-500">
                <template v-if="portalStatus?.canConfigureShortcuts">
                  通过 xdg-desktop-portal GlobalShortcuts 注册，点击右侧按钮可在系统设置中修改绑定
                </template>
                <template v-else>
                  通过 xdg-desktop-portal GlobalShortcuts 接口注册（当前桌面未提供 ConfigureShortcuts 对话框，请在系统设置中设置；点击 ID 可直接复制）
                </template>
              </div>
            </div>
            <button
              v-if="portalStatus?.canConfigureShortcuts"
              type="button"
              data-testid="btn-configure-portal-shortcuts"
              class="px-2.5 py-1 rounded-lg bg-blue-600 text-white hover:bg-blue-500 shrink-0 transition-colors"
              @click="onConfigurePortalShortcuts"
            >
              前往系统设置配置
            </button>
          </div>

          <div
            data-testid="portal-global-shortcuts-list"
            class="rounded-xl border border-black/10 dark:border-white/10 divide-y divide-black/8 dark:divide-white/10 bg-white/70 dark:bg-neutral-800/50"
          >
            <div
              v-for="item in GLOBAL_CUSTOMIZABLE_SHORTCUTS"
              :key="item.field"
              class="px-3.5 py-2.5 flex items-center justify-between gap-3"
            >
              <div class="min-w-0">
                <div class="font-medium flex items-center gap-1.5">
                  <span>{{ item.label }}</span>
                  <span
                    v-if="isOptionalShortcutDisabled(item.field)"
                    class="px-1.5 py-0.2 rounded bg-amber-500/12 text-amber-700 dark:text-amber-400 text-[10px] font-normal"
                  >
                    未在「通用」启用
                  </span>
                </div>
                <div class="text-[11px] text-neutral-500 truncate">{{ item.desc }}</div>
                <button
                  type="button"
                  :data-testid="`portal-id-${portalIdForField(item.field)}`"
                  title="点击复制 Portal 全局快捷键 ID"
                  class="mt-1 inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-black/[0.04] dark:bg-white/[0.06] hover:bg-blue-500/15 hover:text-blue-600 dark:hover:text-blue-400 font-mono text-[10px] text-neutral-600 dark:text-neutral-300 transition-colors"
                  @click="copyTextSnippet(fullPortalIdForField(item.field), '已复制快捷键 ID')"
                >
                  <span>{{ fullPortalIdForField(item.field) }}</span>
                </button>
              </div>

              <div class="flex items-center gap-1.5 shrink-0">
                <span
                  v-if="portalTriggerForField(item.field)"
                  :data-testid="`portal-trigger-${item.field}`"
                  class="px-2.5 py-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-mono"
                >
                  {{ portalTriggerForField(item.field) }}
                </span>
                <button
                  v-else-if="portalStatus?.canConfigureShortcuts"
                  type="button"
                  :data-testid="`portal-trigger-${item.field}`"
                  class="px-2.5 py-1 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 hover:border-blue-500 text-neutral-500 dark:text-neutral-300 transition-colors"
                  @click="onConfigurePortalShortcuts"
                >
                  请在系统设置中设置
                </button>
                <span
                  v-else
                  :data-testid="`portal-trigger-${item.field}`"
                  class="px-2.5 py-1 rounded-lg border border-black/10 dark:border-white/12 bg-black/[0.03] dark:bg-white/[0.04] text-neutral-500 dark:text-neutral-400"
                >
                  请在系统设置中设置
                </span>
              </div>
            </div>
          </div>

          <!-- Hyprland global 绑定示例 -->
          <div
            v-if="portalStatus?.isHyprland || !portalStatus?.canConfigureShortcuts"
            data-testid="hyprland-portal-guide"
            class="p-3 rounded-xl border border-blue-500/20 bg-blue-500/[0.05] dark:bg-blue-500/[0.08] space-y-2"
          >
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <div class="text-[11px] font-medium text-blue-800 dark:text-blue-300">
                Hyprland 全局快捷键绑定示例（修改后执行 <code class="font-mono">hyprctl reload</code> 即刻生效）
              </div>
              <div class="flex items-center gap-1.5">
                <button
                  type="button"
                  data-testid="btn-copy-hypr-lua"
                  class="px-2 py-0.5 rounded-md border border-blue-500/25 bg-white/80 dark:bg-neutral-800 hover:bg-blue-500/15 text-[11px] text-blue-700 dark:text-blue-300 transition-colors"
                  @click="copyTextSnippet(hyprlandLuaBindingSnippet, '已复制 Hyprland Lua 绑定示例')"
                >
                  复制 Lua 示例
                </button>
                <button
                  type="button"
                  data-testid="btn-copy-hypr-conf"
                  class="px-2 py-0.5 rounded-md border border-blue-500/25 bg-white/80 dark:bg-neutral-800 hover:bg-blue-500/15 text-[11px] text-blue-700 dark:text-blue-300 transition-colors"
                  @click="copyTextSnippet(hyprlandConfBindingSnippet, '已复制 hyprland.conf 绑定示例')"
                >
                  复制 conf 示例
                </button>
              </div>
            </div>
            <pre class="p-2 rounded-lg bg-black/[0.04] dark:bg-black/30 font-mono text-[10px] leading-relaxed text-neutral-700 dark:text-neutral-300 overflow-x-auto select-text">{{ hyprlandLuaBindingSnippet }}</pre>
          </div>

          <div class="flex items-center justify-between pt-1">
            <div>
              <div class="font-medium">弹窗内快捷键（应用内生效）</div>
              <div class="text-[11px] text-neutral-500">在已唤起的剪贴板或短语悬浮窗内直接生效，点击右侧按钮按下组合键录制</div>
            </div>
            <button
              type="button"
              data-testid="shortcuts-reset-defaults"
              :disabled="!hasCustomShortcutChanges"
              class="px-2.5 py-1 rounded-lg border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-45 disabled:pointer-events-none transition-opacity"
              @click="resetDefaultShortcuts"
            >
              恢复默认
            </button>
          </div>

          <p
            v-if="shortcutError"
            data-testid="shortcut-error"
            class="px-3 py-1.5 rounded-lg bg-red-500/15 text-red-700 dark:text-red-300"
          >
            {{ shortcutError }}
          </p>

          <div class="rounded-xl border border-black/10 dark:border-white/10 divide-y divide-black/8 dark:divide-white/10 bg-white/70 dark:bg-neutral-800/50">
            <div
              v-for="item in POPUP_CUSTOMIZABLE_SHORTCUTS"
              :key="item.field"
              class="px-3.5 py-2.5 flex items-center justify-between gap-3"
            >
              <div class="min-w-0">
                <div class="font-medium">{{ item.label }}</div>
                <div class="text-[11px] text-neutral-500 truncate">{{ item.desc }}</div>
              </div>

              <ShortcutRecorderControl
                :field="item.field"
                :value="cfg[item.field] || ''"
                :platform="hostPlatform"
                :is-recording="recordingField === item.field"
                :recording-hint="recordingField === item.field ? recordingPendingHint : ''"
                @toggle-record="toggleRecordShortcut"
                @select-shortcut="applyShortcutValue"
                @clear-shortcut="clearShortcut"
              />
            </div>
          </div>
        </template>

        <!-- macOS / Windows / X11 应用内直绑模式 -->
        <template v-else>
          <div class="flex items-center justify-between gap-3">
            <div>
              <div class="font-medium">自定义快捷键</div>
              <div class="text-[11px] text-neutral-500">
                {{
                  isMac
                    ? '点击按钮可录制组合键（自动区分左右修饰键）、双击修饰键或单/双击 Fn，也可点 ▾ 选择特殊键预设'
                    : hostPlatform === 'windows'
                      ? '点击按钮可录制组合键（自动区分左右修饰键）或双击修饰键，也可点 ▾ 选择特殊键预设'
                      : '点击右侧按钮后按下组合键即可录制，按 Esc 取消'
                }}
              </div>
            </div>
            <button
              type="button"
              data-testid="shortcuts-reset-defaults"
              :disabled="!hasCustomShortcutChanges"
              class="px-2.5 py-1 rounded-lg border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-45 disabled:pointer-events-none shrink-0 transition-opacity"
              @click="resetDefaultShortcuts"
            >
              恢复默认
            </button>
          </div>

          <p
            v-if="shortcutError"
            data-testid="shortcut-error"
            class="px-3 py-1.5 rounded-lg bg-red-500/15 text-red-700 dark:text-red-300"
          >
            {{ shortcutError }}
          </p>

          <div
            v-if="hasCoreSidedComboWithoutAx"
            data-testid="shortcuts-sided-ax-warning"
            class="p-3 rounded-xl border border-amber-500/30 bg-amber-500/10 flex items-center justify-between gap-3"
          >
            <div class="min-w-0">
              <div class="font-medium text-amber-700 dark:text-amber-300">
                左右区分组合键需要辅助功能权限
              </div>
              <div class="text-[11px] text-neutral-600 dark:text-neutral-300 mt-0.5">
                macOS 拦截区分左/右修饰键的组合热键（如 右⌥V）需开启「辅助功能」权限；双击修饰键与 Fn 无需此权限即可生效。
              </div>
            </div>
            <button
              type="button"
              data-testid="shortcuts-request-ax-btn"
              class="px-2.5 py-1.5 rounded-lg bg-blue-600 text-white shrink-0"
              @click="onRequestAccessibility"
            >
              前往授权
            </button>
          </div>

          <div
            v-if="hasCoreFnShortcut"
            data-testid="shortcuts-fn-system-tip"
            class="px-3 py-2 rounded-xl border border-blue-500/20 bg-blue-500/[0.05] dark:bg-blue-500/[0.08] text-[11px] text-neutral-600 dark:text-neutral-300"
          >
            已绑定 Fn 键触发：若按 Fn 同时唤起系统输入法切换、表情面板或听写，可在 macOS「系统设置 → 键盘」中将「按下 🌐 键以」或听写快捷键设为「不执行任何操作」。
          </div>

          <div class="rounded-xl border border-black/10 dark:border-white/10 divide-y divide-black/8 dark:divide-white/10 bg-white/70 dark:bg-neutral-800/50">
            <div
              v-for="item in CUSTOMIZABLE_SHORTCUTS"
              :key="item.field"
              class="px-3.5 py-2.5 flex items-center justify-between gap-3"
            >
              <div class="min-w-0">
                <div class="font-medium">{{ item.label }}</div>
                <div class="text-[11px] text-neutral-500 truncate">{{ item.desc }}</div>
              </div>

              <ShortcutRecorderControl
                :field="item.field"
                :value="cfg[item.field] || ''"
                :platform="hostPlatform"
                :is-recording="recordingField === item.field"
                :recording-hint="recordingField === item.field ? recordingPendingHint : ''"
                @toggle-record="toggleRecordShortcut"
                @select-shortcut="applyShortcutValue"
                @clear-shortcut="clearShortcut"
              />
            </div>
          </div>
        </template>

        <div class="p-3 rounded-xl border border-black/8 dark:border-white/10 bg-black/[0.02] dark:bg-white/[0.03] space-y-1.5">
          <div class="text-[11px] font-medium text-neutral-500">弹窗内置快捷键速查</div>
          <div class="grid grid-cols-2 gap-x-4 gap-y-1 text-[11px] text-neutral-600 dark:text-neutral-400">
            <div
              v-for="hint in BUILTIN_SHORTCUT_HINTS"
              :key="hint.keys"
              class="flex items-center justify-between gap-2"
            >
              <span class="truncate">{{ hint.label }}</span>
              <kbd class="px-1.5 py-0.5 rounded bg-black/6 dark:bg-white/10 font-mono text-[10px] shrink-0">
                {{ hint.keys }}
              </kbd>
            </div>
          </div>
        </div>
      </section>

      <!-- 2. 云同步 -->
      <KeepAlive>
        <SyncSettingsPanel
          v-if="activeTab === 'sync'"
          :api="props.api"
          @config-updated="onChildConfigUpdated"
        />
      </KeepAlive>

      <!-- 3. 存储与清理 -->
      <section v-if="activeTab === 'storage'" class="space-y-3.5">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="block font-medium mb-1">历史保留期限</label>
            <select
              v-model.number="cfg.retentionDays"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option :value="0">永久保留</option>
              <option :value="7">7 天</option>
              <option :value="30">30 天</option>
              <option :value="90">90 天</option>
              <option :value="365">1 年</option>
            </select>
          </div>
          <div>
            <label class="block font-medium mb-1">最大未保护条数上限</label>
            <select
              v-model.number="cfg.maxItems"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option :value="0">不限制</option>
              <option :value="5000">5,000 条</option>
              <option :value="20000">20,000 条</option>
              <option :value="50000">50,000 条</option>
              <option :value="100000">100,000 条</option>
            </select>
          </div>
          <div>
            <label class="block font-medium mb-1">单文件/图片体积上限 (MB)</label>
            <input
              v-model.number="cfg.maxBlobSizeMB"
              type="number"
              min="1"
              max="500"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
              @change="saveConfig"
            />
          </div>
          <div>
            <label class="block font-medium mb-1">纯文本体积上限 (MB)</label>
            <input
              v-model.number="cfg.maxTextSizeMB"
              type="number"
              min="1"
              max="50"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
              @change="saveConfig"
            />
          </div>
        </div>
        <p class="text-[11px] text-neutral-500">注：已置顶（📌）、已收藏（⭐）及已加入任意收藏分组的记录永远不会被自动清理。</p>

        <div v-if="stats" class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-1">
          <div>
            活跃总记录：{{ stats.totalItems.toLocaleString() }} 条（置顶 {{ stats.pinnedItems }} 条<template
              v-if="typeof stats.favoriteItems === 'number'"
            >
              · 收藏 {{ stats.favoriteItems }} 条</template
            >）
          </div>
          <div>
            磁盘占用：数据库 {{ formatMB(stats.dbBytes) }} · 原图/大负载 {{ formatMB(stats.blobsBytes) }} · 缩略图
            {{ formatMB(stats.thumbsBytes) }}
          </div>
        </div>

        <div class="flex gap-2">
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="onRunMaintenance"
          >
            立即执行维护与孤儿文件回收
          </button>
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-red-600 text-white"
            @click="onClearUnprotectedHistory"
          >
            清空未收藏历史
          </button>
        </div>
      </section>

      <!-- 3. 隐私与过滤 -->
      <section v-if="activeTab === 'privacy'" class="space-y-3.5">
        <label class="flex items-center gap-2">
          <input v-model="cfg.ignoreConcealed" type="checkbox" @change="saveConfig" />
          <span>自动忽略密码管理器敏感内容（Concealed / Transient 剪贴板标记）</span>
        </label>

        <div>
          <div class="font-medium mb-1">
            {{
              isLinux
                ? '忽略的应用黑名单（窗口 Class / Desktop ID）'
                : hostPlatform === 'windows'
                  ? '忽略的应用黑名单（进程名 / Bundle ID）'
                  : '忽略的应用黑名单（Bundle ID）'
            }}
          </div>
          <div class="flex gap-2 mb-2">
            <select
              class="flex-1 px-2 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="
                (ev) => {
                  const el = ev.target as HTMLSelectElement
                  const v = el.value
                  el.value = ''
                  if (v) void addIgnoredApp(v)
                }
              "
            >
              <option value="">从最近来源应用中点选添加...</option>
              <option v-for="app in recentApps" :key="app.bundleId" :value="app.bundleId">
                {{ app.name }} ({{ app.bundleId }})
              </option>
            </select>
          </div>
          <form class="flex gap-2 mb-2" @submit.prevent="addIgnoredApp(customBundleInput)">
            <input
              v-model="customBundleInput"
              :placeholder="
                isLinux
                  ? '手动输入窗口 Class，如 1password 或 org.keepassxc.KeePassXC'
                  : hostPlatform === 'windows'
                    ? '手动输入进程名，如 1password.exe 或 notepad.exe'
                    : '手动输入 Bundle ID，如 com.apple.keychainaccess'
              "
              spellcheck="false"
              autocorrect="off"
              autocapitalize="off"
              autocomplete="off"
              class="flex-1 px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 font-mono select-text"
            />
            <button type="submit" class="px-3 py-1.5 rounded-lg bg-blue-600 text-white">添加</button>
          </form>

          <ul class="space-y-1">
            <li
              v-for="bid in cfg.ignoredAppBundleIDs"
              :key="bid"
              class="px-3 py-1.5 rounded-lg bg-black/5 dark:bg-white/5 flex justify-between items-center font-mono"
            >
              <span>{{ bid }}</span>
              <button type="button" class="text-red-500" @click="removeIgnoredApp(bid)">移除</button>
            </li>
          </ul>
        </div>
      </section>

      <!-- 4. 关于与更新 -->
      <section v-if="activeTab === 'about'" class="space-y-3.5">
        <div class="p-3.5 rounded-xl border border-black/10 dark:border-white/10 space-y-3">
          <div class="flex items-center justify-between gap-3">
            <div class="min-w-0">
              <div class="font-semibold text-sm flex items-center gap-2">
                <span>ClipGear v{{ updateStatus?.currentVersion || appVersion }}</span>
                <span
                  v-if="updateStatus?.state === 'up_to_date'"
                  class="px-1.5 py-0.5 text-[10px] rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-normal"
                >
                  最新
                </span>
              </div>
              <div
                class="mt-0.5 truncate"
                :class="
                  updateStatus?.state === 'error'
                    ? 'text-red-600 dark:text-red-400'
                    : hasAvailableUpdate
                      ? 'text-blue-600 dark:text-blue-400 font-medium'
                      : 'text-neutral-500'
                "
              >
                {{ updateSubtitleText }}
              </div>
            </div>
            <div class="flex items-center gap-2 shrink-0">
              <button
                type="button"
                data-testid="btn-check-updates"
                :disabled="isUpdateActionRunning"
                class="px-3 py-1.5 rounded-lg bg-blue-600 text-white hover:bg-blue-700 disabled:opacity-50 transition-colors"
                @click="onCheckForUpdates"
              >
                {{ updateStatus?.state === 'checking' ? '检查中...' : '检查更新' }}
              </button>
              <button
                type="button"
                class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
                @click="onOpenDataDirectory"
              >
                打开本地数据目录
              </button>
            </div>
          </div>

          <label class="flex items-center gap-2 pt-2 border-t border-black/8 dark:border-white/10">
            <input
              v-model="cfg.autoCheckUpdates"
              data-testid="toggle-auto-check-updates"
              type="checkbox"
              @change="saveConfig"
            />
            <span>启动后及后台定期自动检查新版本</span>
          </label>

          <!-- 发现新版本 / 下载进度 / 一键升级面板 -->
          <div
            v-if="
              updateStatus?.latestVersion &&
              (hasAvailableUpdate || updateStatus.state === 'error')
            "
            data-testid="update-available-card"
            class="p-3 rounded-lg bg-blue-500/8 dark:bg-blue-500/12 border border-blue-500/20 space-y-2.5"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="font-medium text-blue-700 dark:text-blue-300">
                新版本 v{{ updateStatus.latestVersion }}
                <span v-if="updateStatus.assetSize" class="text-[11px] font-normal text-neutral-500 ml-1">
                  ({{ formatMB(updateStatus.assetSize) }})
                </span>
              </div>
              <button
                type="button"
                data-testid="btn-open-release-url"
                class="text-[11px] text-blue-600 dark:text-blue-400 hover:underline shrink-0"
                @click="onOpenReleasePage"
              >
                前往发布页下载
              </button>
            </div>

            <div
              v-if="updateStatus.releaseNotes"
              class="p-2 rounded bg-white/70 dark:bg-neutral-900/50 text-[11px] text-neutral-700 dark:text-neutral-300 max-h-28 overflow-y-auto whitespace-pre-wrap select-text"
            >
              {{ updateStatus.releaseNotes }}
            </div>

            <div
              v-if="
                updateStatus.state === 'downloading' ||
                updateStatus.state === 'verifying' ||
                updateStatus.state === 'installing'
              "
              class="space-y-1"
            >
              <div class="w-full h-1.5 rounded-full bg-black/10 dark:bg-white/15 overflow-hidden">
                <div
                  class="h-full bg-blue-600 transition-all duration-150"
                  :style="{ width: `${Math.min(100, Math.max(0, updateStatus.progressPercent ?? 0))}%` }"
                />
              </div>
              <div class="flex justify-between text-[10px] text-neutral-500 font-mono">
                <span>{{ updateStatus.progressPercent ?? 0 }}%</span>
                <span v-if="updateStatus.totalBytes">
                  {{ formatMB(updateStatus.downloadedBytes ?? 0) }} / {{ formatMB(updateStatus.totalBytes) }}
                </span>
              </div>
            </div>

            <div class="flex items-center gap-2">
              <button
                v-if="
                  updateStatus.canAutoInstall &&
                  updateStatus.state !== 'downloading' &&
                  updateStatus.state !== 'verifying' &&
                  updateStatus.state !== 'installing'
                "
                type="button"
                data-testid="btn-install-update"
                :disabled="updateBusy"
                class="px-3 py-1.5 rounded-lg bg-blue-600 text-white hover:bg-blue-700 disabled:opacity-50"
                @click="onDownloadAndInstallUpdate"
              >
                {{ updateStatus.state === 'error' ? '重试下载并更新' : '立即下载并更新重启' }}
              </button>
              <span
                v-else-if="
                  !updateStatus.canAutoInstall &&
                  updateStatus.state !== 'downloading' &&
                  updateStatus.state !== 'verifying' &&
                  updateStatus.state !== 'installing'
                "
                class="text-[11px] text-neutral-500"
              >
                当前运行环境不支持原地覆盖安装，请点击右上角「前往发布页下载」手动升级
              </span>

              <button
                v-if="updateStatus.state === 'downloading'"
                type="button"
                data-testid="btn-cancel-update"
                class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700 hover:bg-neutral-300 dark:hover:bg-neutral-600"
                @click="onCancelUpdateDownload"
              >
                取消下载
              </button>
            </div>
          </div>
        </div>

        <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5">
          <div class="font-medium">内置性能基准压测工具</div>
          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              :disabled="benchRunning"
              class="px-3 py-1.5 rounded-lg bg-blue-600 text-white disabled:opacity-50"
              @click="triggerBenchmark(50000)"
            >
              {{ benchRunning ? '执行中...' : '生成 50,000 条压测数据并测速' }}
            </button>
            <button
              type="button"
              :disabled="benchRunning"
              class="px-3 py-1.5 rounded-lg bg-indigo-600 text-white disabled:opacity-50"
              @click="triggerBenchmark(100000)"
            >
              生成 100,000 条压测数据
            </button>
            <button
              type="button"
              :disabled="benchRunning"
              class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700 disabled:opacity-50"
              @click="triggerClearBenchmark"
            >
              一键清除压测数据 ({{ stats?.benchmarkItems?.toLocaleString() ?? 0 }} 条)
            </button>
          </div>

          <div v-if="benchReport" class="p-2.5 rounded-lg bg-black/5 dark:bg-white/5 font-mono space-y-1">
            <div>已写入样本数: {{ benchReport.generatedCount.toLocaleString() }}</div>
            <div>FTS5 Trigram 搜索 (≥3字) P95: {{ benchReport.trigramSearchP95Ms }} ms (目标 &lt; 80 ms)</div>
            <div>短词流式搜索 (1~2字) P95: {{ benchReport.shortSearchP95Ms }} ms (目标 &lt; 150 ms)</div>
            <div>首屏游标查询 (50条) P95: {{ benchReport.firstPageP95Ms }} ms (目标 &lt; 25 ms)</div>
          </div>
        </div>
      </section>
    </main>
  </div>
</template>
