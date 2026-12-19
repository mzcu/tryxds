import { useState } from 'react'
import type { Mesh } from './api'
import { InstancePanel } from './InstancePanel'
import { MeshPanel } from './MeshPanel'
import { RequestPanel } from './RequestPanel'
import { TelemetryTable } from './TelemetryTable'
import { Topology } from './Topology'

export function MeshPage({ mesh, onUpdate }: { mesh: Mesh; onUpdate: (m: Mesh) => void }) {
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const selected = mesh.instances.find((i) => i.id === selectedId)
  const toggle = (id: string) => setSelectedId((current) => (current === id ? null : id))
  return (
    <main>
      <div className="stage">
        <Topology mesh={mesh} selectedId={selectedId} onSelect={toggle} onUpdate={onUpdate} />
        <RequestPanel mesh={mesh} />
        <TelemetryTable instances={mesh.instances} selectedId={selectedId} onSelect={toggle} />
      </div>
      <aside>
        <MeshPanel mesh={mesh} onUpdate={onUpdate} />
        {selected ? (
          <InstancePanel key={selected.id} instance={selected} edges={mesh.edges} onUpdate={onUpdate} />
        ) : (
          <p className="hint">Select an instance to see its calls or give it its own faults.</p>
        )}
      </aside>
    </main>
  )
}
