<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useTheme } from '../composables/useTheme'
import { usePanelAppearance } from '../composables/usePanelAppearance'
import { useWindowDrag } from '../composables/useWindowDrag'
import {
  detectHostPlatform,
  isDesktopCtrlPlatform,
  isPrimaryModifierOnly,
  matchesShortcut,
  withDefaultShortcuts,
} from '../utils/shortcuts'
import type { AppConfig, ScratchNote } from '../types/models'

const LAST_NOTE_STORAGE_KEY = 'clipgear:lastScratchNoteId'
const AUTOSAVE_DEBOUNCE_MS = 320

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const hostPlatform = detectHostPlatform()
const isWin = isDesktopCtrlPlatform()

const config = ref<AppConfig | null>(null)
const notes = ref<ScratchNote[]>([])
const activeNoteId = ref('')
const draftTitle = ref('')
const draftContent = ref('')
const isDirty = ref(false)
const saving = ref(false)
const pinned = ref(false)
const hasCustomPosition = ref(false)
const statusNotice = ref('')
const errorMessage = ref('')

const editorEl = ref<HTMLTextAreaElement | null>(null)
const titleInputEl = ref<HTMLInputElement | null>(null)

let saveTimer: ReturnType<typeof setTimeout> | null = null
let noticeTimer: ReturnType<typeof setTimeout> | null = null
let loadSeq = 0
let unmounted = false

const themeMode = computed(() => config.value?.theme ?? 'system')
useTheme(themeMode)
const panelAppearanceStyle = usePanelAppearance(
  () => config.value?.scratchpadOpacity,
  () => config.value?.scratchpadFontScale,
)

const effectiveShortcuts = computed(() => withDefaultShortcuts(config.value ?? {}, hostPlatform))

const activeNote = computed<ScratchNote | null>(() => {
  if (!notes.value.length) return null
  return notes.value.find((n) => n.id === activeNoteId.value) ?? notes.value[0]
})

const charCount = computed(() => Array.from(draftContent.value).length)
const lineCount = computed(() => {
  if (!draftContent.value) return 1
  return draftContent.value.split('\n').length
})

const saveStatusLabel = computed(() => {
  if (statusNotice.value) return statusNotice.value
  if (saving.value) return '正在保存...'
  if (isDirty.value) return '待自动保存...'
  return '已自动保存'
})

function flashNotice(msg: string) {
  if (unmounted) return
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  statusNotice.value = msg
  if (msg) {
    noticeTimer = setTimeout(() => {
      noticeTimer = null
      statusNotice.value = ''
    }, 1800)
  }
}

function reportError(err: unknown) {
  if (unmounted) return
  errorMessage.value = err instanceof Error ? err.message : String(err)
}

function clearSaveTimer() {
  if (saveTimer) {
    clearTimeout(saveTimer)
    saveTimer = null
  }
}

function rememberActiveNote(id: string) {
  try {
    if (id) {
      window.localStorage?.setItem(LAST_NOTE_STORAGE_KEY, id)
    }
  } catch {
    // 忽略沙箱存储限制
  }
}

function readRememberedNoteId(): string {
  try {
    return window.localStorage?.getItem(LAST_NOTE_STORAGE_KEY) || ''
  } catch {
    return ''
  }
}

function syncDraftFromActiveNote() {
  const n = activeNote.value
  if (!n) {
    draftTitle.value = ''
    draftContent.value = ''
    isDirty.value = false
    return
  }
  activeNoteId.value = n.id
  draftTitle.value = n.title
  draftContent.value = n.content
  isDirty.value = false
  rememberActiveNote(n.id)
}

async function flushPendingSave(): Promise<void> {
  clearSaveTimer()
  const targetId = activeNoteId.value
  if (!isDirty.value || !targetId || !props.api.updateScratchNote) {
    return
  }
  const titleToSave = draftTitle.value
  const contentToSave = draftContent.value
  isDirty.value = false
  saving.value = true
  errorMessage.value = ''
  try {
    const updated = await props.api.updateScratchNote(targetId, titleToSave, contentToSave)
    if (!unmounted && updated) {
      const idx = notes.value.findIndex((n) => n.id === updated.id)
      if (idx !== -1) {
        notes.value[idx] = updated
      }
      if (activeNoteId.value === updated.id && !isDirty.value) {
        draftTitle.value = updated.title
      }
    }
  } catch (err) {
    if (!unmounted && activeNoteId.value === targetId) {
      isDirty.value = true
    }
    reportError(err)
  } finally {
    if (!unmounted) {
      saving.value = false
    }
  }
}

function scheduleAutoSave() {
  isDirty.value = true
  errorMessage.value = ''
  clearSaveTimer()
  saveTimer = setTimeout(() => {
    saveTimer = null
    void flushPendingSave()
  }, AUTOSAVE_DEBOUNCE_MS)
}

async function loadNotes(preserveDirtyDraft = false) {
  if (!props.api.listScratchNotes) return
  const seq = ++loadSeq
  try {
    const list = await props.api.listScratchNotes()
    if (unmounted || seq !== loadSeq) return
    notes.value = Array.isArray(list) ? list : []
    if (!notes.value.length) {
      activeNoteId.value = ''
      draftTitle.value = ''
      draftContent.value = ''
      isDirty.value = false
      return
    }

    const curId = activeNoteId.value || readRememberedNoteId()
    const matched = notes.value.find((n) => n.id === curId) ?? notes.value[0]
    const stayingOnDirtyNote = preserveDirtyDraft && isDirty.value && matched.id === activeNoteId.value
    activeNoteId.value = matched.id
    rememberActiveNote(matched.id)
    if (!stayingOnDirtyNote) {
      draftTitle.value = matched.title
      draftContent.value = matched.content
      isDirty.value = false
    }
  } catch (err) {
    reportError(err)
  }
}

async function switchNote(nextId: string) {
  if (!nextId || nextId === activeNoteId.value) {
    editorEl.value?.focus()
    return
  }
  await flushPendingSave()
  activeNoteId.value = nextId
  syncDraftFromActiveNote()
  await nextTick()
  editorEl.value?.focus()
}

function cycleNote(dir: number) {
  if (notes.value.length <= 1) return
  const idx = notes.value.findIndex((n) => n.id === activeNoteId.value)
  const cur = idx === -1 ? 0 : idx
  const nextIdx = (cur + dir + notes.value.length) % notes.value.length
  void switchNote(notes.value[nextIdx].id)
}

async function onCreateNote() {
  if (!props.api.createScratchNote) return
  await flushPendingSave()
  try {
    const created = await props.api.createScratchNote('', '')
    if (unmounted || !created) return
    notes.value = [...notes.value, created]
    activeNoteId.value = created.id
    syncDraftFromActiveNote()
    await nextTick()
    editorEl.value?.focus()
  } catch (err) {
    reportError(err)
  }
}

async function onDeleteActiveNote() {
  const cur = activeNote.value
  if (!cur) return
  clearSaveTimer()
  isDirty.value = false

  // 若只剩唯一一页，一键清空内容即可
  if (notes.value.length <= 1) {
    if (!draftContent.value && cur.title === '随手记') return
    draftTitle.value = '随手记'
    draftContent.value = ''
    isDirty.value = true
    await flushPendingSave()
    flashNotice('已清空便签')
    editorEl.value?.focus()
    return
  }

  if (!props.api.deleteScratchNote) return
  const curIdx = notes.value.findIndex((n) => n.id === cur.id)
  try {
    await props.api.deleteScratchNote(cur.id)
    await loadNotes(false)
    if (!unmounted && notes.value.length > 0) {
      const targetIdx = Math.min(Math.max(0, curIdx), notes.value.length - 1)
      activeNoteId.value = notes.value[targetIdx].id
      syncDraftFromActiveNote()
      await nextTick()
      editorEl.value?.focus()
    }
  } catch (err) {
    reportError(err)
  }
}

async function onMoveActiveNote(delta: -1 | 1) {
  if (!props.api.reorderScratchNotes || notes.value.length <= 1) return
  const idx = notes.value.findIndex((n) => n.id === activeNoteId.value)
  if (idx === -1) return
  const nextIdx = idx + delta
  if (nextIdx < 0 || nextIdx >= notes.value.length) return
  await flushPendingSave()
  const reordered = [...notes.value]
  const [moved] = reordered.splice(idx, 1)
  reordered.splice(nextIdx, 0, moved)
  notes.value = reordered
  try {
    await props.api.reorderScratchNotes(reordered.map((n) => n.id))
  } catch (err) {
    reportError(err)
    await loadNotes(false)
  }
}

async function onCopyContent() {
  const el = editorEl.value
  let targetText = draftContent.value
  let isSelection = false
  if (el && el.selectionStart !== el.selectionEnd) {
    const sel = draftContent.value.slice(el.selectionStart, el.selectionEnd)
    if (sel) {
      targetText = sel
      isSelection = true
    }
  }
  if (!targetText) return
  try {
    if (props.api.copyScratchText) {
      await props.api.copyScratchText(targetText)
    } else if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(targetText)
    }
    flashNotice(isSelection ? '已复制选中文本' : '已复制全文')
  } catch (err) {
    reportError(err)
  }
}

function togglePin() {
  pinned.value = !pinned.value
  void props.api.setScratchpadPinned?.(pinned.value)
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
    hasCustomPosition.value = true
    void props.api.startScratchpadDrag?.()
  },
  () => onResetPosition(),
)

function onResetPosition() {
  clearDragCandidate()
  if (!props.api.resetScratchpadPosition) return
  void props.api.resetScratchpadPosition().then(() => {
    if (unmounted) return
    hasCustomPosition.value = false
    flashNotice('已恢复默认位置')
  })
}

async function closeScratchpad() {
  await flushPendingSave()
  pinned.value = false
  void props.api.hideScratchpadPopup?.()
}

function onTitleEnter(e: KeyboardEvent) {
  e.preventDefault()
  void flushPendingSave()
  editorEl.value?.focus()
}

function onKeyDown(e: KeyboardEvent) {
  if (e.isComposing) return

  if (e.key === 'Escape') {
    e.preventDefault()
    void closeScratchpad()
    return
  }

  if (isPrimaryModifierOnly(e, isWin)) {
    const k = e.key.toLowerCase()
    if (k === 's') {
      e.preventDefault()
      void flushPendingSave().then(() => flashNotice('已保存'))
      return
    }
    if (k === 'n') {
      e.preventDefault()
      void onCreateNote()
      return
    }
    if (k === 'w') {
      e.preventDefault()
      void onDeleteActiveNote()
      return
    }
    if (k === 'q') {
      e.preventDefault()
      void flushPendingSave().finally(() => {
        void props.api.quitApp()
      })
      return
    }
    if (e.key === ',') {
      e.preventDefault()
      void flushPendingSave().finally(() => {
        void props.api.openSettingsWindow()
      })
      return
    }
    if (e.key >= '1' && e.key <= '9') {
      const idx = Number(e.key) - 1
      if (idx < notes.value.length) {
        e.preventDefault()
        void switchNote(notes.value[idx].id)
      }
      return
    }
  }

  const shortcuts = effectiveShortcuts.value
  if (matchesShortcut(e, shortcuts.prevTabShortcut)) {
    e.preventDefault()
    cycleNote(-1)
    return
  }
  if (matchesShortcut(e, shortcuts.nextTabShortcut)) {
    e.preventDefault()
    cycleNote(1)
    return
  }
  if (e.ctrlKey && !e.metaKey && !e.altKey && e.key === 'Tab') {
    e.preventDefault()
    cycleNote(e.shiftKey ? -1 : 1)
  }
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onKeyDown)
  unsubs.push(
    props.api.onEvent('config:changed', (nextCfg: AppConfig) => {
      if (nextCfg) {
        config.value = nextCfg
        if (typeof nextCfg.scratchpadCustomPos === 'boolean') {
          hasCustomPosition.value = nextCfg.scratchpadCustomPos
        }
      }
    }),
  )
  unsubs.push(
    props.api.onEvent('panel:position-reset', (payload: any) => {
      if (payload?.panel === 'scratchpad') {
        hasCustomPosition.value = false
      }
    }),
  )
  unsubs.push(
    props.api.onEvent('scratchpad:shown', (payload: any) => {
      if (payload && typeof payload.pinned === 'boolean') {
        pinned.value = payload.pinned
      }
      if (payload && typeof payload.customPosition === 'boolean') {
        hasCustomPosition.value = payload.customPosition
      }
      void loadNotes(true).then(() => {
        void nextTick(() => editorEl.value?.focus())
      })
    }),
  )
  unsubs.push(
    props.api.onEvent('scratchpad:hidden', () => {
      clearDragCandidate()
      pinned.value = false
      void flushPendingSave()
    }),
  )
  unsubs.push(
    props.api.onEvent('scratchpad:changed', (payload: any) => {
      if (payload?.reason === 'synced') {
        void loadNotes(true)
      }
    }),
  )

  try {
    config.value = await props.api.getConfig()
    if (typeof config.value?.scratchpadCustomPos === 'boolean') {
      hasCustomPosition.value = config.value.scratchpadCustomPos
    }
  } catch {
    // 忽略配置读取异常
  }
  await loadNotes(false)
  await nextTick()
  editorEl.value?.focus()
})

onUnmounted(() => {
  unmounted = true
  clearDragCandidate()
  window.removeEventListener('keydown', onKeyDown)
  if (isDirty.value) {
    void flushPendingSave()
  }
  clearSaveTimer()
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div
    data-testid="scratchpad-root"
    class="cg-panel-root relative w-screen h-screen flex flex-col overflow-hidden text-neutral-900 dark:text-neutral-100 border border-black/10 dark:border-white/12"
    :class="isWin ? 'rounded-xl' : 'rounded-2xl'"
    :style="panelAppearanceStyle"
  >
    <!-- 顶部多便签标签栏与控制按钮 -->
    <div
      data-testid="scratchpad-titlebar"
      class="flex items-center justify-between gap-1.5 px-2.5 pt-2 pb-1.5 border-b border-black/8 dark:border-white/10 select-none cursor-grab active:cursor-grabbing"
      @mousedown="onDragAreaMouseDown"
      @touchstart="onDragAreaTouchStart"
    >
      <div class="flex items-center gap-1 min-w-0 flex-1 overflow-x-auto no-scrollbar">
        <div
          data-testid="scratchpad-drag-handle"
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

        <button
          v-for="(note, idx) in notes"
          :key="note.id"
          type="button"
          :data-testid="`scratchpad-tab-${idx}`"
          :title="note.title"
          class="max-w-[132px] px-2.5 py-1 rounded-lg text-xs truncate transition-colors shrink-0 cursor-pointer"
          :class="
            note.id === activeNoteId
              ? 'cg-panel-card text-blue-600 dark:text-blue-400 font-semibold shadow-xs border border-black/8 dark:border-white/10'
              : 'text-neutral-600 dark:text-neutral-400 hover:bg-black/5 dark:hover:bg-white/10'
          "
          @click="switchNote(note.id)"
        >
          {{ note.id === activeNoteId ? draftTitle || note.title : note.title }}
        </button>

        <button
          type="button"
          data-testid="scratchpad-add-btn"
          :title="isWin ? '新建便签页 (Ctrl+N)' : '新建便签页 (⌘N)'"
          class="px-2 py-1 rounded-lg text-xs text-neutral-500 hover:text-blue-600 dark:hover:text-blue-400 hover:bg-black/5 dark:hover:bg-white/10 shrink-0 cursor-pointer"
          @click="onCreateNote"
        >
          ＋
        </button>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <button
          v-if="hasCustomPosition"
          type="button"
          data-testid="scratchpad-reset-pos-btn"
          title="恢复默认唤起位置（也可双击左上角拖拽手柄）"
          class="px-1.5 py-1 rounded-lg text-xs text-neutral-500 hover:text-neutral-800 dark:text-neutral-400 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10 transition-colors cursor-pointer"
          @click="onResetPosition"
        >
          ↺
        </button>
        <button
          type="button"
          data-testid="scratchpad-pin-btn"
          :aria-pressed="pinned"
          :title="
            pinned
              ? '已钉住置顶（可拖动到任意位置，点击恢复失焦自动收起）'
              : '钉住窗口（点击外部不自动收起，可拖动到任意位置）'
          "
          class="px-1.5 py-1 rounded-lg text-xs transition-colors cursor-pointer"
          :class="
            pinned
              ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 hover:bg-blue-500/25'
              : 'text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10'
          "
          @click="togglePin"
        >
          📌
        </button>
        <button
          type="button"
          data-testid="scratchpad-close-btn"
          title="保存并收起 (Esc)"
          class="px-1.5 py-1 rounded-lg text-xs text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10 cursor-pointer"
          @click="closeScratchpad"
        >
          ✕
        </button>
      </div>
    </div>

    <!-- 标题与快捷操作栏 -->
    <div class="cg-panel-subbar flex items-center justify-between gap-2 px-3 py-1.5 border-b border-black/6 dark:border-white/8">
      <input
        ref="titleInputEl"
        v-model="draftTitle"
        data-testid="scratchpad-title-input"
        type="text"
        maxlength="80"
        placeholder="便签标题..."
        spellcheck="false"
        autocorrect="off"
        autocapitalize="off"
        autocomplete="off"
        class="flex-1 min-w-0 bg-transparent text-xs font-semibold text-neutral-800 dark:text-neutral-100 placeholder:text-neutral-400 focus:outline-none"
        @input="scheduleAutoSave"
        @blur="flushPendingSave"
        @keydown.enter="onTitleEnter"
      />

      <div class="flex items-center gap-1 shrink-0 text-[11px]">
        <template v-if="notes.length > 1">
          <button
            type="button"
            data-testid="scratchpad-move-left-btn"
            title="左移当前便签页"
            class="px-1.5 py-0.5 rounded text-neutral-500 hover:bg-black/6 dark:hover:bg-white/10 cursor-pointer"
            @click="onMoveActiveNote(-1)"
          >
            ←
          </button>
          <button
            type="button"
            data-testid="scratchpad-move-right-btn"
            title="右移当前便签页"
            class="px-1.5 py-0.5 rounded text-neutral-500 hover:bg-black/6 dark:hover:bg-white/10 cursor-pointer"
            @click="onMoveActiveNote(1)"
          >
            →
          </button>
        </template>
        <button
          type="button"
          data-testid="scratchpad-copy-btn"
          :disabled="!draftContent"
          title="复制选中文本或全文（不重复污染剪贴板历史）"
          class="px-2 py-0.5 rounded bg-blue-500/14 text-blue-600 dark:text-blue-400 hover:bg-blue-500/24 disabled:opacity-40 disabled:pointer-events-none cursor-pointer"
          @mousedown.prevent
          @click="onCopyContent"
        >
          复制
        </button>
        <button
          type="button"
          data-testid="scratchpad-delete-btn"
          :title="
            notes.length > 1
              ? isWin
                ? '删除当前便签页 (Ctrl+W)'
                : '删除当前便签页 (⌘W)'
              : '清空当前便签内容'
          "
          class="px-2 py-0.5 rounded text-neutral-500 hover:text-red-600 dark:hover:text-red-400 hover:bg-red-500/12 cursor-pointer"
          @click="onDeleteActiveNote"
        >
          {{ notes.length > 1 ? '删除页' : '清空' }}
        </button>
      </div>
    </div>

    <!-- 错误提示 -->
    <div
      v-if="errorMessage"
      data-testid="scratchpad-error"
      class="px-3 py-1 bg-red-500/15 text-red-700 dark:text-red-300 text-[11px] truncate"
    >
      {{ errorMessage }}
    </div>

    <!-- 主文本编辑区 -->
    <div class="flex-1 min-h-0 p-2.5">
      <textarea
        ref="editorEl"
        v-model="draftContent"
        data-testid="scratchpad-editor"
        placeholder="随手记录临时草稿、待办清单、代码片段或拼凑文本（自动保存，开启云同步后双端加密实时同步）..."
        spellcheck="false"
        autocorrect="off"
        autocapitalize="off"
        autocomplete="off"
        class="cg-panel-card w-full h-full p-2.5 rounded-xl border border-black/8 dark:border-white/10 text-xs font-mono leading-relaxed text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400 focus:outline-none focus:ring-1 focus:ring-blue-500 resize-none select-text"
        @input="scheduleAutoSave"
        @blur="flushPendingSave"
      />
    </div>

    <!-- 底部状态栏 -->
    <div
      data-testid="scratchpad-statusbar"
      class="px-3 py-1.5 border-t border-black/8 dark:border-white/10 flex items-center justify-between text-[11px] text-neutral-500 dark:text-neutral-400 select-none cursor-grab active:cursor-grabbing"
      @mousedown="onDragAreaMouseDown"
      @touchstart="onDragAreaTouchStart"
    >
      <span data-testid="scratchpad-stats">{{ charCount }} 字符 · {{ lineCount }} 行</span>
      <span
        data-testid="scratchpad-save-status"
        :class="statusNotice ? 'text-emerald-600 dark:text-emerald-400 font-medium' : ''"
      >
        {{ saveStatusLabel }}
      </span>
    </div>
  </div>
</template>
