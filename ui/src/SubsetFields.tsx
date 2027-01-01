import type { Instance, Mesh, SubsetRule, Subsets } from './api'
import { Checkbox, NumberField } from './Form'

/** Edits the rules that choose instances by their properties. */
export function SubsetFields(props: { mesh: Mesh; value: Subsets; onChange: (s: Subsets) => void }) {
  const { mesh, value } = props
  const services = mesh.services.slice(1) // nothing calls the first
  const setRules = (rules: SubsetRule[]) => props.onChange({ ...value, rules })
  return (
    <>
      {value.rules.map((rule, n) => (
        <Rule
          key={n}
          number={n + 1}
          rule={rule}
          services={services}
          instances={mesh.instances}
          onChange={(r) => setRules(value.rules.with(n, r))}
          onRemove={() => setRules(value.rules.toSpliced(n, 1))}
        />
      ))}
      <div className="rule-actions">
        <button
          type="button"
          onClick={() => setRules([...value.rules, { service: services[0], properties: '', headers: '', percent: 100 }])}
        >
          Add rule
        </button>
        {value.rules.length === 0 && (
          <button
            type="button"
            title="Adds rules that keep calls in the caller's datacenter, except for 5%"
            onClick={() =>
              props.onChange({
                fallback: true,
                rules: services.flatMap((service) => [
                  { service, properties: 'location=remote', headers: '', percent: 5 },
                  { service, properties: 'location=local', headers: '', percent: 100 },
                ]),
              })
            }
          >
            Prefer own datacenter
          </button>
        )}
      </div>
      {value.rules.length > 0 && (
        <>
          <p className="hint">The first rule that fits a call counts. Calls that fit none can go to any instance.</p>
          <Checkbox
            label="Use any instance if none fits"
            checked={value.fallback}
            onChange={(fallback) => props.onChange({ ...value, fallback })}
          />
        </>
      )}
      <p className="hint">
        Every instance has <span className="mono">location</span> (local or remote, as the caller sees it),{' '}
        <span className="mono">dc</span>, <span className="mono">version</span> and{' '}
        <span className="mono">instance</span>. Select an instance to add others.
      </p>
    </>
  )
}

function Rule(props: {
  number: number
  rule: SubsetRule
  services: string[]
  instances: Instance[]
  onChange: (r: SubsetRule) => void
  onRemove: () => void
}) {
  const { rule } = props
  const edit = (change: Partial<SubsetRule>) => props.onChange({ ...rule, ...change })
  return (
    <fieldset className="rule">
      <div className="field choice">
        <label htmlFor={`rule-${props.number}`}>Calls to</label>
        <span className="rule-head">
          <select id={`rule-${props.number}`} value={rule.service} onChange={(e) => edit({ service: e.target.value })}>
            {props.services.map((s) => (
              <option key={s}>{s}</option>
            ))}
          </select>
          <button type="button" className="quiet" aria-label={`Remove rule ${props.number}`} onClick={props.onRemove}>
            ✕
          </button>
        </span>
      </div>
      <ListField
        label="Go to instances with"
        placeholder="location=local,disk=ssd"
        required
        value={rule.properties}
        onChange={(properties) => edit({ properties })}
      />
      <ListField
        label="If the request has headers"
        placeholder="any, or x-tier=gold"
        value={rule.headers}
        onChange={(headers) => edit({ headers })}
      />
      <NumberField
        label="Share of these calls"
        unit="%"
        min={1}
        max={100}
        value={rule.percent}
        onChange={(percent) => edit({ percent })}
      />
      {rule.properties && <p className="hint">{fits(rule, props.instances)}</p>}
    </fieldset>
  )
}

function ListField(props: {
  label: string
  placeholder: string
  required?: boolean
  value: string
  onChange: (v: string) => void
}) {
  return (
    <label className="field wide">
      <span>{props.label}</span>
      <input
        type="text"
        className="mono"
        spellCheck={false}
        placeholder={props.placeholder}
        required={props.required}
        value={props.value}
        onChange={(e) => props.onChange(e.target.value.replaceAll(' ', ''))}
      />
    </label>
  )
}

/** Names the instances, so that a typo shows before the rule is applied. */
function fits(rule: SubsetRule, instances: Instance[]) {
  const wanted = rule.properties.split(',').map((p) => p.split('='))
  const location = wanted.find(([name]) => name === 'location')?.[1]
  const found = instances.filter(
    (i) =>
      i.service === rule.service && wanted.every(([name, value]) => name === 'location' || i.allProperties[name] === value),
  )
  if (found.length === 0) return '▲ No instance fits now.'
  const names = found.map((i) => i.id).join(', ')
  return location ? `${names}: those ${location} to the caller` : names
}
