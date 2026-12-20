<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useTheme } from '../composables/useTheme'
import { usePanelAppearance } from '../composables/usePanelAppearance'
import { createTouchLongPress } from '../composables/useTouchGestures'
import { useWindowDrag } from '../composables/useWindowDrag'
import {
  detectHostPlatform,
  extractDigitSlotNum,
  isDesktopCtrlPlatform,
  isPrimaryModifierOnly,
  matchesPhraseGroupSwitch,
  matchesShortcut,
  resolvePhraseSlotKeyAction,
  withDefaultShortcuts,
} from '../utils/shortcuts'
import type { AppConfig, PhraseGroup, PhraseSlot } from '../types/models'

const LAST_GROUP_STORAGE_KEY = 'clipgear:lastPhraseGroupId'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const hostPlatform = detectHostPlatform()
const isWin = isDesktopCtrlPlatform()

const config = ref<AppConfig | null>(null)
const groups = ref<PhraseGroup[]>([])
const activeGroupId = ref('')
const selectedSlotNum = ref(1)
const accessibilityTrusted = ref(true)
const hasCustomPosition = ref(false)
const toastMessage = ref('')

const previewSlotNum = ref<number | null>(null)
const editingSlot = ref<PhraseSlot | null>(null)
const editTitle = ref('')
const editContent = ref('')
const editContentEl = ref<HTMLTextAreaElement | null>(null)

const creatingGroup = ref(false)
const newGroupName = ref('')
const createGroupInputEl = ref<HTMLInputElement | null>(null)

const groupMenu = ref<{ group: PhraseGroup; x: number; y: number } | null>(null)
const renamingGroupId = ref('')
const renameGroupDraft = ref('')
const renameGroupInputEl = ref<HTMLInputElement | null>(null)

let toastTimer: ReturnType<typeof setTimeout> | null = null
let pendingSend: symbol | null = null
let groupLoad: Promise<void> | null = null
let unmounted = false

const themeMode = computed(() => config.value?.theme ?? 'system')
useTheme(themeMode)
const panelAppearanceStyle = usePanelAppearance(
  () => config.value?.phrasesOpacity,
  () => config.value?.phrasesFontScale,
)

const effectiveShortcuts = computed(() => withDefaultShortcuts(config.value ?? {}, hostPlatform))

function makeEmptySlots(groupId: string): PhraseSlot[] {
  return Array.from({ length: 10 }, (_, idx) => ({
    groupId,
    slotNum: idx + 1,
    title: '',
    content: '',
    updatedAt: 0,
  }))
}

const activeGroup = computed<PhraseGroup | null>(() => {
  if (!groups.value.length) return null
  return groups.value.find((g) => g.id === activeGroupId.value) ?? groups.value[0]
})

const normalizedSlots = computed<PhraseSlot[]>(() => {
  const grp = activeGroup.value
  if (!grp) return makeEmptySlots('default')
  const base = makeEmptySlots(grp.id)
  for (const s of grp.slots ?? []) {
    if (s.slotNum >= 1 && s.slotNum <= 10) {
      base[s.slotNum - 1] = s
    }
  }
  return base
})

const selectedSlot = computed<PhraseSlot | null>(() => {
  return normalizedSlots.value[selectedSlotNum.value - 1] ?? null
})

const previewSlot = computed<PhraseSlot | null>(() => {
  if (previewSlotNum.value === null) return null
  return normalizedSlots.value[previewSlotNum.value - 1] ?? null
})

function formatKeycap(slotNum: number): string {
  return slotNum === 10 ? '0' : String(slotNum)
}

function showToast(msg: string) {
  if (toastTimer) {
    clearTimeout(toastTimer)
    toastTimer = null
  }
  toastMessage.value = msg
  if (msg) {
    toastTimer = setTimeout(() => {
      toastTimer = null
      toastMessage.value = ''
    }, 2800)
  }
}

function reportError(err: unknown) {
  if (unmounted) return
  showToast(err instanceof Error ? err.message : String(err))
}

function rememberGroupId(id: string) {
  activeGroupId.value = id
  try {
    localStorage.setItem(LAST_GROUP_STORAGE_KEY, id)
  } catch {
    // ignore storage errors
  }
}

async function refreshGroups() {
  if (!props.api.listPhraseGroups) return
  const loaded = await props.api.listPhraseGroups()
  if (unmounted) return
  groups.value = Array.isArray(loaded) ? loaded : []
  if (!groups.value.length) {
    activeGroupId.value = ''
    return
  }
  let preferred = activeGroupId.value
  if (!preferred) {
    try {
      preferred = localStorage.getItem(LAST_GROUP_STORAGE_KEY) || ''
    } catch {
      preferred = ''
    }
  }
  const matched = groups.value.find((g) => g.id === preferred) ?? groups.value[0]
  rememberGroupId(matched.id)
}

function loadPopupGroups() {
  groupLoad ??= refreshGroups().finally(() => { groupLoad = null })
  return groupLoad
}

function selectGroup(id: string) {
  groupMenu.value = null
  previewSlotNum.value = null
  editingSlot.value = null
  rememberGroupId(id)
}

function cycleGroup(delta: 1 | -1) {
  if (groups.value.length <= 1) return
  const curIdx = groups.value.findIndex((g) => g.id === activeGroup.value?.id)
  const baseIdx = curIdx === -1 ? 0 : curIdx
  const nextIdx = (baseIdx + delta + groups.value.length) % groups.value.length
  selectGroup(groups.value[nextIdx].id)
}

function openSlotEditor(slotNum: number) {
  const slot = normalizedSlots.value[slotNum - 1]
  if (!slot) return
  selectedSlotNum.value = slotNum
  previewSlotNum.value = null
  groupMenu.value = null
  editingSlot.value = { ...slot }
  editTitle.value = slot.title || ''
  editContent.value = slot.content || ''
  void nextTick(() => {
    editContentEl.value?.focus()
  })
}

function closeSlotEditor() {
  editingSlot.value = null
  editTitle.value = ''
  editContent.value = ''
}

async function saveSlotEditor() {
  const slot = editingSlot.value
  if (!slot || !props.api.upsertPhraseSlot) return
  try {
    await props.api.upsertPhraseSlot(slot, editTitle.value.trim(), editContent.value)
    closeSlotEditor()
    await refreshGroups()
  } catch (err) {
    reportError(err)
  }
}

async function clearCurrentEditingSlot() {
  const slot = editingSlot.value
  if (!slot || !props.api.upsertPhraseSlot) return
  try {
    await props.api.upsertPhraseSlot(slot, '', '')
    closeSlotEditor()
    await refreshGroups()
  } catch (err) {
    reportError(err)
  }
}

async function triggerSend(slotNum: number, autoSubmit: boolean) {
  if (pendingSend) return
  const send = Symbol()
  pendingSend = send
  try {
    if (!activeGroup.value) await loadPopupGroups()
    if (pendingSend !== send) return
    const grp = activeGroup.value
    const slot = normalizedSlots.value[slotNum - 1]
    if (!grp || !slot) return
    selectedSlotNum.value = slotNum
    if (!slot.content.trim()) {
      showToast(
        `槽位 [${formatKeycap(slotNum)}] 为空，点击或按 ${isWin ? 'Ctrl+E' : '⌘E'} 添加预设短语`,
      )
      return
    }
    previewSlotNum.value = null
    editingSlot.value = null
    await props.api.pastePhrase?.(grp.id, slotNum, autoSubmit)
  } catch (err) {
    reportError(err)
  } finally {
    if (pendingSend === send) pendingSend = null
  }
}

function onRowClick(slot: PhraseSlot, ev: MouseEvent) {
  selectedSlotNum.value = slot.slotNum
  if (!slot.content.trim()) {
    openSlotEditor(slot.slotNum)
    return
  }
  const autoSubmit = !ev.altKey
  void triggerSend(slot.slotNum, autoSubmit)
}

function startCreateGroup() {
  groupMenu.value = null
  creatingGroup.value = true
  newGroupName.value = ''
  void nextTick(() => {
    createGroupInputEl.value?.focus()
  })
}

async function submitCreateGroup() {
  if (!creatingGroup.value) return
  const trimmed = newGroupName.value.trim()
  creatingGroup.value = false
  newGroupName.value = ''
  if (!trimmed || !props.api.createPhraseGroup) return
  try {
    const created = await props.api.createPhraseGroup(trimmed)
    await refreshGroups()
    if (created?.id) {
      selectGroup(created.id)
    }
  } catch (err) {
    reportError(err)
  }
}

function openGroupContextMenuAt(group: PhraseGroup, clientX: number, clientY: number) {
  groupMenu.value = {
    group,
    x: Math.min(clientX, 290),
    y: clientY + 6,
  }
}

function openGroupContextMenu(group: PhraseGroup, ev: MouseEvent) {
  if (groupTabLongPress.shouldIgnoreContextMenu()) return
  openGroupContextMenuAt(group, ev.clientX, ev.clientY)
}

const groupTabLongPress = createTouchLongPress<PhraseGroup>({
  excludeSelector: null,
  onLongPress: ({ x, y, payload }) => {
    openGroupContextMenuAt(payload, x, y)
  },
})

const slotRowLongPress = createTouchLongPress<number>({
  onLongPress: ({ payload }) => {
    openSlotEditor(payload)
  },
})

function onSlotContextMenu(slotNum: number) {
  if (slotRowLongPress.shouldIgnoreContextMenu()) return
  openSlotEditor(slotNum)
}

function startRenameGroup(group: PhraseGroup) {
  groupMenu.value = null
  renamingGroupId.value = group.id
  renameGroupDraft.value = group.name
  void nextTick(() => {
    renameGroupInputEl.value?.focus()
  })
}

async function submitRenameGroup(id: string) {
  if (renamingGroupId.value !== id) return
  const trimmed = renameGroupDraft.value.trim()
  renamingGroupId.value = ''
  renameGroupDraft.value = ''
  if (!trimmed || !props.api.renamePhraseGroup) return
  try {
    await props.api.renamePhraseGroup(id, trimmed)
    await refreshGroups()
  } catch (err) {
    reportError(err)
  }
}

async function onDeleteGroup(id: string) {
  groupMenu.value = null
  if (groups.value.length <= 1 || !props.api.deletePhraseGroup) return
  try {
    await props.api.deletePhraseGroup(id)
    if (activeGroupId.value === id) {
      activeGroupId.value = ''
    }
    await refreshGroups()
  } catch (err) {
    reportError(err)
  }
}

function onOpenSettingsPhrases() {
  void props.api.openSettingsTab('phrases').catch(reportError)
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
    groupMenu.value = null
    hasCustomPosition.value = true
    void props.api.startPhrasesDrag?.()
  },
  () => onResetPosition(),
)

function onResetPosition() {
  clearDragCandidate()
  if (!props.api.resetPhrasesPosition) return
  void props.api
    .resetPhrasesPosition()
    .then(() => {
      if (unmounted) return
      hasCustomPosition.value = false
      showToast('已恢复默认位置')
    })
    .catch(reportError)
}

async function onRequestAccessibility() {
  try {
    const ok = await props.api.requestAccessibilityPermission()
    if (!unmounted) {
      accessibilityTrusted.value = ok
    }
  } catch (err) {
    reportError(err)
  }
}

function onGlobalKeyDown(e: KeyboardEvent) {
  const composing = e.isComposing || e.keyCode === 229
  const isEnter = e.key === 'Enter' || (composing && (e.code === 'Enter' || e.code === 'NumpadEnter'))
  const textInput = e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement
  if (composing) {
    if (textInput || editingSlot.value !== null || creatingGroup.value || renamingGroupId.value) return
    if (!isEnter && extractDigitSlotNum(e) === null) return
  }

  if (groupMenu.value) {
    if (e.key === 'Escape') {
      e.preventDefault()
      groupMenu.value = null
      return
    }
    if (!['Meta', 'Shift', 'Control', 'Alt', 'CapsLock'].includes(e.key)) {
      groupMenu.value = null
    }
  }

  if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'q') {
    e.preventDefault()
    void props.api.quitApp().catch(reportError)
    return
  }

  if (isPrimaryModifierOnly(e, isWin) && e.key === ',') {
    e.preventDefault()
    onOpenSettingsPhrases()
    return
  }

  // 编辑槽位弹窗态
  if (editingSlot.value !== null) {
    if (e.key === 'Escape') {
      e.preventDefault()
      closeSlotEditor()
      return
    }
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
      e.preventDefault()
      void saveSlotEditor()
      return
    }
    return
  }

  // 顶部分组新建/重命名输入框聚焦时放行原生输入
  if (textInput) {
    return
  }

  // 全文预览态
  if (previewSlotNum.value !== null) {
    if (e.key === 'Escape' || (e.key === ' ' && !e.metaKey && !e.ctrlKey && !e.altKey)) {
      e.preventDefault()
      previewSlotNum.value = null
      return
    }
    if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'e') {
      e.preventDefault()
      openSlotEditor(previewSlotNum.value)
      return
    }
    if (isEnter && !e.metaKey && !e.ctrlKey && !(e.target instanceof HTMLButtonElement)) {
      e.preventDefault()
      if (!e.repeat) void triggerSend(previewSlotNum.value, !e.altKey)
    }
    return
  }

  if (e.key === 'Escape') {
    e.preventDefault()
    pendingSend = null
    void props.api.hidePhrasesPopup?.().catch(reportError)
    return
  }

  // 按住 Control + 1~9 直接切换分组（与 ⇧⌘K / Alt+Shift+K 唤起修饰键及 macOS ⇧⌘3/4/5 截图键零冲突）
  const groupNum = matchesPhraseGroupSwitch(
    e,
    effectiveShortcuts.value.quickPhraseShortcut,
    isWin,
  )
  if (groupNum !== null) {
    e.preventDefault()
    const targetGroup = groups.value[groupNum - 1]
    if (targetGroup) {
      selectGroup(targetGroup.id)
    }
    return
  }

  // Tab / Shift+Tab / [ ] / 左右方向键 / 配置标签切换键：循环切分组
  if (
    (e.key === 'Tab' && !e.metaKey && !e.ctrlKey && !e.altKey) ||
    matchesShortcut(e, effectiveShortcuts.value.prevTabShortcut) ||
    matchesShortcut(e, effectiveShortcuts.value.nextTabShortcut)
  ) {
    e.preventDefault()
    if (matchesShortcut(e, effectiveShortcuts.value.prevTabShortcut)) {
      cycleGroup(-1)
    } else if (matchesShortcut(e, effectiveShortcuts.value.nextTabShortcut)) {
      cycleGroup(1)
    } else {
      cycleGroup(e.shiftKey ? -1 : 1)
    }
    return
  }

  if (
    (e.key === 'ArrowLeft' || e.code === 'BracketLeft') &&
    !e.metaKey &&
    !e.ctrlKey &&
    !e.altKey &&
    !e.shiftKey
  ) {
    e.preventDefault()
    cycleGroup(-1)
    return
  }
  if (
    (e.key === 'ArrowRight' || e.code === 'BracketRight') &&
    !e.metaKey &&
    !e.ctrlKey &&
    !e.altKey &&
    !e.shiftKey
  ) {
    e.preventDefault()
    cycleGroup(1)
    return
  }

  if (e.key === 'ArrowDown') {
    e.preventDefault()
    selectedSlotNum.value = selectedSlotNum.value < 10 ? selectedSlotNum.value + 1 : 1
    return
  }
  if (e.key === 'ArrowUp') {
    e.preventDefault()
    selectedSlotNum.value = selectedSlotNum.value > 1 ? selectedSlotNum.value - 1 : 10
    return
  }

  // ⌘E / Ctrl+E 就地编辑当前高亮槽位
  if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'e') {
    e.preventDefault()
    openSlotEditor(selectedSlotNum.value)
    return
  }

  // Space 预览当前非空槽位（空槽位则直接打开编辑）
  if (e.key === ' ' && !e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey) {
    e.preventDefault()
    const cur = selectedSlot.value
    if (cur && cur.content.trim()) {
      previewSlotNum.value = cur.slotNum
    } else {
      openSlotEditor(selectedSlotNum.value)
    }
    return
  }

  // Enter / Option+Enter 触发当前选中行（忽略长按自动重复）
  if (isEnter && !e.ctrlKey) {
    e.preventDefault()
    if (e.repeat) return
    const cur = selectedSlot.value
    if (activeGroup.value && cur && !cur.content.trim()) {
      openSlotEditor(cur.slotNum)
      return
    }
    const onlyOption = Boolean(e.altKey) && !e.metaKey && !e.shiftKey
    void triggerSend(selectedSlotNum.value, !onlyOption)
    return
  }

  // 数字 1~0：默认粘贴 + 自动回车（兼容未松开 ⌘/⇧ 等唤起修饰键）；单按 Option(Alt) + 1~0：仅粘贴不回车
  const slotAction = resolvePhraseSlotKeyAction(
    e,
    effectiveShortcuts.value.quickPhraseShortcut,
    isWin,
  )
  if (slotAction !== null) {
    e.preventDefault()
    if (e.repeat) return
    void triggerSend(slotAction.slotNum, slotAction.autoSubmit)
  }
}

function closeMenusOnClick() {
  groupMenu.value = null
}

function onWindowBlur() {
  clearDragCandidate()
  pendingSend = null
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onGlobalKeyDown)
  window.addEventListener('click', closeMenusOnClick)
  window.addEventListener('blur', onWindowBlur)

  unsubs.push(
    props.api.onEvent('phrases:shown', (data: any) => {
      if (unmounted) return
      clearDragCandidate()
      if (activeGroup.value) pendingSend = null
      groupMenu.value = null
      previewSlotNum.value = null
      editingSlot.value = null
      selectedSlotNum.value = 1
      if (typeof data?.accessibilityTrusted === 'boolean') {
        accessibilityTrusted.value = data.accessibilityTrusted
      }
      if (typeof data?.customPosition === 'boolean') {
        hasCustomPosition.value = data.customPosition
      }
      void loadPopupGroups().catch(reportError)
    }),
    props.api.onEvent('phrases:hidden', () => {
      if (unmounted) return
      clearDragCandidate()
      pendingSend = null
    }),
    props.api.onEvent('phrases:changed', () => {
      if (unmounted) return
      void refreshGroups().catch(reportError)
    }),
    props.api.onEvent('config:changed', (cfg: AppConfig) => {
      if (unmounted || !cfg) return
      config.value = cfg
      if (typeof cfg.phrasesCustomPos === 'boolean') {
        hasCustomPosition.value = cfg.phrasesCustomPos
      }
    }),
    props.api.onEvent('panel:position-reset', (payload: any) => {
      if (unmounted) return
      if (payload?.panel === 'phrases') {
        hasCustomPosition.value = false
      }
    }),
    props.api.onEvent('app:toast', (t: any) => {
      if (unmounted) return
      if (t?.message) {
        showToast(t.message)
      }
    }),
  )

  try {
    const [cfg, trusted] = await Promise.all([
      props.api.getConfig(),
      props.api.getAccessibilityStatus(),
      loadPopupGroups(),
    ])
    if (unmounted) return
    config.value = cfg
    if (typeof cfg?.phrasesCustomPos === 'boolean') {
      hasCustomPosition.value = cfg.phrasesCustomPos
    }
    accessibilityTrusted.value = trusted
  } catch (err) {
    reportError(err)
  }
})

onUnmounted(() => {
  unmounted = true
  clearDragCandidate()
  groupTabLongPress.cancel()
  slotRowLongPress.cancel()
  pendingSend = null
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('keydown', onGlobalKeyDown)
  window.removeEventListener('click', closeMenusOnClick)
  if (toastTimer) {
    clearTimeout(toastTimer)
    toastTimer = null
  }
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div
    data-testid="phrases-popup-root"
    class="cg-panel-root relative w-screen h-screen flex flex-col overflow-hidden text-neutral-900 dark:text-neutral-100 border border-black/10 dark:border-white/12 select-none"
    :class="isWin ? 'rounded-xl' : 'rounded-2xl'"
    :style="panelAppearanceStyle"
  >
    <!-- 顶部栏：分组胶囊与快捷操作 -->
    <div
      data-testid="phrases-titlebar"
      class="flex items-center justify-between gap-2 px-2.5 py-2 border-b border-black/8 dark:border-white/10 cursor-grab active:cursor-grabbing"
      @mousedown="onDragAreaMouseDown"
      @touchstart="onDragAreaTouchStart"
    >
      <div class="flex items-center gap-1 min-w-0 flex-1 overflow-x-auto no-scrollbar">
        <div
          data-testid="phrases-drag-handle"
          title="按住拖动浮窗（双击恢复默认位置）"
          class="flex items-center justify-center px-1 py-1 rounded text-neutral-400 hover:text-neutral-600 dark:text-neutral-500 dark:hover:text-neutral-300 shrink-0 cursor-grab active:cursor-grabbing"
          @dblclick.stop="onDragHandleDblClick"
          @touchstart="onDragHandleTouchStart"
          @touchend="onDragHandleTouchEnd"
          @touchcancel="onDragHandleTouchCancel"
        >
          <svg class="w-3 h-3" viewBox="0 0 12 12" fill="currentColor" aria-hidden="true">
            <circle cx="4" cy="2.5" r="1" />
            <circle cx="8" cy="2.5" r="1" />
            <circle cx="4" cy="6" r="1" />
            <circle cx="8" cy="6" r="1" />
            <circle cx="4" cy="9.5" r="1" />
            <circle cx="8" cy="9.5" r="1" />
          </svg>
        </div>

        <span class="shrink-0 text-amber-500 font-semibold text-xs flex items-center gap-1 pr-1">
          <span>⚡</span>
          <span>短语</span>
        </span>

        <template v-for="(grp, gIdx) in groups" :key="grp.id">
          <form
            v-if="renamingGroupId === grp.id"
            class="inline-flex shrink-0"
            @submit.prevent="submitRenameGroup(grp.id)"
          >
            <input
              :ref="(el) => { renameGroupInputEl = el as HTMLInputElement | null }"
              v-model="renameGroupDraft"
              autofocus
              spellcheck="false"
              class="w-24 px-1.5 py-0.5 text-xs rounded border border-blue-500 bg-white dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none"
              @blur="submitRenameGroup(grp.id)"
              @keydown.esc.stop.prevent="renamingGroupId = ''"
            />
          </form>
          <button
            v-else
            type="button"
            :data-testid="`phrase-group-tab-${gIdx + 1}`"
            class="px-2 py-0.5 rounded-md text-xs whitespace-nowrap transition-colors shrink-0 inline-flex items-center gap-1"
            :class="
              activeGroup?.id === grp.id
                ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium'
                : 'text-neutral-600 dark:text-neutral-400 hover:bg-black/5 dark:hover:bg-white/8'
            "
            @mousedown.prevent
            @click="selectGroup(grp.id)"
            @touchstart.stop="groupTabLongPress.onTouchStart($event, grp)"
            @touchmove="groupTabLongPress.onTouchMove"
            @touchend="groupTabLongPress.onTouchEnd"
            @touchcancel="groupTabLongPress.onTouchCancel"
            @contextmenu.prevent.stop="openGroupContextMenu(grp, $event)"
          >
            <span v-if="gIdx < 9" class="text-[10px] opacity-60 font-mono">
              {{ isWin ? `^${gIdx + 1}` : `⌃${gIdx + 1}` }}
            </span>
            <span>{{ grp.name }}</span>
          </button>
        </template>

        <form v-if="creatingGroup" class="inline-flex shrink-0" @submit.prevent="submitCreateGroup">
          <input
            ref="createGroupInputEl"
            v-model="newGroupName"
            autofocus
            placeholder="分组名称"
            spellcheck="false"
            class="w-20 px-1.5 py-0.5 text-xs rounded border border-blue-500 bg-white dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none"
            @blur="submitCreateGroup"
            @keydown.esc.stop.prevent="creatingGroup = false; newGroupName = ''"
          />
        </form>
        <button
          v-else
          type="button"
          data-testid="phrase-group-add-btn"
          title="新建快捷短语分组"
          class="px-1.5 py-0.5 rounded-md text-xs text-neutral-500 hover:bg-black/5 dark:hover:bg-white/8 shrink-0"
          @mousedown.prevent
          @click="startCreateGroup"
        >
          +
        </button>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <button
          v-if="hasCustomPosition"
          type="button"
          data-testid="phrases-reset-pos-btn"
          title="恢复默认唤起位置（也可双击左上角拖拽手柄）"
          class="px-1.5 py-0.5 rounded-md text-xs text-neutral-500 hover:text-neutral-800 dark:text-neutral-400 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10 cursor-pointer"
          @mousedown.prevent
          @click="onResetPosition"
        >
          ↺
        </button>
        <button
          type="button"
          data-testid="phrase-edit-selected-btn"
          :title="isWin ? '编辑当前槽位 (Ctrl+E)' : '编辑当前槽位 (⌘E)'"
          class="p-1 rounded-md text-xs text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10"
          @mousedown.prevent
          @click="openSlotEditor(selectedSlotNum)"
        >
          ✏️
        </button>
        <button
          type="button"
          data-testid="phrase-open-settings-btn"
          title="管理全部快捷短语"
          class="p-1 rounded-md text-xs text-neutral-500 hover:bg-black/5 dark:hover:bg-white/10"
          @mousedown.prevent
          @click="onOpenSettingsPhrases"
        >
          ⚙️
        </button>
      </div>
    </div>

    <!-- 分组右键菜单 -->
    <div
      v-if="groupMenu"
      class="fixed z-50 w-28 py-1 rounded-lg shadow-lg border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-800 text-xs"
      :style="{ left: `${groupMenu.x}px`, top: `${groupMenu.y}px` }"
      @click.stop
    >
      <button
        type="button"
        class="w-full px-3 py-1 text-left hover:bg-blue-500 hover:text-white"
        @click="startRenameGroup(groupMenu.group)"
      >
        重命名分组
      </button>
      <button
        v-if="groups.length > 1"
        type="button"
        class="w-full px-3 py-1 text-left text-red-600 hover:bg-red-500 hover:text-white"
        @click="onDeleteGroup(groupMenu.group.id)"
      >
        删除分组
      </button>
    </div>

    <!-- 固定 1~0 共 10 个槽位列表（一屏无滚动完整显示） -->
    <div class="flex-1 min-h-0 flex flex-col justify-between gap-1 px-2.5 py-2">
      <div
        v-for="slot in normalizedSlots"
        :key="slot.slotNum"
        :data-testid="`phrase-slot-${slot.slotNum}`"
        class="group relative flex-1 min-h-0 flex items-center gap-2.5 px-2.5 rounded-lg border transition-all cursor-pointer"
        :class="[
          selectedSlotNum === slot.slotNum
            ? 'border-blue-500 ring-1 ring-blue-500/35 cg-panel-card'
            : slot.content.trim()
              ? 'border-black/6 dark:border-white/8 cg-panel-card-muted hover:border-black/15 dark:hover:border-white/20'
              : 'border-dashed border-black/10 dark:border-white/10 bg-black/[0.02] dark:bg-white/[0.02] hover:border-blue-400/50',
        ]"
        @mouseenter="selectedSlotNum = slot.slotNum"
        @click="onRowClick(slot, $event)"
        @touchstart="slotRowLongPress.onTouchStart($event, slot.slotNum)"
        @touchmove="slotRowLongPress.onTouchMove"
        @touchend="slotRowLongPress.onTouchEnd"
        @touchcancel="slotRowLongPress.onTouchCancel"
        @contextmenu.prevent="onSlotContextMenu(slot.slotNum)"
      >
        <span
          class="w-5 h-5 rounded-md text-[11px] font-mono font-semibold flex items-center justify-center shrink-0 border"
          :class="
            selectedSlotNum === slot.slotNum
              ? 'bg-blue-600 text-white border-blue-600'
              : slot.content.trim()
                ? 'bg-neutral-100 dark:bg-neutral-700 text-neutral-700 dark:text-neutral-200 border-black/10 dark:border-white/10'
                : 'bg-transparent text-neutral-400 dark:text-neutral-500 border-black/10 dark:border-white/10'
          "
        >
          {{ formatKeycap(slot.slotNum) }}
        </span>

        <div v-if="slot.content.trim()" class="flex-1 min-w-0 flex items-center gap-1.5 text-xs">
          <span
            v-if="slot.title"
            class="shrink-0 max-w-[116px] truncate font-medium text-neutral-900 dark:text-neutral-100"
          >
            {{ slot.title }}
          </span>
          <span v-if="slot.title" class="text-neutral-300 dark:text-neutral-600 shrink-0">·</span>
          <span class="truncate text-neutral-600 dark:text-neutral-300">
            {{ slot.content.replace(/\s+/g, ' ').trim() }}
          </span>
        </div>

        <div v-else class="flex-1 min-w-0 text-xs text-neutral-400 dark:text-neutral-500 truncate">
          — 空槽位（点击或按 {{ isWin ? 'Ctrl+E' : '⌘E' }} 添加）
        </div>

        <div class="shrink-0 flex items-center gap-1">
          <button
            type="button"
            :data-testid="`phrase-slot-edit-${slot.slotNum}`"
            title="编辑此槽位"
            class="opacity-0 group-hover:opacity-100 [@media(hover:none),(pointer:coarse)]:opacity-85 px-1.5 py-0.5 rounded text-[11px] text-neutral-500 hover:text-blue-600 dark:hover:text-blue-400 hover:bg-black/5 dark:hover:bg-white/10 transition-opacity"
            @mousedown.prevent
            @touchstart.stop
            @click.stop="openSlotEditor(slot.slotNum)"
          >
            ✎
          </button>
          <span
            v-if="slot.content.trim()"
            class="text-[10px] font-mono text-neutral-400 dark:text-neutral-500"
            :title="isWin ? '默认粘贴并回车提交（按住 Alt 仅粘贴）' : '默认粘贴并回车提交（按住 ⌥ 仅粘贴）'"
          >
            ⏎
          </span>
        </div>
      </div>
    </div>

    <!-- 提示吐司 -->
    <div
      v-if="toastMessage"
      data-testid="phrases-toast"
      class="mx-3 mb-1.5 px-2.5 py-1 text-[11px] rounded-lg bg-neutral-800/90 dark:bg-neutral-700 text-white truncate"
    >
      {{ toastMessage }}
    </div>

    <!-- 底部操作提示栏 -->
    <div
      data-testid="phrases-statusbar"
      class="px-3 py-1.5 border-t border-black/8 dark:border-white/10 flex items-center justify-between gap-2 text-[10.5px] text-neutral-500 cursor-grab active:cursor-grabbing"
      @mousedown="onDragAreaMouseDown"
      @touchstart="onDragAreaTouchStart"
    >
      <span class="truncate">
        {{
          !accessibilityTrusted
            ? '选择短语后，请在原窗口手动粘贴'
            : isWin
            ? '1-0 发送 · Alt+数字 仅粘贴 · Tab/[ ]/Ctrl+1-9 切组 · Space 预览'
            : '1-0 发送 · ⌥+数字 仅粘贴 · Tab/[ ]/⌃1-9 切组 · Space 预览'
        }}
      </span>
      <button
        v-if="!accessibilityTrusted"
        type="button"
        class="shrink-0 text-blue-600 dark:text-blue-400 hover:underline"
        @mousedown.prevent
        @click="onRequestAccessibility"
      >
        开启粘贴权限
      </button>
    </div>

    <!-- 全文预览遮罩 -->
    <div
      v-if="previewSlot"
      data-testid="phrase-preview-modal"
      class="cg-panel-overlay absolute inset-0 z-30 flex flex-col p-3.5"
    >
      <div class="flex items-center justify-between pb-2 border-b border-black/10 dark:border-white/10">
        <div class="text-xs font-semibold truncate">
          [{{ formatKeycap(previewSlot.slotNum) }}] {{ previewSlot.title || '快捷短语预览' }}
        </div>
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            class="px-2 py-0.5 text-xs rounded bg-blue-500/15 text-blue-600 dark:text-blue-400"
            @click="openSlotEditor(previewSlot.slotNum)"
          >
            编辑
          </button>
          <button
            type="button"
            class="px-1.5 py-0.5 text-xs text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200"
            @click="previewSlotNum = null"
          >
            ✕
          </button>
        </div>
      </div>
      <pre
        class="flex-1 overflow-y-auto my-2.5 text-xs font-mono leading-relaxed whitespace-pre-wrap break-all select-text text-neutral-800 dark:text-neutral-100"
      >{{ previewSlot.content }}</pre>
      <div class="pt-2 border-t border-black/10 dark:border-white/10 flex items-center justify-between gap-2 text-[11px] text-neutral-400">
        <span>{{ previewSlot.content.length }} 字符</span>
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            data-testid="phrase-preview-paste-btn"
            class="px-2 py-0.5 rounded bg-neutral-200 dark:bg-neutral-700 text-neutral-700 dark:text-neutral-200 hover:bg-neutral-300 dark:hover:bg-neutral-600 transition-colors"
            @click="triggerSend(previewSlot.slotNum, false)"
          >
            仅粘贴 ({{ isWin ? 'Alt+Enter' : '⌥↩' }})
          </button>
          <button
            type="button"
            data-testid="phrase-preview-send-btn"
            class="px-2.5 py-0.5 rounded bg-blue-600 hover:bg-blue-500 text-white font-medium transition-colors"
            @click="triggerSend(previewSlot.slotNum, true)"
          >
            发送 ({{ isWin ? 'Enter' : '↩' }})
          </button>
        </div>
      </div>
    </div>

    <!-- 槽位就地编辑遮罩 -->
    <div
      v-if="editingSlot"
      data-testid="phrase-slot-editor"
      class="cg-panel-overlay absolute inset-0 z-40 flex flex-col p-3.5"
    >
      <div class="flex items-center justify-between pb-2 border-b border-black/10 dark:border-white/10">
        <div class="text-xs font-semibold">
          编辑槽位 [{{ formatKeycap(editingSlot.slotNum) }}] · {{ groups.find(g => g.id === editingSlot?.groupId)?.name }}
        </div>
        <div class="flex items-center gap-1.5">
          <button
            v-if="editingSlot.content.trim()"
            type="button"
            data-testid="phrase-editor-clear"
            class="px-2 py-0.5 text-xs rounded text-red-600 hover:bg-red-500/10"
            @click="clearCurrentEditingSlot"
          >
            清空
          </button>
          <button
            type="button"
            class="px-2 py-0.5 text-xs rounded bg-neutral-200 dark:bg-neutral-700"
            @click="closeSlotEditor"
          >
            取消
          </button>
          <button
            type="button"
            data-testid="phrase-editor-save"
            class="px-2.5 py-0.5 text-xs rounded bg-blue-600 text-white font-medium"
            @click="saveSlotEditor"
          >
            保存 ({{ isWin ? 'Ctrl+Enter' : '⌘↩' }})
          </button>
        </div>
      </div>

      <div class="mt-2.5 space-y-2 flex-1 flex flex-col min-h-0">
        <input
          v-model="editTitle"
          data-testid="phrase-editor-title"
          type="text"
          maxlength="32"
          placeholder="短标题 / 备注（可选，例如：继续执行、Code Review）"
          spellcheck="false"
          class="w-full px-2.5 py-1.5 text-xs rounded-lg border border-black/15 dark:border-white/15 bg-neutral-50 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none focus:border-blue-500"
        />
        <textarea
          ref="editContentEl"
          v-model="editContent"
          data-testid="phrase-editor-content"
          placeholder="输入预设短语或 Vibe Prompt 内容..."
          spellcheck="false"
          class="flex-1 w-full p-2.5 text-xs font-mono rounded-lg border border-black/15 dark:border-white/15 bg-neutral-50 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none focus:border-blue-500 resize-none"
        />
      </div>
    </div>
  </div>
</template>
