<script setup lang="ts">
import { ref, watch } from 'vue'

const props = defineProps<{
  modelValue: string
  placeholder?: string
  inputTestId?: string
  wrapperClass?: string
  resetMaskKey?: number
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
}>()

const revealed = ref(false)

watch(
  () => props.modelValue,
  (next, prev) => {
    if (prev && !next) {
      revealed.value = false
    }
  },
)

watch(
  () => props.resetMaskKey,
  () => {
    revealed.value = false
  },
)
</script>

<template>
  <div class="relative" :class="wrapperClass || 'w-full'">
    <input
      :value="modelValue"
      :data-testid="inputTestId"
      :type="revealed ? 'text' : 'password'"
      :placeholder="placeholder"
      spellcheck="false"
      autocorrect="off"
      autocapitalize="off"
      autocomplete="off"
      class="w-full pl-2.5 pr-8 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 select-text"
      @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
    />
    <button
      type="button"
      tabindex="-1"
      :data-testid="inputTestId ? `${inputTestId}-toggle` : undefined"
      :title="revealed ? '隐藏密码' : '显示密码'"
      :aria-label="revealed ? '隐藏密码' : '显示密码'"
      class="absolute right-1.5 top-1/2 -translate-y-1/2 p-1 rounded text-neutral-400 hover:text-neutral-700 dark:hover:text-neutral-200 transition-colors"
      @mousedown.prevent
      @click="revealed = !revealed"
    >
      <!-- 已显示明文：眼睛斜杠（点击隐藏） -->
      <svg
        v-if="revealed"
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.4"
      >
        <path
          d="M2.2 2.2 13.8 13.8M6.5 6.6a2 2 0 0 0 2.9 2.9M4.2 4.4C2.8 5.3 1.8 6.7 1.3 8c1.1 2.7 3.7 4.5 6.7 4.5 1.3 0 2.6-.4 3.7-1.1M6.6 3.6c.4-.1.9-.1 1.4-.1 3 0 5.6 1.8 6.7 4.5-.4 1-1.1 1.9-1.9 2.7"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </svg>
      <!-- 默认掩码：眼睛图标（点击显示） -->
      <svg
        v-else
        class="w-3.5 h-3.5"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.4"
      >
        <path
          d="M1.3 8c1.1-2.7 3.7-4.5 6.7-4.5S13.6 5.3 14.7 8c-1.1 2.7-3.7 4.5-6.7 4.5S2.4 10.7 1.3 8Z"
          stroke-linejoin="round"
        />
        <circle cx="8" cy="8" r="2.1" />
      </svg>
    </button>
  </div>
</template>
