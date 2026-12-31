import { useState } from 'react'
import { Check, Copy, KeyRound, Plus, Terminal, Trash2 } from 'lucide-react'
import type { ClientToken, ConfirmRequest, GemMuxConfig } from '../types'
import { isRedactedSecret } from '../lib/format'
import { StatusPill } from '../components/MetricCard'

interface TokensViewProps {
  cfg: GemMuxConfig
  origin: string
  newlyCreatedToken: ClientToken | null
  onDismissNewToken: () => void
  onCreateToken: (payload: {
    name: string
    daily_usd: number
    monthly_usd: number
    pinned_upstream: string
  }) => Promise<void>
  onDeleteToken: (id: string) => Promise<void>
  onRequestConfirm: (req: ConfirmRequest) => void
  copiedKey: string
  onCopy: (val: string, label?: string) => void
}

export function TokensView({
  cfg,
  origin,
  newlyCreatedToken,
  onDismissNewToken,
  onCreateToken,
  onDeleteToken,
  onRequestConfirm,
  copiedKey,
  onCopy,
}: TokensViewProps) {
  const [name, setName] = useState('')
  const [dailyUSD, setDailyUSD] = useState('10')
  const [monthlyUSD, setMonthlyUSD] = useState('')
  const [pinnedUpstream, setPinnedUpstream] = useState('')
  const [creating, setCreating] = useState(false)

  const upstreamOptions = [
    ...(cfg.upstreams.aistudio || []).map((c) => ({ id: c.id, label: `${c.id} (AI Studio)` })),
    ...(cfg.upstreams.vertex || []).map((c) => ({ id: c.id, label: `${c.id} (Cloud Gemini)` })),
  ]

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setCreating(true)
    try {
      await onCreateToken({
        name: name.trim() || 'API Token',
        daily_usd: Number.parseFloat(dailyUSD) || 0,
        monthly_usd: Number.parseFloat(monthlyUSD) || 0,
        pinned_upstream: pinnedUpstream,
      })
      setName('')
      setMonthlyUSD('')
      setPinnedUpstream('')
    } finally {
      setCreating(false)
    }
  }

  const geminiSnippet = `gemini-api generate "Hello" --server-url ${origin} --api-key gm-sk-local-dev`
  const claudeSnippet = `ANTHROPIC_BASE_URL=${origin} ANTHROPIC_API_KEY=gm-sk-local-dev claude`
  const openaiSnippet = `OPENAI_BASE_URL=${origin}/v1 OPENAI_API_KEY=gm-sk-local-dev`

  return (
    <div className="space-y-6">
      {/* Issue Token Card */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-5 space-y-4">
        <div>
          <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
            <KeyRound className="h-4 w-4 text-blue-700 dark:text-blue-400" />
            Issue Downstream Client Token
          </h2>
          <p className="text-xs text-slate-600 dark:text-slate-400 mt-0.5">
            Plaintext keys are displayed once upon issuance and masked thereafter. Optional channel
            pinning isolates workloads onto a dedicated upstream pool.
          </p>
        </div>

        <form onSubmit={(e) => void handleSubmit(e)} className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-3 items-end">
          <div className="space-y-1">
            <label
              htmlFor="tok-name"
              className="block font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400"
            >
              Token Name
            </label>
            <input
              id="tok-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Claude Code Workstation"
              className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2 font-mono text-xs text-slate-900 dark:text-slate-100"
            />
          </div>
          <div className="space-y-1">
            <label
              htmlFor="tok-daily"
              className="block font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400"
            >
              Daily Cap (USD)
            </label>
            <input
              id="tok-daily"
              value={dailyUSD}
              onChange={(e) => setDailyUSD(e.target.value)}
              type="number"
              min="0"
              step="0.5"
              className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2 font-mono text-xs text-slate-900 dark:text-slate-100"
            />
          </div>
          <div className="space-y-1">
            <label
              htmlFor="tok-monthly"
              className="block font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400"
            >
              Monthly Cap (USD)
            </label>
            <input
              id="tok-monthly"
              value={monthlyUSD}
              onChange={(e) => setMonthlyUSD(e.target.value)}
              type="number"
              min="0"
              step="1"
              placeholder="Unlimited"
              className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2 font-mono text-xs text-slate-900 dark:text-slate-100"
            />
          </div>
          <div className="space-y-1">
            <label
              htmlFor="tok-pin"
              className="block font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400"
            >
              Pinned Upstream
            </label>
            <select
              id="tok-pin"
              value={pinnedUpstream}
              onChange={(e) => setPinnedUpstream(e.target.value)}
              className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2 font-mono text-xs text-slate-900 dark:text-slate-100"
            >
              <option value="">Auto (Scheduler)</option>
              {upstreamOptions.map((u) => (
                <option key={u.id} value={u.id}>
                  {u.label}
                </option>
              ))}
            </select>
          </div>
          <button
            type="submit"
            disabled={creating}
            className="inline-flex items-center justify-center gap-1.5 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-4 py-2 text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50"
          >
            <Plus className="h-3.5 w-3.5" /> {creating ? 'Issuing…' : 'Issue Token'}
          </button>
        </form>
      </section>

      {/* One-time reveal banner */}
      {newlyCreatedToken && (
        <section
          role="region"
          aria-label="Newly issued client token"
          className="rounded-lg border border-teal-300 dark:border-teal-500/40 border-l-4 border-l-teal-600 dark:border-l-teal-400 bg-teal-50/70 dark:bg-teal-500/10 p-4 space-y-2.5"
        >
          <div className="flex items-center justify-between gap-2">
            <div className="font-semibold text-sm text-teal-950 dark:text-teal-200">
              New Client Token Issued ({newlyCreatedToken.name || newlyCreatedToken.id}) — Copy Now
            </div>
            <button
              type="button"
              onClick={onDismissNewToken}
              className="rounded-md border border-teal-300 dark:border-teal-500/40 px-2.5 py-1 text-xs font-mono text-teal-900 dark:text-teal-200 hover:bg-teal-100 dark:hover:bg-teal-500/20 cursor-pointer"
            >
              I Have Copied It
            </button>
          </div>
          <p className="text-xs text-slate-700 dark:text-slate-300">
            This plaintext key is shown once. Subsequent refreshes display a masked placeholder only.
          </p>
          <div className="flex flex-wrap items-center gap-2">
            <code className="rounded-md font-mono bg-white dark:bg-[#090d16] border border-slate-300 dark:border-slate-700 px-3 py-1.5 text-xs text-slate-900 dark:text-slate-100 select-all">
              {newlyCreatedToken.key}
            </code>
            <button
              type="button"
              onClick={() => onCopy(newlyCreatedToken.key, 'Client API key')}
              className="inline-flex items-center gap-1.5 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3 py-1.5 font-mono text-xs hover:bg-blue-700 dark:hover:bg-blue-500 cursor-pointer"
            >
              {copiedKey === newlyCreatedToken.key ? (
                <>
                  <Check className="h-3.5 w-3.5" /> Copied
                </>
              ) : (
                <>
                  <Copy className="h-3.5 w-3.5" /> Copy Key
                </>
              )}
            </button>
          </div>
        </section>
      )}

      {/* Tokens Table */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Name / ID</th>
                <th className="py-2.5 px-4 font-semibold">API Key</th>
                <th className="py-2.5 px-4 font-semibold">Upstream Pin</th>
                <th className="py-2.5 px-4 font-semibold">Budget Caps</th>
                <th className="py-2.5 px-4 text-right font-semibold">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono">
              {cfg.tokens.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-4 px-4 text-slate-500 dark:text-slate-400">
                    No client tokens configured yet.
                  </td>
                </tr>
              ) : (
                cfg.tokens.map((t) => {
                  const redacted = isRedactedSecret(t.key)
                  return (
                    <tr key={t.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                      <td className="py-2.5 px-4">
                        <div className="font-semibold text-slate-900 dark:text-slate-100">
                          {t.name || t.id}
                        </div>
                        <div className="text-[11px] text-slate-500 dark:text-slate-400">{t.id}</div>
                      </td>
                      <td className="py-2.5 px-4">
                        {redacted ? (
                          <StatusPill label="•••••••• (masked)" tone="neutral" />
                        ) : (
                          <span className="inline-flex items-center gap-2">
                            <span>{t.key}</span>
                            <button
                              type="button"
                              onClick={() => onCopy(t.key, 'API key')}
                              aria-label={`Copy key for ${t.name || t.id}`}
                              className="text-blue-700 dark:text-blue-400 hover:underline cursor-pointer"
                            >
                              {copiedKey === t.key ? (
                                <Check className="h-3.5 w-3.5" />
                              ) : (
                                <Copy className="h-3.5 w-3.5" />
                              )}
                            </button>
                          </span>
                        )}
                      </td>
                      <td className="py-2.5 px-4">
                        {t.pinned_upstream ? (
                          <StatusPill label={t.pinned_upstream} tone="brand" />
                        ) : (
                          <span className="text-slate-500 dark:text-slate-400">Auto</span>
                        )}
                      </td>
                      <td className="py-2.5 px-4 text-slate-700 dark:text-slate-300 tabular-nums">
                        {t.budget?.daily_usd ? `$${t.budget.daily_usd.toFixed(2)}/d` : '∞/d'}
                        {t.budget?.monthly_usd ? ` · $${t.budget.monthly_usd.toFixed(2)}/mo` : ''}
                      </td>
                      <td className="py-2.5 px-4 text-right">
                        <button
                          type="button"
                          onClick={() =>
                            onRequestConfirm({
                              title: `Revoke client token "${t.name || t.id}"?`,
                              description:
                                'Any clients using this token will immediately receive 401 Unauthorized. This action cannot be undone.',
                              confirmLabel: 'Revoke Token',
                              destructive: true,
                              onConfirm: () => onDeleteToken(t.id),
                            })
                          }
                          className="inline-flex items-center gap-1 rounded-md border border-red-200 dark:border-red-500/30 px-2.5 py-1 text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 transition-colors cursor-pointer"
                        >
                          <Trash2 className="h-3.5 w-3.5" /> Revoke
                        </button>
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* Quick Connect Snippets */}
      <section className="grid grid-cols-1 lg:grid-cols-3 gap-4">
        {[
          {
            title: 'Official gemini-api CLI',
            accent: 'border-l-blue-600 dark:border-l-blue-400',
            code: geminiSnippet,
          },
          {
            title: 'Claude Code (Anthropic Messages)',
            accent: 'border-l-teal-600 dark:border-l-teal-400',
            code: claudeSnippet,
          },
          {
            title: 'OpenAI SDK / Responses',
            accent: 'border-l-cyan-600 dark:border-l-cyan-400',
            code: openaiSnippet,
          },
        ].map((item) => (
          <div
            key={item.title}
            className={`rounded-lg border border-slate-200 dark:border-slate-800 border-l-4 ${item.accent} bg-white dark:bg-[#111827] p-4 flex flex-col justify-between gap-3`}
          >
            <div className="flex items-center justify-between gap-2">
              <div className="font-semibold text-xs text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
                <Terminal className="h-3.5 w-3.5 text-slate-500" />
                {item.title}
              </div>
              <button
                type="button"
                onClick={() => onCopy(item.code, item.title)}
                className="inline-flex items-center gap-1 rounded border border-slate-200 dark:border-slate-700 px-2 py-0.5 font-mono text-[11px] text-slate-700 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
              >
                {copiedKey === item.code ? (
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
            <pre className="rounded-md bg-[#f8fafc] dark:bg-[#090d16] border border-slate-200 dark:border-slate-800 p-2.5 font-mono text-[11px] text-slate-800 dark:text-slate-200 whitespace-pre-wrap break-all">
              {item.code}
            </pre>
          </div>
        ))}
      </section>
    </div>
  )
}
