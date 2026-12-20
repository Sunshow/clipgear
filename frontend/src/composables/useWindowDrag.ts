import { createTouchDoubleTap, findTouchById, getFirstTouch } from './useTouchGestures'

const DRAG_THRESHOLD_PX = 2
const TOUCH_DRAG_THRESHOLD_PX = 6

export function isInteractiveDragExcluded(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  return Boolean(
    target.closest('button, input, textarea, select, a, [role="button"], [data-no-drag]'),
  )
}

function isInsideScrollableStrip(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  // 显式拖拽手柄即使位于横向滚动容器内部也优先响应窗口拖拽
  if (target.closest('[data-testid$="-drag-handle"]')) return false
  const strip = target.closest('.overflow-x-auto')
  if (!strip) return false
  return strip.scrollWidth > strip.clientWidth + 2
}

export function useWindowDrag(onStartDrag: () => void, onResetPosition?: () => void) {
  let dragCandidate: { startX: number; startY: number } | null = null
  let touchCandidate: { id: number; startX: number; startY: number } | null = null
  let lastTouchAt = 0

  const handleDoubleTap = createTouchDoubleTap<'handle'>({
    excludeSelector: null,
    onDoubleTap: () => {
      clearDragCandidate()
      onResetPosition?.()
    },
  })

  function clearMouseCandidate() {
    if (!dragCandidate) return
    dragCandidate = null
    window.removeEventListener('mousemove', onWindowDragMouseMove, true)
    window.removeEventListener('mouseup', onWindowDragMouseUp, true)
  }

  function clearTouchCandidate() {
    if (!touchCandidate) return
    touchCandidate = null
    window.removeEventListener('touchmove', onWindowDragTouchMove, true)
    window.removeEventListener('touchend', onWindowDragTouchEnd, true)
    window.removeEventListener('touchcancel', onWindowDragTouchEnd, true)
  }

  function clearDragCandidate() {
    clearMouseCandidate()
    clearTouchCandidate()
  }

  function onWindowDragMouseMove(e: MouseEvent) {
    if (!dragCandidate) return
    if (typeof e.buttons === 'number' && (e.buttons & 1) === 0) {
      clearMouseCandidate()
      return
    }
    const dx = e.clientX - dragCandidate.startX
    const dy = e.clientY - dragCandidate.startY
    if (dx * dx + dy * dy < DRAG_THRESHOLD_PX * DRAG_THRESHOLD_PX) {
      return
    }
    clearDragCandidate()
    onStartDrag()
  }

  function onWindowDragMouseUp() {
    clearMouseCandidate()
  }

  function onDragAreaMouseDown(e: MouseEvent) {
    if (lastTouchAt > 0 && Date.now() - lastTouchAt < 500) {
      return
    }
    if (e.button !== 0 || isInteractiveDragExcluded(e.target)) {
      return
    }
    e.preventDefault()
    if (e.detail > 1) {
      clearDragCandidate()
      return
    }
    clearDragCandidate()
    dragCandidate = { startX: e.clientX, startY: e.clientY }
    window.addEventListener('mousemove', onWindowDragMouseMove, true)
    window.addEventListener('mouseup', onWindowDragMouseUp, true)
  }

  function onWindowDragTouchMove(e: TouchEvent) {
    handleDoubleTap.onTouchMove(e)
    if (!touchCandidate) return
    const pt = findTouchById(e.touches, touchCandidate.id) ?? getFirstTouch(e.touches)
    if (!pt) {
      clearTouchCandidate()
      return
    }
    const dx = pt.clientX - touchCandidate.startX
    const dy = pt.clientY - touchCandidate.startY
    if (dx * dx + dy * dy < TOUCH_DRAG_THRESHOLD_PX * TOUCH_DRAG_THRESHOLD_PX) {
      return
    }
    clearDragCandidate()
    handleDoubleTap.reset()
    onStartDrag()
  }

  function onWindowDragTouchEnd() {
    lastTouchAt = Date.now()
    clearTouchCandidate()
  }

  function onDragAreaTouchStart(e: TouchEvent) {
    lastTouchAt = Date.now()
    if (!e.touches || e.touches.length !== 1 || isInteractiveDragExcluded(e.target)) {
      clearTouchCandidate()
      return
    }
    if (isInsideScrollableStrip(e.target)) {
      clearTouchCandidate()
      return
    }
    const pt = getFirstTouch(e.touches)
    if (!pt) return
    clearDragCandidate()
    touchCandidate = { id: pt.identifier, startX: pt.clientX, startY: pt.clientY }
    window.addEventListener('touchmove', onWindowDragTouchMove, true)
    window.addEventListener('touchend', onWindowDragTouchEnd, true)
    window.addEventListener('touchcancel', onWindowDragTouchEnd, true)
  }

  function onDragHandleDblClick() {
    if (handleDoubleTap.shouldIgnoreNativeDblClick()) return
    clearDragCandidate()
    onResetPosition?.()
  }

  function onDragHandleTouchStart(e: TouchEvent) {
    lastTouchAt = Date.now()
    handleDoubleTap.onTouchStart(e, 'handle')
  }

  function onDragHandleTouchEnd(e: TouchEvent) {
    lastTouchAt = Date.now()
    handleDoubleTap.onTouchEnd(e)
  }

  function onDragHandleTouchCancel() {
    handleDoubleTap.onTouchCancel()
  }

  return {
    onDragAreaMouseDown,
    onDragAreaTouchStart,
    onDragHandleDblClick,
    onDragHandleTouchStart,
    onDragHandleTouchEnd,
    onDragHandleTouchCancel,
    clearDragCandidate,
  }
}
