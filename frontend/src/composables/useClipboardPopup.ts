import { computed, getCurrentScope, onScopeDispose, ref } from 'vue'
import type { BackendAPI } from '../api/bridge'
import type {
  AppConfig,
  ClipItemDetail,
  ClipItemSummary,
  Collection,
  FilterTab,
  PasteMode,
} from '../types/models'

export const BUILTIN_TABS: { key: FilterTab; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'pinned', label: '📌' },
  { key: 'today', label: '今天' },
  { key: 'text', label: '文本' },
  { key: 'image', label: '图片' },
  { key: 'link', label: '链接' },
  { key: 'file', label: '文件' },
  { key: 'color', label: '颜色' },
]

export function useClipboardPopup(api: BackendAPI) {
  const items = ref<ClipItemSummary[]>([])
  const collections = ref<Collection[]>([])
  const activeFilter = ref<FilterTab>('all')
  const activeCollectionId = ref<string>('')
  const keyword = ref('')
  const selectedIndex = ref(0)
  const totalCount = ref(0)
  const hasMore = ref(false)
  const nextCursor = ref('')
  const loadingMore = ref(false)

  const previewDetail = ref<ClipItemDetail | null>(null)
  const isEditingPreview = ref(false)
  const accessibilityTrusted = ref(true)
  const toastMessage = ref('')
  const config = ref<AppConfig | null>(null)

  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let querySeq = 0
  let previewSeq = 0
  let disposed = false

  const selectedItem = computed(() => items.value[selectedIndex.value] ?? null)

  function clearDebounce() {
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
  }

  if (getCurrentScope()) {
    onScopeDispose(() => {
      disposed = true
      clearDebounce()
      ++querySeq
      ++previewSeq
    })
  }

  async function refreshFirstPage() {
    const seq = ++querySeq
    loadingMore.value = false
    const res = await api.listItems({
      filter: activeCollectionId.value ? 'all' : activeFilter.value,
      collectionId: activeCollectionId.value || undefined,
      keyword: keyword.value,
      limit: 50,
      includeTotal: true,
    })
    if (seq !== querySeq || disposed) return
    items.value = res.items ?? []
    nextCursor.value = res.nextCursor
    hasMore.value = res.hasMore
    totalCount.value = res.totalCount
    if (selectedIndex.value >= items.value.length) {
      selectedIndex.value = Math.max(0, items.value.length - 1)
    }
  }

  function refreshFirstPageSafe() {
    const expectedSeq = querySeq + 1
    void refreshFirstPage().catch((err: unknown) => {
      if (disposed || querySeq !== expectedSeq) return
      toastMessage.value = err instanceof Error ? err.message : String(err)
    })
  }

  async function loadNextPage() {
    if (!hasMore.value || !nextCursor.value || loadingMore.value) return
    const seq = querySeq
    loadingMore.value = true
    try {
      const res = await api.listItems({
        filter: activeCollectionId.value ? 'all' : activeFilter.value,
        collectionId: activeCollectionId.value || undefined,
        keyword: keyword.value,
        cursor: nextCursor.value,
        limit: 50,
        includeTotal: false,
      })
      if (seq !== querySeq || disposed) return
      items.value = [...items.value, ...(res.items ?? [])]
      nextCursor.value = res.nextCursor
      hasMore.value = res.hasMore
    } finally {
      if (seq === querySeq) {
        loadingMore.value = false
      }
    }
  }

  function setKeywordDebounced(val: string) {
    keyword.value = val
    selectedIndex.value = 0
    ++querySeq
    loadingMore.value = false
    clearDebounce()
    debounceTimer = setTimeout(() => {
      debounceTimer = null
      if (!disposed) {
        refreshFirstPageSafe()
      }
    }, 120)
  }

  function selectBuiltinTab(tab: FilterTab) {
    clearDebounce()
    activeCollectionId.value = ''
    activeFilter.value = tab
    selectedIndex.value = 0
    refreshFirstPageSafe()
  }

  function selectCollection(colId: string) {
    clearDebounce()
    activeCollectionId.value = colId
    selectedIndex.value = 0
    refreshFirstPageSafe()
  }

  function cycleTab(delta: 1 | -1) {
    const slots: Array<{ type: 'builtin'; key: FilterTab } | { type: 'col'; id: string }> = [
      ...BUILTIN_TABS.map((t) => ({ type: 'builtin' as const, key: t.key })),
      ...collections.value.map((c) => ({ type: 'col' as const, id: c.id })),
    ]
    const curIdx = slots.findIndex((s) =>
      s.type === 'col'
        ? s.id === activeCollectionId.value
        : !activeCollectionId.value && s.key === activeFilter.value,
    )
    const baseIdx = curIdx === -1 ? 0 : curIdx
    const nextIdx = (baseIdx + delta + slots.length) % slots.length
    const target = slots[nextIdx]
    if (target.type === 'builtin') {
      selectBuiltinTab(target.key)
    } else {
      selectCollection(target.id)
    }
  }

  async function togglePreview() {
    if (previewDetail.value) {
      ++previewSeq
      previewDetail.value = null
      isEditingPreview.value = false
      return
    }
    const cur = selectedItem.value
    if (!cur) return
    const seq = ++previewSeq
    const detail = await api.getItemDetail(cur.id)
    if (seq !== previewSeq || disposed) return
    previewDetail.value = detail
    isEditingPreview.value = false
  }

  async function triggerPaste(index: number, mode: PasteMode) {
    const item = items.value[index]
    if (!item) return
    ++previewSeq
    previewDetail.value = null
    isEditingPreview.value = false
    await api.pasteItem(item.id, mode)
  }

  async function handleEscape(): Promise<void> {
    if (isEditingPreview.value) {
      isEditingPreview.value = false
      return
    }
    ++previewSeq
    if (previewDetail.value) {
      previewDetail.value = null
      return
    }
    if (keyword.value !== '') {
      clearDebounce()
      keyword.value = ''
      selectedIndex.value = 0
      const expectedSeq = querySeq + 1
      try {
        await refreshFirstPage()
      } catch (err: unknown) {
        if (!disposed && querySeq === expectedSeq) {
          toastMessage.value = err instanceof Error ? err.message : String(err)
        }
      }
      return
    }
    await api.hidePopup()
  }

  return {
    items,
    collections,
    activeFilter,
    activeCollectionId,
    keyword,
    selectedIndex,
    selectedItem,
    totalCount,
    hasMore,
    previewDetail,
    isEditingPreview,
    accessibilityTrusted,
    toastMessage,
    config,
    refreshFirstPage,
    refreshFirstPageSafe,
    loadNextPage,
    setKeywordDebounced,
    selectBuiltinTab,
    selectCollection,
    cycleTab,
    togglePreview,
    triggerPaste,
    handleEscape,
  }
}
