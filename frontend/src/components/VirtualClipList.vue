<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import {
  measureElement as defaultMeasureElement,
  observeElementRect as defaultObserveElementRect,
  useVirtualizer,
} from '@tanstack/vue-virtual'
import ClipCard from './ClipCard.vue'
import type { ClipItemSummary } from '../types/models'

const DEFAULT_RECT = { width: 420, height: 640 }

const props = defineProps<{
  items: ClipItemSummary[]
  selectedIndex: number
}>()

const emit = defineEmits<{
  (e: 'select', index: number): void
  (e: 'paste', index: number): void
  (e: 'contextMenu', payload: { item: ClipItemSummary; x: number; y: number }): void
  (e: 'reachBottom'): void
}>()

const parentRef = ref<HTMLElement | null>(null)

const virtualizerOptions = computed(() => ({
  count: props.items.length,
  getScrollElement: () => parentRef.value,
  getItemKey: (index: number) => props.items[index]?.id ?? index,
  estimateSize: () => 74,
  overscan: 6,
  initialRect: DEFAULT_RECT,
  observeElementRect: (instance: any, cb: (rect: { width: number; height: number }) => void) =>
    defaultObserveElementRect(instance, (rect) => {
      cb(rect.height > 0 ? rect : DEFAULT_RECT)
    }),
  measureElement: (el: Element, entry: ResizeObserverEntry | undefined, instance: any) => {
    const measured = defaultMeasureElement(el, entry, instance)
    return measured > 0 ? measured : 74
  },
}))

const rowVirtualizer = useVirtualizer(virtualizerOptions)

watch(
  () => props.selectedIndex,
  (idx) => {
    if (idx >= 0 && idx < props.items.length) {
      rowVirtualizer.value.scrollToIndex(idx, { align: 'auto' })
    }
  },
)

let pendingUnmountCleanup = false
let isUnmounted = false

function setRowRef(el: unknown) {
  if (el instanceof Element) {
    rowVirtualizer.value.measureElement(el)
    return
  }
  rowVirtualizer.value.measureElement(null)
  if (!pendingUnmountCleanup && !isUnmounted) {
    pendingUnmountCleanup = true
    queueMicrotask(() => {
      pendingUnmountCleanup = false
      if (!isUnmounted) {
        rowVirtualizer.value.measureElement(null)
      }
    })
  }
}

onUnmounted(() => {
  isUnmounted = true
})

function onScroll(ev: Event) {
  const el = ev.target as HTMLElement
  if (el.scrollHeight - el.scrollTop - el.clientHeight < 180) {
    emit('reachBottom')
  }
}
</script>

<template>
  <div ref="parentRef" class="flex-1 overflow-y-auto px-2.5 py-2" @scroll="onScroll">
    <div v-if="items.length === 0" class="flex items-center justify-center h-full text-xs text-neutral-400">
      暂无匹配的剪贴板记录
    </div>
    <div
      v-else
      :style="{ height: `${rowVirtualizer.getTotalSize()}px`, position: 'relative', width: '100%' }"
    >
      <template v-for="vRow in rowVirtualizer.getVirtualItems()" :key="String(vRow.key)">
        <div
          v-if="items[vRow.index]"
          :data-index="vRow.index"
          :ref="setRowRef"
          :style="{
            position: 'absolute',
            top: 0,
            left: 0,
            width: '100%',
            transform: `translateY(${vRow.start}px)`,
            paddingBottom: '8px',
          }"
        >
          <ClipCard
            :item="items[vRow.index]"
            :index="vRow.index"
            :selected="vRow.index === selectedIndex"
            @click="emit('select', vRow.index)"
            @dblclick="emit('paste', vRow.index)"
            @contextmenu.prevent="
              emit('contextMenu', { item: items[vRow.index], x: $event.clientX, y: $event.clientY })
            "
          />
        </div>
      </template>
    </div>
  </div>
</template>
