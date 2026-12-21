<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useClipboardPopup } from '../composables/useClipboardPopup'
import { usePanelAppearance } from '../composables/usePanelAppearance'
import { useTheme } from '../composables/useTheme'
import { useWindowDrag } from '../composables/useWindowDrag'
import SearchBar from '../components/SearchBar.vue'
import FilterTabs from '../components/FilterTabs.vue'
import VirtualClipList from '../components/VirtualClipList.vue'
import QuickPreviewModal from '../components/QuickPreviewModal.vue'
import {
  detectHostPlatform,
  formatShortcutDisplay,
  isDesktopCtrlPlatform,
  isPrimaryModifierOnly,
  matchesShortcut,
  withDefaultShortcuts,
} from '../utils/shortcuts'
import type {
  ClipItemSummary,
  KeepAwakeStatus,
  PasteMode,
  PhraseGroup,
  SyncStatus,
  UpdateStatus,
} from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const hostPlatform = detectHostPlatform()
const isWin = isDesktopCtrlPlatform()
const revealInFolderLabel =
  hostPlatform === 'windows'
    ? '在资源管理器中显示'
    : hostPlatform === 'linux'
      ? '在文件管理器中显示'
      : '在 Finder 中显示'

const state = useClipboardPopup(props.api)
const searchBarRef = ref<InstanceType<typeof SearchBar> | null>(null)
const contextMenu = ref<{ item: ClipItemSummary; x: number; y: number } | null>(null)
const savePhraseModal = ref<{
  item: ClipItemSummary
  groups: PhraseGroup[]
  groupId: string
  slotNum: number
  title: string
} | null>(null)
const noteModal = ref<{
  item: ClipItemSummary
  note: string
  autoFavorite: boolean
} | null>(null)
const noteModalInputEl = ref<HTMLInputElement | null>(null)
const syncStatus = ref<SyncStatus | null>(null)
const updateStatus = ref<UpdateStatus | null>(null)
const keepAwakeStatus = ref<KeepAwakeStatus>({ active: false, mode: 'display' })
const pinned = ref(false)
const hasCustomPosition = ref(false)
const statusNotice = ref('')

let toastTimer: ReturnType<typeof setTimeout> | null = null
let statusNoticeTimer: ReturnType<typeof setTimeout> | null = null
let syncStatusSeq = 0
let updateStatusSeq = 0
let keepAwakeSeq = 0
let unmounted = false

const themeMode = computed(() => state.config.value?.theme ?? 'system')
useTheme(themeMode)
const panelAppearanceStyle = usePanelAppearance(
  () => state.config.value?.popupOpacity,
  () => state.config.value?.popupFontScale,
)

const effectiveShortcuts = computed(() => withDefaultShortcuts(state.config.value ?? {}, hostPlatform))
const plainPasteHintLabel = computed(() => {
  const formatted = formatShortcutDisplay(effectiveShortcuts.value.plainPasteShortcut, hostPlatform)
  return formatted || (isWin ? 'Shift+Enter' : '⇧↩')
})
const phrasesHintLabel = computed(() => {
  const formatted = formatShortcutDisplay(effectiveShortcuts.value.quickPhraseShortcut, hostPlatform)
  return formatted ? `快捷短语 (${formatted})` : '快捷短语'
})
const scratchpadHintLabel = computed(() => {
  const formatted = formatShortcutDisplay(effectiveShortcuts.value.scratchpadShortcut, hostPlatform)
  return formatted ? `随手记 (${formatted})` : '随手记'
})
const screenshotHintLabel = computed(() => {
  const formatted = formatShortcutDisplay(effectiveShortcuts.value.screenshotShortcut, hostPlatform)
  return formatted ? `截图 (${formatted})` : '截图'
})
const colorPickerHintLabel = computed(() => {
  const formatted = formatShortcutDisplay(effectiveShortcuts.value.colorPickerShortcut, hostPlatform)
  return formatted ? `屏幕取色 (${formatted})` : '屏幕取色'
})
const keepAwakeHintLabel = computed(() => {
  const formatted = formatShortcutDisplay(effectiveShortcuts.value.keepAwakeShortcut, hostPlatform)
  const mode = state.config.value?.keepAwakeMode ?? keepAwakeStatus.value.mode
  let base = '开启阻止休眠'
  if (keepAwakeStatus.value.active) {
    base =
      mode === 'system'
        ? '正在阻止系统休眠（点击关闭）'
        : '正在阻止息屏与休眠（点击关闭）'
  }
  return formatted ? `${base} (${formatted})` : base
})

const statusCountLabel = computed(() => {
  if (state.totalCount.value === -1 && state.hasMore.value) {
    return `${state.items.value.length}+ 条匹配记录`
  }
  const n = state.totalCount.value >= 0 ? state.totalCount.value : state.items.value.length
  return `${n.toLocaleString()} 条记录`
})

const syncBadgeInfo = computed(() => {
  switch (syncStatus.value?.state) {
    case 'syncing':
      return {
        label: '同步中...',
        colorClass: 'text-blue-600 dark:text-blue-400',
        kind: 'syncing' as const,
      }
    case 'idle':
      return {
        label: '已同步',
        colorClass: 'text-emerald-600 dark:text-emerald-400',
        kind: 'idle' as const,
      }
    case 'vault_locked':
      return {
        label: '待解锁',
        colorClass: 'text-amber-600 dark:text-amber-400',
        kind: 'locked' as const,
      }
    case 'quota_exceeded':
      return {
        label: '空间已满',
        colorClass: 'text-red-600 dark:text-red-400',
        kind: 'warn' as const,
      }
    case 'auth_expired':
      return {
        label: '登录已过期',
        colorClass: 'text-red-600 dark:text-red-400',
        kind: 'warn' as const,
      }
    case 'offline':
      return {
        label: '离线',
        colorClass: 'text-amber-600 dark:text-amber-400',
        kind: 'offline' as const,
      }
    case 'disabled':
    default:
      return {
        label: '未开启同步',
        colorClass: 'text-neutral-500 hover:text-neutral-700 dark:hover:text-neutral-300',
        kind: 'disabled' as const,
      }
  }
})

async function refreshSyncStatus() {
  const seq = ++syncStatusSeq
  try {
    const latest = await props.api.getSyncStatus()
    if (!unmounted && seq === syncStatusSeq && latest) {
      syncStatus.value = latest
    }
  } catch {
    // 非阻塞忽略同步状态查询错误，不干扰主弹窗列表渲染
  }
}

const popupUpdateLabel = computed(() => {
  const st = updateStatus.value
  if (!st) return ''
  if (st.state === 'available' && st.latestVersion) {
    return `新版本 v${st.latestVersion}`
  }
  if (st.state === 'downloading') {
    return `下载更新 ${st.progressPercent ?? 0}%`
  }
  if (st.state === 'verifying' || st.state === 'installing') {
    return '正在安装更新...'
  }
  return ''
})

async function refreshUpdateStatus() {
  if (!props.api.getUpdateStatus) return
  const seq = ++updateStatusSeq
  try {
    const latest = await props.api.getUpdateStatus()
    if (!unmounted && seq === updateStatusSeq && latest) {
      updateStatus.value = latest
    }
  } catch {
    // 非阻塞忽略版本状态查询异常
  }
}

async function refreshKeepAwakeStatus() {
  if (!props.api.getKeepAwakeStatus) return
  const seq = ++keepAwakeSeq
  try {
    const latest = await props.api.getKeepAwakeStatus()
    if (!unmounted && seq === keepAwakeSeq && latest) {
      keepAwakeStatus.value = latest
    }
  } catch {
    // 非阻塞忽略防休眠状态查询异常
  }
}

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

function flashStatusNotice(msg: string) {
  if (unmounted) return
  if (statusNoticeTimer) {
    clearTimeout(statusNoticeTimer)
    statusNoticeTimer = null
  }
  statusNotice.value = msg
  if (msg) {
    statusNoticeTimer = setTimeout(() => {
      statusNoticeTimer = null
      statusNotice.value = ''
    }, 1800)
  }
}

const {
  onDragAreaMouseDown,
  onDragAreaTouchStart,
  onDragHandleDblClick,
  onDragHandleTouchStart,
  onDragHandleTouchEnd,
  onDragHandleTouchCancel,
  clearDragCandidate,
} = useWindowDrag(
  () => {
    closeContextMenu()
    hasCustomPosition.value = true
    void props.api.startPopupDrag?.()
  },
  () => onResetPosition(),
)

function onResetPosition() {
  clearDragCandidate()
  if (!props.api.resetPopupPosition) return
  void props.api
    .resetPopupPosition()
    .then(() => {
      if (unmounted) return
      hasCustomPosition.value = false
      flashStatusNotice('已恢复默认位置')
    })
    .catch(reportError)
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
    if (state.selectedCount.value > 1 && state.isItemSelected(payload.item.id)) {
      state.selectedIndex.value = idx
    } else {
      state.selectByUser(idx)
    }
  }
  const wasOpen = Boolean(contextMenu.value)
  contextMenu.value = payload
  if (!wasOpen) {
    void props.api.setContextMenuOpen(true).catch(reportError)
  }
}

function onCardClick(payload: { index: number; event: MouseEvent }) {
  const { index, event } = payload
  const hasPrimaryMod = isWin ? event.ctrlKey && !event.metaKey : event.metaKey && !event.ctrlKey
  if (event.shiftKey && !event.altKey) {
    state.rangeSelect(index)
    return
  }
  if (hasPrimaryMod && !event.altKey) {
    state.toggleSelect(index)
    return
  }
  state.selectByUser(index)
}

function onJumpToLatestTop() {
  closeContextMenu()
  searchBarRef.value?.blur()
  void state.jumpToLatestTop(true).catch(reportError)
}

async function onLocateCard(item: ClipItemSummary) {
  closeContextMenu()
  searchBarRef.value?.blur()
  try {
    await state.locateItem(item.id)
  } catch (err) {
    reportError(err)
  }
}

function canSaveAsItem(item: { primaryType: string } | null | undefined): boolean {
  return item?.primaryType === 'file' || item?.primaryType === 'image'
}

function canOpenDirectItem(item: { primaryType: string } | null | undefined): boolean {
  return item?.primaryType === 'link' || item?.primaryType === 'file'
}

function canRevealInFolderItem(item: { primaryType: string } | null | undefined): boolean {
  return item?.primaryType === 'file'
}

function canSaveToPhraseItem(item: { primaryType: string } | null | undefined): boolean {
  return Boolean(item && item.primaryType !== 'file' && item.primaryType !== 'image')
}

async function onContextSaveToPhrase(item: ClipItemSummary) {
  closeContextMenu()
  if (!props.api.listPhraseGroups || !props.api.saveClipItemToPhraseSlot) return
  try {
    const groups = await props.api.listPhraseGroups()
    if (unmounted || !groups.length) return
    const firstGrp = groups[0]
    const firstEmpty = firstGrp.slots?.find((s) => !s.content?.trim())
    savePhraseModal.value = {
      item,
      groups,
      groupId: firstGrp.id,
      slotNum: firstEmpty ? firstEmpty.slotNum : 1,
      title: '',
    }
  } catch (err) {
    reportError(err)
  }
}

function onChangeSavePhraseGroup(nextGroupId: string) {
  if (!savePhraseModal.value) return
  savePhraseModal.value.groupId = nextGroupId
  const grp = savePhraseModal.value.groups.find((g) => g.id === nextGroupId)
  const firstEmpty = grp?.slots?.find((s) => !s.content?.trim())
  savePhraseModal.value.slotNum = firstEmpty ? firstEmpty.slotNum : 1
}

let savingPhraseModal = false
async function submitSavePhraseModal() {
  const m = savePhraseModal.value
  if (savingPhraseModal || !m || !props.api.saveClipItemToPhraseSlot) return
  const group = m.groups.find((g) => g.id === m.groupId)
  const slot = group?.slots.find((s) => s.slotNum === m.slotNum)
  if (!slot) return
  savingPhraseModal = true
  try {
    await props.api.saveClipItemToPhraseSlot(m.item.id, slot, m.title.trim())
    savePhraseModal.value = null
  } catch (err) {
    reportError(err)
  } finally {
    savingPhraseModal = false
  }
}

async function onContextPaste(itemId: string, mode: PasteMode) {
  closeContextMenu()
  try {
    state.previewDetail.value = null
    state.isEditingPreview.value = false
    state.recordPrePasteForIds([itemId])
    await props.api.pasteItem(itemId, mode)
  } catch (err) {
    reportError(err)
  }
}

async function onContextPasteSelection(mode: PasteMode) {
  closeContextMenu()
  try {
    await state.triggerPasteSelection(mode)
  } catch (err) {
    reportError(err)
  }
}

async function onContextDeleteSelection() {
  closeContextMenu()
  try {
    await state.deleteSelectedItems()
  } catch (err) {
    reportError(err)
  }
}

async function onContextSaveAs(itemId: string) {
  closeContextMenu()
  if (!props.api.saveItemAs) return
  try {
    state.previewDetail.value = null
    state.isEditingPreview.value = false
    await props.api.saveItemAs(itemId)
  } catch (err) {
    reportError(err)
  }
}

async function onContextOpenItem(itemId: string, fileIndex = -1) {
  closeContextMenu()
  if (!props.api.openItem) return
  try {
    state.previewDetail.value = null
    state.isEditingPreview.value = false
    await props.api.openItem(itemId, fileIndex)
  } catch (err) {
    reportError(err)
  }
}

async function onContextRevealItem(itemId: string, fileIndex = -1) {
  closeContextMenu()
  if (!props.api.revealItemInFolder) return
  try {
    state.previewDetail.value = null
    state.isEditingPreview.value = false
    await props.api.revealItemInFolder(itemId, fileIndex)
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
      await state.refreshCurrentView(item.id)
    }
  } catch (err) {
    reportError(err)
  }
}

async function onContextToggleFavorite(item: ClipItemSummary) {
  closeContextMenu()
  if (!props.api.setFavorite) return
  const nextFav = !item.isFavorite
  try {
    await props.api.setFavorite(item.id, nextFav)
    if (unmounted) return
    if (state.previewDetail.value?.id === item.id) {
      state.previewDetail.value = { ...state.previewDetail.value, isFavorite: nextFav }
    }
    await state.refreshCurrentView(item.id)
  } catch (err) {
    reportError(err)
  }
}

function onContextOpenNoteModal(item: ClipItemSummary) {
  closeContextMenu()
  noteModal.value = {
    item,
    note: item.note ?? '',
    autoFavorite: !item.isFavorite,
  }
  void nextTick(() => {
    noteModalInputEl.value?.focus()
  })
}

let savingNoteModal = false
async function submitNoteModal() {
  const m = noteModal.value
  if (savingNoteModal || !m || !props.api.updateItemNote) return
  savingNoteModal = true
  try {
    const trimmed = m.note.trim()
    let updated = await props.api.updateItemNote(m.item.id, trimmed)
    if (!m.item.isFavorite && m.autoFavorite && trimmed && props.api.setFavorite) {
      await props.api.setFavorite(m.item.id, true)
      if (updated) {
        updated = { ...updated, isFavorite: true }
      }
    }
    if (unmounted) return
    noteModal.value = null
    if (updated && state.previewDetail.value?.id === m.item.id) {
      state.previewDetail.value = updated
    }
    await state.refreshCurrentView(m.item.id)
  } catch (err) {
    reportError(err)
  } finally {
    savingNoteModal = false
  }
}

async function onPreviewToggleFavorite() {
  const cur = state.previewDetail.value
  if (!cur || !props.api.setFavorite) return
  const nextFav = !cur.isFavorite
  try {
    await props.api.setFavorite(cur.id, nextFav)
    if (unmounted) return
    if (state.previewDetail.value?.id === cur.id) {
      state.previewDetail.value = { ...state.previewDetail.value, isFavorite: nextFav }
    }
    await state.refreshCurrentView(cur.id)
  } catch (err) {
    reportError(err)
  }
}

async function onPreviewSaveNote(nextNote: string) {
  const cur = state.previewDetail.value
  if (!cur || !props.api.updateItemNote) return
  try {
    const updated = await props.api.updateItemNote(cur.id, nextNote)
    if (unmounted) return
    if (updated && state.previewDetail.value?.id === cur.id) {
      state.previewDetail.value = updated
    }
    await state.refreshCurrentView(cur.id)
  } catch (err) {
    reportError(err)
  }
}

async function onContextDelete(item: ClipItemSummary) {
  closeContextMenu()
  const idx = state.items.value.findIndex((i) => i.id === item.id)
  const neighborId =
    (idx !== -1 && (state.items.value[idx + 1]?.id || state.items.value[idx - 1]?.id)) || undefined
  try {
    await props.api.deleteItem(item.id)
    if (!unmounted) {
      await state.refreshCurrentView(neighborId)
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
      await state.refreshCurrentView(item.id)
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
    await state.refreshCurrentView(updated.id)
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

function onToggleWindowPin() {
  pinned.value = !pinned.value
  void Promise.resolve(props.api.setPopupPinned?.(pinned.value)).catch(reportError)
}

function onOpenSettings() {
  searchBarRef.value?.blur()
  void props.api.openSettingsWindow().catch(reportError)
}

function onOpenPhrases() {
  if (!props.api.showPhrasesPopup) return
  searchBarRef.value?.blur()
  void props.api.showPhrasesPopup().catch(reportError)
}

function onOpenScratchpad() {
  if (!props.api.showScratchpadPopup) return
  searchBarRef.value?.blur()
  void props.api.showScratchpadPopup().catch(reportError)
}

async function onContextAppendToScratchpad(item: ClipItemSummary) {
  closeContextMenu()
  if (
    !props.api.listScratchNotes ||
    !props.api.updateScratchNote ||
    !props.api.showScratchpadPopup
  ) {
    return
  }
  try {
    const detail = await props.api.getItemDetail(item.id)
    const text = detail.plainText ?? ''
    if (!text) return
    const list = await props.api.listScratchNotes()
    if (!list.length) return
    let target = list[0]
    try {
      const lastId = window.localStorage?.getItem('clipgear:lastScratchNoteId') || ''
      const found = list.find((n) => n.id === lastId)
      if (found) target = found
    } catch {
      // ignore storage error
    }
    const merged = target.content ? `${target.content.replace(/\s+$/, '')}\n\n${text}` : text
    await props.api.updateScratchNote(target.id, target.title, merged)
    await props.api.showScratchpadPopup()
  } catch (err) {
    reportError(err)
  }
}

function onStartScreenshot() {
  if (!props.api.startScreenshot) return
  searchBarRef.value?.blur()
  void props.api.startScreenshot().catch(reportError)
}

function onStartColorPicker() {
  if (!props.api.startColorPicker) return
  searchBarRef.value?.blur()
  void props.api.startColorPicker().catch(reportError)
}

async function onToggleKeepAwake() {
  const seq = ++keepAwakeSeq
  try {
    let next: KeepAwakeStatus | undefined
    if (props.api.toggleKeepAwake) {
      next = await props.api.toggleKeepAwake()
    } else if (props.api.setKeepAwake) {
      next = await props.api.setKeepAwake(!keepAwakeStatus.value.active)
    }
    if (!unmounted && seq === keepAwakeSeq && next) {
      keepAwakeStatus.value = next
    }
  } catch (err) {
    reportError(err)
  }
}

function onOpenSyncSettings() {
  searchBarRef.value?.blur()
  void props.api.openSettingsTab('sync').catch(reportError)
}

function onOpenUpdateSettings() {
  searchBarRef.value?.blur()
  void props.api.openSettingsTab('about').catch(reportError)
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
  if (e.defaultPrevented || e.isComposing || e.keyCode === 229) {
    return
  }

  if (noteModal.value) {
    if (e.key === 'Escape') {
      e.preventDefault()
      noteModal.value = null
    }
    return
  }

  if (savePhraseModal.value) {
    if (e.key === 'Escape') {
      e.preventDefault()
      savePhraseModal.value = null
    }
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

  if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'q') {
    e.preventDefault()
    void props.api.quitApp().catch(reportError)
    return
  }

  if (isPrimaryModifierOnly(e, isWin) && e.key === ',') {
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

  const shortcuts = effectiveShortcuts.value

  if (state.previewDetail.value) {
    if (
      isPrimaryModifierOnly(e, isWin) &&
      e.key.toLowerCase() === 'o' &&
      canOpenDirectItem(state.previewDetail.value)
    ) {
      e.preventDefault()
      void onContextOpenItem(state.previewDetail.value.id)
      return
    }
    if (
      isPrimaryModifierOnly(e, isWin) &&
      e.key.toLowerCase() === 's' &&
      canSaveAsItem(state.previewDetail.value)
    ) {
      e.preventDefault()
      void onContextSaveAs(state.previewDetail.value.id)
      return
    }
    if (matchesShortcut(e, shortcuts.plainPasteShortcut)) {
      e.preventDefault()
      pasteFromPreview('plaintext')
      return
    }
    if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'd') {
      e.preventDefault()
      void onPreviewToggleFavorite()
      return
    }
    if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'y') {
      e.preventDefault()
      void state.togglePreview().catch(reportError)
      return
    }
    if (
      !e.metaKey &&
      !e.ctrlKey &&
      !e.altKey &&
      !e.shiftKey &&
      e.key === ' ' &&
      state.keyword.value === '' &&
      !(e.target instanceof HTMLButtonElement)
    ) {
      e.preventDefault()
      void state.togglePreview().catch(reportError)
      return
    }
    if (
      e.key === 'Enter' &&
      !e.metaKey &&
      !e.ctrlKey &&
      !e.altKey &&
      !(e.target instanceof HTMLButtonElement)
    ) {
      e.preventDefault()
      pasteFromPreview(e.shiftKey ? 'plaintext' : 'original')
    }
    return
  }

  if (matchesShortcut(e, shortcuts.plainPasteShortcut)) {
    e.preventDefault()
    void state.triggerPasteSelection('plaintext').catch(reportError)
    return
  }

  if (matchesShortcut(e, shortcuts.prevTabShortcut)) {
    e.preventDefault()
    state.cycleTab(-1)
    return
  }

  if (matchesShortcut(e, shortcuts.nextTabShortcut)) {
    e.preventDefault()
    state.cycleTab(1)
    return
  }

  if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'y') {
    e.preventDefault()
    void state.togglePreview().catch(reportError)
    return
  }

  if (
    !e.metaKey &&
    !e.ctrlKey &&
    !e.altKey &&
    !e.shiftKey &&
    e.key === ' ' &&
    state.keyword.value === ''
  ) {
    e.preventDefault()
    void state.togglePreview().catch(reportError)
    return
  }

  if (isPrimaryModifierOnly(e, isWin) && e.key >= '1' && e.key <= '9') {
    e.preventDefault()
    void state.triggerPaste(Number(e.key) - 1, 'original').catch(reportError)
    return
  }

  if (
    (e.key === 'Home' &&
      !e.altKey &&
      !e.shiftKey &&
      (!e.metaKey || isWin) &&
      (!e.ctrlKey || isWin) &&
      !searchBarRef.value?.isFocused()) ||
    (!isWin && isPrimaryModifierOnly(e, false) && e.key === 'ArrowUp')
  ) {
    e.preventDefault()
    onJumpToLatestTop()
    return
  }

  if (e.key === 'ArrowDown' && !e.metaKey && !e.ctrlKey && !e.altKey) {
    e.preventDefault()
    state.moveCursor(1, e.shiftKey)
    if (state.selectedIndex.value >= state.items.value.length - 3 && state.hasMore.value) {
      void state.loadNextPage().catch(reportError)
    }
    return
  }

  if (e.key === 'ArrowUp' && !e.metaKey && !e.ctrlKey && !e.altKey) {
    e.preventDefault()
    if (state.selectedIndex.value > 0) {
      state.moveCursor(-1, e.shiftKey)
    } else if (state.hasPrev.value) {
      const extend = e.shiftKey
      void state
        .loadPrevPage()
        .then((prependedCount) => {
          if (!unmounted && prependedCount > 0) {
            state.moveCursor(-1, extend)
          }
        })
        .catch(reportError)
    }
    return
  }

  if (e.key === 'Tab' && !e.metaKey && !e.ctrlKey && !e.altKey) {
    e.preventDefault()
    state.cycleTab(e.shiftKey ? -1 : 1)
    return
  }

  if (e.key === 'Enter' && !e.metaKey && !e.ctrlKey && !e.altKey) {
    e.preventDefault()
    void state
      .triggerPasteSelection(e.shiftKey ? 'plaintext' : 'original')
      .catch(reportError)
    return
  }

  if (
    isPrimaryModifierOnly(e, isWin) &&
    e.key.toLowerCase() === 'o' &&
    canOpenDirectItem(state.selectedItem.value)
  ) {
    e.preventDefault()
    void onContextOpenItem(state.selectedItem.value!.id)
    return
  }

  if (
    isPrimaryModifierOnly(e, isWin) &&
    e.key.toLowerCase() === 's' &&
    canSaveAsItem(state.selectedItem.value)
  ) {
    e.preventDefault()
    void onContextSaveAs(state.selectedItem.value!.id)
    return
  }

  if (
    isPrimaryModifierOnly(e, isWin) &&
    e.key.toLowerCase() === 'p' &&
    state.selectedItem.value
  ) {
    e.preventDefault()
    const targetId = state.selectedItem.value.id
    void props.api
      .setPinned(targetId, !state.selectedItem.value.isPinned)
      .then(() => state.refreshCurrentView(targetId))
      .catch(reportError)
    return
  }

  if (
    isPrimaryModifierOnly(e, isWin) &&
    e.key.toLowerCase() === 'd' &&
    state.selectedItem.value
  ) {
    e.preventDefault()
    void onContextToggleFavorite(state.selectedItem.value)
    return
  }

  if (
    isPrimaryModifierOnly(e, isWin) &&
    (e.key === 'Backspace' || (isWin && e.key === 'Delete')) &&
    state.selectedCount.value > 0
  ) {
    e.preventDefault()
    void state.deleteSelectedItems().catch(reportError)
    return
  }

  if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'f') {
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

function onWindowBlur() {
  clearDragCandidate()
  closeContextMenu()
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onGlobalKeyDown)
  window.addEventListener('click', closeContextMenu)
  window.addEventListener('blur', onWindowBlur)

  unsubs.push(
    props.api.onEvent('clip:changed', async (payload: any) => {
      if (unmounted) return
      try {
        const cols = await props.api.listCollections()
        if (unmounted) return
        state.collections.value = cols
        await state.handleClipChanged(payload)
      } catch (err) {
        reportError(err)
      }
    }),
    props.api.onEvent('popup:hidden', () => {
      if (unmounted) return
      clearDragCandidate()
      closeContextMenu()
      savePhraseModal.value = null
      noteModal.value = null
      pinned.value = false
      state.handlePopupHidden()
    }),
    props.api.onEvent('popup:shown', (data: any) => {
      if (unmounted) return
      clearDragCandidate()
      closeContextMenu()
      savePhraseModal.value = null
      noteModal.value = null
      if (typeof data?.pinned === 'boolean') {
        pinned.value = data.pinned
      }
      if (typeof data?.customPosition === 'boolean') {
        hasCustomPosition.value = data.customPosition
      }
      state.handlePopupShown(data)
      if (state.keyword.value === '') {
        searchBarRef.value?.blur()
      }
      void refreshSyncStatus()
      void refreshUpdateStatus()
      void refreshKeepAwakeStatus()
    }),
    props.api.onEvent('sync:status', (next: SyncStatus) => {
      if (unmounted || !next) return
      ++syncStatusSeq
      syncStatus.value = next
    }),
    props.api.onEvent('update:status', (next: UpdateStatus) => {
      if (unmounted || !next) return
      ++updateStatusSeq
      updateStatus.value = next
    }),
    props.api.onEvent('keepawake:status', (next: KeepAwakeStatus) => {
      if (unmounted || !next) return
      ++keepAwakeSeq
      keepAwakeStatus.value = next
    }),
    props.api.onEvent('config:changed', (cfg: any) => {
      if (unmounted) return
      state.config.value = cfg
      if (cfg && typeof cfg.popupCustomPos === 'boolean') {
        hasCustomPosition.value = cfg.popupCustomPos
      }
      if (cfg && !cfg.keepAwakeEnabled && keepAwakeStatus.value.active) {
        ++keepAwakeSeq
        keepAwakeStatus.value = {
          active: false,
          mode: cfg.keepAwakeMode === 'system' ? 'system' : 'display',
        }
      }
    }),
    props.api.onEvent('panel:position-reset', (payload: any) => {
      if (unmounted) return
      if (payload?.panel === 'popup') {
        hasCustomPosition.value = false
      }
    }),
    props.api.onEvent('app:toast', (t: any) => {
      if (unmounted) return
      showToast(t?.message || '')
    }),
  )

  void refreshSyncStatus()
  void refreshUpdateStatus()
  void refreshKeepAwakeStatus()

  try {
    const cfg = await props.api.getConfig()
    if (unmounted) return
    state.config.value = cfg
    if (typeof cfg?.popupCustomPos === 'boolean') {
      hasCustomPosition.value = cfg.popupCustomPos
    }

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
  clearDragCandidate()
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('keydown', onGlobalKeyDown)
  window.removeEventListener('click', closeContextMenu)
  closeContextMenu()
  if (toastTimer) {
    clearTimeout(toastTimer)
    toastTimer = null
  }
  if (statusNoticeTimer) {
    clearTimeout(statusNoticeTimer)
    statusNoticeTimer = null
  }
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div
    data-testid="popup-root"
    class="cg-panel-root relative w-screen h-screen flex flex-col overflow-hidden text-neutral-900 dark:text-neutral-100 border border-black/10 dark:border-white/12"
    :class="isWin ? 'rounded-xl' : 'rounded-2xl'"
    :style="panelAppearanceStyle"
  >
    <SearchBar
      ref="searchBarRef"
      :model-value="state.keyword.value"
      :paused="Boolean(state.config.value?.pauseCapture)"
      :pinned="pinned"
      :phrases-hint="phrasesHintLabel"
      :scratchpad-hint="scratchpadHintLabel"
      :screenshot-enabled="Boolean(state.config.value?.screenshotEnabled)"
      :screenshot-hint="screenshotHintLabel"
      :color-picker-enabled="Boolean(state.config.value?.colorPickerEnabled)"
      :color-picker-hint="colorPickerHintLabel"
      :keep-awake-enabled="Boolean(state.config.value?.keepAwakeEnabled)"
      :keep-awake-active="keepAwakeStatus.active"
      :keep-awake-hint="keepAwakeHintLabel"
      @update:model-value="state.setKeywordDebounced"
      @resume="onResumeCapture"
      @toggle-pin="onToggleWindowPin"
      @open-phrases="onOpenPhrases"
      @open-scratchpad="onOpenScratchpad"
      @start-screenshot="onStartScreenshot"
      @start-color-picker="onStartColorPicker"
      @toggle-keep-awake="onToggleKeepAwake"
      @open-settings="onOpenSettings"
      @drag-mouse-down="onDragAreaMouseDown"
      @drag-touch-start="onDragAreaTouchStart"
      @handle-touch-start="onDragHandleTouchStart"
      @handle-touch-end="onDragHandleTouchEnd"
      @handle-touch-cancel="onDragHandleTouchCancel"
      @reset-position="onDragHandleDblClick"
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

    <div class="relative flex-1 min-h-0 flex flex-col">
      <div
        v-if="state.hasNewClipsNotice.value"
        class="pointer-events-none absolute top-2 inset-x-0 z-20 flex justify-center"
      >
        <button
          type="button"
          data-testid="popup-jump-latest-btn"
          :title="isWin ? '回到「全部」最新记录顶部 (Home)' : '回到「全部」最新记录顶部 (⌘↑ / Home)'"
          class="pointer-events-auto inline-flex items-center gap-1 px-3 py-1 rounded-full text-[11px] font-medium bg-blue-600/95 hover:bg-blue-500 text-white shadow-md backdrop-blur-md border border-white/15 cursor-pointer transition-all"
          @mousedown.prevent
          @click="onJumpToLatestTop"
        >
          <span>↑ 有新复制 · 回到最新</span>
        </button>
      </div>

      <VirtualClipList
        :items="state.items.value"
        :selected-index="state.selectedIndex.value"
        :selected-order-map="state.selectedOrderMap.value"
        :show-locate="state.isFiltered.value"
        :located-item-id="state.locatedItemId.value"
        :locate-seq="state.locateTargetSeq.value"
        :scroll-to-top-seq="state.scrollToTopSeq.value"
        :preserve-anchor-on-prepend="state.preserveAnchorOnPrepend.value"
        :has-prev="state.hasPrev.value"
        :font-scale="state.config.value?.popupFontScale"
        @card-click="onCardClick"
        @paste="(i) => void state.triggerPaste(i, 'original').catch(reportError)"
        @locate="onLocateCard"
        @context-menu="openContextMenu"
        @scroll-state="state.updateScrollState"
        @reach-top="() => void state.loadPrevPage().catch(reportError)"
        @reach-bottom="() => void state.loadNextPage().catch(reportError)"
      />
    </div>

    <div
      v-if="state.toastMessage.value"
      class="mx-3 mb-1.5 px-2.5 py-1 text-[11px] rounded-lg bg-red-500/90 text-white"
    >
      {{ state.toastMessage.value }}
    </div>

    <div
      data-testid="popup-statusbar"
      class="px-3 py-1.5 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-2 text-[11px] text-neutral-500 select-none cursor-grab active:cursor-grabbing"
      @mousedown="onDragAreaMouseDown"
      @touchstart="onDragAreaTouchStart"
    >
      <div class="flex items-center gap-1.5 min-w-0">
        <span class="shrink-0">{{ statusCountLabel }}</span>
        <template v-if="state.selectedCount.value > 1">
          <span class="text-neutral-300 dark:text-neutral-700">·</span>
          <button
            type="button"
            data-testid="popup-multiselection-badge"
            title="按 Enter 合并粘贴，按 Esc 或点击取消多选"
            class="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-blue-500/14 text-blue-600 dark:text-blue-400 hover:bg-blue-500/22 font-medium shrink-0 transition-colors"
            @mousedown.prevent
            @click="state.clearMultiSelection()"
          >
            <span>已选 {{ state.selectedCount.value }} 项</span>
            <span class="opacity-70">✕</span>
          </button>
        </template>
        <span class="text-neutral-300 dark:text-neutral-700">·</span>
        <button
          type="button"
          data-testid="popup-sync-status"
          :title="syncStatus?.lastError || syncBadgeInfo.label"
          class="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md transition-colors hover:bg-black/5 dark:hover:bg-white/10 truncate"
          :class="syncBadgeInfo.colorClass"
          @mousedown.prevent
          @click="onOpenSyncSettings"
        >
          <!-- 旋转同步指示 -->
          <svg
            v-if="syncBadgeInfo.kind === 'syncing'"
            class="w-3 h-3 animate-spin shrink-0"
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
          >
            <path d="M13.5 8a5.5 5.5 0 1 1-1.6-3.9" stroke-linecap="round" />
            <path d="M13.5 2.5v2.8h-2.8" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
          <!-- 已同步云对勾 -->
          <svg
            v-else-if="syncBadgeInfo.kind === 'idle'"
            class="w-3 h-3 shrink-0"
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
          >
            <path
              d="M4.2 12.5h7.6a2.7 2.7 0 0 0 .3-5.38A4.2 4.2 0 0 0 4.1 5.9a2.8 2.8 0 0 0 .1 6.6Z"
              stroke-linejoin="round"
            />
            <path d="m6.2 9.2 1.3 1.3 2.5-2.6" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
          <!-- 待解锁锁头 -->
          <svg
            v-else-if="syncBadgeInfo.kind === 'locked'"
            class="w-3 h-3 shrink-0"
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
          >
            <rect x="3.5" y="7" width="9" height="6.5" rx="1.5" />
            <path d="M5.5 7V5.2a2.5 2.5 0 0 1 5 0V7" stroke-linecap="round" />
          </svg>
          <!-- 告警 / 配额超限 / 会话过期 -->
          <svg
            v-else-if="syncBadgeInfo.kind === 'warn'"
            class="w-3 h-3 shrink-0"
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
          >
            <path d="M8 2.5 14 13H2L8 2.5Z" stroke-linejoin="round" />
            <path d="M8 6.5v3" stroke-linecap="round" />
            <circle cx="8" cy="11.3" r="0.6" fill="currentColor" stroke="none" />
          </svg>
          <!-- 默认云图标（未开启同步 / 离线） -->
          <svg
            v-else
            class="w-3 h-3 shrink-0"
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
          >
            <path
              d="M4.2 12.5h7.6a2.7 2.7 0 0 0 .3-5.38A4.2 4.2 0 0 0 4.1 5.9a2.8 2.8 0 0 0 .1 6.6Z"
              stroke-linejoin="round"
            />
          </svg>
          <span class="truncate">{{ syncBadgeInfo.label }}</span>
        </button>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        <span
          v-if="statusNotice"
          data-testid="popup-position-notice"
          class="text-emerald-600 dark:text-emerald-400 font-medium shrink-0"
        >
          {{ statusNotice }}
        </span>
        <button
          v-if="hasCustomPosition"
          type="button"
          data-testid="popup-reset-pos-btn"
          title="恢复默认唤起位置（也可双击左上角拖拽手柄）"
          class="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-md text-neutral-500 hover:text-neutral-800 dark:text-neutral-400 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10 transition-colors cursor-pointer"
          @mousedown.prevent
          @click="onResetPosition"
        >
          <span>↺</span>
          <span>默认位置</span>
        </button>
        <button
          v-if="popupUpdateLabel"
          type="button"
          data-testid="popup-update-badge"
          class="px-1.5 py-0.5 rounded-md bg-blue-500/12 text-blue-600 dark:text-blue-400 hover:bg-blue-500/20 font-medium transition-colors"
          @mousedown.prevent
          @click="onOpenUpdateSettings"
        >
          {{ popupUpdateLabel }}
        </button>
        <button
          v-if="!state.accessibilityTrusted.value"
          type="button"
          class="shrink-0 text-blue-600 dark:text-blue-400 hover:underline"
          @mousedown.prevent
          @click="onRequestAccessibility"
        >
          开启自动粘贴权限
        </button>
      </div>
    </div>

    <!-- 右键操作菜单 -->
    <div
      v-if="contextMenu"
      data-testid="popup-context-menu"
      class="fixed z-40 w-48 max-h-[75vh] overflow-y-auto py-1 rounded-xl shadow-xl border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-800 text-xs"
      :style="{
        left: `${Math.max(8, Math.min(contextMenu.x, 224))}px`,
        top: `${Math.max(8, Math.min(contextMenu.y, 440))}px`,
      }"
      @click.stop
      @touchstart.stop
    >
      <template v-if="state.selectedCount.value > 1 && state.isItemSelected(contextMenu.item.id)">
        <button
          type="button"
          data-testid="context-paste-multi-original"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextPasteSelection('original')"
        >
          {{
            isWin
              ? `合并粘贴已选 ${state.selectedCount.value} 项 (Enter)`
              : `合并粘贴已选 ${state.selectedCount.value} 项 (↩)`
          }}
        </button>
        <button
          type="button"
          data-testid="context-paste-multi-plaintext"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextPasteSelection('plaintext')"
        >
          纯文本粘贴已选 {{ state.selectedCount.value }} 项 ({{ plainPasteHintLabel }})
        </button>
        <button
          v-if="state.isFiltered.value"
          type="button"
          data-testid="context-locate-item"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onLocateCard(contextMenu.item)"
        >
          定位此条所在位置
        </button>
        <button
          type="button"
          data-testid="context-clear-multiselection"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="closeContextMenu(); state.clearMultiSelection()"
        >
          取消多选 (Esc)
        </button>
        <div class="border-t border-black/8 dark:border-white/10 my-1" />
        <button
          type="button"
          data-testid="context-delete-multi"
          class="w-full px-3 py-1.5 text-left text-red-600 hover:bg-red-500 hover:text-white"
          @click="onContextDeleteSelection()"
        >
          {{
            isWin
              ? `删除已选 ${state.selectedCount.value} 条 (Ctrl+Backspace)`
              : `删除已选 ${state.selectedCount.value} 条 (⌘⌫)`
          }}
        </button>
      </template>
      <template v-else>
        <button
          type="button"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextPaste(contextMenu.item.id, 'original')"
        >
          {{ isWin ? '原格式粘贴 (Enter)' : '原格式粘贴 (↩)' }}
        </button>
        <button
          type="button"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextPaste(contextMenu.item.id, 'plaintext')"
        >
          纯文本粘贴 ({{ plainPasteHintLabel }})
        </button>
        <button
          type="button"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextPreview(contextMenu.item)"
        >
          预览 / 编辑 (Space)
        </button>
        <button
          v-if="state.isFiltered.value"
          type="button"
          data-testid="context-locate-item"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onLocateCard(contextMenu.item)"
        >
          定位到所在位置
        </button>
        <button
          v-if="canOpenDirectItem(contextMenu.item) && props.api.openItem"
          type="button"
          data-testid="context-open-item"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextOpenItem(contextMenu.item.id)"
        >
          {{
            contextMenu.item.primaryType === 'link'
              ? isWin
                ? '在浏览器中打开 (Ctrl+O)'
                : '在浏览器中打开 (⌘O)'
              : isWin
                ? '打开文件 (Ctrl+O)'
                : '打开文件 (⌘O)'
          }}
        </button>
        <button
          v-if="canRevealInFolderItem(contextMenu.item) && props.api.revealItemInFolder"
          type="button"
          data-testid="context-reveal-item"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextRevealItem(contextMenu.item.id)"
        >
          {{ revealInFolderLabel }}
        </button>
        <button
          v-if="canSaveAsItem(contextMenu.item)"
          type="button"
          data-testid="context-save-as"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextSaveAs(contextMenu.item.id)"
        >
          {{ isWin ? '另存为... (Ctrl+S)' : '另存为... (⌘S)' }}
        </button>
        <button
          type="button"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextTogglePin(contextMenu.item)"
        >
          {{ contextMenu.item.isPinned ? '取消置顶' : '置顶固定 📌' }}
        </button>
        <button
          v-if="props.api.setFavorite"
          type="button"
          data-testid="context-toggle-favorite"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextToggleFavorite(contextMenu.item)"
        >
          {{
            contextMenu.item.isFavorite
              ? isWin
                ? '取消收藏 (Ctrl+D)'
                : '取消收藏 (⌘D)'
              : isWin
                ? '收藏条目 ⭐ (Ctrl+D)'
                : '收藏条目 ⭐ (⌘D)'
          }}
        </button>
        <button
          v-if="props.api.updateItemNote"
          type="button"
          data-testid="context-edit-note"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextOpenNoteModal(contextMenu.item)"
        >
          {{ contextMenu.item.note ? '编辑备注... 🏷️' : '添加备注... 🏷️' }}
        </button>
        <button
          v-if="canSaveToPhraseItem(contextMenu.item) && props.api.saveClipItemToPhraseSlot"
          type="button"
          data-testid="context-save-phrase"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextSaveToPhrase(contextMenu.item)"
        >
          存入快捷短语... ⚡
        </button>
        <button
          v-if="canSaveToPhraseItem(contextMenu.item) && props.api.updateScratchNote && props.api.showScratchpadPopup"
          type="button"
          data-testid="context-append-scratchpad"
          class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
          @click="onContextAppendToScratchpad(contextMenu.item)"
        >
          追加到随手记 📝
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
          {{ isWin ? '删除记录 (Ctrl+Backspace)' : '删除记录 (⌘⌫)' }}
        </button>
      </template>
    </div>

    <QuickPreviewModal
      v-if="state.previewDetail.value"
      :detail="state.previewDetail.value"
      :editing="state.isEditingPreview.value"
      @close="onClosePreview"
      @paste="pasteFromPreview"
      @start-edit="state.isEditingPreview.value = true"
      @cancel-edit="state.isEditingPreview.value = false"
      @save-edit="onSaveEdit"
      @toggle-favorite="onPreviewToggleFavorite"
      @save-note="onPreviewSaveNote"
      @save-as="state.previewDetail.value && onContextSaveAs(state.previewDetail.value.id)"
      @open-item="(idx) => state.previewDetail.value && onContextOpenItem(state.previewDetail.value.id, idx ?? -1)"
      @reveal-item="(idx) => state.previewDetail.value && onContextRevealItem(state.previewDetail.value.id, idx ?? -1)"
    />

    <!-- 添加 / 编辑备注弹窗 -->
    <div
      v-if="noteModal"
      data-testid="edit-note-modal"
      class="absolute inset-0 z-50 flex items-center justify-center bg-black/35 p-4"
      @click.self="noteModal = null"
    >
      <form
        class="w-full max-w-[360px] p-3.5 rounded-xl shadow-xl border border-black/10 dark:border-white/15 bg-neutral-50 dark:bg-neutral-800 text-xs space-y-2.5"
        @submit.prevent="submitNoteModal"
      >
        <div class="font-semibold">{{ noteModal.item.note ? '编辑备注' : '添加备注' }}</div>
        <div>
          <input
            ref="noteModalInputEl"
            v-model="noteModal.note"
            data-testid="note-modal-input"
            type="text"
            maxlength="1000"
            placeholder="输入备注说明（留空保存即可清除备注）..."
            spellcheck="false"
            autocorrect="off"
            autocapitalize="off"
            autocomplete="off"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-900 focus:outline-none focus:border-blue-500 select-text"
          />
        </div>
        <label
          v-if="!noteModal.item.isFavorite && props.api.setFavorite"
          class="flex items-center gap-1.5 text-[11px] text-neutral-600 dark:text-neutral-300 cursor-pointer"
        >
          <input
            v-model="noteModal.autoFavorite"
            data-testid="note-modal-auto-favorite"
            type="checkbox"
          />
          <span>同时收藏此条目（免于自动清理）</span>
        </label>
        <div class="flex justify-end gap-2 pt-1">
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="noteModal = null"
          >
            取消
          </button>
          <button
            type="submit"
            data-testid="note-modal-save-btn"
            class="px-3 py-1.5 rounded-lg bg-blue-600 text-white font-medium"
          >
            保存
          </button>
        </div>
      </form>
    </div>

    <!-- 存入快捷短语槽位选择弹窗 -->
    <div
      v-if="savePhraseModal"
      data-testid="save-to-phrase-modal"
      class="absolute inset-0 z-50 flex items-center justify-center bg-black/35 backdrop-blur-xs p-4"
      @click.self="savePhraseModal = null"
    >
      <form
        class="w-full max-w-[360px] p-3.5 rounded-xl shadow-xl border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-850 bg-neutral-50 dark:bg-neutral-800 text-xs space-y-2.5"
        @submit.prevent="submitSavePhraseModal"
      >
        <div class="font-semibold">存入快捷短语</div>
        <div>
          <label class="block text-[11px] text-neutral-500 mb-1">目标分组</label>
          <select
            :value="savePhraseModal.groupId"
            data-testid="save-phrase-group-select"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-900"
            @change="onChangeSavePhraseGroup(($event.target as HTMLSelectElement).value)"
          >
            <option v-for="g in savePhraseModal.groups" :key="g.id" :value="g.id">
              {{ g.name }}
            </option>
          </select>
        </div>
        <div>
          <label class="block text-[11px] text-neutral-500 mb-1">目标槽位 (1 ~ 0)</label>
          <select
            v-model.number="savePhraseModal.slotNum"
            data-testid="save-phrase-slot-select"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-900"
          >
            <option
              v-for="s in savePhraseModal.groups.find((g) => g.id === savePhraseModal?.groupId)?.slots ?? []"
              :key="s.slotNum"
              :value="s.slotNum"
            >
              [{{ s.slotNum === 10 ? '0' : s.slotNum }}]
              {{ s.content.trim() ? `覆盖：${s.title || s.content.slice(0, 18)}` : '空槽位' }}
            </option>
          </select>
        </div>
        <div>
          <label class="block text-[11px] text-neutral-500 mb-1">短标题（可选）</label>
          <input
            v-model="savePhraseModal.title"
            data-testid="save-phrase-title-input"
            type="text"
            maxlength="32"
            placeholder="例如：继续执行、分支审查"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-900 focus:outline-none focus:border-blue-500"
          />
        </div>
        <div class="flex justify-end gap-2 pt-1">
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="savePhraseModal = null"
          >
            取消
          </button>
          <button
            type="submit"
            data-testid="save-phrase-confirm-btn"
            class="px-3 py-1.5 rounded-lg bg-blue-600 text-white font-medium"
            @click.prevent="submitSavePhraseModal"
          >
            保存
          </button>
        </div>
      </form>
    </div>
  </div>
</template>
