import { useState } from 'react'
import { sendRequest, type Answer, type Mesh } from './api'
import { ms } from './format'

/** What an app answers: who it is, and what the next app answered. */
interface Hop {
  instance: string
  upstream?: Hop
  error?: string
}

/** Sends a single request, which can choose its instances. */
export function RequestPanel({ mesh }: { mesh: Mesh }) {
  const [edited, setEdited] = useState<string | null>(null)
  const dtab = edited ?? example(mesh)
  const [entry, setEntry] = useState('')
  const [headers, setHeaders] = useState('')
  const [answer, setAnswer] = useState<Answer | null>(null)
  const [error, setError] = useState('')
  const [sending, setSending] = useState(false)
  const entries = mesh.instances.filter((i) => i.service === mesh.services[0] && i.status === 'ready')
  const send = async () => {
    setSending(true)
    try {
      setAnswer(await sendRequest(entry, dtab, headers))
      setError('')
    } catch (e) {
      setAnswer(null)
      setError(e instanceof Error ? e.message : String(e))
    }
    setSending(false)
  }
  return (
    <section className="panel panel-body">
      <form
        className="request"
        onSubmit={(e) => {
          e.preventDefault()
          void send()
        }}
      >
        <h2>Send a request</h2>
        <label>
          <span>Enter at</span>
          <select value={entry} onChange={(e) => setEntry(e.target.value)}>
            <option value="">Any {mesh.services[0]}</option>
            {entries.map((i) => (
              <option key={i.id}>{i.id}</option>
            ))}
          </select>
        </label>
        <label>
          <span className="mono">dtab-local:</span>
          <input
            type="text"
            className="mono"
            spellCheck={false}
            placeholder="/s/orders => /i/orders-east-1; /s/inventory => /i/inventory-west-1"
            value={dtab}
            onChange={(e) => setEdited(e.target.value)}
          />
        </label>
        <label>
          <span>Headers</span>
          <input
            type="text"
            className="mono"
            spellCheck={false}
            placeholder="x-tier=gold"
            value={headers}
            onChange={(e) => setHeaders(e.target.value.replaceAll(' ', ''))}
          />
        </label>
        <button type="submit" className="primary" disabled={sending}>
          Send
        </button>
      </form>
      <div aria-live="polite">
        {error && <p className="alert">▲ {error}</p>}
        {answer && <Outcome answer={answer} />}
      </div>
      <p className="hint">
        Each rule sends calls to a service to one instance, of any version. If that instance is missing, not ready or
        ejected, the request fails. Retries stay at that instance.
      </p>
    </section>
  )
}

/** Chooses the first ready instance of each service that gets calls from another one. */
function example(mesh: Mesh) {
  return mesh.services
    .slice(1)
    .flatMap((s) => mesh.instances.find((i) => i.service === s && i.status === 'ready') ?? [])
    .map((i) => `/s/${i.service} => /i/${i.id}`)
    .join('; ')
}

function Outcome({ answer }: { answer: Answer }) {
  const hops: Hop[] = []
  for (let hop = parse(answer.body); hop; hop = hop.upstream) hops.push(hop)
  // Every app on the way reports the failure, and the last one knows the cause.
  const cause = hops.length > 0 ? hops[hops.length - 1].error : answer.body
  return (
    <>
      <p className="path">
        <strong className={answer.status === 200 ? '' : 'bad-value'}>
          {answer.status === 200 ? '' : '▲ '}
          {answer.status}
        </strong>{' '}
        in {ms(answer.ms)}
        {hops.length > 0 && ': '}
        {hops.map((h, n) => (
          <span key={h.instance}>
            {n > 0 && ' → '}
            <span className="tag">{h.instance}</span>
          </span>
        ))}
      </p>
      {answer.status !== 200 && cause && <p className="path">{cause}</p>}
    </>
  )
}

function parse(body: string): Hop | undefined {
  try {
    return JSON.parse(body) as Hop
  } catch {
    return undefined // a sidecar answered, in plain text
  }
}
