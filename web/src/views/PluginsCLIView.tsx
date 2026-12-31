import { Cpu, Download, RefreshCw, Terminal } from 'lucide-react'
import type { ConfirmRequest, DesktopClient, RegistryPlugin, WASMPlugin } from '../types'
import { StatusPill } from '../components/MetricCard'

interface PluginsCLIViewProps {
  wasmPlugins: WASMPlugin[]
  registryPlugins: RegistryPlugin[]
  loadingRegistry: boolean
  installingPlugin: string
  desktopClients: DesktopClient[]
  onReloadPlugins: () => void
  onFetchRegistry: () => void
  onInstallRegistryPlugin: (rp: RegistryPlugin) => void
  onTogglePlugin: (p: WASMPlugin) => void
  onUninstallPlugin: (p: WASMPlugin) => Promise<void>
  onInjectClient: (toolID: string) => void
  onRestoreClient: (toolID: string) => Promise<void>
  onRequestConfirm: (req: ConfirmRequest) => void
}

export function PluginsCLIView({
  wasmPlugins,
  registryPlugins,
  loadingRegistry,
  installingPlugin,
  desktopClients,
  onReloadPlugins,
  onFetchRegistry,
  onInstallRegistryPlugin,
  onTogglePlugin,
  onUninstallPlugin,
  onInjectClient,
  onRestoreClient,
  onRequestConfirm,
}: PluginsCLIViewProps) {
  return (
    <div className="space-y-6">
      {/* Track B WASM Plugins */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="p-4 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827] flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
              <Cpu className="h-4 w-4 text-blue-700 dark:text-blue-400" />
              Track B WASM Plugins (wazero Zero-CGO Sandbox)
            </h2>
            <p className="text-xs text-slate-600 dark:text-slate-400 mt-0.5">
              Drop <code className="font-mono">*.wasm</code> into{' '}
              <code className="font-mono">./plugins/</code> for automatic hot-reload (16 MiB RAM
              cap · 500 ms timeout · binary audio/files bypassed).
            </p>
          </div>
          <button
            type="button"
            onClick={onReloadPlugins}
            className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-800 dark:text-slate-100 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
          >
            <RefreshCw className="h-3.5 w-3.5" /> Hot-Reload ./plugins/
          </button>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Plugin</th>
                <th className="py-2.5 px-4 font-semibold">Hooks</th>
                <th className="py-2.5 px-4 font-semibold">HTTP Host Call</th>
                <th className="py-2.5 px-4 font-semibold">SHA-256</th>
                <th className="py-2.5 px-4 font-semibold">Status</th>
                <th className="py-2.5 px-4 text-right font-semibold">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono">
              {wasmPlugins.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-4 px-4 text-slate-500 dark:text-slate-400">
                    No .wasm plugins loaded (Fast-Path zero-parse mode 100% active). Install
                    verified modules from the Community Registry below or drop custom .wasm files
                    into ./plugins/.
                  </td>
                </tr>
              ) : (
                wasmPlugins.map((p) => (
                  <tr key={p.file || p.name} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="py-2.5 px-4 font-semibold text-slate-900 dark:text-slate-100">
                      {p.name}
                    </td>
                    <td className="py-2.5 px-4 text-blue-700 dark:text-blue-400">
                      {(p.hooks || []).join(', ')}
                    </td>
                    <td className="py-2.5 px-4 text-slate-700 dark:text-slate-300">
                      {p.allow_http ? (p.allowed_hosts || []).join(', ') : 'Denied'}
                    </td>
                    <td className="py-2.5 px-4 text-slate-500 dark:text-slate-400">
                      {p.sha256 ? `${p.sha256.slice(0, 14)}…` : '—'}
                    </td>
                    <td className="py-2.5 px-4">
                      {p.error ? (
                        <StatusPill label={p.error} tone="danger" />
                      ) : (
                        <StatusPill
                          label={p.enabled ? 'ACTIVE' : 'DISABLED'}
                          tone={p.enabled ? 'healthy' : 'neutral'}
                        />
                      )}
                    </td>
                    <td className="py-2.5 px-4 text-right space-x-2">
                      <button
                        type="button"
                        onClick={() => onTogglePlugin(p)}
                        className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1 text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
                      >
                        {p.enabled ? 'Disable' : 'Enable'}
                      </button>
                      <button
                        type="button"
                        onClick={() =>
                          onRequestConfirm({
                            title: `Remove WASM plugin "${p.name}"?`,
                            description:
                              'This deletes the .wasm binary and sidecar manifest from ./plugins/ and hot-reloads the sandbox.',
                            confirmLabel: 'Remove Plugin',
                            destructive: true,
                            onConfirm: () => onUninstallPlugin(p),
                          })
                        }
                        className="rounded-md border border-red-200 dark:border-red-500/30 px-2.5 py-1 text-red-700 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/15 cursor-pointer"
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

      {/* Community Registry */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
              <Download className="h-4 w-4 text-blue-700 dark:text-blue-400" />
              Community WASM Plugin Registry (SHA-256 Verified)
            </h2>
            <p className="text-xs text-slate-600 dark:text-slate-400 mt-0.5">
              Fetches <code className="font-mono">GemMux/gemmux-plugins</code> over HTTPS and
              strictly verifies each binary&apos;s SHA-256 digest before installing.
            </p>
          </div>
          <button
            type="button"
            onClick={onFetchRegistry}
            disabled={loadingRegistry}
            className="rounded-md bg-slate-900 dark:bg-blue-600 text-white px-3.5 py-1.5 font-mono text-xs font-semibold hover:bg-blue-700 dark:hover:bg-blue-500 cursor-pointer disabled:opacity-50"
          >
            {loadingRegistry ? 'Fetching Registry…' : 'Fetch Registry Index'}
          </button>
        </div>

        {registryPlugins.length > 0 && (
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            {registryPlugins.map((rp) => (
              <div
                key={rp.id}
                className="rounded-lg border border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#090d16] p-4 flex flex-col justify-between gap-3"
              >
                <div>
                  <div className="flex items-center justify-between gap-2 mb-1">
                    <span className="font-bold text-sm text-slate-900 dark:text-slate-100">
                      {rp.name}
                    </span>
                    <StatusPill label={`v${rp.version}`} tone="neutral" />
                  </div>
                  <p className="text-xs text-slate-600 dark:text-slate-400 mb-2.5 leading-relaxed">
                    {rp.description}
                  </p>
                  <div className="font-mono text-[11px] text-slate-500 dark:text-slate-400 space-y-0.5">
                    <div>Hooks: {(rp.hooks || []).join(', ')}</div>
                    <div>SHA-256: {rp.sha256.slice(0, 16)}…</div>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => onInstallRegistryPlugin(rp)}
                  disabled={installingPlugin === rp.id || (rp.installed && !rp.update_available)}
                  className={`w-full rounded-md py-1.5 font-mono text-xs font-semibold cursor-pointer transition-colors ${
                    rp.installed && !rp.update_available
                      ? 'border border-teal-300 dark:border-teal-500/30 text-teal-700 dark:text-teal-400'
                      : 'bg-slate-900 dark:bg-blue-600 text-white hover:bg-blue-700 dark:hover:bg-blue-500'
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

      {/* Local AI Coding Tool Injector */}
      <section className="rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] overflow-hidden">
        <div className="p-4 border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#111827]">
          <h2 className="text-sm font-bold flex items-center gap-2 text-slate-900 dark:text-slate-50">
            <Terminal className="h-4 w-4 text-teal-700 dark:text-teal-400" />
            Local AI Coding Tool 1-Click Config Injector
          </h2>
          <p className="text-xs text-slate-600 dark:text-slate-400 mt-0.5">
            Automatically backs up original tool settings under{' '}
            <code className="font-mono">~/.gemmux/backups/</code> before writing local endpoints.
          </p>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 bg-[#f8fafc] dark:bg-[#0f172a]/70 font-mono text-slate-600 dark:text-slate-400">
                <th className="py-2.5 px-4 font-semibold">Client Tool</th>
                <th className="py-2.5 px-4 font-semibold">Config File</th>
                <th className="py-2.5 px-4 font-semibold">State</th>
                <th className="py-2.5 px-4 text-right font-semibold">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800 font-mono">
              {desktopClients.map((c) => (
                <tr key={c.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                  <td className="py-2.5 px-4 font-semibold text-slate-900 dark:text-slate-100">
                    {c.name}
                  </td>
                  <td className="py-2.5 px-4 text-slate-600 dark:text-slate-400">
                    {c.config_path}
                  </td>
                  <td className="py-2.5 px-4">
                    {c.injected ? (
                      <StatusPill label="MANAGED BY GEMMUX" tone="healthy" />
                    ) : c.exists ? (
                      <StatusPill label="Detected" tone="brand" />
                    ) : (
                      <StatusPill label="Not initialized" tone="neutral" />
                    )}
                  </td>
                  <td className="py-2.5 px-4 text-right space-x-2">
                    <button
                      type="button"
                      onClick={() => onInjectClient(c.id)}
                      className="rounded-md bg-slate-900 dark:bg-blue-600 text-white px-2.5 py-1 hover:bg-blue-700 dark:hover:bg-blue-500 cursor-pointer"
                    >
                      Inject
                    </button>
                    {c.backup_available && (
                      <button
                        type="button"
                        onClick={() =>
                          onRequestConfirm({
                            title: `Restore backup for ${c.name}?`,
                            description: `This overwrites ${c.config_path} with the original pre-GemMux backup.`,
                            confirmLabel: 'Restore Backup',
                            destructive: true,
                            onConfirm: () => onRestoreClient(c.id),
                          })
                        }
                        className="rounded-md border border-slate-300 dark:border-slate-700 px-2.5 py-1 text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 cursor-pointer"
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
  )
}
