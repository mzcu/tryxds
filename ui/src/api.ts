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
  retryBudgetPercent: number // replaces retries unless 0
}

/** How long requests keep one service busy, and how many it can work on. */
export interface Work {
  service: string
  medianMs: number
  p99Ms: number
  workers: number
  queue: number
  stopsWhenCancelled: boolean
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

/** Properties and headers are lists such as "tier=gold,rack=a1". */
export interface SubsetRule {
  service: string
  properties: string
  headers: string
  percent: number
}

export interface Subsets {
  rules: SubsetRule[]
  fallback: boolean
}

export interface Settings {
  subsets: Subsets
  canary: Canary
  loadBalancing: LoadBalancing
  retries: Retries
  ejection: Ejection
  limits: Limits
  work: Work
  deadlineMs: number
  passDeadline: boolean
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
  properties: string
  allProperties: Record<string, string>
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

export type Protection = 'unlimited' | 'fixed_limit' | 'budget' | 'no_retries' | 'app_stops' | 'pass_deadline' | 'pass_deadline_budget'
export type ComparisonName = 'retries' | 'deadlines'
export type PhaseName = 'before' | 'slow' | 'after'

/** One second of a run. The fields after p99Ms are about inventory. */
export interface Point {
  second: number
  phase: PhaseName
  sent: number
  ok: number
  p50Ms: number | null
  p99Ms: number | null
  arrived: number | null
  rejected: number | null
  expired: number | null
  done: number | null
  wasted: number | null
  queued: number | null
}

export interface Run {
  id: number
  protection: Protection
  state: 'preparing' | 'running' | 'complete' | 'stopped'
  error: string
  second: number
  points: Point[]
  /** By phase, absent for phases not reached. */
  summary: {
    ok: Partial<Record<PhaseName, number>>
    attemptsPerRequest: Partial<Record<PhaseName, number>>
    wasted: Partial<Record<PhaseName, number>>
    recoverySeconds: number | null
  }
}

export interface Incident {
  comparisons: { name: ComparisonName; protections: Protection[] }[]
  phases: { name: PhaseName; seconds: number }[]
  trafficRps: number
  slowdown: number
  capacityRps: number
  runs: Run[] // newest first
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

export const putProperties = (id: string, properties: string) =>
  request('PUT', `/instances/${id}/properties`, { properties })

export const getIncident = () => request<Incident>('GET', '/incident')
export const startIncident = (protection: Protection) => request<Incident>('POST', '/incident', { protection })
export const stopIncident = () => request<Incident>('DELETE', '/incident')

export const sendRequest = (entry: string, dtab: string, headers: string) =>
  request<Answer>('POST', '/requests', { entry, dtab, headers })

export const getXds = () => request<Xds>('GET', '/xds')
export const getUpdate = (id: number) => request<Resource[]>('GET', `/xds/updates/${id}`)
export const configDumpUrl = (id: string) => `/api/instances/${id}/config_dump`
export const getConfigDump = (id: string) => request<ConfigDump>('GET', `/instances/${id}/config_dump`)
