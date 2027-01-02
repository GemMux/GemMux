import { useRef, useState } from 'react'
import { Check, Copy, Eye, EyeOff, KeyRound, LogOut, ShieldAlert, Sparkles } from 'lucide-react'
import { DEFAULT_ADMIN_SECRET } from '../types'
import { copyToClipboard } from '../lib/format'
import { useOverlayFocus } from '../lib/useOverlayFocus'

interface ForceChangeSecretModalProps {
  open: boolean
  onSubmit: (newSecret: string) => Promise<void>
  onSignOut: () => void
}

function generateStrongSecret(length = 32): string {
  const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789-_!@#%'
  const bytes = new Uint8Array(length)
  crypto.getRandomValues(bytes)
  let out = ''
  for (let i = 0; i < length; i++) {
    out += alphabet[bytes[i] % alphabet.length]
  }
  return out
}

export function ForceChangeSecretModal({
  open,
  onSubmit,
  onSignOut,
}: ForceChangeSecretModalProps) {
  const [newSecret, setNewSecret] = useState('')
  const [confirmSecret, setConfirmSecret] = useState('')
  const [revealed, setRevealed] = useState(false)
  const [copied, setCopied] = useState(false)
  const [copyWarning, setCopyWarning] = useState('')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const dialogRef = useRef<HTMLDivElement>(null)
  const newSecretInputRef = useRef<HTMLInputElement>(null)

  useOverlayFocus({
    open,
    containerRef: dialogRef,
    trapFocus: true,
    initialFocusRef: newSecretInputRef,
    dismissible: false,
  })

  if (!open) return null

  const handleGenerate = () => {
    const generated = generateStrongSecret(32)
    setNewSecret(generated)
    setConfirmSecret(generated)
    setRevealed(true)
    setCopied(false)
    setCopyWarning('')
    setError('')
  }

  const handleCopy = async () => {
    const value = newSecret.trim()
    if (!value) return
    const ok = await copyToClipboard(value)
    if (ok) {
      setCopied(true)
      setCopyWarning('')
      window.setTimeout(() => setCopied(false), 2500)
    } else {
      setCopyWarning('Clipboard unavailable — reveal and save this secret manually before continuing.')
    }
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    const trimmed = newSecret.trim()
    if (trimmed.length < 8) {
      setError('New admin secret must be at least 8 characters long.')
      return
    }
    if (trimmed === DEFAULT_ADMIN_SECRET) {
      setError(`New admin secret cannot be the insecure default (${DEFAULT_ADMIN_SECRET}).`)
      return
    }
    if (trimmed !== confirmSecret.trim()) {
      setError('Confirmation does not match the new admin secret.')
      return
    }
    setSaving(true)
    setError('')
    try {
      await onSubmit(trimmed)
      setNewSecret('')
      setConfirmSecret('')
      setRevealed(false)
      setCopied(false)
      setCopyWarning('')
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/75 p-4 backdrop-blur-xs">
      <div
        ref={dialogRef}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby="force-rotate-title"
        aria-describedby="force-rotate-desc"
        className="w-full max-w-md rounded-lg border border-amber-500/60 dark:border-amber-500/50 bg-white dark:bg-[#111827] shadow-2xl overflow-hidden"
      >
        <div className="border-b border-amber-200 dark:border-amber-500/30 bg-amber-50 dark:bg-amber-500/10 px-6 py-4 flex items-start gap-3">
          <ShieldAlert
            className="h-5 w-5 text-amber-700 dark:text-amber-400 shrink-0 mt-0.5"
            aria-hidden="true"
          />
          <div>
            <h2
              id="force-rotate-title"
              className="text-base font-bold text-slate-900 dark:text-slate-50"
            >
              Default Admin Secret Detected
            </h2>
            <p
              id="force-rotate-desc"
              className="mt-1 text-xs text-slate-700 dark:text-slate-300 leading-relaxed"
            >
              You signed in using the default bootstrap secret{' '}
              <code className="font-mono font-semibold text-amber-900 dark:text-amber-300">
                {DEFAULT_ADMIN_SECRET}
              </code>
              . Set a strong replacement secret before accessing the GemMux Control Plane.
            </p>
          </div>
        </div>

        <form onSubmit={(e) => void handleSubmit(e)} className="p-6 space-y-4">
          <div className="flex items-center justify-between gap-2">
            <button
              type="button"
              onClick={handleGenerate}
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-md border border-blue-200 dark:border-blue-500/40 bg-blue-50 dark:bg-blue-500/10 px-2.5 py-1.5 text-xs font-medium text-blue-700 dark:text-blue-300 hover:bg-blue-100 dark:hover:bg-blue-500/20 transition-colors cursor-pointer disabled:opacity-50"
            >
              <Sparkles className="h-3.5 w-3.5" />
              Generate Strong Secret
            </button>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => setRevealed((v) => !v)}
                aria-label={revealed ? 'Hide admin secret' : 'Reveal admin secret'}
                className="inline-flex items-center gap-1 rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1.5 text-xs font-mono text-slate-700 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800 transition-colors cursor-pointer"
              >
                {revealed ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                {revealed ? 'Hide' : 'Show'}
              </button>
              <button
                type="button"
                onClick={() => void handleCopy()}
                disabled={!newSecret.trim()}
                className="inline-flex items-center gap-1 rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1.5 text-xs font-mono text-slate-700 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800 transition-colors cursor-pointer disabled:opacity-40"
              >
                {copied ? <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                {copied ? 'Copied' : 'Copy'}
              </button>
            </div>
          </div>

          <div className="space-y-1.5">
            <label
              htmlFor="new-admin-secret"
              className="block text-xs font-mono font-semibold uppercase tracking-wider text-slate-700 dark:text-slate-300"
            >
              New Admin Secret
            </label>
            <input
              ref={newSecretInputRef}
              id="new-admin-secret"
              type={revealed ? 'text' : 'password'}
              autoComplete="new-password"
              value={newSecret}
              onChange={(e) => {
                setNewSecret(e.target.value)
                setCopied(false)
              }}
              placeholder="Minimum 8 characters"
              className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2 font-mono text-sm text-slate-900 dark:text-slate-50 placeholder-slate-400 focus:border-blue-600 dark:focus:border-blue-400"
            />
          </div>

          <div className="space-y-1.5">
            <label
              htmlFor="confirm-admin-secret"
              className="block text-xs font-mono font-semibold uppercase tracking-wider text-slate-700 dark:text-slate-300"
            >
              Confirm New Admin Secret
            </label>
            <input
              id="confirm-admin-secret"
              type={revealed ? 'text' : 'password'}
              autoComplete="new-password"
              value={confirmSecret}
              onChange={(e) => setConfirmSecret(e.target.value)}
              placeholder="Re-enter new secret"
              className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2 font-mono text-sm text-slate-900 dark:text-slate-50 placeholder-slate-400 focus:border-blue-600 dark:focus:border-blue-400"
            />
          </div>

          {copyWarning && (
            <div
              role="status"
              className="rounded-md border border-amber-200 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-3 py-2 font-mono text-xs text-amber-800 dark:text-amber-200"
            >
              {copyWarning}
            </div>
          )}

          {error && (
            <div
              role="alert"
              className="rounded-md border border-red-200 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-3 py-2 font-mono text-xs text-red-700 dark:text-red-300"
            >
              {error}
            </div>
          )}

          <p className="text-xs text-slate-600 dark:text-slate-400">
            Save this secret in your password manager before continuing. Submitting atomically
            updates <code className="font-mono">server.admin_secret</code> in{' '}
            <code className="font-mono">config.yaml</code> and unlocks the console.
          </p>

          <div className="flex items-center justify-between gap-3 pt-2">
            <button
              type="button"
              onClick={onSignOut}
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 px-3 py-2 text-xs font-mono text-slate-700 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800 transition-colors cursor-pointer disabled:opacity-50"
            >
              <LogOut className="h-3.5 w-3.5" />
              Sign Out
            </button>
            <button
              type="submit"
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-md bg-slate-900 dark:bg-blue-600 px-4 py-2 text-xs font-semibold text-white hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50"
            >
              <KeyRound className="h-3.5 w-3.5" />
              {saving ? 'Updating Secret…' : 'Update Admin Secret & Continue'}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
