import { useState } from 'react'

/** Collapsible JSON. Contents of a closed node are not rendered, as dumps are large. */
export function JsonTree({ name, value, open }: { name: string; value: unknown; open: number }) {
  const [isOpen, setIsOpen] = useState(open > 0)
  if (value === null || typeof value !== 'object') {
    return (
      <div className="json-leaf">
        <span className="json-key">{name}:</span>{' '}
        <span className={typeof value === 'string' ? 'json-string' : 'json-literal'}>{JSON.stringify(value)}</span>
      </div>
    )
  }
  const entries = Object.entries(value)
  const isList = Array.isArray(value)
  if (entries.length === 0) {
    return (
      <div className="json-leaf">
        <span className="json-key">{name}</span> <span className="unit">empty</span>
      </div>
    )
  }
  const label = isList ? `${entries.length} ${entries.length === 1 ? 'item' : 'items'}` : nameOf(value)
  return (
    <details className="json" open={isOpen} onToggle={(e) => setIsOpen(e.currentTarget.open)}>
      <summary>
        <span className="json-key">{name}</span> <span className="unit">{label}</span>
      </summary>
      {isOpen && entries.map(([key, child]) => <JsonTree key={key} name={key} value={child} open={open - 1} />)}
    </details>
  )
}

/** Envoy wraps resources, such as { version_info, route_config: { name } }, so look one level down too. */
function nameOf(value: object): string {
  for (const candidate of [value, ...Object.values(value)]) {
    if (candidate === null || typeof candidate !== 'object' || Array.isArray(candidate)) continue
    const { name, cluster_name } = candidate as { name?: unknown; cluster_name?: unknown }
    if (typeof name === 'string') return name
    if (typeof cluster_name === 'string') return cluster_name
  }
  return ''
}
