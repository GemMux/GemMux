import { useEffect, useRef, type RefObject } from 'react'
import { isTopOverlay, registerOverlay } from './overlayStack'

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'area[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'iframe',
  'object',
  'embed',
  '[contenteditable="true"]',
  '[tabindex]:not([tabindex="-1"])',
].join(', ')

function isElementVisible(el: HTMLElement): boolean {
  if (!el.isConnected) return false
  if (el.closest('[hidden], [inert]')) return false
  if (typeof el.checkVisibility === 'function') {
    return el.checkVisibility({ checkOpacity: false, checkVisibilityCSS: true })
  }
  let current: HTMLElement | null = el
  while (current) {
    const style = window.getComputedStyle(current)
    if (style.display === 'none' || style.visibility === 'hidden') return false
    current = current.parentElement
  }
  return true
}

function isFocusable(el: HTMLElement | null | undefined): el is HTMLElement {
  if (!el || !el.isConnected) return false
  if (el.hasAttribute('disabled') || el.getAttribute('aria-hidden') === 'true') return false
  return isElementVisible(el)
}

export function getFocusableElements(container: HTMLElement): HTMLElement[] {
  const nodes = container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)
  const result: HTMLElement[] = []
  for (const node of nodes) {
    if (isFocusable(node)) {
      result.push(node)
    }
  }
  return result
}

function focusElementSafe(el: HTMLElement | null | undefined): boolean {
  if (!el || !el.isConnected) return false
  try {
    el.focus()
    return true
  } catch {
    return false
  }
}

function restoreFocus(
  preferred: HTMLElement | null | undefined,
  previous: HTMLElement | null | undefined,
) {
  if (isFocusable(preferred) && focusElementSafe(preferred)) {
    return
  }
  if (isFocusable(previous) && focusElementSafe(previous)) {
    return
  }
  const fallback =
    document.getElementById('main-content') ??
    document.querySelector<HTMLElement>('main, [role="main"]')
  if (fallback && fallback.isConnected) {
    if (!fallback.hasAttribute('tabindex')) {
      fallback.setAttribute('tabindex', '-1')
    }
    focusElementSafe(fallback)
  }
}

export interface UseOverlayFocusOptions {
  open: boolean
  containerRef: RefObject<HTMLElement | null>
  trapFocus: boolean
  initialFocusRef?: RefObject<HTMLElement | null>
  returnFocusRef?: RefObject<HTMLElement | null>
  dismissible?: boolean
  onEscape?: () => void
  /**
   * Optional identity key for overlays that can switch targets while staying open
   * (e.g. selecting a different row while Request Inspector is already open).
   */
  focusTriggerKey?: string | number | null
}

export function useOverlayFocus({
  open,
  containerRef,
  trapFocus,
  initialFocusRef,
  returnFocusRef,
  dismissible,
  onEscape,
  focusTriggerKey,
}: UseOverlayFocusOptions) {
  const onEscapeRef = useRef(onEscape)
  const dismissibleRef = useRef(dismissible ?? Boolean(onEscape))
  const trapFocusRef = useRef(trapFocus)
  const previousFocusRef = useRef<HTMLElement | null>(null)
  const wasOpenRef = useRef(false)
  const lastTriggerKeyRef = useRef<string | number | null | undefined>(focusTriggerKey)

  onEscapeRef.current = onEscape
  dismissibleRef.current = dismissible ?? Boolean(onEscape)
  trapFocusRef.current = trapFocus

  // Register on the shared LIFO overlay stack and manage Tab focus trapping.
  useEffect(() => {
    if (!open) return

    const registration = registerOverlay({
      isDismissible: () => dismissibleRef.current,
      onEscape: () => onEscapeRef.current?.(),
    })

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || !trapFocusRef.current) return
      if (!isTopOverlay(registration.id)) return

      const container = containerRef.current
      if (!container) return

      // Recompute focusable descendants on every Tab press so dynamically
      // disabled controls (e.g. while busy/saving) are skipped immediately.
      const focusables = getFocusableElements(container)
      if (focusables.length === 0) {
        event.preventDefault()
        focusElementSafe(container)
        return
      }

      const first = focusables[0]
      const last = focusables[focusables.length - 1]
      const active = document.activeElement instanceof HTMLElement ? document.activeElement : null

      if (!active || !container.contains(active) || active === container) {
        event.preventDefault()
        focusElementSafe(event.shiftKey ? last : first)
        return
      }

      if (event.shiftKey) {
        if (active === first) {
          event.preventDefault()
          focusElementSafe(last)
        }
      } else if (active === last) {
        event.preventDefault()
        focusElementSafe(first)
      }
    }

    window.addEventListener('keydown', handleKeyDown)
    return () => {
      window.removeEventListener('keydown', handleKeyDown)
      registration.unregister()
    }
  }, [open, containerRef])

  // Manage initial focus on open (or target switch) and focus restoration on close.
  useEffect(() => {
    const container = containerRef.current
    const active = document.activeElement instanceof HTMLElement ? document.activeElement : null

    if (open) {
      const openedNow = !wasOpenRef.current
      const triggerChanged =
        wasOpenRef.current &&
        focusTriggerKey !== undefined &&
        focusTriggerKey !== lastTriggerKeyRef.current

      if (openedNow || (triggerChanged && (!container || !active || !container.contains(active)))) {
        if (active && (!container || !container.contains(active))) {
          previousFocusRef.current = active
        }
        if (container) {
          const initialTarget = initialFocusRef?.current
          if (isFocusable(initialTarget)) {
            focusElementSafe(initialTarget)
          } else {
            const focusables = getFocusableElements(container)
            if (focusables.length > 0) {
              focusElementSafe(focusables[0])
            } else {
              focusElementSafe(container)
            }
          }
        }
      }

      wasOpenRef.current = true
      lastTriggerKeyRef.current = focusTriggerKey
      return
    }

    if (wasOpenRef.current) {
      wasOpenRef.current = false
      lastTriggerKeyRef.current = focusTriggerKey
      const previous = previousFocusRef.current
      previousFocusRef.current = null
      restoreFocus(returnFocusRef?.current, previous)
    }
  }, [open, focusTriggerKey, containerRef, initialFocusRef, returnFocusRef])

  // Restore focus if the component unmounts while open.
  useEffect(() => {
    return () => {
      if (wasOpenRef.current) {
        wasOpenRef.current = false
        const previous = previousFocusRef.current
        previousFocusRef.current = null
        restoreFocus(returnFocusRef?.current, previous)
      }
    }
  }, [returnFocusRef])
}
