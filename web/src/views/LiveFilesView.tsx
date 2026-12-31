import { AlertTriangle, Check, Copy, HardDrive, Radio } from 'lucide-react'
import type { FilesStatus, LiveSession } from '../types'
import { MetricCard, StatusPill } from '../components/MetricCard'

interface LiveFilesViewProps {
  liveSessions: LiveSession[]
  filesStatus: FilesStatus | null
  copiedKey: string
  onCopy: (val: string, label?: string) => void
}

export function LiveFilesView({
  liveSessions,
  filesStatus,
  copiedKey,
  onCopy,
}: LiveFilesViewProps) {
  return (
    <div className="space-y-6">
      <section className="grid grid-cols-1 md:grid-cols-3 gap-4">
        <MetricCard
          label="Active Live Sessions"
          value={String(liveSessions.length)}
          note="WSS Live Interactions · Bidi · WebRTC Watchdog"
          tone="brand"
          icon={<Radio className="h-4 w-4" />}
        />
        <MetricCard
          label="Local Staging Disk"
          value={`${((filesStatus?.local_bytes || 0) / (1024 * 1024)).toFixed(2)} MB`}
          note={`Cap ${((filesStatus?.max_local_bytes || 0) / (1024 * 1024 * 1024)).toFixed(0)} GB (LRU eviction at 85%)`}
          tone="teal"
          icon={<HardDrive className="h-4 w-4" />}
        />
        <MetricCard
          label="Cloud GCS Active Temp"
          value={`${((filesStatus?.gcs_active_bytes || 0) / (1024 * 1024)).toFixed(2)} MB`}
          note={`Cap ${((filesStatus?.gcs_max_bytes || 0) / (1024 * 1024 * 1024)).toFixed(0)} GB (48h active GC)`}
          icon={<HardDrive className="h-4 w-4" />}
        />
      </section>

      {(filesStatus?.lifecycle_warnings || []).length > 0 && (
        <section
          role="alert"
          className="rounded-lg border border-amber-300 dark:border-amber-500/40 border-l-4 border-l-amber-600 dark:border-l-amber-400 bg-amber-50/70 dark:bg-amber-500/10 p-4 space-y-3"
        >
          <div className="flex items-center gap-2 font-semibold text-sm text-amber-900 dark:text-amber-300">
            <AlertTriangle className="h-4 w-4 shrink-0" />
            Google Cloud Storage Bucket Lifecycle Warnings
          </div>
          {filesStatus!.lifecycle_warnings.map((w) => (
            <div key={w.channel_id + w.bucket} className="text-xs space-y-1.5">
              <div className="text-slate-800 dark:text-slate-200">{w.message}</div>
              <div className="flex flex-wrap items-center gap-2">
                <code className="rounded-md font-mono bg-white dark:bg-[#090d16] border border-slate-300 dark:border-slate-700 px-2.5 py-1.5 text-[11px] text-slate-900 dark:text-slate-100 overflow-x-auto max-w-full">
                  {w.gcloud_command}
                </code>
                <button
                  type="button"
                  onClick={() => onCopy(w.gcloud_command, 'gcloud command')}
                  className="inline-flex items-center gap-1 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-2.5 py-1.5 font-mono text-[11px] text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
                >
                  {copiedKey === w.gcloud_command ? (
                    <>
                      <Check className="h-3 w-3 text-teal-600" /> Copied
                    </>
                  ) : (
                    <>
                      <Copy className="h-3 w-3" /> Copy
                    </>
                  )}
                </button>
              </div>
            </div>
          ))}
        </section>
      )}

      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827]">
          <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
            <Radio className="h-4 w-4 text-blue-700 dark:text-blue-400" />
            Active Live Bidirectional Calls (15s Real-Spend Pulse)
          </h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Session</th>
                <th className="py-2.5 px-4 font-semibold">Transport</th>
                <th className="py-2.5 px-4 font-semibold">Model</th>
                <th className="py-2.5 px-4 font-semibold">Channel</th>
                <th className="py-2.5 px-4 text-right font-semibold">Elapsed</th>
                <th className="py-2.5 px-4 text-right font-semibold">Settled USD</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono tabular-nums">
              {liveSessions.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-4 px-4 text-slate-500 dark:text-slate-400">
                    No active Live WebSocket or WebRTC sessions.
                  </td>
                </tr>
              ) : (
                liveSessions.map((s) => (
                  <tr
                    key={s.session_id}
                    className="hover:bg-slate-50 dark:hover:bg-slate-800/40"
                  >
                    <td className="py-2.5 px-4 text-slate-900 dark:text-slate-100">
                      {s.session_id}
                    </td>
                    <td className="py-2.5 px-4">
                      <StatusPill label={s.transport} tone="healthy" />
                    </td>
                    <td className="py-2.5 px-4 text-blue-700 dark:text-blue-400">{s.model}</td>
                    <td className="py-2.5 px-4 text-slate-700 dark:text-slate-300">
                      {s.channel_id}
                    </td>
                    <td className="py-2.5 px-4 text-right text-slate-700 dark:text-slate-300">
                      {s.elapsed_seconds.toFixed(0)}s
                    </td>
                    <td className="py-2.5 px-4 text-right font-semibold text-slate-900 dark:text-slate-50">
                      ${s.settled_usd.toFixed(5)}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827]">
          <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
            <HardDrive className="h-4 w-4 text-teal-700 dark:text-teal-400" />
            Staged Virtual Files (Store-and-Forward + SHA-256 Dedup)
          </h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Virtual ID</th>
                <th className="py-2.5 px-4 font-semibold">MIME Type</th>
                <th className="py-2.5 px-4 text-right font-semibold">Size</th>
                <th className="py-2.5 px-4 font-semibold">Local Copy</th>
                <th className="py-2.5 px-4 text-right font-semibold">Cloud Pushes</th>
                <th className="py-2.5 px-4 font-semibold">Expires (UTC)</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono tabular-nums">
              {(filesStatus?.entries || []).length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-4 px-4 text-slate-500 dark:text-slate-400">
                    No active staged files.
                  </td>
                </tr>
              ) : (
                filesStatus!.entries.map((f) => (
                  <tr
                    key={f.gmux_id}
                    className="hover:bg-slate-50 dark:hover:bg-slate-800/40"
                  >
                    <td className="py-2.5 px-4 text-blue-700 dark:text-blue-400">
                      files/{f.gmux_id}
                    </td>
                    <td className="py-2.5 px-4 text-slate-700 dark:text-slate-300">
                      {f.mime_type}
                    </td>
                    <td className="py-2.5 px-4 text-right text-slate-700 dark:text-slate-300">
                      {(f.size_bytes / (1024 * 1024)).toFixed(2)} MB
                    </td>
                    <td className="py-2.5 px-4">
                      <StatusPill
                        label={f.local_evicted ? 'LRU Evicted' : 'On Disk'}
                        tone={f.local_evicted ? 'neutral' : 'healthy'}
                      />
                    </td>
                    <td className="py-2.5 px-4 text-right text-slate-700 dark:text-slate-300">
                      {f.upstream_count}
                    </td>
                    <td className="py-2.5 px-4 text-slate-600 dark:text-slate-400">
                      {f.expires_at.replace('T', ' ').slice(0, 19)}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  )
}
