import { useRef, useState, type ReactNode } from 'react'
import {
  Activity,
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Copy,
  Cpu,
  FileCode2,
  Info,
  KeyRound,
  Layers,
  LogOut,
  Menu,
  Moon,
  Radio,
  RefreshCw,
  Server,
  Sun,
  X,
} from 'lucide-react'
import { SIDEBAR_STORAGE_KEY, type Tab, type ThemeMode, type ToastMessage } from '../types'
import { useOverlayFocus } from '../lib/useOverlayFocus'

interface NavGroup {
  label: string
  items: Array<{ id: Tab; label: string; icon: ReactNode }>
}

const NAV_GROUPS: NavGroup[] = [
  {
    label: 'Operations',
    items: [
      { id: 'overview', label: 'Overview', icon: <Activity className="h-4 w-4 shrink-0" /> },
      { id: 'livefiles', label: 'Live & Files', icon: <Radio className="h-4 w-4 shrink-0" /> },
    ],
  },
  {
    label: 'Routing & Governance',
    items: [
      { id: 'upstreams', label: 'Upstreams', icon: <Server className="h-4 w-4 shrink-0" /> },
      { id: 'models', label: 'Models & Pricing', icon: <Layers className="h-4 w-4 shrink-0" /> },
      { id: 'tokens', label: 'Client Tokens', icon: <KeyRound className="h-4 w-4 shrink-0" /> },
    ],
  },
  {
    label: 'Extensibility & Config',
    items: [
      { id: 'plugins', label: 'Plugins & CLI', icon: <Cpu className="h-4 w-4 shrink-0" /> },
      { id: 'yaml', label: 'config.yaml', icon: <FileCode2 className="h-4 w-4 shrink-0" /> },
    ],
  },
]

const TAB_TITLES: Record<Tab, { title: string; subtitle: string }> = {
  overview: {
    title: 'Overview',
    subtitle: 'Live spend, deposit holds, passive key health, and settled usage ledger',
  },
  livefiles: {
    title: 'Live & Files',
    subtitle: 'Active duplex sessions, staged virtual files, and GCS lifecycle diagnostics',
  },
  upstreams: {
    title: 'Upstreams',
    subtitle: 'Google AI Studio pools and Google Cloud Gemini Platform (Vertex AI) channels',
  },
  models: {
    title: 'Models & Pricing',
    subtitle: 'Explicit onboarding allowlist and official multi-tier pricing deposits',
  },
  tokens: {
    title: 'Client Tokens',
    subtitle: 'Downstream API keys, budget caps, and CLI quick-connect snippets',
  },
  plugins: {
    title: 'Plugins & CLI',
    subtitle: 'Track B wazero WASM sandbox, verified registry, and local coding CLI injector',
  },
  yaml: {
    title: 'config.yaml',
    subtitle: 'Raw configuration source of truth with atomic validation and hot reload',
  },
}

interface ShellProps {
  tab: Tab
  onSelectTab: (next: Tab) => void
  yamlDirty: boolean
  upstreamDirty?: boolean
  theme: ThemeMode
  onToggleTheme: () => void
  autoRefresh: boolean
  onToggleAutoRefresh: () => void
  loading: boolean
  onRefresh: () => void
  onSignOut: () => void
  origin: string
  copiedKey: string
  onCopy: (val: string, label?: string) => void
  toast: ToastMessage | null
  onDismissToast: () => void
  children: ReactNode
}

export function Shell({
  tab,
  onSelectTab,
  yamlDirty,
  upstreamDirty = false,
  theme,
  onToggleTheme,
  autoRefresh,
  onToggleAutoRefresh,
  loading,
  onRefresh,
  onSignOut,
  origin,
  copiedKey,
  onCopy,
  toast,
  onDismissToast,
  children,
}: ShellProps) {
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      const saved = localStorage.getItem(SIDEBAR_STORAGE_KEY)
      if (saved === '1') return true
      if (saved === '0') return false
    } catch {
      // ignore
    }
    return typeof window !== 'undefined' && window.innerWidth < 1080
  })
  const [mobileOpen, setMobileOpen] = useState(false)
  const mobileDrawerRef = useRef<HTMLElement>(null)
  const mobileCloseButtonRef = useRef<HTMLButtonElement>(null)
  const mobileMenuButtonRef = useRef<HTMLButtonElement>(null)

  useOverlayFocus({
    open: mobileOpen,
    containerRef: mobileDrawerRef,
    trapFocus: true,
    initialFocusRef: mobileCloseButtonRef,
    returnFocusRef: mobileMenuButtonRef,
    dismissible: true,
    onEscape: () => setMobileOpen(false),
  })

  const toggleCollapsed = () => {
    setCollapsed((prev) => {
      const next = !prev
      try {
        localStorage.setItem(SIDEBAR_STORAGE_KEY, next ? '1' : '0')
      } catch {
        // ignore
      }
      return next
    })
  }

  const handleNavClick = (next: Tab) => {
    onSelectTab(next)
    setMobileOpen(false)
  }

  const logoSrc = theme === 'dark' ? '/logo-dark.svg' : '/logo-light.svg'
  const pageMeta = TAB_TITLES[tab]

  const renderNavItems = (isIconRail: boolean) => (
    <nav aria-label="Console navigation" className="flex-1 overflow-y-auto px-2.5 py-4 space-y-5">
      {NAV_GROUPS.map((group) => (
        <div key={group.label} className="space-y-1">
          {!isIconRail && (
            <div className="px-2.5 pb-1 font-mono text-[10px] font-semibold uppercase tracking-wider text-slate-500 dark:text-slate-400">
              {group.label}
            </div>
          )}
          {group.items.map((item) => {
            const active = tab === item.id
            return (
              <button
                key={item.id}
                type="button"
                aria-current={active ? 'page' : undefined}
                title={isIconRail ? item.label : undefined}
                onClick={() => handleNavClick(item.id)}
                className={`w-full flex items-center ${
                  isIconRail ? 'justify-center px-2' : 'justify-between px-2.5'
                } py-2 rounded-md text-sm font-medium transition-colors cursor-pointer ${
                  active
                    ? 'bg-blue-50 text-blue-700 dark:bg-blue-500/15 dark:text-blue-400 font-semibold'
                    : 'text-slate-700 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-300 dark:hover:bg-slate-800/80 dark:hover:text-slate-50'
                }`}
              >
                <span className="flex items-center gap-2.5 min-w-0">
                  {item.icon}
                  {!isIconRail && <span className="truncate">{item.label}</span>}
                </span>
                {!isIconRail && ((item.id === 'yaml' && yamlDirty) || (item.id === 'upstreams' && upstreamDirty)) && (
                  <span
                    className="h-2 w-2 rounded-full bg-amber-500 shrink-0"
                    title="Unsaved changes"
                  />
                )}
              </button>
            )
          })}
        </div>
      ))}
    </nav>
  )

  return (
    <div className="min-h-screen flex bg-white text-slate-900 dark:bg-[#090d16] dark:text-slate-50">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-50 focus:rounded-md focus:bg-blue-700 focus:px-3 focus:py-2 focus:text-xs focus:font-semibold focus:text-white"
      >
        Skip to main content
      </a>

      {/* Desktop persistent left sidebar */}
      <aside
        aria-label="Primary sidebar"
        className={`hidden md:flex md:flex-col shrink-0 border-r border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] sticky top-0 h-screen transition-[width] duration-150 ${
          collapsed ? 'w-16' : 'w-60'
        }`}
      >
        <div
          className={`h-14 border-b border-slate-200 dark:border-slate-800 flex items-center ${
            collapsed ? 'justify-center px-2' : 'justify-between px-4'
          }`}
        >
          <div className="flex items-center gap-2.5 min-w-0">
            <img src={logoSrc} alt="GemMux" className="h-7 w-7 shrink-0" />
            {!collapsed && (
              <div className="min-w-0">
                <div className="text-base font-bold tracking-tight leading-none text-slate-900 dark:text-slate-50">
                  GemMux
                </div>
                <div className="font-mono text-[10px] text-slate-500 dark:text-slate-400 truncate mt-0.5">
                  Control Plane
                </div>
              </div>
            )}
          </div>
          {!collapsed && (
            <button
              type="button"
              onClick={toggleCollapsed}
              aria-label="Collapse sidebar"
              title="Collapse sidebar"
              className="rounded-md p-1 text-slate-500 hover:bg-slate-200/70 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100 cursor-pointer"
            >
              <ChevronLeft className="h-4 w-4" />
            </button>
          )}
        </div>

        {renderNavItems(collapsed)}

        <div className="border-t border-slate-200 dark:border-slate-800 p-2.5">
          {collapsed ? (
            <button
              type="button"
              onClick={toggleCollapsed}
              aria-label="Expand sidebar"
              title="Expand sidebar"
              className="w-full flex items-center justify-center rounded-md p-2 text-slate-500 hover:bg-slate-200/70 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100 cursor-pointer"
            >
              <ChevronRight className="h-4 w-4" />
            </button>
          ) : (
            <div className="rounded-md border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#090d16] px-2.5 py-2 font-mono text-[11px] text-slate-600 dark:text-slate-400 space-y-0.5">
              <div className="font-semibold text-slate-800 dark:text-slate-200">
                AI Studio · Cloud Gemini
              </div>
              <div className="text-[10px] text-slate-500 dark:text-slate-400">
                Zero-CGO · Fast-Path · Hard Cap
              </div>
            </div>
          )}
        </div>
      </aside>

      {/* Mobile slide-over drawer */}
      {mobileOpen && (
        <div
          className="fixed inset-0 z-40 flex md:hidden bg-slate-950/60"
          onClick={() => setMobileOpen(false)}
        >
          <aside
            ref={mobileDrawerRef}
            tabIndex={-1}
            role="dialog"
            aria-modal="true"
            aria-label="Mobile navigation"
            className="w-64 max-w-[80vw] h-full bg-[#f8fafc] dark:bg-[#111827] border-r border-slate-200 dark:border-slate-800 flex flex-col shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="h-14 px-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <div className="flex items-center gap-2.5">
                <img src={logoSrc} alt="GemMux" className="h-7 w-7" />
                <span className="text-base font-bold tracking-tight">GemMux</span>
              </div>
              <button
                ref={mobileCloseButtonRef}
                type="button"
                aria-label="Close navigation menu"
                onClick={() => setMobileOpen(false)}
                className="rounded-md p-1.5 text-slate-500 hover:bg-slate-200 dark:text-slate-400 dark:hover:bg-slate-800 cursor-pointer"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            {renderNavItems(false)}
          </aside>
        </div>
      )}

      {/* Main content area */}
      <div className="flex-1 min-w-0 flex flex-col">
        <header className="sticky top-0 z-20 h-14 border-b border-slate-200 dark:border-slate-800 bg-white/95 dark:bg-[#090d16]/95 backdrop-blur-xs px-4 sm:px-6 flex items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            <button
              ref={mobileMenuButtonRef}
              type="button"
              aria-label="Open navigation menu"
              onClick={() => setMobileOpen(true)}
              className="md:hidden rounded-md border border-slate-200 dark:border-slate-700 p-1.5 text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
            >
              <Menu className="h-4 w-4" />
            </button>
            <div className="min-w-0">
              <h1 className="text-base sm:text-lg font-bold tracking-tight text-slate-900 dark:text-slate-50 truncate leading-tight">
                {pageMeta.title}
              </h1>
              <p className="hidden lg:block text-xs text-slate-600 dark:text-slate-400 truncate">
                {pageMeta.subtitle}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              onClick={() => onCopy(origin, 'Gateway Base URL')}
              title={`Copy Gateway Base URL (${origin})`}
              className="hidden sm:inline-flex items-center gap-1.5 rounded-md border border-slate-200 dark:border-slate-700 bg-[#f8fafc] dark:bg-[#111827] px-2.5 py-1.5 font-mono text-xs text-slate-700 dark:text-slate-300 hover:border-blue-500 dark:hover:border-blue-400 transition-colors cursor-pointer max-w-[220px]"
            >
              <span className="truncate">{origin}</span>
              {copiedKey === origin ? (
                <Check className="h-3.5 w-3.5 text-teal-700 dark:text-teal-400 shrink-0" />
              ) : (
                <Copy className="h-3.5 w-3.5 text-slate-500 dark:text-slate-400 shrink-0" />
              )}
            </button>

            <button
              type="button"
              aria-pressed={autoRefresh}
              onClick={onToggleAutoRefresh}
              title="Toggle 5-second overview auto-refresh"
              className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 font-mono text-xs transition-colors cursor-pointer ${
                autoRefresh
                  ? 'border-blue-300 bg-blue-50 text-blue-800 dark:border-blue-500/40 dark:bg-blue-500/15 dark:text-blue-300'
                  : 'border-slate-200 bg-white text-slate-700 hover:border-slate-400 dark:border-slate-700 dark:bg-[#111827] dark:text-slate-300 dark:hover:border-slate-500'
              }`}
            >
              <span
                className={`h-1.5 w-1.5 rounded-full ${
                  autoRefresh ? 'bg-blue-600 dark:bg-blue-400' : 'bg-slate-400 dark:bg-slate-500'
                }`}
              />
              <span className="hidden xl:inline">{autoRefresh ? 'Auto: 5s' : 'Auto: Off'}</span>
              <span className="xl:hidden">{autoRefresh ? '5s' : 'Off'}</span>
            </button>

            <button
              type="button"
              onClick={onToggleTheme}
              aria-label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
              title={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
              className="rounded-md border border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] p-1.5 text-slate-700 dark:text-slate-200 hover:border-slate-400 dark:hover:border-slate-500 transition-colors cursor-pointer"
            >
              {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </button>

            <button
              type="button"
              onClick={onRefresh}
              disabled={loading}
              aria-label="Refresh console data"
              title="Refresh console data"
              className="inline-flex items-center gap-1.5 rounded-md border border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] px-2.5 py-1.5 font-mono text-xs text-slate-700 dark:text-slate-200 hover:border-slate-400 dark:hover:border-slate-500 transition-colors cursor-pointer disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
              <span className="hidden sm:inline">Refresh</span>
            </button>

            <button
              type="button"
              onClick={onSignOut}
              aria-label="Sign out"
              title="Sign out"
              className="inline-flex items-center gap-1.5 rounded-md border border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] px-2.5 py-1.5 font-mono text-xs text-slate-700 dark:text-slate-300 hover:border-red-400 hover:text-red-700 dark:hover:border-red-500/50 dark:hover:text-red-400 transition-colors cursor-pointer"
            >
              <LogOut className="h-3.5 w-3.5" />
              <span className="hidden lg:inline">Sign Out</span>
            </button>
          </div>
        </header>

        {/* Live toast notification region */}
        <div aria-live="polite" className="px-4 sm:px-6 pt-3 empty:hidden">
          {toast && (
            <div
              role={toast.kind === 'error' ? 'alert' : 'status'}
              className={`max-w-7xl mx-auto rounded-lg border px-4 py-2.5 flex items-center justify-between gap-3 text-xs font-mono ${
                toast.kind === 'error'
                  ? 'border-red-300 bg-red-50 text-red-800 dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-200'
                  : toast.kind === 'success'
                    ? 'border-teal-300 bg-teal-50 text-teal-900 dark:border-teal-500/40 dark:bg-teal-500/15 dark:text-teal-200'
                    : 'border-blue-300 bg-blue-50 text-blue-900 dark:border-blue-500/40 dark:bg-blue-500/15 dark:text-blue-200'
              }`}
            >
              <span className="flex items-center gap-2 min-w-0">
                {toast.kind === 'error' ? (
                  <AlertCircle className="h-4 w-4 shrink-0" />
                ) : toast.kind === 'success' ? (
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                ) : (
                  <Info className="h-4 w-4 shrink-0" />
                )}
                <span className="truncate">{toast.text}</span>
              </span>
              <button
                type="button"
                aria-label="Dismiss message"
                onClick={onDismissToast}
                className="rounded p-0.5 hover:bg-black/5 dark:hover:bg-white/10 cursor-pointer shrink-0"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          )}
        </div>

        <main id="main-content" tabIndex={-1} className="flex-1 px-4 sm:px-6 py-6 max-w-7xl w-full mx-auto">
          {children}
        </main>
      </div>
    </div>
  )
}
