import { useState, type PointerEvent, type ReactNode } from 'react'
import { addInstance, type Edge, type Instance, type Mesh } from './api'
import { failing, ms, percent, rps } from './format'
import { useWidth } from './hooks'

// All sizes are in pixels, as the drawing is laid out for the width it gets.
const MIN_WIDTH = 750
const RAIL = 28 // names the datacenter
const SIDE = 14
const NODE = { maxWidth: 240, height: 46, gap: 10 }
const COLUMN_GAP = 50 // at least, for the lines
const BAND = { top: 32, bottom: 12, gap: 8 }
const ADD = { width: 36, height: 18, gap: 4 } // buttons above each column, one per version
const PORT = { gap: 9, margin: 8 } // where lines meet an instance

interface Point {
  x: number
  y: number
}

/** Services are columns in call order, datacenters are rows. */
function layout(mesh: Mesh, width: number) {
  const left = RAIL + SIDE
  const count = mesh.services.length
  const inner = width - left - SIDE
  const nodeWidth = Math.min(NODE.maxWidth, (inner - (count - 1) * COLUMN_GAP) / count)
  const columnStep = (inner - nodeWidth) / Math.max(1, count - 1)
  const nodes = new Map<string, Point>()
  const bands: { dc: string; y: number; height: number }[] = []
  const columns: { dc: string; service: string; at: Point }[] = []
  let y = 0
  for (const dc of mesh.datacenters) {
    const members = mesh.services.map((s) => mesh.instances.filter((i) => i.dc === dc && i.service === s))
    const stackHeight = (n: number) => n * NODE.height + (n - 1) * NODE.gap
    const tallest = stackHeight(Math.max(1, ...members.map((m) => m.length)))
    members.forEach((column, c) => {
      const x = left + c * columnStep
      columns.push({ dc, service: mesh.services[c], at: { x, y } })
      const top = y + BAND.top + (tallest - stackHeight(column.length)) / 2
      column.forEach((i, row) => nodes.set(i.id, { x, y: top + row * (NODE.height + NODE.gap) }))
    })
    const height = BAND.top + tallest + BAND.bottom
    bands.push({ dc, y, height })
    y += height + BAND.gap
  }
  return { nodes, nodeWidth, bands, columns, height: y - BAND.gap }
}

const keyOf = (e: Edge) => `${e.source}>${e.target}`

/** Spreads the lines along the sides of the instances, ordered so that they cross as little as possible. */
function ports(edges: Edge[], nodes: Map<string, Point>, end: 'source' | 'target') {
  const other = end === 'source' ? 'target' : 'source'
  const result = new Map<string, number>()
  for (const [id, at] of nodes) {
    const own = edges.filter((e) => e[end] === id).sort((a, b) => nodes.get(a[other])!.y - nodes.get(b[other])!.y)
    const gap = Math.min(PORT.gap, (NODE.height - 2 * PORT.margin) / Math.max(1, own.length - 1))
    own.forEach((e, n) => result.set(keyOf(e), at.y + NODE.height / 2 + (n - (own.length - 1) / 2) * gap))
  }
  return result
}

export function Topology(props: {
  mesh: Mesh
  selectedId: string | null
  onSelect: (id: string) => void
  onUpdate: (m: Mesh) => void
}) {
  const [error, setError] = useState('')
  const [pointed, setPointed] = useState<{ key: string; at: Point } | null>(null)
  const { ref, width } = useWidth<HTMLDivElement>()
  const { mesh, selectedId } = props
  const add = (service: string, dc: string, version: string) =>
    addInstance(service, dc, version).then(
      (m) => {
        props.onUpdate(m)
        setError('')
      },
      (e: Error) => setError(e.message),
    )
  return (
    <section className="panel">
      <div className="panel-head">
        <h2>Topology</h2>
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
      </div>
      {error && <p className="alert panel-body">▲ {error}</p>}
      <div className="panel-body scroll">
        <div className="topology" ref={ref}>
          {width > 0 && drawing()}
        </div>
      </div>
    </section>
  )

  function drawing() {
    const { nodes, nodeWidth, bands, columns, height } = layout(mesh, Math.max(MIN_WIDTH, width))
    const edges = mesh.edges.filter((e) => nodes.has(e.source) && nodes.has(e.target))
    const starts = ports(edges, nodes, 'source')
    const ends = ports(edges, nodes, 'target')
    const dcOf = new Map(mesh.instances.map((i) => [i.id, i.dc]))
    const busiest = Math.max(1, ...edges.map((e) => e.rps))
    const pointedEdge = pointed && edges.find((e) => keyOf(e) === pointed.key && e.rps > 0)
    return (
      <>
        <svg width={Math.max(MIN_WIDTH, width)} height={height} role="group" aria-label="Service mesh topology">
          {bands.map((b) => (
            <g key={b.dc}>
              <rect className="band" y={b.y} width="100%" height={b.height} rx={5} />
              <path className="rail" d={`M${RAIL} ${b.y}h${5 - RAIL}q-5 0-5 5v${b.height - 10}q0 5 5 5h${RAIL - 5}z`} />
              <text
                className="rail-label"
                transform={`translate(${RAIL / 2 + 4} ${b.y + b.height / 2}) rotate(-90)`}
                textAnchor="middle"
              >
                Datacenter {b.dc}
              </text>
            </g>
          ))}
          {edges.map((e) => {
            if (e.rps === 0) return null
            const key = keyOf(e)
            return (
              <EdgePath
                key={key}
                edge={e}
                from={{ x: nodes.get(e.source)!.x + nodeWidth, y: starts.get(key)! }}
                to={{ x: nodes.get(e.target)!.x, y: ends.get(key)! }}
                width={1 + (2.5 * e.rps) / busiest}
                crossDc={dcOf.get(e.source) !== dcOf.get(e.target)}
                faded={selectedId !== null && e.source !== selectedId && e.target !== selectedId}
                onPoint={(at) => setPointed(at && { key, at })}
              />
            )
          })}
          {columns.map(({ dc, service, at }) => {
            const versions = mesh.versions[service]
            return (
              <g key={`${dc} ${service}`}>
                <text className="column-label" x={at.x + 1} y={at.y + 21}>
                  {service}
                </text>
                {versions.map((version, n) => (
                  <SvgButton
                    key={version}
                    className="add"
                    at={{
                      x: at.x + nodeWidth - (versions.length - n) * ADD.width - (versions.length - n - 1) * ADD.gap,
                      y: at.y + 8,
                    }}
                    width={ADD.width}
                    height={ADD.height}
                    label={`Add ${service} ${version} in ${dc}`}
                    onPress={() => void add(service, dc, version)}
                  >
                    <title>{`Add ${service} ${version} in ${dc}`}</title>
                    <text x={ADD.width / 2} y={13} textAnchor="middle">
                      + {version}
                    </text>
                  </SvgButton>
                ))}
              </g>
            )
          })}
          {mesh.instances.map((i) => (
            <Node
              key={i.id}
              instance={i}
              ejected={mesh.edges.some((e) => e.target === i.id && e.ejected)}
              at={nodes.get(i.id)!}
              width={nodeWidth}
              selected={i.id === selectedId}
              onSelect={() => props.onSelect(i.id)}
            />
          ))}
        </svg>
        {pointed && pointedEdge && (
          <div
            className="tooltip"
            style={{
              left: pointed.at.x,
              top: pointed.at.y,
              // Towards the middle, as the panel cuts off what leaves it.
              transform: `translate(-50%, ${pointed.at.y > height / 2 ? 'calc(-100% - 10px)' : '16px'})`,
            }}
          >
            <div className="mono">
              {pointedEdge.source} → {pointedEdge.target}
            </div>
            {rps(pointedEdge.rps)},{' '}
            <span className={failing(pointedEdge.errorRate) ? 'bad-value' : ''}>
              {failing(pointedEdge.errorRate) && '▲ '}
              {percent(pointedEdge.errorRate)} errors
            </span>
          </div>
        )}
      </>
    )
  }
}

function Swatch({ className }: { className: string }) {
  return (
    <svg viewBox="0 0 24 8" aria-hidden="true">
      <path className={className} d="M0 4H24" strokeWidth={2} />
    </svg>
  )
}

function EdgePath(props: {
  edge: Edge
  from: Point
  to: Point
  width: number
  crossDc: boolean
  faded: boolean
  onPoint: (at: Point | null) => void
}) {
  const { edge, from, to } = props
  const bend = (to.x - from.x) / 2
  const d = `M${from.x} ${from.y} C${from.x + bend} ${from.y} ${to.x - bend} ${to.y} ${to.x} ${to.y}`
  const classes = ['edge', props.crossDc && 'cross', failing(edge.errorRate) && 'failing']
  const point = (e: PointerEvent<SVGGElement>) => {
    const origin = e.currentTarget.ownerSVGElement!.getBoundingClientRect()
    props.onPoint({ x: e.clientX - origin.left, y: e.clientY - origin.top })
  }
  return (
    <g
      className={props.faded ? 'faded' : ''}
      onPointerEnter={point}
      onPointerMove={point}
      onPointerLeave={() => props.onPoint(null)}
    >
      <path className={classes.filter(Boolean).join(' ')} d={d} strokeWidth={props.width} />
      <path className="edge-target" d={d} />
    </g>
  )
}

function Node(props: {
  instance: Instance
  ejected: boolean
  at: Point
  width: number
  selected: boolean
  onSelect: () => void
}) {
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
      width={props.width}
      height={NODE.height}
      pressed={props.selected}
      onPress={props.onSelect}
    >
      <circle cx={14} cy={15} r={3.5} />
      <text className="node-name" x={24} y={19}>
        {instance.id}
      </text>
      {note && (
        // On the border, where it leaves the name its room.
        <text className="node-note" x={props.width - 10} y={4} textAnchor="end">
          {note}
        </text>
      )}
      <text className="node-stats" x={24} y={36}>
        {t ? (
          <>
            {rps(t.rps)} ·{' '}
            <tspan className={isFailing ? 'bad-value' : ''}>
              {isFailing && '▲ '}
              {percent(t.errorRate)} err
            </tspan>{' '}
            · p95 {ms(t.p95Ms)}
          </>
        ) : instance.status === 'starting' ? (
          'waiting for configuration'
        ) : (
          '▲ unreachable'
        )}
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
      <rect width={props.width} height={props.height} rx={5} />
      {props.children}
    </g>
  )
}
