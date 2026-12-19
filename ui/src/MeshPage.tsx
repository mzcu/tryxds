import { useState } from 'react'
import type { Mesh } from './api'
import { InstancePanel } from './InstancePanel'
import { MeshPanel } from './MeshPanel'
import { RequestPanel } from './RequestPanel'
import { Summary, type Sample } from './Summary'
import { TelemetryTable } from './TelemetryTable'
import { Topology } from './Topology'

export function MeshPage({ mesh, history, onUpdate }: { mesh: Mesh; history: Sample[]; onUpdate: (m: Mesh) => void }) {
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const selected = mesh.instances.find((i) => i.id === selectedId)
  const toggle = (id: string) => setSelectedId((current) => (current === id ? null : id))
  return (
    <main>
      <div className="stage">
        <Summary history={history} />
        <Topology mesh={mesh} selectedId={selectedId} onSelect={toggle} onUpdate={onUpdate} />
        <TelemetryTable instances={mesh.instances} selectedId={selectedId} onSelect={toggle} />
        <RequestPanel mesh={mesh} />
      </div>
      <aside>
        {selected && (
          <InstancePanel
            key={selected.id}
            instance={selected}
            edges={mesh.edges}
            onUpdate={onUpdate}
            onClose={() => setSelectedId(null)}
          />
        )}
        <MeshPanel mesh={mesh} onUpdate={onUpdate} />
      </aside>
    </main>
  )
}
