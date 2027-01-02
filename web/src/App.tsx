import { useCallback, useEffect, useRef, useState } from 'react'
import { Lock, Moon, Sun } from 'lucide-react'
import {
  ADMIN_SECRET_STORAGE_KEY,
  DEFAULT_USAGE_FILTERS,
  REDACTED_SENTINEL,
  buildUsagePath,
  readURLState,
  writeURLState,
  type AIStudioChannelConfig,
  type AIStudioEditorState,
  type AIStudioKeyConfig,
  type ChannelBudgetConfig,
  type ClientToken,
  type ConfirmRequest,
  type DashboardData,
  type DesktopClient,
  type DiscoveredModel,
  type FilesStatus,
  type GemMuxConfig,
  type LiveSession,
  type ModelConfig,
  type PricingSpec,
  type PricingSyncStatus,
  type ProbeBannerState,
  type RegistryPlugin,
  type ScopeViewMode,
  type Tab,
  type ToastMessage,
  type UpstreamProbeResult,
  type UsageFilters,
  type UsageLog,
  type VertexChannelConfig,
  type VertexEditorState,
  type WASMPlugin,
} from './types'
import { copyToClipboard, formatErrorMessage, isRedactedSecret, useTheme } from './lib/format'
import { validateServiceAccountJSON } from './lib/serviceAccountValidation'
import { useUpstreamDraft } from './lib/useUpstreamDraft'
import {
  ResourceAbortRegistry,
  applyModelsToDashboard,
  applyTokensToDashboard,
  fetchAuthStatus,
  fetchConfig,
  fetchConfigYAML,
  fetchDashboard,
  fetchDesktopClients,
  fetchFilesStatus,
  fetchLiveSessions,
  fetchPlugins,
  fetchPricing,
  fetchUsage,
  getTabResources,
  isAbortError,
  upsertDesktopClient,
  type AdminResourceKey,
  type ChangeSecretResponse,
  type ModelsUpsertResponse,
  type PluginsMutationResponse,
  type PricingSyncResponse,
} from './lib/adminApi'
import { Shell } from './components/Shell'
import { ConfirmDialog } from './components/ConfirmDialog'
import { ForceChangeSecretModal } from './components/ForceChangeSecretModal'
import { OverviewView } from './views/OverviewView'
import { LiveFilesView } from './views/LiveFilesView'
import { UpstreamsView } from './views/UpstreamsView'
import { ModelsPricingView } from './views/ModelsPricingView'
import { TokensView } from './views/TokensView'
import { PluginsCLIView } from './views/PluginsCLIView'
import { type PluginInstallPermissions } from './components/PluginPermissionModal'
import { YamlConfigView } from './views/YamlConfigView'

export default function App() {
  const { theme, toggleTheme } = useTheme()
  const initialURL = useRef(readURLState())

  const [secret, setSecret] = useState<string>(() => {
    localStorage.removeItem(ADMIN_SECRET_STORAGE_KEY)
    return sessionStorage.getItem(ADMIN_SECRET_STORAGE_KEY) || ''
  })
  const [secretInput, setSecretInput] = useState<string>(secret)
  const [authed, setAuthed] = useState<boolean>(false)
  const [mustChangeSecret, setMustChangeSecret] = useState<boolean>(false)
  const [authError, setAuthError] = useState<string>('')

  const [tab, setTab] = useState<Tab>(initialURL.current.tab)
  const [scopeView, setScopeView] = useState<ScopeViewMode>(initialURL.current.scopeView)
  const [usageFilters, setUsageFilters] = useState<UsageFilters>(initialURL.current.usageFilters)
  const [requestIDInput, setRequestIDInput] = useState<string>(
    initialURL.current.usageFilters.request_id,
  )

  const [dashboard, setDashboard] = useState<DashboardData | null>(null)
  const [cfg, setCfg] = useState<GemMuxConfig | null>(null)
  const [pricing, setPricing] = useState<PricingSpec[]>([])
  const [pricingSyncStatus, setPricingSyncStatus] = useState<PricingSyncStatus | null>(null)
  const [pricingSyncURL, setPricingSyncURL] = useState<string>('')
  const [serverPriceSyncURL, setServerPriceSyncURL] = useState<string>('')
  const [syncingPricing, setSyncingPricing] = useState<boolean>(false)
  const [usage, setUsage] = useState<UsageLog[]>([])
  const [liveSessions, setLiveSessions] = useState<LiveSession[]>([])
  const [filesStatus, setFilesStatus] = useState<FilesStatus | null>(null)
  const [wasmPlugins, setWasmPlugins] = useState<WASMPlugin[]>([])
  const [registryPlugins, setRegistryPlugins] = useState<RegistryPlugin[]>([])
  const [loadingRegistry, setLoadingRegistry] = useState<boolean>(false)
  const [registryFetched, setRegistryFetched] = useState<boolean>(false)
  const [registryError, setRegistryError] = useState<string>('')
  const [reloadingPlugins, setReloadingPlugins] = useState<boolean>(false)
  const [togglingPlugin, setTogglingPlugin] = useState<string>('')
  const [installingPlugin, setInstallingPlugin] = useState<string>('')
  const [desktopClients, setDesktopClients] = useState<DesktopClient[]>([])

  // YAML editor state
  const [yamlText, setYamlText] = useState<string>('')
  const [savedYamlText, setSavedYamlText] = useState<string>('')
  const [yamlLoading, setYamlLoading] = useState<boolean>(false)
  const [yamlSaving, setYamlSaving] = useState<boolean>(false)
  const [yamlError, setYamlError] = useState<string>('')

  // Operational UI state
  const [toast, setToast] = useState<ToastMessage | null>(null)
  const [confirmReq, setConfirmReq] = useState<ConfirmRequest | null>(null)
  const [loading, setLoading] = useState<boolean>(false)
  const [autoRefresh, setAutoRefresh] = useState<boolean>(false)
  const [resettingKey, setResettingKey] = useState<string>('')
  const [usageBeforeID, setUsageBeforeID] = useState<number | null>(null)
  const [usageCursorStack, setUsageCursorStack] = useState<Array<number | null>>([])
  const [usageNextBeforeID, setUsageNextBeforeID] = useState<number | null>(null)
  const [usageLoading, setUsageLoading] = useState<boolean>(false)
  const [selectedUsage, setSelectedUsage] = useState<UsageLog | null>(null)

  // Upstreams editor & discovery state
  const [fetchedModels, setFetchedModels] = useState<DiscoveredModel[]>([])
  const [fetchingCh, setFetchingCh] = useState<string>('')
  const upstreamDraft = useUpstreamDraft()
  const [rowProbes, setRowProbes] = useState<Record<string, ProbeBannerState>>({})
  const [savingUpstream, setSavingUpstream] = useState<boolean>(false)

  // Tokens & clipboard
  const [newlyCreatedToken, setNewlyCreatedToken] = useState<ClientToken | null>(null)
  const [copiedKey, setCopiedKey] = useState<string>('')

  const usageFiltersRef = useRef<UsageFilters>(usageFilters)
  usageFiltersRef.current = usageFilters
  const usageBeforeIDRef = useRef<number | null>(usageBeforeID)
  usageBeforeIDRef.current = usageBeforeID
  const overviewPollInFlightRef = useRef<boolean>(false)
  const usageQueryInitializedRef = useRef<boolean>(false)
  const lastFetchedUsagePathRef = useRef<string>('')
  const lastLoadedTabRef = useRef<Tab | null>(null)
  const globalLoadingCountRef = useRef<number>(0)
  const abortRegistryRef = useRef<ResourceAbortRegistry>(new ResourceAbortRegistry())
  const toastTimerRef = useRef<number | null>(null)

  const yamlDirty = tab === 'yaml' && !yamlLoading && yamlText !== savedYamlText

  const notify = useCallback((kind: ToastMessage['kind'], text: string) => {
    const id = Date.now()
    setToast({ id, kind, text })
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
      toastTimerRef.current = null
    }
    if (kind !== 'error') {
      toastTimerRef.current = window.setTimeout(() => {
        setToast((cur) => (cur?.id === id ? null : cur))
      }, 5000)
    }
  }, [])

  const clearSession = useCallback(() => {
    abortRegistryRef.current.abortAll()
    sessionStorage.removeItem(ADMIN_SECRET_STORAGE_KEY)
    localStorage.removeItem(ADMIN_SECRET_STORAGE_KEY)
    setAuthed(false)
    setMustChangeSecret(false)
    setSecret('')
    setSecretInput('')
    setCfg(null)
    setYamlText('')
    setSavedYamlText('')
    setYamlError('')
    setYamlLoading(false)
    setDashboard(null)
    setPricing([])
    setPricingSyncStatus(null)
    setPricingSyncURL('')
    setServerPriceSyncURL('')
    setUsage([])
    setLiveSessions([])
    setFilesStatus(null)
    setWasmPlugins([])
    setRegistryPlugins([])
    setRegistryFetched(false)
    setRegistryError('')
    setReloadingPlugins(false)
    setTogglingPlugin('')
    setInstallingPlugin('')
    setDesktopClients([])
    setFetchedModels([])
    upstreamDraft.clearDraft()
    setRowProbes({})
    setNewlyCreatedToken(null)
    setToast(null)
    setAutoRefresh(false)
    setResettingKey('')
    setUsageBeforeID(null)
    setUsageCursorStack([])
    setUsageNextBeforeID(null)
    setUsageLoading(false)
    setSelectedUsage(null)
    usageQueryInitializedRef.current = false
    lastFetchedUsagePathRef.current = ''
    lastLoadedTabRef.current = null
  }, [upstreamDraft.clearDraft])

  useEffect(() => {
    const registry = abortRegistryRef.current
    return () => {
      registry.abortAll()
    }
  }, [])

  const apiFetch = useCallback(
    async (path: string, init?: RequestInit, overrideSecret?: string) => {
      const s = overrideSecret ?? secret
      const headers = new Headers(init?.headers || {})
      if (s) headers.set('X-Admin-Secret', s)
      const res = await fetch(path, { ...init, headers, signal: init?.signal })
      if (res.status === 401) {
        clearSession()
        throw new Error('Admin secret rejected (401)')
      }
      if (res.status === 403) {
        const text = await res.text()
        try {
          const parsed = JSON.parse(text) as { must_change_admin_secret?: boolean; error?: string }
          if (parsed.must_change_admin_secret) {
            setMustChangeSecret(true)
            setAuthed(true)
            throw new Error(parsed.error || 'Default admin secret rotation required')
          }
        } catch (parseErr) {
          if (parseErr instanceof Error && parseErr.message !== text) {
            throw parseErr
          }
        }
        throw new Error(text || 'HTTP 403')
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
      const signal = abortRegistryRef.current.nextSignal('usage')
      lastFetchedUsagePathRef.current = buildUsagePath(filters, beforeID)
      setUsageLoading(true)
      try {
        const uJson = await fetchUsage(apiFetch, filters, beforeID, { signal, overrideSecret })
        if (signal.aborted) return
        setUsage(uJson.logs)
        setUsageNextBeforeID(uJson.next_before_id)
        usageQueryInitializedRef.current = true
      } catch (err) {
        if (isAbortError(err) || signal.aborted) return
        notify('error', `Failed to load usage logs: ${formatErrorMessage(err)}`)
      } finally {
        if (abortRegistryRef.current.isCurrent('usage', signal)) {
          setUsageLoading(false)
        }
      }
    },
    [apiFetch, notify],
  )

  const loadYAML = useCallback(
    async (
      overrideSecret?: string,
      options?: { throwOnError?: boolean; notifyOnError?: boolean },
    ): Promise<AbortSignal> => {
      const signal = abortRegistryRef.current.nextSignal('yaml')
      setYamlLoading(true)
      setYamlError('')
      try {
        const text = await fetchConfigYAML(apiFetch, { signal, overrideSecret })
        if (signal.aborted) return signal
        setYamlText(text)
        setSavedYamlText(text)
      } catch (err) {
        if (isAbortError(err) || signal.aborted) return signal
        const msg = formatErrorMessage(err)
        setYamlError(`Failed to load config.yaml: ${msg}`)
        if (options?.notifyOnError ?? true) {
          notify('error', `Failed to load config.yaml: ${msg}`)
        }
        if (options?.throwOnError) {
          throw err
        }
      } finally {
        if (abortRegistryRef.current.isCurrent('yaml', signal)) {
          setYamlLoading(false)
        }
      }
      return signal
    },
    [apiFetch, notify],
  )

  const loadResources = useCallback(
    async (
      resources: readonly AdminResourceKey[],
      options?: {
        overrideSecret?: string
        showGlobalLoading?: boolean
        notifyErrors?: boolean
      },
    ): Promise<{ aborted: boolean }> => {
      const showGlobalLoading = options?.showGlobalLoading ?? true
      const notifyErrors = options?.notifyErrors ?? true
      const overrideSecret = options?.overrideSecret

      if (showGlobalLoading) {
        globalLoadingCountRef.current += 1
        setLoading(true)
      }

      const signals = new Map<AdminResourceKey, AbortSignal>()
      try {
        await Promise.all(
          resources.map(async (key) => {
            if (key === 'yaml') {
              const signal = await loadYAML(overrideSecret, {
                throwOnError: true,
                notifyOnError: false,
              })
              signals.set('yaml', signal)
              return
            }

            const signal = abortRegistryRef.current.nextSignal(key)
            signals.set(key, signal)

            try {
              switch (key) {
                case 'dashboard': {
                  const data = await fetchDashboard(apiFetch, { signal, overrideSecret })
                  if (!signal.aborted) setDashboard(data)
                  break
                }
                case 'config': {
                  const data = await fetchConfig(apiFetch, { signal, overrideSecret })
                  if (!signal.aborted) setCfg(data)
                  break
                }
                case 'pricing': {
                  const data = await fetchPricing(apiFetch, { signal, overrideSecret })
                  if (signal.aborted) break
                  setPricing(data.pricing)
                  if (data.sync_status) setPricingSyncStatus(data.sync_status)
                  const srvURL = typeof data.price_sync_url === 'string' ? data.price_sync_url : ''
                  setServerPriceSyncURL(srvURL)
                  if (srvURL) {
                    setPricingSyncURL((prev) => prev || srvURL)
                  }
                  break
                }
                case 'usage': {
                  const filters = usageFiltersRef.current
                  const beforeID = usageBeforeIDRef.current
                  lastFetchedUsagePathRef.current = buildUsagePath(filters, beforeID)
                  const data = await fetchUsage(apiFetch, filters, beforeID, {
                    signal,
                    overrideSecret,
                  })
                  if (signal.aborted) break
                  setUsage(data.logs)
                  setUsageNextBeforeID(data.next_before_id)
                  usageQueryInitializedRef.current = true
                  break
                }
                case 'live': {
                  const sessions = await fetchLiveSessions(apiFetch, { signal, overrideSecret })
                  if (!signal.aborted) setLiveSessions(sessions)
                  break
                }
                case 'files': {
                  const status = await fetchFilesStatus(apiFetch, { signal, overrideSecret })
                  if (!signal.aborted) setFilesStatus(status)
                  break
                }
                case 'plugins': {
                  const data = await fetchPlugins(apiFetch, { signal, overrideSecret })
                  if (signal.aborted) break
                  setWasmPlugins(data.plugins)
                  if (Array.isArray(data.registry_plugins)) {
                    setRegistryPlugins(data.registry_plugins)
                    setRegistryFetched(true)
                  }
                  break
                }
                case 'desktopClients': {
                  const clients = await fetchDesktopClients(apiFetch, { signal, overrideSecret })
                  if (!signal.aborted) setDesktopClients(clients)
                  break
                }
              }
            } catch (err) {
              if (isAbortError(err) || signal.aborted) return
              throw err
            }
          }),
        )

        const allAborted =
          signals.size > 0 && Array.from(signals.values()).every((sig) => sig.aborted)
        return { aborted: allAborted }
      } catch (err) {
        if (isAbortError(err)) return { aborted: true }
        const msg = formatErrorMessage(err)
        if (notifyErrors) {
          notify('error', `Refresh failed: ${msg}`)
        }
        throw err
      } finally {
        if (showGlobalLoading) {
          globalLoadingCountRef.current = Math.max(0, globalLoadingCountRef.current - 1)
          setLoading(globalLoadingCountRef.current > 0)
        }
      }
    },
    [apiFetch, loadYAML, notify],
  )

  const bootstrapSession = useCallback(
    async (activeTab: Tab, overrideSecret?: string) => {
      globalLoadingCountRef.current += 1
      setLoading(true)
      try {
        // Check /auth/status first so default-secret logins enter the standalone
        // rotation gate without firing privileged API calls or mounting the console.
        const status = await fetchAuthStatus(apiFetch, { overrideSecret })
        if (status.must_change_admin_secret) {
          setMustChangeSecret(true)
          setAuthed(true)
          setAuthError('')
          return
        }
        setMustChangeSecret(false)
        const resources = getTabResources(activeTab, { includeDashboard: true })
        const { aborted } = await loadResources(resources, {
          overrideSecret,
          showGlobalLoading: false,
          notifyErrors: false,
        })
        if (aborted) return
        lastLoadedTabRef.current = activeTab
        setAuthed(true)
        setAuthError('')
      } catch (err) {
        if (isAbortError(err)) return
        const msg = formatErrorMessage(err)
        setAuthError(msg)
      } finally {
        globalLoadingCountRef.current = Math.max(0, globalLoadingCountRef.current - 1)
        setLoading(globalLoadingCountRef.current > 0)
      }
    },
    [apiFetch, loadResources],
  )

  const refreshActiveTab = useCallback(
    async (activeTab: Tab) => {
      lastLoadedTabRef.current = activeTab
      const resources = getTabResources(activeTab)
      try {
        await loadResources(resources, { showGlobalLoading: true, notifyErrors: true })
      } catch {
        // Error toast already emitted by loadResources
      }
    },
    [loadResources],
  )

  const refreshOverview = useCallback(async () => {
    if (document.hidden || overviewPollInFlightRef.current) return
    overviewPollInFlightRef.current = true
    const dashSignal = abortRegistryRef.current.nextSignal('dashboard')
    const usageSignal = abortRegistryRef.current.nextSignal('usage')
    const filters = usageFiltersRef.current
    const beforeID = usageBeforeIDRef.current
    lastFetchedUsagePathRef.current = buildUsagePath(filters, beforeID)
    try {
      const [dRes, uRes] = await Promise.all([
        fetchDashboard(apiFetch, { signal: dashSignal }),
        fetchUsage(apiFetch, filters, beforeID, { signal: usageSignal }),
      ])
      if (!dashSignal.aborted) {
        setDashboard(dRes)
      }
      if (!usageSignal.aborted) {
        setUsage(uRes.logs)
        setUsageNextBeforeID(uRes.next_before_id)
      }
    } catch (err) {
      if (isAbortError(err) || dashSignal.aborted || usageSignal.aborted) return
      notify('error', `Auto-refresh failed: ${formatErrorMessage(err)}`)
    } finally {
      overviewPollInFlightRef.current = false
    }
  }, [apiFetch, notify])

  // Initial login check if secret is in sessionStorage
  useEffect(() => {
    if (secret) {
      void bootstrapSession(tab, secret)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Sync tab, scopeView, and usageFilters to URL query params
  useEffect(() => {
    writeURLState({ tab, scopeView, usageFilters })
  }, [tab, scopeView, usageFilters])

  // Lazy-load resources when switching tabs and cancel/clear YAML when leaving yaml tab
  useEffect(() => {
    if (tab !== 'yaml') {
      abortRegistryRef.current.abort('yaml')
      setYamlText('')
      setSavedYamlText('')
      setYamlError('')
      setYamlLoading(false)
    }
    if (!authed || mustChangeSecret) return
    if (lastLoadedTabRef.current === tab) return
    void refreshActiveTab(tab)
  }, [authed, mustChangeSecret, tab, refreshActiveTab])

  // Guard browser unload when YAML has unsaved edits
  useEffect(() => {
    if (!yamlDirty) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [yamlDirty])

  // Debounce Request ID input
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

  // Fetch usage logs on filter or pagination change
  useEffect(() => {
    if (!authed || mustChangeSecret || tab !== 'overview' || !usageQueryInitializedRef.current) return
    const nextPath = buildUsagePath(usageFilters, usageBeforeID)
    if (nextPath === lastFetchedUsagePathRef.current) return
    void fetchUsagePage(usageFilters, usageBeforeID)
  }, [authed, mustChangeSecret, tab, usageFilters, usageBeforeID, fetchUsagePage])

  // Optional 5-second overview auto-refresh (visibility-aware)
  useEffect(() => {
    if (!authed || mustChangeSecret || !autoRefresh || tab !== 'overview' || dashboard?.must_change_admin_secret) return
    let intervalID: number | null = null

    const startPolling = () => {
      if (intervalID !== null) return
      intervalID = window.setInterval(() => {
        if (!document.hidden) {
          void refreshOverview()
        }
      }, 5000)
    }

    const stopPolling = () => {
      if (intervalID === null) return
      window.clearInterval(intervalID)
      intervalID = null
    }

    const onVisibilityChange = () => {
      if (document.hidden) {
        stopPolling()
      } else {
        void refreshOverview()
        startPolling()
      }
    }

    if (!document.hidden) {
      startPolling()
    }
    document.addEventListener('visibilitychange', onVisibilityChange)

    return () => {
      stopPolling()
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [authed, mustChangeSecret, autoRefresh, tab, dashboard?.must_change_admin_secret, refreshOverview])

  useEffect(() => {
    if (tab !== 'overview') setSelectedUsage(null)
  }, [tab])

  const handleSelectTab = (next: Tab) => {
    if (next === tab) return
    if (yamlDirty) {
      setConfirmReq({
        title: 'Leave config.yaml with unsaved changes?',
        description:
          'You have unsaved edits in config.yaml. Switching tabs will discard those unsaved changes.',
        confirmLabel: 'Discard & Switch',
        destructive: true,
        onConfirm: () => {
          setYamlText(savedYamlText)
          setTab(next)
        },
      })
      return
    }
    if (upstreamDraft.isDirty) {
      upstreamDraft.guardDiscard(
        () => setTab(next),
        setConfirmReq,
        {
          title: 'Leave Upstreams with unsaved changes?',
          description:
            'You have unsaved edits in the channel editor drawer. Switching tabs will discard those unsaved changes.',
          confirmLabel: 'Discard & Switch',
        },
      )
      return
    }
    if (upstreamDraft.draft && next !== 'upstreams') {
      upstreamDraft.clearDraft()
    }
    setTab(next)
  }

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    const trimmed = secretInput.trim()
    if (!trimmed) {
      setAuthError('Admin secret is required.')
      return
    }
    sessionStorage.setItem(ADMIN_SECRET_STORAGE_KEY, trimmed)
    setSecret(trimmed)
    await bootstrapSession(tab, trimmed)
  }

  const handleForcedSecretChange = async (newSecret: string) => {
    const res = await apiFetch('/api/admin/v1/auth/change-secret', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ current_secret: secret, new_secret: newSecret }),
    })
    const data = (await res.json()) as ChangeSecretResponse
    const stillMustChange =
      typeof data.must_change_admin_secret === 'boolean' ? data.must_change_admin_secret : false
    sessionStorage.setItem(ADMIN_SECRET_STORAGE_KEY, newSecret)
    setSecret(newSecret)
    setSecretInput(newSecret)
    setMustChangeSecret(stillMustChange)
    setDashboard((prev) =>
      prev
        ? {
            ...prev,
            must_change_admin_secret: stillMustChange,
          }
        : prev,
    )
    if (!stillMustChange) {
      const resources = getTabResources(tab, { includeDashboard: true })
      lastLoadedTabRef.current = tab
      try {
        await loadResources(resources, {
          overrideSecret: newSecret,
          showGlobalLoading: true,
          notifyErrors: true,
        })
      } catch {
        // Error toast already emitted by loadResources
      }
    }
    notify('success', 'Admin secret updated and saved atomically to config.yaml.')
  }

  const handleCopy = async (val: string, label?: string) => {
    const ok = await copyToClipboard(val)
    if (ok) {
      setCopiedKey(val)
      window.setTimeout(() => setCopiedKey((cur) => (cur === val ? '' : cur)), 1800)
      notify('info', `Copied ${label || 'value'} to clipboard`)
    } else {
      notify('error', `Clipboard write failed — please copy ${label || 'the value'} manually`)
    }
  }

  // Overview actions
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
      notify('success', uniqueKey ? `Reset health for ${uniqueKey}` : 'Cleared all dead/invalid keys')
    } catch (err) {
      notify('error', `Health reset failed: ${formatErrorMessage(err)}`)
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

  // Models actions
  const toggleModel = async (m: ModelConfig) => {
    try {
      const res = await apiFetch('/api/admin/v1/models/upsert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...m, enabled: !m.enabled }),
      })
      const data = (await res.json()) as ModelsUpsertResponse
      if (Array.isArray(data.models)) {
        const nextModels = data.models
        setCfg((prev) => (prev ? { ...prev, models: nextModels } : prev))
        setDashboard((prev) => applyModelsToDashboard(prev, nextModels))
      }
      notify('success', `${!m.enabled ? 'Enabled' : 'Disabled'} model ${m.id}`)
    } catch (err) {
      notify('error', `Model update failed: ${formatErrorMessage(err)}`)
    }
  }

  const addModel = async (
    id: string,
    upstream: string,
    options?: { backends?: string[]; deposit_usd?: number | null },
  ): Promise<boolean> => {
    const trimmedID = id.trim()
    if (!trimmedID) return false
    try {
      const payload: Record<string, unknown> = {
        id: trimmedID,
        upstream_model: (upstream || trimmedID).trim(),
        enabled: true,
      }
      if (options && options.backends !== undefined) {
        payload.backends = options.backends
      }
      if (options && options.deposit_usd !== undefined) {
        payload.deposit_usd = options.deposit_usd
      }
      const res = await apiFetch('/api/admin/v1/models/upsert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      })
      const data = (await res.json()) as ModelsUpsertResponse
      if (Array.isArray(data.models)) {
        const nextModels = data.models
        setCfg((prev) => (prev ? { ...prev, models: nextModels } : prev))
        setDashboard((prev) => applyModelsToDashboard(prev, nextModels))
      }
      notify('success', `Onboarded model ${trimmedID}`)
      return true
    } catch (err) {
      notify('error', `Model onboard failed: ${formatErrorMessage(err)}`)
      return false
    }
  }

  const updateModel = async (payload: {
    id: string
    upstream_model: string
    enabled: boolean
    backends: string[]
    deposit_usd: number | null
  }): Promise<boolean> => {
    const trimmedID = payload.id.trim()
    if (!trimmedID) return false
    try {
      const res = await apiFetch('/api/admin/v1/models/upsert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          id: trimmedID,
          upstream_model: (payload.upstream_model || trimmedID).trim(),
          enabled: payload.enabled,
          backends: payload.backends,
          deposit_usd: payload.deposit_usd,
        }),
      })
      const data = (await res.json()) as ModelsUpsertResponse
      if (Array.isArray(data.models)) {
        const nextModels = data.models
        setCfg((prev) => (prev ? { ...prev, models: nextModels } : prev))
        setDashboard((prev) => applyModelsToDashboard(prev, nextModels))
      }
      notify('success', `Updated model ${trimmedID}`)
      return true
    } catch (err) {
      notify('error', `Model update failed: ${formatErrorMessage(err)}`)
      return false
    }
  }

  const deleteModel = async (id: string): Promise<boolean> => {
    const trimmedID = id.trim()
    if (!trimmedID) return false
    try {
      const res = await apiFetch(`/api/admin/v1/models/${encodeURIComponent(trimmedID)}`, {
        method: 'DELETE',
      })
      const data = (await res.json()) as ModelsUpsertResponse
      if (Array.isArray(data.models)) {
        const nextModels = data.models
        setCfg((prev) => (prev ? { ...prev, models: nextModels } : prev))
        setDashboard((prev) => applyModelsToDashboard(prev, nextModels))
      }
      notify('success', `Deleted model ${trimmedID}`)
      return true
    } catch (err) {
      notify('error', `Model delete failed: ${formatErrorMessage(err)}`)
      return false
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
      const data = (await res.json()) as PricingSyncResponse
      if (Array.isArray(data.pricing)) {
        setPricing(data.pricing)
      }
      if (data.sync_status) {
        setPricingSyncStatus(data.sync_status)
      }
      notify('success', `Synced ${data.synced ?? 0} official pricing specs`)
    } catch (err) {
      notify('error', `Pricing sync failed: ${formatErrorMessage(err)}`)
    } finally {
      setSyncingPricing(false)
    }
  }

  // Upstreams actions
  const fetchUpstreamModels = async (channelID: string) => {
    setFetchingCh(channelID)
    try {
      const res = await apiFetch('/api/admin/v1/upstreams/fetch-models', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ channel_id: channelID }),
      })
      const data = await res.json()
      setFetchedModels(data.models || [])
      notify('success', `Fetched ${(data.models || []).length} models from ${channelID}`)
      await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
        () => {},
      )
    } catch (err) {
      notify('error', `Model fetch failed: ${formatErrorMessage(err)}`)
      await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
        () => {},
      )
    } finally {
      setFetchingCh('')
    }
  }

  const openNewAIStudioEditor = () => {
    upstreamDraft.guardDiscard(
      () => {
        const nextIdx = (cfg?.upstreams.aistudio.length || 0) + 1
        const defaultID = nextIdx === 1 ? 'aistudio-primary' : `aistudio-pool-${nextIdx}`
        setTab('upstreams')
        upstreamDraft.openDraft({
          kind: 'aistudio',
          state: {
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
            daily_usd: '',
            monthly_usd: '',
            max_concurrency: '',
            max_bg_concurrency: '',
          },
        })
      },
      setConfirmReq,
      {
        title: 'Discard unsaved channel changes?',
        description:
          'You have unsaved edits in the current channel draft. Opening a new channel will discard those changes.',
        confirmLabel: 'Discard & Switch',
      },
    )
  }

  const openEditAIStudioEditor = (ch: AIStudioChannelConfig) => {
    upstreamDraft.guardDiscard(
      () => {
        upstreamDraft.openDraft({
          kind: 'aistudio',
          state: {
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
            daily_usd: ch.budget?.daily_usd ? String(ch.budget.daily_usd) : '',
            monthly_usd: ch.budget?.monthly_usd ? String(ch.budget.monthly_usd) : '',
            max_concurrency: ch.budget?.max_concurrency ? String(ch.budget.max_concurrency) : '',
            max_bg_concurrency: ch.budget?.max_bg_concurrency
              ? String(ch.budget.max_bg_concurrency)
              : '',
          },
        })
      },
      setConfirmReq,
      {
        title: 'Discard unsaved channel changes?',
        description:
          'You have unsaved edits in the current channel draft. Editing another channel will discard those changes.',
        confirmLabel: 'Discard & Switch',
      },
    )
  }

  const buildAIStudioPayload = (ed: AIStudioEditorState): AIStudioChannelConfig => {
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
      budget: nextBudget,
    }
  }

  const openNewVertexEditor = () => {
    upstreamDraft.guardDiscard(
      () => {
        const nextIdx = (cfg?.upstreams.vertex.length || 0) + 1
        const defaultID = nextIdx === 1 ? 'vertex-prod' : `vertex-pool-${nextIdx}`
        setTab('upstreams')
        upstreamDraft.openDraft({
          kind: 'vertex',
          state: {
            mode: 'create',
            id: defaultID,
            name: nextIdx === 1 ? 'Cloud Gemini Prod' : `Cloud Gemini Channel ${nextIdx}`,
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
          },
        })
      },
      setConfirmReq,
      {
        title: 'Discard unsaved channel changes?',
        description:
          'You have unsaved edits in the current channel draft. Opening a new channel will discard those changes.',
        confirmLabel: 'Discard & Switch',
      },
    )
  }

  const openEditVertexEditor = (ch: VertexChannelConfig) => {
    upstreamDraft.guardDiscard(
      () => {
        const normAuth =
          ch.auth_type === 'adc' || ch.auth_type === 'express' ? ch.auth_type : 'service_account'
        upstreamDraft.openDraft({
          kind: 'vertex',
          state: {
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
            max_bg_concurrency: ch.budget?.max_bg_concurrency
              ? String(ch.budget.max_bg_concurrency)
              : '',
          },
        })
      },
      setConfirmReq,
      {
        title: 'Discard unsaved channel changes?',
        description:
          'You have unsaved edits in the current channel draft. Editing another channel will discard those changes.',
        confirmLabel: 'Discard & Switch',
      },
    )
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

  const testActiveDraft = async () => {
    const active = upstreamDraft.draft
    if (!active) return
    if (active.kind === 'vertex' && active.state.auth_type === 'service_account') {
      const validation = validateServiceAccountJSON(active.state.credentials_json)
      if (validation.status === 'invalid') {
        upstreamDraft.setFormError(validation.error)
        return
      }
    }
    upstreamDraft.setFormError('')
    upstreamDraft.setProbe({ loading: true })
    try {
      if (active.kind === 'aistudio') {
        const payload = buildAIStudioPayload(active.state)
        const res = await apiFetch('/api/admin/v1/upstreams/test', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            backend: 'aistudio',
            channel_id: active.state.originalID || payload.id,
            aistudio: payload,
          }),
        })
        const result: UpstreamProbeResult = await res.json()
        upstreamDraft.setProbe({ loading: false, result })
        if (result.ok && result.models && result.models.length > 0) {
          setFetchedModels(result.models)
        }
      } else {
        const payload = buildVertexPayload(active.state)
        const res = await apiFetch('/api/admin/v1/upstreams/test', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            backend: 'vertex',
            channel_id: active.state.originalID || payload.id,
            vertex: payload,
          }),
        })
        const result: UpstreamProbeResult = await res.json()
        upstreamDraft.setProbe({ loading: false, result })
      }
    } catch (err) {
      upstreamDraft.setProbe({ loading: false, error: formatErrorMessage(err) })
    }
  }

  const saveActiveDraft = async () => {
    const active = upstreamDraft.draft
    if (!active || !cfg) return
    if (active.kind === 'aistudio') {
      const payload = buildAIStudioPayload(active.state)
      if (!payload.id) {
        upstreamDraft.setFormError('Channel ID is required.')
        return
      }
      if (payload.keys.length === 0 || payload.keys.every((k) => !k.api_key)) {
        upstreamDraft.setFormError('At least one API key is required.')
        return
      }
      setSavingUpstream(true)
      upstreamDraft.setFormError('')
      try {
        const nextList =
          active.state.mode === 'edit'
            ? cfg.upstreams.aistudio.map((ch) =>
                ch.id === active.state.originalID ? payload : ch,
              )
            : [...cfg.upstreams.aistudio, payload]
        const res = await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { aistudio: nextList } }),
        })
        const updatedCfg = (await res.json()) as GemMuxConfig
        setCfg(updatedCfg)
        upstreamDraft.clearDraft()
        notify('success', `Saved AI Studio channel ${payload.id}`)
        await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
          () => {},
        )
      } catch (err) {
        upstreamDraft.setFormError(formatErrorMessage(err))
      } finally {
        setSavingUpstream(false)
      }
      return
    }

    if (active.state.auth_type === 'service_account') {
      const validation = validateServiceAccountJSON(active.state.credentials_json)
      if (validation.status === 'invalid') {
        upstreamDraft.setFormError(validation.error)
        return
      }
    }
    const payload = buildVertexPayload(active.state)
    if (!payload.id) {
      upstreamDraft.setFormError('Channel ID is required.')
      return
    }
    if (payload.auth_type !== 'express' && !payload.project_id) {
      upstreamDraft.setFormError('GCP Project ID is required for service_account and adc auth.')
      return
    }
    setSavingUpstream(true)
    upstreamDraft.setFormError('')
    try {
      const nextList =
        active.state.mode === 'edit'
          ? cfg.upstreams.vertex.map((ch) =>
              ch.id === active.state.originalID ? payload : ch,
            )
          : [...cfg.upstreams.vertex, payload]
      const res = await apiFetch('/api/admin/v1/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ upstreams: { vertex: nextList } }),
      })
      const updatedCfg = (await res.json()) as GemMuxConfig
      setCfg(updatedCfg)
      upstreamDraft.clearDraft()
      notify('success', `Saved Cloud Gemini (Vertex AI) channel ${payload.id}`)
      await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
        () => {},
      )
    } catch (err) {
      upstreamDraft.setFormError(formatErrorMessage(err))
    } finally {
      setSavingUpstream(false)
    }
  }

  const requestCloseChannelDrawer = () => {
    upstreamDraft.guardDiscard(
      () => upstreamDraft.clearDraft(),
      setConfirmReq,
      {
        title: 'Discard unsaved channel changes?',
        description:
          'You have unsaved edits in this channel draft. Closing the editor will discard them.',
        confirmLabel: 'Discard Changes',
      },
    )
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
      notify(
        result.ok ? 'success' : 'error',
        result.ok
          ? result.message || `Verified ${channelID}`
          : `Probe failed for ${channelID}: ${result.error || 'error'}`,
      )
      await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
        () => {},
      )
    } catch (err) {
      const msg = formatErrorMessage(err)
      setRowProbes((prev) => ({ ...prev, [channelID]: { loading: false, error: msg } }))
      notify('error', `Probe failed: ${msg}`)
    }
  }

  const toggleUpstreamEnabled = async (backend: 'aistudio' | 'vertex', channelID: string) => {
    if (!cfg) return
    setSavingUpstream(true)
    try {
      const upstreamsPayload =
        backend === 'aistudio'
          ? {
              aistudio: cfg.upstreams.aistudio.map((ch) =>
                ch.id === channelID ? { ...ch, enabled: !ch.enabled } : ch,
              ),
            }
          : {
              vertex: cfg.upstreams.vertex.map((ch) =>
                ch.id === channelID ? { ...ch, enabled: !ch.enabled } : ch,
              ),
            }
      const res = await apiFetch('/api/admin/v1/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ upstreams: upstreamsPayload }),
      })
      const updatedCfg = (await res.json()) as GemMuxConfig
      setCfg(updatedCfg)
      notify('success', `Updated channel ${channelID}`)
      await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
        () => {},
      )
    } catch (err) {
      notify('error', `Update failed: ${formatErrorMessage(err)}`)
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
        const res = await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { aistudio: nextList } }),
        })
        const updatedCfg = (await res.json()) as GemMuxConfig
        setCfg(updatedCfg)
        if (
          upstreamDraft.draft?.kind === 'aistudio' &&
          upstreamDraft.draft.state.originalID === channelID
        ) {
          upstreamDraft.clearDraft()
        }
      } else {
        const nextList = cfg.upstreams.vertex.filter((ch) => ch.id !== channelID)
        const res = await apiFetch('/api/admin/v1/config', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ upstreams: { vertex: nextList } }),
        })
        const updatedCfg = (await res.json()) as GemMuxConfig
        setCfg(updatedCfg)
        if (
          upstreamDraft.draft?.kind === 'vertex' &&
          upstreamDraft.draft.state.originalID === channelID
        ) {
          upstreamDraft.clearDraft()
        }
      }
      notify('success', `Deleted channel ${channelID}`)
      await loadResources(['dashboard'], { showGlobalLoading: false, notifyErrors: false }).catch(
        () => {},
      )
    } catch (err) {
      notify('error', `Delete failed: ${formatErrorMessage(err)}`)
    } finally {
      setSavingUpstream(false)
    }
  }

  // Tokens actions
  const createToken = async (payload: {
    name: string
    daily_usd: number
    monthly_usd: number
    pinned_upstream: string
  }) => {
    try {
      const res = await apiFetch('/api/admin/v1/tokens', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: payload.name,
          ...(payload.pinned_upstream ? { pinned_upstream: payload.pinned_upstream } : {}),
          budget: {
            daily_usd: payload.daily_usd,
            ...(payload.monthly_usd > 0 ? { monthly_usd: payload.monthly_usd } : {}),
            max_concurrency: 10,
            max_bg_concurrency: 2,
          },
        }),
      })
      const created: ClientToken = await res.json()
      setNewlyCreatedToken(created)
      const redactedToken: ClientToken = { ...created, key: REDACTED_SENTINEL }
      setCfg((prev) => {
        if (!prev) return prev
        const nextTokens = [...prev.tokens, redactedToken]
        setDashboard((dash) => applyTokensToDashboard(dash, nextTokens))
        return { ...prev, tokens: nextTokens }
      })
      notify('success', 'Issued new downstream API token (copy now — shown once)')
    } catch (err) {
      notify('error', `Token issuance failed: ${formatErrorMessage(err)}`)
    }
  }

  const deleteToken = async (id: string) => {
    try {
      await apiFetch(`/api/admin/v1/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setCfg((prev) => {
        if (!prev) return prev
        const nextTokens = prev.tokens.filter((t) => t.id !== id)
        setDashboard((dash) => applyTokensToDashboard(dash, nextTokens))
        return { ...prev, tokens: nextTokens }
      })
      notify('success', `Revoked token ${id}`)
    } catch (err) {
      notify('error', `Revoke failed: ${formatErrorMessage(err)}`)
    }
  }

  // Plugins & CLI actions
  const applyPluginsMutationResponse = (data: PluginsMutationResponse) => {
    if (Array.isArray(data.plugins)) {
      setWasmPlugins(data.plugins)
    }
    if (Array.isArray(data.registry_plugins)) {
      setRegistryPlugins(data.registry_plugins)
      setRegistryFetched(true)
    }
  }

  const reloadPlugins = async () => {
    setReloadingPlugins(true)
    try {
      const res = await apiFetch('/api/admin/v1/plugins/reload', { method: 'POST' })
      const data = (await res.json()) as PluginsMutationResponse
      applyPluginsMutationResponse(data)
      notify('success', 'Hot-reloaded WASM plugins')
    } catch (err) {
      notify('error', `Plugin reload failed: ${formatErrorMessage(err)}`)
    } finally {
      setReloadingPlugins(false)
    }
  }

  const fetchPluginRegistry = async (options?: { silent?: boolean }) => {
    setLoadingRegistry(true)
    setRegistryError('')
    try {
      const res = await apiFetch('/api/admin/v1/plugins/registry')
      const data = await res.json()
      const plugins = Array.isArray(data.plugins) ? (data.plugins as RegistryPlugin[]) : []
      setRegistryPlugins(plugins)
      setRegistryFetched(true)
      if (!options?.silent) {
        notify('success', `Loaded ${plugins.length} plugins from registry`)
      }
    } catch (err) {
      const msg = formatErrorMessage(err)
      setRegistryError(msg)
      notify('error', `Registry fetch failed: ${msg}`)
    } finally {
      setLoadingRegistry(false)
    }
  }

  const installRegistryPlugin = async (
    rp: RegistryPlugin,
    permissions: PluginInstallPermissions,
  ): Promise<boolean> => {
    setInstallingPlugin(rp.id)
    try {
      const res = await apiFetch('/api/admin/v1/plugins/install', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          id: rp.id,
          name: rp.name,
          wasm_url: rp.wasm_url,
          sha256: rp.sha256,
          hooks: rp.hooks,
          allow_http: permissions.allow_http,
          allowed_hosts: permissions.allow_http ? permissions.allowed_hosts : [],
        }),
      })
      const data = (await res.json()) as PluginsMutationResponse
      applyPluginsMutationResponse(data)
      notify('success', `Installed & SHA-256 verified ${rp.id}.wasm`)
      return true
    } catch (err) {
      notify('error', `Install failed: ${formatErrorMessage(err)}`)
      return false
    } finally {
      setInstallingPlugin('')
    }
  }

  const togglePluginEnabled = async (p: WASMPlugin) => {
    const id = p.file.replace(/\.wasm$/i, '')
    setTogglingPlugin(id)
    try {
      const res = await apiFetch('/api/admin/v1/plugins/toggle', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: id, enabled: !p.enabled }),
      })
      const data = (await res.json()) as PluginsMutationResponse
      applyPluginsMutationResponse(data)
      notify('success', `${!p.enabled ? 'Enabled' : 'Disabled'} plugin ${p.name}`)
    } catch (err) {
      notify('error', `Toggle failed: ${formatErrorMessage(err)}`)
    } finally {
      setTogglingPlugin('')
    }
  }

  const uninstallPlugin = async (p: WASMPlugin) => {
    const id = p.file.replace(/\.wasm$/i, '')
    try {
      const res = await apiFetch(`/api/admin/v1/plugins/${encodeURIComponent(id)}`, {
        method: 'DELETE',
      })
      const data = (await res.json()) as PluginsMutationResponse
      applyPluginsMutationResponse(data)
      notify('success', `Removed plugin ${p.name}`)
    } catch (err) {
      notify('error', `Uninstall failed: ${formatErrorMessage(err)}`)
    }
  }

  const injectClientTool = async (toolID: string) => {
    const firstTokenID = cfg?.tokens.find((t) => t.enabled)?.id
    try {
      const res = await apiFetch('/api/admin/v1/desktop/inject', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          tool_id: toolID,
          base_url: window.location.origin,
          ...(firstTokenID ? { token_id: firstTokenID } : {}),
        }),
      })
      const updated = (await res.json()) as DesktopClient
      setDesktopClients((prev) => upsertDesktopClient(prev, updated))
      notify('success', `Injected GemMux config into ${toolID} (backup saved)`)
    } catch (err) {
      notify('error', `Inject failed: ${formatErrorMessage(err)}`)
    }
  }

  const restoreClientTool = async (toolID: string) => {
    try {
      const res = await apiFetch('/api/admin/v1/desktop/restore', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tool_id: toolID }),
      })
      const updated = (await res.json()) as DesktopClient
      setDesktopClients((prev) => upsertDesktopClient(prev, updated))
      notify('success', `Restored original backup for ${toolID}`)
    } catch (err) {
      notify('error', `Restore failed: ${formatErrorMessage(err)}`)
    }
  }

  // YAML save
  const saveYAML = async () => {
    setYamlSaving(true)
    setYamlError('')
    try {
      await apiFetch('/api/admin/v1/config/yaml', {
        method: 'PUT',
        headers: { 'Content-Type': 'text/yaml' },
        body: yamlText,
      })
      notify('success', 'Saved & hot-reloaded config.yaml')
      await loadResources(['yaml', 'dashboard', 'config'], {
        showGlobalLoading: false,
        notifyErrors: true,
      })
    } catch (err) {
      const msg = formatErrorMessage(err)
      setYamlError(`YAML validation error: ${msg}`)
      notify('error', `YAML validation error: ${msg}`)
    } finally {
      setYamlSaving(false)
    }
  }

  // Unauthenticated sign-in view
  if (!authed) {
    const logoSrc = theme === 'dark' ? '/logo-dark.svg' : '/logo-light.svg'
    return (
      <div className="min-h-screen bg-[#f8fafc] dark:bg-[#090d16] flex items-center justify-center p-6">
        <div className="w-full max-w-md rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] shadow-sm p-7 space-y-6">
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2.5 text-xs font-mono uppercase tracking-wider text-blue-700 dark:text-blue-400">
              <img src={logoSrc} alt="GemMux" className="w-7 h-7" />
              <Lock className="w-3.5 h-3.5" />
              <span>GemMux Control Plane</span>
            </div>
            <button
              type="button"
              onClick={toggleTheme}
              aria-label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
              className="rounded-md border border-slate-200 dark:border-slate-700 p-1.5 text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
            >
              {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </button>
          </div>

          <div>
            <h1 className="text-2xl font-bold tracking-tight text-slate-900 dark:text-slate-50">
              Admin Authentication
            </h1>
            <p className="text-sm text-slate-600 dark:text-slate-400 mt-1.5 leading-relaxed">
              Enter the{' '}
              <code className="font-mono text-slate-900 dark:text-slate-200">
                server.admin_secret
              </code>{' '}
              configured in{' '}
              <code className="font-mono text-slate-900 dark:text-slate-200">config.yaml</code>.
            </p>
          </div>

          <form onSubmit={(e) => void handleLogin(e)} className="space-y-4">
            <div className="space-y-1.5">
              <label
                htmlFor="admin-secret-input"
                className="block font-mono text-[11px] font-semibold uppercase tracking-wider text-slate-600 dark:text-slate-400"
              >
                Admin Secret
              </label>
              <input
                id="admin-secret-input"
                type="password"
                autoFocus
                autoComplete="current-password"
                value={secretInput}
                onChange={(e) => setSecretInput(e.target.value)}
                placeholder="Enter admin secret"
                className="w-full rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-[#090d16] px-3 py-2.5 font-mono text-sm text-slate-900 dark:text-slate-50 placeholder-slate-400"
              />
            </div>

            {authError && (
              <div
                role="alert"
                className="rounded-md border border-red-200 dark:border-red-500/40 bg-red-50 dark:bg-red-500/10 px-3 py-2 font-mono text-xs text-red-700 dark:text-red-300"
              >
                {authError}
              </div>
            )}

            <button
              type="submit"
              disabled={loading}
              className="w-full rounded-md bg-slate-900 dark:bg-blue-600 text-white py-2.5 text-sm font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 transition-colors cursor-pointer disabled:opacity-50"
            >
              {loading ? 'Verifying…' : 'Unlock Console'}
            </button>
          </form>
        </div>
      </div>
    )
  }

  // Standalone mandatory rotation gate: never mount Shell or underlying console controls behind it.
  if (mustChangeSecret || Boolean(dashboard?.must_change_admin_secret)) {
    return (
      <div className="min-h-screen bg-[#f8fafc] dark:bg-[#090d16]">
        <ForceChangeSecretModal
          open
          onSubmit={handleForcedSecretChange}
          onSignOut={clearSession}
        />
      </div>
    )
  }

  const origin = window.location.origin

  return (
    <>
      <Shell
        tab={tab}
        onSelectTab={handleSelectTab}
        yamlDirty={yamlDirty}
        upstreamDirty={upstreamDraft.isDirty}
        theme={theme}
        onToggleTheme={toggleTheme}
        autoRefresh={autoRefresh}
        onToggleAutoRefresh={() => setAutoRefresh((v) => !v)}
        loading={loading}
        onRefresh={() => void refreshActiveTab(tab)}
        onSignOut={clearSession}
        origin={origin}
        copiedKey={copiedKey}
        onCopy={(v, l) => void handleCopy(v, l)}
        toast={toast}
        onDismissToast={() => setToast(null)}
      >
        {tab === 'overview' && dashboard && (
          <OverviewView
            dashboard={dashboard}
            cfg={cfg}
            scopeView={scopeView}
            onChangeScopeView={setScopeView}
            resettingKey={resettingKey}
            onResetHealthKey={(key) => void resetHealthKey(key)}
            onRequestConfirm={setConfirmReq}
            onOpenNewAIStudio={openNewAIStudioEditor}
            onOpenNewVertex={openNewVertexEditor}
            usage={usage}
            usageFilters={usageFilters}
            requestIDInput={requestIDInput}
            onChangeRequestIDInput={setRequestIDInput}
            onUpdateUsageFilter={updateUsageFilter}
            onClearUsageFilters={clearUsageFilters}
            usagePage={usageCursorStack.length + 1}
            canPrevPage={usageCursorStack.length > 0}
            canNextPage={usageNextBeforeID !== null}
            usageLoading={usageLoading}
            onPrevPage={() => {
              if (usageCursorStack.length === 0) return
              const prevCursor = usageCursorStack[usageCursorStack.length - 1]
              setUsageCursorStack((prev) => prev.slice(0, -1))
              setUsageBeforeID(prevCursor)
            }}
            onNextPage={() => {
              if (usageNextBeforeID === null) return
              setUsageCursorStack((prev) => [...prev, usageBeforeID])
              setUsageBeforeID(usageNextBeforeID)
            }}
            selectedUsage={selectedUsage}
            onSelectUsage={setSelectedUsage}
            copiedKey={copiedKey}
            onCopy={(v, l) => void handleCopy(v, l)}
          />
        )}

        {tab === 'livefiles' && (
          <LiveFilesView
            liveSessions={liveSessions}
            filesStatus={filesStatus}
            copiedKey={copiedKey}
            onCopy={(v, l) => void handleCopy(v, l)}
          />
        )}

        {tab === 'upstreams' && cfg && (
          <UpstreamsView
            cfg={cfg}
            health={dashboard?.health || []}
            scopes={dashboard?.scopes || []}
            draft={upstreamDraft.draft}
            draftProbe={upstreamDraft.probe}
            draftError={upstreamDraft.formError}
            draftDirty={upstreamDraft.isDirty}
            rowProbes={rowProbes}
            savingUpstream={savingUpstream}
            fetchingCh={fetchingCh}
            fetchedModels={fetchedModels}
            onOpenNewAIStudio={openNewAIStudioEditor}
            onOpenEditAIStudio={openEditAIStudioEditor}
            onOpenNewVertex={openNewVertexEditor}
            onOpenEditVertex={openEditVertexEditor}
            onChangeAIStudioDraft={upstreamDraft.updateAIStudio}
            onChangeVertexDraft={upstreamDraft.updateVertex}
            onTestDraft={() => void testActiveDraft()}
            onSaveDraft={() => void saveActiveDraft()}
            onRequestCloseDrawer={requestCloseChannelDrawer}
            onTestSavedChannel={(b, id) => void testSavedChannel(b, id)}
            onToggleEnabled={(b, id) => void toggleUpstreamEnabled(b, id)}
            onDeleteChannel={deleteUpstreamChannel}
            onFetchModels={(id) => void fetchUpstreamModels(id)}
            onAddModel={(id, up) => void addModel(id, up)}
            onRequestConfirm={setConfirmReq}
          />
        )}

        {tab === 'models' && cfg && (
          <ModelsPricingView
            models={cfg.models}
            pricing={pricing}
            pricingSyncStatus={pricingSyncStatus}
            pricingSyncURL={pricingSyncURL}
            serverPriceSyncURL={serverPriceSyncURL}
            onChangePricingSyncURL={setPricingSyncURL}
            syncingPricing={syncingPricing}
            onSyncRemotePricing={() => void syncRemotePricing()}
            onAddModel={addModel}
            onUpdateModel={updateModel}
            onDeleteModel={deleteModel}
            onToggleModel={toggleModel}
            onRequestConfirm={setConfirmReq}
          />
        )}

        {tab === 'tokens' && cfg && (
          <TokensView
            cfg={cfg}
            origin={origin}
            newlyCreatedToken={newlyCreatedToken}
            onDismissNewToken={() => setNewlyCreatedToken(null)}
            onCreateToken={createToken}
            onDeleteToken={deleteToken}
            onRequestConfirm={setConfirmReq}
            copiedKey={copiedKey}
            onCopy={(v, l) => void handleCopy(v, l)}
          />
        )}

        {tab === 'plugins' && (
          <PluginsCLIView
            wasmPlugins={wasmPlugins}
            registryPlugins={registryPlugins}
            loadingRegistry={loadingRegistry}
            registryFetched={registryFetched}
            registryError={registryError}
            reloadingPlugins={reloadingPlugins}
            togglingPlugin={togglingPlugin}
            installingPlugin={installingPlugin}
            desktopClients={desktopClients}
            copiedKey={copiedKey}
            onCopy={(v, l) => void handleCopy(v, l)}
            onReloadPlugins={() => void reloadPlugins()}
            onFetchRegistry={() => void fetchPluginRegistry()}
            onInstallRegistryPlugin={installRegistryPlugin}
            onTogglePlugin={(p) => void togglePluginEnabled(p)}
            onUninstallPlugin={uninstallPlugin}
            onInjectClient={(id) => void injectClientTool(id)}
            onRestoreClient={restoreClientTool}
            onRequestConfirm={setConfirmReq}
          />
        )}

        {tab === 'yaml' && (
          <YamlConfigView
            yamlText={yamlText}
            savedYamlText={savedYamlText}
            yamlLoading={yamlLoading}
            yamlSaving={yamlSaving}
            yamlError={yamlError}
            onChangeYaml={setYamlText}
            onSaveYaml={() => void saveYAML()}
            onRevertYaml={() => {
              setYamlText(savedYamlText)
              setYamlError('')
              notify('info', 'Reverted unsaved config.yaml edits')
            }}
            onRequestConfirm={setConfirmReq}
          />
        )}
      </Shell>

      <ConfirmDialog request={confirmReq} onClose={() => setConfirmReq(null)} />
    </>
  )
}
