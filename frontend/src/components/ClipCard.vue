<script setup lang="ts">
import { computed } from 'vue'
import { isDesktopCtrlPlatform } from '../utils/shortcuts'
import type { ClipItemSummary } from '../types/models'

const props = withDefaults(
  defineProps<{
    item: ClipItemSummary
    index: number
    selected: boolean
    selectionOrder?: number
    showQuickIndex?: boolean
    showLocate?: boolean
    locatedHighlight?: boolean
  }>(),
  {
    selectionOrder: undefined,
    showQuickIndex: undefined,
    showLocate: false,
    locatedHighlight: false,
  },
)

const emit = defineEmits<{
  (e: 'locate'): void
  (e: 'openMenu', pos: { x: number; y: number }): void
}>()

function onMoreClick(ev: MouseEvent) {
  const el = ev.currentTarget as HTMLElement | null
  if (el) {
    const rect = el.getBoundingClientRect()
    if (rect.width > 0 || rect.height > 0) {
      emit('openMenu', { x: Math.round(rect.left), y: Math.round(rect.bottom + 4) })
      return
    }
  }
  emit('openMenu', { x: ev.clientX || 120, y: ev.clientY || 120 })
}

const isWin = isDesktopCtrlPlatform()

const isMultiSelected = computed(() => Boolean(props.selectionOrder && props.selectionOrder > 0))
const displayQuickIndex = computed(() => props.showQuickIndex ?? props.index < 9)

const meta = computed<Record<string, any>>(() => {
  try {
    return JSON.parse(props.item.previewMeta || '{}')
  } catch {
    return {}
  }
})

const customCardStyle = computed(() => {
  if (props.item.primaryType === 'richtext' && meta.value.bgColor) {
    return {
      backgroundColor: meta.value.bgColor,
      color: meta.value.textColor || '#F5F5F7',
    }
  }
  return undefined
})

function formatSize(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

const fileSizeLabel = computed(() => {
  if (props.item.primaryType !== 'file') return ''
  const total = typeof meta.value.totalBytes === 'number' ? meta.value.totalBytes : props.item.byteSize
  if (meta.value.isDir) return ''
  return formatSize(total)
})

const formattedTime = computed(() => {
  const d = new Date(props.item.lastCopiedAt)
  const now = new Date()
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  if (sameDay) {
    return d.toTimeString().slice(0, 5)
  }
  return `${d.getMonth() + 1}/${d.getDate()}`
})
</script>

<template>
  <div
    class="group relative flex items-center gap-2.5 px-3 py-2.5 rounded-xl border transition-all cursor-pointer"
    :class="[
      locatedHighlight
        ? 'border-amber-500 ring-2 ring-amber-400/55'
        : selected && isMultiSelected
          ? 'border-blue-500 ring-2 ring-blue-500/55'
          : selected || isMultiSelected
            ? 'border-blue-500 ring-1 ring-blue-500/40'
            : 'border-black/6 dark:border-white/8 hover:border-black/15 dark:hover:border-white/20',
      !customCardStyle
        ? isMultiSelected
          ? 'cg-panel-card-selected text-neutral-800 dark:text-neutral-100'
          : 'cg-panel-card text-neutral-800 dark:text-neutral-100'
        : '',
    ]"
    :style="customCardStyle"
  >
    <div class="relative w-7 h-7 shrink-0">
      <img
        :src="`/local-assets/icon/${encodeURIComponent(item.sourceAppId || 'default')}`"
        :alt="item.sourceAppName"
        class="w-7 h-7 rounded-md object-contain"
      />
      <span
        v-if="isMultiSelected"
        data-testid="card-selection-order"
        class="absolute -top-1.5 -left-1.5 min-w-4 h-4 px-1 rounded-full bg-blue-600 text-white text-[10px] leading-none font-semibold flex items-center justify-center shadow-xs"
      >
        {{ selectionOrder }}
      </span>
    </div>

    <div class="flex-1 min-w-0" :class="showLocate ? 'pr-20' : 'pr-14'">
      <div v-if="item.primaryType === 'image'" class="flex justify-center py-0.5">
        <img
          v-if="meta.thumbReady && meta.blobHash"
          :src="`/local-assets/thumb/${meta.blobHash}`"
          class="max-h-14 rounded object-contain"
          alt="clipboard image"
        />
        <span v-else class="text-xs opacity-60">图片处理中 ({{ meta.width }}×{{ meta.height }})</span>
      </div>

      <div v-else-if="item.primaryType === 'color'" class="flex items-center gap-2 text-xs font-mono">
        <span
          class="w-4 h-4 rounded-full border border-black/15 shrink-0"
          :style="{ backgroundColor: meta.rgba || meta.hex || meta.raw || item.snippet }"
        />
        <span class="truncate">{{ item.snippet }}</span>
      </div>

      <div v-else-if="item.primaryType === 'file'" class="text-xs flex items-center gap-1 min-w-0">
        <span class="shrink-0">{{ meta.isDir ? '📁' : '📄' }}</span>
        <span class="font-medium truncate">{{ meta.firstName || item.snippet }}</span>
        <span v-if="meta.count > 1" class="shrink-0 opacity-65">等 {{ meta.count }} 个文件</span>
        <span v-if="fileSizeLabel" class="shrink-0 text-[10px] opacity-55">· {{ fileSizeLabel }}</span>
        <span
          v-if="meta.fileSync"
          class="shrink-0 px-1 py-0.2 rounded bg-blue-500/12 text-blue-600 dark:text-blue-400 text-[10px]"
          title="文件内容已纳入端到端加密云同步"
        >
          云端
        </span>
      </div>

      <p v-else class="text-xs leading-relaxed line-clamp-2 break-all whitespace-pre-wrap">
        {{ item.snippet }}
      </p>

      <div
        v-if="item.note"
        data-testid="card-note-snippet"
        class="mt-1 flex items-center gap-1 text-[11px] truncate"
        :class="customCardStyle ? 'opacity-85' : 'text-amber-700 dark:text-amber-400/90'"
        :title="item.note"
      >
        <span class="shrink-0 opacity-80">🏷️</span>
        <span class="truncate">{{ item.note }}</span>
      </div>
    </div>

    <div class="absolute right-2.5 top-2 flex items-center gap-1 text-[10px] opacity-55">
      <span v-if="item.isFavorite" data-testid="card-favorite-badge" title="已收藏">⭐</span>
      <span v-if="item.isPinned" title="已置顶">📌</span>
      <span>{{ formattedTime }}</span>
    </div>

    <div class="absolute right-2 bottom-1.5 flex items-center gap-1">
      <button
        v-if="showLocate"
        type="button"
        data-testid="card-locate-btn"
        title="定位到所在位置（清空搜索条件）"
        class="p-0.5 rounded-md opacity-65 hover:opacity-100 hover:text-blue-600 dark:hover:text-blue-400 hover:bg-black/6 dark:hover:bg-white/12 transition-all"
        @mousedown.stop
        @touchstart.stop
        @click.stop="emit('locate')"
        @dblclick.stop
      >
        <svg
          class="w-3.5 h-3.5"
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          stroke-width="1.5"
          stroke-linecap="round"
        >
          <circle cx="8" cy="8" r="4.5" />
          <circle cx="8" cy="8" r="1.2" fill="currentColor" stroke="none" />
          <path d="M8 1.5v2M8 12.5v2M1.5 8h2M12.5 8h2" />
        </svg>
      </button>
      <button
        type="button"
        data-testid="card-more-btn"
        title="更多操作"
        aria-label="更多操作"
        class="p-0.5 rounded-md opacity-0 group-hover:opacity-65 [@media(hover:none),(pointer:coarse)]:opacity-70 hover:!opacity-100 hover:text-blue-600 dark:hover:text-blue-400 hover:bg-black/6 dark:hover:bg-white/12 transition-all"
        @mousedown.stop
        @touchstart.stop
        @click.stop="onMoreClick"
        @dblclick.stop
      >
        <svg class="w-3.5 h-3.5" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
          <circle cx="3.5" cy="8" r="1.25" />
          <circle cx="8" cy="8" r="1.25" />
          <circle cx="12.5" cy="8" r="1.25" />
        </svg>
      </button>
      <span v-if="displayQuickIndex" class="text-[10px] font-medium opacity-60 pr-0.5">
        {{ isWin ? `Ctrl+${index + 1}` : `⌘${index + 1}` }}
      </span>
    </div>
  </div>
</template>
