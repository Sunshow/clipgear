<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import type { ClipItemDetail } from '../types/models'

const props = defineProps<{
  detail: ClipItemDetail
  editing: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'startEdit'): void
  (e: 'cancelEdit'): void
  (e: 'saveEdit', newText: string): void
}>()

const contentEl = ref<HTMLDivElement | null>(null)
const textareaEl = ref<HTMLTextAreaElement | null>(null)
const draftText = ref(props.detail.plainText)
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
  (d) => {
    draftText.value = d.plainText
  },
)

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
</script>

<template>
  <div class="absolute inset-0 z-30 flex flex-col bg-white/96 dark:bg-neutral-900/96 backdrop-blur-md p-3.5">
    <div class="flex items-center justify-between pb-2 border-b border-black/10 dark:border-white/10">
      <div class="text-xs font-semibold text-neutral-700 dark:text-neutral-200 truncate">
        {{ detail.sourceAppName || '剪贴板详情' }}
      </div>
      <div class="flex items-center gap-1.5">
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
          v-for="f in detail.files"
          :key="f.path"
          class="p-2 rounded-lg border border-black/8 dark:border-white/10 flex items-center justify-between gap-2"
        >
          <span class="truncate font-mono" :class="!f.exists ? 'line-through opacity-50' : ''">
            {{ f.path }}
          </span>
          <span
            v-if="!f.exists"
            class="shrink-0 px-1.5 py-0.5 text-[10px] rounded bg-red-500/15 text-red-600 dark:text-red-400"
          >
            文件已移除
          </span>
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
          {{ meta.width }} × {{ meta.height }} px
        </template>
        <template v-else>{{ detail.charCount }} 字符</template>
        · {{ (detail.byteSize / 1024).toFixed(1) }} KB
      </span>
      <span>复制 {{ detail.copyCount }} 次</span>
    </div>
  </div>
</template>
