<script setup lang="ts">
import { computed } from 'vue'
import {
  formatShortcutDisplay,
  PORTAL_SHORTCUT_IDS,
  SIZEUP_PRESET_SHORTCUTS,
  WINDOW_SHORTCUT_FIELDS,
  type HostPlatform,
  type ShortcutField,
  type WindowShortcutField,
} from '../utils/shortcuts'
import type { AppConfig, GlobalShortcutsPortalStatus } from '../types/models'

const props = defineProps<{
  cfg: AppConfig
  isWin: boolean
  platform?: HostPlatform
  axTrusted: boolean
  recordingField: ShortcutField | null
  shortcutError: string
  portalStatus?: GlobalShortcutsPortalStatus | null
}>()

const effectivePlatform = computed<HostPlatform>(() => {
  if (props.platform) return props.platform
  return props.isWin ? 'windows' : 'darwin'
})

const isPortalManaged = computed(() => Boolean(props.portalStatus?.managedByPortal))
const portalAppId = computed(() => props.portalStatus?.appId || 'com.sunshow.clipgear')

function portalIdForWinField(field: WindowShortcutField): string {
  return PORTAL_SHORTCUT_IDS[field] ?? field
}

function fullPortalIdForWinField(field: WindowShortcutField): string {
  return `${portalAppId.value}:${portalIdForWinField(field)}`
}

function portalTriggerForWinField(field: WindowShortcutField): string {
  const pid = portalIdForWinField(field)
  const found = props.portalStatus?.shortcuts?.find((s) => s.id === pid)
  return (found?.triggerDescription ?? '').trim()
}

const emit = defineEmits<{
  (e: 'toggle-enabled'): void
  (e: 'update-center-size', widthPct: number, heightPct: number): void
  (e: 'toggle-record', field: WindowShortcutField): void
  (e: 'clear-shortcut', field: WindowShortcutField): void
  (e: 'apply-sizeup-preset'): void
  (e: 'clear-all-shortcuts'): void
  (e: 'request-ax'): void
  (e: 'reset-ax'): void
  (e: 'configure-portal'): void
  (e: 'copy-snippet', text: string, noticeMsg: string): void
}>()

interface WindowShortcutGroup {
  id: string
  title: string
  items: Array<{
    field: WindowShortcutField
    label: string
    desc: string
  }>
}

const centerWidth = computed(() => {
  const n = Number(props.cfg.windowCenterWidthPct)
  return Number.isFinite(n) && n >= 20 && n <= 100 ? Math.trunc(n) : 70
})

const centerHeight = computed(() => {
  const n = Number(props.cfg.windowCenterHeightPct)
  return Number.isFinite(n) && n >= 20 && n <= 100 ? Math.trunc(n) : 70
})

const centerAreaPct = computed(() => Math.round((centerWidth.value * centerHeight.value) / 100))

const hasAnyWindowShortcut = computed(() =>
  WINDOW_SHORTCUT_FIELDS.some((field) => Boolean((props.cfg[field] ?? '').trim())),
)

const isMatchingSizeUpPreset = computed(() =>
  WINDOW_SHORTCUT_FIELDS.every(
    (field) => (props.cfg[field] ?? '').trim() === SIZEUP_PRESET_SHORTCUTS[field],
  ),
)

const groups = computed<WindowShortcutGroup[]>(() => [
  {
    id: 'workspace',
    title: '桌面与窗口状态',
    items: [
      {
        field: 'winMinimizeAllShortcut',
        label: '一键最小化所有窗口 / 恢复',
        desc: '最小化当前桌面全部可见窗口，再次按下仅精准恢复本次被收起的窗口',
      },
      {
        field: 'winMaximizeShortcut',
        label: '最大化当前窗口',
        desc: '撑满当前显示器可用工作区（保留菜单栏/程序坞/任务栏，不进入系统全屏空间）',
      },
      {
        field: 'winCenterShortcut',
        label: '居中当前窗口',
        desc: `将当前窗口缩放至 ${centerWidth.value}% × ${centerHeight.value}%（约 ${centerAreaPct.value}% 屏幕面积）并居中`,
      },
    ],
  },
  {
    id: 'monitors',
    title: '跨显示器移动',
    items: [
      {
        field: 'winPrevMonitorShortcut',
        label: '移动到上一个屏幕',
        desc: '按显示器空间排列循环移至上一屏幕，并自动按目标屏幕工作区等比例适配',
      },
      {
        field: 'winNextMonitorShortcut',
        label: '移动到下一个屏幕',
        desc: '按显示器空间排列循环移至下一屏幕，并自动按目标屏幕工作区等比例适配',
      },
    ],
  },
  {
    id: 'halves',
    title: '半屏分屏',
    items: [
      {
        field: 'winLeftHalfShortcut',
        label: '左半边',
        desc: '贴合当前屏幕左侧 50% 宽度 × 100% 可用高度',
      },
      {
        field: 'winRightHalfShortcut',
        label: '右半边',
        desc: '贴合当前屏幕右侧 50% 宽度 × 100% 可用高度',
      },
      {
        field: 'winTopHalfShortcut',
        label: '上半边',
        desc: '贴合当前屏幕上方 100% 宽度 × 50% 可用高度',
      },
      {
        field: 'winBottomHalfShortcut',
        label: '下半边',
        desc: '贴合当前屏幕下方 100% 宽度 × 50% 可用高度',
      },
    ],
  },
  {
    id: 'quarters',
    title: '四角分屏（1/4 屏）',
    items: [
      {
        field: 'winTopLeftShortcut',
        label: '左上角',
        desc: '贴合当前屏幕左上 1/4 象限（50% 宽 × 50% 高）',
      },
      {
        field: 'winTopRightShortcut',
        label: '右上角',
        desc: '贴合当前屏幕右上 1/4 象限（50% 宽 × 50% 高）',
      },
      {
        field: 'winBottomLeftShortcut',
        label: '左下角',
        desc: '贴合当前屏幕左下 1/4 象限（50% 宽 × 50% 高）',
      },
      {
        field: 'winBottomRightShortcut',
        label: '右下角',
        desc: '贴合当前屏幕右下 1/4 象限（50% 宽 × 50% 高）',
      },
    ],
  },
])

function clampPct(raw: unknown, fallback: number): number {
  const n = Math.trunc(Number(raw))
  if (!Number.isFinite(n) || n <= 0) return fallback
  if (n < 20) return 20
  if (n > 100) return 100
  return n
}

function onWidthChange(e: Event) {
  const val = clampPct((e.target as HTMLInputElement).value, centerWidth.value)
  emit('update-center-size', val, centerHeight.value)
}

function onHeightChange(e: Event) {
  const val = clampPct((e.target as HTMLInputElement).value, centerHeight.value)
  emit('update-center-size', centerWidth.value, val)
}

function applyCenterPreset(w: number, h: number) {
  emit('update-center-size', w, h)
}
</script>

<template>
  <section data-testid="winmgmt-settings-panel" class="space-y-3.5">
    <!-- 总开关、权限状态与居中比例卡片 -->
    <div
      data-testid="winmgmt-general-card"
      class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5"
    >
      <label class="flex items-start gap-2 cursor-pointer">
        <input
          :checked="Boolean(cfg.windowMgmtEnabled)"
          data-testid="toggle-window-mgmt-enabled"
          type="checkbox"
          class="mt-0.5"
          @change="emit('toggle-enabled')"
        />
        <div>
          <div class="font-medium">启用窗口管理（SizeUp 快捷分屏）</div>
          <div class="text-neutral-500 mt-0.5">
            开启后激活下方窗口快捷键并在托盘右键菜单提供「窗口管理」入口，支持快速分屏、跨屏流转与一键收起/恢复全部窗口
          </div>
        </div>
      </label>

      <!-- macOS 辅助功能授权状态提示 -->
      <div
        v-if="cfg.windowMgmtEnabled && effectivePlatform === 'darwin'"
        data-testid="winmgmt-ax-permission-row"
        class="pt-2 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-3"
      >
        <div class="min-w-0">
          <div
            class="font-medium"
            :class="
              axTrusted
                ? 'text-emerald-600 dark:text-emerald-400'
                : 'text-amber-600 dark:text-amber-400'
            "
          >
            {{ axTrusted ? '辅助功能权限已就绪' : '需要辅助功能权限' }}
          </div>
          <div class="text-[11px] text-neutral-500 mt-0.5">
            <template v-if="axTrusted">
              已支持跨应用窗口尺寸调整、多显示器流转与程序坞最小化恢复
            </template>
            <template v-else>
              macOS 调整其他应用窗口需授予「辅助功能」权限。
              <span class="text-neutral-400">
                升级后已勾选仍不生效？
                <button
                  type="button"
                  data-testid="winmgmt-reset-ax-btn"
                  class="text-blue-600 dark:text-blue-400 hover:underline"
                  @click="emit('reset-ax')"
                >
                  重置旧授权记录并重启
                </button>
              </span>
            </template>
          </div>
        </div>
        <button
          v-if="!axTrusted"
          type="button"
          data-testid="winmgmt-request-ax-btn"
          class="px-3 py-1.5 rounded-lg bg-blue-600 text-white shrink-0"
          @click="emit('request-ax')"
        >
          前往系统设置授权
        </button>
      </div>

      <!-- 居中窗口尺寸比例 -->
      <div
        data-testid="winmgmt-center-size-row"
        class="pt-2 border-t border-black/8 dark:border-white/10 space-y-2"
      >
        <div class="flex items-center justify-between gap-2 flex-wrap">
          <div>
            <span class="font-medium text-neutral-700 dark:text-neutral-200">居中窗口比例</span>
            <span class="ml-2 text-[11px] text-neutral-500">
              当前 {{ centerWidth }}% × {{ centerHeight }}%（约占屏幕 {{ centerAreaPct }}% 面积）
            </span>
          </div>
          <div class="flex items-center gap-1">
            <button
              type="button"
              data-testid="winmgmt-center-preset-70"
              class="px-2 py-0.5 rounded-md border text-[11px] transition-colors"
              :class="
                centerWidth === 70 && centerHeight === 70
                  ? 'border-blue-500 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium'
                  : 'border-black/12 dark:border-white/15 hover:bg-black/5 dark:hover:bg-white/10'
              "
              @click="applyCenterPreset(70, 70)"
            >
              50% 面积 (70×70)
            </button>
            <button
              type="button"
              data-testid="winmgmt-center-preset-50"
              class="px-2 py-0.5 rounded-md border text-[11px] transition-colors"
              :class="
                centerWidth === 50 && centerHeight === 50
                  ? 'border-blue-500 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium'
                  : 'border-black/12 dark:border-white/15 hover:bg-black/5 dark:hover:bg-white/10'
              "
              @click="applyCenterPreset(50, 50)"
            >
              1/4 屏 (50×50)
            </button>
            <button
              type="button"
              data-testid="winmgmt-center-preset-80"
              class="px-2 py-0.5 rounded-md border text-[11px] transition-colors"
              :class="
                centerWidth === 80 && centerHeight === 80
                  ? 'border-blue-500 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium'
                  : 'border-black/12 dark:border-white/15 hover:bg-black/5 dark:hover:bg-white/10'
              "
              @click="applyCenterPreset(80, 80)"
            >
              80×80
            </button>
          </div>
        </div>

        <div class="grid grid-cols-2 gap-3">
          <label class="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-black/[0.03] dark:bg-white/[0.04]">
            <span class="text-neutral-600 dark:text-neutral-300">宽度百分比 (20~100%)</span>
            <div class="flex items-center gap-1">
              <input
                :value="centerWidth"
                data-testid="winmgmt-center-width-input"
                type="number"
                min="20"
                max="100"
                step="5"
                class="w-16 px-2 py-0.5 rounded border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 text-right font-mono"
                @change="onWidthChange"
              />
              <span class="text-neutral-400">%</span>
            </div>
          </label>
          <label class="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-black/[0.03] dark:bg-white/[0.04]">
            <span class="text-neutral-600 dark:text-neutral-300">高度百分比 (20~100%)</span>
            <div class="flex items-center gap-1">
              <input
                :value="centerHeight"
                data-testid="winmgmt-center-height-input"
                type="number"
                min="20"
                max="100"
                step="5"
                class="w-16 px-2 py-0.5 rounded border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 text-right font-mono"
                @change="onHeightChange"
              />
              <span class="text-neutral-400">%</span>
            </div>
          </label>
        </div>
      </div>
    </div>

    <!-- 快捷键预设与录制面板 -->
    <div class="flex items-center justify-between gap-2">
      <div>
        <div class="font-medium">
          {{ isPortalManaged ? '窗口动作快捷键（XDG GlobalShortcuts Portal）' : '窗口动作快捷键' }}
        </div>
        <div class="text-[11px] text-neutral-500">
          <template v-if="isPortalManaged">
            {{
              portalStatus?.canConfigureShortcuts
                ? '启用窗口管理后自动向系统 Portal 注册动作，可点击右侧按钮在系统设置中绑定'
                : '启用窗口管理后自动注册以下全局动作 ID，请在系统设置或 Hyprland 配置中绑定（点击 ID 可复制）'
            }}
          </template>
          <template v-else>
            点击右侧按钮按下组合键录制（Esc 取消），也可一键载入 SizeUp 经典键位
          </template>
        </div>
      </div>
      <div v-if="isPortalManaged && portalStatus?.canConfigureShortcuts" class="shrink-0">
        <button
          type="button"
          data-testid="winmgmt-configure-portal"
          class="px-2.5 py-1 rounded-lg bg-blue-600 text-white hover:bg-blue-500 transition-colors"
          @click="emit('configure-portal')"
        >
          前往系统设置配置
        </button>
      </div>
      <div v-else-if="!isPortalManaged" class="flex items-center gap-1.5 shrink-0">
        <button
          type="button"
          data-testid="winmgmt-apply-sizeup-preset"
          :disabled="isMatchingSizeUpPreset"
          class="px-2.5 py-1 rounded-lg bg-blue-600 text-white hover:bg-blue-500 disabled:opacity-45 disabled:pointer-events-none transition-opacity"
          @click="emit('apply-sizeup-preset')"
        >
          一键套用 SizeUp 经典预设
        </button>
        <button
          type="button"
          data-testid="winmgmt-clear-all-shortcuts"
          :disabled="!hasAnyWindowShortcut"
          class="px-2.5 py-1 rounded-lg border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 hover:bg-black/5 dark:hover:bg-white/10 disabled:opacity-45 disabled:pointer-events-none transition-opacity"
          @click="emit('clear-all-shortcuts')"
        >
          清空全部
        </button>
      </div>
    </div>

    <p
      v-if="shortcutError"
      data-testid="winmgmt-shortcut-error"
      class="px-3 py-1.5 rounded-lg bg-red-500/15 text-red-700 dark:text-red-300"
    >
      {{ shortcutError }}
    </p>

    <div
      v-for="group in groups"
      :key="group.id"
      class="rounded-xl border border-black/10 dark:border-white/10 overflow-hidden bg-white/70 dark:bg-neutral-800/50"
    >
      <div class="px-3.5 py-1.5 text-[11px] font-medium text-neutral-500 bg-black/[0.025] dark:bg-white/[0.03] border-b border-black/8 dark:border-white/10">
        {{ group.title }}
      </div>
      <div class="divide-y divide-black/8 dark:divide-white/10">
        <div
          v-for="item in group.items"
          :key="item.field"
          class="px-3.5 py-2.5 flex items-center justify-between gap-3"
        >
          <div class="min-w-0">
            <div class="font-medium">{{ item.label }}</div>
            <div class="text-[11px] text-neutral-500 truncate">{{ item.desc }}</div>
            <button
              v-if="isPortalManaged"
              type="button"
              :data-testid="`portal-id-${portalIdForWinField(item.field)}`"
              title="点击复制 Portal 快捷键 ID"
              class="mt-1 inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-black/[0.04] dark:bg-white/[0.06] hover:bg-blue-500/15 hover:text-blue-600 dark:hover:text-blue-400 font-mono text-[10px] text-neutral-600 dark:text-neutral-300 transition-colors"
              @click="emit('copy-snippet', fullPortalIdForWinField(item.field), '已复制快捷键 ID')"
            >
              <span>{{ fullPortalIdForWinField(item.field) }}</span>
            </button>
          </div>

          <div v-if="isPortalManaged" class="flex items-center gap-1.5 shrink-0">
            <span
              v-if="!cfg.windowMgmtEnabled"
              :data-testid="`portal-trigger-${item.field}`"
              class="px-2.5 py-1 rounded-lg border border-black/8 dark:border-white/10 text-neutral-400 text-[11px]"
            >
              需先启用窗口管理
            </span>
            <span
              v-else-if="portalTriggerForWinField(item.field)"
              :data-testid="`portal-trigger-${item.field}`"
              class="px-2.5 py-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-mono"
            >
              {{ portalTriggerForWinField(item.field) }}
            </span>
            <button
              v-else-if="portalStatus?.canConfigureShortcuts"
              type="button"
              :data-testid="`portal-trigger-${item.field}`"
              class="px-2.5 py-1 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 hover:border-blue-500 text-neutral-500 dark:text-neutral-300 transition-colors"
              @click="emit('configure-portal')"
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

          <div v-else class="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              :data-testid="`shortcut-record-${item.field}`"
              :title="cfg[item.field] || '未设置'"
              class="min-w-[84px] px-2.5 py-1 rounded-lg border font-mono text-center transition-colors"
              :class="
                recordingField === item.field
                  ? 'border-blue-500 bg-blue-500/10 text-blue-600 dark:text-blue-400'
                  : 'border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 hover:border-black/30 dark:hover:border-white/30'
              "
              @click="emit('toggle-record', item.field)"
            >
              {{
                recordingField === item.field
                  ? '请按下组合键...'
                  : formatShortcutDisplay(cfg[item.field], effectivePlatform) || '未设置'
              }}
            </button>
            <button
              v-if="cfg[item.field] && recordingField !== item.field"
              type="button"
              :data-testid="`shortcut-clear-${item.field}`"
              title="清除快捷键"
              class="px-1.5 py-1 rounded-md text-neutral-400 hover:text-red-500 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
              @click="emit('clear-shortcut', item.field)"
            >
              ✕
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
