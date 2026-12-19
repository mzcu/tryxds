import { useEffect, useState } from 'react'
import { getUpdate, type Resource, type Update } from './api'
import { diffLines } from './diff'
import { time } from './format'
import { Answer } from './XdsPage'

export function UpdateDetail({ update }: { update: Update }) {
  const [resources, setResources] = useState<Resource[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    getUpdate(update.id).then(setResources, (e: Error) => setError(e.message))
  }, [update.id])

  const changed = resources?.filter((r) => r.before !== r.after) ?? []
  const unchanged = resources?.filter((r) => r.before === r.after) ?? []
  return (
    <section>
      <h2>
        {update.type} v{update.version} to {update.sidecar}
      </h2>
      <p className="hint">
        Sent {time(update.sentAt)}, <Answer update={update} />. Compared with what the sidecar had before.
      </p>
      {update.error && <pre className="code">{update.error}</pre>}
      {error && <p className="alert">▲ {error}</p>}
      {changed.map((r) => (
        <div key={r.name}>
          <h3>
            {r.name} <span className="unit">{r.before === '' ? 'added' : r.after === '' ? 'removed' : 'changed'}</span>
          </h3>
          {r.before && r.after ? <Diff before={r.before} after={r.after} /> : <pre className="code">{r.before || r.after}</pre>}
        </div>
      ))}
      {unchanged.map((r) => (
        <details key={r.name}>
          <summary>
            {r.name} <span className="unit">unchanged</span>
          </summary>
          <pre className="code">{r.after}</pre>
        </details>
      ))}
    </section>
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
