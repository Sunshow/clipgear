<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import {
  measureElement as defaultMeasureElement,
  observeElementRect as defaultObserveElementRect,
  useVirtualizer,
} from '@tanstack/vue-virtual'
import ClipCard from './ClipCard.vue'
import { createTouchDoubleTap, createTouchLongPress } from '../composables/useTouchGestures'
import type { ClipItemSummary } from '../types/models'

const DEFAULT_RECT = { width: 420, height: 640 }

const props = defineProps<{
  items: ClipItemSummary[]
  selectedIndex: number
  selectedOrderMap?: Map<string, number>
  showLocate?: boolean
  locatedItemId?: string
  locateSeq?: number
  scrollToTopSeq?: number
  preserveAnchorOnPrepend?: boolean
  hasPrev?: boolean
  fontScale?: number
}>()

const emit = defineEmits<{
  (e: 'select', index: number): void
  (e: 'cardClick', payload: { index: number; event: MouseEvent }): void
  (e: 'paste', index: number): void
  (e: 'locate', item: ClipItemSummary): void
  (e: 'contextMenu', payload: { item: ClipItemSummary; x: number; y: number }): void
  (e: 'scrollState', scrolledFromTop: boolean): void
  (e: 'reachTop'): void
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

let suppressAutoScrollOnce = false
let programmaticTopReset = false

function scrollToTopImmediate() {
  programmaticTopReset = true
  if (parentRef.value) {
    parentRef.value.scrollTop = 0
  }
  rowVirtualizer.value.scrollToOffset(0)
  emit('scrollState', false)
  void nextTick(() => {
    if (!isUnmounted && parentRef.value) {
      parentRef.value.scrollTop = 0
    }
    programmaticTopReset = false
  })
}

watch(
  () => props.scrollToTopSeq,
  (seq) => {
    if (!seq) return
    scrollToTopImmediate()
  },
)

watch(
  () => props.items,
  (newItems, oldItems) => {
    if (!props.preserveAnchorOnPrepend) {
      if (parentRef.value && parentRef.value.scrollTop !== 0 && props.selectedIndex === 0 && !props.hasPrev) {
        scrollToTopImmediate()
      }
      return
    }
    const prevFirstId = oldItems?.[0]?.id
    if (!prevFirstId || !newItems.length || newItems[0]?.id === prevFirstId) {
      return
    }
    const shiftedBy = newItems.findIndex((i) => i.id === prevFirstId)
    if (shiftedBy > 0) {
      suppressAutoScrollOnce = true
      const prevTotal = rowVirtualizer.value.getTotalSize()
      void nextTick(() => {
        suppressAutoScrollOnce = false
        if (isUnmounted || !parentRef.value) return
        const nextTotal = rowVirtualizer.value.getTotalSize()
        const delta = nextTotal > prevTotal ? nextTotal - prevTotal : shiftedBy * 74
        parentRef.value.scrollTop += delta
      })
    }
  },
  { flush: 'pre' },
)

watch(
  () => props.selectedIndex,
  (idx) => {
    if (suppressAutoScrollOnce) {
      return
    }
    if (idx >= 0 && idx < props.items.length) {
      rowVirtualizer.value.scrollToIndex(idx, { align: 'auto' })
    }
  },
)

watch(
  () => props.fontScale,
  () => {
    void nextTick(() => {
      if (!isUnmounted) {
        rowVirtualizer.value.measure()
      }
    })
  },
)

watch(
  () => props.locateSeq,
  (seq) => {
    if (!seq) return
    void nextTick(() => {
      if (isUnmounted) return
      const idx = props.selectedIndex
      if (idx >= 0 && idx < props.items.length) {
        rowVirtualizer.value.scrollToIndex(idx, { align: 'center' })
      }
    })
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
  cardLongPress.cancel()
  cardDoubleTap.reset()
})

let longPressConsumedCurrentTouch = false

const cardLongPress = createTouchLongPress<ClipItemSummary>({
  onLongPress: ({ x, y, payload }) => {
    longPressConsumedCurrentTouch = true
    cardDoubleTap.reset()
    emit('contextMenu', { item: payload, x, y })
  },
})

const cardDoubleTap = createTouchDoubleTap<string>({
  onDoubleTap: ({ key }) => {
    const idx = props.items.findIndex((i) => i.id === key)
    if (idx !== -1) {
      emit('select', idx)
      emit('paste', idx)
    }
  },
})

function onCardTouchStart(e: TouchEvent, item: ClipItemSummary) {
  longPressConsumedCurrentTouch = false
  cardLongPress.onTouchStart(e, item)
  cardDoubleTap.onTouchStart(e, item.id)
}

function onCardTouchMove(e: TouchEvent) {
  cardLongPress.onTouchMove(e)
  cardDoubleTap.onTouchMove(e)
}

function onCardTouchEnd(e: TouchEvent) {
  cardLongPress.onTouchEnd(e)
  cardDoubleTap.onTouchEnd(e, longPressConsumedCurrentTouch)
  longPressConsumedCurrentTouch = false
}

function onCardTouchCancel() {
  longPressConsumedCurrentTouch = false
  cardLongPress.onTouchCancel()
  cardDoubleTap.onTouchCancel()
}

function onCardDblClick(index: number, ev: MouseEvent) {
  if (cardDoubleTap.shouldIgnoreNativeDblClick()) return
  if (!(ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey)) {
    emit('paste', index)
  }
}

function onCardContextMenu(item: ClipItemSummary, ev: MouseEvent) {
  ev.preventDefault()
  if (cardLongPress.shouldIgnoreContextMenu()) return
  emit('contextMenu', { item, x: ev.clientX, y: ev.clientY })
}

function onScroll(ev: Event) {
  cardLongPress.cancel()
  cardDoubleTap.reset()
  const el = ev.target as HTMLElement
  if (!programmaticTopReset) {
    emit('scrollState', el.scrollTop > 24)
  }
  if (el.scrollTop < 180) {
    emit('reachTop')
  }
  if (el.scrollHeight - el.scrollTop - el.clientHeight < 180) {
    emit('reachBottom')
  }
}
</script>

<template>
  <div ref="parentRef" class="flex-1 overflow-y-auto px-2.5 py-2 select-none" @scroll="onScroll">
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
            :selection-order="selectedOrderMap?.get(items[vRow.index].id)"
            :show-quick-index="!hasPrev && vRow.index < 9"
            :show-locate="Boolean(showLocate)"
            :located-highlight="locatedItemId === items[vRow.index].id"
            @click="
              emit('select', vRow.index);
              emit('cardClick', { index: vRow.index, event: $event })
            "
            @dblclick="onCardDblClick(vRow.index, $event)"
            @touchstart="onCardTouchStart($event, items[vRow.index])"
            @touchmove="onCardTouchMove"
            @touchend="onCardTouchEnd"
            @touchcancel="onCardTouchCancel"
            @locate="emit('locate', items[vRow.index])"
            @open-menu="
              emit('contextMenu', { item: items[vRow.index], x: $event.x, y: $event.y })
            "
            @contextmenu="onCardContextMenu(items[vRow.index], $event)"
          />
        </div>
      </template>
    </div>
  </div>
</template>
