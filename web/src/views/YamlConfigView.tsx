import { useMemo } from 'react'
import { RotateCcw, Save, ShieldAlert } from 'lucide-react'
import type { ConfirmRequest } from '../types'
import { computeLineDiffStats } from '../lib/format'
import { StatusPill } from '../components/MetricCard'

interface YamlConfigViewProps {
  yamlText: string
  savedYamlText: string
  yamlLoading: boolean
  yamlSaving: boolean
  yamlError: string
  onChangeYaml: (val: string) => void
  onSaveYaml: () => void
  onRevertYaml: () => void
  onRequestConfirm: (req: ConfirmRequest) => void
}

export function YamlConfigView({
  yamlText,
  savedYamlText,
  yamlLoading,
  yamlSaving,
  yamlError,
  onChangeYaml,
  onSaveYaml,
  onRevertYaml,
  onRequestConfirm,
}: YamlConfigViewProps) {
  const isDirty = !yamlLoading && yamlText !== savedYamlText
  const diff = useMemo(
    () => computeLineDiffStats(savedYamlText, yamlText),
    [savedYamlText, yamlText],
  )
  const lineCount = yamlText ? yamlText.split('\n').length : 0

  return (
    <div className="space-y-4">
      <div className="rounded-lg border border-amber-300 dark:border-amber-500/40 border-l-4 border-l-amber-600 dark:border-l-amber-400 bg-amber-50/70 dark:bg-amber-500/10 p-4 flex items-start gap-3">
        <ShieldAlert
          className="h-4 w-4 text-amber-800 dark:text-amber-400 shrink-0 mt-0.5"
          aria-hidden="true"
        />
        <div className="text-xs text-amber-950 dark:text-amber-200 space-y-1">
          <div className="font-semibold">Raw Configuration Warning</div>
          <p className="leading-relaxed">
            This view loads raw <code className="font-mono">config.yaml</code> from disk, which may
            contain inline credentials or <code className="font-mono">${'{ENV_VAR}'}</code> /{' '}
            <code className="font-mono">file://</code> secret references. Saving validates the full
            YAML schema before atomically replacing <code className="font-mono">config.yaml</code>.
          </p>
        </div>
      </div>

      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2.5">
            <span className="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
              config.yaml
            </span>
            <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400 tabular-nums">
              {lineCount} lines
            </span>
            {isDirty ? (
              <>
                <StatusPill label="UNSAVED CHANGES" tone="warning" />
                <span className="font-mono text-[11px] tabular-nums">
                  <span className="text-teal-700 dark:text-teal-400">+{diff.added}</span>
                  {' / '}
                  <span className="text-red-700 dark:text-red-400">-{diff.removed}</span> lines
                </span>
              </>
            ) : (
              <StatusPill label="SYNCED" tone="healthy" />
            )}
          </div>

          <div className="flex items-center gap-2">
            {isDirty && (
              <button
                type="button"
                disabled={yamlSaving}
                onClick={() =>
                  onRequestConfirm({
                    title: 'Discard unsaved config.yaml edits?',
                    description: `This reverts +${diff.added} / -${diff.removed} modified line(s) back to the last loaded disk snapshot.`,
                    confirmLabel: 'Discard Changes',
                    destructive: true,
                    onConfirm: onRevertYaml,
                  })
                }
                className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer disabled:opacity-50"
              >
                <RotateCcw className="h-3.5 w-3.5" /> Revert
              </button>
            )}
            <button
              type="button"
              onClick={onSaveYaml}
              disabled={yamlLoading || yamlSaving || !isDirty}
              className="inline-flex items-center gap-1.5 rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3.5 py-1.5 font-mono text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
            >
              <Save className="h-3.5 w-3.5" />
              {yamlSaving
                ? 'Validating & Saving…'
                : yamlLoading
                  ? 'Loading…'
                  : 'Validate & Save config.yaml'}
            </button>
          </div>
        </div>

        {yamlError && (
          <div
            role="alert"
            className="px-4 py-2.5 border-b border-red-200 dark:border-red-500/30 bg-red-50 dark:bg-red-500/10 font-mono text-xs text-red-700 dark:text-red-300"
          >
            {yamlError}
          </div>
        )}

        <textarea
          aria-label="Raw config.yaml editor"
          value={yamlText}
          onChange={(e) => onChangeYaml(e.target.value)}
          spellCheck={false}
          disabled={yamlLoading}
          placeholder={yamlLoading ? 'Loading config.yaml…' : ''}
          className="w-full h-[540px] bg-white dark:bg-[#090d16] text-slate-900 dark:text-slate-100 p-4 font-mono text-xs leading-relaxed focus:outline-none disabled:opacity-60 resize-y"
        />
      </section>
    </div>
  )
}
