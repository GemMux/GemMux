import { useCallback, useEffect, useMemo, useState } from 'react'
import type {
  AIStudioEditorState,
  ConfirmRequest,
  ProbeBannerState,
  UpstreamDraft,
  VertexEditorState,
} from '../types'

function serializeDraft(draft: UpstreamDraft | null): string {
  if (!draft) return ''
  if (draft.kind === 'aistudio') {
    const { baseChannel: _omit, ...rest } = draft.state
    return JSON.stringify({ kind: 'aistudio', ...rest })
  }
  const { baseChannel: _omit, ...rest } = draft.state
  return JSON.stringify({ kind: 'vertex', ...rest })
}

export interface DiscardConfirmCopy {
  title?: string
  description?: string
  confirmLabel?: string
}

export interface UseUpstreamDraftResult {
  draft: UpstreamDraft | null
  probe: ProbeBannerState | null
  formError: string
  isDirty: boolean
  openDraft: (next: UpstreamDraft) => void
  clearDraft: () => void
  updateAIStudio: (
    next: AIStudioEditorState | ((prev: AIStudioEditorState) => AIStudioEditorState),
  ) => void
  updateVertex: (
    next: VertexEditorState | ((prev: VertexEditorState) => VertexEditorState),
  ) => void
  setProbe: (next: ProbeBannerState | null) => void
  setFormError: (err: string) => void
  guardDiscard: (
    action: () => void,
    onRequestConfirm: (req: ConfirmRequest) => void,
    copy?: DiscardConfirmCopy,
  ) => void
}

/**
 * Shared upstream channel draft hook used by both Google AI Studio and
 * Google Cloud Gemini Platform (Vertex AI) editors.
 *
 * Centralizes:
 * - active draft state (`aistudio` | `vertex`)
 * - canonical snapshot dirty detection
 * - `beforeunload` browser guard when dirty
 * - automatic probe & form-error invalidation on every field edit
 * - `ConfirmDialog` interception before discarding dirty edits
 */
export function useUpstreamDraft(): UseUpstreamDraftResult {
  const [draft, setDraft] = useState<UpstreamDraft | null>(null)
  const [initialSnapshot, setInitialSnapshot] = useState<string>('')
  const [probe, setProbe] = useState<ProbeBannerState | null>(null)
  const [formError, setFormError] = useState<string>('')

  const currentSnapshot = useMemo(() => serializeDraft(draft), [draft])
  const isDirty = draft !== null && currentSnapshot !== initialSnapshot

  useEffect(() => {
    if (!isDirty) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [isDirty])

  const openDraft = useCallback((next: UpstreamDraft) => {
    setDraft(next)
    setInitialSnapshot(serializeDraft(next))
    setProbe(null)
    setFormError('')
  }, [])

  const clearDraft = useCallback(() => {
    setDraft(null)
    setInitialSnapshot('')
    setProbe(null)
    setFormError('')
  }, [])

  const updateAIStudio = useCallback(
    (next: AIStudioEditorState | ((prev: AIStudioEditorState) => AIStudioEditorState)) => {
      setDraft((prev) => {
        if (!prev || prev.kind !== 'aistudio') return prev
        const nextState = typeof next === 'function' ? next(prev.state) : next
        return { kind: 'aistudio', state: nextState }
      })
      setProbe(null)
      setFormError('')
    },
    [],
  )

  const updateVertex = useCallback(
    (next: VertexEditorState | ((prev: VertexEditorState) => VertexEditorState)) => {
      setDraft((prev) => {
        if (!prev || prev.kind !== 'vertex') return prev
        const nextState = typeof next === 'function' ? next(prev.state) : next
        return { kind: 'vertex', state: nextState }
      })
      setProbe(null)
      setFormError('')
    },
    [],
  )

  const guardDiscard = useCallback(
    (
      action: () => void,
      onRequestConfirm: (req: ConfirmRequest) => void,
      copy?: DiscardConfirmCopy,
    ) => {
      if (!isDirty) {
        action()
        return
      }
      onRequestConfirm({
        title: copy?.title ?? 'Discard unsaved channel changes?',
        description:
          copy?.description ??
          'You have unsaved edits in the channel editor drawer. Continuing will discard those changes.',
        confirmLabel: copy?.confirmLabel ?? 'Discard Changes',
        destructive: true,
        onConfirm: () => {
          clearDraft()
          action()
        },
      })
    },
    [isDirty, clearDraft],
  )

  return {
    draft,
    probe,
    formError,
    isDirty,
    openDraft,
    clearDraft,
    updateAIStudio,
    updateVertex,
    setProbe,
    setFormError,
    guardDiscard,
  }
}
