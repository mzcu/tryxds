import { useState } from 'react'
import { getXds, type Instance, type Update, type Xds } from './api'
import { time } from './format'
import { usePoll } from './hooks'
import { UpdateDetail } from './UpdateDetail'

const CONTENTS: Record<string, string> = {
  CDS: 'clusters',
  EDS: 'endpoints',
  LDS: 'listeners',
  RDS: 'routes',
}

export function XdsPage({ instances, selectedId }: { instances: Instance[]; selectedId: string }) {
  const { data: xds } = usePoll(getXds)
  const [type, setType] = useState('')
  const [openId, setOpenId] = useState<number | null>(null)
  if (!xds) return null

  const updates = xds.updates.filter((u) => (!selectedId || u.sidecar === selectedId) && (!type || u.type === type))
  const open = xds.updates.find((u) => u.id === openId)
  return (
    <main className="wide-aside">
      <div className="stage">
        <SidecarTable xds={xds} instances={instances} selectedId={selectedId} onOpen={setOpenId} />
        <section>
          <div className="filters">
            <h2>Updates sent</h2>
            <label>
              Sidecar{' '}
              <select
                value={selectedId}
                onChange={(e) => {
                  location.hash = e.target.value ? `#/xds/${e.target.value}` : '#/xds'
                }}
              >
                <option value="">All</option>
                {instances.map((i) => (
                  <option key={i.id}>{i.id}</option>
                ))}
                {selectedId && !instances.some((i) => i.id === selectedId) && (
                  <option value={selectedId}>{selectedId} (removed)</option>
                )}
              </select>
            </label>
            <label>
              Type{' '}
              <select value={type} onChange={(e) => setType(e.target.value)}>
                <option value="">All</option>
                {xds.types.map((t) => (
                  <option key={t} value={t}>
                    {t} {CONTENTS[t]}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <UpdateTable updates={updates} openId={openId} onOpen={setOpenId} />
        </section>
      </div>
      <aside>
        {open ? (
          <UpdateDetail key={open.id} update={open} />
        ) : (
          <p className="hint">Select an update to see what it changed.</p>
        )}
      </aside>
    </main>
  )
}

function SidecarTable(props: { xds: Xds; instances: Instance[]; selectedId: string; onOpen: (id: number) => void }) {
  const { xds } = props
  return (
    <section className="scroll">
      <h2>Version in use by each sidecar</h2>
      <table className="left">
        <thead>
          <tr>
            <th>Sidecar</th>
            <th>Connection</th>
            {xds.types.map((t) => (
              <th key={t}>
                {t} {CONTENTS[t]}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {props.instances.map((i) => {
            const sidecar = xds.sidecars[i.id]
            return (
              <tr key={i.id} className={i.id === props.selectedId ? 'selected' : ''}>
                <td>
                  <a href={i.id === props.selectedId ? '#/xds' : `#/xds/${i.id}`}>{i.id}</a>
                </td>
                <td>{sidecar?.connected ? 'connected' : '▲ not connected'}</td>
                {xds.types.map((t) => {
                  const state = sidecar?.types[t]
                  if (!state) return <td key={t}>–</td>
                  const { latest, acceptedVersion } = state
                  return (
                    <td key={t}>
                      <button
                        type="button"
                        className="link"
                        title={`Last update sent ${time(latest.sentAt)}`}
                        onClick={() => props.onOpen(latest.id)}
                      >
                        {acceptedVersion ? `v${acceptedVersion}` : 'none'}
                      </button>
                      {latest.status === 'rejected' && <strong> ▲ v{latest.version} rejected</strong>}
                      {latest.status === 'waiting' && ` … v${latest.version} sent`}
                    </td>
                  )
                })}
              </tr>
            )
          })}
        </tbody>
      </table>
    </section>
  )
}

function UpdateTable(props: { updates: Update[]; openId: number | null; onOpen: (id: number) => void }) {
  if (props.updates.length === 0) return <p className="hint">No updates match.</p>
  return (
    <div className="scroll tall">
      <table className="left">
        <thead>
          <tr>
            <th>Sent</th>
            <th>Sidecar</th>
            <th>Type</th>
            <th>Version</th>
            <th>Answer</th>
            <th>Changed</th>
          </tr>
        </thead>
        <tbody>
          {props.updates.map((u) => (
            <tr key={u.id} className={u.id === props.openId ? 'selected' : ''}>
              <td>
                <button type="button" className="link" onClick={() => props.onOpen(u.id)}>
                  {time(u.sentAt)}
                </button>
              </td>
              <td>{u.sidecar}</td>
              <td>{u.type}</td>
              <td>v{u.version}</td>
              <td>
                <Answer update={u} />
              </td>
              <td>{u.changed.join(', ') || 'nothing, sent again'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function Answer({ update }: { update: Update }) {
  switch (update.status) {
    case 'waiting':
      return <>… waiting</>
    case 'accepted':
      return <>accepted in {update.answerMs.toFixed(1)} ms</>
    case 'rejected':
      return <strong>▲ rejected</strong>
  }
}
