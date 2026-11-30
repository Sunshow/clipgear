<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useTheme } from '../composables/useTheme'
import SyncSettingsPanel from '../components/SyncSettingsPanel.vue'
import type {
  AppConfig,
  BenchmarkReport,
  SourceAppSummary,
  StorageStats,
} from '../types/models'

type SettingsTab = 'general' | 'sync' | 'storage' | 'privacy' | 'about'

function isValidSettingsTab(val: unknown): val is SettingsTab {
  return (
    val === 'general' ||
    val === 'sync' ||
    val === 'storage' ||
    val === 'privacy' ||
    val === 'about'
  )
}

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const appVersion = typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : '0.0.1'

const activeTab = ref<SettingsTab>('general')
const cfg = ref<AppConfig | null>(null)
const stats = ref<StorageStats | null>(null)
const recentApps = ref<SourceAppSummary[]>([])
const axTrusted = ref(true)
const shortcutError = ref('')
const recordingShortcut = ref(false)
const customBundleInput = ref('')
const benchRunning = ref(false)
const benchReport = ref<BenchmarkReport | null>(null)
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
let unmounted = false

const themeMode = computed(() => cfg.value?.theme ?? 'system')
useTheme(themeMode)

function normalizeConfig(raw: AppConfig): AppConfig {
  return {
    ...raw,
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
  recordingShortcut.value = false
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
  const [loadedCfg, trusted, loadedStats, apps] = await Promise.all([
    props.api.getConfig(),
    props.api.getAccessibilityStatus(),
    props.api.getStorageStats(),
    props.api.listRecentSourceApps(),
  ])
  if (unmounted) return
  if (myCfgSeq === cfgSeq) {
    cfg.value = normalizeConfig(loadedCfg)
  }
  if (myLoadSeq === loadSeq) {
    axTrusted.value = trusted
  }
  if (myClipSeq === clipDataSeq) {
    stats.value = loadedStats
    recentApps.value = apps ?? []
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
    if (activeTab.value === 'general') {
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

function extractMainKey(e: KeyboardEvent): string {
  if (e.code.startsWith('Key') && e.code.length === 4) {
    return e.code.slice(3).toUpperCase()
  }
  if (e.code.startsWith('Digit') && e.code.length === 6) {
    return e.code.slice(5)
  }
  if (e.code === 'Space' || e.key === ' ') {
    return 'Space'
  }
  return e.key.length === 1 ? e.key.toUpperCase() : e.key
}

function onRecordKey(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return

  if (!recordingShortcut.value) {
    if (e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'q') {
      e.preventDefault()
      void onQuitApp()
    }
    return
  }
  if (!cfg.value) return
  e.preventDefault()
  if (e.key === 'Escape') {
    recordingShortcut.value = false
    return
  }
  if (['Meta', 'Shift', 'Alt', 'Control', 'CapsLock'].includes(e.key)) return
  const parts: string[] = []
  if (e.ctrlKey) parts.push('Ctrl')
  if (e.altKey) parts.push('Alt')
  if (e.shiftKey) parts.push('Shift')
  if (e.metaKey) parts.push('Super')
  if (parts.length === 0) return
  const mainKey = extractMainKey(e)
  if (!mainKey || mainKey === 'Dead' || mainKey === 'Unidentified') return
  parts.push(mainKey)
  cfg.value.globalShortcut = parts.join('+')
  recordingShortcut.value = false
  void saveConfig()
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
  window.addEventListener('focus', onWindowFocus)
  document.addEventListener('visibilitychange', onVisibilityChange)
  unsubs.push(
    props.api.onEvent('settings:shown', (payload: any) => {
      if (unmounted) return
      windowHiddenByHost = false
      recordingShortcut.value = false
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
      recordingShortcut.value = false
      clearClipRefreshTimer()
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
    props.api.onEvent('shortcut:conflict', (payload: any) => {
      if (unmounted) return
      shortcutError.value = payload?.message || '全局快捷键冲突'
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
  unmounted = true
  window.removeEventListener('keydown', onRecordKey)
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
      <nav class="space-y-1">
        <button
          v-for="t in [
            { id: 'general', label: '通用与快捷键' },
            { id: 'sync', label: '云同步' },
            { id: 'storage', label: '存储与清理' },
            { id: 'privacy', label: '隐私与过滤' },
            { id: 'about', label: '关于与压测' },
          ]"
          :key="t.id"
          type="button"
          class="w-full px-3 py-2 rounded-lg text-left transition-colors"
          :class="
            activeTab === t.id
              ? 'bg-blue-600 text-white font-medium'
              : 'hover:bg-black/5 dark:hover:bg-white/10'
          "
          @click="selectTab(t.id as SettingsTab)"
        >
          {{ t.label }}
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

      <!-- 1. 通用与快捷键 -->
      <section v-if="activeTab === 'general'" class="space-y-3.5">
        <div>
          <label class="block font-medium mb-1">全局唤起快捷键</label>
          <div class="flex items-center gap-2">
            <button
              type="button"
              class="px-3 py-1.5 rounded-lg border font-mono"
              :class="
                recordingShortcut
                  ? 'border-blue-500 bg-blue-500/10 text-blue-600'
                  : 'border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800'
              "
              @click="recordingShortcut = !recordingShortcut"
            >
              {{ recordingShortcut ? '请按下组合键...' : cfg.globalShortcut || '未设置' }}
            </button>
          </div>
          <p v-if="shortcutError" class="mt-1 text-red-600 dark:text-red-400">{{ shortcutError }}</p>
        </div>

        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="block font-medium mb-1">弹窗唤起位置</label>
            <select
              v-model="cfg.popupPosition"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="tray">菜单栏下方</option>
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

        <label class="flex items-center gap-2">
          <input v-model="cfg.launchAtLogin" type="checkbox" @change="saveConfig" />
          <span>登录 macOS 时自动启动</span>
        </label>

        <label class="flex items-center gap-2">
          <input v-model="cfg.moveToTopOnPaste" type="checkbox" @change="saveConfig" />
          <span>粘贴历史记录后将其移至列表顶部</span>
        </label>

        <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 flex items-center justify-between">
          <div>
            <div class="font-medium">自动粘贴（辅助功能权限）</div>
            <div class="text-neutral-500 mt-0.5">
              {{ axTrusted ? '已授权：支持自动发送 ⌘V 粘贴' : '未授权：当前仅写回剪贴板，需手动 ⌘V' }}
            </div>
          </div>
          <button
            v-if="!axTrusted"
            type="button"
            class="px-3 py-1.5 rounded-lg bg-blue-600 text-white"
            @click="onRequestAccessibility"
          >
            前往系统设置授权
          </button>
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
        <p class="text-[11px] text-neutral-500">注：已置顶（📌）及已加入任意收藏分组的记录永远不会被自动清理。</p>

        <div v-if="stats" class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-1">
          <div>活跃总记录：{{ stats.totalItems.toLocaleString() }} 条（置顶 {{ stats.pinnedItems }} 条）</div>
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
          <div class="font-medium mb-1">忽略的应用黑名单（Bundle ID）</div>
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
              placeholder="手动输入 Bundle ID，如 com.apple.keychainaccess"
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

      <!-- 4. 关于与压测 -->
      <section v-if="activeTab === 'about'" class="space-y-3.5">
        <div class="flex items-center justify-between p-3 rounded-xl border border-black/10 dark:border-white/10">
          <div>
            <div class="font-semibold text-sm">ClipGear v{{ appVersion }}</div>
            <div class="text-neutral-500 mt-0.5">Go + Wails v3 + Vue 3 本地优先剪贴板管理器</div>
          </div>
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="onOpenDataDirectory"
          >
            打开本地数据目录
          </button>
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
