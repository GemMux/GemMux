import { useCallback, useEffect, useState } from 'react'
import { REDACTED_SENTINEL, THEME_STORAGE_KEY, type ThemeMode } from '../types'

export function formatErrorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err)
  try {
    const parsed = JSON.parse(raw) as { error?: string }
    if (parsed && typeof parsed.error === 'string' && parsed.error.trim()) {
      return parsed.error.trim()
    }
  } catch {
    // Non-JSON error text
  }
  return raw
}

export function isRedactedSecret(val?: string): boolean {
  const trimmed = (val || '').trim()
  return !trimmed || trimmed === REDACTED_SENTINEL
}

export function sanitizeProxyURL(raw?: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    parsed.username = ''
    parsed.password = ''
    parsed.search = ''
    parsed.hash = ''
    return parsed
      .toString()
      .replace(/\/$/, parsed.pathname === '/' && !trimmed.endsWith('/') ? '' : '/')
  } catch {
    const schemeIdx = trimmed.indexOf('://')
    if (schemeIdx > 0) {
      return `${trimmed.slice(0, schemeIdx + 3)}<redacted>`
    }
    return '<redacted>'
  }
}

export function formatStatusLabel(code: number): string {
  const labels: Record<number, string> = {
    200: '200 OK',
    400: '400 Bad Request',
    401: '401 Unauthorized',
    403: '403 Forbidden',
    404: '404 Not Found',
    429: '429 Rate Limit',
    500: '500 Internal Error',
    502: '502 Bad Gateway',
    503: '503 Unavailable',
    504: '504 Timeout',
  }
  return labels[code] || String(code)
}

export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Fall back to execCommand below
  }
  try {
    const textarea = document.createElement('textarea')
    textarea.value = text
    textarea.setAttribute('readonly', '')
    textarea.style.position = 'fixed'
    textarea.style.top = '-9999px'
    textarea.style.opacity = '0'
    document.body.appendChild(textarea)
    textarea.focus()
    textarea.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(textarea)
    return ok
  } catch {
    return false
  }
}

export function useTheme(): { theme: ThemeMode; toggleTheme: () => void } {
  const [theme, setTheme] = useState<ThemeMode>(() => {
    try {
      const saved = localStorage.getItem(THEME_STORAGE_KEY)
      if (saved === 'dark' || saved === 'light') return saved
      if (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches) {
        return 'dark'
      }
    } catch {
      // ignore storage errors
    }
    return 'light'
  })

  useEffect(() => {
    const root = document.documentElement
    if (theme === 'dark') {
      root.classList.add('dark')
    } else {
      root.classList.remove('dark')
    }
    try {
      localStorage.setItem(THEME_STORAGE_KEY, theme)
    } catch {
      // ignore storage errors
    }
  }, [theme])

  const toggleTheme = useCallback(() => {
    setTheme((prev) => (prev === 'dark' ? 'light' : 'dark'))
  }, [])

  return { theme, toggleTheme }
}

export function formatByteSize(bytes?: number): string {
  if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes <= 0) return ''
  if (bytes < 1024) return `${Math.round(bytes)} B`
  const kb = bytes / 1024
  if (kb < 1024) return `${kb >= 100 ? Math.round(kb) : kb.toFixed(1).replace(/\.0$/, '')} KB`
  const mb = kb / 1024
  return `${mb.toFixed(1).replace(/\.0$/, '')} MB`
}

export function computeLineDiffStats(before: string, after: string): {
  added: number
  removed: number
} {
  if (before === after) return { added: 0, removed: 0 }
  const aLines = before ? before.split('\n') : []
  const bLines = after ? after.split('\n') : []
  const aCounts = new Map<string, number>()
  for (const l of aLines) aCounts.set(l, (aCounts.get(l) || 0) + 1)
  let unchanged = 0
  for (const l of bLines) {
    const c = aCounts.get(l) || 0
    if (c > 0) {
      unchanged++
      aCounts.set(l, c - 1)
    }
  }
  return {
    added: Math.max(0, bLines.length - unchanged),
    removed: Math.max(0, aLines.length - unchanged),
  }
}
