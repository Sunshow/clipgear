<script setup lang="ts">
import { computed } from 'vue'
import type { BackendAPI } from './api/bridge'
import ColorPickerView from './views/ColorPickerView.vue'
import PhrasesView from './views/PhrasesView.vue'
import PopupView from './views/PopupView.vue'
import ScratchpadView from './views/ScratchpadView.vue'
import ScreenshotView from './views/ScreenshotView.vue'
import SettingsView from './views/SettingsView.vue'

const props = defineProps<{ api?: BackendAPI }>()

const viewMode = computed(() => {
  const params = new URLSearchParams(window.location.search)
  const v = params.get('view')
  if (v === 'settings') return 'settings'
  if (v === 'screenshot') return 'screenshot'
  if (v === 'colorpicker') return 'colorpicker'
  if (v === 'phrases') return 'phrases'
  if (v === 'scratchpad') return 'scratchpad'
  return 'popup'
})
</script>

<template>
  <SettingsView v-if="viewMode === 'settings'" v-bind="props.api ? { api: props.api } : {}" />
  <ScreenshotView
    v-else-if="viewMode === 'screenshot'"
    v-bind="props.api ? { api: props.api } : {}"
  />
  <ColorPickerView
    v-else-if="viewMode === 'colorpicker'"
    v-bind="props.api ? { api: props.api } : {}"
  />
  <PhrasesView v-else-if="viewMode === 'phrases'" v-bind="props.api ? { api: props.api } : {}" />
  <ScratchpadView
    v-else-if="viewMode === 'scratchpad'"
    v-bind="props.api ? { api: props.api } : {}"
  />
  <PopupView v-else v-bind="props.api ? { api: props.api } : {}" />
</template>
