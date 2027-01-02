import { useEffect, useRef, useState } from 'react'
import { Check, Copy, ShieldCheck, X } from 'lucide-react'
import type { RegistryPlugin } from '../types'
import { formatByteSize } from '../lib/format'
import { useOverlayFocus } from '../lib/useOverlayFocus'
import { StatusPill } from './MetricCard'

export interface PluginInstallPermissions {
  allow_http: boolean
  allowed_hosts: string[]
}

interface PluginPermissionModalProps {
  plugin: RegistryPlugin | null
  installing: boolean
  copiedKey: string
  onCopy: (value: string, label: string) => void
  onClose: () => void
  onConfirm: (plugin: RegistryPlugin, permissions: PluginInstallPermissions) => Promise<void>
}

export function PluginPermissionModal({
  plugin,
  installing,
  copiedKey,
  onCopy,
  onClose,
  onConfirm,
}: PluginPermissionModalProps) {
  const [allowHTTP, setAllowHTTP] = useState(false)
  const [selectedHosts, setSelectedHosts] = useState<string[]>([])
  const dialogRef = useRef<HTMLDivElement>(null)
  const closeButtonRef = useRef<HTMLButtonElement>(null)

  const declaredHosts = plugin?.allowed_hosts || []

  useEffect(() => {
    if (!plugin) return
    setAllowHTTP(Boolean(plugin.allow_http))
    setSelectedHosts(plugin.allowed_hosts ? [...plugin.allowed_hosts] : [])
  }, [plugin])

  useOverlayFocus({
    open: Boolean(plugin),
    containerRef: dialogRef,
    trapFocus: true,
    initialFocusRef: closeButtonRef,
    dismissible: !installing,
    onEscape: onClose,
  })

  if (!plugin) return null

  const metaParts = [plugin.author, plugin.license, formatByteSize(plugin.size_bytes)].filter(
    Boolean,
  )
  const selectedSet = new Set(selectedHosts)
  const effectiveHostCount = allowHTTP ? selectedHosts.length : 0
  const canToggleHTTP = plugin.allow_http || declaredHosts.length > 0
  const isUpdate = Boolean(plugin.update_available)
  const actionVerb = isUpdate ? 'Update' : 'Install'

  const toggleHost = (host: string) => {
    setSelectedHosts((prev) =>
      prev.includes(host) ? prev.filter((h) => h !== host) : [...prev, host],
    )
  }

  const handleConfirm = async () => {
    await onConfirm(plugin, {
      allow_http: allowHTTP,
      allowed_hosts: allowHTTP ? declaredHosts.filter((h) => selectedSet.has(h)) : [],
    })
  }

  const primaryLabel = installing
    ? 'Verifying SHA-256…'
    : !allowHTTP
      ? `${actionVerb} (HTTP Disabled)`
      : `${actionVerb} with ${effectiveHostCount} Host${effectiveHostCount === 1 ? '' : 's'}`

  const footerHint = !allowHTTP
    ? 'Outbound HTTP will be disabled in config.yaml'
    : effectiveHostCount === 0
      ? 'No outbound hosts selected — all HTTP calls will be blocked'
      : 'Only checked hosts will be persisted'

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/55 p-4 sm:p-6 backdrop-blur-[1px]"
      onClick={() => {
        if (!installing) onClose()
      }}
    >
      <div
        ref={dialogRef}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby="permission-inspector-title"
        aria-describedby="permission-inspector-desc"
        className="w-full max-w-2xl max-h-[90vh] flex flex-col rounded-xl border border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] shadow-xl overflow-hidden"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="px-6 py-4 border-b border-slate-200 dark:border-slate-800 flex items-start justify-between gap-4 shrink-0">
          <div className="space-y-1 min-w-0">
            <h2
              id="permission-inspector-title"
              className="text-base font-bold text-slate-900 dark:text-slate-50 flex items-center gap-2"
            >
              <ShieldCheck className="h-4 w-4 text-blue-700 dark:text-blue-400 shrink-0" aria-hidden="true" />
              Plugin Permission Inspector
            </h2>
            <div className="flex flex-wrap items-center gap-2 pt-0.5">
              <span className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                {plugin.name}
              </span>
              <StatusPill label={`v${plugin.version}`} tone="neutral" />
              {metaParts.length > 0 && (
                <span className="font-mono text-xs text-slate-600 dark:text-slate-400">
                  {metaParts.join(' · ')}
                </span>
              )}
            </div>
          </div>
          <button
            ref={closeButtonRef}
            type="button"
            disabled={installing}
            aria-label="Close permission inspector"
            onClick={onClose}
            className="rounded-md p-1.5 text-slate-500 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100 cursor-pointer disabled:opacity-50 shrink-0"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Body */}
        <div className="px-6 py-5 space-y-5 overflow-y-auto">
          {plugin.description && (
            <p className="text-xs text-slate-600 dark:text-slate-400 leading-relaxed">
              {plugin.description}
            </p>
          )}

          {/* Section 1: Sandbox & Integrity */}
          <section className="space-y-2.5">
            <h3 className="text-xs font-bold uppercase tracking-wider text-slate-700 dark:text-slate-300">
              Sandbox &amp; Integrity
            </h3>
            <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#090d16] divide-y divide-slate-200 dark:divide-slate-800">
              <div className="px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-3">
                <span className="font-mono text-[11px] font-medium text-slate-600 dark:text-slate-400">
                  Hooks
                </span>
                <span className="font-mono text-xs text-blue-700 dark:text-blue-400 font-medium">
                  {(plugin.hooks || []).join(', ') || 'request_json'}
                </span>
              </div>
              <div className="px-3.5 py-2.5 flex items-start justify-between gap-3">
                <span className="font-mono text-[11px] font-medium text-slate-600 dark:text-slate-400 shrink-0 pt-0.5">
                  SHA-256
                </span>
                <div className="flex items-start gap-2 min-w-0 justify-end">
                  <span className="font-mono text-xs text-slate-900 dark:text-slate-100 break-all text-right">
                    {plugin.sha256}
                  </span>
                  <button
                    type="button"
                    aria-label="Copy SHA-256 checksum"
                    title="Copy checksum"
                    onClick={() => onCopy(plugin.sha256, 'SHA-256')}
                    className="rounded p-1 text-slate-500 hover:bg-slate-200/70 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100 cursor-pointer shrink-0"
                  >
                    {copiedKey === plugin.sha256 ? (
                      <Check className="h-3.5 w-3.5 text-teal-600 dark:text-teal-400" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )}
                  </button>
                </div>
              </div>
              <div className="px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-3">
                <span className="font-mono text-[11px] font-medium text-slate-600 dark:text-slate-400">
                  Sandbox Limits
                </span>
                <span className="font-mono text-xs text-slate-800 dark:text-slate-200">
                  16 MiB RAM · 500 ms timeout · binary streams bypassed
                </span>
              </div>
            </div>
          </section>

          {/* Section 2: Outbound HTTP Permissions */}
          <section className="space-y-2">
            <div className="flex flex-wrap items-start justify-between gap-4">
              <div className="min-w-0 flex-1">
                <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-50">
                  Outbound HTTP Permissions
                </h3>
                <p
                  id="permission-inspector-desc"
                  className="text-xs text-slate-600 dark:text-slate-400 mt-0.5 leading-relaxed"
                >
                  {canToggleHTTP ? (
                    <>
                      Uncheck hosts below to restrict{' '}
                      <code className="font-mono text-slate-900 dark:text-slate-200">
                        env.gemmux_http_call
                      </code>{' '}
                      before writing{' '}
                      <code className="font-mono text-slate-900 dark:text-slate-200">
                        config.yaml
                      </code>
                      .
                    </>
                  ) : (
                    'This plugin does not declare any outbound HTTP hosts and runs fully offline inside the wazero sandbox.'
                  )}
                </p>
              </div>

              <div className="inline-flex items-center gap-2.5 shrink-0 pt-0.5">
                <span
                  id="allow-http-switch-label"
                  className="font-mono text-xs font-medium text-slate-800 dark:text-slate-200"
                >
                  Allow Outbound HTTP
                </span>
                <button
                  type="button"
                  role="switch"
                  aria-checked={allowHTTP}
                  aria-labelledby="allow-http-switch-label"
                  disabled={installing || !canToggleHTTP}
                  onClick={() => setAllowHTTP((prev) => !prev)}
                  className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border-2 border-transparent transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-600 ${
                    allowHTTP
                      ? 'bg-slate-900 dark:bg-blue-600'
                      : 'bg-slate-300 dark:bg-slate-700'
                  } ${installing || !canToggleHTTP ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer'}`}
                >
                  <span
                    className={`pointer-events-none inline-block h-4 w-4 rounded-full bg-white shadow-sm transition-transform ${
                      allowHTTP ? 'translate-x-4' : 'translate-x-0'
                    }`}
                  />
                </button>
              </div>
            </div>
          </section>

          {/* Section 3: Allowed Hosts */}
          {declaredHosts.length > 0 && (
            <section className="space-y-2.5">
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-50">
                  Allowed Hosts ({effectiveHostCount} of {declaredHosts.length} selected)
                </h3>
                {!allowHTTP && (
                  <StatusPill label="HTTP Disabled" tone="neutral" />
                )}
              </div>
              <div className="rounded-lg border border-slate-200 dark:border-slate-800 divide-y divide-slate-200 dark:divide-slate-800 bg-white dark:bg-[#090d16]">
                {declaredHosts.map((host) => {
                  const checked = allowHTTP && selectedSet.has(host)
                  return (
                    <label
                      key={host}
                      className={`flex items-center justify-between gap-3 px-3.5 py-2.5 transition-colors ${
                        !allowHTTP || installing
                          ? 'opacity-65 cursor-not-allowed'
                          : 'cursor-pointer hover:bg-slate-50 dark:hover:bg-slate-800/40'
                      }`}
                    >
                      <div className="flex items-center gap-3 min-w-0">
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={!allowHTTP || installing}
                          onChange={() => toggleHost(host)}
                          aria-label={`Allow outbound HTTP to ${host}`}
                          className="h-4 w-4 rounded border-slate-300 dark:border-slate-600 accent-slate-900 dark:accent-blue-500 cursor-pointer disabled:cursor-not-allowed"
                        />
                        <span
                          className={`font-mono text-xs break-all ${
                            checked
                              ? 'text-slate-900 dark:text-slate-100 font-medium'
                              : 'text-slate-500 dark:text-slate-400'
                          }`}
                        >
                          {host}
                        </span>
                      </div>
                      {!checked && (
                        <span className="rounded border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800 px-2 py-0.5 font-mono text-[11px] font-medium text-slate-600 dark:text-slate-400 shrink-0">
                          Blocked
                        </span>
                      )}
                    </label>
                  )
                })}
              </div>
            </section>
          )}
        </div>

        {/* Footer */}
        <div className="px-6 py-3.5 bg-[#f8fafc] dark:bg-[#0f172a] border-t border-slate-200 dark:border-slate-800 flex flex-wrap items-center justify-between gap-3 shrink-0">
          <span className="text-xs text-slate-600 dark:text-slate-400">{footerHint}</span>
          <div className="flex items-center gap-2.5">
            <button
              type="button"
              disabled={installing}
              onClick={onClose}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3.5 py-1.5 font-mono text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-50"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={installing}
              onClick={() => void handleConfirm()}
              className="rounded-md bg-slate-900 dark:bg-blue-600 text-white px-4 py-1.5 text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50"
            >
              {primaryLabel}
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
