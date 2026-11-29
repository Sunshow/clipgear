<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useClipboardPopup } from '../composables/useClipboardPopup'
import { useTheme } from '../composables/useTheme'
import SearchBar from '../components/SearchBar.vue'
import FilterTabs from '../components/FilterTabs.vue'
import VirtualClipList from '../components/VirtualClipList.vue'
import QuickPreviewModal from '../components/QuickPreviewModal.vue'
import type { ClipItemSummary, PasteMode } from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const state = useClipboardPopup(props.api)
const searchBarRef = ref<InstanceType<typeof SearchBar> | null>(null)
const contextMenu = ref<{ item: ClipItemSummary; x: number; y: number } | null>(null)

let toastTimer: ReturnType<typeof setTimeout> | null = null
let unmounted = false

const themeMode = computed(() => state.config.value?.theme ?? 'system')
useTheme(themeMode)

const statusCountLabel = computed(() => {
  if (state.totalCount.value === -1 && state.hasMore.value) {
    return `${state.items.value.length}+ 条匹配记录`
  }
  const n = state.totalCount.value >= 0 ? state.totalCount.value : state.items.value.length
  return `${n.toLocaleString()} 条记录`
})

function showToast(msg: string) {
  if (toastTimer) {
    clearTimeout(toastTimer)
    toastTimer = null
  }
  state.toastMessage.value = msg
  if (msg) {
    toastTimer = setTimeout(() => {
      toastTimer = null
      state.toastMessage.value = ''
    }, 3500)
  }
}

function reportError(err: unknown) {
  if (unmounted) return
  showToast(err instanceof Error ? err.message : String(err))
}

function closeContextMenu() {
  if (contextMenu.value) {
    contextMenu.value = null
    void props.api.setContextMenuOpen(false).catch(reportError)
  }
}

function openContextMenu(payload: { item: ClipItemSummary; x: number; y: number }) {
  const idx = state.items.value.findIndex((i) => i.id === payload.item.id)
  if (idx !== -1) {
    state.selectedIndex.value = idx
  }
  const wasOpen = Boolean(contextMenu.value)
  contextMenu.value = payload
  if (!wasOpen) {
    void props.api.setContextMenuOpen(true).catch(reportError)
  }
}

async function onContextPaste(itemId: string, mode: PasteMode) {
  closeContextMenu()
  try {
    state.previewDetail.value = null
    state.isEditingPreview.value = false
    await props.api.pasteItem(itemId, mode)
  } catch (err) {
    reportError(err)
  }
}

async function onContextPreview(item: ClipItemSummary) {
  closeContextMenu()
  const idx = state.items.value.findIndex((i) => i.id === item.id)
  if (idx !== -1) {
    state.selectedIndex.value = idx
    state.previewDetail.value = null
    state.isEditingPreview.value = false
    try {
      await state.togglePreview()
    } catch (err) {
      reportError(err)
    }
    return
  }
  try {
    const detail = await props.api.getItemDetail(item.id)
    if (unmounted) return
    state.previewDetail.value = detail
    state.isEditingPreview.value = false
  } catch (err) {
    reportError(err)
  }
}

async function onContextTogglePin(item: ClipItemSummary) {
  closeContextMenu()
  try {
    await props.api.setPinned(item.id, !item.isPinned)
    if (!unmounted) {
      await state.refreshFirstPage()
    }
  } catch (err) {
    reportError(err)
  }
}

async function onContextDelete(item: ClipItemSummary) {
  closeContextMenu()
  try {
    await props.api.deleteItem(item.id)
    if (!unmounted) {
      await state.refreshFirstPage()
    }
  } catch (err) {
    reportError(err)
  }
}

async function toggleItemInCollection(item: ClipItemSummary, colId: string) {
  const exists = item.collectionIds.includes(colId)
  const next = exists
    ? item.collectionIds.filter((id) => id !== colId)
    : [...item.collectionIds, colId]
  closeContextMenu()
  try {
    await props.api.setItemCollections(item.id, next)
    if (!unmounted) {
      await state.refreshFirstPage()
    }
  } catch (err) {
    reportError(err)
  }
}

async function onCreateCollection(name: string) {
  try {
    await props.api.createCollection(name)
    if (unmounted) return
    state.collections.value = await props.api.listCollections()
  } catch (err) {
    reportError(err)
  }
}

async function onRenameCollection(payload: { id: string; name: string }) {
  try {
    await props.api.renameCollection(payload.id, payload.name)
    if (unmounted) return
    state.collections.value = await props.api.listCollections()
  } catch (err) {
    reportError(err)
  }
}

async function onDeleteCollection(id: string) {
  try {
    await props.api.deleteCollection(id)
    if (unmounted) return
    if (state.activeCollectionId.value === id) {
      state.activeCollectionId.value = ''
    }
    state.collections.value = await props.api.listCollections()
    if (!unmounted) {
      await state.refreshFirstPage()
    }
  } catch (err) {
    reportError(err)
  }
}

async function onSaveEdit(newText: string) {
  const cur = state.previewDetail.value
  if (!cur) return
  try {
    const updated = await props.api.updateItemText(cur.id, newText)
    if (unmounted) return
    if (state.previewDetail.value?.id === cur.id) {
      state.previewDetail.value = updated
      state.isEditingPreview.value = false
    }
    await state.refreshFirstPage()
  } catch (err) {
    reportError(err)
  }
}

function onClosePreview() {
  if (state.previewDetail.value) {
    void state.togglePreview().catch(reportError)
  } else {
    state.isEditingPreview.value = false
  }
}

async function onResumeCapture() {
  try {
    const cfg = await props.api.setPauseCapture(false)
    if (!unmounted) {
      state.config.value = cfg
    }
  } catch (err) {
    reportError(err)
  }
}

async function onRequestAccessibility() {
  try {
    const ok = await props.api.requestAccessibilityPermission()
    if (!unmounted) {
      state.accessibilityTrusted.value = ok
    }
  } catch (err) {
    reportError(err)
  }
}

function onOpenSettings() {
  void props.api.openSettingsWindow().catch(reportError)
}

function pasteFromPreview(mode: PasteMode) {
  const detail = state.previewDetail.value
  if (!detail) return
  const idx = state.items.value.findIndex((i) => i.id === detail.id)
  if (idx !== -1) {
    void state.triggerPaste(idx, mode).catch(reportError)
    return
  }
  onClosePreview()
  void props.api.pasteItem(detail.id, mode).catch(reportError)
}

function onGlobalKeyDown(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) {
    return
  }

  if (contextMenu.value) {
    if (e.key === 'Escape') {
      e.preventDefault()
      closeContextMenu()
      return
    }
    if (!['Meta', 'Shift', 'Control', 'Alt', 'CapsLock'].includes(e.key)) {
      closeContextMenu()
    }
  }

  if (e.key === 'Escape') {
    e.preventDefault()
    void state.handleEscape().catch(reportError)
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key.toLowerCase() === 'q') {
    e.preventDefault()
    void props.api.quitApp().catch(reportError)
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key === ',') {
    e.preventDefault()
    onOpenSettings()
    return
  }

  if (state.isEditingPreview.value) {
    return
  }

  // 当焦点位于非搜索框的输入控件（例如分组新建/重命名输入框）时，放行原生键盘输入与回车提交
  if (
    (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) &&
    !searchBarRef.value?.isFocused()
  ) {
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key.toLowerCase() === 'y') {
    e.preventDefault()
    void state.togglePreview().catch(reportError)
    return
  }

  if (
    !e.metaKey &&
    !e.ctrlKey &&
    !e.altKey &&
    e.key === ' ' &&
    state.keyword.value === '' &&
    !(state.previewDetail.value && e.target instanceof HTMLButtonElement)
  ) {
    e.preventDefault()
    void state.togglePreview().catch(reportError)
    return
  }

  if (state.previewDetail.value) {
    if (e.key === 'Enter' && !(e.target instanceof HTMLButtonElement)) {
      e.preventDefault()
      pasteFromPreview(e.shiftKey ? 'plaintext' : 'original')
    }
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key >= '1' && e.key <= '9') {
    e.preventDefault()
    void state.triggerPaste(Number(e.key) - 1, 'original').catch(reportError)
    return
  }

  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (state.selectedIndex.value < state.items.value.length - 1) {
      state.selectedIndex.value++
    }
    return
  }

  if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (state.selectedIndex.value > 0) {
      state.selectedIndex.value--
    }
    return
  }

  if (e.key === 'Tab') {
    e.preventDefault()
    state.cycleTab(e.shiftKey ? -1 : 1)
    return
  }

  if (e.key === 'Enter') {
    e.preventDefault()
    void state
      .triggerPaste(state.selectedIndex.value, e.shiftKey ? 'plaintext' : 'original')
      .catch(reportError)
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key.toLowerCase() === 'p' && state.selectedItem.value) {
    e.preventDefault()
    void props.api
      .setPinned(state.selectedItem.value.id, !state.selectedItem.value.isPinned)
      .then(() => state.refreshFirstPage())
      .catch(reportError)
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key === 'Backspace' && state.selectedItem.value) {
    e.preventDefault()
    void props.api
      .deleteItem(state.selectedItem.value.id)
      .then(() => state.refreshFirstPage())
      .catch(reportError)
    return
  }

  if (e.metaKey && !e.ctrlKey && !e.altKey && e.key.toLowerCase() === 'f') {
    e.preventDefault()
    searchBarRef.value?.focus()
    return
  }

  if (
    !e.metaKey &&
    !e.ctrlKey &&
    !e.altKey &&
    e.key.length === 1 &&
    e.key !== ' ' &&
    !searchBarRef.value?.isFocused()
  ) {
    searchBarRef.value?.focus()
  }
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onGlobalKeyDown)
  window.addEventListener('click', closeContextMenu)

  unsubs.push(
    props.api.onEvent('clip:changed', async () => {
      if (unmounted) return
      try {
        const cols = await props.api.listCollections()
        if (unmounted) return
        state.collections.value = cols
        await state.refreshFirstPage()
      } catch (err) {
        reportError(err)
      }
    }),
    props.api.onEvent('popup:shown', (data: any) => {
      if (unmounted) return
      closeContextMenu()
      if (state.previewDetail.value) {
        void state.togglePreview().catch(reportError)
      } else {
        state.isEditingPreview.value = false
      }
      state.selectedIndex.value = 0
      if (typeof data?.accessibilityTrusted === 'boolean') {
        state.accessibilityTrusted.value = data.accessibilityTrusted
      }
      if (!state.activeCollectionId.value && state.activeFilter.value === 'today') {
        state.refreshFirstPageSafe()
      }
    }),
    props.api.onEvent('config:changed', (cfg: any) => {
      if (unmounted) return
      state.config.value = cfg
    }),
    props.api.onEvent('app:toast', (t: any) => {
      if (unmounted) return
      showToast(t?.message || '')
    }),
  )

  try {
    const cfg = await props.api.getConfig()
    if (unmounted) return
    state.config.value = cfg

    const trusted = await props.api.getAccessibilityStatus()
    if (unmounted) return
    state.accessibilityTrusted.value = trusted

    const cols = await props.api.listCollections()
    if (unmounted) return
    state.collections.value = cols

    await state.refreshFirstPage()
  } catch (err) {
    reportError(err)
  }
})

onUnmounted(() => {
  unmounted = true
  window.removeEventListener('keydown', onGlobalKeyDown)
  window.removeEventListener('click', closeContextMenu)
  closeContextMenu()
  if (toastTimer) {
    clearTimeout(toastTimer)
    toastTimer = null
  }
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div class="relative w-screen h-screen flex flex-col rounded-2xl overflow-hidden bg-neutral-100/92 dark:bg-neutral-900/92 backdrop-blur-xl text-neutral-900 dark:text-neutral-100 border border-black/10 dark:border-white/12">
    <SearchBar
      ref="searchBarRef"
      :model-value="state.keyword.value"
      :paused="Boolean(state.config.value?.pauseCapture)"
      @update:model-value="state.setKeywordDebounced"
      @resume="onResumeCapture"
      @open-settings="onOpenSettings"
    />

    <FilterTabs
      :active-filter="state.activeFilter.value"
      :active-collection-id="state.activeCollectionId.value"
      :collections="state.collections.value"
      @select-builtin="state.selectBuiltinTab"
      @select-collection="state.selectCollection"
      @create-collection="onCreateCollection"
      @rename-collection="onRenameCollection"
      @delete-collection="onDeleteCollection"
    />

    <VirtualClipList
      :items="state.items.value"
      :selected-index="state.selectedIndex.value"
      @select="(i) => (state.selectedIndex.value = i)"
      @paste="(i) => void state.triggerPaste(i, 'original').catch(reportError)"
      @context-menu="openContextMenu"
      @reach-bottom="() => void state.loadNextPage().catch(reportError)"
    />

    <div
      v-if="state.toastMessage.value"
      class="mx-3 mb-1.5 px-2.5 py-1 text-[11px] rounded-lg bg-red-500/90 text-white"
    >
      {{ state.toastMessage.value }}
    </div>

    <div class="px-3 py-1.5 border-t border-black/8 dark:border-white/10 flex items-center justify-between text-[11px] text-neutral-500">
      <span>{{ statusCountLabel }}</span>
      <button
        v-if="!state.accessibilityTrusted.value"
        type="button"
        class="text-blue-600 dark:text-blue-400 hover:underline"
        @click="onRequestAccessibility"
      >
        开启自动粘贴权限
      </button>
    </div>

    <!-- 右键操作菜单 -->
    <div
      v-if="contextMenu"
      class="fixed z-40 w-44 py-1 rounded-xl shadow-xl border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-800 text-xs"
      :style="{ left: `${Math.min(contextMenu.x, 240)}px`, top: `${Math.min(contextMenu.y, 520)}px` }"
      @click.stop
    >
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="onContextPaste(contextMenu.item.id, 'original')"
      >
        原格式粘贴 (↩)
      </button>
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="onContextPaste(contextMenu.item.id, 'plaintext')"
      >
        纯文本粘贴 (⇧↩)
      </button>
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="onContextPreview(contextMenu.item)"
      >
        预览 / 编辑 (Space)
      </button>
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="onContextTogglePin(contextMenu.item)"
      >
        {{ contextMenu.item.isPinned ? '取消置顶' : '置顶固定 📌' }}
      </button>
      <div v-if="state.collections.value.length" class="border-t border-black/8 dark:border-white/10 my-1 pt-1">
        <div class="px-3 py-0.5 text-[10px] text-neutral-400">收藏分组</div>
        <button
          v-for="col in state.collections.value"
          :key="col.id"
          type="button"
          class="w-full px-3 py-1 text-left flex justify-between hover:bg-blue-500 hover:text-white"
          @click="toggleItemInCollection(contextMenu.item, col.id)"
        >
          <span class="truncate">{{ col.name }}</span>
          <span v-if="contextMenu.item.collectionIds.includes(col.id)">✓</span>
        </button>
      </div>
      <div class="border-t border-black/8 dark:border-white/10 my-1" />
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left text-red-600 hover:bg-red-500 hover:text-white"
        @click="onContextDelete(contextMenu.item)"
      >
        删除记录 (⌘⌫)
      </button>
    </div>

    <QuickPreviewModal
      v-if="state.previewDetail.value"
      :detail="state.previewDetail.value"
      :editing="state.isEditingPreview.value"
      @close="onClosePreview"
      @start-edit="state.isEditingPreview.value = true"
      @cancel-edit="state.isEditingPreview.value = false"
      @save-edit="onSaveEdit"
    />
  </div>
</template>
