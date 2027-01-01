import { useState } from 'react'
import { startIncident, stopIncident, type ComparisonName, type Incident, type PhaseName, type Point, type Protection, type Run } from './api'
import { percent } from './format'
import { useWidth } from './hooks'

const PROTECTIONS: Record<Protection, { name: string; what: string }> = {
  unlimited: { name: 'Unlimited retries', what: 'Up to 2 retries for every call, whatever else is going on.' },
  fixed_limit: { name: '3 retries at a time', what: "Envoy's default limit, for each caller." },
  budget: { name: '20% retry budget', what: 'Retries may be 20% of the calls in progress, for each caller.' },
  no_retries: { name: 'No retries', what: 'A call that fails is not sent again.' },
  app_stops: {
    name: 'App stops when cancelled',
    what: 'Retries are unlimited, but inventory drops calls whose caller gave up. Otherwise it finishes them.',
  },
  pass_deadline: {
    name: 'Time left passed on',
    what: 'Retries are unlimited, but inventory knows how long callers wait, and turns down what it can’t finish in time.',
  },
  pass_deadline_budget: {
    name: 'Time left and 20% budget',
    what: 'Inventory turns down what it can’t finish in time, and retries may be 20% of the calls in progress.',
  },
}

const COMPARISONS: Record<ComparisonName, string> = { retries: 'Limits on retries', deadlines: 'Deadlines' }

const phaseName = (name: PhaseName, i: Incident) =>
  ({ before: 'Normal', slow: `${i.slowdown}× slower`, after: 'Fine again' })[name]

const inProgress = (r: Run) => r.state === 'preparing' || r.state === 'running'

/** In the top bar, as the incident also shows on the other pages. */
export function IncidentStatus({ incident }: { incident: Incident }) {
  const run = incident.runs.find(inProgress)
  if (!run) return null
  return (
    <div>
      <a href="#/incident">Retry storm running: {stage(incident, run)}</a>
    </div>
  )
}

function stage(incident: Incident, run: Run) {
  if (run.state === 'preparing') return 'preparing'
  let end = 0
  for (const { name, seconds } of incident.phases) {
    end += seconds
    if (run.second < end) return `${phaseName(name, incident).toLowerCase()}, ${end - run.second} s left`
  }
  return 'last answers'
}

export function IncidentPage({ incident, onUpdate }: { incident: Incident; onUpdate: (i: Incident) => void }) {
  const [compare, setCompare] = useState<ComparisonName>('retries')
  const [protection, setProtection] = useState<Protection>('unlimited')
  const [error, setError] = useState('')
  const [hidden, setHidden] = useState<Protection[]>([])
  const { protections } = incident.comparisons.find((c) => c.name === compare)!
  const running = incident.runs.find(inProgress)
  const act = async (action: () => Promise<Incident>) => {
    try {
      onUpdate(await action())
      setError('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }
  // The newest run with each protection, without ones that were stopped early.
  const latest = protections.flatMap(
    (p) => incident.runs.find((r) => r.protection === p && r.state !== 'stopped') ?? [],
  )
  const shown = latest.filter((r) => !hidden.includes(r.protection))
  const failed = incident.runs[0]?.error
  return (
    <main className="single">
      <div className="stage">
        <section className="panel">
          <div className="panel-body incident-intro">
            <p>
              Inventory gets {incident.slowdown} times slower for {incident.phases.find((p) => p.name === 'slow')?.seconds} seconds. Calls to it time
              out and are sent again, which can give it more work than it can do. The question is whether the mesh recovers
              once inventory is fast again.
            </p>
            <form
              className="incident-form"
              onSubmit={(e) => {
                e.preventDefault()
                void act(() => startIncident(protection))
              }}
            >
              <label>
                <span>Compare</span>
                <select
                  value={compare}
                  onChange={(e) => {
                    setCompare(e.target.value as ComparisonName)
                    setProtection('unlimited') // part of every comparison
                  }}
                >
                  {incident.comparisons.map((c) => (
                    <option key={c.name} value={c.name}>
                      {COMPARISONS[c.name]}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                <span>Protection</span>
                <select
                  value={running?.protection ?? protection}
                  disabled={!!running}
                  onChange={(e) => setProtection(e.target.value as Protection)}
                >
                  {/* The one running can be from the other comparison. */}
                  {(running && !protections.includes(running.protection) ? [running.protection] : protections).map((p) => (
                    <option key={p} value={p}>
                      {PROTECTIONS[p].name}
                    </option>
                  ))}
                </select>
              </label>
              {running ? (
                <button type="button" onClick={() => act(stopIncident)}>
                  Stop
                </button>
              ) : (
                <button type="submit" className="primary">
                  Start
                </button>
              )}
              <span className="hint" aria-live="polite">
                {running ? capitalize(stage(incident, running)) : PROTECTIONS[protection].what}
              </span>
            </form>
            {(error || failed) && <p className="alert">▲ {error || failed}</p>}
            <p className="hint">
              A run replaces all settings and faults, and puts them back at the end. Watch it on the{' '}
              <a href="#/">Mesh page</a> too.
            </p>
          </div>
        </section>
        {latest.length > 0 && (
          <>
            <section className="panel scroll">
              <Comparison
                runs={latest}
                hidden={hidden}
                onToggle={(p) => setHidden((h) => (h.includes(p) ? h.filter((x) => x !== p) : [...h, p]))}
              />
            </section>
            <div className="charts">
              {CHARTS.map((c) => (
                <Chart key={c.title} {...c} incident={incident} runs={shown} />
              ))}
            </div>
          </>
        )}
      </div>
    </main>
  )
}

const capitalize = (s: string) => s[0].toUpperCase() + s.slice(1)
const share = (v: number | undefined) => (v === undefined ? '–' : percent(v))

/** Also the legend of the charts. */
function Comparison(props: { runs: Run[]; hidden: Protection[]; onToggle: (p: Protection) => void }) {
  return (
    <table className="comparison">
      <thead>
        <tr>
          <th>Latest run with</th>
          <th title="Share of requests that succeeded">OK before</th>
          <th title="Share of requests that succeeded">OK while slow</th>
          <th title="Share of requests that succeeded">OK after</th>
          <th title="Calls that reach inventory for each request entering the mesh, after the slowdown">
            Calls per request after
          </th>
          <th title="Share of inventory's work after the slowdown that was for callers that had given up">
            Wasted work after
          </th>
          <th title="Time after the slowdown until at least 95% of requests succeed, over 5 seconds, and continue to">
            Recovered after
          </th>
        </tr>
      </thead>
      <tbody>
        {props.runs.map((r) => {
          const { ok, attemptsPerRequest, wasted, recoverySeconds } = r.summary
          return (
            <tr key={r.id}>
              <td>
                <label className="check">
                  <input
                    type="checkbox"
                    checked={!props.hidden.includes(r.protection)}
                    onChange={() => props.onToggle(r.protection)}
                  />
                  <span className={`key ${r.protection}`} />
                  {PROTECTIONS[r.protection].name}
                </label>
              </td>
              <td>{share(ok.before)}</td>
              <td>{share(ok.slow)}</td>
              <td>{share(ok.after)}</td>
              <td>{attemptsPerRequest.after?.toFixed(2) ?? '–'}</td>
              <td>{share(wasted.after)}</td>
              <td className={r.state === 'complete' && recoverySeconds === null ? 'bad-value' : ''}>
                {r.state !== 'complete' ? 'running' : recoverySeconds === null ? '▲ never' : `${recoverySeconds} s`}
              </td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}

interface ChartProps {
  title: string
  hint: string
  value: (p: Point) => number | null
  show: (v: number) => string
  /** The top of the axis is at least this. */
  atLeast: number
  line?: (i: Incident) => { at: number; label: string }
}

const CHARTS: ChartProps[] = [
  {
    title: 'Requests that succeed',
    hint: 'As users see it',
    value: (p) => (p.sent > 0 ? p.ok / p.sent : null),
    show: (v) => `${Math.round(v * 100)}%`,
    atLeast: 1,
  },
  {
    title: 'Calls arriving at inventory',
    hint: 'Per second, with retries',
    value: (p) => p.arrived,
    show: (v) => `${Math.round(v)}`,
    atLeast: 200,
    line: (i) => ({ at: i.capacityRps, label: 'capacity when not slow' }),
  },
  {
    title: 'Wasted work',
    hint: "Share of inventory's work for callers that gave up",
    value: (p) => (p.done ? p.wasted! / p.done : null),
    show: (v) => `${Math.round(v * 100)}%`,
    atLeast: 1,
  },
  {
    title: 'Calls waiting at inventory',
    hint: 'At both instances together',
    value: (p) => p.queued,
    show: (v) => `${Math.round(v)}`,
    atLeast: 200,
  },
]

const HEIGHT = 190
const PAD = { left: 40, right: 12, top: 20, bottom: 20 }

function Chart({ title, hint, value, show, atLeast, line, incident, runs }: ChartProps & { incident: Incident; runs: Run[] }) {
  const { ref, width } = useWidth<HTMLDivElement>()
  const [pointedAt, setPointedAt] = useState<number | null>(null)
  const seconds = incident.phases.reduce((sum, p) => sum + p.seconds, 0)
  const limit = line?.(incident)
  const highest = Math.max(atLeast, limit?.at ?? 0, ...runs.flatMap((r) => r.points.map((p) => value(p) ?? 0)))
  const top = highest > 1 ? Math.ceil(highest / 100) * 100 : highest
  const x = (second: number) => PAD.left + (second / seconds) * (width - PAD.left - PAD.right)
  const y = (v: number) => HEIGHT - PAD.bottom - (v / top) * (HEIGHT - PAD.top - PAD.bottom)
  const starts = incident.phases.map((_, n) => incident.phases.slice(0, n).reduce((sum, p) => sum + p.seconds, 0))
  const path = (r: Run) => {
    let pen = 'M' // lifted where there is no value
    return r.points
      .map((p) => {
        const v = value(p)
        if (v === null) {
          pen = 'M'
          return ''
        }
        const step = `${pen}${x(p.second + 0.5)} ${y(v)}`
        pen = 'L'
        return step
      })
      .join('')
  }
  const at = (r: Run) => {
    const p = pointedAt === null ? undefined : r.points[pointedAt]
    return p ? value(p) : null
  }
  return (
    <section className="panel chart">
      <div className="panel-head">
        <h2>{title}</h2>
        <span className="hint">{hint}</span>
      </div>
      <div ref={ref} className="chart-body">
        {width > 0 && (
          <svg
            width={width}
            height={HEIGHT}
            role="img"
            aria-label={`${title}, by second. The table above has the totals.`}
            onPointerMove={(e) => {
              const left = e.clientX - e.currentTarget.getBoundingClientRect().left
              const second = Math.floor(((left - PAD.left) / (width - PAD.left - PAD.right)) * seconds)
              setPointedAt(second >= 0 && second < seconds ? second : null)
            }}
            onPointerLeave={() => setPointedAt(null)}
          >
            {incident.phases.map((p, n) => (
              <g key={p.name}>
                {p.name === 'slow' && (
                  <rect
                    className="slow-phase"
                    x={x(starts[n])}
                    y={PAD.top}
                    width={x(starts[n] + p.seconds) - x(starts[n])}
                    height={HEIGHT - PAD.top - PAD.bottom}
                  />
                )}
                <text className="axis" x={x(starts[n]) + 3} y={PAD.top - 7}>
                  {phaseName(p.name, incident)}
                </text>
                <text className="axis" x={x(starts[n])} y={HEIGHT - 6} textAnchor="middle">
                  {starts[n]} s
                </text>
              </g>
            ))}
            <text className="axis" x={x(seconds)} y={HEIGHT - 6} textAnchor="end">
              {seconds} s
            </text>
            {[0, 0.5, 1].map((f) => (
              <g key={f}>
                <line className="grid" x1={PAD.left} x2={width - PAD.right} y1={y(top * f)} y2={y(top * f)} />
                <text className="axis" x={PAD.left - 6} y={y(top * f) + 4} textAnchor="end">
                  {show(top * f)}
                </text>
              </g>
            ))}
            {limit && (
              <>
                <line className="limit" x1={PAD.left} x2={width - PAD.right} y1={y(limit.at)} y2={y(limit.at)} />
                <text className="axis halo" x={width - PAD.right - 2} y={y(limit.at) - 5} textAnchor="end">
                  {limit.label}
                </text>
              </>
            )}
            {pointedAt !== null && (
              <line className="crosshair" x1={x(pointedAt + 0.5)} x2={x(pointedAt + 0.5)} y1={PAD.top} y2={HEIGHT - PAD.bottom} />
            )}
            {runs.map((r) => (
              <path key={r.id} className={`series ${r.protection}`} d={path(r)} />
            ))}
            {runs.map((r) => {
              const v = at(r)
              return v !== null && <circle key={r.id} className={`series ${r.protection}`} cx={x(pointedAt! + 0.5)} cy={y(v)} r={4} />
            })}
          </svg>
        )}
        {pointedAt !== null && runs.some((r) => at(r) !== null) && (
          <div
            className="tooltip"
            style={
              pointedAt < seconds / 2 ? { left: x(pointedAt + 0.5) + 10, top: PAD.top } : { right: width - x(pointedAt + 0.5) + 10, top: PAD.top }
            }
          >
            <div className="muted">Second {pointedAt + 1}</div>
            {runs.map((r) => {
              const v = at(r)
              return (
                v !== null && (
                  <div key={r.id}>
                    <span className={`key ${r.protection}`} /> <strong>{show(v)}</strong> {PROTECTIONS[r.protection].name}
                  </div>
                )
              )
            })}
          </div>
        )}
      </div>
    </section>
  )
}
