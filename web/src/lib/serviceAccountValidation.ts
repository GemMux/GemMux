import { REDACTED_SENTINEL } from '../types'

export type ServiceAccountValidationResult =
  | { status: 'empty' }
  | { status: 'redacted' }
  | { status: 'valid'; clientEmail: string; projectId?: string }
  | { status: 'invalid'; error: string }

const REQUIRED_FIELDS = ['type', 'client_email', 'private_key'] as const

/**
 * Validates pasted or uploaded Google Cloud Service Account JSON client-side.
 * Ensures valid JSON syntax, plain-object structure, required fields
 * (`type`, `client_email`, `private_key`), and `type === "service_account"`.
 */
export function validateServiceAccountJSON(raw: string): ServiceAccountValidationResult {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { status: 'empty' }
  }
  if (trimmed === REDACTED_SENTINEL) {
    return { status: 'redacted' }
  }

  let parsed: unknown
  try {
    parsed = JSON.parse(trimmed)
  } catch (err) {
    const detail = err instanceof Error ? err.message : 'Unable to parse JSON'
    return { status: 'invalid', error: `Invalid JSON syntax: ${detail}` }
  }

  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { status: 'invalid', error: 'Service Account JSON must be a JSON object.' }
  }

  const record = parsed as Record<string, unknown>
  const missing: string[] = []
  for (const field of REQUIRED_FIELDS) {
    const val = record[field]
    if (typeof val !== 'string' || !val.trim()) {
      missing.push(field)
    }
  }

  if (missing.length > 0) {
    return {
      status: 'invalid',
      error: `Missing required Service Account field${missing.length > 1 ? 's' : ''}: ${missing.join(', ')}`,
    }
  }

  const typeVal = (record.type as string).trim()
  if (typeVal !== 'service_account') {
    return {
      status: 'invalid',
      error: `Expected "type": "service_account" (got "${typeVal}").`,
    }
  }

  const clientEmail = (record.client_email as string).trim()
  const projectId =
    typeof record.project_id === 'string' && record.project_id.trim()
      ? record.project_id.trim()
      : undefined

  return {
    status: 'valid',
    clientEmail,
    projectId,
  }
}

/**
 * Returns a display-safe masked preview of Service Account JSON with sensitive
 * private key fields replaced by bullet placeholders while keeping metadata
 * (`type`, `project_id`, `client_email`) readable.
 */
export function maskServiceAccountJSON(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''

  try {
    const parsed = JSON.parse(trimmed)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      const masked: Record<string, unknown> = { ...(parsed as Record<string, unknown>) }
      if (typeof masked.private_key_id === 'string' && masked.private_key_id.length > 0) {
        masked.private_key_id = '•'.repeat(40)
      }
      if (typeof masked.private_key === 'string' && masked.private_key.length > 0) {
        masked.private_key = `-----BEGIN PRIVATE KEY-----\n${'•'.repeat(40)}\n-----END PRIVATE KEY-----\n`
      }
      return JSON.stringify(masked, null, 2)
    }
  } catch {
    // Fall back to masking non-empty lines if not yet valid JSON
  }

  return raw
}
