<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { isWindowsPlatform } from '../utils/shortcuts'
import type { PhraseGroup, PhraseSlot } from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const emit = defineEmits<{
  (e: 'notice', msg: string): void
  (e: 'error', err: unknown): void
}>()

const isWin = isWindowsPlatform()

const groups = ref<PhraseGroup[]>([])
const activeGroupId = ref('')
const newGroupName = ref('')
const creatingGroup = ref(false)
const renamingGroup = ref(false)
const renameDraft = ref('')

const editingSlotNum = ref<number | null>(null)
const editTitle = ref('')
const editContent = ref('')

let unmounted = false

function makeEmptySlots(groupId: string): PhraseSlot[] {
  return Array.from({ length: 10 }, (_, i) => ({
    groupId,
    slotNum: i + 1,
    title: '',
    content: '',
    updatedAt: 0,
  }))
}

const activeGroupIndex = computed(() => {
  if (!groups.value.length) return -1
  const idx = groups.value.findIndex((g) => g.id === activeGroupId.value)
  return idx === -1 ? 0 : idx
})

const activeGroup = computed<PhraseGroup | null>(() => {
  const idx = activeGroupIndex.value
  return idx >= 0 ? groups.value[idx] : null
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

function formatKeycap(slotNum: number): string {
  return slotNum === 10 ? '0' : String(slotNum)
}

async function loadGroups() {
  if (!props.api.listPhraseGroups) return
  const loaded = await props.api.listPhraseGroups()
  if (unmounted) return
  groups.value = Array.isArray(loaded) ? loaded : []
  if (groups.value.length && !groups.value.some((g) => g.id === activeGroupId.value)) {
    activeGroupId.value = groups.value[0].id
  }
}

function selectGroup(id: string) {
  activeGroupId.value = id
  renamingGroup.value = false
  editingSlotNum.value = null
}

async function onCreateGroup() {
  const trimmed = newGroupName.value.trim()
  if (!trimmed || !props.api.createPhraseGroup) return
  try {
    const created = await props.api.createPhraseGroup(trimmed)
    creatingGroup.value = false
    newGroupName.value = ''
    await loadGroups()
    if (created?.id) {
      activeGroupId.value = created.id
    }
    emit('notice', '已新建短语分组')
  } catch (err) {
    emit('error', err)
  }
}

function startRename() {
  if (!activeGroup.value) return
  renameDraft.value = activeGroup.value.name
  renamingGroup.value = true
}

async function onSubmitRename() {
  const grp = activeGroup.value
  const trimmed = renameDraft.value.trim()
  renamingGroup.value = false
  if (!grp || !trimmed || trimmed === grp.name || !props.api.renamePhraseGroup) return
  try {
    await props.api.renamePhraseGroup(grp.id, trimmed)
    await loadGroups()
    emit('notice', '已重命名分组')
  } catch (err) {
    emit('error', err)
  }
}

async function moveActiveGroup(delta: -1 | 1) {
  const idx = activeGroupIndex.value
  const targetIdx = idx + delta
  if (idx < 0 || targetIdx < 0 || targetIdx >= groups.value.length || !props.api.reorderPhraseGroups) {
    return
  }
  const ids = groups.value.map((g) => g.id)
  const [moved] = ids.splice(idx, 1)
  ids.splice(targetIdx, 0, moved)
  try {
    await props.api.reorderPhraseGroups(ids)
    await loadGroups()
  } catch (err) {
    emit('error', err)
  }
}

async function onDeleteActiveGroup() {
  const grp = activeGroup.value
  if (!grp || groups.value.length <= 1 || !props.api.deletePhraseGroup) return
  try {
    await props.api.deletePhraseGroup(grp.id)
    activeGroupId.value = ''
    editingSlotNum.value = null
    await loadGroups()
    emit('notice', '已删除短语分组')
  } catch (err) {
    emit('error', err)
  }
}

function startEditSlot(slot: PhraseSlot) {
  editingSlotNum.value = slot.slotNum
  editTitle.value = slot.title || ''
  editContent.value = slot.content || ''
}

async function onSaveSlot() {
  const grp = activeGroup.value
  const slotNum = editingSlotNum.value
  if (!grp || slotNum === null) return
  try {
    if (!editContent.value.trim()) {
      await props.api.clearPhraseSlot?.(grp.id, slotNum)
    } else {
      await props.api.upsertPhraseSlot?.(grp.id, slotNum, editTitle.value.trim(), editContent.value)
    }
    editingSlotNum.value = null
    await loadGroups()
    emit('notice', '已保存快捷短语')
  } catch (err) {
    emit('error', err)
  }
}

async function onClearSlot(slotNum: number) {
  const grp = activeGroup.value
  if (!grp || !props.api.clearPhraseSlot) return
  try {
    await props.api.clearPhraseSlot(grp.id, slotNum)
    if (editingSlotNum.value === slotNum) {
      editingSlotNum.value = null
    }
    await loadGroups()
  } catch (err) {
    emit('error', err)
  }
}

async function onMoveSlot(slotNum: number, delta: -1 | 1) {
  const grp = activeGroup.value
  const target = slotNum + delta
  if (!grp || target < 1 || target > 10 || !props.api.swapPhraseSlots) return
  try {
    await props.api.swapPhraseSlots(grp.id, slotNum, target)
    if (editingSlotNum.value === slotNum) {
      editingSlotNum.value = target
    }
    await loadGroups()
  } catch (err) {
    emit('error', err)
  }
}

const unsubs: Array<() => void> = []

onMounted(() => {
  unsubs.push(
    props.api.onEvent('phrases:changed', () => {
      if (!unmounted) {
        void loadGroups().catch((err) => emit('error', err))
      }
    }),
  )
  void loadGroups().catch((err) => emit('error', err))
})

onUnmounted(() => {
  unmounted = true
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <section data-testid="phrases-settings-panel" class="space-y-3.5">
    <div class="flex items-start justify-between gap-2">
      <div>
        <div class="font-semibold text-sm">快捷短语预设</div>
        <div class="text-[11px] text-neutral-500 mt-0.5">
          每组固定对应数字键 1 ~ 9 与 0 共 10 个槽位；唤起后单按数字粘贴并回车提交，按住
          {{ isWin ? 'Alt' : 'Option (⌥)' }} 按数字则仅粘贴不回车。
        </div>
      </div>
    </div>

    <!-- 分组标签栏与分组操作 -->
    <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5">
      <div class="flex items-center flex-wrap gap-1.5">
        <button
          v-for="(g, idx) in groups"
          :key="g.id"
          type="button"
          :data-testid="`settings-phrase-group-${idx + 1}`"
          class="px-2.5 py-1 rounded-lg border transition-colors"
          :class="
            activeGroup?.id === g.id
              ? 'bg-blue-600 text-white border-blue-600 font-medium'
              : 'bg-white dark:bg-neutral-800 border-black/10 dark:border-white/15 hover:border-blue-400'
          "
          @click="selectGroup(g.id)"
        >
          {{ idx < 9 ? `${idx + 1}. ` : '' }}{{ g.name }}
        </button>

        <form v-if="creatingGroup" class="inline-flex items-center gap-1" @submit.prevent="onCreateGroup">
          <input
            v-model="newGroupName"
            data-testid="settings-phrase-new-group-input"
            type="text"
            placeholder="新分组名称"
            class="w-28 px-2 py-1 rounded-lg border border-blue-500 bg-white dark:bg-neutral-800 focus:outline-none"
          />
          <button type="submit" class="px-2 py-1 rounded-lg bg-blue-600 text-white">创建</button>
          <button
            type="button"
            class="px-2 py-1 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="creatingGroup = false; newGroupName = ''"
          >
            取消
          </button>
        </form>
        <button
          v-else
          type="button"
          data-testid="settings-phrase-add-group"
          class="px-2.5 py-1 rounded-lg border border-dashed border-black/20 dark:border-white/20 text-neutral-600 dark:text-neutral-300 hover:border-blue-500"
          @click="creatingGroup = true"
        >
          + 新建分组
        </button>
      </div>

      <div v-if="activeGroup" class="flex items-center justify-between gap-2 pt-2 border-t border-black/6 dark:border-white/8 text-[11px]">
        <div v-if="renamingGroup" class="flex items-center gap-1.5">
          <input
            v-model="renameDraft"
            data-testid="settings-phrase-rename-input"
            type="text"
            class="w-36 px-2 py-1 rounded border border-blue-500 bg-white dark:bg-neutral-800 focus:outline-none"
            @keydown.enter.prevent="onSubmitRename"
            @keydown.esc.prevent="renamingGroup = false"
          />
          <button type="button" class="px-2 py-1 rounded bg-blue-600 text-white" @click="onSubmitRename">
            保存名称
          </button>
          <button
            type="button"
            class="px-2 py-1 rounded bg-neutral-200 dark:bg-neutral-700"
            @click="renamingGroup = false"
          >
            取消
          </button>
        </div>
        <div v-else class="text-neutral-500">
          当前分组：<span class="font-medium text-neutral-800 dark:text-neutral-200">{{ activeGroup.name }}</span>
          <span v-if="activeGroupIndex < 9" class="ml-1.5 font-mono opacity-75">
            （面板内 {{ isWin ? `Ctrl+${activeGroupIndex + 1}` : `⌃${activeGroupIndex + 1}` }} 或 Tab 直达）
          </span>
        </div>

        <div class="flex items-center gap-1.5">
          <button
            type="button"
            class="px-2 py-0.5 rounded bg-black/5 dark:bg-white/10 hover:bg-black/10 dark:hover:bg-white/15"
            @click="startRename"
          >
            重命名
          </button>
          <button
            type="button"
            :disabled="activeGroupIndex <= 0"
            class="px-2 py-0.5 rounded bg-black/5 dark:bg-white/10 disabled:opacity-40"
            @click="moveActiveGroup(-1)"
          >
            前移
          </button>
          <button
            type="button"
            :disabled="activeGroupIndex >= groups.length - 1"
            class="px-2 py-0.5 rounded bg-black/5 dark:bg-white/10 disabled:opacity-40"
            @click="moveActiveGroup(1)"
          >
            后移
          </button>
          <button
            v-if="groups.length > 1"
            type="button"
            data-testid="settings-phrase-delete-group"
            class="px-2 py-0.5 rounded text-red-600 hover:bg-red-500/10"
            @click="onDeleteActiveGroup"
          >
            删除分组
          </button>
        </div>
      </div>
    </div>

    <!-- 1~0 槽位编辑列表 -->
    <div class="space-y-1.5">
      <div
        v-for="slot in normalizedSlots"
        :key="slot.slotNum"
        :data-testid="`settings-slot-card-${slot.slotNum}`"
        class="p-2.5 rounded-xl border border-black/10 dark:border-white/10 bg-white dark:bg-neutral-800/60"
      >
        <div v-if="editingSlotNum === slot.slotNum" class="space-y-2">
          <div class="flex items-center justify-between">
            <span class="font-semibold">槽位 [{{ formatKeycap(slot.slotNum) }}]</span>
            <div class="flex items-center gap-1.5">
              <button
                type="button"
                class="px-2.5 py-1 rounded-lg bg-neutral-200 dark:bg-neutral-700"
                @click="editingSlotNum = null"
              >
                取消
              </button>
              <button
                type="button"
                :data-testid="`settings-slot-save-${slot.slotNum}`"
                class="px-2.5 py-1 rounded-lg bg-blue-600 text-white font-medium"
                @click="onSaveSlot"
              >
                保存
              </button>
            </div>
          </div>
          <input
            v-model="editTitle"
            :data-testid="`settings-slot-title-${slot.slotNum}`"
            type="text"
            maxlength="32"
            placeholder="短标题（可选，如：继续执行、代码审查）"
            class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-neutral-50 dark:bg-neutral-900 focus:outline-none focus:border-blue-500"
          />
          <textarea
            v-model="editContent"
            :data-testid="`settings-slot-content-${slot.slotNum}`"
            rows="4"
            placeholder="输入预设短语正文..."
            class="w-full p-2.5 font-mono rounded-lg border border-black/15 dark:border-white/15 bg-neutral-50 dark:bg-neutral-900 focus:outline-none focus:border-blue-500 resize-y"
            @keydown.meta.enter.prevent="onSaveSlot"
            @keydown.ctrl.enter.prevent="onSaveSlot"
          />
        </div>

        <div v-else class="flex items-center justify-between gap-2.5">
          <div class="flex items-center gap-2.5 min-w-0 flex-1 cursor-pointer" @click="startEditSlot(slot)">
            <span
              class="w-6 h-6 rounded-md font-mono font-semibold flex items-center justify-center shrink-0 border border-black/10 dark:border-white/15"
              :class="
                slot.content.trim()
                  ? 'bg-blue-500/12 text-blue-600 dark:text-blue-400'
                  : 'text-neutral-400'
              "
            >
              {{ formatKeycap(slot.slotNum) }}
            </span>

            <div v-if="slot.content.trim()" class="min-w-0 flex-1">
              <div v-if="slot.title" class="font-medium text-neutral-900 dark:text-neutral-100 truncate">
                {{ slot.title }}
              </div>
              <div class="text-neutral-500 dark:text-neutral-400 truncate">
                {{ slot.content.replace(/\s+/g, ' ').trim() }}
              </div>
            </div>
            <div v-else class="text-neutral-400 italic">空槽位 — 点击添加预设短语</div>
          </div>

          <div class="flex items-center gap-1 shrink-0">
            <button
              type="button"
              :data-testid="`settings-slot-edit-${slot.slotNum}`"
              class="px-2 py-1 rounded bg-black/5 dark:bg-white/10 hover:bg-blue-500/15 hover:text-blue-600 dark:hover:text-blue-400"
              @click="startEditSlot(slot)"
            >
              {{ slot.content.trim() ? '编辑' : '添加' }}
            </button>
            <button
              type="button"
              title="上移槽位"
              :disabled="slot.slotNum <= 1"
              class="px-1.5 py-1 rounded bg-black/5 dark:bg-white/10 disabled:opacity-35"
              @click="onMoveSlot(slot.slotNum, -1)"
            >
              ↑
            </button>
            <button
              type="button"
              title="下移槽位"
              :disabled="slot.slotNum >= 10"
              class="px-1.5 py-1 rounded bg-black/5 dark:bg-white/10 disabled:opacity-35"
              @click="onMoveSlot(slot.slotNum, 1)"
            >
              ↓
            </button>
            <button
              v-if="slot.content.trim()"
              type="button"
              :data-testid="`settings-slot-clear-${slot.slotNum}`"
              class="px-2 py-1 rounded text-red-600 hover:bg-red-500/10"
              @click="onClearSlot(slot.slotNum)"
            >
              清空
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
