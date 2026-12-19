import type { Instance } from './api'
import { failing, ms, percent } from './format'

export function TelemetryTable(props: {
  instances: Instance[]
  selectedId: string | null
  onSelect: (id: string) => void
}) {
  return (
    <section className="panel scroll" aria-label="Telemetry">
      <table>
        <thead>
          <tr>
            <th rowSpan={2}>Instance</th>
            <th colSpan={4} className="group">
              Sidecar
            </th>
            <th colSpan={6} className="group">
              Sidecar, events per second
            </th>
            <th colSpan={4} className="group">
              App
            </th>
          </tr>
          <tr>
            <th className="group">Requests/s</th>
            <th title="Answered with a 5xx status, or cancelled by the caller">Errors</th>
            <th>p50</th>
            <th>p95</th>
            <th className="group" title="Requests delayed by fault injection">
              Delayed
            </th>
            <th title="Requests failed by fault injection">Failed</th>
            <th title="Requests cut off by the deadline at this instance">Past deadline</th>
            <th title="Requests the caller gave up on, for example because its own deadline passed">Cancelled</th>
            <th title="Calls this instance made again, because an attempt failed or took too long">Retried</th>
            <th title="Calls and retries this instance could not make because of a limit">Over limit</th>
            <th className="group">Requests/s</th>
            <th>Errors</th>
            <th>In flight</th>
            <th>Heap</th>
          </tr>
        </thead>
        <tbody>
          {props.instances.map((i) => {
            const t = i.telemetry
            return (
              // A click on the name, also by keyboard, arrives here as well.
              <tr
                key={i.id}
                className={`clickable ${i.id === props.selectedId ? 'selected' : ''}`}
                onClick={() => props.onSelect(i.id)}
              >
                <td>
                  <StatusDot instance={i} />
                  <button type="button" className="link mono" aria-pressed={i.id === props.selectedId}>
                    {i.id}
                  </button>
                </td>
                {t ? (
                  <>
                    <Rate value={t.sidecar.rps} group />
                    <ErrorCell rate={t.sidecar.errorRate} />
                    <td>{ms(t.sidecar.p50Ms)}</td>
                    <td>{ms(t.sidecar.p95Ms)}</td>
                    <Rate value={t.sidecar.delayRps} group />
                    <Rate value={t.sidecar.abortRps} />
                    <Rate value={t.sidecar.deadlineRps} />
                    <Rate value={t.sidecar.cancelledRps} />
                    <Rate value={t.sidecar.retryRps} />
                    <Rate value={t.sidecar.overLimitRps} />
                    <Rate value={t.app.rps} group />
                    <ErrorCell rate={t.app.errorRate} />
                    <td className={t.app.inFlight === 0 ? 'zero' : ''}>{t.app.inFlight}</td>
                    <td>{(t.app.heapBytes / 1e6).toFixed(1)} MB</td>
                  </>
                ) : (
                  <td colSpan={14} className="group">
                    {i.status === 'starting' ? 'starting…' : <span className="bad-value">▲ unreachable</span>}
                  </td>
                )}
              </tr>
            )
          })}
        </tbody>
      </table>
    </section>
  )
}

function StatusDot({ instance }: { instance: Instance }) {
  const t = instance.telemetry
  const kind = instance.status !== 'ready' ? 'changing' : !t || failing(t.sidecar.errorRate) ? 'bad' : ''
  return <span className={`dot ${kind}`} title={instance.status} />
}

function Rate({ value, group }: { value: number; group?: boolean }) {
  return <td className={`${group ? 'group' : ''} ${value === 0 ? 'zero' : ''}`}>{value.toFixed(1)}</td>
}

function ErrorCell({ rate }: { rate: number }) {
  if (failing(rate)) return <td className="bad-value">▲ {percent(rate)}</td>
  return <td className={rate === 0 ? 'zero' : ''}>{percent(rate)}</td>
}
