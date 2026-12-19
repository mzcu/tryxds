import { useCallback, useEffect, useState } from 'react'
import { configDumpUrl, getConfigDump, type ConfigDump, type Instance } from './api'
import { time } from './format'
import { JsonTree } from './JsonTree'

export function ConfigPage({ instances, selectedId }: { instances: Instance[]; selectedId: string }) {
  const id = selectedId || instances[0]?.id
  if (!id) return <p className="hint">No instances are running.</p>
  return (
    <section>
      <div className="filters">
        <h2>Configuration in use</h2>
        <label>
          Sidecar{' '}
          <select
            value={id}
            onChange={(e) => {
              location.hash = `#/config/${e.target.value}`
            }}
          >
            {instances.map((i) => (
              <option key={i.id}>{i.id}</option>
            ))}
          </select>
        </label>
        <a href={configDumpUrl(id)} target="_blank" rel="noreferrer">
          Raw JSON
        </a>
      </div>
      <Dump key={id} id={id} />
    </section>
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
    <>
      <p className="hint">
        Read from Envoy{dump && ` at ${time(dump.at)}`}.{' '}
        <button type="button" onClick={load}>
          Read again
        </button>
      </p>
      {error && <p className="alert">▲ {error}</p>}
      {dump?.content.configs.map(({ '@type': type, ...rest }) => {
        const title = type.split('.').at(-1)!.replace('ConfigDump', '')
        return (
          // The bootstrap is static, and mostly a list of Envoy's built-in extensions.
          <JsonTree key={type} name={title} value={rest} open={title === 'Bootstrap' ? 0 : 3} />
        )
      })}
    </>
  )
}
