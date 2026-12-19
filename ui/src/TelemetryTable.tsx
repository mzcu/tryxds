import type { Instance } from './api'
import { failing, ms, percent, rps } from './format'

export function TelemetryTable(props: {
  instances: Instance[]
  selectedId: string | null
  onSelect: (id: string) => void
}) {
  return (
    <section className="scroll">
      <table>
        <thead>
          <tr>
            <th rowSpan={2}>Instance</th>
            <th colSpan={10} className="group">
              Sidecar
            </th>
            <th colSpan={4} className="group">
              App
            </th>
          </tr>
          <tr>
            <th className="group">Requests</th>
            <th title="Answered with a 5xx status, or cancelled by the caller">Errors</th>
            <th>p50</th>
            <th>p95</th>
            <th title="Requests delayed by fault injection">Delayed</th>
            <th title="Requests failed by fault injection">Failed</th>
            <th title="Requests cut off by the deadline at this instance">Past deadline</th>
            <th title="Requests the caller gave up on, for example because its own deadline passed">Cancelled</th>
            <th title="Calls this instance made again, because an attempt failed or took too long">Retried</th>
            <th title="Calls and retries this instance could not make because of a limit">Over limit</th>
            <th className="group">Requests</th>
            <th>Errors</th>
            <th>In flight</th>
            <th>Heap</th>
          </tr>
        </thead>
        <tbody>
          {props.instances.map((i) => {
            const t = i.telemetry
            return (
              <tr key={i.id} className={i.id === props.selectedId ? 'selected' : ''}>
                <td>
                  <button type="button" className="link" onClick={() => props.onSelect(i.id)}>
                    {i.id}
                  </button>
                  {i.version !== 'v1' && ` ${i.version}`}
                </td>
                {t ? (
                  <>
                    <td className="group">{rps(t.sidecar.rps)}</td>
                    <ErrorCell rate={t.sidecar.errorRate} />
                    <td>{ms(t.sidecar.p50Ms)}</td>
                    <td>{ms(t.sidecar.p95Ms)}</td>
                    <td>{rps(t.sidecar.delayRps)}</td>
                    <td>{rps(t.sidecar.abortRps)}</td>
                    <td>{rps(t.sidecar.deadlineRps)}</td>
                    <td>{rps(t.sidecar.cancelledRps)}</td>
                    <td>{rps(t.sidecar.retryRps)}</td>
                    <td>{rps(t.sidecar.overLimitRps)}</td>
                    <td className="group">{rps(t.app.rps)}</td>
                    <ErrorCell rate={t.app.errorRate} />
                    <td>{t.app.inFlight}</td>
                    <td>{(t.app.heapBytes / 1e6).toFixed(1)} MB</td>
                  </>
                ) : (
                  <td colSpan={14} className="group">
                    {i.status === 'starting' ? 'starting…' : '▲ unreachable'}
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

function ErrorCell({ rate }: { rate: number }) {
  return <td>{failing(rate) ? <strong>▲ {percent(rate)}</strong> : percent(rate)}</td>
}
