const DRAG_THRESHOLD_PX = 2

export function isInteractiveDragExcluded(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  return Boolean(
    target.closest('button, input, textarea, select, a, [role="button"], [data-no-drag]'),
  )
}

export function useWindowDrag(onStartDrag: () => void) {
  let dragCandidate: { startX: number; startY: number } | null = null

  function clearDragCandidate() {
    if (!dragCandidate) return
    dragCandidate = null
    window.removeEventListener('mousemove', onWindowDragMouseMove, true)
    window.removeEventListener('mouseup', onWindowDragMouseUp, true)
  }

  function onWindowDragMouseMove(e: MouseEvent) {
    if (!dragCandidate) return
    if (typeof e.buttons === 'number' && (e.buttons & 1) === 0) {
      clearDragCandidate()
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
    clearDragCandidate()
  }

  function onDragAreaMouseDown(e: MouseEvent) {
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

  return {
    onDragAreaMouseDown,
    clearDragCandidate,
  }
}
