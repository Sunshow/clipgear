<script setup lang="ts">
import { ref } from 'vue'
import { isDesktopCtrlPlatform } from '../utils/shortcuts'

defineProps<{
  modelValue: string
  paused: boolean
  pinned?: boolean
  phrasesHint?: string
  scratchpadHint?: string
  screenshotEnabled?: boolean
  screenshotHint?: string
  colorPickerEnabled?: boolean
  colorPickerHint?: string
  keepAwakeEnabled?: boolean
  keepAwakeActive?: boolean
  keepAwakeHint?: string
}>()

const isWin = isDesktopCtrlPlatform()

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
  (e: 'resume'): void
  (e: 'togglePin'): void
  (e: 'openPhrases'): void
  (e: 'openScratchpad'): void
  (e: 'startScreenshot'): void
  (e: 'startColorPicker'): void
  (e: 'toggleKeepAwake'): void
  (e: 'openSettings'): void
  (e: 'dragMouseDown', ev: MouseEvent): void
  (e: 'dragTouchStart', ev: TouchEvent): void
  (e: 'handleTouchStart', ev: TouchEvent): void
  (e: 'handleTouchEnd', ev: TouchEvent): void
  (e: 'handleTouchCancel'): void
  (e: 'resetPosition'): void
}>()

const inputEl = ref<HTMLInputElement | null>(null)
defineExpose({
  focus: () => inputEl.value?.focus(),
  blur: () => inputEl.value?.blur(),
  isFocused: () => document.activeElement === inputEl.value,
})
</script>

<template>
  <div
    data-testid="popup-titlebar"
    class="flex items-center gap-1.5 px-2.5 pt-2.5 pb-2 border-b border-black/8 dark:border-white/10 select-none cursor-grab active:cursor-grabbing"
    @mousedown="emit('dragMouseDown', $event)"
    @touchstart="emit('dragTouchStart', $event)"
  >
    <div
      data-testid="popup-drag-handle"
      title="按住拖动浮窗（双击恢复默认位置）"
      class="flex items-center justify-center px-1 py-1 rounded text-neutral-400 hover:text-neutral-600 dark:text-neutral-500 dark:hover:text-neutral-300 shrink-0 cursor-grab active:cursor-grabbing"
      @dblclick.stop="emit('resetPosition')"
      @touchstart="emit('handleTouchStart', $event)"
      @touchend="emit('handleTouchEnd', $event)"
      @touchcancel="emit('handleTouchCancel')"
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

    <div class="relative flex-1 min-w-0">
      <span class="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-xs text-neutral-400">🔍</span>
      <input
        ref="inputEl"
        type="text"
        :value="modelValue"
        placeholder="Type to Search..."
        spellcheck="false"
        autocorrect="off"
        autocapitalize="off"
        autocomplete="off"
        class="w-full pl-7 pr-6 py-1.5 text-xs rounded-lg bg-black/5 dark:bg-white/10 text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400 focus:outline-none focus:ring-1 focus:ring-blue-500 cursor-text"
        @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
      />
      <button
        v-if="modelValue"
        type="button"
        class="absolute right-2 top-1/2 -translate-y-1/2 text-[11px] text-neutral-400 hover:text-neutral-600 cursor-pointer"
        @mousedown.prevent
        @click="emit('update:modelValue', '')"
      >
        ✕
      </button>
    </div>

    <button
      v-if="paused"
      type="button"
      title="点击恢复剪贴板记录"
      class="px-2 py-1 text-[11px] font-medium rounded-md bg-amber-500/15 text-amber-600 dark:text-amber-400"
      @mousedown.prevent
      @click="emit('resume')"
    >
      已暂停
    </button>

    <button
      type="button"
      data-testid="popup-phrases-btn"
      :title="phrasesHint || '快捷短语'"
      class="p-1.5 rounded-lg text-neutral-500 hover:text-amber-600 dark:hover:text-amber-400 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
      @mousedown.prevent
      @click="emit('openPhrases')"
    >
      <svg
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="M9.2 1.8 3.6 9h4.1l-.9 5.2L12.4 7H8.3l.9-5.2Z" />
      </svg>
    </button>

    <button
      type="button"
      data-testid="popup-scratchpad-btn"
      :title="scratchpadHint || '随手记'"
      class="p-1.5 rounded-lg text-neutral-500 hover:text-blue-600 dark:hover:text-blue-400 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
      @mousedown.prevent
      @click="emit('openScratchpad')"
    >
      <svg
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="M3.2 2.2h6.9l2.7 2.7v8.9a1 1 0 0 1-1 1H3.2a1 1 0 0 1-1-1V3.2a1 1 0 0 1 1-1Z" />
        <path d="M9.8 2.2V5h2.8" />
        <path d="M5 8.2h6M5 11h4.2" />
      </svg>
    </button>

    <button
      v-if="screenshotEnabled"
      type="button"
      data-testid="popup-screenshot-btn"
      :title="screenshotHint || '截图'"
      class="p-1.5 rounded-lg text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
      @mousedown.prevent
      @click="emit('startScreenshot')"
    >
      <svg
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="M4 1.8v9.2a1 1 0 0 0 1 1h9.2" />
        <path d="M1.8 4H11a1 1 0 0 1 1 1v9.2" />
      </svg>
    </button>

    <button
      v-if="colorPickerEnabled"
      type="button"
      data-testid="popup-color-picker-btn"
      :title="colorPickerHint || '屏幕取色'"
      class="p-1.5 rounded-lg text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
      @mousedown.prevent
      @click="emit('startColorPicker')"
    >
      <svg
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="m10.2 3.2 2.6 2.6" />
        <path d="m11.5 1.9 2.6 2.6a1.2 1.2 0 0 1 0 1.7l-1.5 1.5-2.8-2.8 1.5-1.5a1.2 1.2 0 0 1 1.7 0Z" />
        <path d="M9.8 4.9 3.4 11.3l-.9 2.2 2.2-.9 6.4-6.4" />
      </svg>
    </button>

    <button
      v-if="keepAwakeEnabled"
      type="button"
      data-testid="popup-keep-awake-btn"
      :aria-pressed="Boolean(keepAwakeActive)"
      :title="keepAwakeHint || (keepAwakeActive ? '正在阻止休眠（点击关闭）' : '开启阻止休眠')"
      class="p-1.5 rounded-lg transition-colors"
      :class="
        keepAwakeActive
          ? 'bg-amber-500/15 text-amber-600 dark:text-amber-400 hover:bg-amber-500/25'
          : 'text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10'
      "
      @mousedown.prevent
      @click="emit('toggleKeepAwake')"
    >
      <svg
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path v-if="keepAwakeActive" d="M5.2 2.2v1.9M8.3 2.2v1.9" />
        <path d="M3 6.2h7.5v3.5A3.3 3.3 0 0 1 7.2 13H6.3A3.3 3.3 0 0 1 3 9.7V6.2Z" />
        <path d="M10.5 7.2h1.1a1.6 1.6 0 0 1 0 3.2h-1.1" />
      </svg>
    </button>

    <button
      type="button"
      :title="isWin ? '偏好设置 (Ctrl+,)' : '偏好设置 (⌘,)'"
      class="p-1.5 rounded-lg text-neutral-500 hover:bg-black/5 dark:hover:bg-white/10"
      @mousedown.prevent
      @click="emit('openSettings')"
    >
      ⚙️
    </button>

    <button
      type="button"
      data-testid="popup-pin-btn"
      :aria-pressed="Boolean(pinned)"
      :title="
        pinned
          ? '已钉住置顶（切换应用不自动消失，便于复制对比；点击恢复失焦自动收起）'
          : '钉住窗口（切换应用不自动消失，便于复制对比；可拖动到任意位置）'
      "
      class="p-1.5 rounded-lg transition-colors cursor-pointer"
      :class="
        pinned
          ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 hover:bg-blue-500/25'
          : 'text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10'
      "
      @mousedown.prevent
      @click="emit('togglePin')"
    >
      <svg
        class="w-3.5 h-3.5 transition-transform"
        :class="pinned ? '' : 'rotate-45'"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path
          d="M5.2 2.2h5.6l-.7 3.8 2.1 2v1.3H3.8V8l2.1-2-.7-3.8Z"
          :fill="pinned ? 'currentColor' : 'none'"
        />
        <path d="M8 9.3v4.5" />
      </svg>
    </button>
  </div>
</template>
