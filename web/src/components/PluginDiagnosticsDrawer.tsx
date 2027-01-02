import { useRef } from 'react'
import { AlertTriangle, Check, Copy, Shield, X } from 'lucide-react'
import type { WASMPlugin } from '../types'
import { useOverlayFocus } from '../lib/useOverlayFocus'
import { StatusPill } from './MetricCard'

interface PluginDiagnosticsDrawerProps {
  plugin: WASMPlugin | null
  copiedKey: string
  onCopy: (value: string, label: string) => void
  onClose: () => void
}

function parseSHA256Mismatch(errorMsg?: string): { expected: string; actual: string } | null {
  if (!errorMsg) return null
  const match = errorMsg.match(/expected\s+([a-fA-F0-9]{16,64}),\s*got\s+([a-fA-F0-9]{16,64})/)
  if (!match) return null
  return { expected: match[1], actual: match[2] }
}

export function PluginDiagnosticsDrawer({
  plugin,
  copiedKey,
  onCopy,
  onClose,
}: PluginDiagnosticsDrawerProps) {
  const drawerRef = useRef<HTMLElement>(null)
  const closeButtonRef = useRef<HTMLButtonElement>(null)

  useOverlayFocus({
    open: Boolean(plugin),
    containerRef: drawerRef,
    trapFocus: true,
    initialFocusRef: closeButtonRef,
    dismissible: true,
    onEscape: onClose,
    focusTriggerKey: plugin ? plugin.file || plugin.name : null,
  })

  if (!plugin) return null

  const mismatch = parseSHA256Mismatch(plugin.error)
  const allowedHosts = plugin.allowed_hosts || []

  return (
    <div
      className="fixed inset-0 z-40 bg-slate-950/40 backdrop-blur-[1px]"
      onClick={onClose}
    >
      <aside
        ref={drawerRef}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby="plugin-diagnostics-title"
        className="fixed top-0 right-0 h-full w-[460px] max-w-full bg-white dark:bg-[#111827] border-l border-slate-200 dark:border-slate-700 shadow-2xl flex flex-col justify-between"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex-1 overflow-y-auto">
          {/* Header */}
          <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-3 sticky top-0 bg-white dark:bg-[#111827] z-10">
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <h3
                  id="plugin-diagnostics-title"
                  className="text-sm font-bold text-slate-900 dark:text-slate-50 truncate"
                >
                  {plugin.name}
                </h3>
                {plugin.error ? (
                  <StatusPill label="Load Error" tone="danger" />
                ) : (
                  <StatusPill
                    label={plugin.enabled ? 'ACTIVE' : 'DISABLED'}
                    tone={plugin.enabled ? 'healthy' : 'neutral'}
                  />
                )}
              </div>
              <p className="font-mono text-[11px] text-slate-500 dark:text-slate-400 mt-0.5 truncate">
                Plugin Diagnostics &amp; Sandbox Policy
              </p>
            </div>
            <button
              ref={closeButtonRef}
              type="button"
              aria-label="Close Plugin Diagnostics"
              onClick={onClose}
              className="inline-flex items-center gap-1 rounded-md border border-slate-300 dark:border-slate-700 px-2 py-1 font-mono text-[11px] text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer shrink-0"
            >
              ESC <X className="h-3 w-3" />
            </button>
          </div>

          <div className="px-5 py-4 space-y-5">
            {/* Load Error Details */}
            {plugin.error && (
              <section className="rounded-lg border border-red-200 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 p-3.5 space-y-2.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-red-800 dark:text-red-300">
                    <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                    WASM Load Error
                  </span>
                  <button
                    type="button"
                    onClick={() => onCopy(plugin.error || '', 'Load Error')}
                    className="inline-flex items-center gap-1 rounded border border-red-300 dark:border-red-500/40 bg-white/80 dark:bg-slate-900/60 px-1.5 py-0.5 text-[11px] font-sans text-red-800 dark:text-red-300 hover:bg-white dark:hover:bg-slate-900 cursor-pointer"
                  >
                    {copiedKey === plugin.error ? (
                      <Check className="h-3 w-3 text-teal-600 dark:text-teal-400" />
                    ) : (
                      <Copy className="h-3 w-3" />
                    )}
                    {copiedKey === plugin.error ? 'Copied' : 'Copy'}
                  </button>
                </div>
                <pre className="font-mono text-xs text-red-900 dark:text-red-200 break-all whitespace-pre-wrap leading-relaxed">
                  {plugin.error}
                </pre>
                {mismatch && (
                  <div className="pt-2 border-t border-red-200 dark:border-red-500/30 space-y-1.5 font-mono text-[11px]">
                    <div>
                      <span className="text-red-700 dark:text-red-300 font-semibold">Expected SHA-256:</span>
                      <div className="text-red-900 dark:text-red-200 break-all mt-0.5">
                        {mismatch.expected}
                      </div>
                    </div>
                    <div>
                      <span className="text-red-700 dark:text-red-300 font-semibold">Actual SHA-256:</span>
                      <div className="text-red-900 dark:text-red-200 break-all mt-0.5">
                        {mismatch.actual}
                      </div>
                    </div>
                  </div>
                )}
              </section>
            )}

            {/* Metadata & Integrity */}
            <section className="space-y-2">
              <h4 className="font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400">
                Module Metadata
              </h4>
              <div className="rounded-lg border border-slate-200 dark:border-slate-800 divide-y divide-slate-200 dark:divide-slate-800 text-xs">
                <div className="px-3.5 py-2.5 flex items-center justify-between gap-3">
                  <span className="text-slate-600 dark:text-slate-400 shrink-0">File Path</span>
                  <span className="font-mono text-slate-900 dark:text-slate-100 break-all text-right">
                    {plugin.file || '—'}
                  </span>
                </div>
                <div className="px-3.5 py-2.5 flex items-center justify-between gap-3">
                  <span className="text-slate-600 dark:text-slate-400 shrink-0">Loaded At</span>
                  <span className="font-mono text-slate-900 dark:text-slate-100 tabular-nums text-right">
                    {plugin.loaded_at ? plugin.loaded_at.replace('T', ' ').replace('Z', ' UTC') : '—'}
                  </span>
                </div>
                <div className="px-3.5 py-2.5 flex items-start justify-between gap-3">
                  <span className="text-slate-600 dark:text-slate-400 shrink-0 pt-0.5">SHA-256</span>
                  <div className="flex items-start gap-2 min-w-0 justify-end">
                    <span className="font-mono text-slate-900 dark:text-slate-100 break-all text-right">
                      {plugin.sha256 || '—'}
                    </span>
                    {plugin.sha256 && (
                      <button
                        type="button"
                        aria-label="Copy SHA-256 digest"
                        onClick={() => onCopy(plugin.sha256, 'SHA-256')}
                        className="rounded border border-slate-300 dark:border-slate-700 p-1 text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer shrink-0"
                      >
                        {copiedKey === plugin.sha256 ? (
                          <Check className="h-3 w-3 text-teal-600 dark:text-teal-400" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                      </button>
                    )}
                  </div>
                </div>
                <div className="px-3.5 py-2.5 flex items-start justify-between gap-3">
                  <span className="text-slate-600 dark:text-slate-400 shrink-0 pt-0.5">Hooks</span>
                  <div className="flex flex-wrap justify-end gap-1.5">
                    {(plugin.hooks || []).length > 0 ? (
                      plugin.hooks.map((h) => (
                        <StatusPill key={h} label={h} tone="brand" />
                      ))
                    ) : (
                      <span className="font-mono text-slate-500 dark:text-slate-400">None</span>
                    )}
                  </div>
                </div>
              </div>
            </section>

            {/* Effective Outbound HTTP Policy */}
            <section className="space-y-2">
              <h4 className="font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400 flex items-center gap-1.5">
                <Shield className="h-3.5 w-3.5 text-blue-700 dark:text-blue-400" aria-hidden="true" />
                Effective Outbound HTTP Allowlist
              </h4>
              <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#090d16] p-3.5 space-y-2.5 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-slate-600 dark:text-slate-400">
                    <code className="font-mono text-slate-800 dark:text-slate-200">
                      env.gemmux_http_call
                    </code>
                  </span>
                  <StatusPill
                    label={plugin.allow_http ? 'ALLOWLISTED' : 'DENIED'}
                    tone={plugin.allow_http ? 'warning' : 'neutral'}
                  />
                </div>
                {plugin.allow_http && allowedHosts.length > 0 ? (
                  <ul className="divide-y divide-slate-200 dark:divide-slate-800 rounded-md border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827]">
                    {allowedHosts.map((host) => (
                      <li
                        key={host}
                        className="px-3 py-2 font-mono text-xs text-slate-900 dark:text-slate-100 break-all"
                      >
                        {host}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-xs text-slate-600 dark:text-slate-400">
                    All outbound HTTP calls from this WASM module are blocked by the host sandbox.
                  </p>
                )}
              </div>
            </section>
          </div>
        </div>

        <div className="px-5 py-3.5 border-t border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a] flex justify-end">
          <button
            type="button"
            onClick={onClose}
            className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3.5 py-1.5 font-mono text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
          >
            Close
          </button>
        </div>
      </aside>
    </div>
  )
}
