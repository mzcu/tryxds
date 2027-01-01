import { getIncident, getMesh, type Mesh } from './api'
import { ConfigPage } from './ConfigPage'
import { useRoute, usePoll } from './hooks'
import { IncidentPage, IncidentStatus } from './IncidentPage'
import { MeshPage } from './MeshPage'
import { useHistory } from './Summary'
import { XdsPage } from './XdsPage'

const PAGES = [
  { page: '', title: 'Mesh' },
  { page: 'incident', title: 'Retry storm' },
  { page: 'xds', title: 'xDS updates' },
  { page: 'config', title: 'Config dumps' },
]

export function App() {
  const { data: mesh, setData: setMesh, offline } = usePoll(getMesh)
  const { data: incident, setData: setIncident } = usePoll(getIncident)
  const history = useHistory(mesh)
  const route = useRoute()
  return (
    <>
      <header className="topbar">
        <div className="brand">
          <Logo />
          <h1>Try xDS</h1>
        </div>
        <nav>
          {PAGES.map(({ page, title }) => (
            <a
              key={page}
              // Keeps the instance when switching between the two pages about sidecars.
              href={`#/${page}${page && route.instance ? `/${route.instance}` : ''}`}
              aria-current={page === route.page ? 'page' : undefined}
            >
              {title}
            </a>
          ))}
        </nav>
        {incident && <IncidentStatus incident={incident} />}
        {offline ? (
          <div className="status alert">▲ Control plane unreachable{mesh && ', showing last known state'}</div>
        ) : (
          mesh && <Readiness mesh={mesh} />
        )}
      </header>
      {mesh && route.page === '' && <MeshPage mesh={mesh} history={history} onUpdate={setMesh} />}
      {incident && route.page === 'incident' && <IncidentPage incident={incident} onUpdate={setIncident} />}
      {mesh && route.page === 'xds' && <XdsPage instances={mesh.instances} selectedId={route.instance} />}
      {mesh && route.page === 'config' && <ConfigPage instances={mesh.instances} selectedId={route.instance} />}
    </>
  )
}

function Readiness({ mesh }: { mesh: Mesh }) {
  const ready = mesh.instances.filter((i) => i.status === 'ready').length
  const all = mesh.instances.length
  return (
    <div className="status">
      <span className={`dot ${ready < all ? 'changing' : ''}`} />
      {ready} of {all} instances ready
    </div>
  )
}

/** One instance calling two others. The same drawing is the icon in index.html. */
function Logo() {
  return (
    <svg viewBox="0 0 18 18" fill="currentColor" stroke="currentColor" strokeWidth={1.5} aria-hidden="true">
      <path d="M4 9C9 9 9 4 14 4M4 9C9 9 9 14 14 14" fill="none" />
      <circle cx={3.5} cy={9} r={2} />
      <circle cx={14.5} cy={4} r={2} />
      <circle cx={14.5} cy={14} r={2} />
    </svg>
  )
}
