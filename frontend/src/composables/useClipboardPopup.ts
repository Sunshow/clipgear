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

export const BROWSE_CONTEXT_TTL_MS = 3 * 60 * 1000

export const BUILTIN_TABS: { key: FilterTab; label: string; title?: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'pinned', label: '📌', title: '置顶' },
  { key: 'favorite', label: '⭐', title: '收藏' },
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
  const anchorIndex = ref(0)
  const selectedIds = ref<string[]>([])
  const rangeBaseIds = ref<string[]>([])
  const totalCount = ref(0)
  const hasPrev = ref(false)
  const prevCursor = ref('')
  const loadingPrev = ref(false)
  const hasMore = ref(false)
  const nextCursor = ref('')
  const loadingMore = ref(false)
  const locateTargetSeq = ref(0)
  const locatedItemId = ref('')
  const scrollToTopSeq = ref(0)
  const hasBrowsingContext = ref(false)
  const isScrolledFromTop = ref(false)
  const hasNewClipsNotice = ref(false)

  const previewDetail = ref<ClipItemDetail | null>(null)
  const isEditingPreview = ref(false)
  const accessibilityTrusted = ref(true)
  const toastMessage = ref('')
  const config = ref<AppConfig | null>(null)

  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let locateHighlightTimer: ReturnType<typeof setTimeout> | null = null
  let querySeq = 0
  let previewSeq = 0
  let lastHiddenAt = 0
  let lastInteractionAt = 0
  let pendingPasteNeighborId = ''
  let disposed = false

  const selectedItem = computed(() => items.value[selectedIndex.value] ?? null)

  const isFiltered = computed(
    () =>
      keyword.value.trim() !== '' ||
      activeFilter.value !== 'all' ||
      activeCollectionId.value !== '',
  )

  const effectiveSelectedIds = computed<string[]>(() => {
    if (selectedIds.value.length > 1) {
      return selectedIds.value
    }
    const cur = items.value[selectedIndex.value]
    if (!cur) return []
    if (selectedIds.value.length === 1 && selectedIds.value[0] === cur.id) {
      return selectedIds.value
    }
    return [cur.id]
  })

  const selectedCount = computed(() => effectiveSelectedIds.value.length)

  const isAtDefaultTop = computed(
    () =>
      !isFiltered.value &&
      !hasPrev.value &&
      !isScrolledFromTop.value &&
      selectedIndex.value === 0 &&
      effectiveSelectedIds.value.length <= 1,
  )

  const preserveAnchorOnPrepend = computed(
    () =>
      hasPrev.value ||
      isScrolledFromTop.value ||
      selectedIndex.value > 0 ||
      effectiveSelectedIds.value.length > 1,
  )

  function syncBrowsingContextFromUserAction() {
    lastInteractionAt = Date.now()
    if (!isAtDefaultTop.value) {
      hasBrowsingContext.value = true
    } else {
      hasBrowsingContext.value = false
      hasNewClipsNotice.value = false
    }
  }

  const selectedOrderMap = computed<Map<string, number>>(() => {
    const map = new Map<string, number>()
    if (effectiveSelectedIds.value.length <= 1) return map
    effectiveSelectedIds.value.forEach((id, idx) => {
      map.set(id, idx + 1)
    })
    return map
  })

  function isItemSelected(id: string): boolean {
    return effectiveSelectedIds.value.includes(id)
  }

  function clearDebounce() {
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
  }

  function clearLocateHighlightTimer() {
    if (locateHighlightTimer) {
      clearTimeout(locateHighlightTimer)
      locateHighlightTimer = null
    }
  }

  function triggerLocatedHighlight(itemId: string) {
    clearLocateHighlightTimer()
    locatedItemId.value = itemId
    if (itemId) {
      locateHighlightTimer = setTimeout(() => {
        locateHighlightTimer = null
        locatedItemId.value = ''
      }, 1800)
    }
  }

  if (getCurrentScope()) {
    onScopeDispose(() => {
      disposed = true
      clearDebounce()
      clearLocateHighlightTimer()
      ++querySeq
      ++previewSeq
    })
  }

  function selectSingle(index: number) {
    if (items.value.length === 0) {
      selectedIndex.value = 0
      anchorIndex.value = 0
      selectedIds.value = []
      rangeBaseIds.value = []
      return
    }
    const clamped = Math.max(0, Math.min(index, items.value.length - 1))
    selectedIndex.value = clamped
    anchorIndex.value = clamped
    const target = items.value[clamped]
    selectedIds.value = target ? [target.id] : []
    rangeBaseIds.value = []
  }

  function selectByUser(index: number) {
    selectSingle(index)
    syncBrowsingContextFromUserAction()
  }

  function clearMultiSelection() {
    selectSingle(selectedIndex.value)
    if (isAtDefaultTop.value) {
      hasBrowsingContext.value = false
      hasNewClipsNotice.value = false
    }
  }

  function updateScrollState(scrolledFromTop: boolean) {
    if (isScrolledFromTop.value === scrolledFromTop) return
    isScrolledFromTop.value = scrolledFromTop
    if (scrolledFromTop) {
      hasBrowsingContext.value = true
      lastInteractionAt = Date.now()
    } else if (isAtDefaultTop.value) {
      hasBrowsingContext.value = false
      hasNewClipsNotice.value = false
    }
  }

  function toggleSelect(index: number) {
    const target = items.value[index]
    if (!target) return
    const current = [...effectiveSelectedIds.value]
    const existingPos = current.indexOf(target.id)
    if (existingPos !== -1) {
      if (current.length <= 1) {
        selectSingle(index)
        return
      }
      current.splice(existingPos, 1)
      selectedIds.value = current
      const fallbackId = current[current.length - 1]
      const fallbackIdx = items.value.findIndex((i) => i.id === fallbackId)
      const nextIdx = fallbackIdx !== -1 ? fallbackIdx : Math.max(0, Math.min(selectedIndex.value, items.value.length - 1))
      selectedIndex.value = nextIdx
      anchorIndex.value = nextIdx
      const anchorId = items.value[nextIdx]?.id
      rangeBaseIds.value = current.filter((id) => id !== anchorId)
      syncBrowsingContextFromUserAction()
      return
    }
    const next = [...current, target.id]
    selectedIds.value = next
    selectedIndex.value = index
    anchorIndex.value = index
    rangeBaseIds.value = current
    syncBrowsingContextFromUserAction()
  }

  function rangeSelect(index: number) {
    if (items.value.length === 0) return
    const target = Math.max(0, Math.min(index, items.value.length - 1))
    const anchor = Math.max(0, Math.min(anchorIndex.value, items.value.length - 1))
    const rangeIds: string[] = []
    if (anchor <= target) {
      for (let k = anchor; k <= target; k++) {
        const it = items.value[k]
        if (it) rangeIds.push(it.id)
      }
    } else {
      for (let k = anchor; k >= target; k--) {
        const it = items.value[k]
        if (it) rangeIds.push(it.id)
      }
    }
    const base = rangeBaseIds.value
    const baseSet = new Set(base)
    const combined = [...base, ...rangeIds.filter((id) => !baseSet.has(id))]
    selectedIds.value = combined
    selectedIndex.value = target
    syncBrowsingContextFromUserAction()
  }

  function moveCursor(delta: 1 | -1, extendSelection = false) {
    if (items.value.length === 0) return
    const next = Math.max(0, Math.min(items.value.length - 1, selectedIndex.value + delta))
    if (extendSelection) {
      rangeSelect(next)
    } else {
      selectByUser(next)
    }
  }

  async function refreshFirstPage(opts?: {
    preserveSelectionAnchor?: boolean
    preferredAnchorId?: string
    forceTop?: boolean
  }) {
    const preserveAnchor = Boolean(opts?.preserveSelectionAnchor) && !opts?.forceTop
    const anchorId = preserveAnchor
      ? opts?.preferredAnchorId || items.value[selectedIndex.value]?.id || ''
      : ''
    const queryLimit = preserveAnchor
      ? Math.min(200, Math.max(50, items.value.length + 10))
      : 50
    const seq = ++querySeq
    loadingMore.value = false
    loadingPrev.value = false
    const res = await api.listItems({
      filter: activeCollectionId.value ? 'all' : activeFilter.value,
      collectionId: activeCollectionId.value || undefined,
      keyword: keyword.value,
      limit: queryLimit,
      includeTotal: true,
    })
    if (seq !== querySeq || disposed) return
    items.value = res.items ?? []
    prevCursor.value = ''
    hasPrev.value = false
    nextCursor.value = res.nextCursor
    hasMore.value = res.hasMore
    totalCount.value = res.totalCount

    if (opts?.forceTop) {
      isScrolledFromTop.value = false
      selectSingle(0)
      ++scrollToTopSeq.value
      return
    }

    if (preserveAnchor && anchorId && selectedIds.value.length <= 1) {
      const foundIdx = items.value.findIndex((i) => i.id === anchorId)
      if (foundIdx !== -1) {
        selectSingle(foundIdx)
        return
      }
    }

    if (selectedIndex.value >= items.value.length) {
      selectedIndex.value = Math.max(0, items.value.length - 1)
    }
    if (anchorIndex.value >= items.value.length) {
      anchorIndex.value = Math.max(0, items.value.length - 1)
    }
    if (selectedIds.value.length > 1) {
      const aliveSet = new Set(items.value.map((i) => i.id))
      const kept = selectedIds.value.filter((id) => aliveSet.has(id))
      selectedIds.value = kept
      rangeBaseIds.value = rangeBaseIds.value.filter((id) => aliveSet.has(id))
      if (preserveAnchor && anchorId) {
        const anchorFound = items.value.findIndex((i) => i.id === anchorId)
        if (anchorFound !== -1) {
          selectedIndex.value = anchorFound
          anchorIndex.value = anchorFound
        }
      }
      if (kept.length <= 1) {
        if (kept.length === 1) {
          const foundIdx = items.value.findIndex((i) => i.id === kept[0])
          if (foundIdx !== -1) {
            selectedIndex.value = foundIdx
            anchorIndex.value = foundIdx
          }
        }
        const cur = items.value[selectedIndex.value]
        selectedIds.value = cur ? [cur.id] : []
        rangeBaseIds.value = []
      }
    } else {
      const cur = items.value[selectedIndex.value]
      selectedIds.value = cur ? [cur.id] : []
      rangeBaseIds.value = []
    }
  }

  function refreshFirstPageSafe(opts?: {
    preserveSelectionAnchor?: boolean
    preferredAnchorId?: string
    forceTop?: boolean
  }) {
    const expectedSeq = querySeq + 1
    void refreshFirstPage(opts).catch((err: unknown) => {
      if (disposed || querySeq !== expectedSeq) return
      toastMessage.value = err instanceof Error ? err.message : String(err)
    })
  }

  async function loadPrevPage(): Promise<number> {
    if (!hasPrev.value || !prevCursor.value || loadingPrev.value) return 0
    const seq = querySeq
    loadingPrev.value = true
    try {
      const res = await api.listItems({
        filter: activeCollectionId.value ? 'all' : activeFilter.value,
        collectionId: activeCollectionId.value || undefined,
        keyword: keyword.value,
        beforeCursor: prevCursor.value,
        limit: 50,
        includeTotal: false,
      })
      if (seq !== querySeq || disposed) return 0
      const incoming = res.items ?? []
      const existingIds = new Set(items.value.map((i) => i.id))
      const uniquePrepended = incoming.filter((i) => !existingIds.has(i.id))
      if (uniquePrepended.length > 0) {
        items.value = [...uniquePrepended, ...items.value]
        selectedIndex.value += uniquePrepended.length
        anchorIndex.value += uniquePrepended.length
      }
      prevCursor.value = res.prevCursor ?? ''
      hasPrev.value = Boolean(res.hasPrev) && Boolean(res.prevCursor)
      return uniquePrepended.length
    } finally {
      if (seq === querySeq) {
        loadingPrev.value = false
      }
    }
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
      const existingIds = new Set(items.value.map((i) => i.id))
      const appended = (res.items ?? []).filter((i) => !existingIds.has(i.id))
      items.value = [...items.value, ...appended]
      nextCursor.value = res.nextCursor
      hasMore.value = res.hasMore
    } finally {
      if (seq === querySeq) {
        loadingMore.value = false
      }
    }
  }

  async function locateItem(itemId: string) {
    if (!itemId) return
    clearDebounce()
    ++previewSeq
    previewDetail.value = null
    isEditingPreview.value = false

    const seq = ++querySeq
    loadingMore.value = false
    loadingPrev.value = false
    keyword.value = ''
    activeFilter.value = 'all'
    activeCollectionId.value = ''

    if (api.locateItem) {
      const res = await api.locateItem(itemId)
      if (seq !== querySeq || disposed) return
      items.value = res.items ?? []
      prevCursor.value = res.prevCursor ?? ''
      hasPrev.value = Boolean(res.hasPrev) && Boolean(res.prevCursor)
      nextCursor.value = res.nextCursor ?? ''
      hasMore.value = Boolean(res.hasMore)
      totalCount.value = res.totalCount
      const byIdIdx = items.value.findIndex((i) => i.id === itemId)
      const targetIdx =
        byIdIdx !== -1
          ? byIdIdx
          : Math.max(0, Math.min(res.targetIndex ?? 0, Math.max(0, items.value.length - 1)))
      selectSingle(targetIdx)
    } else {
      const res = await api.listItems({
        filter: 'all',
        keyword: '',
        limit: 100,
        includeTotal: true,
      })
      if (seq !== querySeq || disposed) return
      items.value = res.items ?? []
      prevCursor.value = ''
      hasPrev.value = false
      nextCursor.value = res.nextCursor
      hasMore.value = res.hasMore
      totalCount.value = res.totalCount
      const byIdIdx = items.value.findIndex((i) => i.id === itemId)
      selectSingle(byIdIdx !== -1 ? byIdIdx : 0)
    }

    hasBrowsingContext.value = true
    hasNewClipsNotice.value = false
    lastInteractionAt = Date.now()
    ++locateTargetSeq.value
    triggerLocatedHighlight(itemId)
  }

  function setKeywordDebounced(val: string) {
    keyword.value = val
    isScrolledFromTop.value = false
    selectSingle(0)
    ++scrollToTopSeq.value
    lastInteractionAt = Date.now()
    hasBrowsingContext.value =
      val.trim() !== '' || activeFilter.value !== 'all' || activeCollectionId.value !== ''
    if (!hasBrowsingContext.value) {
      hasNewClipsNotice.value = false
    }
    ++querySeq
    loadingMore.value = false
    loadingPrev.value = false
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
    isScrolledFromTop.value = false
    selectSingle(0)
    ++scrollToTopSeq.value
    lastInteractionAt = Date.now()
    hasBrowsingContext.value = tab !== 'all' || keyword.value.trim() !== ''
    if (!hasBrowsingContext.value) {
      hasNewClipsNotice.value = false
    }
    refreshFirstPageSafe()
  }

  function selectCollection(colId: string) {
    clearDebounce()
    activeCollectionId.value = colId
    isScrolledFromTop.value = false
    selectSingle(0)
    ++scrollToTopSeq.value
    lastInteractionAt = Date.now()
    hasBrowsingContext.value =
      colId !== '' || activeFilter.value !== 'all' || keyword.value.trim() !== ''
    if (!hasBrowsingContext.value) {
      hasNewClipsNotice.value = false
    }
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

  function recordPrePasteForIds(pastedIds: string[]) {
    lastHiddenAt = Date.now()
    if (!hasBrowsingContext.value || isAtDefaultTop.value) {
      pendingPasteNeighborId = ''
      return
    }
    if (config.value?.moveToTopOnPaste === false) {
      pendingPasteNeighborId = ''
      return
    }
    const pastedSet = new Set(pastedIds)
    const nextNeighbor =
      items.value.slice(selectedIndex.value + 1).find((i) => !pastedSet.has(i.id)) ??
      [...items.value.slice(0, selectedIndex.value)].reverse().find((i) => !pastedSet.has(i.id))
    pendingPasteNeighborId = nextNeighbor?.id ?? ''
  }

  async function triggerPaste(index: number, mode: PasteMode) {
    const item = items.value[index]
    if (!item) return
    ++previewSeq
    previewDetail.value = null
    isEditingPreview.value = false
    recordPrePasteForIds([item.id])
    await api.pasteItem(item.id, mode)
  }

  async function triggerPasteSelection(mode: PasteMode) {
    const ids = effectiveSelectedIds.value
    if (ids.length === 0) return
    ++previewSeq
    previewDetail.value = null
    isEditingPreview.value = false
    recordPrePasteForIds(ids)
    if (ids.length === 1) {
      await api.pasteItem(ids[0], mode)
      return
    }
    if (api.pasteItems) {
      await api.pasteItems(ids, mode)
      return
    }
    for (const id of ids) {
      await api.pasteItem(id, mode)
    }
  }

  async function deleteSelectedItems() {
    const ids = effectiveSelectedIds.value
    if (ids.length === 0) return
    if (ids.length === 1) {
      await api.deleteItem(ids[0])
    } else if (api.deleteItems) {
      await api.deleteItems(ids)
    } else {
      for (const id of ids) {
        await api.deleteItem(id)
      }
    }
    if (!disposed) {
      const deletedSet = new Set(ids)
      const nearbySurvivor =
        items.value.slice(selectedIndex.value).find((i) => !deletedSet.has(i.id)) ??
        [...items.value.slice(0, selectedIndex.value)].reverse().find((i) => !deletedSet.has(i.id))
      clearMultiSelection()
      await refreshCurrentView(nearbySurvivor?.id)
    }
  }

  async function refreshCurrentView(preferredAnchorId?: string) {
    if (!hasPrev.value || isFiltered.value || !api.locateItem) {
      const shouldPreserve = Boolean(hasBrowsingContext.value && !isAtDefaultTop.value)
      await refreshFirstPage({
        preserveSelectionAnchor: shouldPreserve,
        preferredAnchorId: shouldPreserve ? preferredAnchorId : undefined,
      })
      return
    }
    const anchorId =
      preferredAnchorId ||
      items.value[selectedIndex.value]?.id ||
      items.value[selectedIndex.value + 1]?.id ||
      items.value[selectedIndex.value - 1]?.id
    if (!anchorId) {
      await refreshFirstPage()
      return
    }
    const seq = ++querySeq
    loadingMore.value = false
    loadingPrev.value = false
    try {
      const res = await api.locateItem(anchorId)
      if (seq !== querySeq || disposed) return
      items.value = res.items ?? []
      prevCursor.value = res.prevCursor ?? ''
      hasPrev.value = Boolean(res.hasPrev) && Boolean(res.prevCursor)
      nextCursor.value = res.nextCursor ?? ''
      hasMore.value = Boolean(res.hasMore)
      totalCount.value = res.totalCount
      const byIdIdx = items.value.findIndex((i) => i.id === anchorId)
      selectSingle(byIdIdx !== -1 ? byIdIdx : 0)
    } catch {
      if (seq !== querySeq || disposed) return
      await refreshFirstPage()
    }
  }

  async function handleClipChanged(payload?: any) {
    const reason = typeof payload?.reason === 'string' ? payload.reason : ''
    const isExternalNewClip = reason === 'ingested' || reason === 'synced'
    const preserving = hasBrowsingContext.value && !isAtDefaultTop.value
    const neighborOverride = pendingPasteNeighborId
    pendingPasteNeighborId = ''

    if (preserving) {
      await refreshCurrentView(neighborOverride || undefined)
      if (isExternalNewClip && !disposed) {
        hasNewClipsNotice.value = true
      }
      return
    }

    hasNewClipsNotice.value = false
    isScrolledFromTop.value = false
    await refreshFirstPage({ forceTop: true })
  }

  async function jumpToLatestTop(forceRefresh = true) {
    clearDebounce()
    clearLocateHighlightTimer()
    locatedItemId.value = ''
    ++previewSeq
    previewDetail.value = null
    isEditingPreview.value = false

    const hadFilterOrMidTimeline = isFiltered.value || hasPrev.value
    keyword.value = ''
    activeFilter.value = 'all'
    activeCollectionId.value = ''
    hasBrowsingContext.value = false
    hasNewClipsNotice.value = false
    isScrolledFromTop.value = false
    pendingPasteNeighborId = ''

    selectSingle(0)
    ++scrollToTopSeq.value

    if (forceRefresh || hadFilterOrMidTimeline) {
      await refreshFirstPage({ forceTop: true })
    }
  }

  function handlePopupHidden() {
    lastHiddenAt = Date.now()
  }

  function handlePopupShown(data?: any): { preservedContext: boolean } {
    if (typeof data?.accessibilityTrusted === 'boolean') {
      accessibilityTrusted.value = data.accessibilityTrusted
    }
    const wasHidden = lastHiddenAt > 0
    if (Boolean(data?.pinned) && !wasHidden) {
      return { preservedContext: true }
    }
    if (previewDetail.value) {
      ++previewSeq
      previewDetail.value = null
      isEditingPreview.value = false
    } else {
      isEditingPreview.value = false
    }

    const now = Date.now()
    const refTime = lastHiddenAt > 0 ? lastHiddenAt : lastInteractionAt
    const withinTTL =
      hasBrowsingContext.value &&
      !isAtDefaultTop.value &&
      refTime > 0 &&
      now - refTime <= BROWSE_CONTEXT_TTL_MS
    lastHiddenAt = 0

    if (withinTTL) {
      if (wasHidden || (!activeCollectionId.value && activeFilter.value === 'today')) {
        const expectedSeq = querySeq + 1
        void refreshCurrentView().catch((err: unknown) => {
          if (disposed || querySeq !== expectedSeq) return
          toastMessage.value = err instanceof Error ? err.message : String(err)
        })
      }
      return { preservedContext: true }
    }

    const hadStaleContext =
      isFiltered.value ||
      hasPrev.value ||
      isScrolledFromTop.value ||
      selectedIndex.value > 0 ||
      effectiveSelectedIds.value.length > 1 ||
      hasBrowsingContext.value

    clearDebounce()
    clearLocateHighlightTimer()
    locatedItemId.value = ''
    keyword.value = ''
    activeFilter.value = 'all'
    activeCollectionId.value = ''
    hasBrowsingContext.value = false
    hasNewClipsNotice.value = false
    isScrolledFromTop.value = false
    pendingPasteNeighborId = ''
    selectSingle(0)
    ++scrollToTopSeq.value

    if (wasHidden || hadStaleContext) {
      refreshFirstPageSafe({ forceTop: true })
    }
    return { preservedContext: false }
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
    if (effectiveSelectedIds.value.length > 1) {
      clearMultiSelection()
      return
    }
    if (keyword.value !== '') {
      clearDebounce()
      keyword.value = ''
      isScrolledFromTop.value = false
      selectSingle(0)
      ++scrollToTopSeq.value
      lastInteractionAt = Date.now()
      hasBrowsingContext.value = activeFilter.value !== 'all' || activeCollectionId.value !== ''
      if (!hasBrowsingContext.value) {
        hasNewClipsNotice.value = false
      }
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
    lastHiddenAt = Date.now()
    await api.hidePopup()
  }

  return {
    items,
    collections,
    activeFilter,
    activeCollectionId,
    keyword,
    isFiltered,
    selectedIndex,
    anchorIndex,
    selectedIds,
    effectiveSelectedIds,
    selectedCount,
    selectedOrderMap,
    selectedItem,
    totalCount,
    hasPrev,
    hasMore,
    locateTargetSeq,
    locatedItemId,
    scrollToTopSeq,
    hasBrowsingContext,
    isScrolledFromTop,
    hasNewClipsNotice,
    preserveAnchorOnPrepend,
    previewDetail,
    isEditingPreview,
    accessibilityTrusted,
    toastMessage,
    config,
    isItemSelected,
    selectSingle,
    selectByUser,
    toggleSelect,
    rangeSelect,
    moveCursor,
    clearMultiSelection,
    updateScrollState,
    recordPrePasteForIds,
    refreshFirstPage,
    refreshFirstPageSafe,
    refreshCurrentView,
    handleClipChanged,
    jumpToLatestTop,
    handlePopupHidden,
    handlePopupShown,
    loadPrevPage,
    loadNextPage,
    locateItem,
    setKeywordDebounced,
    selectBuiltinTab,
    selectCollection,
    cycleTab,
    togglePreview,
    triggerPaste,
    triggerPasteSelection,
    deleteSelectedItems,
    handleEscape,
  }
}
