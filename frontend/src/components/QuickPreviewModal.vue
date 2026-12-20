<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import type { ClipItemDetail } from '../types/models'
import { detectHostPlatform, isDesktopCtrlPlatform } from '../utils/shortcuts'

const hostPlatform = detectHostPlatform()
const isWin = isDesktopCtrlPlatform()
const revealInFolderLabel =
  hostPlatform === 'windows'
    ? '在资源管理器中显示'
    : hostPlatform === 'linux'
      ? '在文件管理器中显示'
      : '在 Finder 中显示'

const props = defineProps<{
  detail: ClipItemDetail
  editing: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'paste', mode: 'original' | 'plaintext'): void
  (e: 'startEdit'): void
  (e: 'cancelEdit'): void
  (e: 'saveEdit', newText: string): void
  (e: 'toggleFavorite'): void
  (e: 'saveNote', note: string): void
  (e: 'saveAs'): void
  (e: 'openItem', fileIndex?: number): void
  (e: 'revealItem', fileIndex?: number): void
}>()

const contentEl = ref<HTMLDivElement | null>(null)
const textareaEl = ref<HTMLTextAreaElement | null>(null)
const noteInputEl = ref<HTMLInputElement | null>(null)
const draftText = ref(props.detail.plainText)
const editingNote = ref(false)
const draftNote = ref(props.detail.note ?? '')
let previousActiveElement: HTMLElement | null = null

onMounted(() => {
  previousActiveElement =
    document.activeElement instanceof HTMLElement && document.activeElement !== document.body
      ? document.activeElement
      : null
  if (props.editing) {
    textareaEl.value?.focus()
  } else {
    contentEl.value?.focus()
  }
})

onUnmounted(() => {
  if (previousActiveElement?.isConnected) {
    previousActiveElement.focus()
  }
  previousActiveElement = null
})

watch(
  () => props.detail,
  (d, prev) => {
    draftText.value = d.plainText
    if (!editingNote.value || d.id !== prev?.id) {
      draftNote.value = d.note ?? ''
    }
    if (d.id !== prev?.id) {
      editingNote.value = false
    }
  },
)

function startNoteEdit() {
  draftNote.value = props.detail.note ?? ''
  editingNote.value = true
  void nextTick(() => {
    noteInputEl.value?.focus()
  })
}

function cancelNoteEdit() {
  editingNote.value = false
  draftNote.value = props.detail.note ?? ''
  void nextTick(() => {
    contentEl.value?.focus()
  })
}

function submitNoteEdit() {
  const next = draftNote.value.trim()
  editingNote.value = false
  emit('saveNote', next)
  void nextTick(() => {
    contentEl.value?.focus()
  })
}

watch(
  () => props.editing,
  (isEditing) => {
    draftText.value = props.detail.plainText
    void nextTick(() => {
      if (isEditing) {
        textareaEl.value?.focus()
      } else {
        contentEl.value?.focus()
      }
    })
  },
)

const meta = computed<Record<string, any>>(() => {
  try {
    return JSON.parse(props.detail.previewMeta || '{}')
  } catch {
    return {}
  }
})

const canEdit = computed(() =>
  ['text', 'richtext', 'link', 'color'].includes(props.detail.primaryType),
)

const canOpenLink = computed(() => props.detail.primaryType === 'link')

const canSaveAs = computed(() => {
  if (props.detail.primaryType === 'image') {
    return true
  }
  if (props.detail.primaryType === 'file') {
    if (meta.value.fileSync) return true
    return Boolean(props.detail.files?.some((f) => f.exists || f.synced))
  }
  return false
})

const canRevealFiles = computed(() => props.detail.primaryType === 'file' && canSaveAs.value)

function formatBytes(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

const totalFileBytes = computed(() => {
  if (typeof meta.value.totalBytes === 'number' && meta.value.totalBytes > 0) {
    return meta.value.totalBytes
  }
  return props.detail.byteSize
})
</script>

<template>
  <div class="cg-panel-overlay absolute inset-0 z-30 flex flex-col p-3.5">
    <div class="flex items-center justify-between gap-2 pb-2 border-b border-black/10 dark:border-white/10">
      <div class="text-xs font-semibold text-neutral-700 dark:text-neutral-200 truncate">
        {{ detail.sourceAppName || '剪贴板详情' }}
      </div>
      <div class="flex items-center gap-1.5 shrink-0">
        <button
          v-if="!editing"
          type="button"
          data-testid="preview-paste-btn"
          :title="isWin ? '原格式粘贴 (Enter)' : '原格式粘贴 (↩)'"
          class="px-2 py-0.5 text-xs rounded bg-blue-600 hover:bg-blue-500 text-white font-medium transition-colors"
          @click="emit('paste', 'original')"
        >
          粘贴
        </button>
        <button
          v-if="!editing"
          type="button"
          data-testid="preview-favorite-btn"
          :title="isWin ? '收藏 / 取消收藏 (Ctrl+D)' : '收藏 / 取消收藏 (⌘D)'"
          class="px-2 py-0.5 text-xs rounded transition-colors"
          :class="
            detail.isFavorite
              ? 'bg-amber-500/18 text-amber-700 dark:text-amber-400 font-medium hover:bg-amber-500/28'
              : 'bg-neutral-500/12 text-neutral-700 dark:text-neutral-200 hover:bg-neutral-500/22'
          "
          @click="emit('toggleFavorite')"
        >
          {{ detail.isFavorite ? '★ 已收藏' : '☆ 收藏' }}
        </button>
        <button
          v-if="!editing && !editingNote"
          type="button"
          data-testid="preview-edit-note-btn"
          class="px-2 py-0.5 text-xs rounded bg-neutral-500/12 text-neutral-700 dark:text-neutral-200 hover:bg-neutral-500/22"
          @click="startNoteEdit"
        >
          {{ detail.note ? '编辑备注' : '添加备注' }}
        </button>
        <button
          v-if="canOpenLink && !editing"
          type="button"
          data-testid="preview-open-link-btn"
          class="px-2 py-0.5 text-xs rounded bg-blue-500/15 text-blue-600 dark:text-blue-400 hover:bg-blue-500/25"
          @click="emit('openItem', -1)"
        >
          在浏览器中打开
        </button>
        <button
          v-if="canRevealFiles && !editing"
          type="button"
          data-testid="preview-reveal-btn"
          class="px-2 py-0.5 text-xs rounded bg-neutral-500/12 text-neutral-700 dark:text-neutral-200 hover:bg-neutral-500/22"
          @click="emit('revealItem', -1)"
        >
          {{ revealInFolderLabel }}
        </button>
        <button
          v-if="canSaveAs && !editing"
          type="button"
          data-testid="preview-save-as-btn"
          class="px-2 py-0.5 text-xs rounded bg-blue-500/15 text-blue-600 dark:text-blue-400 hover:bg-blue-500/25"
          @click="emit('saveAs')"
        >
          另存为...
        </button>
        <button
          v-if="canEdit && !editing"
          type="button"
          class="px-2 py-0.5 text-xs rounded bg-blue-500/15 text-blue-600 dark:text-blue-400"
          @click="emit('startEdit')"
        >
          编辑文本
        </button>
        <template v-if="editing">
          <button
            type="button"
            class="px-2 py-0.5 text-xs rounded bg-neutral-200 dark:bg-neutral-700"
            @click="emit('cancelEdit')"
          >
            取消
          </button>
          <button
            type="button"
            class="px-2 py-0.5 text-xs rounded bg-blue-600 text-white"
            @click="emit('saveEdit', draftText)"
          >
            保存
          </button>
        </template>
        <button
          type="button"
          class="px-1.5 py-0.5 text-xs text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200"
          @click="emit('close')"
        >
          ✕
        </button>
      </div>
    </div>

    <form
      v-if="editingNote"
      data-testid="preview-note-editor"
      class="mt-2 flex items-center gap-1.5"
      @submit.prevent="submitNoteEdit"
    >
      <input
        ref="noteInputEl"
        v-model="draftNote"
        data-testid="preview-note-input"
        type="text"
        maxlength="1000"
        placeholder="输入备注信息（留空保存即可清除）..."
        spellcheck="false"
        autocorrect="off"
        autocapitalize="off"
        autocomplete="off"
        class="flex-1 min-w-0 px-2.5 py-1 text-xs rounded-lg border border-blue-500 bg-neutral-50 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none select-text"
        @keydown.esc.stop.prevent="cancelNoteEdit"
      />
      <button
        type="button"
        data-testid="preview-note-cancel-btn"
        class="px-2 py-1 text-xs rounded-lg bg-neutral-200 dark:bg-neutral-700 shrink-0"
        @click="cancelNoteEdit"
      >
        取消
      </button>
      <button
        type="submit"
        data-testid="preview-note-save-btn"
        class="px-2.5 py-1 text-xs rounded-lg bg-blue-600 text-white font-medium shrink-0"
      >
        保存
      </button>
    </form>

    <div
      v-else-if="detail.note"
      data-testid="preview-note-box"
      class="mt-2 px-2.5 py-1.5 rounded-lg border border-amber-500/25 bg-amber-500/10 text-xs text-neutral-800 dark:text-neutral-100 flex items-start justify-between gap-2"
    >
      <div class="min-w-0 flex-1 whitespace-pre-wrap break-all select-text">
        <span class="font-medium text-amber-700 dark:text-amber-400 mr-1">备注：</span>{{ detail.note }}
      </div>
      <button
        v-if="!editing"
        type="button"
        data-testid="preview-note-inline-edit-btn"
        class="shrink-0 text-[11px] text-amber-700 dark:text-amber-400 hover:underline"
        @click="startNoteEdit"
      >
        修改
      </button>
    </div>

    <div ref="contentEl" tabindex="-1" class="flex-1 overflow-y-auto my-2.5 focus:outline-none">
      <textarea
        v-if="editing"
        ref="textareaEl"
        v-model="draftText"
        autofocus
        spellcheck="false"
        autocorrect="off"
        autocapitalize="off"
        autocomplete="off"
        class="w-full h-full p-2.5 text-xs font-mono rounded-lg border border-blue-500 bg-neutral-50 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none resize-none"
      />

      <div v-else-if="detail.primaryType === 'image'" class="flex items-center justify-center h-full">
        <img
          v-if="meta.blobHash"
          :src="`/local-assets/blob/${meta.blobHash}`"
          class="max-w-full max-h-full rounded-lg object-contain shadow"
          alt="full preview"
        />
      </div>

      <ul v-else-if="detail.primaryType === 'file' && detail.files?.length" class="space-y-1.5 text-xs">
        <li
          v-for="(f, idx) in detail.files"
          :key="`${f.path || f.name}-${idx}`"
          class="p-2 rounded-lg border border-black/8 dark:border-white/10 flex items-center justify-between gap-2"
        >
          <span
            class="truncate font-mono"
            :class="!f.exists && !f.synced ? 'line-through opacity-50' : ''"
          >
            {{ f.path || f.name }}
          </span>
          <div class="shrink-0 flex items-center gap-1.5">
            <span v-if="f.byteSize && f.byteSize > 0 && !f.isDir" class="text-[10px] opacity-55">
              {{ formatBytes(f.byteSize) }}
            </span>
            <span
              v-if="!f.exists && !f.synced"
              class="px-1.5 py-0.5 text-[10px] rounded bg-red-500/15 text-red-600 dark:text-red-400"
            >
              文件已移除
            </span>
            <span
              v-else-if="f.synced && !f.cached && !f.exists"
              class="px-1.5 py-0.5 text-[10px] rounded bg-blue-500/15 text-blue-600 dark:text-blue-400"
            >
              云端按需下载
            </span>
            <span
              v-else-if="f.synced && f.cached && (!f.exists || f.path === f.name)"
              class="px-1.5 py-0.5 text-[10px] rounded bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
            >
              已缓存可粘贴
            </span>
            <span
              v-else-if="f.exists && f.synced"
              class="px-1.5 py-0.5 text-[10px] rounded bg-blue-500/12 text-blue-600 dark:text-blue-400"
            >
              已同步
            </span>
            <template v-if="f.exists || f.synced">
              <button
                type="button"
                data-testid="preview-file-open-btn"
                class="px-1.5 py-0.5 text-[10px] rounded bg-blue-500/15 text-blue-600 dark:text-blue-400 hover:bg-blue-500/25"
                @click="emit('openItem', idx)"
              >
                打开
              </button>
              <button
                type="button"
                data-testid="preview-file-reveal-btn"
                :title="revealInFolderLabel"
                class="px-1.5 py-0.5 text-[10px] rounded bg-neutral-500/12 text-neutral-700 dark:text-neutral-300 hover:bg-neutral-500/22"
                @click="emit('revealItem', idx)"
              >
                定位
              </button>
            </template>
          </div>
        </li>
      </ul>

      <pre
        v-else
        class="text-xs font-mono leading-relaxed whitespace-pre-wrap break-all select-text text-neutral-800 dark:text-neutral-100"
      >{{ detail.plainText }}</pre>
    </div>

    <div class="pt-2 border-t border-black/10 dark:border-white/10 flex justify-between text-[11px] text-neutral-400">
      <span>
        <template v-if="detail.primaryType === 'image'">
          {{ meta.width }} × {{ meta.height }} px · {{ formatBytes(detail.byteSize) }}
        </template>
        <template v-else-if="detail.primaryType === 'file'">
          {{ detail.files?.length || meta.count || 1 }} 个项目 · {{ formatBytes(totalFileBytes) }}
        </template>
        <template v-else>
          {{ detail.charCount }} 字符 · {{ (detail.byteSize / 1024).toFixed(1) }} KB
        </template>
      </span>
      <span>复制 {{ detail.copyCount }} 次</span>
    </div>
  </div>
</template>
