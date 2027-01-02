import type { ReactNode } from 'react'

export function MetricCard({
  label,
  value,
  note,
  tone = 'default',
  icon,
}: {
  label: string
  value: string
  note?: string
  tone?: 'default' | 'brand' | 'teal' | 'amber'
  icon?: ReactNode
}) {
  const valueClass =
    tone === 'brand'
      ? 'text-blue-700 dark:text-blue-400'
      : tone === 'teal'
        ? 'text-teal-700 dark:text-teal-400'
        : tone === 'amber'
          ? 'text-amber-700 dark:text-amber-400'
          : 'text-slate-900 dark:text-slate-50'

  return (
    <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-4 sm:p-5 flex flex-col justify-between gap-2">
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400">
          {label}
        </span>
        {icon && <span className="text-slate-400 dark:text-slate-500">{icon}</span>}
      </div>
      <div className={`text-2xl lg:text-[28px] font-bold tracking-tight tabular-nums leading-tight ${valueClass}`}>
        {value}
      </div>
      {note && (
        <div className="font-mono text-xs text-slate-600 dark:text-slate-400 truncate" title={note}>
          {note}
        </div>
      )}
    </div>
  )
}

export type PillTone = 'healthy' | 'warning' | 'danger' | 'neutral' | 'brand'

export function StatusPill({
  label,
  tone = 'neutral',
}: {
  label: string
  tone?: PillTone
}) {
  const cls: Record<PillTone, string> = {
    healthy:
      'border-teal-200 bg-teal-50 text-teal-800 dark:border-teal-500/30 dark:bg-teal-500/15 dark:text-teal-300',
    warning:
      'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300',
    danger:
      'border-red-200 bg-red-50 text-red-800 dark:border-red-500/30 dark:bg-red-500/15 dark:text-red-300',
    brand:
      'border-blue-200 bg-blue-50 text-blue-800 dark:border-blue-500/30 dark:bg-blue-500/15 dark:text-blue-300',
    neutral:
      'border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300',
  }
  return (
    <span
      className={`inline-flex items-center rounded-full border px-2 py-0.5 font-mono text-[11px] font-semibold leading-none whitespace-nowrap ${cls[tone]}`}
    >
      {label}
    </span>
  )
}

export function UsageBar({
  label,
  used,
  cap,
  formatValue,
}: {
  label: string
  used: number
  cap: number
  formatValue: (n: number) => string
}) {
  if (cap <= 0) return null
  const pct = Math.min(100, Math.max(0, (used / cap) * 100))
  const barTone =
    pct >= 95
      ? 'bg-red-600 dark:bg-red-400'
      : pct >= 80
        ? 'bg-amber-600 dark:bg-amber-400'
        : 'bg-blue-600 dark:bg-blue-400'

  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between gap-2 font-mono text-[11px] whitespace-nowrap">
        <span className="text-slate-600 dark:text-slate-400">{label}</span>
        <span className="tabular-nums text-slate-800 dark:text-slate-200">
          {formatValue(used)} / {formatValue(cap)} ({pct.toFixed(0)}%)
        </span>
      </div>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuenow={Math.round(pct)}
        aria-valuemin={0}
        aria-valuemax={100}
        className="h-1.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800"
      >
        <div
          className={`h-full rounded-full transition-all ${barTone}`}
          style={{ width: `${pct}%` }}
        />
      </div>
    </div>
  )
}
