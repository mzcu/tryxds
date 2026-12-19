import { getMesh } from './api'
import { ConfigPage } from './ConfigPage'
import { useRoute, usePoll } from './hooks'
import { MeshPage } from './MeshPage'
import { XdsPage } from './XdsPage'

const PAGES = [
  { page: '', title: 'Mesh' },
  { page: 'xds', title: 'xDS updates' },
  { page: 'config', title: 'Config dumps' },
]

export function App() {
  const { data: mesh, setData: setMesh, offline } = usePoll(getMesh)
  const route = useRoute()
  return (
    <>
      <header>
        <h1>Try xDS</h1>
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
        {offline && <span className="alert">▲ Control plane unreachable, showing last known state</span>}
      </header>
      {mesh && route.page === '' && <MeshPage mesh={mesh} onUpdate={setMesh} />}
      {mesh && route.page === 'xds' && <XdsPage instances={mesh.instances} selectedId={route.instance} />}
      {mesh && route.page === 'config' && <ConfigPage instances={mesh.instances} selectedId={route.instance} />}
    </>
  )
}
