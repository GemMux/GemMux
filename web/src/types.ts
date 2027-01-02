export type Tab =
  | 'overview'
  | 'livefiles'
  | 'upstreams'
  | 'models'
  | 'tokens'
  | 'plugins'
  | 'yaml'

export const VALID_TABS: readonly Tab[] = [
  'overview',
  'livefiles',
  'upstreams',
  'models',
  'tokens',
  'plugins',
  'yaml',
] as const

export type ScopeViewMode = 'summary' | 'channel' | 'token'
export type ThemeMode = 'light' | 'dark'

export interface ToastMessage {
  id: number
  kind: 'success' | 'error' | 'info'
  text: string
}

export interface ConfirmRequest {
  title: string
  description: string
  confirmLabel: string
  destructive?: boolean
  onConfirm: () => Promise<void> | void
}

export interface WASMPlugin {
  name: string
  file: string
  sha256: string
  enabled: boolean
  hooks: string[]
  allow_http: boolean
  allowed_hosts?: string[]
  loaded_at: string
  error?: string
}

export interface RegistryPlugin {
  id: string
  name: string
  version: string
  description: string
  author?: string
  license?: string
  hooks: string[]
  allow_http: boolean
  allowed_hosts?: string[]
  wasm_url: string
  sha256: string
  size_bytes?: number
  installed: boolean
  update_available: boolean
}

export interface PricingSyncStatus {
  last_synced_at?: string
  last_sync_count: number
  last_sync_error?: string
}

export interface DesktopClient {
  id: string
  name: string
  config_path: string
  exists: boolean
  injected: boolean
  backup_available: boolean
}

export interface LiveSession {
  session_id: string
  transport: string
  interaction_id?: string
  token_id: string
  channel_id: string
  backend_family: string
  model: string
  has_video: boolean
  elapsed_seconds: number
  settled_usd: number
}

export interface FilesStatus {
  local_bytes: number
  max_local_bytes: number
  gcs_active_bytes: number
  gcs_max_bytes: number
  entries: Array<{
    gmux_id: string
    token_id: string
    display_name: string
    mime_type: string
    size_bytes: number
    local_evicted: boolean
    upstream_count: number
    expires_at: string
  }>
  lifecycle_warnings: Array<{
    channel_id: string
    bucket: string
    message: string
    gcloud_command: string
  }>
}

export interface ScopeStats {
  scope_type: string
  scope_id: string
  daily_spent_usd: number
  monthly_spent_usd: number
  total_spent_usd: number
  inflight_deposit_usd: number
  inflight_concurrency: number
  inflight_bg_concurrency: number
}

export interface KeyHealth {
  unique_key: string
  backend_family: string
  channel_id: string
  key_id: string
  state: 'healthy' | 'unverified' | 'invalid' | 'rpm_cooldown' | 'rpd_sleep' | 'dead'
  reason?: string
  cooldown_until?: string
  error_streak: number
}

export interface DashboardData {
  must_change_admin_secret?: boolean
  summary: {
    aistudio_channels: number
    vertex_channels: number
    enabled_models: number
    total_models: number
    active_tokens: number
  }
  scopes: ScopeStats[]
  health: KeyHealth[]
}

export interface ModelConfig {
  id: string
  upstream_model: string
  enabled: boolean
  backends?: string[]
  deposit_usd?: number | null
}

export interface PricingSpec {
  model_id: string
  input_per_1m: number
  output_per_1m: number
  cache_read_mult: number
  flex_mult: number
  priority_mult: number
  deposit_usd: number
  has_free_tier: boolean
}

export interface ClientToken {
  id: string
  name: string
  key: string
  enabled: boolean
  pinned_upstream?: string
  allowed_models?: string[]
  budget?: {
    daily_usd?: number
    monthly_usd?: number
    max_concurrency?: number
    max_bg_concurrency?: number
  }
}

export interface UsageLog {
  id: number
  request_id: string
  token_id: string
  channel_id: string
  backend_family: string
  model: string
  service_tier: string
  prompt_tokens: number
  cached_tokens: number
  cache_write_tokens: number
  output_tokens: number
  thinking_tokens: number
  grounding_queries: number
  live_audio_seconds: number
  live_video_seconds: number
  cost_micro_usd: number
  status_code: number
  latency_ms: number
  created_at: string
}

export interface UsageFilters {
  request_id: string
  token_id: string
  channel_id: string
  model: string
  status_code: string
  limit: number
}

export const DEFAULT_USAGE_FILTERS: UsageFilters = {
  request_id: '',
  token_id: '',
  channel_id: '',
  model: '',
  status_code: '',
  limit: 50,
}

export interface ChannelBudgetConfig {
  daily_usd?: number
  monthly_usd?: number
  total_usd?: number
  max_concurrency?: number
  max_bg_concurrency?: number
  webhooks?: unknown[]
}

export interface AIStudioKeyConfig {
  id: string
  api_key: string
  project_id?: string
  tier?: string
  enabled: boolean
}

export interface AIStudioChannelConfig {
  id: string
  name: string
  enabled: boolean
  priority: number
  weight?: number
  allow_unlisted_models?: boolean
  base_url?: string
  proxy_url?: string
  keys: AIStudioKeyConfig[]
  models?: string[]
  budget?: ChannelBudgetConfig
  overrides?: unknown
}

export interface VertexChannelConfig {
  id: string
  name: string
  enabled: boolean
  priority: number
  weight?: number
  project_id: string
  default_location?: string
  gcs_bucket?: string
  gcs_buckets?: Record<string, string>
  proxy_url?: string
  auth_type: string
  credentials_file?: string
  credentials_json?: string
  express_api_key?: string
  models?: string[]
  budget?: ChannelBudgetConfig
  overrides?: unknown
}

export interface UpstreamProbeResult {
  ok: boolean
  status: 'healthy' | 'invalid'
  backend: string
  channel_id?: string
  key_id?: string
  latency_ms: number
  model_count?: number
  models?: Array<{ id: string; display_name: string; source: string }>
  endpoint?: string
  message?: string
  error?: string
}

export interface AIStudioKeyDraft {
  id: string
  api_key: string
  project_id: string
  tier: string
  enabled: boolean
  hasRedacted: boolean
}

export interface AIStudioEditorState {
  mode: 'create' | 'edit'
  originalID?: string
  baseChannel?: AIStudioChannelConfig
  id: string
  name: string
  enabled: boolean
  priority: string
  base_url: string
  proxy_url: string
  keys: AIStudioKeyDraft[]
  daily_usd: string
  monthly_usd: string
  max_concurrency: string
  max_bg_concurrency: string
}

export type VertexCredentialTab = 'paste-json' | 'upload-file' | 'adc' | 'express-key'

export interface VertexEditorState {
  mode: 'create' | 'edit'
  originalID?: string
  baseChannel?: VertexChannelConfig
  id: string
  name: string
  enabled: boolean
  priority: string
  project_id: string
  default_location: string
  auth_type: 'service_account' | 'adc' | 'express'
  credentials_file: string
  credentials_json: string
  hasRedactedJSON: boolean
  express_api_key: string
  hasRedactedExpress: boolean
  proxy_url: string
  gcs_bucket: string
  daily_usd: string
  monthly_usd: string
  max_concurrency: string
  max_bg_concurrency: string
}

export type UpstreamDraft =
  | { kind: 'aistudio'; state: AIStudioEditorState }
  | { kind: 'vertex'; state: VertexEditorState }

export interface ProbeBannerState {
  loading: boolean
  result?: UpstreamProbeResult
  error?: string
}

export interface DiscoveredModel {
  id: string
  display_name: string
  source: string
}

export interface GemMuxConfig {
  server: { listen: string; sqlite_path: string }
  upstreams: {
    aistudio: AIStudioChannelConfig[]
    vertex: VertexChannelConfig[]
  }
  models: ModelConfig[]
  tokens: ClientToken[]
}

export const ADMIN_SECRET_STORAGE_KEY = 'gemmux_admin_secret'
export const THEME_STORAGE_KEY = 'gemmux_theme'
export const SIDEBAR_STORAGE_KEY = 'gemmux_sidebar_collapsed'
export const REDACTED_SENTINEL = '__REDACTED__'
export const DEFAULT_ADMIN_SECRET = 'gemmux-change-me'

export function buildUsagePath(filters: UsageFilters, beforeID: number | null): string {
  const params = new URLSearchParams()
  params.set('limit', String(filters.limit || 50))
  if (filters.request_id.trim()) params.set('request_id', filters.request_id.trim())
  if (filters.token_id) params.set('token_id', filters.token_id)
  if (filters.channel_id) params.set('channel_id', filters.channel_id)
  if (filters.model) params.set('model', filters.model)
  if (filters.status_code) params.set('status_code', filters.status_code)
  if (beforeID && beforeID > 0) params.set('before_id', String(beforeID))
  return `/api/admin/v1/usage?${params.toString()}`
}

export interface PersistedURLState {
  tab: Tab
  scopeView: ScopeViewMode
  usageFilters: UsageFilters
}

export function readURLState(): PersistedURLState {
  try {
    const params = new URLSearchParams(window.location.search)
    const rawTab = params.get('tab') as Tab | null
    const tab: Tab = rawTab && VALID_TABS.includes(rawTab) ? rawTab : 'overview'
    const rawScope = params.get('scope') as ScopeViewMode | null
    const scopeView: ScopeViewMode =
      rawScope === 'channel' || rawScope === 'token' || rawScope === 'summary' ? rawScope : 'summary'
    const parsedLimit = Number.parseInt(params.get('limit') || '', 10)
    const limit = [25, 50, 100, 250, 500].includes(parsedLimit) ? parsedLimit : 50
    return {
      tab,
      scopeView,
      usageFilters: {
        request_id: params.get('req') || '',
        token_id: params.get('token') || '',
        channel_id: params.get('channel') || '',
        model: params.get('model') || '',
        status_code: params.get('status') || '',
        limit,
      },
    }
  } catch {
    return { tab: 'overview', scopeView: 'summary', usageFilters: DEFAULT_USAGE_FILTERS }
  }
}

export function writeURLState(state: PersistedURLState): void {
  try {
    const params = new URLSearchParams()
    if (state.tab !== 'overview') params.set('tab', state.tab)
    if (state.scopeView !== 'summary') params.set('scope', state.scopeView)
    if (state.usageFilters.request_id.trim()) params.set('req', state.usageFilters.request_id.trim())
    if (state.usageFilters.token_id) params.set('token', state.usageFilters.token_id)
    if (state.usageFilters.channel_id) params.set('channel', state.usageFilters.channel_id)
    if (state.usageFilters.model) params.set('model', state.usageFilters.model)
    if (state.usageFilters.status_code) params.set('status', state.usageFilters.status_code)
    if (state.usageFilters.limit !== 50) params.set('limit', String(state.usageFilters.limit))
    const qs = params.toString()
    const nextURL = `${window.location.pathname}${qs ? `?${qs}` : ''}${window.location.hash}`
    window.history.replaceState(null, '', nextURL)
  } catch {
    // Non-standard history environments (e.g. sandboxed WebView)
  }
}
