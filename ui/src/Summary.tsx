import { useEffect, useState } from 'react'
import type { Mesh } from './api'
import { failing, ms, percent, rps } from './format'

const WINDOW_MS = 120_000
const SPARK = { width: 84, height: 24, pad: 3 }

interface Totals {
  rps: number
  errorRate: number
  p95Ms: number | null
  crossDc: number
  retryRps: number
  ejected: number
}

export interface Sample {
  at: number
  totals: Totals
}

const TILES: {
  total: keyof Totals
  label: string
  title: string
  show: (v: number | null) => string
  bad?: (v: number) => boolean
  /** The top of the sparkline is at least this, so that small changes look small. */
  atLeast: number
}[] = [
  { total: 'rps', label: 'Requests', title: 'Requests that enter the mesh', show: (v) => rps(v ?? 0), atLeast: 1 },
  {
    total: 'errorRate',
    label: 'Errors',
    title: 'Share of the requests entering the mesh that fail',
    show: (v) => percent(v ?? 0),
    bad: failing,
    atLeast: 0.05,
  },
  {
    total: 'p95Ms',
    label: 'Slowest p95',
    title: 'The highest p95 among the instances where requests enter the mesh',
    show: ms,
    atLeast: 20,
  },
  {
    total: 'crossDc',
    label: 'Between datacenters',
    title: 'Share of the calls between instances that go to the other datacenter',
    show: (v) => percent(v ?? 0),
    atLeast: 1,
  },
  { total: 'retryRps', label: 'Retried', title: 'Calls made again, by all sidecars', show: (v) => rps(v ?? 0), atLeast: 1 },
  {
    total: 'ejected',
    label: 'Ejected',
    title: 'Instances that at least one caller has stopped calling',
    show: String,
    bad: (v) => v > 0,
    atLeast: 1,
  },
]

const sum = (values: number[]) => values.reduce((a, b) => a + b, 0)

function totals(mesh: Mesh): Totals {
  const sidecars = mesh.instances.flatMap((i) => (i.telemetry ? [{ ...i.telemetry.sidecar, service: i.service }] : []))
  const entries = sidecars.filter((s) => s.service === mesh.services[0])
  const requests = sum(entries.map((s) => s.rps))
  const dcOf = new Map(mesh.instances.map((i) => [i.id, i.dc]))
  const calls = sum(mesh.edges.map((e) => e.rps))
  const p95s = entries.flatMap((s) => s.p95Ms ?? [])
  return {
    rps: requests,
    errorRate: requests > 0 ? sum(entries.map((s) => s.rps * s.errorRate)) / requests : 0,
    p95Ms: p95s.length > 0 ? Math.max(...p95s) : null,
    crossDc: calls > 0 ? sum(mesh.edges.filter((e) => dcOf.get(e.source) !== dcOf.get(e.target)).map((e) => e.rps)) / calls : 0,
    retryRps: sum(sidecars.map((s) => s.retryRps)),
    ejected: new Set(mesh.edges.filter((e) => e.ejected).map((e) => e.target)).size,
  }
}

/** Remembers the last two minutes. Used above the pages, so that changing the page keeps them. */
export function useHistory(mesh: Mesh | null) {
  const [history, setHistory] = useState<Sample[]>([])
  useEffect(() => {
    if (!mesh) return
    const at = Date.now()
    setHistory((h) => [...h.filter((s) => s.at > at - WINDOW_MS), { at, totals: totals(mesh) }])
  }, [mesh])
  return history
}

export function Summary({ history }: { history: Sample[] }) {
  return (
    <section className="panel summary" aria-label="Summary">
      {TILES.map((tile) => (
        <Tile key={tile.total} {...tile} history={history} />
      ))}
    </section>
  )
}

/** Pointing at the sparkline shows the value at that time instead of the current one. */
function Tile(props: (typeof TILES)[number] & { history: Sample[] }) {
  const { history } = props
  const [pointedAt, setPointedAt] = useState<number | null>(null)
  const latest = history.at(-1)
  if (!latest) return null

  const top = Math.max(props.atLeast, ...history.map((s) => s.totals[props.total] ?? 0))
  const x = (s: Sample) => SPARK.width - ((latest.at - s.at) / WINDOW_MS) * SPARK.width
  const y = (v: number) => SPARK.height - SPARK.pad - (v / top) * (SPARK.height - 2 * SPARK.pad)
  const distance = (s: Sample) => Math.abs(x(s) - pointedAt!)
  const shown = pointedAt === null ? latest : history.reduce((a, b) => (distance(b) < distance(a) ? b : a))
  const value = shown.totals[props.total]
  const known = history.filter((s) => s.totals[props.total] !== null)
  const bad = value !== null && props.bad?.(value)
  return (
    <div className="tile" title={props.title}>
      <div className="tile-label">
        {shown === latest ? props.label : `${Math.round((latest.at - shown.at) / 1000)} s ago`}
      </div>
      <div className={`tile-value ${bad ? 'bad-value' : ''}`}>
        {bad && '▲ '}
        {props.show(value)}
      </div>
      <svg
        className="spark"
        width={SPARK.width}
        height={SPARK.height}
        aria-hidden="true"
        onPointerMove={(e) => setPointedAt(e.clientX - e.currentTarget.getBoundingClientRect().left)}
        onPointerLeave={() => setPointedAt(null)}
      >
        <rect width={SPARK.width} height={SPARK.height} fill="transparent" />
        <line x2={SPARK.width} y1={SPARK.height - 0.5} y2={SPARK.height - 0.5} />
        <path d={known.map((s, n) => `${n ? 'L' : 'M'}${x(s)} ${y(s.totals[props.total]!)}`).join('')} />
        {value !== null && <circle cx={x(shown)} cy={y(value)} r={3.5} />}
      </svg>
    </div>
  )
}
