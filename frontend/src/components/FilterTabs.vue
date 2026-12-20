<script setup lang="ts">
import { nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { BUILTIN_TABS } from '../composables/useClipboardPopup'
import { createTouchLongPress } from '../composables/useTouchGestures'
import type { Collection, FilterTab } from '../types/models'

const props = defineProps<{
  activeFilter: FilterTab
  activeCollectionId: string
  collections: Collection[]
}>()

const emit = defineEmits<{
  (e: 'selectBuiltin', tab: FilterTab): void
  (e: 'selectCollection', id: string): void
  (e: 'createCollection', name: string): void
  (e: 'renameCollection', payload: { id: string; name: string }): void
  (e: 'deleteCollection', id: string): void
}>()

const creating = ref(false)
const newName = ref('')
const menuCol = ref<Collection | null>(null)
const menuPos = ref({ x: 80, y: 72 })
const renamingId = ref('')
const renameDraft = ref('')
const scrollContainerEl = ref<HTMLDivElement | null>(null)
const createInputEl = ref<HTMLInputElement | null>(null)
const renameInputEl = ref<HTMLInputElement | null>(null)

watch(
  () => [props.activeFilter, props.activeCollectionId],
  () => {
    void nextTick(() => {
      const activeEl = scrollContainerEl.value?.querySelector(
        '[data-active-tab="true"]',
      ) as HTMLElement | null
      activeEl?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
    })
  },
)

function startCreate() {
  creating.value = true
  void nextTick(() => {
    createInputEl.value?.focus()
  })
}

function cancelCreate() {
  creating.value = false
  newName.value = ''
}

function submitCreate() {
  if (!creating.value) return
  const trimmed = newName.value.trim()
  creating.value = false
  newName.value = ''
  if (trimmed) {
    emit('createCollection', trimmed)
  }
}

function openColMenuAt(col: Collection, clientX: number, clientY: number) {
  menuPos.value = { x: Math.min(clientX, 290), y: clientY + 6 }
  menuCol.value = menuCol.value?.id === col.id ? null : col
}

function openColMenu(col: Collection, ev: MouseEvent) {
  if (colLongPress.shouldIgnoreContextMenu()) return
  openColMenuAt(col, ev.clientX, ev.clientY)
}

const colLongPress = createTouchLongPress<Collection>({
  excludeSelector: null,
  onLongPress: ({ x, y, payload }) => {
    menuPos.value = { x: Math.min(x, 290), y: y + 6 }
    menuCol.value = payload
  },
})

function closeColMenu() {
  menuCol.value = null
}

function startRename(col: Collection) {
  menuCol.value = null
  renamingId.value = col.id
  renameDraft.value = col.name
  void nextTick(() => {
    renameInputEl.value?.focus()
  })
}

function cancelRename() {
  renamingId.value = ''
  renameDraft.value = ''
}

function submitRename(id: string) {
  if (renamingId.value !== id) return
  const trimmed = renameDraft.value.trim()
  renamingId.value = ''
  renameDraft.value = ''
  if (trimmed) {
    emit('renameCollection', { id, name: trimmed })
  }
}

onMounted(() => window.addEventListener('click', closeColMenu))
onUnmounted(() => {
  colLongPress.cancel()
  window.removeEventListener('click', closeColMenu)
})
</script>

<template>
  <div
    ref="scrollContainerEl"
    class="relative flex items-center gap-1 px-2.5 py-1.5 overflow-x-auto border-b border-black/8 dark:border-white/10 text-xs"
  >
    <button
      v-for="tab in BUILTIN_TABS"
      :key="tab.key"
      type="button"
      :data-testid="`filter-tab-${tab.key}`"
      :title="tab.title || tab.label"
      :data-active-tab="!activeCollectionId && activeFilter === tab.key ? 'true' : undefined"
      class="px-2 py-0.5 rounded-md whitespace-nowrap transition-colors"
      :class="
        !activeCollectionId && activeFilter === tab.key
          ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium'
          : 'text-neutral-600 dark:text-neutral-400 hover:bg-black/5 dark:hover:bg-white/8'
      "
      @mousedown.prevent
      @click="emit('selectBuiltin', tab.key)"
    >
      {{ tab.label }}
    </button>

    <template v-for="col in collections" :key="col.id">
      <form v-if="renamingId === col.id" class="inline-flex" @submit.prevent="submitRename(col.id)">
        <input
          :ref="(el) => { renameInputEl = el as HTMLInputElement | null }"
          v-model="renameDraft"
          autofocus
          spellcheck="false"
          autocorrect="off"
          autocapitalize="off"
          autocomplete="off"
          class="w-20 px-1.5 py-0.5 text-xs rounded border border-blue-500 bg-white dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none"
          @blur="submitRename(col.id)"
          @keydown.esc.stop.prevent="cancelRename"
        />
      </form>
      <button
        v-else
        type="button"
        :data-active-tab="activeCollectionId === col.id ? 'true' : undefined"
        class="px-2 py-0.5 rounded-md whitespace-nowrap transition-colors"
        :class="
          activeCollectionId === col.id
            ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium'
            : 'text-neutral-600 dark:text-neutral-400 hover:bg-black/5 dark:hover:bg-white/8'
        "
        @mousedown.prevent
        @click="emit('selectCollection', col.id)"
        @touchstart="colLongPress.onTouchStart($event, col)"
        @touchmove="colLongPress.onTouchMove"
        @touchend="colLongPress.onTouchEnd"
        @touchcancel="colLongPress.onTouchCancel"
        @contextmenu.prevent.stop="openColMenu(col, $event)"
      >
        {{ col.name }}
      </button>
    </template>

    <div
      v-if="menuCol"
      class="fixed z-50 w-28 py-1 rounded-lg shadow-lg border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-800 text-xs"
      :style="{ left: `${menuPos.x}px`, top: `${menuPos.y}px` }"
      @click.stop
    >
      <button
        type="button"
        class="w-full px-3 py-1 text-left hover:bg-blue-500 hover:text-white"
        @click="startRename(menuCol)"
      >
        重命名分组
      </button>
      <button
        type="button"
        class="w-full px-3 py-1 text-left text-red-600 hover:bg-red-500 hover:text-white"
        @click="emit('deleteCollection', menuCol.id); menuCol = null"
      >
        删除分组
      </button>
    </div>

    <form v-if="creating" class="inline-flex" @submit.prevent="submitCreate">
      <input
        ref="createInputEl"
        v-model="newName"
        autofocus
        placeholder="分组名"
        spellcheck="false"
        autocorrect="off"
        autocapitalize="off"
        autocomplete="off"
        class="w-20 px-1.5 py-0.5 text-xs rounded border border-blue-500 bg-white dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none"
        @blur="submitCreate"
        @keydown.esc.stop.prevent="cancelCreate"
      />
    </form>
    <button
      v-else
      type="button"
      title="新建收藏分组"
      class="px-1.5 py-0.5 rounded-md text-neutral-500 hover:bg-black/5 dark:hover:bg-white/8"
      @mousedown.prevent
      @click="startCreate"
    >
      +
    </button>
  </div>
</template>
