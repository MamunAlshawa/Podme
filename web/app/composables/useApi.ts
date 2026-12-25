export interface AppView {
  id: string
  name: string
  description?: string
  appNotes?: string
  version?: string
  port?: string
  installed: boolean
  activeState?: string
  subState?: string
  url?: string
  noRoute?: boolean
  hasEnvFields?: boolean
  customEnv?: boolean
  error?: string
}

export interface EnvField {
  key: string
  label: string
  description?: string
  value: string
  custom?: boolean
}

export interface Update {
  name: string
  version: string
}

export interface PodmeUpdate {
  version: string
  latest: string
  updateAvailable: boolean
}

export interface PodmeUpdateResult {
  updated: boolean
  version?: string
  from?: string
  to?: string
  restart?: string
}

export interface PodmeUpdateStatus {
  state: string
  from?: string
  to?: string
  message?: string
}

export interface RollbackLeftover {
  volume: string
  destination?: string
  import_id?: string
}

export interface Mount {
  source: string
  target: string
  readOnly?: boolean
}

export interface MountSlot extends Mount {
  label: string
  description?: string
  required?: boolean
}

export interface TLSConfig {
  tls: string
  email: string
  acmeStaging: boolean
  scheme: string
}

export interface AuthStatus {
  authenticated: boolean
  passwordSet: boolean
  timezoneSet: boolean
}

export interface ResourceUsage {
  usedBytes: number
  totalBytes: number
  percent: number
}

export interface ResourceNetwork {
  rxBytesPerSec: number
  txBytesPerSec: number
  rxTotalBytes: number
  txTotalBytes: number
}

export interface ResourceSnapshot {
  sampledAt: string
  cpuPercent: number
  memory: ResourceUsage
  disk: ResourceUsage
  network: ResourceNetwork
}

type RequestOptions = {
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE'
  body?: Record<string, unknown>
  headers?: Record<string, string>
}

type RequestError = {
  statusCode?: number
  data?: { error?: string }
  message?: string
}

// The server refuses mutating requests without this header, which blocks
// cross-site form posts against the loopback API.
async function call<T>(path: string, options: RequestOptions = {}): Promise<T> {
  try {
    return await $fetch<T>(path, {
      ...options,
      headers: { 'X-Podme-Request': '1', ...options.headers },
    })
  } catch (err: unknown) {
    const error = err as RequestError | null
    // A dead session (password rotated, cookie expired) sends the user back to
    // the sign-in page. Auth calls report their own failures.
    if (error?.statusCode === 401 && !path.startsWith('/api/auth/')) {
      await navigateTo('/login')
    }
    throw new Error(error?.data?.error || error?.message || 'request failed', { cause: err })
  }
}

export function useAuth() {
  const status = useState<AuthStatus | null>('auth', () => null)

  async function refresh() {
    status.value = await useApi()
      .authStatus()
      .catch(() => null)
    return status.value
  }

  return { status, refresh }
}

export function useApi() {
  const app = (id: string) => `/api/apps/${encodeURIComponent(id)}`
  return {
    health: () => call<{ ok: boolean; version: string }>('/api/health'),
    resources: () => call<ResourceSnapshot>('/api/resources'),
    authStatus: () => call<AuthStatus>('/api/auth/status'),
    login: (password: string) =>
      call<AuthStatus>('/api/auth/login', { method: 'POST', body: { password } }),
    logout: () => call<void>('/api/auth/logout', { method: 'POST' }),
    apps: () => call<AppView[]>('/api/apps'),
    installed: () => call<AppView[]>('/api/installed'),
    install: (id: string, mounts?: Mount[], env?: Record<string, string>) =>
      call<AppView>(`${app(id)}/install`, {
        method: 'POST',
        body: {
          ...(mounts ? { mounts } : {}),
          ...(env ? { env } : {}),
        },
      }),
    mounts: (id: string) => call<{ mounts: MountSlot[] }>(`${app(id)}/mounts`),
    env: (id: string) => call<{ env: Record<string, string> }>(`${app(id)}/env`),
    envFields: (id: string) => call<{ fields: EnvField[] }>(`${app(id)}/env-fields`),
    setEnv: (id: string, env: Record<string, string>) =>
      call<AppView>(`${app(id)}/env`, { method: 'PUT', body: { env } }),
    uninstall: (id: string, all: boolean) =>
      call<void>(`${app(id)}?all=${all ? 1 : 0}`, { method: 'DELETE' }),
    start: (id: string) => call<AppView>(`${app(id)}/start`, { method: 'POST' }),
    stop: (id: string) => call<AppView>(`${app(id)}/stop`, { method: 'POST' }),
    domain: () =>
      call<{ domain: string; configured: boolean; scheme: string }>('/api/config/domain'),
    setDomain: (domain: string) =>
      call<{ domain: string }>('/api/config/domain', { method: 'PUT', body: { domain } }),
    timezone: () =>
      call<{ timezone: string; suggested: string; configured: boolean; zones: string[] }>(
        '/api/config/timezone',
      ),
    setTimezone: (timezone: string) =>
      call<{ timezone: string }>('/api/config/timezone', { method: 'PUT', body: { timezone } }),
    tls: () => call<TLSConfig>('/api/config/tls'),
    setTLS: (body: { tls: string; email: string; acmeStaging: boolean }) =>
      call<{ tls: string; scheme: string }>('/api/config/tls', { method: 'PUT', body }),
    bind: () => call<{ bind: string; port: number; caddyActive: boolean }>('/api/config/bind'),
    setBind: (bind: string) =>
      call<{ bind: string }>('/api/config/bind', { method: 'PUT', body: { bind } }),
    update: () => call<{ updates: Update[] | null }>('/api/update', { method: 'POST' }),
    checkPodmeUpdate: () => call<PodmeUpdate>('/api/podme/check'),
    upgradePodme: () => call<PodmeUpdateResult>('/api/podme/update', { method: 'POST' }),
    podmeUpdateStatus: () => call<PodmeUpdateStatus>('/api/podme/update/status'),
    backupExport: (path?: string) =>
      call<{
        volumes: number
        stopped: string[] | null
        apps: string[] | null
        leftovers: RollbackLeftover[] | null
      }>('/api/backup/export', {
        method: 'POST',
        body: { path: path ?? '' },
      }),
    backupImport: (path: string) =>
      call<{
        imported: string[] | null
        stopped: string[] | null
        apps: string[] | null
        leftovers: RollbackLeftover[] | null
      }>('/api/backup/import', {
        method: 'POST',
        body: { path },
      }),
    purge: () => call<void>('/api/volumes', { method: 'DELETE', body: { confirm: 'purge' } }),
  }
}
