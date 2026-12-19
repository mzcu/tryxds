export interface Faults {
  delayMs: number
  delayPercent: number
  abortStatus: number
  abortPercent: number
}

export type Algorithm = 'round_robin' | 'random' | 'ring_hash' | 'least_request' | 'least_request_full_scan'

export interface LoadBalancing {
  algorithm: Algorithm
  localPercent: number
  warmUpSeconds: number
}

export interface Ejection {
  failures: number
  seconds: number
}

export interface Limits {
  requests: number
  retries: number
}

export interface Retries {
  service: string
  perTryTimeoutMs: number
  max: number
}

export interface Canary {
  service: string
  percent: number
  mirror: boolean
  users: string
  switchOnRetry: boolean
}

export interface Settings {
  canary: Canary
  loadBalancing: LoadBalancing
  retries: Retries
  ejection: Ejection
  limits: Limits
  deadlineMs: number
  trafficRps: number
  faults: Faults
}

export interface Telemetry {
  sidecar: {
    rps: number
    errorRate: number
    p50Ms: number | null
    p95Ms: number | null
    active: number
    delayRps: number
    abortRps: number
    deadlineRps: number
    cancelledRps: number
    retryRps: number
    overLimitRps: number
    xdsConnected: boolean
  }
  app: { rps: number; errorRate: number; inFlight: number; goroutines: number; heapBytes: number }
}

export interface Instance {
  id: string
  service: string
  dc: string
  ip: string
  version: string
  status: 'starting' | 'ready' | 'stopping'
  faults: Faults
  overridden: boolean
  telemetry: Telemetry | null
}

export interface Edge {
  source: string
  target: string
  rps: number
  errorRate: number
  ejected: boolean
}

export interface Mesh {
  services: string[]
  versions: Record<string, string[]> // by service
  datacenters: string[]
  settings: Settings
  instances: Instance[]
  edges: Edge[]
}

/** The outcome of a single request. */
export interface Answer {
  status: number
  ms: number
  body: string
}

export interface Update {
  id: number
  sidecar: string
  type: string
  version: string
  sentAt: string
  status: 'waiting' | 'accepted' | 'rejected'
  answerMs: number
  error: string
  changed: string[]
}

export interface Xds {
  types: string[]
  sidecars: Record<
    string,
    { connected: boolean; types: Record<string, { latest: Update; acceptedVersion: string } | undefined> }
  >
  updates: Update[]
}

export interface Resource {
  name: string
  before: string
  after: string
}

/** Envoy's own format: each section has an @type and further fields. */
export interface ConfigDump {
  configs: ({ '@type': string } & Record<string, unknown>)[]
}

async function request<T = Mesh>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`/api${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) throw new Error((await res.text()).trim() || res.statusText)
  return res.json()
}

export const getMesh = () => request('GET', '/mesh')
export const putSettings = (s: Settings) => request('PUT', '/settings', s)
export const resetSettings = () => request('DELETE', '/settings')
export const addInstance = (service: string, dc: string, version: string) =>
  request('POST', '/instances', { service, dc, version })
export const removeInstance = (id: string) => request('DELETE', `/instances/${id}`)
export const putFaults = (id: string, f: Faults) => request('PUT', `/instances/${id}/faults`, f)
export const deleteFaults = (id: string) => request('DELETE', `/instances/${id}/faults`)

export const sendRequest = (entry: string, dtab: string) => request<Answer>('POST', '/requests', { entry, dtab })

export const getXds = () => request<Xds>('GET', '/xds')
export const getUpdate = (id: number) => request<Resource[]>('GET', `/xds/updates/${id}`)
export const configDumpUrl = (id: string) => `/api/instances/${id}/config_dump`
export const getConfigDump = (id: string) => request<ConfigDump>('GET', `/instances/${id}/config_dump`)
