import { useMemo, useRef } from 'react'
import {
  Activity,
  Check,
  Copy,
  Database,
  DollarSign,
  Layers,
  Plus,
  Server,
  ShieldAlert,
  X,
} from 'lucide-react'
import {
  DEFAULT_USAGE_FILTERS,
  type ConfirmRequest,
  type DashboardData,
  type GemMuxConfig,
  type ScopeStats,
  type ScopeViewMode,
  type UsageFilters,
  type UsageLog,
} from '../types'
import { formatStatusLabel } from '../lib/format'
import { useOverlayFocus } from '../lib/useOverlayFocus'
import { MetricCard, StatusPill, type PillTone } from '../components/MetricCard'

interface OverviewViewProps {
  dashboard: DashboardData
  cfg: GemMuxConfig | null
  scopeView: ScopeViewMode
  onChangeScopeView: (mode: ScopeViewMode) => void
  resettingKey: string
  onResetHealthKey: (uniqueKey?: string) => void
  onRequestConfirm: (req: ConfirmRequest) => void
  onOpenNewAIStudio: () => void
  onOpenNewVertex: () => void
  usage: UsageLog[]
  usageFilters: UsageFilters
  requestIDInput: string
  onChangeRequestIDInput: (val: string) => void
  onUpdateUsageFilter: <K extends keyof UsageFilters>(key: K, value: UsageFilters[K]) => void
  onClearUsageFilters: () => void
  usagePage: number
  canPrevPage: boolean
  canNextPage: boolean
  usageLoading: boolean
  onPrevPage: () => void
  onNextPage: () => void
  selectedUsage: UsageLog | null
  onSelectUsage: (u: UsageLog | null) => void
  copiedKey: string
  onCopy: (val: string, label?: string) => void
}

function healthTone(state: string): PillTone {
  if (state === 'healthy') return 'healthy'
  if (state === 'unverified') return 'neutral'
  if (state === 'dead' || state === 'invalid') return 'danger'
  return 'warning'
}

export function OverviewView({
  dashboard,
  cfg,
  scopeView,
  onChangeScopeView,
  resettingKey,
  onResetHealthKey,
  onRequestConfirm,
  onOpenNewAIStudio,
  onOpenNewVertex,
  usage,
  usageFilters,
  requestIDInput,
  onChangeRequestIDInput,
  onUpdateUsageFilter,
  onClearUsageFilters,
  usagePage,
  canPrevPage,
  canNextPage,
  usageLoading,
  onPrevPage,
  onNextPage,
  selectedUsage,
  onSelectUsage,
  copiedKey,
  onCopy,
}: OverviewViewProps) {
  const inspectorRef = useRef<HTMLElement>(null)
  const inspectorCloseButtonRef = useRef<HTMLButtonElement>(null)

  useOverlayFocus({
    open: Boolean(selectedUsage),
    containerRef: inspectorRef,
    trapFocus: false,
    initialFocusRef: inspectorCloseButtonRef,
    dismissible: true,
    onEscape: () => onSelectUsage(null),
    focusTriggerKey: selectedUsage?.id ?? null,
  })

  const channelScopes = useMemo(
    () =>
      (dashboard.scopes || [])
        .filter((s) => s.scope_type === 'channel')
        .sort((a, b) => a.scope_id.localeCompare(b.scope_id)),
    [dashboard.scopes],
  )

  const tokenScopes = useMemo(
    () =>
      (dashboard.scopes || [])
        .filter((s) => s.scope_type === 'token')
        .sort((a, b) => a.scope_id.localeCompare(b.scope_id)),
    [dashboard.scopes],
  )

  const scopeBudgetCaps = useMemo(() => {
    const map = new Map<
      string,
      { daily?: number; monthly?: number; maxConc?: number; maxBgConc?: number }
    >()
    for (const ch of cfg?.upstreams.aistudio || []) {
      map.set(`channel:${ch.id}`, {
        daily: ch.budget?.daily_usd,
        monthly: ch.budget?.monthly_usd,
        maxConc: ch.budget?.max_concurrency,
        maxBgConc: ch.budget?.max_bg_concurrency,
      })
    }
    for (const ch of cfg?.upstreams.vertex || []) {
      map.set(`channel:${ch.id}`, {
        daily: ch.budget?.daily_usd,
        monthly: ch.budget?.monthly_usd,
        maxConc: ch.budget?.max_concurrency,
        maxBgConc: ch.budget?.max_bg_concurrency,
      })
    }
    for (const tok of cfg?.tokens || []) {
      map.set(`token:${tok.id}`, {
        daily: tok.budget?.daily_usd,
        monthly: tok.budget?.monthly_usd,
        maxConc: tok.budget?.max_concurrency,
        maxBgConc: tok.budget?.max_bg_concurrency,
      })
    }
    return map
  }, [cfg])

  const summarizeScopes = (list: ScopeStats[]) => ({
    daily: list.reduce((acc, s) => acc + s.daily_spent_usd, 0),
    monthly: list.reduce((acc, s) => acc + s.monthly_spent_usd, 0),
    total: list.reduce((acc, s) => acc + s.total_spent_usd, 0),
    deposit: list.reduce((acc, s) => acc + s.inflight_deposit_usd, 0),
    sync: list.reduce((acc, s) => acc + s.inflight_concurrency, 0),
    bg: list.reduce((acc, s) => acc + s.inflight_bg_concurrency, 0),
  })

  const channelTotals = summarizeScopes(channelScopes)
  const tokenTotals = summarizeScopes(tokenScopes)
  const totalInflight = channelTotals.sync + channelTotals.bg
  const deadKeyCount = (dashboard.health || []).filter(
    (h) => h.state === 'dead' || h.state === 'invalid',
  ).length

  const hasActiveUsageFilters =
    Boolean(usageFilters.request_id.trim()) ||
    Boolean(usageFilters.token_id) ||
    Boolean(usageFilters.channel_id) ||
    Boolean(usageFilters.model) ||
    Boolean(usageFilters.status_code) ||
    usageFilters.limit !== DEFAULT_USAGE_FILTERS.limit

  const tokenFilterOptions = useMemo(() => {
    const ids = new Set<string>()
    for (const t of cfg?.tokens || []) if (t.id) ids.add(t.id)
    for (const s of dashboard.scopes || []) if (s.scope_type === 'token' && s.scope_id) ids.add(s.scope_id)
    for (const u of usage) if (u.token_id) ids.add(u.token_id)
    if (usageFilters.token_id) ids.add(usageFilters.token_id)
    return Array.from(ids).sort()
  }, [cfg, dashboard.scopes, usage, usageFilters.token_id])

  const channelFilterOptions = useMemo(() => {
    const ids = new Set<string>()
    for (const ch of cfg?.upstreams.aistudio || []) if (ch.id) ids.add(ch.id)
    for (const ch of cfg?.upstreams.vertex || []) if (ch.id) ids.add(ch.id)
    for (const s of dashboard.scopes || []) if (s.scope_type === 'channel' && s.scope_id) ids.add(s.scope_id)
    for (const u of usage) if (u.channel_id) ids.add(u.channel_id)
    if (usageFilters.channel_id) ids.add(usageFilters.channel_id)
    return Array.from(ids).sort()
  }, [cfg, dashboard.scopes, usage, usageFilters.channel_id])

  const modelFilterOptions = useMemo(() => {
    const ids = new Set<string>()
    for (const m of cfg?.models || []) if (m.id) ids.add(m.id)
    for (const u of usage) if (u.model) ids.add(u.model)
    if (usageFilters.model) ids.add(usageFilters.model)
    return Array.from(ids).sort()
  }, [cfg, usage, usageFilters.model])

  const activeScopeRows = scopeView === 'channel' ? channelScopes : tokenScopes

  return (
    <div className="space-y-6">
      {/* KPI Row */}
      <section aria-label="Gateway KPIs" className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
        <MetricCard
          label="Daily Settled Spend"
          value={`$${channelTotals.daily.toFixed(4)}`}
          note={`Monthly $${channelTotals.monthly.toFixed(4)}`}
          tone="brand"
          icon={<DollarSign className="h-4 w-4" />}
        />
        <MetricCard
          label="Inflight Deposit Held"
          value={`$${channelTotals.deposit.toFixed(2)}`}
          note={`${totalInflight} active sync/bg slots`}
          tone="teal"
          icon={<Activity className="h-4 w-4" />}
        />
        <MetricCard
          label="Onboarded Models"
          value={`${dashboard.summary.enabled_models} / ${dashboard.summary.total_models}`}
          note="Allowlist enforced"
          icon={<Layers className="h-4 w-4" />}
        />
        <MetricCard
          label="Upstream Pools"
          value={`${dashboard.summary.aistudio_channels} AIS · ${dashboard.summary.vertex_channels} VTX`}
          note={`${dashboard.summary.active_tokens} active client tokens`}
          icon={<Server className="h-4 w-4" />}
        />
      </section>

      {/* Scope Budgets */}
      <section
        aria-label="Scope Budgets"
        className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden"
      >
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-sm font-bold text-slate-900 dark:text-slate-50 mr-2">Scope Budgets</h2>
            {(
              [
                { id: 'summary', label: 'Summary' },
                { id: 'channel', label: `By Channel (${channelScopes.length})` },
                { id: 'token', label: `By Token (${tokenScopes.length})` },
              ] as const
            ).map((opt) => (
              <button
                key={opt.id}
                type="button"
                aria-pressed={scopeView === opt.id}
                onClick={() => onChangeScopeView(opt.id)}
                className={`rounded-md px-2.5 py-1 text-xs font-mono transition-colors cursor-pointer ${
                  scopeView === opt.id
                    ? 'bg-blue-600 text-white dark:bg-blue-500 font-semibold'
                    : 'text-slate-600 hover:bg-slate-200/70 dark:text-slate-400 dark:hover:bg-slate-800'
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
          {scopeView !== 'summary' && (
            <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
              Click a row to filter Usage Ledger
            </span>
          )}
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Scope</th>
                <th className="py-2.5 px-4 text-right font-semibold">Daily Spend / Cap</th>
                <th className="py-2.5 px-4 text-right font-semibold">Monthly Spend / Cap</th>
                <th className="py-2.5 px-4 text-right font-semibold">Total Spend</th>
                <th className="py-2.5 px-4 text-right font-semibold">Inflight Deposit</th>
                <th className="py-2.5 px-4 text-right font-semibold">Sync / BG Slots</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono tabular-nums">
              {scopeView === 'summary' ? (
                <>
                  <tr className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="py-2.5 px-4 font-medium text-slate-900 dark:text-slate-100">
                      All Channels <span className="text-slate-500">({channelScopes.length})</span>
                    </td>
                    <td className="py-2.5 px-4 text-right">${channelTotals.daily.toFixed(4)}</td>
                    <td className="py-2.5 px-4 text-right">${channelTotals.monthly.toFixed(4)}</td>
                    <td className="py-2.5 px-4 text-right font-semibold text-slate-900 dark:text-slate-50">
                      ${channelTotals.total.toFixed(4)}
                    </td>
                    <td className="py-2.5 px-4 text-right text-teal-700 dark:text-teal-400">
                      ${channelTotals.deposit.toFixed(2)}
                    </td>
                    <td className="py-2.5 px-4 text-right text-slate-600 dark:text-slate-400">
                      {channelTotals.sync} / {channelTotals.bg}
                    </td>
                  </tr>
                  <tr className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="py-2.5 px-4 font-medium text-slate-900 dark:text-slate-100">
                      All Tokens <span className="text-slate-500">({tokenScopes.length})</span>
                    </td>
                    <td className="py-2.5 px-4 text-right">${tokenTotals.daily.toFixed(4)}</td>
                    <td className="py-2.5 px-4 text-right">${tokenTotals.monthly.toFixed(4)}</td>
                    <td className="py-2.5 px-4 text-right font-semibold text-slate-900 dark:text-slate-50">
                      ${tokenTotals.total.toFixed(4)}
                    </td>
                    <td className="py-2.5 px-4 text-right text-teal-700 dark:text-teal-400">
                      ${tokenTotals.deposit.toFixed(2)}
                    </td>
                    <td className="py-2.5 px-4 text-right text-slate-600 dark:text-slate-400">
                      {tokenTotals.sync} / {tokenTotals.bg}
                    </td>
                  </tr>
                </>
              ) : activeScopeRows.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-4 px-4 text-slate-500 dark:text-slate-400">
                    No {scopeView} spend or concurrency recorded yet.
                  </td>
                </tr>
              ) : (
                activeScopeRows.map((s) => {
                  const caps = scopeBudgetCaps.get(`${s.scope_type}:${s.scope_id}`)
                  const isFiltered =
                    (scopeView === 'channel' && usageFilters.channel_id === s.scope_id) ||
                    (scopeView === 'token' && usageFilters.token_id === s.scope_id)
                  const dailyPct =
                    caps?.daily && caps.daily > 0 ? (s.daily_spent_usd / caps.daily) * 100 : null
                  const toggleScopeFilter = () =>
                    scopeView === 'channel'
                      ? onUpdateUsageFilter(
                          'channel_id',
                          usageFilters.channel_id === s.scope_id ? '' : s.scope_id,
                        )
                      : onUpdateUsageFilter(
                          'token_id',
                          usageFilters.token_id === s.scope_id ? '' : s.scope_id,
                        )
                  return (
                    <tr
                      key={`${s.scope_type}:${s.scope_id}`}
                      onClick={toggleScopeFilter}
                      className={`cursor-pointer transition-colors ${
                        isFiltered
                          ? 'bg-blue-50/80 dark:bg-blue-500/15'
                          : 'hover:bg-slate-50 dark:hover:bg-slate-800/40'
                      }`}
                    >
                      <td className="py-2.5 px-4 font-medium text-slate-900 dark:text-slate-100">
                        <button
                          type="button"
                          aria-pressed={isFiltered}
                          onClick={(e) => {
                            e.stopPropagation()
                            toggleScopeFilter()
                          }}
                          className="inline-flex items-center gap-2 rounded text-left font-medium text-slate-900 dark:text-slate-100 hover:text-blue-700 dark:hover:text-blue-400 cursor-pointer"
                        >
                          <span>{s.scope_id}</span>
                          {isFiltered && <StatusPill label="FILTERED" tone="brand" />}
                        </button>
                      </td>
                      <td className="py-2.5 px-4 text-right">
                        <span>${s.daily_spent_usd.toFixed(4)}</span>
                        {caps?.daily ? (
                          <span
                            className={`ml-1.5 text-[11px] ${
                              dailyPct !== null && dailyPct >= 80
                                ? 'text-amber-700 dark:text-amber-400 font-semibold'
                                : 'text-slate-500 dark:text-slate-400'
                            }`}
                          >
                            / ${caps.daily.toFixed(2)}
                          </span>
                        ) : null}
                      </td>
                      <td className="py-2.5 px-4 text-right">
                        <span>${s.monthly_spent_usd.toFixed(4)}</span>
                        {caps?.monthly ? (
                          <span className="ml-1.5 text-[11px] text-slate-500 dark:text-slate-400">
                            / ${caps.monthly.toFixed(2)}
                          </span>
                        ) : null}
                      </td>
                      <td className="py-2.5 px-4 text-right font-semibold text-slate-900 dark:text-slate-50">
                        ${s.total_spent_usd.toFixed(4)}
                      </td>
                      <td className="py-2.5 px-4 text-right text-teal-700 dark:text-teal-400">
                        ${s.inflight_deposit_usd.toFixed(2)}
                      </td>
                      <td className="py-2.5 px-4 text-right text-slate-600 dark:text-slate-400">
                        {s.inflight_concurrency}
                        {caps?.maxConc ? `/${caps.maxConc}` : ''} · {s.inflight_bg_concurrency}
                        {caps?.maxBgConc ? `/${caps.maxBgConc}` : ''}
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* Passive Key Pool Health */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
            <ShieldAlert className="h-4 w-4 text-blue-700 dark:text-blue-400" />
            Passive Key Pool Health
          </h2>
          <button
            type="button"
            disabled={deadKeyCount === 0 || resettingKey !== ''}
            onClick={() =>
              onRequestConfirm({
                title: 'Reset all dead and invalid keys?',
                description: `This will clear error streaks and dead/invalid status for ${deadKeyCount} upstream credential(s) so the scheduler can probe them again.`,
                confirmLabel: 'Reset All Dead',
                destructive: false,
                onConfirm: () => onResetHealthKey(),
              })
            }
            className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono text-slate-700 dark:text-slate-200 hover:border-slate-500 transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
          >
            {resettingKey === '__ALL__'
              ? 'Resetting…'
              : `Reset All Dead${deadKeyCount > 0 ? ` (${deadKeyCount})` : ''}`}
          </button>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Backend</th>
                <th className="py-2.5 px-4 font-semibold">Channel</th>
                <th className="py-2.5 px-4 font-semibold">Key ID</th>
                <th className="py-2.5 px-4 font-semibold">State</th>
                <th className="py-2.5 px-4 font-semibold">Detail / Cooldown Until</th>
                <th className="py-2.5 px-4 text-right font-semibold">Errors</th>
                <th className="py-2.5 px-4 text-right font-semibold">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono">
              {dashboard.health.length === 0 ? (
                <tr>
                  <td colSpan={7} className="py-5 px-4">
                    <div className="flex flex-wrap items-center justify-between gap-4">
                      <span className="text-slate-600 dark:text-slate-400">
                        No upstream credentials configured yet. Add a Google AI Studio or Google Cloud Gemini Platform (Vertex AI) channel to begin routing.
                      </span>
                      <div className="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          onClick={onOpenNewAIStudio}
                          className="inline-flex items-center gap-1.5 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3 py-1.5 text-xs font-medium hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer"
                        >
                          <Plus className="h-3.5 w-3.5" /> Add AI Studio
                        </button>
                        <button
                          type="button"
                          onClick={onOpenNewVertex}
                          className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 px-3 py-1.5 text-xs font-medium text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                        >
                          <Plus className="h-3.5 w-3.5" /> Add Cloud Gemini (Vertex AI)
                        </button>
                      </div>
                    </div>
                  </td>
                </tr>
              ) : (
                dashboard.health.map((h) => {
                  const isDeadOrInvalid = h.state === 'dead' || h.state === 'invalid'
                  const isCooledDown = h.state === 'rpm_cooldown' || h.state === 'rpd_sleep'
                  const isBusy = resettingKey === h.unique_key
                  return (
                    <tr
                      key={h.unique_key}
                      className="hover:bg-slate-50 dark:hover:bg-slate-800/40"
                    >
                      <td className="py-2.5 px-4 uppercase text-slate-700 dark:text-slate-300">
                        {h.backend_family}
                      </td>
                      <td className="py-2.5 px-4 text-slate-900 dark:text-slate-100">
                        {h.channel_id}
                      </td>
                      <td className="py-2.5 px-4 text-slate-700 dark:text-slate-300">{h.key_id}</td>
                      <td className="py-2.5 px-4">
                        <StatusPill label={h.state} tone={healthTone(h.state)} />
                      </td>
                      <td className="py-2.5 px-4 text-slate-600 dark:text-slate-400">
                        {h.reason ||
                          (h.state === 'healthy'
                            ? 'Ready'
                            : h.state === 'unverified'
                              ? 'Not yet tested'
                              : 'Needs attention')}
                        {h.cooldown_until
                          ? ` (${h.cooldown_until.replace('T', ' ').slice(0, 19)} UTC)`
                          : ''}
                      </td>
                      <td className="py-2.5 px-4 text-right tabular-nums text-slate-700 dark:text-slate-300">
                        {h.error_streak ?? 0}
                      </td>
                      <td className="py-2.5 px-4 text-right">
                        {isDeadOrInvalid ? (
                          <button
                            type="button"
                            disabled={resettingKey !== ''}
                            onClick={() => onResetHealthKey(h.unique_key)}
                            className="rounded-md border border-red-300 dark:border-red-500/40 px-2.5 py-1 text-[11px] text-red-700 dark:text-red-300 hover:bg-red-50 dark:hover:bg-red-500/15 transition-colors cursor-pointer disabled:opacity-50"
                          >
                            {isBusy ? 'Resetting…' : 'Reset Key'}
                          </button>
                        ) : isCooledDown ? (
                          <button
                            type="button"
                            disabled={resettingKey !== ''}
                            onClick={() => onResetHealthKey(h.unique_key)}
                            className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1 text-[11px] text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer disabled:opacity-50"
                          >
                            {isBusy ? 'Clearing…' : 'Clear Cooldown'}
                          </button>
                        ) : (
                          <span className="text-slate-400 dark:text-slate-600">—</span>
                        )}
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* Settled Usage Ledger */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
            <Database className="h-4 w-4 text-teal-700 dark:text-teal-400" />
            Settled Usage Ledger
          </h2>
          <span className="font-mono text-xs text-slate-600 dark:text-slate-400">
            {usageLoading
              ? 'Loading…'
              : `Showing ${usage.length} row${usage.length === 1 ? '' : 's'} · Click row to inspect`}
          </span>
        </div>

        {/* Filter bar */}
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-white dark:bg-[#0f172a]/50 flex flex-wrap items-center justify-between gap-2.5 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              aria-label="Search Request ID"
              value={requestIDInput}
              onChange={(e) => onChangeRequestIDInput(e.target.value)}
              placeholder="Search Request ID…"
              className="w-40 sm:w-44 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 placeholder-slate-400"
            />
            <select
              aria-label="Filter by Token"
              value={usageFilters.token_id}
              onChange={(e) => onUpdateUsageFilter('token_id', e.target.value)}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-200"
            >
              <option value="">Token: All</option>
              {tokenFilterOptions.map((id) => (
                <option key={id} value={id}>
                  {id}
                </option>
              ))}
            </select>
            <select
              aria-label="Filter by Channel"
              value={usageFilters.channel_id}
              onChange={(e) => onUpdateUsageFilter('channel_id', e.target.value)}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-200"
            >
              <option value="">Channel: All</option>
              {channelFilterOptions.map((id) => (
                <option key={id} value={id}>
                  {id}
                </option>
              ))}
            </select>
            <select
              aria-label="Filter by Model"
              value={usageFilters.model}
              onChange={(e) => onUpdateUsageFilter('model', e.target.value)}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-200"
            >
              <option value="">Model: All</option>
              {modelFilterOptions.map((id) => (
                <option key={id} value={id}>
                  {id}
                </option>
              ))}
            </select>
            <select
              aria-label="Filter by Status"
              value={usageFilters.status_code}
              onChange={(e) => onUpdateUsageFilter('status_code', e.target.value)}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-200"
            >
              <option value="">Status: All</option>
              <option value="200">200 OK</option>
              <option value="400">400 Bad Request</option>
              <option value="401">401 Unauthorized</option>
              <option value="403">403 Forbidden</option>
              <option value="429">429 Rate Limit</option>
              <option value="500">500 Internal Error</option>
              <option value="502">502 Bad Gateway</option>
              <option value="503">503 Unavailable</option>
            </select>
            <select
              aria-label="Page Size"
              value={usageFilters.limit}
              onChange={(e) => onUpdateUsageFilter('limit', Number(e.target.value))}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-200"
            >
              <option value={25}>25 / pg</option>
              <option value={50}>50 / pg</option>
              <option value={100}>100 / pg</option>
              <option value={250}>250 / pg</option>
              <option value={500}>500 / pg</option>
            </select>
            {hasActiveUsageFilters && (
              <button
                type="button"
                onClick={onClearUsageFilters}
                className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1.5 font-mono text-xs text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
              >
                Clear
              </button>
            )}
          </div>

          <div className="flex items-center gap-1.5 font-mono">
            <span className="text-[11px] text-slate-500 dark:text-slate-400 mr-1">
              Page {usagePage}
            </span>
            <button
              type="button"
              disabled={!canPrevPage || usageLoading}
              onClick={onPrevPage}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1 text-xs text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed"
            >
              Prev
            </button>
            <button
              type="button"
              disabled={!canNextPage || usageLoading}
              onClick={onNextPage}
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1 text-xs text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed"
            >
              Next
            </button>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Time (UTC)</th>
                <th className="py-2.5 px-4 font-semibold">Token</th>
                <th className="py-2.5 px-4 font-semibold">Channel</th>
                <th className="py-2.5 px-4 font-semibold">Model</th>
                <th className="py-2.5 px-4 text-right font-semibold">In / Cache / Out</th>
                <th className="py-2.5 px-4 text-right font-semibold">Cost (USD)</th>
                <th className="py-2.5 px-4 text-right font-semibold">Latency</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono tabular-nums">
              {usage.length === 0 ? (
                <tr>
                  <td colSpan={7} className="py-5 px-4 text-slate-500 dark:text-slate-400">
                    {hasActiveUsageFilters
                      ? 'No settled requests match the active filters.'
                      : 'No requests settled yet.'}
                  </td>
                </tr>
              ) : (
                usage.map((u) => {
                  const isSelected = selectedUsage?.id === u.id
                  return (
                    <tr
                      key={u.id}
                      onClick={() => onSelectUsage(u)}
                      className={`cursor-pointer transition-colors ${
                        isSelected
                          ? 'bg-blue-50/80 dark:bg-blue-500/15'
                          : 'hover:bg-slate-50 dark:hover:bg-slate-800/40'
                      }`}
                    >
                      <td className="py-2.5 px-4 text-slate-600 dark:text-slate-400 whitespace-nowrap">
                        <button
                          type="button"
                          aria-expanded={isSelected}
                          aria-label={`Inspect request ${u.request_id || `#${u.id}`} (${u.model}) at ${u.created_at.replace('T', ' ').slice(0, 19)} UTC`}
                          onClick={(e) => {
                            e.stopPropagation()
                            onSelectUsage(u)
                          }}
                          className="rounded text-left text-slate-600 dark:text-slate-400 hover:text-blue-700 dark:hover:text-blue-400 cursor-pointer"
                        >
                          {u.created_at.replace('T', ' ').slice(0, 19)}
                        </button>
                      </td>
                      <td className="py-2.5 px-4 text-slate-900 dark:text-slate-100">
                        {u.token_id}
                      </td>
                      <td className="py-2.5 px-4 text-slate-800 dark:text-slate-200">
                        {u.channel_id}{' '}
                        <span className="text-slate-500 dark:text-slate-400">
                          ({u.backend_family})
                        </span>
                      </td>
                      <td className="py-2.5 px-4 text-blue-700 dark:text-blue-400 font-medium">
                        {u.model}
                      </td>
                      <td className="py-2.5 px-4 text-right text-slate-700 dark:text-slate-300">
                        {u.prompt_tokens.toLocaleString()} / {u.cached_tokens.toLocaleString()} /{' '}
                        {(u.output_tokens + u.thinking_tokens).toLocaleString()}
                      </td>
                      <td className="py-2.5 px-4 text-right font-semibold text-slate-900 dark:text-slate-50">
                        ${(u.cost_micro_usd / 1_000_000).toFixed(6)}
                      </td>
                      <td className="py-2.5 px-4 text-right text-slate-600 dark:text-slate-400 whitespace-nowrap">
                        {u.latency_ms.toLocaleString()} ms
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* Request Inspector Drawer */}
      {selectedUsage && (
        <aside
          ref={inspectorRef}
          tabIndex={-1}
          role="dialog"
          aria-modal="false"
          aria-label="Request Inspector"
          className="fixed top-0 right-0 h-full w-[420px] max-w-full bg-white dark:bg-[#111827] border-l border-slate-200 dark:border-slate-700 shadow-2xl z-30 flex flex-col justify-between"
        >
          <div className="flex-1 overflow-y-auto">
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between sticky top-0 bg-white dark:bg-[#111827]">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-50">
                Request Inspector
              </h3>
              <button
                ref={inspectorCloseButtonRef}
                type="button"
                aria-label="Close Inspector"
                onClick={() => onSelectUsage(null)}
                className="inline-flex items-center gap-1 rounded-md border border-slate-300 dark:border-slate-700 px-2 py-1 font-mono text-[11px] text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
              >
                ESC <X className="h-3 w-3" />
              </button>
            </div>

            <div className="px-5 py-3 divide-y divide-slate-200 dark:divide-slate-800 text-xs font-mono">
              <div className="py-2.5 flex items-center justify-between gap-3">
                <span className="text-slate-600 dark:text-slate-400 font-sans">Request ID</span>
                <div className="flex items-center gap-2 min-w-0">
                  <span className="text-slate-900 dark:text-slate-100 font-semibold truncate">
                    {selectedUsage.request_id || '—'}
                  </span>
                  {selectedUsage.request_id && (
                    <button
                      type="button"
                      onClick={() => onCopy(selectedUsage.request_id, 'Request ID')}
                      className="inline-flex items-center gap-1 rounded border border-slate-300 dark:border-slate-700 px-1.5 py-0.5 text-[11px] font-sans text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer shrink-0"
                    >
                      {copiedKey === selectedUsage.request_id ? (
                        <Check className="h-3 w-3 text-teal-600" />
                      ) : (
                        <Copy className="h-3 w-3" />
                      )}
                      {copiedKey === selectedUsage.request_id ? 'Copied' : 'Copy'}
                    </button>
                  )}
                </div>
              </div>
              {[
                ['Log ID', `#${selectedUsage.id}`],
                ['Time (UTC)', selectedUsage.created_at.replace('T', ' ').slice(0, 19)],
                ['Status', formatStatusLabel(selectedUsage.status_code)],
                ['Token', selectedUsage.token_id || '—'],
                ['Channel', selectedUsage.channel_id || '—'],
                ['Backend Family', (selectedUsage.backend_family || '—').toUpperCase()],
                ['Model', selectedUsage.model],
                ['Service Tier', selectedUsage.service_tier || 'standard'],
                ['Prompt Tokens', selectedUsage.prompt_tokens.toLocaleString()],
                ['Cached Tokens', selectedUsage.cached_tokens.toLocaleString()],
                ['Cache Write Tokens', (selectedUsage.cache_write_tokens ?? 0).toLocaleString()],
                ['Output Tokens', selectedUsage.output_tokens.toLocaleString()],
                ['Thinking Tokens', selectedUsage.thinking_tokens.toLocaleString()],
                ['Grounding Queries', (selectedUsage.grounding_queries ?? 0).toLocaleString()],
                ['Live Audio', `${(selectedUsage.live_audio_seconds ?? 0).toFixed(1)}s`],
                ['Live Video', `${(selectedUsage.live_video_seconds ?? 0).toFixed(1)}s`],
                ['Latency', `${selectedUsage.latency_ms.toLocaleString()} ms`],
                ['Cost', `$${(selectedUsage.cost_micro_usd / 1_000_000).toFixed(6)}`],
              ].map(([k, v]) => (
                <div key={k} className="py-2.5 flex items-center justify-between gap-3">
                  <span className="text-slate-600 dark:text-slate-400 font-sans">{k}</span>
                  <span
                    className={`tabular-nums ${
                      k === 'Model' || k === 'Cost'
                        ? 'text-blue-700 dark:text-blue-400 font-semibold'
                        : 'text-slate-900 dark:text-slate-100'
                    }`}
                  >
                    {v}
                  </span>
                </div>
              ))}
            </div>
          </div>

          <div className="px-5 py-3.5 border-t border-slate-200 dark:border-slate-800 flex items-center gap-2.5 bg-[#f8fafc] dark:bg-[#0f172a]">
            <button
              type="button"
              disabled={!selectedUsage.token_id}
              onClick={() => onUpdateUsageFilter('token_id', selectedUsage.token_id)}
              className="flex-1 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 py-1.5 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-45"
            >
              Filter by Token
            </button>
            <button
              type="button"
              disabled={!selectedUsage.channel_id}
              onClick={() => onUpdateUsageFilter('channel_id', selectedUsage.channel_id)}
              className="flex-1 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 py-1.5 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-45"
            >
              Filter by Channel
            </button>
          </div>
        </aside>
      )}
    </div>
  )
}
