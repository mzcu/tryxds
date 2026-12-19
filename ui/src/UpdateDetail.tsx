import { useEffect, useState } from 'react'
import { getUpdate, type Resource, type Update } from './api'
import { diffLines } from './diff'
import { time } from './format'
import { Answer } from './XdsPage'

export function UpdateDetail({ update, onClose }: { update: Update; onClose: () => void }) {
  const [resources, setResources] = useState<Resource[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    getUpdate(update.id).then(setResources, (e: Error) => setError(e.message))
  }, [update.id])

  const changed = resources?.filter((r) => r.before !== r.after) ?? []
  const unchanged = resources?.filter((r) => r.before === r.after) ?? []
  return (
    <section>
      <div className="panel-head">
        <h2>
          {update.type} v{update.version} to <span className="mono">{update.sidecar}</span>
        </h2>
        <button type="button" className="quiet end" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </div>
      <div className="panel-body">
        <p className="hint">
          Sent {time(update.sentAt)}, <Answer update={update} />. Compared with what the sidecar had before.
        </p>
        {update.error && <Code text={update.error} />}
        {error && <p className="alert">▲ {error}</p>}
        {changed.map((r) => (
          <div key={r.name}>
            <h3>
              <span className="mono">{r.name}</span> <span className="unit">{r.before === '' ? 'added' : r.after === '' ? 'removed' : 'changed'}</span>
            </h3>
            {r.before && r.after ? <Diff before={r.before} after={r.after} /> : <Code text={r.before || r.after} />}
          </div>
        ))}
        {unchanged.map((r) => (
          <details key={r.name} className="resource">
            <summary>
              <span className="mono">{r.name}</span> <span className="unit">unchanged</span>
            </summary>
            <Code text={r.after} />
          </details>
        ))}
      </div>
    </section>
  )
}

function Code({ text }: { text: string }) {
  return (
    <pre className="code">
      <div>{text}</div>
    </pre>
  )
}

function Diff({ before, after }: { before: string; after: string }) {
  return (
    <pre className="code">
      {diffLines(before, after).map((line, n) => (
        <div key={n} className={line.kind}>
          {{ same: '  ', added: '+ ', removed: '- ', gap: '' }[line.kind]}
          {line.text}
        </div>
      ))}
    </pre>
  )
}
