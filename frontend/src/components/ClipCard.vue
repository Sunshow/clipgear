<script setup lang="ts">
import { computed } from 'vue'
import { isWindowsPlatform } from '../utils/shortcuts'
import type { ClipItemSummary } from '../types/models'

const props = defineProps<{
  item: ClipItemSummary
  index: number
  selected: boolean
}>()

const isWin = isWindowsPlatform()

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
      selected
        ? 'border-blue-500 ring-1 ring-blue-500/40'
        : 'border-black/6 dark:border-white/8 hover:border-black/15 dark:hover:border-white/20',
      !customCardStyle ? 'bg-white/90 dark:bg-neutral-800/90 text-neutral-800 dark:text-neutral-100' : '',
    ]"
    :style="customCardStyle"
  >
    <img
      :src="`/local-assets/icon/${encodeURIComponent(item.sourceAppId || 'default')}`"
      :alt="item.sourceAppName"
      class="w-7 h-7 rounded-md shrink-0 object-contain"
    />

    <div class="flex-1 min-w-0 pr-10">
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
    </div>

    <div class="absolute right-2.5 top-2 flex items-center gap-1 text-[10px] opacity-55">
      <span v-if="item.isPinned">📌</span>
      <span>{{ formattedTime }}</span>
    </div>

    <div v-if="index < 9" class="absolute right-2.5 bottom-2 text-[10px] font-medium opacity-60">
      {{ isWin ? `Ctrl+${index + 1}` : `⌘${index + 1}` }}
    </div>
  </div>
</template>
