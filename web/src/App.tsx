import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Activity,
  Check,
  Copy,
  Cpu,
  Database,
  Download,
  FileCode2,
  HardDrive,
  KeyRound,
  Layers,
  Lock,
  Plus,
  Radio,
  RefreshCw,
  Server,
  ShieldAlert,
  Terminal,
  Trash2,
} from 'lucide-react'

type Tab = 'overview' | 'livefiles' | 'upstreams' | 'models' | 'tokens' | 'plugins' | 'yaml'

interface WASMPlugin {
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

interface RegistryPlugin {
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

interface PricingSyncStatus {
  last_synced_at?: string
  last_sync_count: number
  last_sync_error?: string
}

interface DesktopClient {
  id: string
  name: string
  config_path: string
  exists: boolean
  injected: boolean
  backup_available: boolean
}

interface LiveSession {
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

interface FilesStatus {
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

interface ScopeStats {
  scope_type: string
  scope_id: string
  daily_spent_usd: number
  monthly_spent_usd: number
  total_spent_usd: number
  inflight_deposit_usd: number
  inflight_concurrency: number
  inflight_bg_concurrency: number
}

interface KeyHealth {
  unique_key: string
  backend_family: string
  channel_id: string
  key_id: string
  state: 'healthy' | 'unverified' | 'invalid' | 'rpm_cooldown' | 'rpd_sleep' | 'dead'
  reason?: string
  cooldown_until?: string
  error_streak: number
}

interface DashboardData {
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

interface ModelConfig {
  id: string
  upstream_model: string
  enabled: boolean
  backends?: string[]
  deposit_usd?: number | null
}

interface PricingSpec {
  model_id: string
  input_per_1m: number
  output_per_1m: number
  cache_read_mult: number
  flex_mult: number
  priority_mult: number
  deposit_usd: number
  has_free_tier: boolean
}

interface ClientToken {
  id: string
  name: string
  key: string
  enabled: boolean
  allowed_models?: string[]
  budget?: {
    daily_usd?: number
    monthly_usd?: number
    max_concurrency?: number
    max_bg_concurrency?: number
  }
}

interface UsageLog {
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

type ScopeViewMode = 'summary' | 'channel' | 'token'

interface UsageFilters {
  request_id: string
  token_id: string
  channel_id: string
  model: string
  status_code: string
  limit: number
}

const DEFAULT_USAGE_FILTERS: UsageFilters = {
  request_id: '',
  token_id: '',
  channel_id: '',
  model: '',
  status_code: '',
  limit: 50,
}

function buildUsagePath(filters: UsageFilters, beforeID: number | null): string {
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

function formatStatusLabel(code: number): string {
  const labels: Record<number, string> = {
    200: '200 OK',
    400: '400 Bad Request',
    401: '401 Unauthorized',
    403: '403 Forbidden',
    404: '404 Not Found',
    429: '429 Rate Limit',
    500: '500 Internal Error',
    502: '502 Bad Gateway',
    503: '503 Unavailable',
    504: '504 Timeout',
  }
  return labels[code] || String(code)
}

interface ChannelBudgetConfig {
  daily_usd?: number
  monthly_usd?: number
  total_usd?: number
  max_concurrency?: number
  max_bg_concurrency?: number
  webhooks?: unknown[]
}

interface AIStudioKeyConfig {
  id: string
  api_key: string
  project_id?: string
  tier?: string
  enabled: boolean
}

interface AIStudioChannelConfig {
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

interface VertexChannelConfig {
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

interface UpstreamProbeResult {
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

interface AIStudioKeyDraft {
  id: string
  api_key: string
  project_id: string
  tier: string
  enabled: boolean
  hasRedacted: boolean
}

interface AIStudioEditorState {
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
}

interface VertexEditorState {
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

interface ProbeBannerState {
  loading: boolean
  result?: UpstreamProbeResult
  error?: string
}

interface GemMuxConfig {
  server: { listen: string; sqlite_path: string }
  upstreams: {
    aistudio: AIStudioChannelConfig[]
    vertex: VertexChannelConfig[]
  }
  models: ModelConfig[]
  tokens: ClientToken[]
}

function formatErrorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err)
  try {
    const parsed = JSON.parse(raw) as { error?: string }
    if (parsed && typeof parsed.error === 'string' && parsed.error.trim()) {
      return parsed.error.trim()
    }
  } catch {
    // Non-JSON error text
  }
  return raw
}

const ADMIN_SECRET_STORAGE_KEY = 'gemmux_admin_secret'
const REDACTED_SENTINEL = '__REDACTED__'

function isRedactedSecret(val?: string): boolean {
  const trimmed = (val || '').trim()
  return !trimmed || trimmed === REDACTED_SENTINEL
}

function sanitizeProxyURL(raw?: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    parsed.username = ''
    parsed.password = ''
    parsed.search = ''
    parsed.hash = ''
    return parsed.toString().replace(/\/$/, parsed.pathname === '/' && !trimmed.endsWith('/') ? '' : '/')
  } catch {
    const schemeIdx = trimmed.indexOf('://')
    if (schemeIdx > 0) {
      return `${trimmed.slice(0, schemeIdx + 3)}<redacted>`
    }
    return '<redacted>'
  }
}

export default function App() {
  const [secret, setSecret] = useState<string>(() => {
    localStorage.removeItem(ADMIN_SECRET_STORAGE_KEY)
    return sessionStorage.getItem(ADMIN_SECRET_STORAGE_KEY) || ''
  })
  const [secretInput, setSecretInput] = useState<string>(secret)
  const [authed, setAuthed] = useState<boolean>(false)
  const [authError, setAuthError] = useState<string>('')

  const [tab, setTab] = useState<Tab>('overview')
  const [dashboard, setDashboard] = useState<DashboardData | null>(null)
  const [cfg, setCfg] = useState<GemMuxConfig | null>(null)
  const [pricing, setPricing] = useState<PricingSpec[]>([])
  const [usage, setUsage] = useState<UsageLog[]>([])
  const [liveSessions, setLiveSessions] = useState<LiveSession[]>([])
  const [filesStatus, setFilesStatus] = useState<FilesStatus | null>(null)
  const [wasmPlugins, setWasmPlugins] = useState<WASMPlugin[]>([])
  const [registryPlugins, setRegistryPlugins] = useState<RegistryPlugin[]>([])
  const [loadingRegistry, setLoadingRegistry] = useState<boolean>(false)
  const [installingPlugin, setInstallingPlugin] = useState<string>('')
  const [pricingSyncStatus, setPricingSyncStatus] = useState<PricingSyncStatus | null>(null)
  const [pricingSyncURL, setPricingSyncURL] = useState<string>('')
  const [syncingPricing, setSyncingPricing] = useState<boolean>(false)
  const [desktopClients, setDesktopClients] = useState<DesktopClient[]>([])
  const [yamlText, setYamlText] = useState<string>('')
  const [yamlLoading, setYamlLoading] = useState<boolean>(false)
  const [statusMsg, setStatusMsg] = useState<string>('')
  const [loading, setLoading] = useState<boolean>(false)
  const [autoRefresh, setAutoRefresh] = useState<boolean>(false)
  const [scopeView, setScopeView] = useState<ScopeViewMode>('summary')
  const [resettingKey, setResettingKey] = useState<string>('')
  const [usageFilters, setUsageFilters] = useState<UsageFilters>(DEFAULT_USAGE_FILTERS)
  const [requestIDInput, setRequestIDInput] = useState<string>('')
  const [usageBeforeID, setUsageBeforeID] = useState<number | null>(null)
  const [usageCursorStack, setUsageCursorStack] = useState<Array<number | null>>([])
  const [usageNextBeforeID, setUsageNextBeforeID] = useState<number | null>(null)
  const [usageLoading, setUsageLoading] = useState<boolean>(false)
  const [selectedUsage, setSelectedUsage] = useState<UsageLog | null>(null)

  const usageFiltersRef = useRef<UsageFilters>(usageFilters)
  usageFiltersRef.current = usageFilters
  const usageBeforeIDRef = useRef<number | null>(usageBeforeID)
  usageBeforeIDRef.current = usageBeforeID
  const overviewPollInFlightRef = useRef<boolean>(false)
  const usageQueryInitializedRef = useRef<boolean>(false)

  // Model discovery state
  const [fetchedModels, setFetchedModels] = useState<Array<{ id: string; display_name: string; source: string }>>([])
  const [fetchingCh, setFetchingCh] = useState<string>('')

  // Inline Upstreams editors & live probe state
  const [aisEditor, setAisEditor] = useState<AIStudioEditorState | null>(null)
  const [aisProbe, setAisProbe] = useState<ProbeBannerState | null>(null)
  const [vtxEditor, setVtxEditor] = useState<VertexEditorState | null>(null)
  const [vtxProbe, setVtxProbe] = useState<ProbeBannerState | null>(null)
  const [rowProbes, setRowProbes] = useState<Record<string, ProbeBannerState>>({})
  const [savingUpstream, setSavingUpstream] = useState<boolean>(false)
  const [upstreamFormError, setUpstreamFormError] = useState<string>('')

  // New model / token forms
  const [newModelID, setNewModelID] = useState('')
  const [newModelUpstream, setNewModelUpstream] = useState('')
  const [newTokenName, setNewTokenName] = useState('')
  const [newTokenDailyUSD, setNewTokenDailyUSD] = useState('10')
  const [newlyCreatedToken, setNewlyCreatedToken] = useState<ClientToken | null>(null)
  const [copied, setCopied] = useState<string>('')

  const clearSession = useCallback(() => {
    sessionStorage.removeItem(ADMIN_SECRET_STORAGE_KEY)
    localStorage.removeItem(ADMIN_SECRET_STORAGE_KEY)
    setAuthed(false)
    setSecret('')
    setSecretInput('')
    setCfg(null)
    setYamlText('')
    setDashboard(null)
    setPricing([])
    setUsage([])
    setLiveSessions([])
    setFilesStatus(null)
    setWasmPlugins([])
    setRegistryPlugins([])
    setDesktopClients([])
    setFetchedModels([])
    setAisEditor(null)
    setAisProbe(null)
    setVtxEditor(null)
    setVtxProbe(null)
    setRowProbes({})
    setUpstreamFormError('')
    setNewlyCreatedToken(null)
    setStatusMsg('')
    setAutoRefresh(false)
    setScopeView('summary')
    setResettingKey('')
    setUsageFilters(DEFAULT_USAGE_FILTERS)
    setRequestIDInput('')
    setUsageBeforeID(null)
    setUsageCursorStack([])
    setUsageNextBeforeID(null)
    setSelectedUsage(null)
    usageQueryInitializedRef.current = false
  }, [])

  const apiFetch = useCallback(
    async (path: string, init?: RequestInit, overrideSecret?: string) => {
      const s = overrideSecret ?? secret
      const headers = new Headers(init?.headers || {})
      if (s) headers.set('X-Admin-Secret', s)
      const res = await fetch(path, { ...init, headers })
      if (res.status === 401) {
        clearSession()
        throw new Error('Admin secret rejected (401)')
      }
      if (!res.ok) {
        const text = await res.text()
        throw new Error(text || `HTTP ${res.status}`)
      }
      return res
    },
    [secret, clearSession],
  )

  const fetchUsagePage = useCallback(
    async (filters: UsageFilters, beforeID: number | null, overrideSecret?: string) => {
      setUsageLoading(true)
      try {
        const res = await apiFetch(buildUsagePath(filters, beforeID), undefined, overrideSecret)
        const uJson = await res.json()
        setUsage(uJson.logs || [])
        setUsageNextBeforeID(
          typeof uJson.next_before_id === 'number' && uJson.next_before_id > 0 ? uJson.next_before_id : null,
        )
      } catch (err) {
        setStatusMsg(`Failed to load usage logs: ${formatErrorMessage(err)}`)
      } finally {
        setUsageLoading(false)
      }
    },
    [apiFetch],
  )

  const refreshOverview = useCallback(async () => {
    if (overviewPollInFlightRef.current) return
    overviewPollInFlightRef.current = true
    try {
      const [dRes, uRes] = await Promise.all([
        apiFetch('/api/admin/v1/dashboard'),
        apiFetch(buildUsagePath(usageFiltersRef.current, usageBeforeIDRef.current)),
      ])
      setDashboard(await dRes.json())
      const uJson = await uRes.json()
      setUsage(uJson.logs || [])
      setUsageNextBeforeID(
        typeof uJson.next_before_id === 'number' && uJson.next_before_id > 0 ? uJson.next_before_id : null,
      )
    } catch {
      // Errors during background poll are surfaced via auth handler if 401
    } finally {
      overviewPollInFlightRef.current = false
    }
  }, [apiFetch])

  const refreshAll = useCallback(
    async (overrideSecret?: string) => {
      setLoading(true)
      try {
        const [dRes, cRes, pRes, uRes, lRes, fRes, wRes, cliRes] = await Promise.all([
          apiFetch('/api/admin/v1/dashboard', undefined, overrideSecret),
          apiFetch('/api/admin/v1/config', undefined, overrideSecret),
          apiFetch('/api/admin/v1/pricing', undefined, overrideSecret),
          apiFetch(buildUsagePath(usageFiltersRef.current, usageBeforeIDRef.current), undefined, overrideSecret),
          apiFetch('/api/admin/v1/live', undefined, overrideSecret),
          apiFetch('/api/admin/v1/files', undefined, overrideSecret),
          apiFetch('/api/admin/v1/plugins', undefined, overrideSecret),
          apiFetch('/api/admin/v1/desktop/clients', undefined, overrideSecret),
        ])
        setDashboard(await dRes.json())
        setCfg(await cRes.json())
        const pJson = await pRes.json()
        setPricing(pJson.pricing || [])
        if (pJson.sync_status) setPricingSyncStatus(pJson.sync_status)
        if (typeof pJson.price_sync_url === 'string') {
          setPricingSyncURL((prev) => prev || pJson.price_sync_url)
        }
        const uJson = await uRes.json()
        setUsage(uJson.logs || [])
        setUsageNextBeforeID(
          typeof uJson.next_before_id === 'number' && uJson.next_before_id > 0 ? uJson.next_before_id : null,
        )
        const lJson = await lRes.json()
        setLiveSessions(lJson.sessions || [])
        setFilesStatus(await fRes.json())
        const wJson = await wRes.json()
        setWasmPlugins(wJson.plugins || [])
        const cliJson = await cliRes.json()
        setDesktopClients(cliJson.clients || [])
        setAuthed(true)
        setAuthError('')
        usageQueryInitializedRef.current = true
      } catch (err) {
        setAuthError(err instanceof Error ? err.message : String(err))
      } finally {
        setLoading(false)
      }
    },
    [apiFetch],
  )

  const loadYAML = useCallback(async () => {
    setYamlLoading(true)
    try {
      const res = await apiFetch('/api/admin/v1/config/yaml')
      setYamlText(await res.text())
    } catch (err) {
      setStatusMsg(`Failed to load config.yaml: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      setYamlLoading(false)
    }
  }, [apiFetch])

  useEffect(() => {
    if (secret) {
      void refreshAll(secret)
    }
  }, [secret, refreshAll])

  useEffect(() => {
    if (authed && tab === 'yaml') {
      void loadYAML()
    } else if (tab !== 'yaml') {
      setYamlText('')
    }
  }, [authed, tab, loadYAML])

  // Debounce Request ID text input into usageFilters.
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setUsageFilters((prev) => {
        if (prev.request_id === requestIDInput) return prev
        setUsageBeforeID(null)
        setUsageCursorStack([])
        return { ...prev, request_id: requestIDInput }
      })
    }, 250)
    return () => window.clearTimeout(timer)
  }, [requestIDInput])

  // Re-query usage logs whenever server-side filters or pagination cursor change.
  useEffect(() => {
    if (!authed || !usageQueryInitializedRef.current) return
    void fetchUsagePage(usageFilters, usageBeforeID)
  }, [authed, usageFilters, usageBeforeID, fetchUsagePage])

  // Optional 5-second Auto-Refresh for Overview health, scopes, and active filtered usage query.
  useEffect(() => {
    if (!authed || !autoRefresh || tab !== 'overview') return
    const intervalID = window.setInterval(() => {
      void refreshOverview()
    }, 5000)
    return () => window.clearInterval(intervalID)
  }, [authed, autoRefresh, tab, refreshOverview])

  // Close Request Inspector on Escape or when leaving Overview.
  useEffect(() => {
    if (tab !== 'overview') {
      setSelectedUsage(null)
      return
    }
    if (!selectedUsage) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setSelectedUsage(null)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [tab, selectedUsage])

  const resetHealthKey = async (uniqueKey?: string) => {
    const marker = uniqueKey || '__ALL__'
    setResettingKey(marker)
    try {
      const res = await apiFetch('/api/admin/v1/health/reset', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(uniqueKey ? { unique_key: uniqueKey } : {}),
      })
      const data = await res.json()
      setDashboard((prev) => (prev ? { ...prev, health: data.health || [] } : prev))
      setStatusMsg(uniqueKey ? `Reset health for ${uniqueKey}` : 'Cleared all dead/invalid keys')
    } catch (err) {
      setStatusMsg(`Health reset failed: ${formatErrorMessage(err)}`)
    } finally {
      setResettingKey('')
    }
  }

  const updateUsageFilter = <K extends keyof UsageFilters>(key: K, value: UsageFilters[K]) => {
    setUsageBeforeID(null)
    setUsageCursorStack([])
    setUsageFilters((prev) => ({ ...prev, [key]: value }))
  }

  const clearUsageFilters = () => {
    setRequestIDInput('')
    setUsageBeforeID(null)
    setUsageCursorStack([])
    setUsageFilters(DEFAULT_USAGE_FILTERS)
  }

  const goToNextUsagePage = () => {
    if (usageNextBeforeID === null) return
    setUsageCursorStack((prev) => [...prev, usageBeforeID])
    setUsageBeforeID(usageNextBeforeID)
  }

  const goToPrevUsagePage = () => {
    if (usageCursorStack.length === 0) return
    const prevCursor = usageCursorStack[usageCursorStack.length - 1]
    setUsageCursorStack((prev) => prev.slice(0, -1))
    setUsageBeforeID(prevCursor)
  }

  const tokenFilterOptions = useMemo(() => {
    const ids = new Set<string>()
    for (const t of cfg?.tokens || []) {
      if (t.id) ids.add(t.id)
    }
    for (const s of dashboard?.scopes || []) {
      if (s.scope_type === 'token' && s.scope_id) ids.add(s.scope_id)
    }
    for (const u of usage) {
      if (u.token_id) ids.add(u.token_id)
    }
    if (usageFilters.token_id) ids.add(usageFilters.token_id)
    return Array.from(ids).sort()
  }, [cfg, dashboard, usage, usageFilters.token_id])

  const channelFilterOptions = useMemo(() => {
    const ids = new Set<string>()
    for (const ch of cfg?.upstreams.aistudio || []) {
      if (ch.id) ids.add(ch.id)
    }
    for (const ch of cfg?.upstreams.vertex || []) {
      if (ch.id) ids.add(ch.id)
    }
    for (const s of dashboard?.scopes || []) {
      if (s.scope_type === 'channel' && s.scope_id) ids.add(s.scope_id)
    }
    for (const u of usage) {
      if (u.channel_id) ids.add(u.channel_id)
    }
    if (usageFilters.channel_id) ids.add(usageFilters.channel_id)
    return Array.from(ids).sort()
  }, [cfg, dashboard, usage, usageFilters.channel_id])

  const modelFilterOptions = useMemo(() => {
    const ids = new Set<string>()
    for (const m of cfg?.models || []) {
      if (m.id) ids.add(m.id)
    }
    for (const u of usage) {
      if (u.model) ids.add(u.model)
    }
    if (usageFilters.model) ids.add(usageFilters.model)
    return Array.from(ids).sort()
  }, [cfg, usage, usageFilters.model])

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    sessionStorage.setItem(ADMIN_SECRET_STORAGE_KEY, secretInput)
    setSecret(secretInput)
    await refreshAll(secretInput)
  }

  const copyText = (val: string) => {
    void navigator.clipboard.writeText(val)
    setCopied(val)
    setTimeout(() => setCopied(''), 1500)
  }

  const toggleModel = async (m: ModelConfig) => {
    try {
      await apiFetch('/api/admin/v1/models/upsert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...m, enabled: !m.enabled }),
      })
      setStatusMsg(`Updated model ${m.id}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Error: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const addModel = async (id: string, upstream: string) => {
    if (!id.trim()) return
    try {
      await apiFetch('/api/admin/v1/models/upsert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          id: id.trim(),
          upstream_model: (upstream || id).trim(),
          enabled: true,
        }),
      })
      setNewModelID('')
      setNewModelUpstream('')
      setStatusMsg(`Onboarded model ${id.trim()}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Error: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const fetchUpstreamModels = async (channelID: string) => {
    setFetchingCh(channelID)
    setStatusMsg('')
    try {
      const res = await apiFetch('/api/admin/v1/upstreams/fetch-models', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ channel_id: channelID }),
      })
      const data = await res.json()
      setFetchedModels(data.models || [])
      setStatusMsg(`Fetched ${(data.models || []).length} models from ${channelID}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Fetch failed: ${formatErrorMessage(err)}`)
      await refreshAll()
    } finally {
      setFetchingCh('')
    }
  }

  const openNewAIStudioEditor = () => {
    const nextIdx = (cfg?.upstreams.aistudio.length || 0) + 1
    const defaultID = nextIdx === 1 ? 'aistudio-primary' : `aistudio-pool-${nextIdx}`
    setTab('upstreams')
    setVtxEditor(null)
    setVtxProbe(null)
    setUpstreamFormError('')
    setAisProbe(null)
    setAisEditor({
      mode: 'create',
      id: defaultID,
      name: nextIdx === 1 ? 'AI Studio Primary' : `AI Studio Pool ${nextIdx}`,
      enabled: true,
      priority: '0',
      base_url: 'https://generativelanguage.googleapis.com',
      proxy_url: '',
      keys: [
        {
          id: `${defaultID}-k1`,
          api_key: '',
          project_id: '',
          tier: 'free',
          enabled: true,
          hasRedacted: false,
        },
      ],
    })
  }

  const openEditAIStudioEditor = (ch: AIStudioChannelConfig) => {
    setVtxEditor(null)
    setVtxProbe(null)
    setUpstreamFormError('')
    setAisProbe(null)
    setAisEditor({
      mode: 'edit',
      originalID: ch.id,
      baseChannel: ch,
      id: ch.id,
      name: ch.name || ch.id,
      enabled: ch.enabled,
      priority: String(ch.priority ?? 0),
      base_url: ch.base_url || 'https://generativelanguage.googleapis.com',
      proxy_url: ch.proxy_url || '',
      keys:
        ch.keys.length > 0
          ? ch.keys.map((k, idx) => ({
              id: k.id || `${ch.id}-k${idx + 1}`,
              api_key: isRedactedSecret(k.api_key) ? '' : k.api_key,
              project_id: k.project_id || '',
              tier: k.tier || (ch.priority === 0 ? 'free' : 'paid'),
              enabled: k.enabled,
              hasRedacted: k.api_key === REDACTED_SENTINEL,
            }))
          : [
              {
                id: `${ch.id}-k1`,
                api_key: '',
                project_id: '',
                tier: ch.priority === 0 ? 'free' : 'paid',
                enabled: true,
                hasRedacted: false,
              },
            ],
    })
  }

  const buildAIStudioPayload = (ed: AIStudioEditorState): AIStudioChannelConfig => {
    const channelID = ed.id.trim()
    const priorityNum = Number.parseInt(ed.priority, 10)
    const keys: AIStudioKeyConfig[] = ed.keys.map((k, idx) => {
      const trimmedKey = k.api_key.trim()
      return {
        id: k.id.trim() || `${channelID}-k${idx + 1}`,
        api_key: trimmedKey !== '' ? trimmedKey : k.hasRedacted ? REDACTED_SENTINEL : '',
        ...(k.project_id.trim() ? { project_id: k.project_id.trim() } : {}),
        tier: k.tier || (priorityNum === 0 ? 'free' : 'paid'),
        enabled: k.enabled,
      }
    })
    return {
      ...(ed.baseChannel || {}),
      id: channelID,
      name: ed.name.trim() || channelID,
      enabled: ed.enabled,
      priority: Number.isNaN(priorityNum) ? 0 : priorityNum,
      base_url: ed.base_url.trim() || 'https://generativelanguage.googleapis.com',
      proxy_url: ed.proxy_url.trim(),
      keys,
    }
  }

  const testAIStudioDraft = async () => {
    if (!aisEditor) return
    setUpstreamFormError('')
    setAisProbe({ loading: true })
    try {
      const payload = buildAIStudioPayload(aisEditor)
      const res = await apiFetch('/api/admin/v1/upstreams/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          backend: 'aistudio',
          channel_id: aisEditor.originalID || payload.id,
          aistudio: payload,
        }),
      })
      const result: UpstreamProbeResult = await res.json()
      setAisProbe({ loading: false, result })
      if (result.ok && result.models && result.models.length > 0) {
        setFetchedModels(result.models)
      }
    } catch (err) {
      setAisProbe({ loading: false, error: formatErrorMessage(err) })
    }
  }

  const saveAIStudioEditor = async () => {
    if (!aisEditor || !cfg) return
    const payload = buildAIStudioPayload(aisEditor)
    if (!payload.id) {
      setUpstreamFormError('Channel ID is required.')
      return
    }
    if (payload.keys.length === 0 || payload.keys.every((k) => !k.api_key)) {
      setUpstreamFormError('At least one API key is required.')
      return
    }
    setSavingUpstream(true)
    setUpstreamFormError('')
    try {
      const nextList =
        aisEditor.mode === 'edit'
          ? cfg.upstreams.aistudio.map((ch) => (ch.id === aisEditor.originalID ? payload : ch))
          : [...cfg.upstreams.aistudio, payload]
      await apiFetch('/api/admin/v1/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ upstreams: { aistudio: nextList } }),
      })
      setAisEditor(null)
      setAisProbe(null)
      setStatusMsg(`Saved AI Studio channel ${payload.id}`)
      await refreshAll()
    } catch (err) {
      setUpstreamFormError(formatErrorMessage(err))
    } finally {
      setSavingUpstream(false)
    }
  }

  const openNewVertexEditor = () => {
    const nextIdx = (cfg?.upstreams.vertex.length || 0) + 1
    const defaultID = nextIdx === 1 ? 'vertex-prod' : `vertex-pool-${nextIdx}`
    setTab('upstreams')
    setAisEditor(null)
    setAisProbe(null)
    setUpstreamFormError('')
    setVtxProbe(null)
    setVtxEditor({
      mode: 'create',
      id: defaultID,
      name: nextIdx === 1 ? 'Vertex Prod' : `Vertex Channel ${nextIdx}`,
      enabled: true,
      priority: '2',
      project_id: '',
      default_location: 'us-central1',
      auth_type: 'service_account',
      credentials_file: '',
      credentials_json: '',
      hasRedactedJSON: false,
      express_api_key: '',
      hasRedactedExpress: false,
      proxy_url: '',
      gcs_bucket: '',
      daily_usd: '',
      monthly_usd: '',
      max_concurrency: '',
      max_bg_concurrency: '',
    })
  }

  const openEditVertexEditor = (ch: VertexChannelConfig) => {
    setAisEditor(null)
    setAisProbe(null)
    setUpstreamFormError('')
    setVtxProbe(null)
    const normAuth =
      ch.auth_type === 'adc' || ch.auth_type === 'express' ? ch.auth_type : 'service_account'
    setVtxEditor({
      mode: 'edit',
      originalID: ch.id,
      baseChannel: ch,
      id: ch.id,
      name: ch.name || ch.id,
      enabled: ch.enabled,
      priority: String(ch.priority ?? 2),
      project_id: ch.project_id || '',
      default_location: ch.default_location || 'global',
      auth_type: normAuth,
      credentials_file: ch.credentials_file || '',
      credentials_json: isRedactedSecret(ch.credentials_json) ? '' : ch.credentials_json || '',
      hasRedactedJSON: ch.credentials_json === REDACTED_SENTINEL,
      express_api_key: isRedactedSecret(ch.express_api_key) ? '' : ch.express_api_key || '',
      hasRedactedExpress: ch.express_api_key === REDACTED_SENTINEL,
      proxy_url: ch.proxy_url || '',
      gcs_bucket: ch.gcs_bucket || '',
      daily_usd: ch.budget?.daily_usd ? String(ch.budget.daily_usd) : '',
      monthly_usd: ch.budget?.monthly_usd ? String(ch.budget.monthly_usd) : '',
      max_concurrency: ch.budget?.max_concurrency ? String(ch.budget.max_concurrency) : '',
      max_bg_concurrency: ch.budget?.max_bg_concurrency ? String(ch.budget.max_bg_concurrency) : '',
    })
  }

  const buildVertexPayload = (ed: VertexEditorState): VertexChannelConfig => {
    const channelID = ed.id.trim()
    const priorityNum = Number.parseInt(ed.priority, 10)
    const parseOptFloat = (s: string) => {
      const n = Number.parseFloat(s)
      return Number.isFinite(n) && n > 0 ? n : 0
    }
    const parseOptInt = (s: string) => {
      const n = Number.parseInt(s, 10)
      return Number.isFinite(n) && n > 0 ? n : 0
    }
    const nextBudget: ChannelBudgetConfig = {
      ...(ed.baseChannel?.budget || {}),
      daily_usd: parseOptFloat(ed.daily_usd),
      monthly_usd: parseOptFloat(ed.monthly_usd),
      max_concurrency: parseOptInt(ed.max_concurrency),
      max_bg_concurrency: parseOptInt(ed.max_bg_concurrency),
    }
    const trimmedJSON = ed.credentials_json.trim()
    const trimmedExpress = ed.express_api_key.trim()
    return {
      ...(ed.baseChannel || {}),
      id: channelID,
      name: ed.name.trim() || channelID,
      enabled: ed.enabled,
      priority: Number.isNaN(priorityNum) ? 2 : priorityNum,
      project_id: ed.project_id.trim(),
      default_location: ed.default_location.trim() || 'global',
      auth_type: ed.auth_type,
      credentials_file: ed.auth_type === 'service_account' ? ed.credentials_file.trim() : '',
      credentials_json:
        ed.auth_type === 'service_account'
          ? trimmedJSON !== ''
            ? trimmedJSON
            : ed.hasRedactedJSON
              ? REDACTED_SENTINEL
              : ''
          : '',
      express_api_key:
        ed.auth_type === 'express'
          ? trimmedExpress !== ''
            ? trimmedExpress
            : ed.hasRedactedExpress
              ? REDACTED_SENTINEL
              : ''
          : '',
      proxy_url: ed.proxy_url.trim(),
      gcs_bucket: ed.gcs_bucket.trim(),
      budget: nextBudget,
    }
  }

  const testVertexDraft = async () => {
    if (!vtxEditor) return
    setUpstreamFormError('')
    setVtxProbe({ loading: true })
    try {
      const payload = buildVertexPayload(vtxEditor)
      const res = await apiFetch('/api/admin/v1/upstreams/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          backend: 'vertex',
          channel_id: vtxEditor.originalID || payload.id,
          vertex: payload,
        }),
      })
      const result: UpstreamProbeResult = await res.json()
      setVtxProbe({ loading: false, result })
    } catch (err) {
      setVtxProbe({ loading: false, error: formatErrorMessage(err) })
    }
  }

  const saveVertexEditor = async () => {
    if (!vtxEditor || !cfg) return
    const payload = buildVertexPayload(vtxEditor)
    if (!payload.id) {
      setUpstreamFormError('Channel ID is required.')
      return
    }
    if (payload.auth_type !== 'express' && !payload.project_id) {
      setUpstreamFormError('GCP Project ID is required for service_account and adc auth.')
      return
    }
    setSavingUpstream(true)
    setUpstreamFormError('')
    try {
      const nextList =
        vtxEditor.mode === 'edit'
          ? cfg.upstreams.vertex.map((ch) => (ch.id === vtxEditor.originalID ? payload : ch))
          : [...cfg.upstreams.vertex, payload]
      await apiFetch('/api/admin/v1/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ upstreams: { vertex: nextList } }),
      })
      setVtxEditor(null)
      setVtxProbe(null)
      setStatusMsg(`Saved Vertex AI channel ${payload.id}`)
      await refreshAll()
    } catch (err) {
      setUpstreamFormError(formatErrorMessage(err))
    } finally {
      setSavingUpstream(false)
    }
  }

  const testSavedChannel = async (backend: 'aistudio' | 'vertex', channelID: string) => {
    setRowProbes((prev) => ({ ...prev, [channelID]: { loading: true } }))
    try {
      const res = await apiFetch('/api/admin/v1/upstreams/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ backend, channel_id: channelID }),
      })
      const result: UpstreamProbeResult = await res.json()
      setRowProbes((prev) => ({ ...prev, [channelID]: { loading: false, result } }))
      setStatusMsg(result.ok ? result.message || `Verified ${channelID}` : `Probe failed for ${channelID}: ${result.error || 'error'}`)
      await refreshAll()
    } catch (err) {
      const msg = formatErrorMessage(err)
      setRowProbes((prev) => ({ ...prev, [channelID]: { loading: false, error: msg } }))
      setStatusMsg(`Probe failed: ${msg}`)
    }
  }

  const toggleUpstreamEnabled = async (backend: 'aistudio' | 'vertex', channelID: string) => {
    if (!cfg) return
    setSavingUpstream(true)
    try {
      if (backend === 'aistudio') {
        const nextList = cfg.upstreams.aistudio.map((ch) =>
          ch.id === channelID ? { ...ch, enabled: !ch.enabled } : ch,
        )
        await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { aistudio: nextList } }),
        })
      } else {
        const nextList = cfg.upstreams.vertex.map((ch) =>
          ch.id === channelID ? { ...ch, enabled: !ch.enabled } : ch,
        )
        await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { vertex: nextList } }),
        })
      }
      setStatusMsg(`Updated channel ${channelID}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Update failed: ${formatErrorMessage(err)}`)
    } finally {
      setSavingUpstream(false)
    }
  }

  const deleteUpstreamChannel = async (backend: 'aistudio' | 'vertex', channelID: string) => {
    if (!cfg) return
    setSavingUpstream(true)
    try {
      if (backend === 'aistudio') {
        const nextList = cfg.upstreams.aistudio.filter((ch) => ch.id !== channelID)
        await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { aistudio: nextList } }),
        })
        if (aisEditor?.originalID === channelID) {
          setAisEditor(null)
          setAisProbe(null)
        }
      } else {
        const nextList = cfg.upstreams.vertex.filter((ch) => ch.id !== channelID)
        await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { vertex: nextList } }),
        })
        if (vtxEditor?.originalID === channelID) {
          setVtxEditor(null)
          setVtxProbe(null)
        }
      }
      setStatusMsg(`Deleted channel ${channelID}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Delete failed: ${formatErrorMessage(err)}`)
    } finally {
      setSavingUpstream(false)
    }
  }

  const channelVerificationBadge = (backend: 'aistudio' | 'vertex', channelID: string, enabled: boolean) => {
    if (!enabled) {
      return { label: 'DISABLED', color: 'text-slate-500' }
    }
    const entries = (dashboard?.health || []).filter(
      (h) => h.backend_family === backend && h.channel_id === channelID,
    )
    if (entries.some((e) => e.state === 'healthy')) {
      return { label: 'VERIFIED', color: 'text-teal-700' }
    }
    if (entries.some((e) => e.state === 'invalid' || e.state === 'dead')) {
      return { label: 'INVALID', color: 'text-red-700' }
    }
    if (entries.some((e) => e.state === 'rpm_cooldown' || e.state === 'rpd_sleep')) {
      return { label: 'COOLDOWN', color: 'text-amber-700' }
    }
    return { label: 'UNVERIFIED', color: 'text-slate-600' }
  }

  const createToken = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const res = await apiFetch('/api/admin/v1/tokens', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: newTokenName || 'API Token',
          budget: { daily_usd: parseFloat(newTokenDailyUSD) || 0, max_concurrency: 10, max_bg_concurrency: 2 },
        }),
      })
      const created: ClientToken = await res.json()
      setNewlyCreatedToken(created)
      setNewTokenName('')
      setStatusMsg('Issued new downstream API token (copy now — shown once)')
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Error: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const deleteToken = async (id: string) => {
    try {
      await apiFetch(`/api/admin/v1/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setStatusMsg(`Revoked token ${id}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Error: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const reloadPlugins = async () => {
    try {
      await apiFetch('/api/admin/v1/plugins/reload', { method: 'POST' })
      setStatusMsg('Hot-reloaded WASM plugins')
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Plugin reload failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const fetchPluginRegistry = async () => {
    setLoadingRegistry(true)
    try {
      const res = await apiFetch('/api/admin/v1/plugins/registry')
      const data = await res.json()
      setRegistryPlugins(data.plugins || [])
      setStatusMsg(`Loaded ${(data.plugins || []).length} plugins from registry`)
    } catch (err) {
      setStatusMsg(`Registry fetch failed: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      setLoadingRegistry(false)
    }
  }

  const installRegistryPlugin = async (rp: RegistryPlugin) => {
    setInstallingPlugin(rp.id)
    try {
      await apiFetch('/api/admin/v1/plugins/install', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          id: rp.id,
          name: rp.name,
          wasm_url: rp.wasm_url,
          sha256: rp.sha256,
          hooks: rp.hooks,
          allow_http: rp.allow_http,
          allowed_hosts: rp.allowed_hosts,
        }),
      })
      setStatusMsg(`Installed & SHA-256 verified ${rp.id}.wasm`)
      await refreshAll()
      await fetchPluginRegistry()
    } catch (err) {
      setStatusMsg(`Install failed: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      setInstallingPlugin('')
    }
  }

  const togglePluginEnabled = async (p: WASMPlugin) => {
    const id = p.file.replace(/\.wasm$/i, '')
    try {
      await apiFetch('/api/admin/v1/plugins/toggle', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: id, enabled: !p.enabled }),
      })
      setStatusMsg(`${!p.enabled ? 'Enabled' : 'Disabled'} plugin ${p.name}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Toggle failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const uninstallPlugin = async (p: WASMPlugin) => {
    const id = p.file.replace(/\.wasm$/i, '')
    try {
      await apiFetch(`/api/admin/v1/plugins/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setStatusMsg(`Removed plugin ${p.name}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Uninstall failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const syncRemotePricing = async () => {
    setSyncingPricing(true)
    try {
      const res = await apiFetch('/api/admin/v1/pricing/sync', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url: pricingSyncURL }),
      })
      const data = await res.json()
      setStatusMsg(`Synced ${data.synced ?? 0} official pricing specs`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Pricing sync failed: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      setSyncingPricing(false)
    }
  }

  const injectClientTool = async (toolID: string) => {
    const firstTokenID = cfg?.tokens.find((t) => t.enabled)?.id
    try {
      await apiFetch('/api/admin/v1/desktop/inject', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          tool_id: toolID,
          base_url: window.location.origin,
          ...(firstTokenID ? { token_id: firstTokenID } : {}),
        }),
      })
      setStatusMsg(`Injected GemMux config into ${toolID} (backup saved)`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Inject failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const restoreClientTool = async (toolID: string) => {
    try {
      await apiFetch('/api/admin/v1/desktop/restore', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tool_id: toolID }),
      })
      setStatusMsg(`Restored original backup for ${toolID}`)
      await refreshAll()
    } catch (err) {
      setStatusMsg(`Restore failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  const saveYAML = async () => {
    try {
      await apiFetch('/api/admin/v1/config/yaml', {
        method: 'PUT',
        headers: { 'Content-Type': 'text/yaml' },
        body: yamlText,
      })
      setStatusMsg('Saved & hot-reloaded config.yaml')
      await refreshAll()
      await loadYAML()
    } catch (err) {
      setStatusMsg(`YAML validation error: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  if (!authed) {
    return (
      <div className="min-h-screen bg-white flex items-center justify-center p-6">
        <form onSubmit={handleLogin} className="w-full max-w-md border-t-2 border-slate-900 pt-8">
          <div className="flex items-center gap-2.5 text-xs font-mono uppercase tracking-wider text-blue-700 mb-3">
            <img src="/logo-light.svg" alt="GemMux" className="w-6 h-6" />
            <Lock className="w-3.5 h-3.5" />
            GemMux Control Plane
          </div>
          <h1 className="text-3xl font-bold tracking-tight text-slate-900 mb-2">Admin Authentication</h1>
          <p className="text-sm text-slate-600 mb-6">
            Enter the <code className="font-mono text-slate-900">server.admin_secret</code> defined in{' '}
            <code className="font-mono text-slate-900">config.yaml</code>.
          </p>
          <input
            type="password"
            value={secretInput}
            onChange={(e) => setSecretInput(e.target.value)}
            placeholder="gemmux-change-me"
            className="w-full border border-slate-300 px-3 py-2.5 font-mono text-sm focus:border-blue-600 focus:outline-none mb-3"
          />
          {authError && <div className="text-xs font-mono text-red-700 mb-3">{authError}</div>}
          <button
            type="submit"
            className="w-full bg-slate-900 text-white py-2.5 text-sm font-semibold hover:bg-blue-700 transition-colors cursor-pointer"
          >
            Unlock Console
          </button>
        </form>
      </div>
    )
  }

  const channelScopes = (dashboard?.scopes || [])
    .filter((s) => s.scope_type === 'channel')
    .sort((a, b) => a.scope_id.localeCompare(b.scope_id))
  const tokenScopes = (dashboard?.scopes || [])
    .filter((s) => s.scope_type === 'token')
    .sort((a, b) => a.scope_id.localeCompare(b.scope_id))

  const summarizeScopes = (list: ScopeStats[]) => ({
    daily: list.reduce((acc, s) => acc + s.daily_spent_usd, 0),
    monthly: list.reduce((acc, s) => acc + s.monthly_spent_usd, 0),
    total: list.reduce((acc, s) => acc + s.total_spent_usd, 0),
    deposit: list.reduce((acc, s) => acc + s.inflight_deposit_usd, 0),
    sync: list.reduce((acc, s) => acc + s.inflight_concurrency, 0),
    bg: list.reduce((acc, s) => acc + s.inflight_bg_concurrency, 0),
  })

  const channelTotals = summarizeScopes(channelScopes)
  const tokenTotals = summarizeScopes(tokenScopes)
  const totalDailyUSD = channelTotals.daily
  const totalDepositUSD = channelTotals.deposit
  const totalInflight = channelTotals.sync + channelTotals.bg
  const deadKeyCount = (dashboard?.health || []).filter((h) => h.state === 'dead' || h.state === 'invalid').length
  const hasActiveUsageFilters =
    Boolean(usageFilters.request_id.trim()) ||
    Boolean(usageFilters.token_id) ||
    Boolean(usageFilters.channel_id) ||
    Boolean(usageFilters.model) ||
    Boolean(usageFilters.status_code) ||
    usageFilters.limit !== DEFAULT_USAGE_FILTERS.limit

  const tabs: Array<{ id: Tab; label: string; icon: React.ReactNode }> = [
    { id: 'overview', label: 'Overview', icon: <Activity className="w-4 h-4" /> },
    { id: 'livefiles', label: 'Live & Files', icon: <Radio className="w-4 h-4" /> },
    { id: 'upstreams', label: 'Upstreams', icon: <Server className="w-4 h-4" /> },
    { id: 'models', label: 'Models & Pricing', icon: <Layers className="w-4 h-4" /> },
    { id: 'tokens', label: 'Client Tokens', icon: <KeyRound className="w-4 h-4" /> },
    { id: 'plugins', label: 'Plugins & CLI', icon: <Cpu className="w-4 h-4" /> },
    { id: 'yaml', label: 'config.yaml', icon: <FileCode2 className="w-4 h-4" /> },
  ]

  const origin = window.location.origin

  return (
    <div className="min-h-screen bg-white text-slate-900">
      <header className="border-b-2 border-slate-900 px-6 lg:px-12 py-5 flex flex-wrap items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-3">
            <img src="/logo-light.svg" alt="GemMux" className="w-8 h-8" />
            <h1 className="text-2xl font-bold tracking-tight">GemMux</h1>
            <span className="font-mono text-xs px-2 py-0.5 border border-slate-300 text-slate-600">
              AI Studio · Vertex AI Gateway
            </span>
          </div>
          <p className="text-xs font-mono text-slate-500 mt-1">
            Base URL: <span className="text-slate-900">{origin}</span> (Fast-Path + Multi-Protocol + Hard Deposit Cap)
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2.5">
          {statusMsg && (
            <span className="text-xs font-mono text-teal-800 border-l-2 border-teal-600 pl-2.5">{statusMsg}</span>
          )}
          <button
            type="button"
            aria-pressed={autoRefresh}
            onClick={() => setAutoRefresh((v) => !v)}
            className={`inline-flex items-center gap-1.5 border px-3 py-1.5 text-xs font-mono transition-colors cursor-pointer ${
              autoRefresh
                ? 'border-blue-700 bg-blue-50/70 text-blue-800 hover:bg-blue-50'
                : 'border-slate-300 bg-white text-slate-600 hover:text-slate-900 hover:border-slate-900'
            }`}
          >
            <span className={`w-1.5 h-1.5 rounded-full ${autoRefresh ? 'bg-blue-700' : 'bg-slate-400'}`} />
            {autoRefresh ? 'Auto-Refresh: 5s' : 'Auto-Refresh: Off'}
          </button>
          <button
            onClick={() => void refreshAll()}
            disabled={loading}
            className="inline-flex items-center gap-1.5 border border-slate-300 px-3 py-1.5 text-xs font-mono hover:border-slate-900 cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            Refresh
          </button>
          <button
            onClick={clearSession}
            className="border border-slate-300 px-3 py-1.5 text-xs font-mono text-slate-600 hover:text-slate-900 hover:border-slate-900 cursor-pointer"
          >
            Sign Out
          </button>
        </div>
      </header>

      <nav className="border-b border-slate-300 px-6 lg:px-12 flex gap-6 overflow-x-auto">
        {tabs.map((t) => (
          <button
            key={t.id}
            onClick={() => setTab(t.id)}
            className={`inline-flex items-center gap-2 py-3.5 text-sm font-medium border-b-2 transition-colors cursor-pointer whitespace-nowrap ${
              tab === t.id
                ? 'border-blue-600 text-blue-800'
                : 'border-transparent text-slate-600 hover:text-slate-900'
            }`}
          >
            {t.icon}
            {t.label}
          </button>
        ))}
      </nav>

      <main className="px-6 lg:px-12 py-8 max-w-7xl">
        {tab === 'overview' && dashboard && (
          <div className="space-y-10">
            <section className="grid grid-cols-2 lg:grid-cols-4 gap-6 border-b border-slate-300 pb-8">
              <MetricBox label="Daily Settled Spend" value={`$${totalDailyUSD.toFixed(4)}`} accent="text-blue-800" />
              <MetricBox
                label="Inflight Deposit Held"
                value={`$${totalDepositUSD.toFixed(2)}`}
                note={`${totalInflight} active sync/bg slots`}
                accent="text-teal-800"
              />
              <MetricBox
                label="Onboarded Models"
                value={`${dashboard.summary.enabled_models} / ${dashboard.summary.total_models}`}
                note="Allowlist enforced"
              />
              <MetricBox
                label="Upstream Pools"
                value={`${dashboard.summary.aistudio_channels} AIS · ${dashboard.summary.vertex_channels} VTX`}
                note={`${dashboard.summary.active_tokens} active client tokens`}
              />
            </section>

            <section aria-label="Scope Budgets" className="space-y-3">
              <div className="flex items-center justify-between border-b border-slate-200">
                <div className="flex items-center gap-5 text-xs font-medium">
                  <span className="text-[11px] font-mono font-semibold uppercase tracking-wider text-slate-500 mr-1">
                    Scope Budgets
                  </span>
                  <button
                    type="button"
                    aria-current={scopeView === 'summary' ? 'true' : undefined}
                    onClick={() => setScopeView('summary')}
                    className={`py-2 border-b-2 transition-colors cursor-pointer ${
                      scopeView === 'summary'
                        ? 'border-blue-700 text-blue-700 font-semibold'
                        : 'border-transparent text-slate-500 hover:text-slate-900'
                    }`}
                  >
                    Summary
                  </button>
                  <span className="text-slate-300">|</span>
                  <button
                    type="button"
                    aria-current={scopeView === 'channel' ? 'true' : undefined}
                    onClick={() => setScopeView('channel')}
                    className={`py-2 border-b-2 transition-colors cursor-pointer ${
                      scopeView === 'channel'
                        ? 'border-blue-700 text-blue-700 font-semibold'
                        : 'border-transparent text-slate-500 hover:text-slate-900'
                    }`}
                  >
                    By Channel ({channelScopes.length})
                  </button>
                  <span className="text-slate-300">|</span>
                  <button
                    type="button"
                    aria-current={scopeView === 'token' ? 'true' : undefined}
                    onClick={() => setScopeView('token')}
                    className={`py-2 border-b-2 transition-colors cursor-pointer ${
                      scopeView === 'token'
                        ? 'border-blue-700 text-blue-700 font-semibold'
                        : 'border-transparent text-slate-500 hover:text-slate-900'
                    }`}
                  >
                    By Token ({tokenScopes.length})
                  </button>
                </div>
              </div>

              <div className="overflow-x-auto border border-slate-200">
                <table className="w-full text-left border-collapse text-xs">
                  <thead>
                    <tr className="border-b border-slate-200 bg-slate-50/70 font-mono text-slate-600 font-semibold">
                      <th className="py-2 px-4">Scope</th>
                      <th className="py-2 px-4 text-right">Daily Spend</th>
                      <th className="py-2 px-4 text-right">Monthly Spend</th>
                      <th className="py-2 px-4 text-right">Total Spend</th>
                      <th className="py-2 px-4 text-right">Inflight Deposit</th>
                      <th className="py-2 px-4 text-right">Sync / BG Slots</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-200 font-mono">
                    {scopeView === 'summary' ? (
                      <>
                        <tr className="hover:bg-slate-50/60">
                          <td className="py-2 px-4 font-medium text-slate-900">
                            All Channels <span className="text-slate-400">({channelScopes.length})</span>
                          </td>
                          <td className="py-2 px-4 text-right text-slate-800">${channelTotals.daily.toFixed(4)}</td>
                          <td className="py-2 px-4 text-right text-slate-800">${channelTotals.monthly.toFixed(4)}</td>
                          <td className="py-2 px-4 text-right text-slate-900 font-semibold">
                            ${channelTotals.total.toFixed(4)}
                          </td>
                          <td className="py-2 px-4 text-right text-teal-700">${channelTotals.deposit.toFixed(2)}</td>
                          <td className="py-2 px-4 text-right text-slate-600">
                            {channelTotals.sync} / {channelTotals.bg}
                          </td>
                        </tr>
                        <tr className="hover:bg-slate-50/60">
                          <td className="py-2 px-4 font-medium text-slate-900">
                            All Tokens <span className="text-slate-400">({tokenScopes.length})</span>
                          </td>
                          <td className="py-2 px-4 text-right text-slate-800">${tokenTotals.daily.toFixed(4)}</td>
                          <td className="py-2 px-4 text-right text-slate-800">${tokenTotals.monthly.toFixed(4)}</td>
                          <td className="py-2 px-4 text-right text-slate-900 font-semibold">
                            ${tokenTotals.total.toFixed(4)}
                          </td>
                          <td className="py-2 px-4 text-right text-teal-700">${tokenTotals.deposit.toFixed(2)}</td>
                          <td className="py-2 px-4 text-right text-slate-600">
                            {tokenTotals.sync} / {tokenTotals.bg}
                          </td>
                        </tr>
                      </>
                    ) : (scopeView === 'channel' ? channelScopes : tokenScopes).length === 0 ? (
                      <tr>
                        <td colSpan={6} className="py-3 px-4 text-slate-500">
                          No {scopeView} spend or concurrency recorded yet.
                        </td>
                      </tr>
                    ) : (
                      (scopeView === 'channel' ? channelScopes : tokenScopes).map((s) => (
                        <tr key={`${s.scope_type}:${s.scope_id}`} className="hover:bg-slate-50/60">
                          <td className="py-2 px-4 font-medium text-slate-900">{s.scope_id}</td>
                          <td className="py-2 px-4 text-right text-slate-800">${s.daily_spent_usd.toFixed(4)}</td>
                          <td className="py-2 px-4 text-right text-slate-800">${s.monthly_spent_usd.toFixed(4)}</td>
                          <td className="py-2 px-4 text-right text-slate-900 font-semibold">
                            ${s.total_spent_usd.toFixed(4)}
                          </td>
                          <td className="py-2 px-4 text-right text-teal-700">${s.inflight_deposit_usd.toFixed(2)}</td>
                          <td className="py-2 px-4 text-right text-slate-600">
                            {s.inflight_concurrency} / {s.inflight_bg_concurrency}
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </section>

            <section>
              <div className="flex flex-wrap items-center justify-between gap-3 mb-3">
                <h2 className="text-lg font-bold flex items-center gap-2">
                  <ShieldAlert className="w-4 h-4 text-blue-700" />
                  Passive Key Pool Health
                </h2>
                <button
                  type="button"
                  disabled={deadKeyCount === 0 || resettingKey !== ''}
                  onClick={() => void resetHealthKey()}
                  className="px-3 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-700 hover:border-slate-900 hover:text-slate-900 transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
                >
                  {resettingKey === '__ALL__' ? 'Resetting…' : `Reset All Dead${deadKeyCount > 0 ? ` (${deadKeyCount})` : ''}`}
                </button>
              </div>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Backend</th>
                      <th className="py-2.5 pr-4">Channel</th>
                      <th className="py-2.5 pr-4">Key ID</th>
                      <th className="py-2.5 pr-4">State</th>
                      <th className="py-2.5 pr-4">Detail / Cooldown Until</th>
                      <th className="py-2.5 pr-4 text-right">Errors</th>
                      <th className="py-2.5 text-right">Action</th>
                    </tr>
                  </thead>
                  <tbody>
                    {dashboard.health.length === 0 ? (
                      <tr>
                        <td colSpan={7} className="py-5">
                          <div className="flex flex-wrap items-center justify-between gap-4">
                            <span className="text-slate-600 font-mono text-xs">
                              No upstream credentials configured yet. Add an AI Studio or Vertex AI channel to begin routing.
                            </span>
                            <div className="flex flex-wrap items-center gap-2">
                              <button
                                type="button"
                                onClick={openNewAIStudioEditor}
                                className="inline-flex items-center gap-1.5 bg-slate-900 text-white px-3 py-1.5 text-xs font-mono hover:bg-blue-700 transition-colors cursor-pointer"
                              >
                                <Plus className="w-3.5 h-3.5" /> Add AI Studio Channel
                              </button>
                              <button
                                type="button"
                                onClick={openNewVertexEditor}
                                className="inline-flex items-center gap-1.5 border border-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white transition-colors cursor-pointer"
                              >
                                <Plus className="w-3.5 h-3.5" /> Add Vertex AI Channel
                              </button>
                            </div>
                          </div>
                        </td>
                      </tr>
                    ) : (
                      dashboard.health.map((h) => {
                        const isDeadOrInvalid = h.state === 'dead' || h.state === 'invalid'
                        const isCooledDown = h.state === 'rpm_cooldown' || h.state === 'rpd_sleep'
                        const isBusy = resettingKey === h.unique_key
                        return (
                          <tr key={h.unique_key} className="border-b border-slate-200 last:border-0 hover:bg-slate-50/60">
                            <td className="py-2.5 pr-4 font-mono text-xs uppercase">{h.backend_family}</td>
                            <td className="py-2.5 pr-4 font-mono text-xs">{h.channel_id}</td>
                            <td className="py-2.5 pr-4 font-mono text-xs">{h.key_id}</td>
                            <td className="py-2.5 pr-4">
                              <span
                                className={`font-mono text-xs font-semibold ${
                                  h.state === 'healthy'
                                    ? 'text-teal-700'
                                    : h.state === 'unverified'
                                      ? 'text-slate-500'
                                      : isDeadOrInvalid
                                        ? 'text-red-700'
                                        : 'text-amber-700'
                                }`}
                              >
                                {h.state}
                              </span>
                            </td>
                            <td className="py-2.5 pr-4 font-mono text-xs text-slate-600">
                              {h.reason || (h.state === 'healthy' ? 'Ready' : h.state === 'unverified' ? 'Not yet tested' : 'Needs attention')}{' '}
                              {h.cooldown_until ? `(${h.cooldown_until.replace('T', ' ').slice(0, 19)} UTC)` : ''}
                            </td>
                            <td className="py-2.5 pr-4 font-mono text-xs text-right text-slate-700">
                              {h.error_streak ?? 0}
                            </td>
                            <td className="py-2.5 text-right">
                              {isDeadOrInvalid ? (
                                <button
                                  type="button"
                                  disabled={resettingKey !== ''}
                                  onClick={() => void resetHealthKey(h.unique_key)}
                                  className="px-2 py-0.5 text-[11px] font-mono whitespace-nowrap text-red-700 border border-red-300 bg-white hover:bg-red-50 transition-colors cursor-pointer disabled:opacity-50"
                                >
                                  {isBusy ? 'Resetting…' : 'Reset Key'}
                                </button>
                              ) : isCooledDown ? (
                                <button
                                  type="button"
                                  disabled={resettingKey !== ''}
                                  onClick={() => void resetHealthKey(h.unique_key)}
                                  className="px-2 py-0.5 text-[11px] font-mono whitespace-nowrap text-slate-700 border border-slate-300 bg-white hover:bg-slate-50 hover:border-slate-900 transition-colors cursor-pointer disabled:opacity-50"
                                >
                                  {isBusy ? 'Clearing…' : 'Clear Cooldown'}
                                </button>
                              ) : (
                                <span className="font-mono text-xs text-slate-400">—</span>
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

            <section className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-lg font-bold flex items-center gap-2">
                  <Database className="w-4 h-4 text-teal-700" />
                  Settled Usage Ledger (SQLite WAL)
                </h2>
                <span className="font-mono text-xs text-slate-500">
                  {usageLoading ? 'Loading…' : `Showing ${usage.length} row${usage.length === 1 ? '' : 's'} · Click row to inspect`}
                </span>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 p-2.5 border border-slate-200 bg-slate-50/50 text-xs">
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    type="text"
                    aria-label="Search Request ID"
                    value={requestIDInput}
                    onChange={(e) => setRequestIDInput(e.target.value)}
                    placeholder="Search Request ID..."
                    className="w-44 px-2.5 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-800 placeholder-slate-400 focus:border-blue-700 focus:outline-none"
                  />
                  <select
                    aria-label="Filter by Token"
                    value={usageFilters.token_id}
                    onChange={(e) => updateUsageFilter('token_id', e.target.value)}
                    className="px-2.5 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-700 focus:border-blue-700 focus:outline-none"
                  >
                    <option value="">Token: All</option>
                    {tokenFilterOptions.map((id) => (
                      <option key={id} value={id}>
                        {id}
                      </option>
                    ))}
                  </select>
                  <select
                    aria-label="Filter by Channel"
                    value={usageFilters.channel_id}
                    onChange={(e) => updateUsageFilter('channel_id', e.target.value)}
                    className="px-2.5 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-700 focus:border-blue-700 focus:outline-none"
                  >
                    <option value="">Channel: All</option>
                    {channelFilterOptions.map((id) => (
                      <option key={id} value={id}>
                        {id}
                      </option>
                    ))}
                  </select>
                  <select
                    aria-label="Filter by Model"
                    value={usageFilters.model}
                    onChange={(e) => updateUsageFilter('model', e.target.value)}
                    className="px-2.5 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-700 focus:border-blue-700 focus:outline-none"
                  >
                    <option value="">Model: All</option>
                    {modelFilterOptions.map((id) => (
                      <option key={id} value={id}>
                        {id}
                      </option>
                    ))}
                  </select>
                  <select
                    aria-label="Filter by Status"
                    value={usageFilters.status_code}
                    onChange={(e) => updateUsageFilter('status_code', e.target.value)}
                    className="px-2.5 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-700 focus:border-blue-700 focus:outline-none"
                  >
                    <option value="">Status: All</option>
                    <option value="200">200 OK</option>
                    <option value="400">400 Bad Request</option>
                    <option value="401">401 Unauthorized</option>
                    <option value="403">403 Forbidden</option>
                    <option value="429">429 Rate Limit</option>
                    <option value="500">500 Internal Error</option>
                    <option value="502">502 Bad Gateway</option>
                    <option value="503">503 Unavailable</option>
                  </select>
                  <select
                    aria-label="Page Size"
                    value={usageFilters.limit}
                    onChange={(e) => updateUsageFilter('limit', Number(e.target.value))}
                    className="px-2 py-1 text-xs font-mono border border-slate-300 bg-white text-slate-700 focus:border-blue-700 focus:outline-none"
                  >
                    <option value={25}>25 / page</option>
                    <option value={50}>50 / page</option>
                    <option value={100}>100 / page</option>
                    <option value={250}>250 / page</option>
                    <option value={500}>500 / page</option>
                  </select>
                  {hasActiveUsageFilters && (
                    <button
                      type="button"
                      onClick={clearUsageFilters}
                      className="px-2 py-1 text-xs font-mono text-slate-600 hover:text-slate-900 border border-slate-300 bg-white hover:border-slate-900 cursor-pointer"
                    >
                      Clear
                    </button>
                  )}
                </div>

                <div className="flex items-center gap-1.5 font-mono">
                  <span className="text-[11px] text-slate-500 mr-1">Page {usageCursorStack.length + 1}</span>
                  <button
                    type="button"
                    disabled={usageCursorStack.length === 0 || usageLoading}
                    onClick={goToPrevUsagePage}
                    className="px-2.5 py-1 text-xs border border-slate-300 bg-white text-slate-700 hover:border-slate-900 cursor-pointer disabled:text-slate-400 disabled:border-slate-200 disabled:cursor-not-allowed"
                  >
                    Prev
                  </button>
                  <button
                    type="button"
                    disabled={usageNextBeforeID === null || usageLoading}
                    onClick={goToNextUsagePage}
                    className="px-2.5 py-1 text-xs border border-slate-300 bg-white text-slate-700 hover:border-slate-900 cursor-pointer disabled:text-slate-400 disabled:border-slate-200 disabled:cursor-not-allowed"
                  >
                    Next
                  </button>
                </div>
              </div>

              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Time (UTC)</th>
                      <th className="py-2.5 pr-4">Token</th>
                      <th className="py-2.5 pr-4">Channel</th>
                      <th className="py-2.5 pr-4">Model</th>
                      <th className="py-2.5 pr-4 text-right">In / Cache / Out</th>
                      <th className="py-2.5 pr-4 text-right">Cost (USD)</th>
                      <th className="py-2.5 text-right">Latency</th>
                    </tr>
                  </thead>
                  <tbody>
                    {usage.length === 0 ? (
                      <tr>
                        <td colSpan={7} className="py-4 text-slate-500 font-mono text-xs">
                          {hasActiveUsageFilters ? 'No settled requests match the active filters.' : 'No requests settled yet.'}
                        </td>
                      </tr>
                    ) : (
                      usage.map((u) => {
                        const isSelected = selectedUsage?.id === u.id
                        return (
                          <tr
                            key={u.id}
                            aria-selected={isSelected}
                            onClick={() => setSelectedUsage(u)}
                            className={`border-b border-slate-200 last:border-0 font-mono text-xs cursor-pointer transition-colors ${
                              isSelected
                                ? 'bg-blue-50/70 border-l-2 border-l-blue-700'
                                : 'hover:bg-slate-50/70'
                            }`}
                          >
                            <td className={`py-2 pr-4 ${isSelected ? 'pl-2 text-blue-800 font-semibold' : 'text-slate-600'}`}>
                              {u.created_at.replace('T', ' ').slice(0, 19)}
                            </td>
                            <td className={`py-2 pr-4 ${isSelected ? 'text-slate-900 font-semibold' : ''}`}>{u.token_id}</td>
                            <td className="py-2 pr-4">
                              {u.channel_id} <span className="text-slate-400">({u.backend_family})</span>
                            </td>
                            <td className={`py-2 pr-4 text-blue-800 ${isSelected ? 'font-semibold' : ''}`}>{u.model}</td>
                            <td className="py-2 pr-4 text-right">
                              {u.prompt_tokens.toLocaleString()} / {u.cached_tokens.toLocaleString()} /{' '}
                              {(u.output_tokens + u.thinking_tokens).toLocaleString()}
                            </td>
                            <td className={`py-2 pr-4 text-right font-semibold ${isSelected ? 'text-blue-800' : 'text-slate-900'}`}>
                              ${(u.cost_micro_usd / 1_000_000).toFixed(6)}
                            </td>
                            <td className="py-2 text-right text-slate-600">{u.latency_ms.toLocaleString()} ms</td>
                          </tr>
                        )
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </section>

            {selectedUsage && (
              <aside
                aria-label="Request Inspector"
                className="fixed top-0 right-0 h-full w-[420px] max-w-full bg-white border-l-2 border-slate-900 z-30 flex flex-col justify-between"
              >
                <div className="flex-1 overflow-y-auto">
                  <div className="px-6 py-4 border-b border-slate-200 flex items-center justify-between sticky top-0 bg-white">
                    <h3 className="text-sm font-bold tracking-tight text-slate-900">Request Inspector</h3>
                    <button
                      type="button"
                      aria-label="Close Inspector"
                      onClick={() => setSelectedUsage(null)}
                      className="text-xs font-mono text-slate-500 hover:text-slate-900 border border-slate-300 px-2 py-0.5 cursor-pointer"
                    >
                      ESC
                    </button>
                  </div>
                  <div className="px-6 py-3 divide-y divide-slate-200 text-xs font-mono">
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Request ID</span>
                      <div className="flex items-center gap-2 min-w-0">
                        <span className="text-slate-900 font-semibold truncate">{selectedUsage.request_id || '—'}</span>
                        {selectedUsage.request_id && (
                          <button
                            type="button"
                            onClick={() => copyText(selectedUsage.request_id)}
                            className="px-1.5 py-0.5 text-[11px] font-sans border border-slate-300 text-slate-700 hover:bg-slate-50 cursor-pointer shrink-0"
                          >
                            {copied === selectedUsage.request_id ? 'Copied' : 'Copy'}
                          </button>
                        )}
                      </div>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Log ID</span>
                      <span className="text-slate-900">#{selectedUsage.id}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Time (UTC)</span>
                      <span className="text-slate-900">{selectedUsage.created_at.replace('T', ' ').slice(0, 19)}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Status</span>
                      <span
                        className={`font-semibold ${
                          selectedUsage.status_code >= 200 && selectedUsage.status_code < 300
                            ? 'text-teal-700'
                            : selectedUsage.status_code >= 400 && selectedUsage.status_code < 500
                              ? 'text-amber-700'
                              : 'text-red-700'
                        }`}
                      >
                        {formatStatusLabel(selectedUsage.status_code)}
                      </span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Token</span>
                      <span className="text-slate-900">{selectedUsage.token_id || '—'}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Channel</span>
                      <span className="text-slate-900">{selectedUsage.channel_id || '—'}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Backend Family</span>
                      <span className="text-slate-900 uppercase">{selectedUsage.backend_family || '—'}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Model</span>
                      <span className="text-blue-800 font-semibold">{selectedUsage.model}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Service Tier</span>
                      <span className="text-slate-900">{selectedUsage.service_tier || 'standard'}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Prompt Tokens</span>
                      <span className="text-slate-900">{selectedUsage.prompt_tokens.toLocaleString()}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Cached Tokens</span>
                      <span className="text-slate-900">{selectedUsage.cached_tokens.toLocaleString()}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Cache Write Tokens</span>
                      <span className="text-slate-900">{(selectedUsage.cache_write_tokens ?? 0).toLocaleString()}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Output Tokens</span>
                      <span className="text-slate-900">{selectedUsage.output_tokens.toLocaleString()}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Thinking Tokens</span>
                      <span className="text-slate-900">{selectedUsage.thinking_tokens.toLocaleString()}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Grounding Queries</span>
                      <span className="text-slate-900">{(selectedUsage.grounding_queries ?? 0).toLocaleString()}</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Live Audio</span>
                      <span className="text-slate-900">{(selectedUsage.live_audio_seconds ?? 0).toFixed(1)}s</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Live Video</span>
                      <span className="text-slate-900">{(selectedUsage.live_video_seconds ?? 0).toFixed(1)}s</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Latency</span>
                      <span className="text-slate-900">{selectedUsage.latency_ms.toLocaleString()} ms</span>
                    </div>
                    <div className="py-2 flex items-center justify-between gap-3">
                      <span className="text-slate-500 font-sans">Cost</span>
                      <span className="text-blue-800 font-bold">
                        ${(selectedUsage.cost_micro_usd / 1_000_000).toFixed(6)}
                      </span>
                    </div>
                  </div>
                </div>
                <div className="px-6 py-4 border-t border-slate-200 flex items-center gap-3 bg-white">
                  <button
                    type="button"
                    disabled={!selectedUsage.token_id}
                    onClick={() => updateUsageFilter('token_id', selectedUsage.token_id)}
                    className="flex-1 text-center py-1.5 text-xs font-medium text-slate-700 border border-slate-300 hover:bg-slate-50 hover:border-slate-900 cursor-pointer disabled:opacity-45"
                  >
                    Filter by Token
                  </button>
                  <button
                    type="button"
                    disabled={!selectedUsage.channel_id}
                    onClick={() => updateUsageFilter('channel_id', selectedUsage.channel_id)}
                    className="flex-1 text-center py-1.5 text-xs font-medium text-slate-700 border border-slate-300 hover:bg-slate-50 hover:border-slate-900 cursor-pointer disabled:opacity-45"
                  >
                    Filter by Channel
                  </button>
                </div>
              </aside>
            )}
          </div>
        )}

        {tab === 'livefiles' && (
          <div className="space-y-10">
            <section className="grid grid-cols-1 md:grid-cols-3 gap-6 border-b border-slate-300 pb-8">
              <MetricBox
                label="Active Live Sessions"
                value={String(liveSessions.length)}
                note="WSS Live Interactions · Bidi · WebRTC Watchdog"
                accent="text-blue-800"
              />
              <MetricBox
                label="Local Staging Disk"
                value={`${((filesStatus?.local_bytes || 0) / (1024 * 1024)).toFixed(2)} MB`}
                note={`Cap ${((filesStatus?.max_local_bytes || 0) / (1024 * 1024 * 1024)).toFixed(0)} GB (LRU eviction at 85%)`}
                accent="text-teal-800"
              />
              <MetricBox
                label="Vertex GCS Active Temp"
                value={`${((filesStatus?.gcs_active_bytes || 0) / (1024 * 1024)).toFixed(2)} MB`}
                note={`Cap ${((filesStatus?.gcs_max_bytes || 0) / (1024 * 1024 * 1024)).toFixed(0)} GB (48h active GC)`}
              />
            </section>

            {(filesStatus?.lifecycle_warnings || []).length > 0 && (
              <section className="border-l-4 border-amber-600 bg-amber-50/50 p-4 space-y-2">
                <div className="font-semibold text-sm text-amber-900">Vertex GCS Bucket Lifecycle Warnings</div>
                {filesStatus!.lifecycle_warnings.map((w) => (
                  <div key={w.channel_id + w.bucket} className="text-xs space-y-1">
                    <div className="text-slate-700">{w.message}</div>
                    <div className="flex items-center gap-2">
                      <code className="font-mono bg-white border border-slate-300 px-2 py-1 text-[11px] overflow-x-auto">
                        {w.gcloud_command}
                      </code>
                      <button
                        onClick={() => copyText(w.gcloud_command)}
                        className="border border-slate-900 px-2 py-1 font-mono text-[11px] cursor-pointer"
                      >
                        {copied === w.gcloud_command ? 'Copied' : 'Copy'}
                      </button>
                    </div>
                  </div>
                ))}
              </section>
            )}

            <section>
              <h2 className="text-lg font-bold mb-3 flex items-center gap-2">
                <Radio className="w-4 h-4 text-blue-700" />
                Active Live Bidirectional Calls (15s Real-Spend Pulse)
              </h2>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Session</th>
                      <th className="py-2.5 pr-4">Transport</th>
                      <th className="py-2.5 pr-4">Model</th>
                      <th className="py-2.5 pr-4">Channel</th>
                      <th className="py-2.5 pr-4 text-right">Elapsed</th>
                      <th className="py-2.5 text-right">Settled USD</th>
                    </tr>
                  </thead>
                  <tbody>
                    {liveSessions.length === 0 ? (
                      <tr>
                        <td colSpan={6} className="py-4 font-mono text-xs text-slate-500">
                          No active Live WebSocket or WebRTC sessions.
                        </td>
                      </tr>
                    ) : (
                      liveSessions.map((s) => (
                        <tr key={s.session_id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                          <td className="py-2 pr-4">{s.session_id}</td>
                          <td className="py-2 pr-4 text-teal-800">{s.transport}</td>
                          <td className="py-2 pr-4 text-blue-800">{s.model}</td>
                          <td className="py-2 pr-4">{s.channel_id}</td>
                          <td className="py-2 pr-4 text-right">{s.elapsed_seconds.toFixed(0)}s</td>
                          <td className="py-2 text-right font-semibold">${s.settled_usd.toFixed(5)}</td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </section>

            <section>
              <h2 className="text-lg font-bold mb-3 flex items-center gap-2">
                <HardDrive className="w-4 h-4 text-teal-700" />
                Staged Virtual Files (Store-and-Forward + SHA-256 Dedup)
              </h2>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Virtual ID</th>
                      <th className="py-2.5 pr-4">MIME Type</th>
                      <th className="py-2.5 pr-4 text-right">Size</th>
                      <th className="py-2.5 pr-4">Local Copy</th>
                      <th className="py-2.5 pr-4 text-right">Cloud Pushes</th>
                      <th className="py-2.5">Expires (UTC)</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(filesStatus?.entries || []).length === 0 ? (
                      <tr>
                        <td colSpan={6} className="py-4 font-mono text-xs text-slate-500">
                          No active staged files.
                        </td>
                      </tr>
                    ) : (
                      filesStatus!.entries.map((f) => (
                        <tr key={f.gmux_id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                          <td className="py-2 pr-4 text-blue-800">files/{f.gmux_id}</td>
                          <td className="py-2 pr-4">{f.mime_type}</td>
                          <td className="py-2 pr-4 text-right">{(f.size_bytes / (1024 * 1024)).toFixed(2)} MB</td>
                          <td className="py-2 pr-4">{f.local_evicted ? 'LRU Evicted' : 'On Disk'}</td>
                          <td className="py-2 pr-4 text-right">{f.upstream_count}</td>
                          <td className="py-2 text-slate-600">{f.expires_at.replace('T', ' ').slice(0, 19)}</td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </section>
          </div>
        )}

        {tab === 'upstreams' && cfg && (
          <div className="space-y-10">
            {/* Section 1: Google AI Studio Channels */}
            <section className="space-y-5">
              <div className="flex flex-wrap items-center justify-between gap-4">
                <div>
                  <h2 className="text-lg font-bold">Google AI Studio Channels</h2>
                  <p className="text-sm text-slate-600 mt-0.5">
                    Supports custom <code className="font-mono">base_url</code> reverse proxies,{' '}
                    <code className="font-mono">SOCKS5/HTTP(S)</code> proxies, and multi-key pools with Pacific-Midnight
                    RPD sleep.
                  </p>
                </div>
                <button
                  type="button"
                  onClick={openNewAIStudioEditor}
                  className="inline-flex items-center gap-1.5 bg-slate-900 text-white px-4 py-2 text-xs font-mono hover:bg-blue-700 transition-colors cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> Add AI Studio Channel
                </button>
              </div>

              {aisEditor && (
                <div className="border-t-2 border-b-2 border-slate-900 bg-white py-6 space-y-5">
                  <div className="flex items-center justify-between gap-4">
                    <h3 className="text-base font-bold text-slate-900">
                      {aisEditor.mode === 'create' ? 'New AI Studio Channel' : `Edit AI Studio Channel · ${aisEditor.originalID}`}
                    </h3>
                    <span className="font-mono text-[11px] uppercase tracking-wider text-slate-500">
                      {aisEditor.mode === 'create' ? 'INLINE EDITOR · UNSAVED' : 'INLINE EDITOR · EDITING'}
                    </span>
                  </div>

                  <div className="grid grid-cols-1 md:grid-cols-2 gap-x-6 gap-y-4">
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Channel ID
                      </label>
                      <input
                        type="text"
                        value={aisEditor.id}
                        disabled={aisEditor.mode === 'edit'}
                        onChange={(e) => setAisEditor({ ...aisEditor, id: e.target.value })}
                        placeholder="aistudio-primary"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none disabled:bg-slate-50 disabled:text-slate-500"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Priority
                      </label>
                      <input
                        type="number"
                        value={aisEditor.priority}
                        onChange={(e) => setAisEditor({ ...aisEditor, priority: e.target.value })}
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Display Name
                      </label>
                      <input
                        type="text"
                        value={aisEditor.name}
                        onChange={(e) => setAisEditor({ ...aisEditor, name: e.target.value })}
                        placeholder="AI Studio Primary"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Base URL
                      </label>
                      <input
                        type="text"
                        value={aisEditor.base_url}
                        onChange={(e) => setAisEditor({ ...aisEditor, base_url: e.target.value })}
                        placeholder="https://generativelanguage.googleapis.com"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>
                    <div className="md:col-span-2 grid grid-cols-1 md:grid-cols-3 gap-4 items-end">
                      <div className="md:col-span-2 space-y-1">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          Proxy URL <span className="text-slate-400">(Optional)</span>
                        </label>
                        <input
                          type="text"
                          value={aisEditor.proxy_url}
                          onChange={(e) => setAisEditor({ ...aisEditor, proxy_url: e.target.value })}
                          placeholder="http://127.0.0.1:7890"
                          className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                        />
                      </div>
                      <label className="inline-flex items-center gap-2 font-mono text-xs text-slate-700 py-2 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={aisEditor.enabled}
                          onChange={(e) => setAisEditor({ ...aisEditor, enabled: e.target.checked })}
                          className="accent-slate-900"
                        />
                        Channel Enabled
                      </label>
                    </div>

                    {/* API Key Pool */}
                    <div className="md:col-span-2 space-y-2.5 pt-1">
                      <div className="flex items-center justify-between">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          API Keys ({aisEditor.keys.length})
                        </label>
                        <button
                          type="button"
                          onClick={() =>
                            setAisEditor({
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
                          className="font-mono text-xs text-blue-700 hover:underline cursor-pointer"
                        >
                          + Add Key to Pool
                        </button>
                      </div>
                      <div className="space-y-2">
                        {aisEditor.keys.map((k, idx) => (
                          <div
                            key={idx}
                            className="grid grid-cols-1 md:grid-cols-12 gap-2 items-center border border-slate-200 p-2.5 bg-slate-50/40"
                          >
                            <input
                              type="text"
                              value={k.id}
                              onChange={(e) => {
                                const next = [...aisEditor.keys]
                                next[idx] = { ...k, id: e.target.value }
                                setAisEditor({ ...aisEditor, keys: next })
                              }}
                              placeholder="key-id"
                              className="md:col-span-2 font-mono text-xs bg-white border border-slate-300 px-2.5 py-1.5 focus:border-blue-600 focus:outline-none"
                            />
                            <input
                              type="password"
                              value={k.api_key}
                              onChange={(e) => {
                                const next = [...aisEditor.keys]
                                next[idx] = { ...k, api_key: e.target.value }
                                setAisEditor({ ...aisEditor, keys: next })
                              }}
                              placeholder={
                                k.hasRedacted
                                  ? '•••••••• (unchanged — enter new key to rotate)'
                                  : 'AIzaSy... (or ${GEMINI_API_KEY})'
                              }
                              className="md:col-span-5 font-mono text-xs bg-white border border-slate-300 px-2.5 py-1.5 focus:border-blue-600 focus:outline-none"
                            />
                            <select
                              value={k.tier}
                              onChange={(e) => {
                                const next = [...aisEditor.keys]
                                next[idx] = { ...k, tier: e.target.value }
                                setAisEditor({ ...aisEditor, keys: next })
                              }}
                              className="md:col-span-2 font-mono text-xs bg-white border border-slate-300 px-2 py-1.5 focus:border-blue-600 focus:outline-none"
                            >
                              <option value="free">free</option>
                              <option value="paid">paid</option>
                            </select>
                            <label className="md:col-span-2 inline-flex items-center gap-1.5 font-mono text-xs text-slate-700 cursor-pointer">
                              <input
                                type="checkbox"
                                checked={k.enabled}
                                onChange={(e) => {
                                  const next = [...aisEditor.keys]
                                  next[idx] = { ...k, enabled: e.target.checked }
                                  setAisEditor({ ...aisEditor, keys: next })
                                }}
                                className="accent-slate-900"
                              />
                              Enabled
                            </label>
                            <div className="md:col-span-1 text-right">
                              {aisEditor.keys.length > 1 && (
                                <button
                                  type="button"
                                  onClick={() =>
                                    setAisEditor({
                                      ...aisEditor,
                                      keys: aisEditor.keys.filter((_, j) => j !== idx),
                                    })
                                  }
                                  className="text-red-700 hover:underline font-mono text-xs cursor-pointer"
                                  title="Remove key"
                                >
                                  <Trash2 className="w-3.5 h-3.5 inline" />
                                </button>
                              )}
                            </div>
                          </div>
                        ))}
                      </div>
                      <p className="text-xs text-slate-500">
                        Keys are saved atomically to <code className="font-mono">config.yaml</code> and redacted in API
                        responses. Existing <code className="font-mono">${'{ENV_VAR}'}</code> references are preserved.
                      </p>
                    </div>
                  </div>

                  {upstreamFormError && (
                    <div className="border-l-4 border-red-600 bg-red-50/60 px-4 py-2.5 font-mono text-xs text-red-700">
                      {upstreamFormError}
                    </div>
                  )}

                  {/* Live Probe Status Bar */}
                  <div
                    className={`flex flex-col sm:flex-row sm:items-center justify-between gap-4 border-l-4 px-4 py-3 ${
                      aisProbe?.loading
                        ? 'border-blue-600 bg-blue-50/50'
                        : aisProbe?.result?.ok
                          ? 'border-teal-600 bg-slate-50'
                          : aisProbe?.error || (aisProbe?.result && !aisProbe.result.ok)
                            ? 'border-red-600 bg-red-50/60'
                            : 'border-slate-300 bg-slate-50'
                    }`}
                  >
                    <div
                      className={`font-mono text-xs ${
                        aisProbe?.loading
                          ? 'text-blue-800'
                          : aisProbe?.result?.ok
                            ? 'text-teal-800'
                            : aisProbe?.error || (aisProbe?.result && !aisProbe.result.ok)
                              ? 'text-red-700'
                              : 'text-slate-600'
                      }`}
                    >
                      {aisProbe?.loading
                        ? 'Probing Google AI Studio credentials...'
                        : aisProbe?.result?.ok
                          ? aisProbe.result.message
                          : aisProbe?.result && !aisProbe.result.ok
                            ? `Probe failed (${aisProbe.result.latency_ms} ms): ${aisProbe.result.error}`
                            : aisProbe?.error
                              ? `Probe failed: ${aisProbe.error}`
                              : 'Run Test Connection to verify credentials and discover reachable models before saving.'}
                    </div>
                    <div className="flex flex-wrap items-center gap-2.5 shrink-0">
                      <button
                        type="button"
                        onClick={() => void testAIStudioDraft()}
                        disabled={aisProbe?.loading || savingUpstream}
                        className="font-mono text-xs text-slate-900 bg-white border border-slate-900 px-3.5 py-1.5 hover:bg-slate-100 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        {aisProbe?.loading ? 'Testing...' : 'Test Connection'}
                      </button>
                      <button
                        type="button"
                        onClick={() => void saveAIStudioEditor()}
                        disabled={savingUpstream}
                        className="font-mono text-xs bg-slate-900 text-white px-4 py-1.5 hover:bg-blue-700 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        {savingUpstream ? 'Saving...' : 'Save Channel'}
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          setAisEditor(null)
                          setAisProbe(null)
                          setUpstreamFormError('')
                        }}
                        className="font-mono text-xs text-slate-600 px-2.5 py-1.5 hover:text-slate-900 cursor-pointer"
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                </div>
              )}

              <div className="space-y-3">
                {cfg.upstreams.aistudio.length === 0 && !aisEditor ? (
                  <div className="border border-slate-300 bg-white p-5 flex flex-wrap items-center justify-between gap-4">
                    <span className="font-mono text-xs text-slate-500">
                      No Google AI Studio channels configured yet.
                    </span>
                    <button
                      type="button"
                      onClick={openNewAIStudioEditor}
                      className="inline-flex items-center gap-1.5 border border-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white cursor-pointer"
                    >
                      <Plus className="w-3.5 h-3.5" /> Add AI Studio Channel
                    </button>
                  </div>
                ) : (
                  cfg.upstreams.aistudio.map((ch) => {
                    const badge = channelVerificationBadge('aistudio', ch.id, ch.enabled)
                    const rowProbe = rowProbes[ch.id]
                    return (
                      <div key={ch.id} className="border border-slate-300 bg-white p-5 space-y-3">
                        <div className="flex flex-col md:flex-row md:items-center justify-between gap-4">
                          <div className="space-y-1">
                            <div className={`font-mono text-xs font-semibold ${badge.color}`}>
                              {ch.name || ch.id} · P{ch.priority} · {ch.enabled ? 'ENABLED' : 'DISABLED'} · {badge.label}
                            </div>
                            <div className="font-mono text-xs text-slate-600">
                              ID: {ch.id} · {ch.base_url || 'https://generativelanguage.googleapis.com'} · Proxy:{' '}
                              {sanitizeProxyURL(ch.proxy_url) || 'direct'} · {ch.keys.length}{' '}
                              {ch.keys.length === 1 ? 'key' : 'keys'}
                              {rowProbe?.result?.ok && rowProbe.result.model_count
                                ? ` · ${rowProbe.result.model_count} models`
                                : ''}
                            </div>
                          </div>
                          <div className="flex flex-wrap items-center gap-2 shrink-0">
                            <button
                              type="button"
                              onClick={() => void testSavedChannel('aistudio', ch.id)}
                              disabled={rowProbe?.loading}
                              className="border border-slate-900 bg-white px-3 py-1.5 text-xs font-mono hover:bg-slate-100 cursor-pointer disabled:opacity-50"
                            >
                              {rowProbe?.loading ? 'Testing...' : 'Test'}
                            </button>
                            <button
                              type="button"
                              onClick={() => openEditAIStudioEditor(ch)}
                              className="border border-slate-900 bg-white px-3 py-1.5 text-xs font-mono hover:bg-slate-100 cursor-pointer"
                            >
                              Edit
                            </button>
                            <button
                              type="button"
                              onClick={() => void toggleUpstreamEnabled('aistudio', ch.id)}
                              disabled={savingUpstream}
                              className="border border-slate-300 bg-white px-3 py-1.5 text-xs font-mono text-slate-700 hover:border-slate-900 cursor-pointer"
                            >
                              {ch.enabled ? 'Disable' : 'Enable'}
                            </button>
                            <button
                              type="button"
                              onClick={() => void fetchUpstreamModels(ch.id)}
                              disabled={fetchingCh === ch.id}
                              className="inline-flex items-center gap-1.5 border border-slate-900 bg-white px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white cursor-pointer disabled:opacity-50"
                            >
                              <Download className="w-3.5 h-3.5" />
                              {fetchingCh === ch.id ? 'Fetching...' : 'Fetch Live Models'}
                            </button>
                            <button
                              type="button"
                              onClick={() => void deleteUpstreamChannel('aistudio', ch.id)}
                              disabled={savingUpstream}
                              className="text-red-700 hover:underline px-2 py-1.5 text-xs font-mono cursor-pointer"
                              title="Delete channel"
                            >
                              <Trash2 className="w-3.5 h-3.5 inline" />
                            </button>
                          </div>
                        </div>
                        {rowProbe && !rowProbe.loading && (rowProbe.result || rowProbe.error) && (
                          <div
                            className={`border-l-4 px-3 py-2 font-mono text-xs ${
                              rowProbe.result?.ok
                                ? 'border-teal-600 bg-slate-50 text-teal-800'
                                : 'border-red-600 bg-red-50/60 text-red-700'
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

            {/* Section 2: Google Cloud Vertex AI Channels */}
            <section className="space-y-5">
              <div className="flex flex-wrap items-center justify-between gap-4">
                <div>
                  <h2 className="text-lg font-bold">Google Cloud Vertex AI Channels</h2>
                  <p className="text-sm text-slate-600 mt-0.5">
                    Uses official <code className="font-mono">googleapis.com</code> regional endpoints with unified{' '}
                    <code className="font-mono">proxy_url</code> tunneling and fixed-tier deposit hard budget caps.
                  </p>
                </div>
                <button
                  type="button"
                  onClick={openNewVertexEditor}
                  className="inline-flex items-center gap-1.5 border border-slate-900 bg-white text-slate-900 px-4 py-2 text-xs font-mono hover:bg-slate-900 hover:text-white transition-colors cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> Add Vertex AI Channel
                </button>
              </div>

              {vtxEditor && (
                <div className="border-t-2 border-b-2 border-slate-900 bg-white py-6 space-y-5">
                  <div className="flex items-center justify-between gap-4">
                    <h3 className="text-base font-bold text-slate-900">
                      {vtxEditor.mode === 'create' ? 'New Vertex AI Channel' : `Edit Vertex AI Channel · ${vtxEditor.originalID}`}
                    </h3>
                    <span className="font-mono text-[11px] uppercase tracking-wider text-slate-500">
                      {vtxEditor.mode === 'create' ? 'INLINE EDITOR · UNSAVED' : 'INLINE EDITOR · EDITING'}
                    </span>
                  </div>

                  <div className="grid grid-cols-1 md:grid-cols-2 gap-x-6 gap-y-4">
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Channel ID
                      </label>
                      <input
                        type="text"
                        value={vtxEditor.id}
                        disabled={vtxEditor.mode === 'edit'}
                        onChange={(e) => setVtxEditor({ ...vtxEditor, id: e.target.value })}
                        placeholder="vertex-prod"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none disabled:bg-slate-50 disabled:text-slate-500"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Priority
                      </label>
                      <input
                        type="number"
                        value={vtxEditor.priority}
                        onChange={(e) => setVtxEditor({ ...vtxEditor, priority: e.target.value })}
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Display Name
                      </label>
                      <input
                        type="text"
                        value={vtxEditor.name}
                        onChange={(e) => setVtxEditor({ ...vtxEditor, name: e.target.value })}
                        placeholder="Vertex Prod"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Auth Type
                      </label>
                      <select
                        value={vtxEditor.auth_type}
                        onChange={(e) =>
                          setVtxEditor({
                            ...vtxEditor,
                            auth_type: e.target.value as 'service_account' | 'adc' | 'express',
                          })
                        }
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      >
                        <option value="service_account">service_account (JSON Key File / Inline JSON)</option>
                        <option value="adc">adc (Application Default Credentials)</option>
                        <option value="express">express (Vertex AI Express API Key)</option>
                      </select>
                    </div>

                    {vtxEditor.auth_type !== 'express' && (
                      <>
                        <div className="space-y-1">
                          <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                            GCP Project ID
                          </label>
                          <input
                            type="text"
                            value={vtxEditor.project_id}
                            onChange={(e) => setVtxEditor({ ...vtxEditor, project_id: e.target.value })}
                            placeholder="gemmux-prod-4192"
                            className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                            Default Location
                          </label>
                          <input
                            type="text"
                            value={vtxEditor.default_location}
                            onChange={(e) => setVtxEditor({ ...vtxEditor, default_location: e.target.value })}
                            placeholder="us-central1 or global"
                            className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                          />
                        </div>
                      </>
                    )}

                    {vtxEditor.auth_type === 'service_account' && (
                      <>
                        <div className="space-y-1">
                          <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                            Credentials File Path
                          </label>
                          <input
                            type="text"
                            value={vtxEditor.credentials_file}
                            onChange={(e) => setVtxEditor({ ...vtxEditor, credentials_file: e.target.value })}
                            placeholder="./service-account.json"
                            className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                          />
                        </div>
                        <div className="space-y-1">
                          <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                            Inline Credentials JSON <span className="text-slate-400">(Optional)</span>
                          </label>
                          <input
                            type="password"
                            value={vtxEditor.credentials_json}
                            onChange={(e) => setVtxEditor({ ...vtxEditor, credentials_json: e.target.value })}
                            placeholder={
                              vtxEditor.hasRedactedJSON
                                ? '•••••••• (unchanged — paste new JSON to replace)'
                                : '{"type":"service_account",...}'
                            }
                            className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                          />
                        </div>
                      </>
                    )}

                    {vtxEditor.auth_type === 'express' && (
                      <div className="md:col-span-2 space-y-1">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          Vertex Express API Key
                        </label>
                        <input
                          type="password"
                          value={vtxEditor.express_api_key}
                          onChange={(e) => setVtxEditor({ ...vtxEditor, express_api_key: e.target.value })}
                          placeholder={
                            vtxEditor.hasRedactedExpress
                              ? '•••••••• (unchanged — enter new key to rotate)'
                              : 'AQ.Ab8RN6...'
                          }
                          className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                        />
                      </div>
                    )}

                    {vtxEditor.auth_type === 'adc' && (
                      <div className="md:col-span-2 text-xs text-slate-600 font-mono bg-slate-50 border border-slate-200 px-3 py-2">
                        Uses Google Application Default Credentials (GOOGLE_APPLICATION_CREDENTIALS or GCE/Cloud Run
                        metadata server).
                      </div>
                    )}

                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        Proxy URL <span className="text-slate-400">(Optional)</span>
                      </label>
                      <input
                        type="text"
                        value={vtxEditor.proxy_url}
                        onChange={(e) => setVtxEditor({ ...vtxEditor, proxy_url: e.target.value })}
                        placeholder="socks5h://127.0.0.1:1080"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                        GCS Staging Bucket <span className="text-slate-400">(Optional)</span>
                      </label>
                      <input
                        type="text"
                        value={vtxEditor.gcs_bucket}
                        onChange={(e) => setVtxEditor({ ...vtxEditor, gcs_bucket: e.target.value })}
                        placeholder="my-gemmux-tmp-bucket"
                        className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-3 py-2 focus:border-blue-600 focus:outline-none"
                      />
                    </div>

                    {/* Budget Caps */}
                    <div className="md:col-span-2 grid grid-cols-2 md:grid-cols-5 gap-3 items-end pt-1">
                      <div className="space-y-1">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          Daily USD Cap
                        </label>
                        <input
                          type="number"
                          step="0.5"
                          value={vtxEditor.daily_usd}
                          onChange={(e) => setVtxEditor({ ...vtxEditor, daily_usd: e.target.value })}
                          placeholder="20"
                          className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-2.5 py-1.5 focus:border-blue-600 focus:outline-none"
                        />
                      </div>
                      <div className="space-y-1">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          Monthly USD Cap
                        </label>
                        <input
                          type="number"
                          step="1"
                          value={vtxEditor.monthly_usd}
                          onChange={(e) => setVtxEditor({ ...vtxEditor, monthly_usd: e.target.value })}
                          placeholder="200"
                          className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-2.5 py-1.5 focus:border-blue-600 focus:outline-none"
                        />
                      </div>
                      <div className="space-y-1">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          Max Concurrency
                        </label>
                        <input
                          type="number"
                          value={vtxEditor.max_concurrency}
                          onChange={(e) => setVtxEditor({ ...vtxEditor, max_concurrency: e.target.value })}
                          placeholder="20"
                          className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-2.5 py-1.5 focus:border-blue-600 focus:outline-none"
                        />
                      </div>
                      <div className="space-y-1">
                        <label className="block font-mono text-[11px] uppercase tracking-wider text-slate-600">
                          Max BG Conc.
                        </label>
                        <input
                          type="number"
                          value={vtxEditor.max_bg_concurrency}
                          onChange={(e) => setVtxEditor({ ...vtxEditor, max_bg_concurrency: e.target.value })}
                          placeholder="3"
                          className="w-full font-mono text-xs text-slate-900 bg-white border border-slate-300 px-2.5 py-1.5 focus:border-blue-600 focus:outline-none"
                        />
                      </div>
                      <label className="inline-flex items-center gap-2 font-mono text-xs text-slate-700 py-1.5 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={vtxEditor.enabled}
                          onChange={(e) => setVtxEditor({ ...vtxEditor, enabled: e.target.checked })}
                          className="accent-slate-900"
                        />
                        Enabled
                      </label>
                    </div>
                  </div>

                  {upstreamFormError && (
                    <div className="border-l-4 border-red-600 bg-red-50/60 px-4 py-2.5 font-mono text-xs text-red-700">
                      {upstreamFormError}
                    </div>
                  )}

                  {/* Live Probe Status Bar */}
                  <div
                    className={`flex flex-col sm:flex-row sm:items-center justify-between gap-4 border-l-4 px-4 py-3 ${
                      vtxProbe?.loading
                        ? 'border-blue-600 bg-blue-50/50'
                        : vtxProbe?.result?.ok
                          ? 'border-teal-600 bg-slate-50'
                          : vtxProbe?.error || (vtxProbe?.result && !vtxProbe.result.ok)
                            ? 'border-red-600 bg-red-50/60'
                            : 'border-slate-300 bg-slate-50'
                    }`}
                  >
                    <div
                      className={`font-mono text-xs ${
                        vtxProbe?.loading
                          ? 'text-blue-800'
                          : vtxProbe?.result?.ok
                            ? 'text-teal-800'
                            : vtxProbe?.error || (vtxProbe?.result && !vtxProbe.result.ok)
                              ? 'text-red-700'
                              : 'text-slate-600'
                      }`}
                    >
                      {vtxProbe?.loading
                        ? 'Verifying Google Cloud Vertex AI credentials...'
                        : vtxProbe?.result?.ok
                          ? vtxProbe.result.message
                          : vtxProbe?.result && !vtxProbe.result.ok
                            ? `Probe failed (${vtxProbe.result.latency_ms} ms): ${vtxProbe.result.error}`
                            : vtxProbe?.error
                              ? `Probe failed: ${vtxProbe.error}`
                              : 'Run Test Connection to validate Vertex AI authentication against Google Cloud.'}
                    </div>
                    <div className="flex flex-wrap items-center gap-2.5 shrink-0">
                      <button
                        type="button"
                        onClick={() => void testVertexDraft()}
                        disabled={vtxProbe?.loading || savingUpstream}
                        className="font-mono text-xs text-slate-900 bg-white border border-slate-900 px-3.5 py-1.5 hover:bg-slate-100 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        {vtxProbe?.loading ? 'Testing...' : 'Test Connection'}
                      </button>
                      <button
                        type="button"
                        onClick={() => void saveVertexEditor()}
                        disabled={savingUpstream}
                        className="font-mono text-xs bg-slate-900 text-white px-4 py-1.5 hover:bg-blue-700 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        {savingUpstream ? 'Saving...' : 'Save Channel'}
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          setVtxEditor(null)
                          setVtxProbe(null)
                          setUpstreamFormError('')
                        }}
                        className="font-mono text-xs text-slate-600 px-2.5 py-1.5 hover:text-slate-900 cursor-pointer"
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                </div>
              )}

              <div className="space-y-3">
                {cfg.upstreams.vertex.length === 0 && !vtxEditor ? (
                  <div className="border border-slate-300 bg-white p-5 flex flex-wrap items-center justify-between gap-4">
                    <span className="font-mono text-xs text-slate-500">
                      No Vertex AI channels configured yet.
                    </span>
                    <button
                      type="button"
                      onClick={openNewVertexEditor}
                      className="inline-flex items-center gap-1.5 border border-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white cursor-pointer"
                    >
                      <Plus className="w-3.5 h-3.5" /> Add Vertex AI Channel
                    </button>
                  </div>
                ) : (
                  cfg.upstreams.vertex.map((ch) => {
                    const badge = channelVerificationBadge('vertex', ch.id, ch.enabled)
                    const rowProbe = rowProbes[ch.id]
                    return (
                      <div key={ch.id} className="border border-slate-300 bg-white p-5 space-y-3">
                        <div className="flex flex-col md:flex-row md:items-center justify-between gap-4">
                          <div className="space-y-1">
                            <div className={`font-mono text-xs font-semibold ${badge.color}`}>
                              {ch.name || ch.id} · P{ch.priority} · {ch.enabled ? 'ENABLED' : 'DISABLED'} · {badge.label}
                            </div>
                            <div className="font-mono text-xs text-slate-600">
                              Project ID: {ch.project_id || '—'} · Location: {ch.default_location || 'global'} · Auth
                              Type: {ch.auth_type} · Proxy: {sanitizeProxyURL(ch.proxy_url) || 'direct'}
                            </div>
                            {ch.budget &&
                              (ch.budget.daily_usd ||
                                ch.budget.monthly_usd ||
                                ch.budget.max_concurrency ||
                                ch.budget.max_bg_concurrency) && (
                                <div className="font-mono text-xs text-blue-800">
                                  Budget Cap: Daily ${ch.budget.daily_usd || 0} / Monthly ${ch.budget.monthly_usd || 0}{' '}
                                  · Max Conc: {ch.budget.max_concurrency || '∞'} (BG:{' '}
                                  {ch.budget.max_bg_concurrency || '∞'})
                                </div>
                              )}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 shrink-0">
                            <button
                              type="button"
                              onClick={() => void testSavedChannel('vertex', ch.id)}
                              disabled={rowProbe?.loading}
                              className="border border-slate-900 bg-white px-3 py-1.5 text-xs font-mono hover:bg-slate-100 cursor-pointer disabled:opacity-50"
                            >
                              {rowProbe?.loading ? 'Testing...' : 'Test Connection'}
                            </button>
                            <button
                              type="button"
                              onClick={() => openEditVertexEditor(ch)}
                              className="border border-slate-900 bg-white px-3 py-1.5 text-xs font-mono hover:bg-slate-100 cursor-pointer"
                            >
                              Edit
                            </button>
                            <button
                              type="button"
                              onClick={() => void toggleUpstreamEnabled('vertex', ch.id)}
                              disabled={savingUpstream}
                              className="border border-slate-300 bg-white px-3 py-1.5 text-xs font-mono text-slate-700 hover:border-slate-900 cursor-pointer"
                            >
                              {ch.enabled ? 'Disable' : 'Enable'}
                            </button>
                            <button
                              type="button"
                              onClick={() => void fetchUpstreamModels(ch.id)}
                              disabled={fetchingCh === ch.id}
                              className="inline-flex items-center gap-1.5 border border-slate-900 bg-white px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white cursor-pointer disabled:opacity-50"
                            >
                              <Download className="w-3.5 h-3.5" />
                              {fetchingCh === ch.id ? 'Verifying...' : 'Discover Vertex Models'}
                            </button>
                            <button
                              type="button"
                              onClick={() => void deleteUpstreamChannel('vertex', ch.id)}
                              disabled={savingUpstream}
                              className="text-red-700 hover:underline px-2 py-1.5 text-xs font-mono cursor-pointer"
                              title="Delete channel"
                            >
                              <Trash2 className="w-3.5 h-3.5 inline" />
                            </button>
                          </div>
                        </div>
                        {rowProbe && !rowProbe.loading && (rowProbe.result || rowProbe.error) && (
                          <div
                            className={`border-l-4 px-3 py-2 font-mono text-xs ${
                              rowProbe.result?.ok
                                ? 'border-teal-600 bg-slate-50 text-teal-800'
                                : 'border-red-600 bg-red-50/60 text-red-700'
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
              <section className="border-t-2 border-slate-900 pt-6">
                <h3 className="text-base font-bold mb-3">
                  Discovered Upstream Models ({fetchedModels.length}) — Click to Onboard
                </h3>
                <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-2">
                  {fetchedModels.map((fm) => {
                    const exists = cfg.models.some((m) => m.id === fm.id && m.enabled)
                    return (
                      <div
                        key={fm.id}
                        className="border border-slate-200 px-3 py-2 flex items-center justify-between gap-2"
                      >
                        <span className="font-mono text-xs truncate" title={fm.id}>
                          {fm.id}
                        </span>
                        <button
                          onClick={() => void addModel(fm.id, fm.id)}
                          disabled={exists}
                          className={`text-xs font-mono px-2 py-0.5 cursor-pointer ${
                            exists
                              ? 'text-teal-700 border border-teal-200'
                              : 'bg-slate-900 text-white hover:bg-blue-700'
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
        )}

        {tab === 'models' && cfg && (
          <div className="space-y-10">
            <section>
              <div className="flex flex-wrap items-end justify-between gap-4 mb-4">
                <div>
                  <h2 className="text-lg font-bold">Explicit Model Onboarding Allowlist</h2>
                  <p className="text-sm text-slate-600">
                    Unlisted or disabled models are strictly blocked. Aliases automatically backfill the client-facing{' '}
                    <code className="font-mono">model</code> field.
                  </p>
                </div>
                <div className="flex gap-2">
                  <input
                    value={newModelID}
                    onChange={(e) => setNewModelID(e.target.value)}
                    placeholder="Exposed ID / Alias"
                    className="border border-slate-300 px-2.5 py-1.5 font-mono text-xs w-44"
                  />
                  <input
                    value={newModelUpstream}
                    onChange={(e) => setNewModelUpstream(e.target.value)}
                    placeholder="Upstream Gemini Model"
                    className="border border-slate-300 px-2.5 py-1.5 font-mono text-xs w-48"
                  />
                  <button
                    onClick={() => void addModel(newModelID, newModelUpstream)}
                    className="inline-flex items-center gap-1 bg-slate-900 text-white px-3 py-1.5 text-xs font-mono hover:bg-blue-700 cursor-pointer"
                  >
                    <Plus className="w-3.5 h-3.5" /> Add
                  </button>
                </div>
              </div>

              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Exposed Model ID</th>
                      <th className="py-2.5 pr-4">Upstream Target</th>
                      <th className="py-2.5 pr-4">Status</th>
                      <th className="py-2.5 text-right">Action</th>
                    </tr>
                  </thead>
                  <tbody>
                    {cfg.models.map((m) => (
                      <tr key={m.id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                        <td className="py-2.5 pr-4 font-semibold text-slate-900">{m.id}</td>
                        <td className="py-2.5 pr-4 text-blue-800">{m.upstream_model}</td>
                        <td className="py-2.5 pr-4">
                          <span className={m.enabled ? 'text-teal-700 font-semibold' : 'text-slate-400'}>
                            {m.enabled ? 'ENABLED' : 'DISABLED'}
                          </span>
                        </td>
                        <td className="py-2.5 text-right">
                          <button
                            onClick={() => void toggleModel(m)}
                            className="border border-slate-300 px-2.5 py-1 hover:border-slate-900 cursor-pointer"
                          >
                            {m.enabled ? 'Disable' : 'Enable'}
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>

            <section>
              <div className="flex flex-wrap items-end justify-between gap-4 mb-3">
                <div>
                  <h2 className="text-lg font-bold">Built-in Official Multi-Tier Pricing & Fixed Deposits</h2>
                  {pricingSyncStatus?.last_synced_at && (
                    <p className="text-xs font-mono text-teal-700 mt-0.5">
                      Last remote sync: {pricingSyncStatus.last_synced_at} ({pricingSyncStatus.last_sync_count} specs)
                    </p>
                  )}
                  {pricingSyncStatus?.last_sync_error && (
                    <p className="text-xs font-mono text-red-700 mt-0.5">
                      Last sync warning: {pricingSyncStatus.last_sync_error}
                    </p>
                  )}
                </div>
                <div className="flex items-center gap-2">
                  <input
                    value={pricingSyncURL}
                    onChange={(e) => setPricingSyncURL(e.target.value)}
                    placeholder="https://.../pricing.json"
                    className="border border-slate-300 px-2.5 py-1.5 font-mono text-xs w-64"
                  />
                  <button
                    onClick={() => void syncRemotePricing()}
                    disabled={syncingPricing}
                    className="border border-slate-900 px-3 py-1.5 font-mono text-xs hover:bg-slate-900 hover:text-white cursor-pointer disabled:opacity-50"
                  >
                    {syncingPricing ? 'Syncing…' : 'Sync Remote Pricing'}
                  </button>
                </div>
              </div>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Official Model</th>
                      <th className="py-2.5 pr-4 text-right">Std Input (/1M)</th>
                      <th className="py-2.5 pr-4 text-right">Std Output (/1M)</th>
                      <th className="py-2.5 pr-4 text-right">Flex / Priority</th>
                      <th className="py-2.5 text-right">Fixed Deposit</th>
                    </tr>
                  </thead>
                  <tbody>
                    {pricing.map((p) => (
                      <tr key={p.model_id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                        <td className="py-2 pr-4 text-slate-900">{p.model_id}</td>
                        <td className="py-2 pr-4 text-right">${p.input_per_1m.toFixed(2)}</td>
                        <td className="py-2 pr-4 text-right">${p.output_per_1m.toFixed(2)}</td>
                        <td className="py-2 pr-4 text-right text-slate-600">
                          {p.flex_mult}x / {p.priority_mult}x
                        </td>
                        <td className="py-2 text-right font-semibold text-blue-800">${p.deposit_usd.toFixed(2)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          </div>
        )}

        {tab === 'tokens' && cfg && (
          <div className="space-y-8">
            <form onSubmit={createToken} className="flex flex-wrap items-end gap-3 border-b border-slate-300 pb-6">
              <div>
                <label className="block font-mono text-xs text-slate-600 mb-1">Token Name</label>
                <input
                  value={newTokenName}
                  onChange={(e) => setNewTokenName(e.target.value)}
                  placeholder="Claude Code Workstation"
                  className="border border-slate-300 px-3 py-1.5 font-mono text-xs w-56"
                />
              </div>
              <div>
                <label className="block font-mono text-xs text-slate-600 mb-1">Daily Budget Cap (USD)</label>
                <input
                  value={newTokenDailyUSD}
                  onChange={(e) => setNewTokenDailyUSD(e.target.value)}
                  type="number"
                  step="0.5"
                  className="border border-slate-300 px-3 py-1.5 font-mono text-xs w-36"
                />
              </div>
              <button
                type="submit"
                className="inline-flex items-center gap-1.5 bg-slate-900 text-white px-4 py-1.5 text-xs font-mono hover:bg-blue-700 cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" /> Issue Client Token
              </button>
            </form>

            {newlyCreatedToken && (
              <div className="border-l-4 border-teal-600 bg-teal-50/60 p-4 space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <div className="font-semibold text-sm text-teal-900">
                    New Client Token Issued ({newlyCreatedToken.name || newlyCreatedToken.id}) — Copy Now
                  </div>
                  <button
                    onClick={() => setNewlyCreatedToken(null)}
                    className="text-xs font-mono text-slate-600 hover:text-slate-900 cursor-pointer"
                  >
                    Dismiss
                  </button>
                </div>
                <p className="text-xs text-slate-700">
                  This plaintext key is shown once. Subsequent refreshes will display a masked value only.
                </p>
                <div className="flex items-center gap-2">
                  <code className="font-mono bg-white border border-slate-300 px-2.5 py-1.5 text-xs select-all">
                    {newlyCreatedToken.key}
                  </code>
                  <button
                    onClick={() => copyText(newlyCreatedToken.key)}
                    className="inline-flex items-center gap-1 border border-slate-900 bg-white px-2.5 py-1.5 font-mono text-xs hover:bg-slate-900 hover:text-white cursor-pointer"
                  >
                    {copied === newlyCreatedToken.key ? (
                      <>
                        <Check className="w-3.5 h-3.5" /> Copied
                      </>
                    ) : (
                      <>
                        <Copy className="w-3.5 h-3.5" /> Copy Key
                      </>
                    )}
                  </button>
                </div>
              </div>
            )}

            <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                    <th className="py-2.5 pr-4">Name</th>
                    <th className="py-2.5 pr-4">API Key</th>
                    <th className="py-2.5 pr-4">Daily Cap</th>
                    <th className="py-2.5 text-right">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {cfg.tokens.map((t) => {
                    const redacted = isRedactedSecret(t.key)
                    return (
                      <tr key={t.id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                        <td className="py-2.5 pr-4 font-semibold">{t.name || t.id}</td>
                        <td className="py-2.5 pr-4">
                          {redacted ? (
                            <span
                              className="text-slate-500"
                              title="Token keys are masked after creation and cannot be copied"
                            >
                              •••••••• (redacted)
                            </span>
                          ) : (
                            <>
                              <span className="mr-2">{t.key}</span>
                              <button
                                onClick={() => copyText(t.key)}
                                className="text-blue-700 hover:text-slate-900 cursor-pointer align-middle"
                                title="Copy key"
                              >
                                {copied === t.key ? (
                                  <Check className="w-3.5 h-3.5 inline" />
                                ) : (
                                  <Copy className="w-3.5 h-3.5 inline" />
                                )}
                              </button>
                            </>
                          )}
                        </td>
                        <td className="py-2.5 pr-4">
                          {t.budget?.daily_usd ? `$${t.budget.daily_usd.toFixed(2)} / day` : 'Unlimited'}
                        </td>
                        <td className="py-2.5 text-right">
                          <button
                            onClick={() => void deleteToken(t.id)}
                            className="text-red-700 hover:underline inline-flex items-center gap-1 cursor-pointer"
                          >
                            <Trash2 className="w-3.5 h-3.5" /> Revoke
                          </button>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>

            <section className="grid grid-cols-1 md:grid-cols-2 gap-6 pt-2">
              <div className="border-l-2 border-blue-600 pl-4">
                <div className="font-semibold text-sm mb-1">Gemini API CLI & Google GenAI SDK</div>
                <pre className="font-mono text-xs text-slate-700 whitespace-pre-wrap">
                  {`gemini-api generate "Hello" --server-url ${origin} --api-key gm-sk-local-dev`}
                </pre>
              </div>
              <div className="border-l-2 border-teal-600 pl-4">
                <div className="font-semibold text-sm mb-1">Claude Code / OpenAI SDK</div>
                <pre className="font-mono text-xs text-slate-700 whitespace-pre-wrap">
                  {`ANTHROPIC_BASE_URL=${origin} ANTHROPIC_API_KEY=gm-sk-local-dev claude\nOPENAI_BASE_URL=${origin}/v1 OPENAI_API_KEY=gm-sk-local-dev`}
                </pre>
              </div>
            </section>
          </div>
        )}

        {tab === 'plugins' && (
          <div className="space-y-10">
            <section>
              <div className="flex flex-wrap items-center justify-between gap-4 mb-3">
                <div>
                  <h2 className="text-lg font-bold flex items-center gap-2">
                    <Cpu className="w-4 h-4 text-blue-700" />
                    Track B WASM Plugins (wazero Zero-CGO Sandbox)
                  </h2>
                  <p className="text-sm text-slate-600">
                    Drop <code className="font-mono">*.wasm</code> into <code className="font-mono">./plugins/</code>{' '}
                    for automatic hot-reload (16 MiB RAM cap · 500 ms timeout · binary audio/files bypassed).
                  </p>
                </div>
                <button
                  onClick={() => void reloadPlugins()}
                  className="border border-slate-900 px-3 py-1.5 font-mono text-xs hover:bg-slate-900 hover:text-white cursor-pointer"
                >
                  Hot-Reload ./plugins/
                </button>
              </div>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Plugin</th>
                      <th className="py-2.5 pr-4">Hooks</th>
                      <th className="py-2.5 pr-4">HTTP Host Call</th>
                      <th className="py-2.5 pr-4">SHA-256</th>
                      <th className="py-2.5 pr-4">Status</th>
                      <th className="py-2.5 text-right">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {wasmPlugins.length === 0 ? (
                      <tr>
                        <td colSpan={6} className="py-4 font-mono text-xs text-slate-500">
                          No .wasm plugins loaded (Fast-Path zero-parse mode 100% active). Install verified modules
                          from the Community Registry below or drop custom .wasm files into ./plugins/.
                        </td>
                      </tr>
                    ) : (
                      wasmPlugins.map((p) => (
                        <tr key={p.file || p.name} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                          <td className="py-2.5 pr-4 font-semibold text-slate-900">{p.name}</td>
                          <td className="py-2.5 pr-4 text-blue-800">{(p.hooks || []).join(', ')}</td>
                          <td className="py-2.5 pr-4">{p.allow_http ? (p.allowed_hosts || []).join(', ') : 'Denied'}</td>
                          <td className="py-2.5 pr-4 text-slate-500">{p.sha256 ? p.sha256.slice(0, 14) + '…' : '—'}</td>
                          <td className="py-2.5 pr-4">
                            {p.error ? (
                              <span className="text-red-700">{p.error}</span>
                            ) : (
                              <span className={p.enabled ? 'text-teal-700 font-semibold' : 'text-slate-400'}>
                                {p.enabled ? 'ACTIVE' : 'DISABLED'}
                              </span>
                            )}
                          </td>
                          <td className="py-2.5 text-right space-x-2">
                            <button
                              onClick={() => void togglePluginEnabled(p)}
                              className="border border-slate-300 px-2 py-0.5 hover:border-slate-900 cursor-pointer"
                            >
                              {p.enabled ? 'Disable' : 'Enable'}
                            </button>
                            <button
                              onClick={() => void uninstallPlugin(p)}
                              className="text-red-700 hover:underline cursor-pointer"
                            >
                              Remove
                            </button>
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </section>

            <section>
              <div className="flex flex-wrap items-center justify-between gap-4 mb-3">
                <div>
                  <h2 className="text-lg font-bold flex items-center gap-2">
                    <Download className="w-4 h-4 text-blue-700" />
                    Community WASM Plugin Registry (SHA-256 Verified)
                  </h2>
                  <p className="text-sm text-slate-600">
                    Fetches <code className="font-mono">GemMux/gemmux-plugins</code> index and strictly verifies each
                    binary&apos;s SHA-256 digest before installing into <code className="font-mono">./plugins/</code>.
                  </p>
                </div>
                <button
                  onClick={() => void fetchPluginRegistry()}
                  disabled={loadingRegistry}
                  className="bg-slate-900 text-white px-3 py-1.5 font-mono text-xs hover:bg-blue-700 cursor-pointer disabled:opacity-50"
                >
                  {loadingRegistry ? 'Fetching Registry…' : 'Fetch Registry Index'}
                </button>
              </div>
              {registryPlugins.length > 0 && (
                <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
                  {registryPlugins.map((rp) => (
                    <div key={rp.id} className="border border-slate-300 p-4 flex flex-col justify-between gap-3">
                      <div>
                        <div className="flex items-center justify-between gap-2 mb-1">
                          <span className="font-bold text-sm text-slate-900">{rp.name}</span>
                          <span className="font-mono text-xs text-slate-500">v{rp.version}</span>
                        </div>
                        <p className="text-xs text-slate-600 mb-2">{rp.description}</p>
                        <div className="font-mono text-[11px] text-slate-500 space-y-0.5">
                          <div>Hooks: {(rp.hooks || []).join(', ')}</div>
                          <div>SHA-256: {rp.sha256.slice(0, 16)}…</div>
                        </div>
                      </div>
                      <button
                        onClick={() => void installRegistryPlugin(rp)}
                        disabled={installingPlugin === rp.id || (rp.installed && !rp.update_available)}
                        className={`w-full py-1.5 font-mono text-xs cursor-pointer ${
                          rp.installed && !rp.update_available
                            ? 'border border-teal-300 text-teal-700'
                            : 'bg-slate-900 text-white hover:bg-blue-700'
                        }`}
                      >
                        {installingPlugin === rp.id
                          ? 'Verifying SHA-256…'
                          : rp.update_available
                            ? 'Update (SHA-256 Verified)'
                            : rp.installed
                              ? 'Installed'
                              : '1-Click Install'}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </section>

            <section>
              <h2 className="text-lg font-bold mb-1 flex items-center gap-2">
                <Terminal className="w-4 h-4 text-teal-700" />
                Local AI Coding Tool 1-Click Config Injector
              </h2>
              <p className="text-sm text-slate-600 mb-4">
                Automatically backs up original tool settings under <code className="font-mono">~/.gemmux/backups/</code>{' '}
                before writing GemMux local endpoints.
              </p>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Client Tool</th>
                      <th className="py-2.5 pr-4">Config File</th>
                      <th className="py-2.5 pr-4">State</th>
                      <th className="py-2.5 text-right">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {desktopClients.map((c) => (
                      <tr key={c.id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                        <td className="py-2.5 pr-4 font-semibold text-slate-900">{c.name}</td>
                        <td className="py-2.5 pr-4 text-slate-600">{c.config_path}</td>
                        <td className="py-2.5 pr-4">
                          {c.injected ? (
                            <span className="text-teal-700 font-semibold">MANAGED BY GEMMUX</span>
                          ) : c.exists ? (
                            <span className="text-slate-700">Detected</span>
                          ) : (
                            <span className="text-slate-400">Not initialized</span>
                          )}
                        </td>
                        <td className="py-2.5 text-right space-x-2">
                          <button
                            onClick={() => void injectClientTool(c.id)}
                            className="bg-slate-900 text-white px-2.5 py-1 hover:bg-blue-700 cursor-pointer"
                          >
                            Inject
                          </button>
                          {c.backup_available && (
                            <button
                              onClick={() => void restoreClientTool(c.id)}
                              className="border border-slate-300 px-2.5 py-1 hover:border-slate-900 cursor-pointer"
                            >
                              Restore Backup
                            </button>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          </div>
        )}

        {tab === 'yaml' && (
          <div className="space-y-4">
            <div className="border-l-4 border-amber-600 bg-amber-50/70 p-4 flex items-start gap-3">
              <ShieldAlert className="w-4 h-4 text-amber-800 shrink-0 mt-0.5" />
              <div className="text-xs text-amber-950 space-y-1">
                <div className="font-semibold">Raw Configuration Warning</div>
                <p>
                  This view loads the raw <code className="font-mono">config.yaml</code> from disk, which may contain
                  inline credentials or <code className="font-mono">${'{ENV_VAR}'}</code> /{' '}
                  <code className="font-mono">file://</code> secret references. Saving overwrites{' '}
                  <code className="font-mono">config.yaml</code> atomically after validation.
                </p>
              </div>
            </div>
            <div className="flex items-center justify-between gap-4">
              <p className="text-sm text-slate-600">
                Single source of truth. Saving atomically validates and writes{' '}
                <code className="font-mono">config.yaml</code> (also watched via <code className="font-mono">fsnotify</code>).
              </p>
              <button
                onClick={() => void saveYAML()}
                disabled={yamlLoading}
                className="bg-slate-900 text-white px-4 py-2 text-xs font-mono hover:bg-blue-700 cursor-pointer disabled:opacity-50"
              >
                {yamlLoading ? 'Loading config.yaml…' : 'Validate & Save config.yaml'}
              </button>
            </div>
            <textarea
              value={yamlText}
              onChange={(e) => setYamlText(e.target.value)}
              spellCheck={false}
              disabled={yamlLoading}
              placeholder={yamlLoading ? 'Loading config.yaml…' : ''}
              className="w-full h-[540px] border border-slate-300 p-4 font-mono text-xs leading-relaxed focus:border-blue-600 focus:outline-none disabled:bg-slate-50"
            />
          </div>
        )}
      </main>
    </div>
  )
}

function MetricBox({
  label,
  value,
  note,
  accent = 'text-slate-900',
}: {
  label: string
  value: string
  note?: string
  accent?: string
}) {
  return (
    <div className="border-l border-slate-300 pl-4">
      <div className="font-mono text-xs uppercase tracking-wide text-slate-500 mb-1">{label}</div>
      <div className={`text-2xl lg:text-3xl font-bold tracking-tight ${accent}`}>{value}</div>
      {note && <div className="font-mono text-xs text-slate-500 mt-1">{note}</div>}
    </div>
  )
}
