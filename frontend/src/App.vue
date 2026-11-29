<script setup lang="ts">
import { computed } from 'vue'
import type { BackendAPI } from './api/bridge'
import PopupView from './views/PopupView.vue'
import SettingsView from './views/SettingsView.vue'

const props = defineProps<{ api?: BackendAPI }>()

const viewMode = computed(() => {
  const params = new URLSearchParams(window.location.search)
  return params.get('view') === 'settings' ? 'settings' : 'popup'
})
</script>

<template>
  <SettingsView v-if="viewMode === 'settings'" v-bind="props.api ? { api: props.api } : {}" />
  <PopupView v-else v-bind="props.api ? { api: props.api } : {}" />
</template>
