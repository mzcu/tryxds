import { useState, type ReactNode } from 'react'
import { addInstance, type Edge, type Instance, type Mesh } from './api'
import { failing, ms, percent, rps } from './format'

const WIDTH = 1000
const NODE = { width: 236, height: 66, gap: 22 }
const BAND = { top: 40, bottom: 16, gap: 16, side: 28 }
const ADD = { height: 28, gap: 14, between: 8 } // buttons below each column, one per version

interface Point {
  x: number
  y: number
}

/** Services are columns in call order, datacenters are rows. */
function layout(mesh: Mesh) {
  const columnStep = (WIDTH - 2 * BAND.side - NODE.width) / Math.max(1, mesh.services.length - 1)
  const nodes = new Map<string, Point>()
  const bands: { dc: string; y: number; height: number }[] = []
  const adds: { dc: string; service: string; version: string; at: Point; width: number }[] = []
  let y = 0
  for (const dc of mesh.datacenters) {
    const columns = mesh.services.map((s) => mesh.instances.filter((i) => i.dc === dc && i.service === s))
    const rows = Math.max(1, ...columns.map((c) => c.length))
    const inner = rows * NODE.height + (rows - 1) * NODE.gap
    columns.forEach((column, c) => {
      const service = mesh.services[c]
      const versions = mesh.versions[service]
      const width = (NODE.width - (versions.length - 1) * ADD.between) / versions.length
      versions.forEach((version, n) => {
        adds.push({
          dc,
          service,
          version,
          at: { x: BAND.side + c * columnStep + n * (width + ADD.between), y: y + BAND.top + inner + ADD.gap },
          width,
        })
      })
      const used = column.length * NODE.height + (column.length - 1) * NODE.gap
      column.forEach((i, row) => {
        nodes.set(i.id, {
          x: BAND.side + c * columnStep,
          y: y + BAND.top + (inner - used) / 2 + row * (NODE.height + NODE.gap),
        })
      })
    })
    const height = BAND.top + inner + ADD.gap + ADD.height + BAND.bottom
    bands.push({ dc, y, height })
    y += height + BAND.gap
  }
  return { nodes, bands, adds, height: y - BAND.gap }
}

export function Topology(props: {
  mesh: Mesh
  selectedId: string | null
  onSelect: (id: string) => void
  onUpdate: (m: Mesh) => void
}) {
  const [error, setError] = useState('')
  const { mesh, selectedId } = props
  const { nodes, bands, adds, height } = layout(mesh)
  const add = (service: string, dc: string, version: string) =>
    addInstance(service, dc, version).then(
      (m) => {
        props.onUpdate(m)
        setError('')
      },
      (e: Error) => setError(e.message),
    )
  const dcOf = new Map(mesh.instances.map((i) => [i.id, i.dc]))
  const busiest = Math.max(1, ...mesh.edges.map((e) => e.rps))
  return (
    <section>
      <svg viewBox={`0 0 ${WIDTH} ${height}`} role="group" aria-label="Service mesh topology">
        {bands.map((b) => (
          <g key={b.dc}>
            <rect className="band" x={0} y={b.y} width={WIDTH} height={b.height} rx={10} />
            <text className="band-label" x={16} y={b.y + 25}>
              Datacenter {b.dc}
            </text>
          </g>
        ))}
        {mesh.edges.map((e) => {
          const from = nodes.get(e.source)
          const to = nodes.get(e.target)
          if (!from || !to || e.rps === 0) return null
          return (
            <EdgePath
              key={`${e.source}>${e.target}`}
              edge={e}
              from={from}
              to={to}
              width={1.5 + (4.5 * e.rps) / busiest}
              crossDc={dcOf.get(e.source) !== dcOf.get(e.target)}
              faded={selectedId !== null && e.source !== selectedId && e.target !== selectedId}
            />
          )
        })}
        {mesh.instances.map((i) => (
          <Node
            key={i.id}
            instance={i}
            ejected={mesh.edges.some((e) => e.target === i.id && e.ejected)}
            at={nodes.get(i.id)!}
            selected={i.id === selectedId}
            onSelect={() => props.onSelect(i.id)}
          />
        ))}
        {adds.map(({ dc, service, version, at, width }) => (
          <SvgButton
            key={`${dc} ${service} ${version}`}
            className="add"
            at={at}
            width={width}
            height={ADD.height}
            label={`Add ${service} ${version} in ${dc}`}
            onPress={() => void add(service, dc, version)}
          >
            <text x={width / 2} y={19} textAnchor="middle">
              + {service} {version}
            </text>
          </SvgButton>
        ))}
      </svg>
      {error && <p className="alert">▲ {error}</p>}
      <ul className="legend">
        <li>
          <Swatch className="edge" /> within a datacenter
        </li>
        <li>
          <Swatch className="edge cross" /> between datacenters
        </li>
        <li>
          <Swatch className="edge failing" /> ▲ 1% or more failing
        </li>
        <li>Thicker lines carry more requests. Point at a line for numbers.</li>
      </ul>
    </section>
  )
}

function Swatch({ className }: { className: string }) {
  return (
    <svg className="swatch" viewBox="0 0 32 8" aria-hidden="true">
      <path className={className} d="M0 4H32" strokeWidth={3} />
    </svg>
  )
}

function EdgePath(props: { edge: Edge; from: Point; to: Point; width: number; crossDc: boolean; faded: boolean }) {
  const { edge, from, to } = props
  const x1 = from.x + NODE.width
  const y1 = from.y + NODE.height / 2
  const x2 = to.x
  const y2 = to.y + NODE.height / 2
  const bend = (x2 - x1) / 2
  const d = `M${x1} ${y1} C${x1 + bend} ${y1} ${x2 - bend} ${y2} ${x2} ${y2}`
  const classes = ['edge', props.crossDc && 'cross', failing(edge.errorRate) && 'failing']
  return (
    <g className={props.faded ? 'faded' : ''}>
      <title>{`${edge.source} → ${edge.target}\n${rps(edge.rps)}, ${percent(edge.errorRate)} errors`}</title>
      <path className={classes.filter(Boolean).join(' ')} d={d} strokeWidth={props.width} />
      <path className="edge-target" d={d} />
    </g>
  )
}

function Node(props: { instance: Instance; ejected: boolean; at: Point; selected: boolean; onSelect: () => void }) {
  const { instance, ejected } = props
  const t = instance.telemetry?.sidecar
  const isFailing = t !== undefined && failing(t.errorRate)
  const classes = [
    'node',
    props.selected && 'selected',
    instance.status === 'ready' ? (!t || isFailing) && 'failing' : 'changing',
  ]
  const note =
    instance.status !== 'ready'
      ? `${instance.status}…`
      : ejected
        ? '▲ ejected'
        : instance.overridden && 'own faults'
  return (
    <SvgButton
      className={classes.filter(Boolean).join(' ')}
      at={props.at}
      width={NODE.width}
      height={NODE.height}
      pressed={props.selected}
      onPress={props.onSelect}
    >
      <text className="node-name" x={14} y={27}>
        {instance.id}
        {instance.version !== 'v1' && (
          <tspan className="node-version" dx={6}>
            {instance.version}
          </tspan>
        )}
      </text>
      {note && (
        <text className="node-note" x={NODE.width - 14} y={27} textAnchor="end">
          {note}
        </text>
      )}
      <text className="node-stats" x={14} y={49}>
        {t
          ? `${rps(t.rps)} · ${isFailing ? '▲ ' : ''}${percent(t.errorRate)} err · p95 ${ms(t.p95Ms)}`
          : instance.status === 'starting'
            ? 'waiting for configuration'
            : '▲ unreachable'}
      </text>
    </SvgButton>
  )
}

function SvgButton(props: {
  className: string
  at: Point
  width: number
  height: number
  label?: string
  pressed?: boolean
  onPress: () => void
  children: ReactNode
}) {
  return (
    <g
      className={`svg-button ${props.className}`}
      transform={`translate(${props.at.x} ${props.at.y})`}
      role="button"
      tabIndex={0}
      aria-label={props.label}
      aria-pressed={props.pressed}
      onClick={props.onPress}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          props.onPress()
        }
      }}
    >
      <rect width={props.width} height={props.height} rx={8} />
      {props.children}
    </g>
  )
}
