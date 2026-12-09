<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import type { ColorFormat, ColorPickerSessionInfo, ColorSample } from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const GRID_RADIUS = 5
const GRID_SIZE = GRID_RADIUS * 2 + 1 // 11x11

const rootEl = ref<HTMLElement | null>(null)
const imgEl = ref<HTMLImageElement | null>(null)
const session = ref<ColorPickerSessionInfo | null>(null)
const activeFormat = ref<ColorFormat>('hex')
const pointerPos = ref<{ x: number; y: number }>({ x: 0, y: 0 })
const clientPos = ref<{ x: number; y: number }>({ x: 160, y: 160 })
const currentSample = ref<ColorSample | null>(null)
const gridColors = ref<string[]>([])
const submitting = ref(false)

let offscreenCanvas: HTMLCanvasElement | null = null
let offscreenCtx: CanvasRenderingContext2D | null = null
let sampleSeq = 0
let unmounted = false

function clamp(val: number, minVal: number, maxVal: number): number {
  return Math.max(minVal, Math.min(maxVal, val))
}

function rgbToHex(r: number, g: number, b: number): string {
  const toHex = (n: number) => clamp(Math.round(n), 0, 255).toString(16).padStart(2, '0').toUpperCase()
  return `#${toHex(r)}${toHex(g)}${toHex(b)}`
}

function rgbToHslString(r: number, g: number, b: number): string {
  const rf = r / 255
  const gf = g / 255
  const bf = b / 255
  const maxC = Math.max(rf, gf, bf)
  const minC = Math.min(rf, gf, bf)
  const delta = maxC - minC
  const l = (maxC + minC) / 2
  let h = 0
  let s = 0
  if (delta > 0) {
    s = l > 0.5 ? delta / (2 - maxC - minC) : delta / (maxC + minC)
    if (maxC === rf) {
      h = (gf - bf) / delta + (gf < bf ? 6 : 0)
    } else if (maxC === gf) {
      h = (bf - rf) / delta + 2
    } else {
      h = (rf - gf) / delta + 4
    }
    h *= 60
  }
  const hi = ((Math.round(h) % 360) + 360) % 360
  const si = Math.round(s * 100)
  const li = Math.round(l * 100)
  return `hsl(${hi}, ${si}%, ${li}%)`
}

function makeSample(x: number, y: number, r: number, g: number, b: number): ColorSample {
  return {
    x,
    y,
    r,
    g,
    b,
    hex: rgbToHex(r, g, b),
    rgb: `rgb(${r}, ${g}, ${b})`,
    hsl: rgbToHslString(r, g, b),
  }
}

const displayColorValue = computed(() => {
  const s = currentSample.value
  if (!s) return '#000000'
  if (activeFormat.value === 'rgb') return s.rgb
  if (activeFormat.value === 'hsl') return s.hsl
  return s.hex
})

const hudStyle = computed(() => {
  const vw = rootEl.value?.clientWidth || window.innerWidth || 800
  const vh = rootEl.value?.clientHeight || window.innerHeight || 600
  const hudW = 224
  const hudH = gridColors.value.length > 0 ? 236 : 112
  const offset = 20

  let left = clientPos.value.x + offset
  let top = clientPos.value.y + offset
  if (left + hudW > vw - 12) {
    left = Math.max(12, clientPos.value.x - hudW - offset)
  }
  if (top + hudH > vh - 12) {
    top = Math.max(12, clientPos.value.y - hudH - offset)
  }
  return {
    left: `${Math.round(left)}px`,
    top: `${Math.round(top)}px`,
  }
})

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
    x: clamp(Math.floor(((clientX - left) / vw) * sess.pixelWidth), 0, Math.max(0, sess.pixelWidth - 1)),
    y: clamp(Math.floor(((clientY - top) / vh) * sess.pixelHeight), 0, Math.max(0, sess.pixelHeight - 1)),
  }
}

function imageToClientPoint(px: number, py: number): { x: number; y: number } {
  const sess = session.value
  if (!sess || sess.pixelWidth <= 0 || sess.pixelHeight <= 0) return clientPos.value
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
    x: left + (px / sess.pixelWidth) * vw,
    y: top + (py / sess.pixelHeight) * vh,
  }
}

function sampleFromCanvas(px: number, py: number): boolean {
  const sess = session.value
  if (!sess || !offscreenCtx || sess.pixelWidth <= 0 || sess.pixelHeight <= 0) {
    return false
  }
  try {
    const x0 = px - GRID_RADIUS
    const y0 = py - GRID_RADIUS
    const cells: string[] = new Array(GRID_SIZE * GRID_SIZE)
    let centerR = 0
    let centerG = 0
    let centerB = 0

    const readX0 = clamp(x0, 0, sess.pixelWidth - 1)
    const readY0 = clamp(y0, 0, sess.pixelHeight - 1)
    const readX1 = clamp(x0 + GRID_SIZE - 1, 0, sess.pixelWidth - 1)
    const readY1 = clamp(y0 + GRID_SIZE - 1, 0, sess.pixelHeight - 1)
    const rw = readX1 - readX0 + 1
    const rh = readY1 - readY0 + 1
    const imgData = offscreenCtx.getImageData(readX0, readY0, rw, rh).data

    for (let gy = 0; gy < GRID_SIZE; gy++) {
      const sy = clamp(y0 + gy, 0, sess.pixelHeight - 1) - readY0
      for (let gx = 0; gx < GRID_SIZE; gx++) {
        const sx = clamp(x0 + gx, 0, sess.pixelWidth - 1) - readX0
        const off = (sy * rw + sx) * 4
        const r = imgData[off] ?? 0
        const g = imgData[off + 1] ?? 0
        const b = imgData[off + 2] ?? 0
        cells[gy * GRID_SIZE + gx] = rgbToHex(r, g, b)
        if (gx === GRID_RADIUS && gy === GRID_RADIUS) {
          centerR = r
          centerG = g
          centerB = b
        }
      }
    }

    gridColors.value = cells
    currentSample.value = makeSample(px, py, centerR, centerG, centerB)
    return true
  } catch {
    return false
  }
}

async function refreshSampleAt(px: number, py: number) {
  const sess = session.value
  if (!sess) return
  const cx = clamp(px, 0, Math.max(0, sess.pixelWidth - 1))
  const cy = clamp(py, 0, Math.max(0, sess.pixelHeight - 1))
  pointerPos.value = { x: cx, y: cy }

  if (sampleFromCanvas(cx, cy)) {
    return
  }

  if (!props.api.sampleColorPickerPixel) return
  const seq = ++sampleSeq
  try {
    const sampled = await props.api.sampleColorPickerPixel(sess.sessionId, cx, cy)
    if (!unmounted && seq === sampleSeq && session.value?.sessionId === sess.sessionId) {
      currentSample.value = sampled
    }
  } catch {
    // 忽略瞬态采样失败
  }
}

function onDisplayLoaded() {
  const sess = session.value
  const el = imgEl.value
  if (!sess || !el) return
  try {
    const canvas = document.createElement('canvas')
    canvas.width = sess.pixelWidth
    canvas.height = sess.pixelHeight
    const ctx = canvas.getContext('2d', { willReadFrequently: true })
    if (ctx) {
      ctx.drawImage(el, 0, 0, sess.pixelWidth, sess.pixelHeight)
      offscreenCanvas = canvas
      offscreenCtx = ctx
      sampleFromCanvas(pointerPos.value.x, pointerPos.value.y)
    }
  } catch {
    offscreenCanvas = null
    offscreenCtx = null
  }
}

function applySession(next: ColorPickerSessionInfo | null) {
  ++sampleSeq
  offscreenCanvas = null
  offscreenCtx = null
  gridColors.value = []
  submitting.value = false
  session.value = next
  if (!next) {
    currentSample.value = null
    return
  }
  activeFormat.value =
    next.format === 'rgb' || next.format === 'hsl' ? next.format : 'hex'
  const initX = Math.floor(Math.max(0, next.pixelWidth - 1) / 2)
  const initY = Math.floor(Math.max(0, next.pixelHeight - 1) / 2)
  pointerPos.value = { x: initX, y: initY }
  clientPos.value = imageToClientPoint(initX, initY)
  void refreshSampleAt(initX, initY)
}

function onMouseMove(e: MouseEvent) {
  if (!session.value || submitting.value) return
  clientPos.value = { x: e.clientX, y: e.clientY }
  const pt = clientToImagePoint(e.clientX, e.clientY)
  void refreshSampleAt(pt.x, pt.y)
}

function setFormat(fmt: ColorFormat) {
  activeFormat.value = fmt
}

function cycleFormat(dir = 1) {
  const order: ColorFormat[] = ['hex', 'rgb', 'hsl']
  const idx = order.indexOf(activeFormat.value)
  const nextIdx = (idx + dir + order.length) % order.length
  activeFormat.value = order[nextIdx]
}

async function confirmPick() {
  const sess = session.value
  if (!sess || submitting.value || !props.api.finishColorPicker) return
  submitting.value = true
  try {
    await props.api.finishColorPicker({
      sessionId: sess.sessionId,
      x: pointerPos.value.x,
      y: pointerPos.value.y,
      format: activeFormat.value,
    })
  } finally {
    if (!unmounted) {
      submitting.value = false
    }
  }
}

function cancelPick() {
  const sid = session.value?.sessionId ?? ''
  applySession(null)
  void props.api.cancelColorPicker?.(sid)
}

function onKeyDown(e: KeyboardEvent) {
  if (!session.value) return
  if (e.key === 'Escape') {
    e.preventDefault()
    cancelPick()
    return
  }
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault()
    void confirmPick()
    return
  }
  if (e.key === 'Tab') {
    e.preventDefault()
    cycleFormat(e.shiftKey ? -1 : 1)
    return
  }
  if (!e.metaKey && !e.ctrlKey && !e.altKey) {
    if (e.key === '1') {
      e.preventDefault()
      setFormat('hex')
      return
    }
    if (e.key === '2') {
      e.preventDefault()
      setFormat('rgb')
      return
    }
    if (e.key === '3') {
      e.preventDefault()
      setFormat('hsl')
      return
    }
  }
  const step = e.shiftKey ? 10 : 1
  if (e.key === 'ArrowLeft') {
    e.preventDefault()
    const nx = clamp(pointerPos.value.x - step, 0, Math.max(0, session.value.pixelWidth - 1))
    clientPos.value = imageToClientPoint(nx, pointerPos.value.y)
    void refreshSampleAt(nx, pointerPos.value.y)
    return
  }
  if (e.key === 'ArrowRight') {
    e.preventDefault()
    const nx = clamp(pointerPos.value.x + step, 0, Math.max(0, session.value.pixelWidth - 1))
    clientPos.value = imageToClientPoint(nx, pointerPos.value.y)
    void refreshSampleAt(nx, pointerPos.value.y)
    return
  }
  if (e.key === 'ArrowUp') {
    e.preventDefault()
    const ny = clamp(pointerPos.value.y - step, 0, Math.max(0, session.value.pixelHeight - 1))
    clientPos.value = imageToClientPoint(pointerPos.value.x, ny)
    void refreshSampleAt(pointerPos.value.x, ny)
    return
  }
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    const ny = clamp(pointerPos.value.y + step, 0, Math.max(0, session.value.pixelHeight - 1))
    clientPos.value = imageToClientPoint(pointerPos.value.x, ny)
    void refreshSampleAt(pointerPos.value.x, ny)
  }
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onKeyDown)
  unsubs.push(
    props.api.onEvent('colorpicker:session', (data: ColorPickerSessionInfo) => {
      if (data && data.sessionId) {
        applySession(data)
      }
    }),
  )
  unsubs.push(
    props.api.onEvent('colorpicker:cancelled', () => {
      applySession(null)
    }),
  )
  if (props.api.getActiveColorPickerSession) {
    try {
      const existing = await props.api.getActiveColorPickerSession()
      if (!unmounted && existing && existing.sessionId && !session.value) {
        applySession(existing)
      }
    } catch {
      // 无活跃取色会话
    }
  }
})

onUnmounted(() => {
  unmounted = true
  window.removeEventListener('keydown', onKeyDown)
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div
    ref="rootEl"
    data-testid="color-picker-overlay"
    class="relative w-screen h-screen overflow-hidden select-none cursor-crosshair bg-black"
    @mousemove="onMouseMove"
    @click="confirmPick"
    @contextmenu.prevent="cancelPick"
  >
    <img
      v-if="session"
      ref="imgEl"
      data-testid="color-picker-bg"
      :src="session.displayUrl"
      alt="screen capture"
      draggable="false"
      class="w-full h-full object-fill pointer-events-none"
      @load="onDisplayLoaded"
    />

    <!-- 放大镜与颜色读数浮窗 -->
    <div
      v-if="session"
      data-testid="color-picker-hud"
      class="fixed z-30 w-56 p-2.5 rounded-xl shadow-2xl border border-white/20 bg-neutral-900/92 backdrop-blur-md text-white text-xs space-y-2"
      :style="hudStyle"
    >
      <div
        v-if="gridColors.length === GRID_SIZE * GRID_SIZE"
        data-testid="color-picker-loupe"
        class="mx-auto grid rounded-lg overflow-hidden border border-white/25"
        :style="{
          width: `${GRID_SIZE * 12}px`,
          height: `${GRID_SIZE * 12}px`,
          gridTemplateColumns: `repeat(${GRID_SIZE}, minmax(0, 1fr))`,
        }"
      >
        <div
          v-for="(hex, idx) in gridColors"
          :key="idx"
          class="border-[0.5px] border-black/15"
          :class="
            idx === GRID_RADIUS * GRID_SIZE + GRID_RADIUS
              ? 'ring-2 ring-white z-10 shadow-xs'
              : ''
          "
          :style="{ backgroundColor: hex }"
        />
      </div>

      <div class="flex items-center gap-2">
        <span
          data-testid="color-picker-swatch"
          class="w-6 h-6 rounded-md border border-white/30 shrink-0 shadow-inner"
          :style="{ backgroundColor: currentSample?.hex || '#000000' }"
        />
        <div class="min-w-0 flex-1">
          <div data-testid="color-picker-value" class="font-mono font-semibold truncate">
            {{ displayColorValue }}
          </div>
          <div data-testid="color-picker-coords" class="text-[10px] text-neutral-400 font-mono">
            X: {{ pointerPos.x }} · Y: {{ pointerPos.y }}
          </div>
        </div>
      </div>

      <div class="flex items-center justify-between gap-1 pt-1 border-t border-white/12">
        <div class="flex items-center gap-1">
          <button
            v-for="fmt in (['hex', 'rgb', 'hsl'] as ColorFormat[])"
            :key="fmt"
            type="button"
            :data-testid="`color-format-${fmt}`"
            class="px-1.5 py-0.5 rounded text-[10px] font-mono uppercase transition-colors cursor-pointer"
            :class="
              activeFormat === fmt
                ? 'bg-blue-500 text-white font-semibold'
                : 'bg-white/10 text-neutral-300 hover:bg-white/20'
            "
            @click.stop="setFormat(fmt)"
          >
            {{ fmt }}
          </button>
        </div>
        <span class="text-[10px] text-neutral-400">单击复制 · Tab 切格式</span>
      </div>
    </div>
  </div>
</template>
