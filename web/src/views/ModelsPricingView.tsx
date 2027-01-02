import { useMemo, useState } from 'react'
import { Layers, Plus, RefreshCw, Search, X } from 'lucide-react'
import type { ConfirmRequest, ModelConfig, PricingSpec, PricingSyncStatus } from '../types'
import { StatusPill } from '../components/MetricCard'

interface ModelsPricingViewProps {
  models: ModelConfig[]
  pricing: PricingSpec[]
  pricingSyncStatus: PricingSyncStatus | null
  pricingSyncURL: string
  serverPriceSyncURL: string
  onChangePricingSyncURL: (url: string) => void
  syncingPricing: boolean
  onSyncRemotePricing: () => void
  onAddModel: (
    id: string,
    upstream: string,
    options?: { backends?: string[]; deposit_usd?: number | null },
  ) => Promise<boolean>
  onUpdateModel: (payload: {
    id: string
    upstream_model: string
    enabled: boolean
    backends: string[]
    deposit_usd: number | null
  }) => Promise<boolean>
  onDeleteModel: (id: string) => Promise<boolean>
  onToggleModel: (m: ModelConfig) => Promise<void>
  onRequestConfirm: (req: ConfirmRequest) => void
}

function formatPrice(val: number): string {
  if (!Number.isFinite(val) || val === 0) return '$0.00'
  const fixed4 = val.toFixed(4)
  const trimmed = fixed4.replace(/0+$/, '')
  const parts = trimmed.split('.')
  const dec = parts[1] || ''
  if (dec.length < 2) {
    return `$${val.toFixed(2)}`
  }
  return `$${parts[0]}.${dec}`
}

function formatBackendLabel(backend: string): string {
  const norm = backend.trim().toLowerCase()
  if (norm === 'aistudio') return 'AI Studio'
  if (norm === 'vertex') return 'Google Cloud Gemini Platform (Vertex AI)'
  return backend
}

export function ModelsPricingView({
  models,
  pricing,
  pricingSyncStatus,
  pricingSyncURL,
  serverPriceSyncURL,
  onChangePricingSyncURL,
  syncingPricing,
  onSyncRemotePricing,
  onAddModel,
  onUpdateModel,
  onDeleteModel,
  onToggleModel,
  onRequestConfirm,
}: ModelsPricingViewProps) {
  // Add form state
  const [newModelID, setNewModelID] = useState('')
  const [newModelUpstream, setNewModelUpstream] = useState('')
  const [newModelBackend, setNewModelBackend] = useState<'' | 'aistudio' | 'vertex'>('')
  const [newModelDeposit, setNewModelDeposit] = useState('')
  const [addFormError, setAddFormError] = useState('')
  const [addingModel, setAddingModel] = useState(false)

  // Inline row edit state
  const [editingID, setEditingID] = useState<string | null>(null)
  const [editUpstream, setEditUpstream] = useState('')
  const [editAIStudio, setEditAIStudio] = useState(true)
  const [editVertex, setEditVertex] = useState(true)
  const [editDeposit, setEditDeposit] = useState('')
  const [editError, setEditError] = useState('')
  const [savingEdit, setSavingEdit] = useState(false)

  // Pricing catalog search / filter / onboarding state
  const [catalogSearch, setCatalogSearch] = useState('')
  const [freeTierOnly, setFreeTierOnly] = useState(false)
  const [onboardingModelID, setOnboardingModelID] = useState<string | null>(null)

  const enabledModelIDs = useMemo(() => {
    const set = new Set<string>()
    for (const m of models) {
      if (m.enabled) {
        set.add(m.id.toLowerCase())
      }
    }
    return set
  }, [models])

  const filteredPricing = useMemo(() => {
    const q = catalogSearch.trim().toLowerCase()
    return pricing.filter((p) => {
      if (freeTierOnly && !p.has_free_tier) return false
      if (q && !p.model_id.toLowerCase().includes(q)) return false
      return true
    })
  }, [pricing, catalogSearch, freeTierOnly])

  const hasSyncURL = Boolean(pricingSyncURL.trim() || serverPriceSyncURL.trim())

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newModelID.trim()) return

    let depositOpt: number | undefined
    const trimmedDep = newModelDeposit.trim()
    if (trimmedDep !== '') {
      const parsed = Number(trimmedDep)
      if (!Number.isFinite(parsed) || parsed < 0) {
        setAddFormError('Deposit override must be a non-negative USD number.')
        return
      }
      depositOpt = parsed
    }

    setAddFormError('')
    setAddingModel(true)
    try {
      const options: { backends?: string[]; deposit_usd?: number | null } = {}
      if (newModelBackend) {
        options.backends = [newModelBackend]
      }
      if (depositOpt !== undefined) {
        options.deposit_usd = depositOpt
      }
      const ok = await onAddModel(
        newModelID,
        newModelUpstream,
        Object.keys(options).length > 0 ? options : undefined,
      )
      if (ok) {
        setNewModelID('')
        setNewModelUpstream('')
        setNewModelBackend('')
        setNewModelDeposit('')
      }
    } finally {
      setAddingModel(false)
    }
  }

  const startEdit = (m: ModelConfig) => {
    const normalized = (m.backends || []).map((b) => b.trim().toLowerCase()).filter(Boolean)
    const allowAll = normalized.length === 0
    setEditingID(m.id)
    setEditUpstream(m.upstream_model)
    setEditAIStudio(allowAll || normalized.includes('aistudio'))
    setEditVertex(allowAll || normalized.includes('vertex'))
    setEditDeposit(typeof m.deposit_usd === 'number' ? String(m.deposit_usd) : '')
    setEditError('')
  }

  const cancelEdit = () => {
    setEditingID(null)
    setEditError('')
  }

  const saveEdit = async (m: ModelConfig) => {
    let depositVal: number | null = null
    const trimmedDep = editDeposit.trim()
    if (trimmedDep !== '') {
      const parsed = Number(trimmedDep)
      if (!Number.isFinite(parsed) || parsed < 0) {
        setEditError('Deposit must be a non-negative number.')
        return
      }
      depositVal = parsed
    }

    const backends: string[] = []
    if (editAIStudio && !editVertex) {
      backends.push('aistudio')
    } else if (!editAIStudio && editVertex) {
      backends.push('vertex')
    }

    setEditError('')
    setSavingEdit(true)
    try {
      const ok = await onUpdateModel({
        id: m.id,
        upstream_model: editUpstream.trim() || m.id,
        enabled: m.enabled,
        backends,
        deposit_usd: depositVal,
      })
      if (ok) {
        setEditingID(null)
      }
    } finally {
      setSavingEdit(false)
    }
  }

  const handleEditKeyDown = (e: React.KeyboardEvent, m: ModelConfig) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      cancelEdit()
    } else if (e.key === 'Enter') {
      e.preventDefault()
      void saveEdit(m)
    }
  }

  const handleOnboardCatalogModel = async (modelID: string) => {
    setOnboardingModelID(modelID)
    try {
      await onAddModel(modelID, modelID)
    } finally {
      setOnboardingModelID((cur) => (cur === modelID ? null : cur))
    }
  }

  return (
    <div className="space-y-6">
      {/* TOP CARD: Explicit Model Onboarding Allowlist */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="p-4 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
                  <Layers className="h-4 w-4 text-blue-700 dark:text-blue-400" aria-hidden="true" />
                  Explicit Model Onboarding Allowlist
                </h2>
                <span className="inline-flex items-center rounded-full border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800 px-2 py-0.5 font-mono text-[11px] font-medium text-slate-700 dark:text-slate-300">
                  {models.length} {models.length === 1 ? 'rule' : 'rules'}
                </span>
              </div>
              <p className="text-xs text-slate-600 dark:text-slate-400 mt-1">
                Unlisted or disabled models are strictly blocked. Aliases automatically backfill the
                client-facing <code className="font-mono">model</code> field.
              </p>
            </div>

            <form
              onSubmit={(e) => void handleAdd(e)}
              className="flex flex-wrap items-center gap-2"
            >
              <input
                aria-label="Exposed Model ID or Alias"
                value={newModelID}
                onChange={(e) => setNewModelID(e.target.value)}
                placeholder="Exposed ID / Alias"
                className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 placeholder:text-slate-500 dark:placeholder:text-slate-400 w-36 sm:w-40"
              />
              <input
                aria-label="Upstream Gemini Model"
                value={newModelUpstream}
                onChange={(e) => setNewModelUpstream(e.target.value)}
                placeholder="Upstream Model"
                className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 placeholder:text-slate-500 dark:placeholder:text-slate-400 w-36 sm:w-44"
              />
              <select
                aria-label="Backend filter"
                value={newModelBackend}
                onChange={(e) =>
                  setNewModelBackend(e.target.value as '' | 'aistudio' | 'vertex')
                }
                className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 text-xs text-slate-900 dark:text-slate-100 max-w-52"
              >
                <option value="">All backends</option>
                <option value="aistudio">AI Studio</option>
                <option value="vertex">Google Cloud Gemini Platform (Vertex AI)</option>
              </select>
              <input
                aria-label="Deposit override in USD (optional)"
                type="number"
                min="0"
                step="0.01"
                value={newModelDeposit}
                onChange={(e) => {
                  setNewModelDeposit(e.target.value)
                  if (addFormError) setAddFormError('')
                }}
                placeholder="Deposit (USD)"
                className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 placeholder:text-slate-500 dark:placeholder:text-slate-400 w-36 tabular-nums"
              />
              <button
                type="submit"
                disabled={addingModel || !newModelID.trim()}
                className="inline-flex items-center gap-1 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3 py-1.5 text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                {addingModel ? 'Adding…' : 'Add'}
              </button>
            </form>
          </div>
          {addFormError && (
            <p role="alert" className="text-xs font-medium text-red-700 dark:text-red-400">
              {addFormError}
            </p>
          )}
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Exposed Model ID</th>
                <th className="py-2.5 px-4 font-semibold">Upstream Target</th>
                <th className="py-2.5 px-4 font-semibold">Backends</th>
                <th className="py-2.5 px-4 font-semibold">Deposit Override</th>
                <th className="py-2.5 px-4 font-semibold">Status</th>
                <th className="py-2.5 px-4 text-right font-semibold">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800">
              {models.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-6 px-4 text-center text-slate-600 dark:text-slate-400">
                    No models onboarded yet. Add a rule above or onboard one from the pricing catalog below.
                  </td>
                </tr>
              ) : (
                models.map((m) => {
                  const isEditing = editingID === m.id
                  const backends = (m.backends || []).filter(Boolean)

                  if (isEditing) {
                    return (
                      <tr
                        key={m.id}
                        className="bg-blue-50/50 dark:bg-blue-500/10 align-middle"
                      >
                        <td className="py-2.5 px-4 font-mono font-semibold text-slate-900 dark:text-slate-100">
                          {m.id}
                        </td>
                        <td className="py-2.5 px-4">
                          <input
                            aria-label={`Upstream target for ${m.id}`}
                            value={editUpstream}
                            onChange={(e) => setEditUpstream(e.target.value)}
                            onKeyDown={(e) => handleEditKeyDown(e, m)}
                            className="w-40 rounded-md border border-blue-600 dark:border-blue-400 bg-white dark:bg-[#090d16] px-2 py-1 font-mono text-xs text-slate-900 dark:text-slate-100 focus:outline-none focus:ring-2 focus:ring-blue-500/40"
                          />
                        </td>
                        <td className="py-2.5 px-4">
                          <div className="flex flex-col gap-1">
                            <label className="inline-flex items-center gap-1.5 text-xs text-slate-800 dark:text-slate-200 cursor-pointer">
                              <input
                                type="checkbox"
                                checked={editAIStudio}
                                onChange={(e) => setEditAIStudio(e.target.checked)}
                                className="h-3.5 w-3.5 rounded border-slate-300 dark:border-slate-600 text-blue-700 focus:ring-blue-500"
                              />
                              <span>AI Studio</span>
                            </label>
                            <label className="inline-flex items-center gap-1.5 text-xs text-slate-800 dark:text-slate-200 cursor-pointer">
                              <input
                                type="checkbox"
                                checked={editVertex}
                                onChange={(e) => setEditVertex(e.target.checked)}
                                className="h-3.5 w-3.5 rounded border-slate-300 dark:border-slate-600 text-blue-700 focus:ring-blue-500"
                              />
                              <span>Google Cloud Gemini Platform (Vertex AI)</span>
                            </label>
                          </div>
                        </td>
                        <td className="py-2.5 px-4">
                          <div className="space-y-1">
                            <div className="inline-flex items-center gap-1">
                              <span className="font-mono text-slate-600 dark:text-slate-400">$</span>
                              <input
                                aria-label={`Deposit override USD for ${m.id}`}
                                type="number"
                                min="0"
                                step="0.01"
                                value={editDeposit}
                                onChange={(e) => {
                                  setEditDeposit(e.target.value)
                                  if (editError) setEditError('')
                                }}
                                onKeyDown={(e) => handleEditKeyDown(e, m)}
                                placeholder="Default"
                                className="w-24 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2 py-1 font-mono text-xs text-slate-900 dark:text-slate-100 tabular-nums focus:outline-none focus:ring-2 focus:ring-blue-500/40"
                              />
                            </div>
                            {editError && (
                              <p role="alert" className="text-[11px] font-medium text-red-700 dark:text-red-400">
                                {editError}
                              </p>
                            )}
                          </div>
                        </td>
                        <td className="py-2.5 px-4">
                          <StatusPill
                            label={m.enabled ? 'ENABLED' : 'DISABLED'}
                            tone={m.enabled ? 'healthy' : 'neutral'}
                          />
                        </td>
                        <td className="py-2.5 px-4 text-right whitespace-nowrap">
                          <div className="inline-flex items-center gap-1.5">
                            <button
                              type="button"
                              disabled={savingEdit}
                              onClick={() => void saveEdit(m)}
                              className="rounded-md bg-slate-900 dark:bg-blue-600 px-2.5 py-1 text-xs font-semibold text-white hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50"
                            >
                              {savingEdit ? 'Saving…' : 'Save'}
                            </button>
                            <button
                              type="button"
                              disabled={savingEdit}
                              onClick={cancelEdit}
                              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-2.5 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer disabled:opacity-50"
                            >
                              Cancel
                            </button>
                          </div>
                        </td>
                      </tr>
                    )
                  }

                  return (
                    <tr key={m.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                      <td className="py-2.5 px-4 font-mono font-semibold text-slate-900 dark:text-slate-100">
                        {m.id}
                      </td>
                      <td className="py-2.5 px-4 font-mono text-blue-700 dark:text-blue-400">
                        {m.upstream_model}
                      </td>
                      <td className="py-2.5 px-4">
                        {backends.length === 0 ? (
                          <span className="inline-flex items-center rounded-md border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800 px-2 py-0.5 text-[11px] font-medium text-slate-700 dark:text-slate-300">
                            All backends
                          </span>
                        ) : (
                          <div className="flex flex-wrap items-center gap-1">
                            {backends.map((b) => {
                              const norm = b.trim().toLowerCase()
                              const badgeCls =
                                norm === 'aistudio'
                                  ? 'border-blue-200 bg-blue-50 text-blue-800 dark:border-blue-500/30 dark:bg-blue-500/15 dark:text-blue-300'
                                  : norm === 'vertex'
                                    ? 'border-indigo-200 bg-indigo-50 text-indigo-800 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300'
                                    : 'border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'
                              return (
                                <span
                                  key={b}
                                  className={`inline-flex items-center rounded-md border px-2 py-0.5 text-[11px] font-medium ${badgeCls}`}
                                >
                                  {formatBackendLabel(b)}
                                </span>
                              )
                            })}
                          </div>
                        )}
                      </td>
                      <td className="py-2.5 px-4 tabular-nums">
                        {typeof m.deposit_usd === 'number' ? (
                          <span className="font-mono font-medium text-slate-900 dark:text-slate-100">
                            {formatPrice(m.deposit_usd)}
                          </span>
                        ) : (
                          <span className="text-slate-600 dark:text-slate-400">
                            Catalog default
                          </span>
                        )}
                      </td>
                      <td className="py-2.5 px-4">
                        <StatusPill
                          label={m.enabled ? 'ENABLED' : 'DISABLED'}
                          tone={m.enabled ? 'healthy' : 'neutral'}
                        />
                      </td>
                      <td className="py-2.5 px-4 text-right whitespace-nowrap">
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => startEdit(m)}
                            className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                          >
                            Edit
                          </button>
                          <button
                            type="button"
                            onClick={() => void onToggleModel(m)}
                            className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                          >
                            {m.enabled ? 'Disable' : 'Enable'}
                          </button>
                          <button
                            type="button"
                            onClick={() =>
                              onRequestConfirm({
                                title: `Delete model "${m.id}"?`,
                                description:
                                  'Clients requesting this model ID will immediately be blocked unless it is re-added. This removes the model entry from config.yaml.',
                                confirmLabel: 'Delete Model',
                                destructive: true,
                                onConfirm: async () => {
                                  const ok = await onDeleteModel(m.id)
                                  if (ok && editingID === m.id) {
                                    setEditingID(null)
                                  }
                                },
                              })
                            }
                            className="rounded-md border border-red-200 dark:border-red-500/30 px-2.5 py-1 text-xs font-medium text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 transition-colors cursor-pointer"
                          >
                            Delete
                          </button>
                        </div>
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* BOTTOM CARD: Built-in Official Multi-Tier Pricing & Fixed Deposits */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="p-4 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] space-y-3">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
              <h2 className="text-sm font-bold text-slate-900 dark:text-slate-50">
                Built-in Official Multi-Tier Pricing & Fixed Deposits
              </h2>
              {pricingSyncStatus?.last_synced_at && (
                <p className="text-xs font-mono text-teal-700 dark:text-teal-400 mt-1">
                  Last remote sync: {pricingSyncStatus.last_synced_at} (
                  {pricingSyncStatus.last_sync_count} specs)
                </p>
              )}
              {pricingSyncStatus?.last_sync_error && (
                <p className="text-xs font-mono text-red-700 dark:text-red-400 mt-1">
                  Last sync warning: {pricingSyncStatus.last_sync_error}
                </p>
              )}
              {!hasSyncURL && (
                <p
                  id="pricing-sync-help"
                  className="text-xs text-slate-600 dark:text-slate-400 mt-1"
                >
                  Enter a remote pricing JSON URL or configure{' '}
                  <code className="font-mono">server.price_sync_url</code> to enable remote sync.
                </p>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-500 dark:text-slate-400"
                  aria-hidden="true"
                />
                <input
                  type="search"
                  aria-label="Search official pricing models"
                  value={catalogSearch}
                  onChange={(e) => setCatalogSearch(e.target.value)}
                  placeholder="Search official models..."
                  className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] pl-8 pr-7 py-1.5 text-xs text-slate-900 dark:text-slate-100 placeholder:text-slate-500 dark:placeholder:text-slate-400 w-48 sm:w-52"
                />
                {catalogSearch && (
                  <button
                    type="button"
                    aria-label="Clear model search"
                    onClick={() => setCatalogSearch('')}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200 cursor-pointer"
                  >
                    <X className="h-3.5 w-3.5" aria-hidden="true" />
                  </button>
                )}
              </div>

              <button
                type="button"
                aria-pressed={freeTierOnly}
                onClick={() => setFreeTierOnly((v) => !v)}
                className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer ${
                  freeTierOnly
                    ? 'border-teal-300 bg-teal-50 text-teal-800 dark:border-teal-500/40 dark:bg-teal-500/15 dark:text-teal-300'
                    : 'border-slate-300 bg-white text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800'
                }`}
              >
                <span
                  aria-hidden="true"
                  className={`h-2 w-2 rounded-full ${
                    freeTierOnly
                      ? 'bg-teal-600 dark:bg-teal-400'
                      : 'bg-slate-400 dark:bg-slate-500'
                  }`}
                />
                Free tier only
              </button>

              <input
                aria-label="Remote Pricing JSON URL"
                aria-describedby={!hasSyncURL ? 'pricing-sync-help' : undefined}
                value={pricingSyncURL}
                onChange={(e) => onChangePricingSyncURL(e.target.value)}
                placeholder="https://.../pricing.json"
                className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 placeholder:text-slate-500 dark:placeholder:text-slate-400 w-48 sm:w-52"
              />
              <button
                type="button"
                onClick={onSyncRemotePricing}
                disabled={syncingPricing || !hasSyncURL}
                aria-describedby={!hasSyncURL ? 'pricing-sync-help' : undefined}
                title={
                  !hasSyncURL
                    ? 'Provide a remote pricing JSON URL or configure server.price_sync_url'
                    : undefined
                }
                className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 ${syncingPricing ? 'animate-spin' : ''}`}
                  aria-hidden="true"
                />
                {syncingPricing ? 'Syncing…' : 'Sync Remote Pricing'}
              </button>
            </div>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Official Model</th>
                <th className="py-2.5 px-4 text-right font-semibold">Std Input (/1M)</th>
                <th className="py-2.5 px-4 text-right font-semibold">Std Output (/1M)</th>
                <th className="py-2.5 px-4 text-right font-semibold">Cache Read</th>
                <th className="py-2.5 px-4 text-right font-semibold">Flex / Priority</th>
                <th className="py-2.5 px-4 text-right font-semibold">Fixed Deposit</th>
                <th className="py-2.5 px-4 text-right font-semibold">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono tabular-nums">
              {filteredPricing.length === 0 ? (
                <tr>
                  <td colSpan={7} className="py-8 px-4 text-center font-sans text-slate-600 dark:text-slate-400">
                    {pricing.length === 0 ? (
                      'No pricing specs loaded.'
                    ) : (
                      <div className="flex flex-col items-center gap-2">
                        <span>No official models match the current search or Free Tier filter.</span>
                        <button
                          type="button"
                          onClick={() => {
                            setCatalogSearch('')
                            setFreeTierOnly(false)
                          }}
                          className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                        >
                          Clear filters
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
              ) : (
                filteredPricing.map((p) => {
                  const isOnboarded = enabledModelIDs.has(p.model_id.toLowerCase())
                  const isOnboarding = onboardingModelID === p.model_id
                  const cacheReadPrice = p.input_per_1m * p.cache_read_mult

                  return (
                    <tr key={p.model_id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                      <td className="py-2.5 px-4 text-slate-900 dark:text-slate-100">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-medium">{p.model_id}</span>
                          {p.has_free_tier && <StatusPill label="Free Tier" tone="healthy" />}
                        </div>
                      </td>
                      <td className="py-2.5 px-4 text-right text-slate-900 dark:text-slate-100">
                        {formatPrice(p.input_per_1m)}
                      </td>
                      <td className="py-2.5 px-4 text-right text-slate-900 dark:text-slate-100">
                        {formatPrice(p.output_per_1m)}
                      </td>
                      <td className="py-2.5 px-4 text-right whitespace-nowrap">
                        <div className="inline-flex items-center justify-end gap-1.5">
                          <span className="text-slate-900 dark:text-slate-100">
                            {formatPrice(cacheReadPrice)}
                          </span>
                          <span className="rounded border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-700 dark:text-slate-300">
                            {p.cache_read_mult}x
                          </span>
                        </div>
                      </td>
                      <td className="py-2.5 px-4 text-right text-slate-600 dark:text-slate-400">
                        {p.flex_mult}x / {p.priority_mult}x
                      </td>
                      <td className="py-2.5 px-4 text-right font-semibold text-blue-700 dark:text-blue-400">
                        {formatPrice(p.deposit_usd)}
                      </td>
                      <td className="py-2.5 px-4 text-right whitespace-nowrap font-sans">
                        {isOnboarded ? (
                          <StatusPill label="Onboarded" tone="healthy" />
                        ) : (
                          <button
                            type="button"
                            disabled={isOnboarding}
                            onClick={() => void handleOnboardCatalogModel(p.model_id)}
                            className="inline-flex items-center gap-1 rounded-md bg-slate-900 dark:bg-blue-600 px-2.5 py-1 text-xs font-semibold text-white hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50"
                          >
                            <Plus className="h-3 w-3" aria-hidden="true" />
                            {isOnboarding ? 'Onboarding…' : 'Onboard'}
                          </button>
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
    </div>
  )
}
