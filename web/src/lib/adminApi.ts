import {
  buildUsagePath,
  type DashboardData,
  type DesktopClient,
  type FilesStatus,
  type GemMuxConfig,
  type LiveSession,
  type ModelConfig,
  type PricingSpec,
  type PricingSyncStatus,
  type RegistryPlugin,
  type Tab,
  type UsageFilters,
  type UsageLog,
  type WASMPlugin,
} from '../types'

export type AdminResourceKey =
  | 'dashboard'
  | 'config'
  | 'pricing'
  | 'usage'
  | 'live'
  | 'files'
  | 'plugins'
  | 'desktopClients'
  | 'yaml'

export type ApiFetchFn = (
  path: string,
  init?: RequestInit,
  overrideSecret?: string,
) => Promise<Response>

export interface ResourceFetchOptions {
  signal?: AbortSignal
  overrideSecret?: string
}

export interface PricingResponse {
  pricing: PricingSpec[]
  sync_status?: PricingSyncStatus
  price_sync_url?: string
}

export interface PricingSyncResponse {
  synced?: number
  sync_status?: PricingSyncStatus
  pricing?: PricingSpec[]
}

export interface UsageResponse {
  logs: UsageLog[]
  next_before_id: number | null
}

export interface ModelsUpsertResponse {
  models?: ModelConfig[]
}

export interface PluginsMutationResponse {
  plugin?: WASMPlugin
  plugins?: WASMPlugin[]
  registry_plugins?: RegistryPlugin[]
}

export interface PluginsStatusResponse {
  plugins: WASMPlugin[]
  registry_plugins?: RegistryPlugin[]
}

export interface ChangeSecretResponse {
  status?: string
  must_change_admin_secret?: boolean
}

export interface AuthStatusResponse {
  must_change_admin_secret: boolean
}

export const TAB_RESOURCES: Record<Tab, readonly AdminResourceKey[]> = {
  overview: ['dashboard', 'config', 'usage'],
  livefiles: ['live', 'files'],
  upstreams: ['dashboard', 'config'],
  models: ['config', 'pricing'],
  tokens: ['config'],
  plugins: ['plugins', 'desktopClients'],
  yaml: ['yaml'],
}

export function getTabResources(
  tab: Tab,
  options?: { includeDashboard?: boolean },
): AdminResourceKey[] {
  const resources: AdminResourceKey[] = []
  if (options?.includeDashboard) {
    resources.push('dashboard')
  }
  for (const key of TAB_RESOURCES[tab]) {
    if (!resources.includes(key)) {
      resources.push(key)
    }
  }
  return resources
}

export function isAbortError(err: unknown): boolean {
  if (err instanceof DOMException && err.name === 'AbortError') return true
  if (err instanceof Error && err.name === 'AbortError') return true
  return false
}

export class ResourceAbortRegistry {
  private readonly controllers = new Map<AdminResourceKey, AbortController>()

  nextSignal(key: AdminResourceKey): AbortSignal {
    const prev = this.controllers.get(key)
    if (prev) {
      prev.abort()
    }
    const controller = new AbortController()
    this.controllers.set(key, controller)
    return controller.signal
  }

  isCurrent(key: AdminResourceKey, signal: AbortSignal): boolean {
    return this.controllers.get(key)?.signal === signal
  }

  abort(key: AdminResourceKey): void {
    const prev = this.controllers.get(key)
    if (prev) {
      prev.abort()
      this.controllers.delete(key)
    }
  }

  abortAll(): void {
    for (const controller of this.controllers.values()) {
      controller.abort()
    }
    this.controllers.clear()
  }
}

export async function fetchAuthStatus(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<AuthStatusResponse> {
  const res = await apiFetch(
    '/api/admin/v1/auth/status',
    { signal: opts?.signal },
    opts?.overrideSecret,
  )
  const json = (await res.json()) as { must_change_admin_secret?: boolean }
  return {
    must_change_admin_secret: Boolean(json.must_change_admin_secret),
  }
}

export async function fetchDashboard(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<DashboardData> {
  const res = await apiFetch('/api/admin/v1/dashboard', { signal: opts?.signal }, opts?.overrideSecret)
  return (await res.json()) as DashboardData
}

export async function fetchConfig(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<GemMuxConfig> {
  const res = await apiFetch('/api/admin/v1/config', { signal: opts?.signal }, opts?.overrideSecret)
  return (await res.json()) as GemMuxConfig
}

export async function fetchPricing(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<PricingResponse> {
  const res = await apiFetch('/api/admin/v1/pricing', { signal: opts?.signal }, opts?.overrideSecret)
  const json = (await res.json()) as {
    pricing?: PricingSpec[]
    sync_status?: PricingSyncStatus
    price_sync_url?: string
  }
  return {
    pricing: json.pricing || [],
    sync_status: json.sync_status,
    price_sync_url: json.price_sync_url,
  }
}

export async function fetchUsage(
  apiFetch: ApiFetchFn,
  filters: UsageFilters,
  beforeID: number | null,
  opts?: ResourceFetchOptions,
): Promise<UsageResponse> {
  const res = await apiFetch(
    buildUsagePath(filters, beforeID),
    { signal: opts?.signal },
    opts?.overrideSecret,
  )
  const json = (await res.json()) as { logs?: UsageLog[]; next_before_id?: unknown }
  return {
    logs: json.logs || [],
    next_before_id:
      typeof json.next_before_id === 'number' && json.next_before_id > 0
        ? json.next_before_id
        : null,
  }
}

export async function fetchLiveSessions(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<LiveSession[]> {
  const res = await apiFetch('/api/admin/v1/live', { signal: opts?.signal }, opts?.overrideSecret)
  const json = (await res.json()) as { sessions?: LiveSession[] }
  return json.sessions || []
}

export async function fetchFilesStatus(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<FilesStatus> {
  const res = await apiFetch('/api/admin/v1/files', { signal: opts?.signal }, opts?.overrideSecret)
  return (await res.json()) as FilesStatus
}

export async function fetchPlugins(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<PluginsStatusResponse> {
  const res = await apiFetch('/api/admin/v1/plugins', { signal: opts?.signal }, opts?.overrideSecret)
  const json = (await res.json()) as {
    plugins?: WASMPlugin[]
    registry_plugins?: RegistryPlugin[]
  }
  return {
    plugins: json.plugins || [],
    ...(Array.isArray(json.registry_plugins) ? { registry_plugins: json.registry_plugins } : {}),
  }
}

export async function fetchDesktopClients(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<DesktopClient[]> {
  const res = await apiFetch(
    '/api/admin/v1/desktop/clients',
    { signal: opts?.signal },
    opts?.overrideSecret,
  )
  const json = (await res.json()) as { clients?: DesktopClient[] }
  return json.clients || []
}

export async function fetchConfigYAML(
  apiFetch: ApiFetchFn,
  opts?: ResourceFetchOptions,
): Promise<string> {
  const res = await apiFetch(
    '/api/admin/v1/config/yaml',
    { signal: opts?.signal },
    opts?.overrideSecret,
  )
  return await res.text()
}

export function applyModelsToDashboard(
  dashboard: DashboardData | null,
  models: ModelConfig[],
): DashboardData | null {
  if (!dashboard) return dashboard
  return {
    ...dashboard,
    summary: {
      ...dashboard.summary,
      total_models: models.length,
      enabled_models: models.filter((m) => m.enabled).length,
    },
  }
}

export function applyTokensToDashboard(
  dashboard: DashboardData | null,
  tokens: Array<{ enabled: boolean }>,
): DashboardData | null {
  if (!dashboard) return dashboard
  return {
    ...dashboard,
    summary: {
      ...dashboard.summary,
      active_tokens: tokens.filter((t) => t.enabled).length,
    },
  }
}

export function upsertDesktopClient(
  clients: DesktopClient[],
  updated: DesktopClient,
): DesktopClient[] {
  if (clients.some((c) => c.id === updated.id)) {
    return clients.map((c) => (c.id === updated.id ? updated : c))
  }
  return [...clients, updated]
}
