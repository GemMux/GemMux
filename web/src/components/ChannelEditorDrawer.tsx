import { useEffect, useMemo, useRef, useState, type ChangeEvent, type ClipboardEvent, type DragEvent, type KeyboardEvent } from 'react'
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Eye,
  EyeOff,
  FileJson,
  Info,
  Trash2,
  Upload,
  X,
} from 'lucide-react'
import type {
  AIStudioEditorState,
  ProbeBannerState,
  UpstreamDraft,
  VertexCredentialTab,
  VertexEditorState,
} from '../types'
import { useOverlayFocus } from '../lib/useOverlayFocus'
import {
  maskServiceAccountJSON,
  validateServiceAccountJSON,
} from '../lib/serviceAccountValidation'

interface ChannelEditorDrawerProps {
  draft: UpstreamDraft | null
  probe: ProbeBannerState | null
  formError: string
  isDirty: boolean
  saving: boolean
  onChangeAIStudio: (
    next: AIStudioEditorState | ((prev: AIStudioEditorState) => AIStudioEditorState),
  ) => void
  onChangeVertex: (
    next: VertexEditorState | ((prev: VertexEditorState) => VertexEditorState),
  ) => void
  onTestDraft: () => void
  onSave: () => void
  onRequestClose: () => void
}

const VERTEX_CRED_TABS: ReadonlyArray<{ id: VertexCredentialTab; label: string }> = [
  { id: 'paste-json', label: 'Paste JSON' },
  { id: 'upload-file', label: 'Upload File' },
  { id: 'adc', label: 'ADC' },
  { id: 'express-key', label: 'Express Key' },
]

function inferInitialCredTab(vtx: VertexEditorState): VertexCredentialTab {
  if (vtx.auth_type === 'adc') return 'adc'
  if (vtx.auth_type === 'express') return 'express-key'
  if (vtx.credentials_file.trim() && !vtx.credentials_json.trim() && !vtx.hasRedactedJSON) {
    return 'upload-file'
  }
  return 'paste-json'
}

export function ChannelEditorDrawer({
  draft,
  probe,
  formError,
  isDirty,
  saving,
  onChangeAIStudio,
  onChangeVertex,
  onTestDraft,
  onSave,
  onRequestClose,
}: ChannelEditorDrawerProps) {
  const drawerRef = useRef<HTMLElement>(null)
  const closeButtonRef = useRef<HTMLButtonElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const tabButtonRefs = useRef<Array<HTMLButtonElement | null>>([])

  const [credTab, setCredTab] = useState<VertexCredentialTab>('paste-json')
  const [showJSON, setShowJSON] = useState(false)
  const [showExpressKey, setShowExpressKey] = useState(false)
  const [uploadedFileName, setUploadedFileName] = useState('')
  const [uploadReadError, setUploadReadError] = useState('')
  const [dragActive, setDragActive] = useState(false)

  const focusTriggerKey = draft
    ? `${draft.kind}:${draft.state.mode}:${draft.state.originalID ?? 'new'}`
    : null

  // Reset local drawer presentation state when opening a different channel draft
  useEffect(() => {
    if (!draft) {
      setShowJSON(false)
      setShowExpressKey(false)
      setUploadedFileName('')
      setUploadReadError('')
      setDragActive(false)
      return
    }
    setShowJSON(false)
    setShowExpressKey(false)
    setUploadedFileName('')
    setUploadReadError('')
    setDragActive(false)
    if (draft.kind === 'vertex') {
      setCredTab(inferInitialCredTab(draft.state))
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focusTriggerKey])

  useOverlayFocus({
    open: Boolean(draft),
    containerRef: drawerRef,
    trapFocus: true,
    initialFocusRef: closeButtonRef,
    dismissible: !saving,
    onEscape: onRequestClose,
    focusTriggerKey,
  })

  const vtxValidation = useMemo(() => {
    if (!draft || draft.kind !== 'vertex') return null
    if (draft.state.auth_type !== 'service_account') return null
    return validateServiceAccountJSON(draft.state.credentials_json)
  }, [draft])

  const hasInvalidServiceAccountJSON = Boolean(
    vtxValidation && vtxValidation.status === 'invalid',
  )

  if (!draft) return null

  const title =
    draft.kind === 'aistudio'
      ? draft.state.mode === 'create'
        ? 'New Google AI Studio Channel'
        : 'Edit Google AI Studio Channel'
      : draft.state.mode === 'create'
        ? 'New Google Cloud Gemini Platform (Vertex AI) Channel'
        : 'Edit Google Cloud Gemini Platform (Vertex AI) Channel'

  const inputCls =
    'w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 font-mono text-xs text-slate-900 dark:text-slate-100 placeholder-slate-400 dark:placeholder-slate-500 focus:border-blue-600 dark:focus:border-blue-400 disabled:bg-slate-100 dark:disabled:bg-slate-900 disabled:text-slate-500 dark:disabled:text-slate-400'
  const textInputCls =
    'w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-2.5 py-1.5 text-xs text-slate-900 dark:text-slate-100 placeholder-slate-400 dark:placeholder-slate-500 focus:border-blue-600 dark:focus:border-blue-400'
  const labelCls =
    'block font-mono text-[11px] font-medium text-slate-700 dark:text-slate-300 mb-1'
  const sectionHeadingCls = 'text-xs font-semibold text-slate-900 dark:text-slate-100'

  const handleSelectCredTab = (nextTab: VertexCredentialTab) => {
    setCredTab(nextTab)
    setUploadReadError('')
    if (draft.kind !== 'vertex') return
    const nextAuth: VertexEditorState['auth_type'] =
      nextTab === 'adc'
        ? 'adc'
        : nextTab === 'express-key'
          ? 'express'
          : 'service_account'
    if (draft.state.auth_type !== nextAuth) {
      onChangeVertex((prev) => ({ ...prev, auth_type: nextAuth }))
    }
  }

  const handleCredTabKeyDown = (e: KeyboardEvent<HTMLButtonElement>, idx: number) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight' && e.key !== 'Home' && e.key !== 'End') {
      return
    }
    e.preventDefault()
    let nextIdx = idx
    if (e.key === 'ArrowRight') nextIdx = (idx + 1) % VERTEX_CRED_TABS.length
    else if (e.key === 'ArrowLeft')
      nextIdx = (idx - 1 + VERTEX_CRED_TABS.length) % VERTEX_CRED_TABS.length
    else if (e.key === 'Home') nextIdx = 0
    else if (e.key === 'End') nextIdx = VERTEX_CRED_TABS.length - 1

    const target = VERTEX_CRED_TABS[nextIdx]
    handleSelectCredTab(target.id)
    tabButtonRefs.current[nextIdx]?.focus()
  }

  const applyUploadedJSONFile = async (file: File) => {
    if (draft.kind !== 'vertex') return
    setUploadReadError('')
    if (file.size > 1024 * 1024) {
      setUploadReadError('File is too large (> 1 MB). Select a Google Cloud Service Account JSON key file.')
      return
    }
    try {
      const content = await file.text()
      setUploadedFileName(file.name)
      const check = validateServiceAccountJSON(content)
      setShowJSON(check.status === 'invalid')
      onChangeVertex((prev) => ({
        ...prev,
        auth_type: 'service_account',
        credentials_json: content,
        credentials_file: '',
        project_id:
          !prev.project_id.trim() && check.status === 'valid' && check.projectId
            ? check.projectId
            : prev.project_id,
      }))
    } catch {
      setUploadReadError('Unable to read the selected file.')
    }
  }

  const handleFileInputChange = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (file) {
      void applyUploadedJSONFile(file)
    }
  }

  const handleDropFile = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault()
    setDragActive(false)
    const file = e.dataTransfer.files?.[0]
    if (file) {
      void applyUploadedJSONFile(file)
    }
  }

  const renderBudgetGrid = (
    prefix: string,
    values: {
      daily_usd: string
      monthly_usd: string
      max_concurrency: string
      max_bg_concurrency: string
    },
    onFieldChange: (
      field: 'daily_usd' | 'monthly_usd' | 'max_concurrency' | 'max_bg_concurrency',
      value: string,
    ) => void,
  ) => (
    <section className="pt-4 border-t border-slate-200/80 dark:border-slate-800 space-y-2.5">
      <h3 className={sectionHeadingCls}>Budget Caps &amp; Concurrency</h3>
      <div className="grid grid-cols-2 gap-3">
        <div>
          <label htmlFor={`${prefix}-daily`} className={labelCls}>
            Daily USD Cap
          </label>
          <div className="relative">
            <span
              aria-hidden="true"
              className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 font-mono text-xs text-slate-500 dark:text-slate-400"
            >
              $
            </span>
            <input
              id={`${prefix}-daily`}
              type="number"
              min="0"
              step="0.5"
              value={values.daily_usd}
              onChange={(e) => onFieldChange('daily_usd', e.target.value)}
              placeholder="20.00"
              className={`${inputCls} pl-6`}
            />
          </div>
        </div>
        <div>
          <label htmlFor={`${prefix}-monthly`} className={labelCls}>
            Monthly USD Cap
          </label>
          <div className="relative">
            <span
              aria-hidden="true"
              className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 font-mono text-xs text-slate-500 dark:text-slate-400"
            >
              $
            </span>
            <input
              id={`${prefix}-monthly`}
              type="number"
              min="0"
              step="1"
              value={values.monthly_usd}
              onChange={(e) => onFieldChange('monthly_usd', e.target.value)}
              placeholder="200.00"
              className={`${inputCls} pl-6`}
            />
          </div>
        </div>
        <div>
          <label htmlFor={`${prefix}-conc`} className={labelCls}>
            Max Concurrency
          </label>
          <input
            id={`${prefix}-conc`}
            type="number"
            min="0"
            value={values.max_concurrency}
            onChange={(e) => onFieldChange('max_concurrency', e.target.value)}
            placeholder="20"
            className={inputCls}
          />
        </div>
        <div>
          <label htmlFor={`${prefix}-bgconc`} className={labelCls}>
            Max BG Conc.
          </label>
          <input
            id={`${prefix}-bgconc`}
            type="number"
            min="0"
            value={values.max_bg_concurrency}
            onChange={(e) => onFieldChange('max_bg_concurrency', e.target.value)}
            placeholder="3"
            className={inputCls}
          />
        </div>
      </div>
    </section>
  )

  const renderValidationBanner = (vtx: VertexEditorState) => {
    if (uploadReadError) {
      return (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-md border border-red-300 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-2.5 py-2 font-mono text-[11px] text-red-800 dark:text-red-300"
        >
          <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
          <span>{uploadReadError}</span>
        </div>
      )
    }

    if (vtxValidation?.status === 'valid') {
      return (
        <div
          role="status"
          className="flex items-center gap-1.5 rounded-md border border-emerald-200 dark:border-emerald-500/30 bg-emerald-50/90 dark:bg-emerald-500/10 px-2.5 py-1.5 font-mono text-[11px] text-emerald-800 dark:text-emerald-300"
        >
          <Check className="h-3.5 w-3.5 shrink-0 text-emerald-700 dark:text-emerald-400" aria-hidden="true" />
          <span className="truncate" title={`Valid service_account JSON (${vtxValidation.clientEmail})`}>
            Valid service_account JSON ({vtxValidation.clientEmail})
          </span>
        </div>
      )
    }

    if (vtxValidation?.status === 'invalid') {
      return (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-md border border-red-300 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-2.5 py-2 font-mono text-[11px] text-red-800 dark:text-red-300"
        >
          <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
          <span>{vtxValidation.error}</span>
        </div>
      )
    }

    if (vtx.hasRedactedJSON && !vtx.credentials_json.trim()) {
      return (
        <div className="flex items-start gap-2 rounded-md border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-900/70 px-2.5 py-1.5 font-mono text-[11px] text-slate-700 dark:text-slate-300">
          <Info className="h-3.5 w-3.5 shrink-0 mt-0.5 text-slate-500 dark:text-slate-400" aria-hidden="true" />
          <span>
            Stored Service Account JSON is redacted (<code>__REDACTED__</code>). Leave blank to
            keep it, or paste/upload new JSON to replace it.
          </span>
        </div>
      )
    }

    return null
  }

  // Determine sticky probe footer status
  const probeState: 'loading' | 'verified' | 'failed' | 'unverified' = probe?.loading
    ? 'loading'
    : probe?.result?.ok
      ? 'verified'
      : probe?.error || (probe?.result && !probe.result.ok)
        ? 'failed'
        : 'unverified'

  const probeStatusText =
    probeState === 'loading'
      ? draft.kind === 'aistudio'
        ? 'Probing Google AI Studio credentials…'
        : 'Verifying Google Cloud Gemini Platform (Vertex AI) credentials…'
      : probeState === 'verified'
        ? probe?.result?.message || 'Connection verified'
        : probeState === 'failed'
          ? probe?.result && !probe.result.ok
            ? `Probe failed (${probe.result.latency_ms} ms): ${probe.result.error}`
            : `Probe failed: ${probe?.error || 'error'}`
          : isDirty
            ? 'Draft edited — run Test Connection to verify'
            : 'Run Test Connection to verify credentials before saving.'

  const isMaskedJSONActive =
    draft.kind === 'vertex' &&
    !showJSON &&
    draft.state.credentials_json.trim() !== '' &&
    vtxValidation?.status === 'valid'

  const handleMaskedPaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    if (!isMaskedJSONActive || draft.kind !== 'vertex') return
    const pasted = e.clipboardData.getData('text')
    if (pasted) {
      e.preventDefault()
      setUploadedFileName('')
      setUploadReadError('')
      const check = validateServiceAccountJSON(pasted)
      if (check.status === 'invalid') setShowJSON(true)
      onChangeVertex((prev) => ({
        ...prev,
        auth_type: 'service_account',
        credentials_json: pasted,
        credentials_file: '',
        project_id:
          !prev.project_id.trim() && check.status === 'valid' && check.projectId
            ? check.projectId
            : prev.project_id,
      }))
    }
  }

  return (
    <div
      className="fixed inset-0 z-40 flex justify-end bg-slate-900/25 dark:bg-slate-950/60 backdrop-blur-[1px]"
      onClick={() => {
        if (!saving) onRequestClose()
      }}
      data-testid="channel-editor-backdrop"
    >
      <aside
        ref={drawerRef}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby="channel-editor-drawer-title"
        onClick={(e) => e.stopPropagation()}
        className="h-screen w-[520px] max-w-full bg-white dark:bg-[#111827] border-l border-slate-200 dark:border-slate-800 shadow-2xl flex flex-col outline-none"
        data-testid="channel-editor-drawer"
      >
        {/* Sticky Header */}
        <header className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] flex items-center justify-between gap-3 shrink-0">
          <div className="flex items-center gap-2.5 min-w-0">
            <h2
              id="channel-editor-drawer-title"
              title={title}
              className="text-sm font-semibold text-slate-900 dark:text-slate-50 truncate"
            >
              {title}
            </h2>
            {isDirty && (
              <span className="shrink-0 rounded-full border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/15 px-2 py-0.5 font-mono text-[10px] font-semibold tracking-wide text-amber-800 dark:text-amber-300">
                UNSAVED CHANGES
              </span>
            )}
          </div>
          <button
            ref={closeButtonRef}
            type="button"
            disabled={saving}
            onClick={onRequestClose}
            aria-label="Close channel editor"
            className="rounded-md p-1.5 text-slate-500 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100 transition-colors cursor-pointer disabled:opacity-50 shrink-0"
          >
            <X className="h-4 w-4" />
          </button>
        </header>

        {/* Scrollable Body */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-5">
          {draft.kind === 'aistudio' ? (
            <>
              {/* AI Studio Identity & Routing */}
              <section className="space-y-3">
                <div className="grid grid-cols-3 gap-3">
                  <div className="col-span-2">
                    <label htmlFor="ais-id" className={labelCls}>
                      Channel ID
                    </label>
                    <input
                      id="ais-id"
                      type="text"
                      value={draft.state.id}
                      disabled={draft.state.mode === 'edit'}
                      onChange={(e) =>
                        onChangeAIStudio((prev) => ({ ...prev, id: e.target.value }))
                      }
                      placeholder="aistudio-primary"
                      className={inputCls}
                    />
                  </div>
                  <div>
                    <label htmlFor="ais-priority" className={labelCls}>
                      Priority
                    </label>
                    <input
                      id="ais-priority"
                      type="number"
                      value={draft.state.priority}
                      onChange={(e) =>
                        onChangeAIStudio((prev) => ({ ...prev, priority: e.target.value }))
                      }
                      className={inputCls}
                    />
                  </div>
                </div>

                <div>
                  <label htmlFor="ais-name" className={labelCls}>
                    Display Name
                  </label>
                  <input
                    id="ais-name"
                    type="text"
                    value={draft.state.name}
                    onChange={(e) =>
                      onChangeAIStudio((prev) => ({ ...prev, name: e.target.value }))
                    }
                    placeholder="AI Studio Primary"
                    className={textInputCls}
                  />
                </div>

                <div>
                  <label htmlFor="ais-baseurl" className={labelCls}>
                    Base URL
                  </label>
                  <input
                    id="ais-baseurl"
                    type="text"
                    value={draft.state.base_url}
                    onChange={(e) =>
                      onChangeAIStudio((prev) => ({ ...prev, base_url: e.target.value }))
                    }
                    placeholder="https://generativelanguage.googleapis.com"
                    className={inputCls}
                  />
                </div>

                <div className="grid grid-cols-3 gap-3 items-end">
                  <div className="col-span-2">
                    <label htmlFor="ais-proxy" className={labelCls}>
                      Proxy URL{' '}
                      <span className="font-normal text-slate-500 dark:text-slate-400">
                        (Optional)
                      </span>
                    </label>
                    <input
                      id="ais-proxy"
                      type="text"
                      value={draft.state.proxy_url}
                      onChange={(e) =>
                        onChangeAIStudio((prev) => ({ ...prev, proxy_url: e.target.value }))
                      }
                      placeholder="http://127.0.0.1:7890"
                      className={inputCls}
                    />
                  </div>
                  <label className="inline-flex items-center gap-2 font-mono text-xs text-slate-700 dark:text-slate-300 py-1.5 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={draft.state.enabled}
                      onChange={(e) =>
                        onChangeAIStudio((prev) => ({ ...prev, enabled: e.target.checked }))
                      }
                      className="accent-blue-600"
                    />
                    Enabled
                  </label>
                </div>
              </section>

              {/* AI Studio API Keys */}
              <section className="pt-4 border-t border-slate-200/80 dark:border-slate-800 space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <h3 className={sectionHeadingCls}>
                    API Keys ({draft.state.keys.length})
                  </h3>
                  <button
                    type="button"
                    onClick={() =>
                      onChangeAIStudio((prev) => ({
                        ...prev,
                        keys: [
                          ...prev.keys,
                          {
                            id: `${prev.id || 'ais'}-k${prev.keys.length + 1}`,
                            api_key: '',
                            project_id: '',
                            tier: prev.priority === '0' ? 'free' : 'paid',
                            enabled: true,
                            hasRedacted: false,
                          },
                        ],
                      }))
                    }
                    className="font-mono text-xs font-medium text-blue-700 dark:text-blue-400 hover:underline cursor-pointer"
                  >
                    + Add Key to Pool
                  </button>
                </div>

                <div className="space-y-2.5">
                  {draft.state.keys.map((k, idx) => (
                    <div
                      key={idx}
                      className="rounded-md border border-slate-200 dark:border-slate-800 bg-slate-50/80 dark:bg-[#090d16]/70 p-3 space-y-2.5"
                    >
                      <div className="flex items-center gap-2">
                        <div className="flex-1 min-w-0">
                          <label htmlFor={`ais-key-id-${idx}`} className={labelCls}>
                            Key ID
                          </label>
                          <input
                            id={`ais-key-id-${idx}`}
                            type="text"
                            value={k.id}
                            onChange={(e) =>
                              onChangeAIStudio((prev) => {
                                const next = [...prev.keys]
                                next[idx] = { ...next[idx], id: e.target.value }
                                return { ...prev, keys: next }
                              })
                            }
                            placeholder="key-id"
                            className={inputCls}
                          />
                        </div>
                        <div className="w-24 shrink-0">
                          <label htmlFor={`ais-key-tier-${idx}`} className={labelCls}>
                            Tier
                          </label>
                          <select
                            id={`ais-key-tier-${idx}`}
                            value={k.tier}
                            onChange={(e) =>
                              onChangeAIStudio((prev) => {
                                const next = [...prev.keys]
                                next[idx] = { ...next[idx], tier: e.target.value }
                                return { ...prev, keys: next }
                              })
                            }
                            className={inputCls}
                          >
                            <option value="free">free</option>
                            <option value="paid">paid</option>
                          </select>
                        </div>
                        <div className="pt-5 flex items-center gap-2 shrink-0">
                          <label className="inline-flex items-center gap-1.5 font-mono text-xs text-slate-700 dark:text-slate-300 cursor-pointer">
                            <input
                              type="checkbox"
                              checked={k.enabled}
                              onChange={(e) =>
                                onChangeAIStudio((prev) => {
                                  const next = [...prev.keys]
                                  next[idx] = { ...next[idx], enabled: e.target.checked }
                                  return { ...prev, keys: next }
                                })
                              }
                              className="accent-blue-600"
                            />
                            On
                          </label>
                          {draft.state.keys.length > 1 && (
                            <button
                              type="button"
                              onClick={() =>
                                onChangeAIStudio((prev) => ({
                                  ...prev,
                                  keys: prev.keys.filter((_, j) => j !== idx),
                                }))
                              }
                              aria-label={`Remove key ${k.id || idx + 1}`}
                              className="rounded p-1 text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 cursor-pointer"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          )}
                        </div>
                      </div>

                      <div>
                        <label htmlFor={`ais-key-secret-${idx}`} className={labelCls}>
                          API Key
                        </label>
                        <input
                          id={`ais-key-secret-${idx}`}
                          type="password"
                          value={k.api_key}
                          onChange={(e) =>
                            onChangeAIStudio((prev) => {
                              const next = [...prev.keys]
                              next[idx] = { ...next[idx], api_key: e.target.value }
                              return { ...prev, keys: next }
                            })
                          }
                          placeholder={
                            k.hasRedacted
                              ? '•••••••• (unchanged — enter new key to rotate)'
                              : 'AIzaSy... or ${GEMINI_API_KEY}'
                          }
                          className={inputCls}
                        />
                      </div>

                      <div>
                        <label htmlFor={`ais-key-project-${idx}`} className={labelCls}>
                          Project ID{' '}
                          <span className="font-normal text-slate-500 dark:text-slate-400">
                            (Optional — used for stateful affinity &amp; Files isolation)
                          </span>
                        </label>
                        <input
                          id={`ais-key-project-${idx}`}
                          type="text"
                          value={k.project_id}
                          onChange={(e) =>
                            onChangeAIStudio((prev) => {
                              const next = [...prev.keys]
                              next[idx] = { ...next[idx], project_id: e.target.value }
                              return { ...prev, keys: next }
                            })
                          }
                          placeholder="my-aistudio-project"
                          className={inputCls}
                        />
                      </div>
                    </div>
                  ))}
                </div>

                <p className="text-[11px] text-slate-600 dark:text-slate-400 leading-relaxed">
                  Keys are saved atomically to <code className="font-mono">config.yaml</code> and
                  redacted in API responses. Existing{' '}
                  <code className="font-mono">${'{ENV_VAR}'}</code> and{' '}
                  <code className="font-mono">file://</code> references are preserved.
                </p>
              </section>

              {/* AI Studio Budget Caps & Concurrency */}
              {renderBudgetGrid(
                'ais',
                draft.state,
                (field, value) => onChangeAIStudio((prev) => ({ ...prev, [field]: value })),
              )}
            </>
          ) : (
            <>
              {/* Google Cloud Gemini Platform (Vertex AI) Identity & Routing */}
              <section className="space-y-3">
                <div className="grid grid-cols-3 gap-3">
                  <div className="col-span-2">
                    <label htmlFor="vtx-id" className={labelCls}>
                      Channel ID
                    </label>
                    <input
                      id="vtx-id"
                      type="text"
                      value={draft.state.id}
                      disabled={draft.state.mode === 'edit'}
                      onChange={(e) =>
                        onChangeVertex((prev) => ({ ...prev, id: e.target.value }))
                      }
                      placeholder="vertex-prod"
                      className={inputCls}
                    />
                  </div>
                  <div>
                    <label htmlFor="vtx-priority" className={labelCls}>
                      Priority
                    </label>
                    <input
                      id="vtx-priority"
                      type="number"
                      value={draft.state.priority}
                      onChange={(e) =>
                        onChangeVertex((prev) => ({ ...prev, priority: e.target.value }))
                      }
                      className={inputCls}
                    />
                  </div>
                </div>

                <div>
                  <label htmlFor="vtx-name" className={labelCls}>
                    Display Name
                  </label>
                  <input
                    id="vtx-name"
                    type="text"
                    value={draft.state.name}
                    onChange={(e) =>
                      onChangeVertex((prev) => ({ ...prev, name: e.target.value }))
                    }
                    placeholder="Google Cloud Gemini Platform (Vertex AI)"
                    className={textInputCls}
                  />
                </div>

                {draft.state.auth_type !== 'express' && (
                  <div className="grid grid-cols-2 gap-3">
                    <div>
                      <label htmlFor="vtx-proj" className={labelCls}>
                        Project ID
                      </label>
                      <input
                        id="vtx-proj"
                        type="text"
                        value={draft.state.project_id}
                        onChange={(e) =>
                          onChangeVertex((prev) => ({ ...prev, project_id: e.target.value }))
                        }
                        placeholder="my-gcp-project"
                        className={inputCls}
                      />
                    </div>
                    <div>
                      <label htmlFor="vtx-loc" className={labelCls}>
                        Default Location
                      </label>
                      <input
                        id="vtx-loc"
                        type="text"
                        value={draft.state.default_location}
                        onChange={(e) =>
                          onChangeVertex((prev) => ({
                            ...prev,
                            default_location: e.target.value,
                          }))
                        }
                        placeholder="us-central1 or global"
                        className={inputCls}
                      />
                    </div>
                  </div>
                )}

                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label htmlFor="vtx-proxy" className={labelCls}>
                      Proxy URL{' '}
                      <span className="font-normal text-slate-500 dark:text-slate-400">
                        (Optional)
                      </span>
                    </label>
                    <input
                      id="vtx-proxy"
                      type="text"
                      value={draft.state.proxy_url}
                      onChange={(e) =>
                        onChangeVertex((prev) => ({ ...prev, proxy_url: e.target.value }))
                      }
                      placeholder="socks5h://127.0.0.1:1080"
                      className={inputCls}
                    />
                  </div>
                  <div>
                    <label htmlFor="vtx-gcs" className={labelCls}>
                      GCS Staging Bucket{' '}
                      <span className="font-normal text-slate-500 dark:text-slate-400">
                        (Optional)
                      </span>
                    </label>
                    <input
                      id="vtx-gcs"
                      type="text"
                      value={draft.state.gcs_bucket}
                      onChange={(e) =>
                        onChangeVertex((prev) => ({ ...prev, gcs_bucket: e.target.value }))
                      }
                      placeholder="my-gemmux-tmp-bucket"
                      className={inputCls}
                    />
                  </div>
                </div>

                <label className="inline-flex items-center gap-2 font-mono text-xs text-slate-700 dark:text-slate-300 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={draft.state.enabled}
                    onChange={(e) =>
                      onChangeVertex((prev) => ({ ...prev, enabled: e.target.checked }))
                    }
                    className="accent-blue-600"
                  />
                  Channel Enabled
                </label>
              </section>

              {/* Structured Credentials Section with 4-Tab Segmented Control */}
              <section className="pt-4 border-t border-slate-200/80 dark:border-slate-800 space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <h3 className={sectionHeadingCls}>Credentials</h3>
                  <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                    {draft.state.auth_type}
                  </span>
                </div>

                {/* Hidden file input shared by Paste JSON and Upload File tabs */}
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".json,application/json"
                  onChange={handleFileInputChange}
                  className="sr-only"
                  aria-label="Select Service Account JSON file"
                />

                <div
                  role="tablist"
                  aria-label="Credential Input Method"
                  className="grid grid-cols-4 gap-0.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-[#090d16] p-0.5"
                >
                  {VERTEX_CRED_TABS.map((item, idx) => {
                    const selected = credTab === item.id
                    return (
                      <button
                        key={item.id}
                        ref={(el) => {
                          tabButtonRefs.current[idx] = el
                        }}
                        type="button"
                        role="tab"
                        id={`cred-tab-${item.id}`}
                        aria-selected={selected}
                        aria-controls={`cred-panel-${item.id}`}
                        tabIndex={selected ? 0 : -1}
                        onClick={() => handleSelectCredTab(item.id)}
                        onKeyDown={(e) => handleCredTabKeyDown(e, idx)}
                        className={`rounded-md px-2 py-1.5 text-[11px] font-medium transition-all cursor-pointer truncate ${
                          selected
                            ? 'bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-50 shadow-xs'
                            : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-100'
                        }`}
                      >
                        {item.label}
                      </button>
                    )
                  })}
                </div>

                {/* Tab 1: Paste JSON */}
                {credTab === 'paste-json' && (
                  <div
                    role="tabpanel"
                    id="cred-panel-paste-json"
                    aria-labelledby="cred-tab-paste-json"
                    className="space-y-2.5"
                  >
                    <div>
                      <div className="flex items-center justify-between gap-2 mb-1">
                        <label htmlFor="vtx-credjson" className={`${labelCls} mb-0`}>
                          Service Account JSON
                        </label>
                        {draft.state.credentials_json.trim() !== '' && (
                          <button
                            type="button"
                            onClick={() => setShowJSON((v) => !v)}
                            className="inline-flex items-center gap-1 rounded border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800 px-2 py-0.5 font-mono text-[11px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-200/80 dark:hover:bg-slate-700 transition-colors cursor-pointer"
                          >
                            {showJSON ? (
                              <>
                                <EyeOff className="h-3 w-3" aria-hidden="true" />
                                Hide
                              </>
                            ) : (
                              <>
                                <Eye className="h-3 w-3" aria-hidden="true" />
                                Show
                              </>
                            )}
                          </button>
                        )}
                      </div>
                      <textarea
                        id="vtx-credjson"
                        rows={6}
                        spellCheck={false}
                        readOnly={isMaskedJSONActive}
                        value={
                          isMaskedJSONActive
                            ? maskServiceAccountJSON(draft.state.credentials_json)
                            : draft.state.credentials_json
                        }
                        onPaste={handleMaskedPaste}
                        onChange={(e) => {
                          setUploadedFileName('')
                          setUploadReadError('')
                          const nextVal = e.target.value
                          const check = validateServiceAccountJSON(nextVal)
                          onChangeVertex((prev) => ({
                            ...prev,
                            auth_type: 'service_account',
                            credentials_json: nextVal,
                            project_id:
                              !prev.project_id.trim() && check.status === 'valid' && check.projectId
                                ? check.projectId
                                : prev.project_id,
                          }))
                        }}
                        placeholder={
                          draft.state.hasRedactedJSON
                            ? 'Existing JSON is redacted — paste new Service Account JSON to replace'
                            : '{\n  "type": "service_account",\n  "project_id": "my-gcp-project",\n  "private_key": "-----BEGIN PRIVATE KEY-----\\n...",\n  "client_email": "sa@my-gcp-project.iam.gserviceaccount.com"\n}'
                        }
                        className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-[#090d16] px-3 py-2 font-mono text-[11px] leading-relaxed text-slate-800 dark:text-slate-100 placeholder-slate-400 dark:placeholder-slate-500 focus:border-blue-600 dark:focus:border-blue-400 resize-y"
                      />
                      {isMaskedJSONActive && (
                        <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                          Private key masked. Click <span className="font-mono font-medium">Show</span> to edit raw JSON or paste to replace.
                        </p>
                      )}
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <button
                        type="button"
                        onClick={() => fileInputRef.current?.click()}
                        className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-2.5 py-1 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                      >
                        <Upload className="h-3.5 w-3.5 text-slate-500 dark:text-slate-400" aria-hidden="true" />
                        Upload .json file
                      </button>
                      {draft.state.credentials_json.trim() !== '' && (
                        <button
                          type="button"
                          onClick={() => {
                            setUploadedFileName('')
                            setUploadReadError('')
                            setShowJSON(false)
                            onChangeVertex((prev) => ({ ...prev, credentials_json: '' }))
                          }}
                          className="font-mono text-[11px] text-slate-600 dark:text-slate-400 hover:text-red-700 dark:hover:text-red-400 cursor-pointer"
                        >
                          Clear JSON
                        </button>
                      )}
                    </div>

                    {renderValidationBanner(draft.state)}
                  </div>
                )}

                {/* Tab 2: Upload File */}
                {credTab === 'upload-file' && (
                  <div
                    role="tabpanel"
                    id="cred-panel-upload-file"
                    aria-labelledby="cred-tab-upload-file"
                    className="space-y-3"
                  >
                    <div
                      onDragOver={(e) => {
                        e.preventDefault()
                        setDragActive(true)
                      }}
                      onDragLeave={() => setDragActive(false)}
                      onDrop={handleDropFile}
                      className={`rounded-lg border border-dashed p-4 text-center transition-colors ${
                        dragActive
                          ? 'border-blue-500 bg-blue-50/70 dark:bg-blue-500/10'
                          : 'border-slate-300 dark:border-slate-700 bg-slate-50/70 dark:bg-[#090d16]/70'
                      }`}
                    >
                      <FileJson
                        className="h-6 w-6 mx-auto text-slate-500 dark:text-slate-400 mb-1.5"
                        aria-hidden="true"
                      />
                      <p className="text-xs font-medium text-slate-800 dark:text-slate-200">
                        {uploadedFileName
                          ? `Loaded ${uploadedFileName}`
                          : 'Drop a Google Cloud Service Account .json key here'}
                      </p>
                      <p className="text-[11px] text-slate-600 dark:text-slate-400 mt-0.5">
                        Validated locally in your browser before probing or saving.
                      </p>
                      <button
                        type="button"
                        onClick={() => fileInputRef.current?.click()}
                        className="mt-2.5 inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 text-xs font-medium text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors cursor-pointer"
                      >
                        <Upload className="h-3.5 w-3.5" aria-hidden="true" />
                        Choose .json File
                      </button>
                    </div>

                    {renderValidationBanner(draft.state)}

                    <div className="pt-1">
                      <label htmlFor="vtx-credfile" className={labelCls}>
                        Or Server-Side Credentials File Path{' '}
                        <span className="font-normal text-slate-500 dark:text-slate-400">
                          (Optional)
                        </span>
                      </label>
                      <input
                        id="vtx-credfile"
                        type="text"
                        value={draft.state.credentials_file}
                        onChange={(e) =>
                          onChangeVertex((prev) => ({
                            ...prev,
                            auth_type: 'service_account',
                            credentials_file: e.target.value,
                          }))
                        }
                        placeholder="./service-account.json"
                        className={inputCls}
                      />
                    </div>
                  </div>
                )}

                {/* Tab 3: ADC */}
                {credTab === 'adc' && (
                  <div
                    role="tabpanel"
                    id="cred-panel-adc"
                    aria-labelledby="cred-tab-adc"
                    className="rounded-md border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-[#090d16] p-3.5 space-y-2 text-xs text-slate-700 dark:text-slate-300"
                  >
                    <div className="font-semibold text-slate-900 dark:text-slate-100">
                      Application Default Credentials (ADC)
                    </div>
                    <p className="leading-relaxed text-slate-600 dark:text-slate-400">
                      Uses Google Cloud Application Default Credentials discovered automatically
                      from the runtime environment—no key file or inline JSON required in{' '}
                      <code className="font-mono text-slate-800 dark:text-slate-200">
                        config.yaml
                      </code>
                      .
                    </p>
                    <ul className="list-disc pl-4 space-y-1 font-mono text-[11px] text-slate-600 dark:text-slate-400">
                      <li>
                        Local development:{' '}
                        <code className="text-slate-800 dark:text-slate-200">
                          gcloud auth application-default login
                        </code>
                      </li>
                      <li>
                        Explicit path:{' '}
                        <code className="text-slate-800 dark:text-slate-200">
                          GOOGLE_APPLICATION_CREDENTIALS
                        </code>
                      </li>
                      <li>GCE / Cloud Run / GKE workload identity metadata server</li>
                    </ul>
                  </div>
                )}

                {/* Tab 4: Express Key */}
                {credTab === 'express-key' && (
                  <div
                    role="tabpanel"
                    id="cred-panel-express-key"
                    aria-labelledby="cred-tab-express-key"
                    className="space-y-2"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <label htmlFor="vtx-express" className={`${labelCls} mb-0`}>
                        Vertex Express API Key
                      </label>
                      <button
                        type="button"
                        onClick={() => setShowExpressKey((v) => !v)}
                        className="inline-flex items-center gap-1 rounded border border-slate-200 dark:border-slate-700 bg-slate-100 dark:bg-slate-800 px-2 py-0.5 font-mono text-[11px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-200/80 dark:hover:bg-slate-700 transition-colors cursor-pointer"
                      >
                        {showExpressKey ? (
                          <>
                            <EyeOff className="h-3 w-3" aria-hidden="true" />
                            Hide
                          </>
                        ) : (
                          <>
                            <Eye className="h-3 w-3" aria-hidden="true" />
                            Show
                          </>
                        )}
                      </button>
                    </div>
                    <input
                      id="vtx-express"
                      type={showExpressKey ? 'text' : 'password'}
                      value={draft.state.express_api_key}
                      onChange={(e) =>
                        onChangeVertex((prev) => ({
                          ...prev,
                          auth_type: 'express',
                          express_api_key: e.target.value,
                        }))
                      }
                      placeholder={
                        draft.state.hasRedactedExpress
                          ? '•••••••• (unchanged — enter new key to rotate)'
                          : 'AQ.Ab8RN6...'
                      }
                      className={inputCls}
                    />
                    <p className="text-[11px] text-slate-600 dark:text-slate-400">
                      Uses Google Cloud Gemini Platform (Vertex AI) Express Mode API key without
                      requiring a GCP Project ID.
                    </p>
                  </div>
                )}
              </section>

              {/* Vertex Budget Caps & Concurrency */}
              {renderBudgetGrid(
                'vtx',
                draft.state,
                (field, value) => onChangeVertex((prev) => ({ ...prev, [field]: value })),
              )}
            </>
          )}

          {formError && (
            <div
              role="alert"
              className="rounded-md border border-red-300 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-3 py-2.5 font-mono text-xs text-red-800 dark:text-red-300"
            >
              {formError}
            </div>
          )}
        </div>

        {/* Sticky Bottom Probe & Action Bar */}
        <footer className="px-5 py-3.5 border-t border-slate-200 dark:border-slate-800 bg-slate-50/90 dark:bg-[#0b1120] shrink-0 space-y-2.5">
          <div
            role={probeState === 'failed' ? 'alert' : 'status'}
            aria-live="polite"
            data-probe-state={probeState}
            className={`flex items-start gap-2 font-mono text-[11px] leading-snug ${
              probeState === 'loading'
                ? 'text-blue-700 dark:text-blue-300'
                : probeState === 'verified'
                  ? 'text-emerald-800 dark:text-emerald-300'
                  : probeState === 'failed'
                    ? 'text-red-800 dark:text-red-300'
                    : 'text-slate-600 dark:text-slate-400'
            }`}
          >
            {probeState === 'verified' ? (
              <CheckCircle2 className="h-3.5 w-3.5 shrink-0 mt-0.5 text-emerald-700 dark:text-emerald-400" aria-hidden="true" />
            ) : probeState === 'failed' ? (
              <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5 text-red-700 dark:text-red-400" aria-hidden="true" />
            ) : (
              <span
                aria-hidden="true"
                className={`mt-1 h-1.5 w-1.5 rounded-full shrink-0 ${
                  probeState === 'loading'
                    ? 'bg-blue-600 dark:bg-blue-400 animate-pulse'
                    : 'bg-slate-400 dark:bg-slate-500'
                }`}
              />
            )}
            <span className="break-words min-w-0">{probeStatusText}</span>
          </div>

          <div className="flex items-center justify-between gap-2">
            <button
              type="button"
              onClick={onTestDraft}
              disabled={probe?.loading || saving || hasInvalidServiceAccountJSON}
              className={`rounded-md border px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed ${
                isDirty && probeState === 'unverified'
                  ? 'border-blue-600 dark:border-blue-400 bg-blue-50 dark:bg-blue-500/15 text-blue-800 dark:text-blue-200 hover:bg-blue-100 dark:hover:bg-blue-500/25'
                  : 'border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800'
              }`}
            >
              {probe?.loading ? 'Testing…' : 'Test Connection'}
            </button>

            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={saving}
                onClick={onRequestClose}
                className="rounded-md px-3 py-1.5 text-xs font-medium text-slate-700 dark:text-slate-300 hover:bg-slate-200/70 dark:hover:bg-slate-800 hover:text-slate-900 dark:hover:text-slate-100 transition-colors cursor-pointer disabled:opacity-50"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={saving || hasInvalidServiceAccountJSON}
                onClick={onSave}
                className="rounded-md bg-slate-900 dark:bg-blue-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-slate-800 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
              >
                {saving ? 'Saving…' : 'Save Channel'}
              </button>
            </div>
          </div>
        </footer>
      </aside>
    </div>
  )
}
