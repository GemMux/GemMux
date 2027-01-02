export interface OverlayStackEntry {
  isDismissible: () => boolean
  onEscape?: () => void
}

interface InternalOverlayEntry extends OverlayStackEntry {
  id: number
}

let nextOverlayId = 1
const overlayStack: InternalOverlayEntry[] = []
let listenerAttached = false

function handleGlobalKeyDown(event: KeyboardEvent) {
  if (event.key !== 'Escape' || event.isComposing) return
  const top = overlayStack[overlayStack.length - 1]
  if (!top) return

  event.preventDefault()
  event.stopPropagation()

  if (top.isDismissible() && top.onEscape) {
    top.onEscape()
  }
}

function syncListener() {
  if (typeof window === 'undefined') return
  if (overlayStack.length > 0 && !listenerAttached) {
    window.addEventListener('keydown', handleGlobalKeyDown)
    listenerAttached = true
  } else if (overlayStack.length === 0 && listenerAttached) {
    window.removeEventListener('keydown', handleGlobalKeyDown)
    listenerAttached = false
  }
}

export interface OverlayRegistration {
  id: number
  unregister: () => void
}

/**
 * Registers an open overlay on the shared LIFO stack.
 * Escape events are routed exclusively to the topmost entry; if that entry is
 * non-dismissible, Escape is consumed and never leaks to underlying overlays.
 */
export function registerOverlay(entry: OverlayStackEntry): OverlayRegistration {
  const id = nextOverlayId++
  overlayStack.push({ id, ...entry })
  syncListener()

  let active = true
  return {
    id,
    unregister: () => {
      if (!active) return
      active = false
      const idx = overlayStack.findIndex((item) => item.id === id)
      if (idx !== -1) {
        overlayStack.splice(idx, 1)
      }
      syncListener()
    },
  }
}

export function isTopOverlay(id: number): boolean {
  const top = overlayStack[overlayStack.length - 1]
  return Boolean(top && top.id === id)
}

export function getOverlayStackSize(): number {
  return overlayStack.length
}
