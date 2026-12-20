<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { findTouchById, getFirstTouch } from '../composables/useTouchGestures'
import { isDesktopCtrlPlatform, isPrimaryModifierOnly } from '../utils/shortcuts'
import type {
  ScreenshotSelectionInput,
  ScreenshotSessionInfo,
  ScreenshotWindowRect,
} from '../types/models'

type Phase = 'hover' | 'dragging' | 'adjust'
type SelectionMode = 'window' | 'region' | 'fullscreen'
type HandleDir = 'nw' | 'n' | 'ne' | 'e' | 'se' | 's' | 'sw' | 'w'
type InputSourceKind = 'mouse' | 'touch' | 'pen'

interface PixelBox {
  x: number
  y: number
  w: number
  h: number
}

const TOUCH_DRAG_THRESHOLD_CSS_PX = 8
const TOUCH_DOUBLE_TAP_MS = 320
const TOUCH_DOUBLE_TAP_DIST_PX = 24

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const isWin = isDesktopCtrlPlatform()

const rootEl = ref<HTMLElement | null>(null)
const session = ref<ScreenshotSessionInfo | null>(null)
const bgReady = ref(false)
const submitting = ref(false)

const phase = ref<Phase>('hover')
const selectionMode = ref<SelectionMode>('region')
const pointerPos = ref<{ x: number; y: number } | null>(null)
const box = ref<PixelBox | null>(null)
const lockedWindow = ref<ScreenshotWindowRect | null>(null)
const windowLayerUrl = ref('')

type DragInteraction =
  | {
      kind: 'pending-create'
      source: InputSourceKind
      startX: number
      startY: number
      startClientX: number
      startClientY: number
      hoveredWin: ScreenshotWindowRect | null
    }
  | {
      kind: 'pending-recreate'
      source: InputSourceKind
      startX: number
      startY: number
      startClientX: number
      startClientY: number
    }
  | {
      kind: 'create'
      source: InputSourceKind
      startX: number
      startY: number
    }
  | {
      kind: 'move'
      source: InputSourceKind
      startX: number
      startY: number
      startClientX: number
      startClientY: number
      moved: boolean
      origBox: PixelBox
    }
  | {
      kind: 'resize'
      source: InputSourceKind
      dir: HandleDir
      startX: number
      startY: number
      origBox: PixelBox
    }

let interaction: DragInteraction | null = null
let activeTouchId: number | null = null
let activePenId: number | null = null
let lastTouchAt = 0
let lastAdjustTap: { x: number; y: number; at: number } | null = null
let layerReqSeq = 0
let bgLoadSeq = 0
let unmounted = false

const HANDLES: Array<{ dir: HandleDir; cls: string }> = [
  { dir: 'nw', cls: '-top-1.5 -left-1.5 cursor-nwse-resize' },
  { dir: 'n', cls: '-top-1.5 left-1/2 -translate-x-1/2 cursor-ns-resize' },
  { dir: 'ne', cls: '-top-1.5 -right-1.5 cursor-nesw-resize' },
  { dir: 'e', cls: 'top-1/2 -right-1.5 -translate-y-1/2 cursor-ew-resize' },
  { dir: 'se', cls: '-bottom-1.5 -right-1.5 cursor-nwse-resize' },
  { dir: 's', cls: '-bottom-1.5 left-1/2 -translate-x-1/2 cursor-ns-resize' },
  { dir: 'sw', cls: '-bottom-1.5 -left-1.5 cursor-nesw-resize' },
  { dir: 'w', cls: 'top-1/2 -left-1.5 -translate-y-1/2 cursor-ew-resize' },
]

function markTouchActive() {
  lastTouchAt = Date.now()
}

function isRecentTouch(): boolean {
  return lastTouchAt > 0 && Date.now() - lastTouchAt < 500
}

function clamp(val: number, minVal: number, maxVal: number): number {
  return Math.max(minVal, Math.min(maxVal, val))
}

function clampRectToScreen(r: PixelBox, pw: number, ph: number): PixelBox {
  const x0 = clamp(r.x, 0, pw)
  const y0 = clamp(r.y, 0, ph)
  const x1 = clamp(r.x + r.w, x0, pw)
  const y1 = clamp(r.y + r.h, y0, ph)
  return { x: x0, y: y0, w: Math.max(1, x1 - x0), h: Math.max(1, y1 - y0) }
}

function clientToImagePoint(clientX: number, clientY: number): { x: number; y: number } {
  const sess = session.value
  if (!sess) return { x: 0, y: 0 }
  const rect = rootEl.value?.getBoundingClientRect()
  const left = rect?.left ?? 0
  const top = rect?.top ?? 0
  const vw = Math.max(
    1,
    (rect && rect.width > 0 ? rect.width : window.innerWidth) || sess.pixelWidth,
  )
  const vh = Math.max(
    1,
    (rect && rect.height > 0 ? rect.height : window.innerHeight) || sess.pixelHeight,
  )
  return {
    x: clamp(Math.round(((clientX - left) / vw) * sess.pixelWidth), 0, sess.pixelWidth),
    y: clamp(Math.round(((clientY - top) / vh) * sess.pixelHeight), 0, sess.pixelHeight),
  }
}

const hoveredWindow = computed<ScreenshotWindowRect | null>(() => {
  const sess = session.value
  const pt = pointerPos.value
  if (!sess || !pt || phase.value !== 'hover') return null
  for (const w of sess.windows || []) {
    if (pt.x >= w.x && pt.x <= w.x + w.w && pt.y >= w.y && pt.y <= w.y + w.h) {
      return w
    }
  }
  return null
})

const activeDisplayBox = computed<PixelBox | null>(() => {
  const sess = session.value
  if (!sess) return null
  if (phase.value === 'hover') {
    const hw = hoveredWindow.value
    if (!hw) return null
    return clampRectToScreen(
      { x: hw.x, y: hw.y, w: hw.w, h: hw.h },
      sess.pixelWidth,
      sess.pixelHeight,
    )
  }
  return box.value
})

const isBoxInsideLockedWindow = computed<boolean>(() => {
  const b = box.value
  const lw = lockedWindow.value
  if (!b || !lw || selectionMode.value !== 'window') return false
  return (
    b.x >= lw.x - 2 &&
    b.y >= lw.y - 2 &&
    b.x + b.w <= lw.x + lw.w + 2 &&
    b.y + b.h <= lw.y + lw.h + 2
  )
})

const boxStyle = computed(() => {
  const sess = session.value
  const b = activeDisplayBox.value
  if (!sess || !b) return {}
  return {
    left: `${(b.x / sess.pixelWidth) * 100}%`,
    top: `${(b.y / sess.pixelHeight) * 100}%`,
    width: `${(b.w / sess.pixelWidth) * 100}%`,
    height: `${(b.h / sess.pixelHeight) * 100}%`,
  }
})

const windowLayerStyle = computed(() => {
  const b = box.value
  const lw = lockedWindow.value
  if (!b || !lw || b.w <= 0 || b.h <= 0) return {}
  return {
    left: `${((lw.x - b.x) / b.w) * 100}%`,
    top: `${((lw.y - b.y) / b.h) * 100}%`,
    width: `${(lw.w / b.w) * 100}%`,
    height: `${(lw.h / b.h) * 100}%`,
  }
})

const sizeBadgeLabel = computed(() => {
  const b = activeDisplayBox.value
  if (!b) return ''
  if (phase.value === 'hover' && hoveredWindow.value) {
    const hw = hoveredWindow.value
    const name = hw.appName || hw.title || '窗体'
    return `${name} · ${hw.w} × ${hw.h}`
  }
  if (selectionMode.value === 'window' && isBoxInsideLockedWindow.value && lockedWindow.value) {
    const lw = lockedWindow.value
    const isUnmodified =
      Math.abs(b.x - lw.x) <= 2 &&
      Math.abs(b.y - lw.y) <= 2 &&
      Math.abs(b.w - lw.w) <= 2 &&
      Math.abs(b.h - lw.h) <= 2
    if (isUnmodified) {
      const name = lw.appName || lw.title || '独立窗体'
      return `${name} · ${lw.w} × ${lw.h}`
    }
  }
  if (selectionMode.value === 'fullscreen') {
    return `全屏 · ${b.w} × ${b.h}`
  }
  return `${b.w} × ${b.h}`
})

const sizeBadgeNearTop = computed(() => {
  const sess = session.value
  const b = activeDisplayBox.value
  if (!sess || !b) return false
  return b.y / sess.pixelHeight < 0.05
})

const toolbarPlacementClass = computed(() => {
  const sess = session.value
  const b = box.value
  if (!sess || !b) return 'top-full mt-2.5 right-0'
  const bottomSpaceRatio = (sess.pixelHeight - (b.y + b.h)) / sess.pixelHeight
  const topSpaceRatio = b.y / sess.pixelHeight
  const alignHoriz = (b.x + b.w) / Math.max(1, sess.pixelWidth) < 0.28 ? 'left-0' : 'right-0'
  if (bottomSpaceRatio >= 0.07) {
    return `top-full mt-2.5 ${alignHoriz}`
  }
  if (topSpaceRatio >= 0.07) {
    return `bottom-full mb-2.5 ${alignHoriz}`
  }
  return 'bottom-3 right-3'
})

function resetSelectionToHover() {
  ++layerReqSeq
  interaction = null
  activeTouchId = null
  activePenId = null
  lastAdjustTap = null
  phase.value = 'hover'
  selectionMode.value = 'region'
  box.value = null
  lockedWindow.value = null
  windowLayerUrl.value = ''
}

function applySession(next: ScreenshotSessionInfo | null) {
  resetSelectionToHover()
  pointerPos.value = null
  submitting.value = false
  session.value = next
  bgReady.value = false
  if (!next) return

  const mySeq = ++bgLoadSeq
  if (typeof Image === 'undefined') {
    bgReady.value = true
    return
  }
  const img = new Image()
  const markReady = () => {
    if (!unmounted && mySeq === bgLoadSeq) {
      bgReady.value = true
    }
  }
  img.onload = markReady
  img.onerror = markReady
  img.src = next.displayUrl
  // 测试环境（如 jsdom）下 Image 不会自动触发 onload，设置极短兜底避免阻塞单测渲染
  setTimeout(markReady, 40)
}

async function lockOntoWindow(win: ScreenshotWindowRect) {
  const sess = session.value
  if (!sess) return
  selectionMode.value = 'window'
  lockedWindow.value = win
  windowLayerUrl.value = ''
  box.value = clampRectToScreen(
    { x: win.x, y: win.y, w: win.w, h: win.h },
    sess.pixelWidth,
    sess.pixelHeight,
  )
  phase.value = 'adjust'

  if (!props.api.prepareScreenshotWindowLayer) return
  const seq = ++layerReqSeq
  try {
    const layer = await props.api.prepareScreenshotWindowLayer(sess.sessionId, win.id)
    if (!unmounted && seq === layerReqSeq && layer?.layerUrl) {
      windowLayerUrl.value = layer.layerUrl
    }
  } catch {
    // 若系统拒绝单窗口独立图层抓取，自动静默回退为屏幕合成底图预览与裁切
  }
}

function selectFullscreen() {
  const sess = session.value
  if (!sess) return
  ++layerReqSeq
  interaction = null
  activeTouchId = null
  activePenId = null
  lockedWindow.value = null
  windowLayerUrl.value = ''
  selectionMode.value = 'fullscreen'
  box.value = { x: 0, y: 0, w: sess.pixelWidth, h: sess.pixelHeight }
  phase.value = 'adjust'
}

async function confirmSelection() {
  const sess = session.value
  const b = box.value
  if (!sess || !b || submitting.value || !props.api.finishScreenshot) return

  submitting.value = true
  let effectiveMode: SelectionMode = selectionMode.value
  let winId: number | undefined
  let outBox: PixelBox = b

  if (effectiveMode === 'window' && lockedWindow.value && isBoxInsideLockedWindow.value) {
    winId = lockedWindow.value.id
    const lw = lockedWindow.value
    const clampedLw = clampRectToScreen(
      { x: lw.x, y: lw.y, w: lw.w, h: lw.h },
      sess.pixelWidth,
      sess.pixelHeight,
    )
    // 若用户未缩放微调该窗口选区，提交原始完整窗口尺寸（即使窗口局部越出屏幕边缘也能完整保留独立图层）
    if (
      Math.abs(b.x - clampedLw.x) <= 2 &&
      Math.abs(b.y - clampedLw.y) <= 2 &&
      Math.abs(b.w - clampedLw.w) <= 2 &&
      Math.abs(b.h - clampedLw.h) <= 2
    ) {
      outBox = { x: lw.x, y: lw.y, w: lw.w, h: lw.h }
    }
  } else if (effectiveMode === 'window') {
    effectiveMode = 'region'
  }

  const payload: ScreenshotSelectionInput = {
    sessionId: sess.sessionId,
    mode: effectiveMode,
    windowId: winId,
    x: outBox.x,
    y: outBox.y,
    w: outBox.w,
    h: outBox.h,
  }

  try {
    await props.api.finishScreenshot(payload)
    if (!unmounted) {
      applySession(null)
    }
  } catch {
    if (!unmounted) {
      submitting.value = false
    }
  }
}

async function cancelOverlay() {
  const sid = session.value?.sessionId ?? ''
  applySession(null)
  await props.api.cancelScreenshot?.(sid)
}

function beginRootPointer(clientX: number, clientY: number, source: InputSourceKind) {
  if (!session.value || submitting.value) return
  const pt = clientToImagePoint(clientX, clientY)
  pointerPos.value = pt

  if (phase.value === 'hover') {
    interaction = {
      kind: 'pending-create',
      source,
      startX: pt.x,
      startY: pt.y,
      startClientX: clientX,
      startClientY: clientY,
      hoveredWin: hoveredWindow.value,
    }
    return
  }

  if (phase.value === 'adjust') {
    const b = box.value
    if (b && pt.x >= b.x && pt.x <= b.x + b.w && pt.y >= b.y && pt.y <= b.y + b.h) {
      interaction = {
        kind: 'move',
        source,
        startX: pt.x,
        startY: pt.y,
        startClientX: clientX,
        startClientY: clientY,
        moved: false,
        origBox: { ...b },
      }
      return
    }

    if (source === 'touch') {
      // 触屏在选区外部轻触时不立即清空当前选区，避免手指微偏误触工具栏边缘导致选区丢失；拖拽超过阈值时无缝重绘新选区
      lastAdjustTap = null
      interaction = {
        kind: 'pending-recreate',
        source,
        startX: pt.x,
        startY: pt.y,
        startClientX: clientX,
        startClientY: clientY,
      }
      return
    }

    // 鼠标/触控笔在微调态下直接按住选区外部空白处拖拽，允许立即重新框选
    ++layerReqSeq
    lockedWindow.value = null
    windowLayerUrl.value = ''
    selectionMode.value = 'region'
    interaction = {
      kind: 'create',
      source,
      startX: pt.x,
      startY: pt.y,
    }
    phase.value = 'dragging'
    box.value = { x: pt.x, y: pt.y, w: 1, h: 1 }
  }
}

function beginResize(dir: HandleDir, clientX: number, clientY: number, source: InputSourceKind) {
  if (!box.value || submitting.value) return
  lastAdjustTap = null
  const pt = clientToImagePoint(clientX, clientY)
  interaction = {
    kind: 'resize',
    source,
    dir,
    startX: pt.x,
    startY: pt.y,
    origBox: { ...box.value },
  }
}

function updatePointerMove(clientX: number, clientY: number) {
  const sess = session.value
  if (!sess || submitting.value) return
  const pt = clientToImagePoint(clientX, clientY)
  pointerPos.value = pt

  if (!interaction) return

  if (interaction.kind === 'pending-create') {
    if (interaction.source === 'touch') {
      const cdx = clientX - interaction.startClientX
      const cdy = clientY - interaction.startClientY
      if (cdx * cdx + cdy * cdy < TOUCH_DRAG_THRESHOLD_CSS_PX * TOUCH_DRAG_THRESHOLD_CSS_PX) {
        return
      }
    } else {
      const dx = Math.abs(pt.x - interaction.startX)
      const dy = Math.abs(pt.y - interaction.startY)
      if (dx < 5 && dy < 5) return
    }
    const sx = interaction.startX
    const sy = interaction.startY
    interaction = { kind: 'create', source: interaction.source, startX: sx, startY: sy }
    phase.value = 'dragging'
    selectionMode.value = 'region'
    lockedWindow.value = null
    windowLayerUrl.value = ''
  }

  if (interaction.kind === 'pending-recreate') {
    const cdx = clientX - interaction.startClientX
    const cdy = clientY - interaction.startClientY
    if (cdx * cdx + cdy * cdy < TOUCH_DRAG_THRESHOLD_CSS_PX * TOUCH_DRAG_THRESHOLD_CSS_PX) {
      return
    }
    ++layerReqSeq
    const sx = interaction.startX
    const sy = interaction.startY
    lockedWindow.value = null
    windowLayerUrl.value = ''
    selectionMode.value = 'region'
    phase.value = 'dragging'
    interaction = { kind: 'create', source: interaction.source, startX: sx, startY: sy }
  }

  if (interaction.kind === 'create') {
    const x0 = Math.min(interaction.startX, pt.x)
    const y0 = Math.min(interaction.startY, pt.y)
    const x1 = Math.max(interaction.startX, pt.x)
    const y1 = Math.max(interaction.startY, pt.y)
    box.value = {
      x: x0,
      y: y0,
      w: Math.max(1, x1 - x0),
      h: Math.max(1, y1 - y0),
    }
    return
  }

  if (interaction.kind === 'move') {
    const cdx = clientX - interaction.startClientX
    const cdy = clientY - interaction.startClientY
    if (cdx * cdx + cdy * cdy > TOUCH_DRAG_THRESHOLD_CSS_PX * TOUCH_DRAG_THRESHOLD_CSS_PX) {
      interaction.moved = true
    }
    const dx = pt.x - interaction.startX
    const dy = pt.y - interaction.startY
    const nx = clamp(
      interaction.origBox.x + dx,
      0,
      Math.max(0, sess.pixelWidth - interaction.origBox.w),
    )
    const ny = clamp(
      interaction.origBox.y + dy,
      0,
      Math.max(0, sess.pixelHeight - interaction.origBox.h),
    )
    if (dx !== 0 || dy !== 0) {
      if (selectionMode.value === 'fullscreen') {
        selectionMode.value = 'region'
      } else if (selectionMode.value === 'window') {
        // 整体平移选区意味着不再对齐原窗体独立图层，平滑转为屏幕框选
        selectionMode.value = 'region'
        lockedWindow.value = null
        windowLayerUrl.value = ''
      }
    }
    box.value = {
      x: nx,
      y: ny,
      w: interaction.origBox.w,
      h: interaction.origBox.h,
    }
    return
  }

  if (interaction.kind === 'resize') {
    const orig = interaction.origBox
    let left = orig.x
    let right = orig.x + orig.w
    let top = orig.y
    let bottom = orig.y + orig.h
    const dx = pt.x - interaction.startX
    const dy = pt.y - interaction.startY

    if (interaction.dir.includes('w')) left = clamp(orig.x + dx, 0, sess.pixelWidth)
    if (interaction.dir.includes('e')) right = clamp(orig.x + orig.w + dx, 0, sess.pixelWidth)
    if (interaction.dir.includes('n')) top = clamp(orig.y + dy, 0, sess.pixelHeight)
    if (interaction.dir.includes('s')) bottom = clamp(orig.y + orig.h + dy, 0, sess.pixelHeight)

    const x0 = Math.min(left, right)
    const x1 = Math.max(left, right)
    const y0 = Math.min(top, bottom)
    const y1 = Math.max(top, bottom)

    if (selectionMode.value === 'fullscreen') {
      selectionMode.value = 'region'
    }
    box.value = {
      x: x0,
      y: y0,
      w: Math.max(1, x1 - x0),
      h: Math.max(1, y1 - y0),
    }
  }
}

function finishPointerUp(clientX: number, clientY: number) {
  if (!interaction) return
  const finished = interaction
  interaction = null

  if (finished.kind === 'pending-create') {
    if (finished.hoveredWin) {
      void lockOntoWindow(finished.hoveredWin)
    }
    return
  }

  if (finished.kind === 'pending-recreate') {
    return
  }

  if (finished.kind === 'create') {
    if (!box.value || (box.value.w < 4 && box.value.h < 4)) {
      resetSelectionToHover()
      return
    }
    phase.value = 'adjust'
    return
  }

  if (finished.kind === 'move' && finished.source === 'touch' && !finished.moved) {
    const now = Date.now()
    if (
      lastAdjustTap &&
      now - lastAdjustTap.at <= TOUCH_DOUBLE_TAP_MS &&
      (clientX - lastAdjustTap.x) * (clientX - lastAdjustTap.x) +
        (clientY - lastAdjustTap.y) * (clientY - lastAdjustTap.y) <=
        TOUCH_DOUBLE_TAP_DIST_PX * TOUCH_DOUBLE_TAP_DIST_PX
    ) {
      lastAdjustTap = null
      void confirmSelection()
      return
    }
    lastAdjustTap = { x: clientX, y: clientY, at: now }
  }
}

function cancelActivePointer() {
  activeTouchId = null
  activePenId = null
  if (!interaction) return
  const aborted = interaction
  interaction = null
  if (aborted.kind === 'create') {
    if (box.value && (box.value.w >= 4 || box.value.h >= 4)) {
      phase.value = 'adjust'
    } else {
      resetSelectionToHover()
    }
  }
}

function onRootMouseDown(e: MouseEvent) {
  if (isRecentTouch()) return
  if (e.button !== 0) return
  beginRootPointer(e.clientX, e.clientY, 'mouse')
}

function onStartResize(dir: HandleDir, e: MouseEvent) {
  if (isRecentTouch()) return
  if (e.button !== 0 || !box.value || submitting.value) return
  e.stopPropagation()
  beginResize(dir, e.clientX, e.clientY, 'mouse')
}

function onWindowMouseMove(e: MouseEvent) {
  if (isRecentTouch()) return
  updatePointerMove(e.clientX, e.clientY)
}

function onWindowMouseUp(e: MouseEvent) {
  if (isRecentTouch()) return
  if (e.button !== 0) return
  finishPointerUp(e.clientX, e.clientY)
}

function onRootTouchStart(e: TouchEvent) {
  markTouchActive()
  if (!e.touches || e.touches.length !== 1 || !session.value || submitting.value) return
  const t = getFirstTouch(e.touches)
  if (!t) return
  if (e.cancelable) {
    e.preventDefault()
  }
  activeTouchId = t.identifier
  beginRootPointer(t.clientX, t.clientY, 'touch')
}

function onStartResizeTouch(dir: HandleDir, e: TouchEvent) {
  markTouchActive()
  if (!e.touches || e.touches.length !== 1 || !box.value || submitting.value) return
  const t = getFirstTouch(e.touches)
  if (!t) return
  e.stopPropagation()
  if (e.cancelable) {
    e.preventDefault()
  }
  activeTouchId = t.identifier
  beginResize(dir, t.clientX, t.clientY, 'touch')
}

function onWindowTouchMove(e: TouchEvent) {
  markTouchActive()
  if (activeTouchId === null) return
  const t = findTouchById(e.touches, activeTouchId)
  if (!t) return
  if (interaction && e.cancelable) {
    e.preventDefault()
  }
  updatePointerMove(t.clientX, t.clientY)
}

function onWindowTouchEnd(e: TouchEvent) {
  markTouchActive()
  if (activeTouchId === null) return
  const t = findTouchById(e.changedTouches, activeTouchId)
  if (!t) return
  activeTouchId = null
  if (e.cancelable) {
    e.preventDefault()
  }
  updatePointerMove(t.clientX, t.clientY)
  finishPointerUp(t.clientX, t.clientY)
}

function onWindowTouchCancel(e: TouchEvent) {
  markTouchActive()
  if (activeTouchId === null) return
  const t = findTouchById(e.changedTouches, activeTouchId)
  if (!t && e.touches && e.touches.length > 0) return
  cancelActivePointer()
}

function onRootPointerDown(e: PointerEvent) {
  if (e.pointerType !== 'pen' || e.button !== 0 || !session.value || submitting.value) return
  e.preventDefault()
  activePenId = e.pointerId
  beginRootPointer(e.clientX, e.clientY, 'pen')
}

function onStartResizePointer(dir: HandleDir, e: PointerEvent) {
  if (e.pointerType !== 'pen' || e.button !== 0 || !box.value || submitting.value) return
  e.stopPropagation()
  e.preventDefault()
  activePenId = e.pointerId
  beginResize(dir, e.clientX, e.clientY, 'pen')
}

function onWindowPointerMove(e: PointerEvent) {
  if (e.pointerType !== 'pen' || activePenId !== e.pointerId) return
  updatePointerMove(e.clientX, e.clientY)
}

function onWindowPointerUp(e: PointerEvent) {
  if (e.pointerType !== 'pen' || activePenId !== e.pointerId) return
  activePenId = null
  updatePointerMove(e.clientX, e.clientY)
  finishPointerUp(e.clientX, e.clientY)
}

function onWindowPointerCancel(e: PointerEvent) {
  if (e.pointerType !== 'pen' || activePenId !== e.pointerId) return
  cancelActivePointer()
}

function onContextMenu(e: MouseEvent) {
  e.preventDefault()
  if (isRecentTouch()) return
  if (phase.value === 'adjust' || phase.value === 'dragging') {
    resetSelectionToHover()
    return
  }
  void cancelOverlay()
}

function onKeyDown(e: KeyboardEvent) {
  if (!session.value) return
  if (e.key === 'Escape') {
    e.preventDefault()
    void cancelOverlay()
    return
  }
  if (e.key === 'Enter' && phase.value === 'adjust' && box.value) {
    e.preventDefault()
    void confirmSelection()
    return
  }
  if (isPrimaryModifierOnly(e, isWin) && e.key.toLowerCase() === 'a') {
    e.preventDefault()
    selectFullscreen()
    return
  }
  if (phase.value === 'adjust' && box.value) {
    const step = e.shiftKey ? 10 : 1
    if (
      e.key === 'ArrowLeft' ||
      e.key === 'ArrowRight' ||
      e.key === 'ArrowUp' ||
      e.key === 'ArrowDown'
    ) {
      e.preventDefault()
      const sess = session.value
      let nx = box.value.x
      let ny = box.value.y
      if (e.key === 'ArrowLeft') nx -= step
      if (e.key === 'ArrowRight') nx += step
      if (e.key === 'ArrowUp') ny -= step
      if (e.key === 'ArrowDown') ny += step
      nx = clamp(nx, 0, Math.max(0, sess.pixelWidth - box.value.w))
      ny = clamp(ny, 0, Math.max(0, sess.pixelHeight - box.value.h))
      if (selectionMode.value === 'window') {
        selectionMode.value = 'region'
        lockedWindow.value = null
        windowLayerUrl.value = ''
      } else if (selectionMode.value === 'fullscreen') {
        selectionMode.value = 'region'
      }
      box.value = { ...box.value, x: nx, y: ny }
    }
  }
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('mousemove', onWindowMouseMove)
  window.addEventListener('mouseup', onWindowMouseUp)
  window.addEventListener('touchmove', onWindowTouchMove, { passive: false })
  window.addEventListener('touchend', onWindowTouchEnd, { passive: false })
  window.addEventListener('touchcancel', onWindowTouchCancel)
  window.addEventListener('pointermove', onWindowPointerMove)
  window.addEventListener('pointerup', onWindowPointerUp)
  window.addEventListener('pointercancel', onWindowPointerCancel)
  window.addEventListener('keydown', onKeyDown)

  unsubs.push(
    props.api.onEvent('screenshot:session', (next: ScreenshotSessionInfo) => {
      if (unmounted) return
      applySession(next || null)
    }),
    props.api.onEvent('screenshot:cancelled', () => {
      if (unmounted) return
      applySession(null)
    }),
  )

  if (props.api.getActiveScreenshotSession) {
    try {
      const current = await props.api.getActiveScreenshotSession()
      if (!unmounted && current && !session.value) {
        applySession(current)
      }
    } catch {
      // 忽略冷启动空会话
    }
  }
})

onUnmounted(() => {
  unmounted = true
  window.removeEventListener('mousemove', onWindowMouseMove)
  window.removeEventListener('mouseup', onWindowMouseUp)
  window.removeEventListener('touchmove', onWindowTouchMove)
  window.removeEventListener('touchend', onWindowTouchEnd)
  window.removeEventListener('touchcancel', onWindowTouchCancel)
  window.removeEventListener('pointermove', onWindowPointerMove)
  window.removeEventListener('pointerup', onWindowPointerUp)
  window.removeEventListener('pointercancel', onWindowPointerCancel)
  window.removeEventListener('keydown', onKeyDown)
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div
    ref="rootEl"
    data-testid="screenshot-overlay"
    class="fixed inset-0 w-screen h-screen overflow-hidden select-none touch-none cursor-crosshair"
    @mousedown="onRootMouseDown"
    @touchstart="onRootTouchStart"
    @pointerdown="onRootPointerDown"
    @contextmenu="onContextMenu"
  >
    <template v-if="session && bgReady">
      <!-- 冻结的屏幕高清底图 -->
      <img
        :src="session.displayUrl"
        alt=""
        draggable="false"
        class="absolute inset-0 w-full h-full object-fill pointer-events-none"
      />

      <!-- 无选区/无悬停窗体时的全屏半透明遮罩 -->
      <div
        v-if="!activeDisplayBox"
        class="absolute inset-0 bg-black/45 pointer-events-none"
      />

      <!-- 选区高亮框（利用超大阴影形成外部暗色挖空遮罩） -->
      <div
        v-if="activeDisplayBox"
        data-testid="screenshot-selection-box"
        class="absolute border-2 border-blue-500 shadow-[0_0_0_9999px_rgba(0,0,0,0.45)]"
        :class="phase === 'adjust' ? 'cursor-move' : 'pointer-events-none'"
        :style="boxStyle"
        @dblclick.stop="phase === 'adjust' && confirmSelection()"
      >
        <!-- 点选窗体后的无遮挡独立窗口图层实时预览 -->
        <div
          v-if="windowLayerUrl && isBoxInsideLockedWindow"
          class="absolute inset-0 overflow-hidden pointer-events-none bg-neutral-900/20"
        >
          <img
            data-testid="screenshot-window-layer-img"
            :src="windowLayerUrl"
            alt=""
            draggable="false"
            class="absolute max-w-none pointer-events-none"
            :style="windowLayerStyle"
          />
        </div>

        <!-- 左上角尺寸与窗体名角标 -->
        <div
          data-testid="screenshot-size-badge"
          class="absolute left-0 px-2 py-0.5 rounded bg-neutral-900/85 text-white text-[11px] font-mono whitespace-nowrap pointer-events-none shadow"
          :class="sizeBadgeNearTop ? 'top-1.5 ml-1.5' : '-top-7'"
        >
          {{ sizeBadgeLabel }}
        </div>

        <!-- 微调态 8 方向缩放控制锚点（伪元素热区扩展至 36×36px，便于触控屏手指精准拖拽） -->
        <template v-if="phase === 'adjust'">
          <div
            v-for="h in HANDLES"
            :key="h.dir"
            :data-testid="`screenshot-handle-${h.dir}`"
            class="absolute z-10 w-3 h-3 [@media(pointer:coarse)]:w-3.5 [@media(pointer:coarse)]:h-3.5 rounded-full bg-white border-2 border-blue-500 shadow after:content-[''] after:absolute after:-inset-3"
            :class="h.cls"
            @mousedown="onStartResize(h.dir, $event)"
            @touchstart="onStartResizeTouch(h.dir, $event)"
            @pointerdown="onStartResizePointer(h.dir, $event)"
          />

          <!-- 选区悬浮操作栏 -->
          <div
            data-testid="screenshot-toolbar"
            class="absolute z-20 flex items-center gap-1.5 px-2 py-1.5 rounded-xl bg-neutral-900/92 text-white text-xs shadow-xl border border-white/15 cursor-default whitespace-nowrap touch-manipulation"
            :class="toolbarPlacementClass"
            @mousedown.stop
            @touchstart.stop
            @pointerdown.stop
            @dblclick.stop
          >
            <button
              type="button"
              data-testid="screenshot-reselect-btn"
              class="px-2 [@media(pointer:coarse)]:px-2.5 py-1 [@media(pointer:coarse)]:py-1.5 rounded-lg hover:bg-white/12 active:bg-white/18 text-neutral-200 transition-colors"
              title="重新选择 (右键)"
              @click="resetSelectionToHover"
            >
              重选
            </button>
            <button
              v-if="selectionMode !== 'fullscreen'"
              type="button"
              data-testid="screenshot-fullscreen-btn"
              class="px-2 [@media(pointer:coarse)]:px-2.5 py-1 [@media(pointer:coarse)]:py-1.5 rounded-lg hover:bg-white/12 active:bg-white/18 text-neutral-200 transition-colors"
              :title="isWin ? '选中全屏 (Ctrl+A)' : '选中全屏 (⌘A)'"
              @click="selectFullscreen"
            >
              全屏
            </button>
            <div class="w-px h-3.5 bg-white/15 mx-0.5" />
            <button
              type="button"
              data-testid="screenshot-cancel-btn"
              class="px-2 [@media(pointer:coarse)]:px-2.5 py-1 [@media(pointer:coarse)]:py-1.5 rounded-lg hover:bg-white/12 active:bg-white/18 text-neutral-300 transition-colors"
              title="取消退出 (Esc)"
              @click="cancelOverlay"
            >
              取消
            </button>
            <button
              type="button"
              data-testid="screenshot-confirm-btn"
              :disabled="submitting"
              class="px-2.5 [@media(pointer:coarse)]:px-3 py-1 [@media(pointer:coarse)]:py-1.5 rounded-lg bg-blue-600 hover:bg-blue-500 active:bg-blue-700 text-white font-medium transition-colors disabled:opacity-50"
              :title="isWin ? '复制并保存 (Enter)' : '复制并保存 (↩)'"
              @click="confirmSelection"
            >
              完成 {{ isWin ? '(Enter)' : '(↩)' }}
            </button>
          </div>
        </template>
      </div>

      <!-- 初始悬停选窗态底部操作胶囊 -->
      <div
        v-if="phase === 'hover'"
        data-testid="screenshot-hover-bar"
        class="fixed bottom-6 left-1/2 -translate-x-1/2 z-20 flex items-center gap-2.5 px-3.5 py-2 rounded-full bg-neutral-900/90 text-white text-xs shadow-2xl border border-white/15 backdrop-blur-md cursor-default whitespace-nowrap touch-manipulation"
        @mousedown.stop
        @touchstart.stop
        @pointerdown.stop
      >
        <span class="text-neutral-300">单击捕获窗体 · 拖拽自由框选</span>
        <div class="w-px h-3.5 bg-white/20" />
        <button
          type="button"
          data-testid="screenshot-hover-fullscreen-btn"
          class="px-2.5 [@media(pointer:coarse)]:px-3 py-0.5 [@media(pointer:coarse)]:py-1 rounded-full bg-white/12 hover:bg-white/20 active:bg-white/25 font-medium transition-colors"
          @click="selectFullscreen"
        >
          截取全屏
        </button>
        <button
          type="button"
          data-testid="screenshot-hover-cancel-btn"
          class="px-2 [@media(pointer:coarse)]:px-2.5 py-0.5 [@media(pointer:coarse)]:py-1 rounded-full hover:bg-white/12 active:bg-white/20 text-neutral-300 transition-colors"
          @click="cancelOverlay"
        >
          取消 (Esc)
        </button>
      </div>
    </template>
  </div>
</template>
