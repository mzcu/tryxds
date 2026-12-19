import { useCallback, useEffect, useState } from 'react'
import { configDumpUrl, getConfigDump, type ConfigDump, type Instance } from './api'
import { time } from './format'
import { JsonTree } from './JsonTree'

export function ConfigPage({ instances, selectedId }: { instances: Instance[]; selectedId: string }) {
  const id = selectedId || instances[0]?.id
  if (!id) return <p className="hint empty">No instances are running.</p>
  return (
    <main className="side-nav">
      <aside>
        <div className="panel-head">
          <h2>Sidecars</h2>
        </div>
        <nav className="instance-list" aria-label="Sidecars">
          {instances.map((i) => (
            <a key={i.id} href={`#/config/${i.id}`} aria-current={i.id === id ? 'page' : undefined}>
              {i.id}
            </a>
          ))}
        </nav>
      </aside>
      <div className="stage">
        <Dump key={id} id={id} />
      </div>
    </main>
  )
}

function Dump({ id }: { id: string }) {
  const [dump, setDump] = useState<{ at: string; content: ConfigDump } | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(() => {
    getConfigDump(id).then(
      (content) => {
        setDump({ at: new Date().toISOString(), content })
        setError('')
      },
      (e: Error) => setError(e.message),
    )
  }, [id])
  useEffect(load, [load])

  return (
    <section className="panel">
      <div className="panel-head">
        <h2>Configuration in use</h2>
        <span className="mono">{id}</span>
        {dump && <span className="hint">read from Envoy at {time(dump.at)}</span>}
        <a className="end" href={configDumpUrl(id)} target="_blank" rel="noreferrer">
          Raw JSON
        </a>
        <button type="button" onClick={load}>
          Read again
        </button>
      </div>
      <div className="panel-body">
        {error && <p className="alert">▲ {error}</p>}
        {dump?.content.configs.map(({ '@type': type, ...rest }) => {
          const title = type.split('.').at(-1)!.replace('ConfigDump', '')
          return (
            // The bootstrap is static, and mostly a list of Envoy's built-in extensions.
            <JsonTree key={type} name={title} value={rest} open={title === 'Bootstrap' ? 0 : 3} />
          )
        })}
      </div>
    </section>
  )
}
