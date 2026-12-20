export interface TouchPoint {
  identifier: number
  clientX: number
  clientY: number
  target: EventTarget | null
}

const DEFAULT_INTERACTIVE_EXCLUDE =
  'button, input, textarea, select, a, [role="button"], [data-no-touch-gesture]'

export function getFirstTouch(list: TouchList | ArrayLike<Touch> | undefined | null): TouchPoint | null {
  if (!list || list.length === 0) return null
  const t = list[0]
  if (!t) return null
  return {
    identifier: typeof t.identifier === 'number' ? t.identifier : 0,
    clientX: t.clientX,
    clientY: t.clientY,
    target: t.target ?? null,
  }
}

export function findTouchById(
  list: TouchList | ArrayLike<Touch> | undefined | null,
  id: number,
): TouchPoint | null {
  if (!list) return null
  for (let i = 0; i < list.length; i++) {
    const t = list[i]
    if (!t) continue
    const tid = typeof t.identifier === 'number' ? t.identifier : 0
    if (tid === id) {
      return {
        identifier: tid,
        clientX: t.clientX,
        clientY: t.clientY,
        target: t.target ?? null,
      }
    }
  }
  return null
}

export function suppressNextSyntheticClick(timeoutMs = 450): void {
  if (typeof window === 'undefined') return
  let timer: ReturnType<typeof setTimeout> | null = null
  const onCaptureClick = (ev: MouseEvent) => {
    cleanup()
    ev.preventDefault()
    ev.stopPropagation()
    ev.stopImmediatePropagation()
  }
  const cleanup = () => {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
    window.removeEventListener('click', onCaptureClick, true)
  }
  window.addEventListener('click', onCaptureClick, true)
  timer = setTimeout(cleanup, timeoutMs)
}

export interface TouchLongPressOptions<T = void> {
  delayMs?: number
  moveTolerancePx?: number
  excludeSelector?: string | null
  onLongPress: (info: { x: number; y: number; payload: T; event: TouchEvent }) => void
}

export function createTouchLongPress<T = void>(options: TouchLongPressOptions<T>) {
  const delayMs = options.delayMs ?? 460
  const moveTolerancePx = options.moveTolerancePx ?? 12
  const excludeSelector =
    options.excludeSelector === undefined ? DEFAULT_INTERACTIVE_EXCLUDE : options.excludeSelector

  let timer: ReturnType<typeof setTimeout> | null = null
  let activeTouchId: number | null = null
  let startX = 0
  let startY = 0
  let fired = false
  let lastFiredAt = 0

  function clearTimer() {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
  }

  function cancel() {
    clearTimer()
    activeTouchId = null
    fired = false
  }

  function onTouchStart(e: TouchEvent, payload: T) {
    if (!e.touches || e.touches.length !== 1) {
      cancel()
      return
    }
    if (excludeSelector && e.target instanceof Element && e.target.closest(excludeSelector)) {
      return
    }
    const pt = getFirstTouch(e.touches)
    if (!pt) return
    clearTimer()
    activeTouchId = pt.identifier
    startX = pt.clientX
    startY = pt.clientY
    fired = false

    timer = setTimeout(() => {
      timer = null
      if (activeTouchId === null) return
      fired = true
      lastFiredAt = Date.now()
      options.onLongPress({ x: startX, y: startY, payload, event: e })
    }, delayMs)
  }

  function onTouchMove(e: TouchEvent) {
    if (activeTouchId === null || fired) return
    const pt = findTouchById(e.touches, activeTouchId) ?? getFirstTouch(e.touches)
    if (!pt) {
      cancel()
      return
    }
    const dx = pt.clientX - startX
    const dy = pt.clientY - startY
    if (dx * dx + dy * dy > moveTolerancePx * moveTolerancePx) {
      cancel()
    }
  }

  function onTouchEnd(e: TouchEvent) {
    clearTimer()
    const wasFired = fired
    activeTouchId = null
    fired = false
    if (wasFired) {
      if (e.cancelable) {
        e.preventDefault()
      }
      suppressNextSyntheticClick()
    }
  }

  function onTouchCancel() {
    cancel()
  }

  function shouldIgnoreContextMenu(): boolean {
    return lastFiredAt > 0 && Date.now() - lastFiredAt < 650
  }

  return {
    onTouchStart,
    onTouchMove,
    onTouchEnd,
    onTouchCancel,
    cancel,
    shouldIgnoreContextMenu,
  }
}

export interface TouchDoubleTapOptions<K = string> {
  maxIntervalMs?: number
  maxDistancePx?: number
  moveTolerancePx?: number
  excludeSelector?: string | null
  onDoubleTap: (info: { key: K; x: number; y: number; event: TouchEvent }) => void
}

export function createTouchDoubleTap<K = string>(options: TouchDoubleTapOptions<K>) {
  const maxIntervalMs = options.maxIntervalMs ?? 340
  const maxDistancePx = options.maxDistancePx ?? 28
  const moveTolerancePx = options.moveTolerancePx ?? 12
  const excludeSelector =
    options.excludeSelector === undefined ? DEFAULT_INTERACTIVE_EXCLUDE : options.excludeSelector

  let currentTouch: {
    id: number
    key: K
    startX: number
    startY: number
    startedAt: number
    moved: boolean
  } | null = null

  let lastTap: {
    key: K
    x: number
    y: number
    at: number
  } | null = null

  let lastDoubleTapAt = 0

  function onTouchStart(e: TouchEvent, key: K) {
    if (!e.touches || e.touches.length !== 1) {
      currentTouch = null
      lastTap = null
      return
    }
    if (excludeSelector && e.target instanceof Element && e.target.closest(excludeSelector)) {
      currentTouch = null
      return
    }
    const pt = getFirstTouch(e.touches)
    if (!pt) return
    currentTouch = {
      id: pt.identifier,
      key,
      startX: pt.clientX,
      startY: pt.clientY,
      startedAt: Date.now(),
      moved: false,
    }
  }

  function onTouchMove(e: TouchEvent) {
    if (!currentTouch || currentTouch.moved) return
    const pt = findTouchById(e.touches, currentTouch.id) ?? getFirstTouch(e.touches)
    if (!pt) return
    const dx = pt.clientX - currentTouch.startX
    const dy = pt.clientY - currentTouch.startY
    if (dx * dx + dy * dy > moveTolerancePx * moveTolerancePx) {
      currentTouch.moved = true
      lastTap = null
    }
  }

  function onTouchEnd(e: TouchEvent, isLongPressConsumed = false) {
    const cur = currentTouch
    currentTouch = null
    if (!cur || cur.moved || isLongPressConsumed) {
      if (isLongPressConsumed) {
        lastTap = null
      }
      return
    }
    const now = Date.now()
    if (now - cur.startedAt > 360) {
      lastTap = null
      return
    }
    const pt = findTouchById(e.changedTouches, cur.id) ?? getFirstTouch(e.changedTouches)
    const endX = pt ? pt.clientX : cur.startX
    const endY = pt ? pt.clientY : cur.startY

    if (
      lastTap &&
      lastTap.key === cur.key &&
      now - lastTap.at <= maxIntervalMs &&
      (endX - lastTap.x) * (endX - lastTap.x) + (endY - lastTap.y) * (endY - lastTap.y) <=
        maxDistancePx * maxDistancePx
    ) {
      lastTap = null
      lastDoubleTapAt = now
      if (e.cancelable) {
        e.preventDefault()
      }
      options.onDoubleTap({ key: cur.key, x: endX, y: endY, event: e })
      return
    }

    lastTap = {
      key: cur.key,
      x: endX,
      y: endY,
      at: now,
    }
  }

  function onTouchCancel() {
    currentTouch = null
  }

  function reset() {
    currentTouch = null
    lastTap = null
  }

  function shouldIgnoreNativeDblClick(): boolean {
    return lastDoubleTapAt > 0 && Date.now() - lastDoubleTapAt < 500
  }

  return {
    onTouchStart,
    onTouchMove,
    onTouchEnd,
    onTouchCancel,
    reset,
    shouldIgnoreNativeDblClick,
  }
}
