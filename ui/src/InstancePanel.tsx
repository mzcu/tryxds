import { deleteFaults, putFaults, putProperties, removeInstance, type Edge, type Instance, type Mesh } from './api'
import { FaultFields, Form, useDraft } from './Form'
import { failing, percent, rps } from './format'

export function InstancePanel(props: {
  instance: Instance
  edges: Edge[]
  onUpdate: (m: Mesh) => void
  onClose: () => void
}) {
  const { instance } = props
  const draft = useDraft(instance.faults, (f) => putFaults(instance.id, f), props.onUpdate)
  const properties = useDraft(instance.properties, (p) => putProperties(instance.id, p), props.onUpdate)
  const ejectedBy = props.edges.filter((e) => e.target === instance.id && e.ejected).map((e) => e.source)
  const calls = props.edges
    .filter((e) => e.source === instance.id)
    .sort((a, b) => a.target.localeCompare(b.target))
  return (
    <section className="panel">
      <div className="panel-head">
        <h2 className="mono">{instance.id}</h2>
        <button type="button" className="quiet end" aria-label="Close" onClick={props.onClose}>
          ✕
        </button>
      </div>
      <div className="panel-body">
        <p className="hint">
          {instance.version} at {instance.ip || 'no address yet'}
          <br />
          <a href={`#/xds/${instance.id}`}>xDS updates</a> · <a href={`#/config/${instance.id}`}>Config dump</a>
        </p>
        {ejectedBy.length > 0 && (
          <p className="alert">▲ Ejected after failures, so it gets no calls from {ejectedBy.sort().join(', ')}.</p>
        )}
        {calls.length > 0 && (
          <>
            <h3>Calls to</h3>
            <table className="calls">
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
                      <span className="mono">{e.target}</span>
                      {e.ejected && <span className="bad-value"> ▲ ejected</span>}
                    </td>
                    <td>{rps(e.rps)}</td>
                    <td className={failing(e.errorRate) ? 'bad-value' : ''}>
                      {failing(e.errorRate) && '▲ '}
                      {percent(e.errorRate)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </>
        )}
        <h3>Properties</h3>
        <p className="path">
          {Object.entries(instance.allProperties)
            .sort()
            .map(([name, value]) => (
              <span key={name} className="tag">
                {name}={value}
              </span>
            ))}
        </p>
        <form
          className="properties"
          onSubmit={(e) => {
            e.preventDefault()
            properties.apply()
          }}
        >
          <input
            type="text"
            className="mono"
            spellCheck={false}
            aria-label="Own properties"
            placeholder="disk=ssd,rack=a1"
            value={properties.value}
            onChange={(e) => properties.edit(e.target.value.replaceAll(' ', ''))}
          />
          <button type="submit" disabled={!properties.dirty}>
            Set
          </button>
        </form>
        {properties.error && <p className="alert">▲ {properties.error}</p>}
        <p className="hint">Subset rules for the whole mesh can choose instances by these.</p>
        <h3>Faults at this instance</h3>
        <p className="hint">
          {instance.overridden ? 'Has its own faults; mesh-wide faults do not apply.' : 'Uses the mesh-wide faults.'}
        </p>
      </div>
      <Form
        draft={draft}
        actions={
          <>
            {instance.overridden && (
              <button type="button" onClick={() => draft.run(() => deleteFaults(instance.id))}>
                Use mesh-wide
              </button>
            )}
            <button
              type="button"
              className="quiet end"
              title="Remove this instance from the mesh"
              disabled={instance.status !== 'ready'}
              onClick={() => draft.run(() => removeInstance(instance.id))}
            >
              {instance.status === 'stopping' ? 'Removing…' : 'Remove'}
            </button>
          </>
        }
      >
        <FaultFields value={draft.value} onChange={draft.edit} />
      </Form>
    </section>
  )
}
