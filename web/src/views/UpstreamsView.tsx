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
  VertexChannelConfig,
  VertexEditorState,
} from '../types'
import { sanitizeProxyURL } from '../lib/format'
import { StatusPill, UsageBar, type PillTone } from '../components/MetricCard'

interface UpstreamsViewProps {
  cfg: GemMuxConfig
  health: KeyHealth[]
  scopes: ScopeStats[]
  aisEditor: AIStudioEditorState | null
  aisProbe: ProbeBannerState | null
  vtxEditor: VertexEditorState | null
  vtxProbe: ProbeBannerState | null
  rowProbes: Record<string, ProbeBannerState>
  savingUpstream: boolean
  upstreamFormError: string
  fetchingCh: string
  fetchedModels: DiscoveredModel[]
  onOpenNewAIStudio: () => void
  onOpenEditAIStudio: (ch: AIStudioChannelConfig) => void
  onChangeAIStudioEditor: (next: AIStudioEditorState | null) => void
  onTestAIStudioDraft: () => void
  onSaveAIStudio: () => void
  onCancelAIStudio: () => void
  onOpenNewVertex: () => void
  onOpenEditVertex: (ch: VertexChannelConfig) => void
  onChangeVertexEditor: (next: VertexEditorState | null) => void
  onTestVertexDraft: () => void
  onSaveVertex: () => void
  onCancelVertex: () => void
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
  aisEditor,
  aisProbe,
  vtxEditor,
  vtxProbe,
  rowProbes,
  savingUpstream,
  upstreamFormError,
  fetchingCh,
  fetchedModels,
  onOpenNewAIStudio,
  onOpenEditAIStudio,
  onChangeAIStudioEditor,
  onTestAIStudioDraft,
  onSaveAIStudio,
  onCancelAIStudio,
  onOpenNewVertex,
  onOpenEditVertex,
  onChangeVertexEditor,
  onTestVertexDraft,
  onSaveVertex,
  onCancelVertex,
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

  const inputCls =
    'w-full rounded-md font-mono text-xs text-slate-900 dark:text-slate-100 bg-white dark:bg-[#090d16] border border-slate-300 dark:border-slate-700 px-3 py-2 disabled:bg-slate-100 dark:disabled:bg-slate-900 disabled:text-slate-500'
  const labelCls =
    'block font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400'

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

        {aisEditor && (
          <div className="rounded-lg border border-blue-300 dark:border-blue-500/40 bg-white dark:bg-[#111827] p-5 space-y-5 shadow-xs">
            <div className="flex items-center justify-between gap-4 border-b border-slate-200 dark:border-slate-800 pb-3">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-50">
                {aisEditor.mode === 'create'
                  ? 'New Google AI Studio Channel'
                  : `Edit Google AI Studio Channel · ${aisEditor.originalID}`}
              </h3>
              <StatusPill
                label={aisEditor.mode === 'create' ? 'UNSAVED DRAFT' : 'EDITING'}
                tone="brand"
              />
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <div className="space-y-1">
                <label htmlFor="ais-id" className={labelCls}>
                  Channel ID
                </label>
                <input
                  id="ais-id"
                  type="text"
                  value={aisEditor.id}
                  disabled={aisEditor.mode === 'edit'}
                  onChange={(e) => onChangeAIStudioEditor({ ...aisEditor, id: e.target.value })}
                  placeholder="aistudio-primary"
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="ais-priority" className={labelCls}>
                  Priority
                </label>
                <input
                  id="ais-priority"
                  type="number"
                  value={aisEditor.priority}
                  onChange={(e) =>
                    onChangeAIStudioEditor({ ...aisEditor, priority: e.target.value })
                  }
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="ais-name" className={labelCls}>
                  Display Name
                </label>
                <input
                  id="ais-name"
                  type="text"
                  value={aisEditor.name}
                  onChange={(e) => onChangeAIStudioEditor({ ...aisEditor, name: e.target.value })}
                  placeholder="AI Studio Primary"
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="ais-baseurl" className={labelCls}>
                  Base URL
                </label>
                <input
                  id="ais-baseurl"
                  type="text"
                  value={aisEditor.base_url}
                  onChange={(e) =>
                    onChangeAIStudioEditor({ ...aisEditor, base_url: e.target.value })
                  }
                  placeholder="https://generativelanguage.googleapis.com"
                  className={inputCls}
                />
              </div>
              <div className="md:col-span-2 grid grid-cols-1 md:grid-cols-3 gap-4 items-end">
                <div className="md:col-span-2 space-y-1">
                  <label htmlFor="ais-proxy" className={labelCls}>
                    Proxy URL <span className="font-normal text-slate-400">(Optional)</span>
                  </label>
                  <input
                    id="ais-proxy"
                    type="text"
                    value={aisEditor.proxy_url}
                    onChange={(e) =>
                      onChangeAIStudioEditor({ ...aisEditor, proxy_url: e.target.value })
                    }
                    placeholder="http://127.0.0.1:7890"
                    className={inputCls}
                  />
                </div>
                <label className="inline-flex items-center gap-2 font-mono text-xs text-slate-700 dark:text-slate-300 py-2 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={aisEditor.enabled}
                    onChange={(e) =>
                      onChangeAIStudioEditor({ ...aisEditor, enabled: e.target.checked })
                    }
                    className="accent-blue-600"
                  />
                  Channel Enabled
                </label>
              </div>

              {/* API Keys */}
              <div className="md:col-span-2 space-y-2.5 pt-1">
                <div className="flex items-center justify-between">
                  <span className={labelCls}>API Keys ({aisEditor.keys.length})</span>
                  <button
                    type="button"
                    onClick={() =>
                      onChangeAIStudioEditor({
                        ...aisEditor,
                        keys: [
                          ...aisEditor.keys,
                          {
                            id: `${aisEditor.id || 'ais'}-k${aisEditor.keys.length + 1}`,
                            api_key: '',
                            project_id: '',
                            tier: aisEditor.priority === '0' ? 'free' : 'paid',
                            enabled: true,
                            hasRedacted: false,
                          },
                        ],
                      })
                    }
                    className="font-mono text-xs text-blue-700 dark:text-blue-400 hover:underline cursor-pointer"
                  >
                    + Add Key to Pool
                  </button>
                </div>
                <div className="space-y-2">
                  {aisEditor.keys.map((k, idx) => (
                    <div
                      key={idx}
                      className="grid grid-cols-1 md:grid-cols-12 gap-2 items-center rounded-md border border-slate-200 dark:border-slate-800 p-2.5 bg-[#f8fafc] dark:bg-[#090d16]/70"
                    >
                      <input
                        aria-label={`Key ${idx + 1} ID`}
                        type="text"
                        value={k.id}
                        onChange={(e) => {
                          const next = [...aisEditor.keys]
                          next[idx] = { ...k, id: e.target.value }
                          onChangeAIStudioEditor({ ...aisEditor, keys: next })
                        }}
                        placeholder="key-id"
                        className="md:col-span-2 rounded-md font-mono text-xs bg-white dark:bg-[#111827] border border-slate-300 dark:border-slate-700 px-2.5 py-1.5"
                      />
                      <input
                        aria-label={`Key ${idx + 1} API Secret`}
                        type="password"
                        value={k.api_key}
                        onChange={(e) => {
                          const next = [...aisEditor.keys]
                          next[idx] = { ...k, api_key: e.target.value }
                          onChangeAIStudioEditor({ ...aisEditor, keys: next })
                        }}
                        placeholder={
                          k.hasRedacted
                            ? '•••••••• (unchanged — enter new key to rotate)'
                            : 'AIzaSy... or ${GEMINI_API_KEY}'
                        }
                        className="md:col-span-5 rounded-md font-mono text-xs bg-white dark:bg-[#111827] border border-slate-300 dark:border-slate-700 px-2.5 py-1.5"
                      />
                      <select
                        aria-label={`Key ${idx + 1} Tier`}
                        value={k.tier}
                        onChange={(e) => {
                          const next = [...aisEditor.keys]
                          next[idx] = { ...k, tier: e.target.value }
                          onChangeAIStudioEditor({ ...aisEditor, keys: next })
                        }}
                        className="md:col-span-2 rounded-md font-mono text-xs bg-white dark:bg-[#111827] border border-slate-300 dark:border-slate-700 px-2.5 py-1.5"
                      >
                        <option value="free">free</option>
                        <option value="paid">paid</option>
                      </select>
                      <label className="md:col-span-2 inline-flex items-center gap-1.5 font-mono text-xs text-slate-700 dark:text-slate-300 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={k.enabled}
                          onChange={(e) => {
                            const next = [...aisEditor.keys]
                            next[idx] = { ...k, enabled: e.target.checked }
                            onChangeAIStudioEditor({ ...aisEditor, keys: next })
                          }}
                          className="accent-blue-600"
                        />
                        Enabled
                      </label>
                      <div className="md:col-span-1 text-right">
                        {aisEditor.keys.length > 1 && (
                          <button
                            type="button"
                            onClick={() =>
                              onChangeAIStudioEditor({
                                ...aisEditor,
                                keys: aisEditor.keys.filter((_, j) => j !== idx),
                              })
                            }
                            aria-label={`Remove key ${k.id || idx + 1}`}
                            className="rounded p-1 text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 cursor-pointer"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
                <p className="text-xs text-slate-500 dark:text-slate-400">
                  Keys are saved atomically to <code className="font-mono">config.yaml</code> and
                  redacted in API responses. Existing <code className="font-mono">${'{ENV_VAR}'}</code>{' '}
                  and <code className="font-mono">file://</code> references are preserved.
                </p>
              </div>
            </div>

            {upstreamFormError && (
              <div
                role="alert"
                className="rounded-md border border-red-300 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-3.5 py-2.5 font-mono text-xs text-red-700 dark:text-red-300"
              >
                {upstreamFormError}
              </div>
            )}

            <div
              className={`rounded-md border-l-4 px-4 py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3 ${
                aisProbe?.loading
                  ? 'border-blue-600 bg-blue-50/70 dark:bg-blue-500/10'
                  : aisProbe?.result?.ok
                    ? 'border-teal-600 bg-teal-50/60 dark:bg-teal-500/10'
                    : aisProbe?.error || (aisProbe?.result && !aisProbe.result.ok)
                      ? 'border-red-600 bg-red-50/70 dark:bg-red-500/10'
                      : 'border-slate-300 dark:border-slate-700 bg-[#f8fafc] dark:bg-[#0f172a]'
              }`}
            >
              <div className="font-mono text-xs text-slate-700 dark:text-slate-200">
                {aisProbe?.loading
                  ? 'Probing Google AI Studio credentials…'
                  : aisProbe?.result?.ok
                    ? aisProbe.result.message
                    : aisProbe?.result && !aisProbe.result.ok
                      ? `Probe failed (${aisProbe.result.latency_ms} ms): ${aisProbe.result.error}`
                      : aisProbe?.error
                        ? `Probe failed: ${aisProbe.error}`
                        : 'Run Test Connection to verify credentials and discover reachable models before saving.'}
              </div>
              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={onTestAIStudioDraft}
                  disabled={aisProbe?.loading || savingUpstream}
                  className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-50"
                >
                  {aisProbe?.loading ? 'Testing…' : 'Test Connection'}
                </button>
                <button
                  type="button"
                  onClick={onSaveAIStudio}
                  disabled={savingUpstream}
                  className="rounded-md bg-slate-900 dark:bg-blue-600 px-3.5 py-1.5 font-mono text-xs font-semibold text-white hover:bg-blue-700 dark:hover:bg-blue-500 cursor-pointer disabled:opacity-50"
                >
                  {savingUpstream ? 'Saving…' : 'Save Channel'}
                </button>
                <button
                  type="button"
                  onClick={onCancelAIStudio}
                  className="rounded-md px-2.5 py-1.5 font-mono text-xs text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-100 cursor-pointer"
                >
                  Cancel
                </button>
              </div>
            </div>
          </div>
        )}

        <div className="space-y-3">
          {cfg.upstreams.aistudio.length === 0 && !aisEditor ? (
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
              return (
                <div
                  key={ch.id}
                  className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-4 sm:p-5 space-y-3"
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

        {vtxEditor && (
          <div className="rounded-lg border border-blue-300 dark:border-blue-500/40 bg-white dark:bg-[#111827] p-5 space-y-5 shadow-xs">
            <div className="flex items-center justify-between gap-4 border-b border-slate-200 dark:border-slate-800 pb-3">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-50">
                {vtxEditor.mode === 'create'
                  ? 'New Google Cloud Gemini Platform (Vertex AI) Channel'
                  : `Edit Cloud Gemini (Vertex AI) Channel · ${vtxEditor.originalID}`}
              </h3>
              <StatusPill
                label={vtxEditor.mode === 'create' ? 'UNSAVED DRAFT' : 'EDITING'}
                tone="brand"
              />
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <div className="space-y-1">
                <label htmlFor="vtx-id" className={labelCls}>
                  Channel ID
                </label>
                <input
                  id="vtx-id"
                  type="text"
                  value={vtxEditor.id}
                  disabled={vtxEditor.mode === 'edit'}
                  onChange={(e) => onChangeVertexEditor({ ...vtxEditor, id: e.target.value })}
                  placeholder="vertex-prod"
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="vtx-priority" className={labelCls}>
                  Priority
                </label>
                <input
                  id="vtx-priority"
                  type="number"
                  value={vtxEditor.priority}
                  onChange={(e) => onChangeVertexEditor({ ...vtxEditor, priority: e.target.value })}
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="vtx-name" className={labelCls}>
                  Display Name
                </label>
                <input
                  id="vtx-name"
                  type="text"
                  value={vtxEditor.name}
                  onChange={(e) => onChangeVertexEditor({ ...vtxEditor, name: e.target.value })}
                  placeholder="Cloud Gemini Prod"
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="vtx-auth" className={labelCls}>
                  Auth Type
                </label>
                <select
                  id="vtx-auth"
                  value={vtxEditor.auth_type}
                  onChange={(e) =>
                    onChangeVertexEditor({
                      ...vtxEditor,
                      auth_type: e.target.value as 'service_account' | 'adc' | 'express',
                    })
                  }
                  className={inputCls}
                >
                  <option value="service_account">
                    service_account (JSON Key File / Inline JSON)
                  </option>
                  <option value="adc">adc (Application Default Credentials)</option>
                  <option value="express">express (Vertex Express Mode API Key)</option>
                </select>
              </div>

              {vtxEditor.auth_type !== 'express' && (
                <>
                  <div className="space-y-1">
                    <label htmlFor="vtx-proj" className={labelCls}>
                      GCP Project ID
                    </label>
                    <input
                      id="vtx-proj"
                      type="text"
                      value={vtxEditor.project_id}
                      onChange={(e) =>
                        onChangeVertexEditor({ ...vtxEditor, project_id: e.target.value })
                      }
                      placeholder="gemmux-prod-4192"
                      className={inputCls}
                    />
                  </div>
                  <div className="space-y-1">
                    <label htmlFor="vtx-loc" className={labelCls}>
                      Default Location
                    </label>
                    <input
                      id="vtx-loc"
                      type="text"
                      value={vtxEditor.default_location}
                      onChange={(e) =>
                        onChangeVertexEditor({ ...vtxEditor, default_location: e.target.value })
                      }
                      placeholder="us-central1 or global"
                      className={inputCls}
                    />
                  </div>
                </>
              )}

              {vtxEditor.auth_type === 'service_account' && (
                <>
                  <div className="space-y-1">
                    <label htmlFor="vtx-credfile" className={labelCls}>
                      Credentials File Path
                    </label>
                    <input
                      id="vtx-credfile"
                      type="text"
                      value={vtxEditor.credentials_file}
                      onChange={(e) =>
                        onChangeVertexEditor({ ...vtxEditor, credentials_file: e.target.value })
                      }
                      placeholder="./service-account.json"
                      className={inputCls}
                    />
                  </div>
                  <div className="space-y-1">
                    <label htmlFor="vtx-credjson" className={labelCls}>
                      Inline Credentials JSON{' '}
                      <span className="font-normal text-slate-400">(Optional)</span>
                    </label>
                    <input
                      id="vtx-credjson"
                      type="password"
                      value={vtxEditor.credentials_json}
                      onChange={(e) =>
                        onChangeVertexEditor({ ...vtxEditor, credentials_json: e.target.value })
                      }
                      placeholder={
                        vtxEditor.hasRedactedJSON
                          ? '•••••••• (unchanged — paste new JSON to replace)'
                          : '{"type":"service_account",...}'
                      }
                      className={inputCls}
                    />
                  </div>
                </>
              )}

              {vtxEditor.auth_type === 'express' && (
                <div className="md:col-span-2 space-y-1">
                  <label htmlFor="vtx-express" className={labelCls}>
                    Vertex Express API Key
                  </label>
                  <input
                    id="vtx-express"
                    type="password"
                    value={vtxEditor.express_api_key}
                    onChange={(e) =>
                      onChangeVertexEditor({ ...vtxEditor, express_api_key: e.target.value })
                    }
                    placeholder={
                      vtxEditor.hasRedactedExpress
                        ? '•••••••• (unchanged — enter new key to rotate)'
                        : 'AQ.Ab8RN6...'
                    }
                    className={inputCls}
                  />
                </div>
              )}

              {vtxEditor.auth_type === 'adc' && (
                <div className="md:col-span-2 rounded-md border border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#090d16] px-3 py-2 font-mono text-xs text-slate-600 dark:text-slate-400">
                  Uses Google Application Default Credentials (GOOGLE_APPLICATION_CREDENTIALS or
                  GCE/Cloud Run metadata server).
                </div>
              )}

              <div className="space-y-1">
                <label htmlFor="vtx-proxy" className={labelCls}>
                  Proxy URL <span className="font-normal text-slate-400">(Optional)</span>
                </label>
                <input
                  id="vtx-proxy"
                  type="text"
                  value={vtxEditor.proxy_url}
                  onChange={(e) =>
                    onChangeVertexEditor({ ...vtxEditor, proxy_url: e.target.value })
                  }
                  placeholder="socks5h://127.0.0.1:1080"
                  className={inputCls}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="vtx-gcs" className={labelCls}>
                  GCS Staging Bucket <span className="font-normal text-slate-400">(Optional)</span>
                </label>
                <input
                  id="vtx-gcs"
                  type="text"
                  value={vtxEditor.gcs_bucket}
                  onChange={(e) =>
                    onChangeVertexEditor({ ...vtxEditor, gcs_bucket: e.target.value })
                  }
                  placeholder="my-gemmux-tmp-bucket"
                  className={inputCls}
                />
              </div>

              <div className="md:col-span-2 grid grid-cols-2 md:grid-cols-5 gap-3 items-end pt-1">
                <div className="space-y-1">
                  <label htmlFor="vtx-daily" className={labelCls}>
                    Daily USD Cap
                  </label>
                  <input
                    id="vtx-daily"
                    type="number"
                    step="0.5"
                    value={vtxEditor.daily_usd}
                    onChange={(e) =>
                      onChangeVertexEditor({ ...vtxEditor, daily_usd: e.target.value })
                    }
                    placeholder="20"
                    className={inputCls}
                  />
                </div>
                <div className="space-y-1">
                  <label htmlFor="vtx-monthly" className={labelCls}>
                    Monthly USD Cap
                  </label>
                  <input
                    id="vtx-monthly"
                    type="number"
                    step="1"
                    value={vtxEditor.monthly_usd}
                    onChange={(e) =>
                      onChangeVertexEditor({ ...vtxEditor, monthly_usd: e.target.value })
                    }
                    placeholder="200"
                    className={inputCls}
                  />
                </div>
                <div className="space-y-1">
                  <label htmlFor="vtx-conc" className={labelCls}>
                    Max Concurrency
                  </label>
                  <input
                    id="vtx-conc"
                    type="number"
                    value={vtxEditor.max_concurrency}
                    onChange={(e) =>
                      onChangeVertexEditor({ ...vtxEditor, max_concurrency: e.target.value })
                    }
                    placeholder="20"
                    className={inputCls}
                  />
                </div>
                <div className="space-y-1">
                  <label htmlFor="vtx-bgconc" className={labelCls}>
                    Max BG Conc.
                  </label>
                  <input
                    id="vtx-bgconc"
                    type="number"
                    value={vtxEditor.max_bg_concurrency}
                    onChange={(e) =>
                      onChangeVertexEditor({ ...vtxEditor, max_bg_concurrency: e.target.value })
                    }
                    placeholder="3"
                    className={inputCls}
                  />
                </div>
                <label className="inline-flex items-center gap-2 font-mono text-xs text-slate-700 dark:text-slate-300 py-2 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={vtxEditor.enabled}
                    onChange={(e) =>
                      onChangeVertexEditor({ ...vtxEditor, enabled: e.target.checked })
                    }
                    className="accent-blue-600"
                  />
                  Enabled
                </label>
              </div>
            </div>

            {upstreamFormError && (
              <div
                role="alert"
                className="rounded-md border border-red-300 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-3.5 py-2.5 font-mono text-xs text-red-700 dark:text-red-300"
              >
                {upstreamFormError}
              </div>
            )}

            <div
              className={`rounded-md border-l-4 px-4 py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3 ${
                vtxProbe?.loading
                  ? 'border-blue-600 bg-blue-50/70 dark:bg-blue-500/10'
                  : vtxProbe?.result?.ok
                    ? 'border-teal-600 bg-teal-50/60 dark:bg-teal-500/10'
                    : vtxProbe?.error || (vtxProbe?.result && !vtxProbe.result.ok)
                      ? 'border-red-600 bg-red-50/70 dark:bg-red-500/10'
                      : 'border-slate-300 dark:border-slate-700 bg-[#f8fafc] dark:bg-[#0f172a]'
              }`}
            >
              <div className="font-mono text-xs text-slate-700 dark:text-slate-200">
                {vtxProbe?.loading
                  ? 'Verifying Google Cloud Gemini Platform (Vertex AI) credentials…'
                  : vtxProbe?.result?.ok
                    ? vtxProbe.result.message
                    : vtxProbe?.result && !vtxProbe.result.ok
                      ? `Probe failed (${vtxProbe.result.latency_ms} ms): ${vtxProbe.result.error}`
                      : vtxProbe?.error
                        ? `Probe failed: ${vtxProbe.error}`
                        : 'Run Test Connection to validate authentication against Google Cloud.'}
              </div>
              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={onTestVertexDraft}
                  disabled={vtxProbe?.loading || savingUpstream}
                  className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-50"
                >
                  {vtxProbe?.loading ? 'Testing…' : 'Test Connection'}
                </button>
                <button
                  type="button"
                  onClick={onSaveVertex}
                  disabled={savingUpstream}
                  className="rounded-md bg-slate-900 dark:bg-blue-600 px-3.5 py-1.5 font-mono text-xs font-semibold text-white hover:bg-blue-700 dark:hover:bg-blue-500 cursor-pointer disabled:opacity-50"
                >
                  {savingUpstream ? 'Saving…' : 'Save Channel'}
                </button>
                <button
                  type="button"
                  onClick={onCancelVertex}
                  className="rounded-md px-2.5 py-1.5 font-mono text-xs text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-100 cursor-pointer"
                >
                  Cancel
                </button>
              </div>
            </div>
          </div>
        )}

        <div className="space-y-3">
          {cfg.upstreams.vertex.length === 0 && !vtxEditor ? (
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
              return (
                <div
                  key={ch.id}
                  className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-4 sm:p-5 space-y-3"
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
                  <span className="font-mono text-xs truncate text-slate-900 dark:text-slate-100" title={fm.id}>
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
    </div>
  )
}
