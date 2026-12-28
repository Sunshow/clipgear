<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import {
  formatShortcutDisplay,
  getSpecialShortcutPresetGroups,
  hasSidedModifiers,
  isPopupScopedShortcutField,
  toGenericShortcut,
  type HostPlatform,
  type ShortcutField,
} from '../utils/shortcuts'

const props = defineProps<{
  field: ShortcutField
  value: string
  platform: HostPlatform
  isRecording: boolean
  recordingHint?: string
}>()

const emit = defineEmits<{
  (e: 'toggle-record', field: ShortcutField): void
  (e: 'select-shortcut', field: ShortcutField, value: string): void
  (e: 'clear-shortcut', field: ShortcutField): void
}>()

const menuOpen = ref(false)
const rootEl = ref<HTMLElement | null>(null)

const isPopupScoped = computed(() => isPopupScopedShortcutField(props.field))

const presetGroups = computed(() =>
  isPopupScoped.value ? [] : getSpecialShortcutPresetGroups(props.platform),
)

const hasSided = computed(() => hasSidedModifiers(props.value))
const genericAlternative = computed(() => (hasSided.value ? toGenericShortcut(props.value) : ''))
const genericDisplay = computed(() =>
  genericAlternative.value ? formatShortcutDisplay(genericAlternative.value, props.platform) : '',
)

const showPresetTrigger = computed(() => presetGroups.value.length > 0 || hasSided.value)

const buttonDisplay = computed(() => {
  if (props.isRecording) {
    return props.recordingHint || '请按下组合键...'
  }
  return formatShortcutDisplay(props.value, props.platform) || '未设置'
})

function toggleMenu() {
  menuOpen.value = !menuOpen.value
}

function pickShortcut(val: string) {
  menuOpen.value = false
  emit('select-shortcut', props.field, val)
}

function onClickRecord() {
  menuOpen.value = false
  emit('toggle-record', props.field)
}

function onDocPointerDown(ev: MouseEvent) {
  if (!menuOpen.value) return
  const el = rootEl.value
  if (el && ev.target instanceof Node && !el.contains(ev.target)) {
    menuOpen.value = false
  }
}

function onDocKeyDown(ev: KeyboardEvent) {
  if (menuOpen.value && ev.key === 'Escape') {
    ev.stopPropagation()
    menuOpen.value = false
  }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocPointerDown)
  document.addEventListener('keydown', onDocKeyDown)
})

onUnmounted(() => {
  document.removeEventListener('mousedown', onDocPointerDown)
  document.removeEventListener('keydown', onDocKeyDown)
})
</script>

<template>
  <div ref="rootEl" class="relative flex items-center gap-1 shrink-0">
    <div class="inline-flex items-stretch">
      <button
        type="button"
        :data-testid="`shortcut-record-${field}`"
        :title="value || '未设置'"
        class="min-w-[84px] px-2.5 py-1 border font-mono text-center transition-colors"
        :class="[
          showPresetTrigger ? 'rounded-l-lg' : 'rounded-lg',
          isRecording
            ? 'border-blue-500 bg-blue-500/10 text-blue-600 dark:text-blue-400'
            : 'border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 hover:border-black/30 dark:hover:border-white/30',
        ]"
        @click="onClickRecord"
      >
        {{ buttonDisplay }}
      </button>
      <button
        v-if="showPresetTrigger"
        type="button"
        :data-testid="`shortcut-preset-btn-${field}`"
        title="选择双击修饰键 / Fn 预设或切换左右区分"
        class="px-1.5 py-1 rounded-r-lg border border-l-0 transition-colors text-[10px]"
        :class="
          menuOpen
            ? 'border-blue-500 bg-blue-500/10 text-blue-600 dark:text-blue-400'
            : 'border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200 hover:bg-black/5 dark:hover:bg-white/10'
        "
        @click.stop="toggleMenu"
      >
        ▾
      </button>
    </div>

    <button
      v-if="value && !isRecording"
      type="button"
      :data-testid="`shortcut-clear-${field}`"
      title="清除快捷键"
      class="px-1.5 py-1 rounded-md text-neutral-400 hover:text-red-500 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
      @click="emit('clear-shortcut', field)"
    >
      ✕
    </button>

    <!-- 快捷预设与左右切换下拉菜单 -->
    <div
      v-if="menuOpen"
      :data-testid="`shortcut-preset-menu-${field}`"
      class="absolute right-0 top-full mt-1 z-40 w-52 max-h-64 overflow-y-auto rounded-xl border border-black/12 dark:border-white/15 bg-white dark:bg-neutral-800 shadow-xl py-1 text-[11px]"
    >
      <div
        v-if="hasSided && genericAlternative"
        class="px-1.5 pb-1 mb-1 border-b border-black/8 dark:border-white/10"
      >
        <button
          type="button"
          :data-testid="`shortcut-relax-side-${field}`"
          class="w-full px-2 py-1.5 rounded-lg text-left flex items-center justify-between gap-2 text-blue-600 dark:text-blue-400 hover:bg-blue-500/10 transition-colors"
          @click="pickShortcut(genericAlternative)"
        >
          <span>切换为不区分左右</span>
          <span class="font-mono">{{ genericDisplay }}</span>
        </button>
      </div>

      <div
        v-for="(group, gIdx) in presetGroups"
        :key="group.id"
        :class="gIdx > 0 ? 'mt-1 pt-1 border-t border-black/6 dark:border-white/8' : ''"
      >
        <div class="px-3 py-0.5 text-[10px] font-medium text-neutral-400 dark:text-neutral-500">
          {{ group.title }}
        </div>
        <button
          v-for="opt in group.items"
          :key="opt.value"
          type="button"
          :data-testid="`shortcut-preset-opt-${field}-${opt.value}`"
          class="w-full px-3 py-1 text-left flex items-center justify-between gap-2 transition-colors"
          :class="
            value === opt.value
              ? 'bg-blue-500/12 text-blue-600 dark:text-blue-400 font-medium'
              : 'hover:bg-black/5 dark:hover:bg-white/10 text-neutral-700 dark:text-neutral-200'
          "
          @click="pickShortcut(opt.value)"
        >
          <span>{{ opt.label }}</span>
          <span v-if="value === opt.value" class="text-[10px]">✓</span>
        </button>
      </div>
    </div>
  </div>
</template>
