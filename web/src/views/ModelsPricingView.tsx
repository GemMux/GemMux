import { useState } from 'react'
import { Layers, Plus, RefreshCw } from 'lucide-react'
import type { ModelConfig, PricingSpec, PricingSyncStatus } from '../types'
import { StatusPill } from '../components/MetricCard'

interface ModelsPricingViewProps {
  models: ModelConfig[]
  pricing: PricingSpec[]
  pricingSyncStatus: PricingSyncStatus | null
  pricingSyncURL: string
  onChangePricingSyncURL: (url: string) => void
  syncingPricing: boolean
  onSyncRemotePricing: () => void
  onAddModel: (id: string, upstream: string) => Promise<void>
  onToggleModel: (m: ModelConfig) => Promise<void>
}

export function ModelsPricingView({
  models,
  pricing,
  pricingSyncStatus,
  pricingSyncURL,
  onChangePricingSyncURL,
  syncingPricing,
  onSyncRemotePricing,
  onAddModel,
  onToggleModel,
}: ModelsPricingViewProps) {
  const [newModelID, setNewModelID] = useState('')
  const [newModelUpstream, setNewModelUpstream] = useState('')

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newModelID.trim()) return
    await onAddModel(newModelID, newModelUpstream)
    setNewModelID('')
    setNewModelUpstream('')
  }

  return (
    <div className="space-y-6">
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="p-4 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-end justify-between gap-4">
          <div>
            <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
              <Layers className="h-4 w-4 text-blue-700 dark:text-blue-400" />
              Explicit Model Onboarding Allowlist
            </h2>
            <p className="text-xs text-slate-600 dark:text-slate-400 mt-1">
              Unlisted or disabled models are strictly blocked. Aliases automatically backfill the
              client-facing <code className="font-mono">model</code> field.
            </p>
          </div>
          <form onSubmit={(e) => void handleAdd(e)} className="flex flex-wrap items-center gap-2">
            <input
              aria-label="Exposed Model ID or Alias"
              value={newModelID}
              onChange={(e) => setNewModelID(e.target.value)}
              placeholder="Exposed ID / Alias"
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 w-44"
            />
            <input
              aria-label="Upstream Gemini Model"
              value={newModelUpstream}
              onChange={(e) => setNewModelUpstream(e.target.value)}
              placeholder="Upstream Gemini Model"
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 w-48"
            />
            <button
              type="submit"
              className="inline-flex items-center gap-1 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3 py-1.5 text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer"
            >
              <Plus className="h-3.5 w-3.5" /> Add
            </button>
          </form>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Exposed Model ID</th>
                <th className="py-2.5 px-4 font-semibold">Upstream Target</th>
                <th className="py-2.5 px-4 font-semibold">Status</th>
                <th className="py-2.5 px-4 text-right font-semibold">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono">
              {models.length === 0 ? (
                <tr>
                  <td colSpan={4} className="py-4 px-4 text-slate-500 dark:text-slate-400">
                    No models onboarded yet.
                  </td>
                </tr>
              ) : (
                models.map((m) => (
                  <tr key={m.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="py-2.5 px-4 font-semibold text-slate-900 dark:text-slate-100">
                      {m.id}
                    </td>
                    <td className="py-2.5 px-4 text-blue-700 dark:text-blue-400">
                      {m.upstream_model}
                    </td>
                    <td className="py-2.5 px-4">
                      <StatusPill
                        label={m.enabled ? 'ENABLED' : 'DISABLED'}
                        tone={m.enabled ? 'healthy' : 'neutral'}
                      />
                    </td>
                    <td className="py-2.5 px-4 text-right">
                      <button
                        type="button"
                        onClick={() => void onToggleModel(m)}
                        className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1 text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                      >
                        {m.enabled ? 'Disable' : 'Enable'}
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="p-4 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-end justify-between gap-4">
          <div>
            <h2 className="text-sm font-bold text-slate-900 dark:text-slate-50">
              Built-in Official Multi-Tier Pricing & Fixed Deposits
            </h2>
            {pricingSyncStatus?.last_synced_at && (
              <p className="text-xs font-mono text-teal-700 dark:text-teal-400 mt-1">
                Last remote sync: {pricingSyncStatus.last_synced_at} ({pricingSyncStatus.last_sync_count}{' '}
                specs)
              </p>
            )}
            {pricingSyncStatus?.last_sync_error && (
              <p className="text-xs font-mono text-red-700 dark:text-red-400 mt-1">
                Last sync warning: {pricingSyncStatus.last_sync_error}
              </p>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              aria-label="Remote Pricing JSON URL"
              value={pricingSyncURL}
              onChange={(e) => onChangePricingSyncURL(e.target.value)}
              placeholder="https://.../pricing.json"
              className="rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 w-64"
            />
            <button
              type="button"
              onClick={onSyncRemotePricing}
              disabled={syncingPricing}
              className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${syncingPricing ? 'animate-spin' : ''}`} />
              {syncingPricing ? 'Syncing…' : 'Sync Remote Pricing'}
            </button>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Official Model</th>
                <th className="py-2.5 px-4 text-right font-semibold">Std Input (/1M)</th>
                <th className="py-2.5 px-4 text-right font-semibold">Std Output (/1M)</th>
                <th className="py-2.5 px-4 text-right font-semibold">Flex / Priority</th>
                <th className="py-2.5 px-4 text-right font-semibold">Fixed Deposit</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono tabular-nums">
              {pricing.map((p) => (
                <tr key={p.model_id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                  <td className="py-2.5 px-4 text-slate-900 dark:text-slate-100">{p.model_id}</td>
                  <td className="py-2.5 px-4 text-right">${p.input_per_1m.toFixed(2)}</td>
                  <td className="py-2.5 px-4 text-right">${p.output_per_1m.toFixed(2)}</td>
                  <td className="py-2.5 px-4 text-right text-slate-600 dark:text-slate-400">
                    {p.flex_mult}x / {p.priority_mult}x
                  </td>
                  <td className="py-2.5 px-4 text-right font-semibold text-blue-700 dark:text-blue-400">
                    ${p.deposit_usd.toFixed(2)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  )
}
