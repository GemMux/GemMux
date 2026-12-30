import { useCallback, useEffect, useState } from 'react'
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
  state: 'healthy' | 'rpm_cooldown' | 'rpd_sleep' | 'dead'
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
  output_tokens: number
  thinking_tokens: number
  cost_micro_usd: number
  status_code: number
  latency_ms: number
  created_at: string
}

interface GemMuxConfig {
  server: { listen: string; sqlite_path: string }
  upstreams: {
    aistudio: Array<{
      id: string
      name: string
      enabled: boolean
      priority: number
      base_url?: string
      proxy_url?: string
      keys: Array<{ id: string; api_key: string; project_id?: string; tier?: string; enabled: boolean }>
    }>
    vertex: Array<{
      id: string
      name: string
      enabled: boolean
      priority: number
      project_id: string
      default_location?: string
      gcs_bucket?: string
      proxy_url?: string
      auth_type: string
      budget?: { daily_usd?: number; monthly_usd?: number; max_concurrency?: number; max_bg_concurrency?: number }
    }>
  }
  models: ModelConfig[]
  tokens: ClientToken[]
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

  // Model discovery state
  const [fetchedModels, setFetchedModels] = useState<Array<{ id: string; display_name: string; source: string }>>([])
  const [fetchingCh, setFetchingCh] = useState<string>('')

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
    setNewlyCreatedToken(null)
    setStatusMsg('')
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

  const refreshAll = useCallback(
    async (overrideSecret?: string) => {
      setLoading(true)
      try {
        const [dRes, cRes, pRes, uRes, lRes, fRes, wRes, cliRes] = await Promise.all([
          apiFetch('/api/admin/v1/dashboard', undefined, overrideSecret),
          apiFetch('/api/admin/v1/config', undefined, overrideSecret),
          apiFetch('/api/admin/v1/pricing', undefined, overrideSecret),
          apiFetch('/api/admin/v1/usage?limit=50', undefined, overrideSecret),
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
        const lJson = await lRes.json()
        setLiveSessions(lJson.sessions || [])
        setFilesStatus(await fRes.json())
        const wJson = await wRes.json()
        setWasmPlugins(wJson.plugins || [])
        const cliJson = await cliRes.json()
        setDesktopClients(cliJson.clients || [])
        setAuthed(true)
        setAuthError('')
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
    } catch (err) {
      setStatusMsg(`Fetch failed: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      setFetchingCh('')
    }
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

  const totalDailyUSD = (dashboard?.scopes || [])
    .filter((s) => s.scope_type === 'channel')
    .reduce((acc, s) => acc + s.daily_spent_usd, 0)
  const totalDepositUSD = (dashboard?.scopes || [])
    .filter((s) => s.scope_type === 'channel')
    .reduce((acc, s) => acc + s.inflight_deposit_usd, 0)
  const totalInflight = (dashboard?.scopes || [])
    .filter((s) => s.scope_type === 'channel')
    .reduce((acc, s) => acc + s.inflight_concurrency + s.inflight_bg_concurrency, 0)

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
        <div className="flex items-center gap-3">
          {statusMsg && (
            <span className="text-xs font-mono text-teal-800 border-l-2 border-teal-600 pl-2.5">{statusMsg}</span>
          )}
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

            <section>
              <h2 className="text-lg font-bold mb-3 flex items-center gap-2">
                <ShieldAlert className="w-4 h-4 text-blue-700" />
                Passive Key Pool Health
              </h2>
              <div className="overflow-x-auto border-t-2 border-b-2 border-slate-900">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-slate-900 text-left font-mono text-xs text-slate-700">
                      <th className="py-2.5 pr-4">Backend</th>
                      <th className="py-2.5 pr-4">Channel</th>
                      <th className="py-2.5 pr-4">Key ID</th>
                      <th className="py-2.5 pr-4">State</th>
                      <th className="py-2.5">Detail / Cooldown Until</th>
                    </tr>
                  </thead>
                  <tbody>
                    {dashboard.health.length === 0 ? (
                      <tr>
                        <td colSpan={5} className="py-4 text-slate-500 font-mono text-xs">
                          No upstream credentials configured yet. Edit config.yaml or open Upstreams.
                        </td>
                      </tr>
                    ) : (
                      dashboard.health.map((h) => (
                        <tr key={h.unique_key} className="border-b border-slate-200 last:border-0">
                          <td className="py-2.5 pr-4 font-mono text-xs uppercase">{h.backend_family}</td>
                          <td className="py-2.5 pr-4 font-mono text-xs">{h.channel_id}</td>
                          <td className="py-2.5 pr-4 font-mono text-xs">{h.key_id}</td>
                          <td className="py-2.5 pr-4">
                            <span
                              className={`font-mono text-xs font-semibold ${
                                h.state === 'healthy'
                                  ? 'text-teal-700'
                                  : h.state === 'dead'
                                    ? 'text-red-700'
                                    : 'text-amber-700'
                              }`}
                            >
                              {h.state}
                            </span>
                          </td>
                          <td className="py-2.5 font-mono text-xs text-slate-600">
                            {h.reason || 'Ready'} {h.cooldown_until ? `(${h.cooldown_until})` : ''}
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </section>

            <section>
              <h2 className="text-lg font-bold mb-3 flex items-center gap-2">
                <Database className="w-4 h-4 text-teal-700" />
                Recent Settled Usage Ledger (SQLite WAL)
              </h2>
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
                          No requests settled yet.
                        </td>
                      </tr>
                    ) : (
                      usage.map((u) => (
                        <tr key={u.id} className="border-b border-slate-200 last:border-0 font-mono text-xs">
                          <td className="py-2 pr-4 text-slate-600">{u.created_at.replace('T', ' ').slice(0, 19)}</td>
                          <td className="py-2 pr-4">{u.token_id}</td>
                          <td className="py-2 pr-4">
                            {u.channel_id} <span className="text-slate-400">({u.backend_family})</span>
                          </td>
                          <td className="py-2 pr-4 text-blue-800">{u.model}</td>
                          <td className="py-2 pr-4 text-right">
                            {u.prompt_tokens} / {u.cached_tokens} / {u.output_tokens + u.thinking_tokens}
                          </td>
                          <td className="py-2 pr-4 text-right text-slate-900 font-semibold">
                            ${(u.cost_micro_usd / 1_000_000).toFixed(6)}
                          </td>
                          <td className="py-2 text-right text-slate-600">{u.latency_ms} ms</td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </section>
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
            <section>
              <h2 className="text-lg font-bold mb-1">Google AI Studio Channels</h2>
              <p className="text-sm text-slate-600 mb-4">
                Supports custom <code className="font-mono">base_url</code> reverse proxies,{' '}
                <code className="font-mono">SOCKS5/HTTP(S)</code> proxies, and multi-key pools with Pacific-Midnight RPD
                sleep.
              </p>
              <div className="space-y-4">
                {cfg.upstreams.aistudio.map((ch) => (
                  <div key={ch.id} className="border-t border-slate-300 pt-4 flex flex-wrap justify-between gap-4">
                    <div>
                      <div className="font-semibold text-base">
                        {ch.name || ch.id}{' '}
                        <span className="font-mono text-xs text-blue-800 ml-2">P{ch.priority}</span>
                        <span className="font-mono text-xs text-slate-500 ml-2">
                          {ch.enabled ? 'ENABLED' : 'DISABLED'}
                        </span>
                      </div>
                      <div className="font-mono text-xs text-slate-600 mt-1">
                        Base URL: {ch.base_url || 'https://generativelanguage.googleapis.com'} · Proxy:{' '}
                        {sanitizeProxyURL(ch.proxy_url) || 'direct'} · Keys: {ch.keys.length}
                      </div>
                    </div>
                    <button
                      onClick={() => void fetchUpstreamModels(ch.id)}
                      disabled={fetchingCh === ch.id}
                      className="inline-flex items-center gap-1.5 border border-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white cursor-pointer h-fit"
                    >
                      <Download className="w-3.5 h-3.5" />
                      {fetchingCh === ch.id ? 'Fetching...' : 'Fetch Live Models'}
                    </button>
                  </div>
                ))}
              </div>
            </section>

            <section>
              <h2 className="text-lg font-bold mb-1">Google Cloud Vertex AI Channels</h2>
              <p className="text-sm text-slate-600 mb-4">
                Uses official <code className="font-mono">googleapis.com</code> regional endpoints with unified{' '}
                <code className="font-mono">proxy_url</code> tunneling and fixed-tier deposit hard budget caps.
              </p>
              <div className="space-y-4">
                {cfg.upstreams.vertex.length === 0 ? (
                  <div className="text-xs font-mono text-slate-500 border-t border-slate-200 pt-3">
                    No Vertex AI channels configured. Add one in the config.yaml tab.
                  </div>
                ) : (
                  cfg.upstreams.vertex.map((ch) => (
                    <div key={ch.id} className="border-t border-slate-300 pt-4 flex flex-wrap justify-between gap-4">
                      <div>
                        <div className="font-semibold text-base">
                          {ch.name || ch.id}{' '}
                          <span className="font-mono text-xs text-teal-800 ml-2">P{ch.priority}</span>
                          <span className="font-mono text-xs text-slate-500 ml-2">
                            {ch.enabled ? 'ENABLED' : 'DISABLED'}
                          </span>
                        </div>
                        <div className="font-mono text-xs text-slate-600 mt-1">
                          Project: {ch.project_id} · Location: {ch.default_location || 'global'} · Auth: {ch.auth_type}{' '}
                          · Proxy: {sanitizeProxyURL(ch.proxy_url) || 'direct'}
                        </div>
                        {ch.budget && (
                          <div className="font-mono text-xs text-blue-800 mt-1">
                            Budget Cap: Daily ${ch.budget.daily_usd || 0} / Monthly ${ch.budget.monthly_usd || 0} ·
                            Max Conc: {ch.budget.max_concurrency || '∞'} (BG: {ch.budget.max_bg_concurrency || '∞'})
                          </div>
                        )}
                      </div>
                      <button
                        onClick={() => void fetchUpstreamModels(ch.id)}
                        disabled={fetchingCh === ch.id}
                        className="inline-flex items-center gap-1.5 border border-slate-900 px-3 py-1.5 text-xs font-mono hover:bg-slate-900 hover:text-white cursor-pointer h-fit"
                      >
                        <Download className="w-3.5 h-3.5" />
                        Discover Vertex Models
                      </button>
                    </div>
                  ))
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
