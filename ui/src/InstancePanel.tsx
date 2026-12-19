import { deleteFaults, putFaults, removeInstance, type Edge, type Instance, type Mesh } from './api'
import { FaultFields, Form, useDraft } from './Form'
import { percent, rps } from './format'

export function InstancePanel(props: { instance: Instance; edges: Edge[]; onUpdate: (m: Mesh) => void }) {
  const { instance } = props
  const draft = useDraft(instance.faults, (f) => putFaults(instance.id, f), props.onUpdate)
  const ejectedBy = props.edges.filter((e) => e.target === instance.id && e.ejected).map((e) => e.source)
  const calls = props.edges
    .filter((e) => e.source === instance.id)
    .sort((a, b) => a.target.localeCompare(b.target))
  return (
    <section>
      <h2>
        {instance.id} <span className="unit">{instance.version}</span>
      </h2>
      <p>
        <a href={`#/xds/${instance.id}`}>xDS updates</a> · <a href={`#/config/${instance.id}`}>Config dump</a>
      </p>
      {ejectedBy.length > 0 && (
        <p>
          ▲ Ejected after failures, so it gets no calls from {ejectedBy.sort().join(', ')}.
        </p>
      )}
      <h3>Faults at this instance</h3>
      <p className="hint">
        {instance.overridden ? 'Has its own faults; mesh-wide faults do not apply.' : 'Uses the mesh-wide faults.'}
      </p>
      <Form
        draft={draft}
        actions={
          instance.overridden && (
            <button type="button" onClick={() => draft.run(() => deleteFaults(instance.id))}>
              Use mesh-wide
            </button>
          )
        }
      >
        <FaultFields value={draft.value} onChange={draft.edit} />
      </Form>
      {calls.length > 0 && (
        <>
          <h3>Calls to</h3>
          <table>
            <thead>
              <tr>
                <th>Instance</th>
                <th>Requests</th>
                <th>Errors</th>
              </tr>
            </thead>
            <tbody>
              {calls.map((e) => (
                <tr key={e.target}>
                  <td>
                    {e.target}
                    {e.ejected && ' ▲ ejected'}
                  </td>
                  <td>{rps(e.rps)}</td>
                  <td>{percent(e.errorRate)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
      <div className="actions">
        <button
          type="button"
          disabled={instance.status !== 'ready'}
          onClick={() => draft.run(() => removeInstance(instance.id))}
        >
          {instance.status === 'stopping' ? 'Removing…' : 'Remove instance'}
        </button>
      </div>
    </section>
  )
}
