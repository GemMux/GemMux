import { Download, Plus, Server, Trash2 } from 'lucide-react'
import type {
  AIStudioChannelConfig,
  AIStudioEditorState,
  ConfirmRequest,
  DiscoveredModel,
  GemMuxConfig,
  KeyHealth,
  ProbeBannerState,
  ScopeStats,
  UpstreamDraft,
  VertexChannelConfig,
  VertexEditorState,
} from '../types'
import { sanitizeProxyURL } from '../lib/format'
import { StatusPill, UsageBar, type PillTone } from '../components/MetricCard'
import { ChannelEditorDrawer } from '../components/ChannelEditorDrawer'

interface UpstreamsViewProps {
  cfg: GemMuxConfig
  health: KeyHealth[]
  scopes: ScopeStats[]
  draft: UpstreamDraft | null
  draftProbe: ProbeBannerState | null
  draftError: string
  draftDirty: boolean
  rowProbes: Record<string, ProbeBannerState>
  savingUpstream: boolean
  fetchingCh: string
  fetchedModels: DiscoveredModel[]
  onOpenNewAIStudio: () => void
  onOpenEditAIStudio: (ch: AIStudioChannelConfig) => void
  onOpenNewVertex: () => void
  onOpenEditVertex: (ch: VertexChannelConfig) => void
  onChangeAIStudioDraft: (
    next: AIStudioEditorState | ((prev: AIStudioEditorState) => AIStudioEditorState),
  ) => void
  onChangeVertexDraft: (
    next: VertexEditorState | ((prev: VertexEditorState) => VertexEditorState),
  ) => void
  onTestDraft: () => void
  onSaveDraft: () => void
  onRequestCloseDrawer: () => void
  onTestSavedChannel: (backend: 'aistudio' | 'vertex', channelID: string) => void
  onToggleEnabled: (backend: 'aistudio' | 'vertex', channelID: string) => void
  onDeleteChannel: (backend: 'aistudio' | 'vertex', channelID: string) => Promise<void>
  onFetchModels: (channelID: string) => void
  onAddModel: (id: string, upstream: string) => void
  onRequestConfirm: (req: ConfirmRequest) => void
}

function keyStateTone(state: string): PillTone {
  if (state === 'healthy') return 'healthy'
  if (state === 'unverified') return 'neutral'
  if (state === 'dead' || state === 'invalid') return 'danger'
  return 'warning'
}

export function UpstreamsView({
  cfg,
  health,
  scopes,
  draft,
  draftProbe,
  draftError,
  draftDirty,
  rowProbes,
  savingUpstream,
  fetchingCh,
  fetchedModels,
  onOpenNewAIStudio,
  onOpenEditAIStudio,
  onOpenNewVertex,
  onOpenEditVertex,
  onChangeAIStudioDraft,
  onChangeVertexDraft,
  onTestDraft,
  onSaveDraft,
  onRequestCloseDrawer,
  onTestSavedChannel,
  onToggleEnabled,
  onDeleteChannel,
  onFetchModels,
  onAddModel,
  onRequestConfirm,
}: UpstreamsViewProps) {
  const scopeByChannel = new Map<string, ScopeStats>()
  for (const s of scopes) {
    if (s.scope_type === 'channel') scopeByChannel.set(s.scope_id, s)
  }

  const channelEntries = (backend: 'aistudio' | 'vertex', channelID: string) =>
    health.filter((h) => h.backend_family === backend && h.channel_id === channelID)

  const verificationPill = (
    backend: 'aistudio' | 'vertex',
    channelID: string,
    enabled: boolean,
  ): { label: string; tone: PillTone } => {
    if (!enabled) return { label: 'DISABLED', tone: 'neutral' }
    const entries = channelEntries(backend, channelID)
    if (entries.some((e) => e.state === 'healthy')) return { label: 'VERIFIED', tone: 'healthy' }
    if (entries.some((e) => e.state === 'invalid' || e.state === 'dead')) {
      return { label: 'INVALID', tone: 'danger' }
    }
    if (entries.some((e) => e.state === 'rpm_cooldown' || e.state === 'rpd_sleep')) {
      return { label: 'COOLDOWN', tone: 'warning' }
    }
    return { label: 'UNVERIFIED', tone: 'neutral' }
  }

  const renderChannelBudgetBars = (
    channelID: string,
    budget?: {
      daily_usd?: number
      monthly_usd?: number
      max_concurrency?: number
      max_bg_concurrency?: number
    },
  ) => {
    if (!budget) return null
    const hasAny =
      (budget.daily_usd || 0) > 0 ||
      (budget.monthly_usd || 0) > 0 ||
      (budget.max_concurrency || 0) > 0 ||
      (budget.max_bg_concurrency || 0) > 0
    if (!hasAny) return null
    const st = scopeByChannel.get(channelID)
    return (
      <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3 pt-2.5 border-t border-slate-100 dark:border-slate-800">
        {(budget.daily_usd || 0) > 0 && (
          <UsageBar
            label="Daily"
            used={st?.daily_spent_usd || 0}
            cap={budget.daily_usd!}
            formatValue={(n) => `$${n.toFixed(2)}`}
          />
        )}
        {(budget.monthly_usd || 0) > 0 && (
          <UsageBar
            label="Monthly"
            used={st?.monthly_spent_usd || 0}
            cap={budget.monthly_usd!}
            formatValue={(n) => `$${n.toFixed(2)}`}
          />
        )}
        {(budget.max_concurrency || 0) > 0 && (
          <UsageBar
            label="Sync Slots"
            used={st?.inflight_concurrency || 0}
            cap={budget.max_concurrency!}
            formatValue={(n) => String(Math.round(n))}
          />
        )}
        {(budget.max_bg_concurrency || 0) > 0 && (
          <UsageBar
            label="BG Slots"
            used={st?.inflight_bg_concurrency || 0}
            cap={budget.max_bg_concurrency!}
            formatValue={(n) => String(Math.round(n))}
          />
        )}
      </div>
    )
  }

  return (
    <div className="space-y-8">
      {/* Section 1: Google AI Studio */}
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h2 className="text-base font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
              <Server className="h-4 w-4 text-blue-700 dark:text-blue-400" />
              Google AI Studio Key Pools
            </h2>
            <p className="text-xs text-slate-600 dark:text-slate-400 mt-0.5">
              Supports custom <code className="font-mono">base_url</code> reverse proxies,{' '}
              <code className="font-mono">SOCKS5/HTTP(S)</code> proxies, and multi-key pools with
              Pacific-Midnight RPD sleep.
            </p>
          </div>
          <button
            type="button"
            onClick={onOpenNewAIStudio}
            className="inline-flex items-center gap-1.5 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3.5 py-2 text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer"
          >
            <Plus className="h-3.5 w-3.5" /> Add AI Studio Channel
          </button>
        </div>

        <div className="space-y-3">
          {cfg.upstreams.aistudio.length === 0 ? (
            <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-5 flex flex-wrap items-center justify-between gap-4">
              <span className="font-mono text-xs text-slate-600 dark:text-slate-400">
                No Google AI Studio channels configured yet.
              </span>
              <button
                type="button"
                onClick={onOpenNewAIStudio}
                className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 px-3 py-1.5 text-xs font-mono hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
              >
                <Plus className="h-3.5 w-3.5" /> Add AI Studio Channel
              </button>
            </div>
          ) : (
            cfg.upstreams.aistudio.map((ch) => {
              const vPill = verificationPill('aistudio', ch.id, ch.enabled)
              const keyHealthList = channelEntries('aistudio', ch.id)
              const rowProbe = rowProbes[ch.id]
              const isEditing =
                draft?.kind === 'aistudio' && draft.state.originalID === ch.id
              return (
                <div
                  key={ch.id}
                  className={`rounded-lg border bg-white dark:bg-[#111827] p-4 sm:p-5 space-y-3 transition-colors ${
                    isEditing
                      ? 'border-blue-400 dark:border-blue-500/60 ring-1 ring-blue-200 dark:ring-blue-500/20'
                      : 'border-slate-200 dark:border-slate-800'
                  }`}
                >
                  <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-3">
                    <div className="space-y-1.5 min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-bold text-slate-900 dark:text-slate-50">
                          {ch.name || ch.id}
                        </span>
                        <StatusPill label={`P${ch.priority}`} tone="brand" />
                        <StatusPill
                          label={ch.enabled ? 'ENABLED' : 'DISABLED'}
                          tone={ch.enabled ? 'healthy' : 'neutral'}
                        />
                        <StatusPill label={vPill.label} tone={vPill.tone} />
                      </div>
                      <div className="font-mono text-xs text-slate-600 dark:text-slate-400 break-words">
                        ID: {ch.id} · {ch.base_url || 'https://generativelanguage.googleapis.com'} ·
                        Proxy: {sanitizeProxyURL(ch.proxy_url) || 'direct'} · {ch.keys.length}{' '}
                        {ch.keys.length === 1 ? 'key' : 'keys'}
                      </div>
                      {keyHealthList.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                          {keyHealthList.map((kh) => (
                            <StatusPill
                              key={kh.unique_key}
                              label={`${kh.key_id}: ${kh.state}`}
                              tone={keyStateTone(kh.state)}
                            />
                          ))}
                        </div>
                      )}
                    </div>

                    <div className="flex flex-wrap items-center gap-2 shrink-0">
                      <button
                        type="button"
                        onClick={() => onTestSavedChannel('aistudio', ch.id)}
                        disabled={rowProbe?.loading}
                        className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-50"
                      >
                        {rowProbe?.loading ? 'Testing…' : 'Test'}
                      </button>
                      <button
                        type="button"
                        onClick={() => onOpenEditAIStudio(ch)}
                        className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        onClick={() => onToggleEnabled('aistudio', ch.id)}
                        disabled={savingUpstream}
                        className="rounded-md border border-slate-300 dark:border-slate-700 px-3 py-1.5 text-xs font-mono text-slate-700 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
                      >
                        {ch.enabled ? 'Disable' : 'Enable'}
                      </button>
                      <button
                        type="button"
                        onClick={() => onFetchModels(ch.id)}
                        disabled={fetchingCh === ch.id}
                        className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white dark:hover:bg-blue-600 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        <Download className="h-3.5 w-3.5" />
                        {fetchingCh === ch.id ? 'Fetching…' : 'Fetch Live Models'}
                      </button>
                      <button
                        type="button"
                        onClick={() =>
                          onRequestConfirm({
                            title: `Delete AI Studio channel "${ch.id}"?`,
                            description:
                              'This removes the channel and its key pool from config.yaml immediately. Requests pinned to this channel will fail until updated.',
                            confirmLabel: 'Delete Channel',
                            destructive: true,
                            onConfirm: () => onDeleteChannel('aistudio', ch.id),
                          })
                        }
                        disabled={savingUpstream}
                        aria-label={`Delete channel ${ch.id}`}
                        className="rounded-md p-1.5 text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 cursor-pointer"
                      >
                        <Trash2 className="h-4 w-4" />
                      </button>
                    </div>
                  </div>

                  {renderChannelBudgetBars(ch.id, ch.budget)}

                  {rowProbe && !rowProbe.loading && (rowProbe.result || rowProbe.error) && (
                    <div
                      className={`rounded-md border-l-4 px-3 py-2 font-mono text-xs ${
                        rowProbe.result?.ok
                          ? 'border-teal-600 bg-teal-50/60 text-teal-900 dark:bg-teal-500/10 dark:text-teal-200'
                          : 'border-red-600 bg-red-50/70 text-red-800 dark:bg-red-500/10 dark:text-red-200'
                      }`}
                    >
                      {rowProbe.result?.ok
                        ? rowProbe.result.message
                        : `Probe failed (${rowProbe.result?.latency_ms ?? 0} ms): ${rowProbe.result?.error || rowProbe.error}`}
                    </div>
                  )}
                </div>
              )
            })
          )}
        </div>
      </section>

      {/* Section 2: Google Cloud Gemini Platform (Vertex AI) */}
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h2 className="text-base font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
              <Server className="h-4 w-4 text-teal-700 dark:text-teal-400" />
              Google Cloud Gemini Platform (Vertex AI) Channels
            </h2>
            <p className="text-xs text-slate-600 dark:text-slate-400 mt-0.5">
              Strictly uses official <code className="font-mono">googleapis.com</code> regional
              endpoints with unified <code className="font-mono">proxy_url</code> tunneling and
              fixed-tier deposit hard budget caps.
            </p>
          </div>
          <button
            type="button"
            onClick={onOpenNewVertex}
            className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-slate-100 px-3.5 py-2 text-xs font-semibold hover:bg-slate-900 hover:text-white dark:hover:bg-blue-600 transition-colors cursor-pointer"
          >
            <Plus className="h-3.5 w-3.5" /> Add Cloud Gemini (Vertex AI) Channel
          </button>
        </div>

        <div className="space-y-3">
          {cfg.upstreams.vertex.length === 0 ? (
            <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-5 flex flex-wrap items-center justify-between gap-4">
              <span className="font-mono text-xs text-slate-600 dark:text-slate-400">
                No Google Cloud Gemini Platform (Vertex AI) channels configured yet.
              </span>
              <button
                type="button"
                onClick={onOpenNewVertex}
                className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 px-3 py-1.5 text-xs font-mono hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
              >
                <Plus className="h-3.5 w-3.5" /> Add Cloud Gemini Channel
              </button>
            </div>
          ) : (
            cfg.upstreams.vertex.map((ch) => {
              const vPill = verificationPill('vertex', ch.id, ch.enabled)
              const keyHealthList = channelEntries('vertex', ch.id)
              const rowProbe = rowProbes[ch.id]
              const isEditing =
                draft?.kind === 'vertex' && draft.state.originalID === ch.id
              return (
                <div
                  key={ch.id}
                  className={`rounded-lg border bg-white dark:bg-[#111827] p-4 sm:p-5 space-y-3 transition-colors ${
                    isEditing
                      ? 'border-blue-400 dark:border-blue-500/60 ring-1 ring-blue-200 dark:ring-blue-500/20'
                      : 'border-slate-200 dark:border-slate-800'
                  }`}
                >
                  <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-3">
                    <div className="space-y-1.5 min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-bold text-slate-900 dark:text-slate-50">
                          {ch.name || ch.id}
                        </span>
                        <StatusPill label={`P${ch.priority}`} tone="brand" />
                        <StatusPill
                          label={ch.enabled ? 'ENABLED' : 'DISABLED'}
                          tone={ch.enabled ? 'healthy' : 'neutral'}
                        />
                        <StatusPill label={vPill.label} tone={vPill.tone} />
                      </div>
                      <div className="font-mono text-xs text-slate-600 dark:text-slate-400 break-words">
                        Project: {ch.project_id || '—'} · Location: {ch.default_location || 'global'}{' '}
                        · Auth: {ch.auth_type} · Proxy: {sanitizeProxyURL(ch.proxy_url) || 'direct'}
                      </div>
                      {keyHealthList.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                          {keyHealthList.map((kh) => (
                            <StatusPill
                              key={kh.unique_key}
                              label={`${kh.key_id}: ${kh.state}`}
                              tone={keyStateTone(kh.state)}
                            />
                          ))}
                        </div>
                      )}
                    </div>

                    <div className="flex flex-wrap items-center gap-2 shrink-0">
                      <button
                        type="button"
                        onClick={() => onTestSavedChannel('vertex', ch.id)}
                        disabled={rowProbe?.loading}
                        className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-50"
                      >
                        {rowProbe?.loading ? 'Testing…' : 'Test Connection'}
                      </button>
                      <button
                        type="button"
                        onClick={() => onOpenEditVertex(ch)}
                        className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        onClick={() => onToggleEnabled('vertex', ch.id)}
                        disabled={savingUpstream}
                        className="rounded-md border border-slate-300 dark:border-slate-700 px-3 py-1.5 text-xs font-mono text-slate-700 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
                      >
                        {ch.enabled ? 'Disable' : 'Enable'}
                      </button>
                      <button
                        type="button"
                        onClick={() => onFetchModels(ch.id)}
                        disabled={fetchingCh === ch.id}
                        className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white dark:hover:bg-blue-600 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        <Download className="h-3.5 w-3.5" />
                        {fetchingCh === ch.id ? 'Verifying…' : 'Discover Models'}
                      </button>
                      <button
                        type="button"
                        onClick={() =>
                          onRequestConfirm({
                            title: `Delete Cloud Gemini channel "${ch.id}"?`,
                            description:
                              'This permanently removes this Google Cloud Gemini Platform (Vertex AI) channel from config.yaml.',
                            confirmLabel: 'Delete Channel',
                            destructive: true,
                            onConfirm: () => onDeleteChannel('vertex', ch.id),
                          })
                        }
                        disabled={savingUpstream}
                        aria-label={`Delete channel ${ch.id}`}
                        className="rounded-md p-1.5 text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 cursor-pointer"
                      >
                        <Trash2 className="h-4 w-4" />
                      </button>
                    </div>
                  </div>

                  {renderChannelBudgetBars(ch.id, ch.budget)}

                  {rowProbe && !rowProbe.loading && (rowProbe.result || rowProbe.error) && (
                    <div
                      className={`rounded-md border-l-4 px-3 py-2 font-mono text-xs ${
                        rowProbe.result?.ok
                          ? 'border-teal-600 bg-teal-50/60 text-teal-900 dark:bg-teal-500/10 dark:text-teal-200'
                          : 'border-red-600 bg-red-50/70 text-red-800 dark:bg-red-500/10 dark:text-red-200'
                      }`}
                    >
                      {rowProbe.result?.ok
                        ? rowProbe.result.message
                        : `Probe failed (${rowProbe.result?.latency_ms ?? 0} ms): ${rowProbe.result?.error || rowProbe.error}`}
                    </div>
                  )}
                </div>
              )
            })
          )}
        </div>
      </section>

      {fetchedModels.length > 0 && (
        <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-5 space-y-3">
          <h3 className="text-sm font-bold text-slate-900 dark:text-slate-50">
            Discovered Upstream Models ({fetchedModels.length}) — Click to Onboard
          </h3>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
            {fetchedModels.map((fm) => {
              const exists = cfg.models.some((m) => m.id === fm.id && m.enabled)
              return (
                <div
                  key={fm.id}
                  className="rounded-md border border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#090d16] px-3 py-2 flex items-center justify-between gap-2"
                >
                  <span
                    className="font-mono text-xs truncate text-slate-900 dark:text-slate-100"
                    title={fm.id}
                  >
                    {fm.id}
                  </span>
                  <button
                    type="button"
                    onClick={() => onAddModel(fm.id, fm.id)}
                    disabled={exists}
                    className={`rounded-md text-xs font-mono px-2.5 py-1 cursor-pointer shrink-0 ${
                      exists
                        ? 'border border-teal-300 dark:border-teal-500/30 text-teal-700 dark:text-teal-400'
                        : 'bg-slate-900 dark:bg-blue-600 text-white hover:bg-blue-700 dark:hover:bg-blue-500'
                    }`}
                  >
                    {exists ? 'Onboarded' : '+ Enable'}
                  </button>
                </div>
              )
            })}
          </div>
        </section>
      )}

      <ChannelEditorDrawer
        draft={draft}
        probe={draftProbe}
        formError={draftError}
        isDirty={draftDirty}
        saving={savingUpstream}
        onChangeAIStudio={onChangeAIStudioDraft}
        onChangeVertex={onChangeVertexDraft}
        onTestDraft={onTestDraft}
        onSave={onSaveDraft}
        onRequestClose={onRequestCloseDrawer}
      />
    </div>
  )
}
