import {
  putSettings,
  resetSettings,
  type Algorithm,
  type Canary,
  type Faults,
  type Limits,
  type LoadBalancing,
  type Mesh,
  type Settings,
  type Subsets,
  type Work,
} from './api'
import { SubsetFields } from './SubsetFields'
import { Checkbox, FaultFields, Form, NumberField, Section, useDraft } from './Form'

const ALGORITHMS: Record<Algorithm, string> = {
  round_robin: 'Round robin',
  random: 'Random',
  ring_hash: 'By user (ring hash)',
  least_request: 'Least request, best of 2',
  least_request_full_scan: 'Least request, full scan',
}

const canWarmUp = (a: Algorithm) => a !== 'random' && a !== 'ring_hash'

export function MeshPanel({ mesh, onUpdate }: { mesh: Mesh; onUpdate: (m: Mesh) => void }) {
  const draft = useDraft(mesh.settings, putSettings, onUpdate)
  const { value } = draft
  const edit = (change: Partial<Settings>) => draft.edit({ ...value, ...change })
  /** Edits one field of a group of settings. */
  const editIn =
    <G extends 'loadBalancing' | 'retries' | 'ejection' | 'limits' | 'canary' | 'work'>(group: G, field: keyof Settings[G]) =>
    (v: number | string | boolean) =>
      edit({ [group]: { ...value[group], [field]: v } })

  const { loadBalancing: lb, retries, ejection, limits, canary, work } = value
  const hasV2 = mesh.instances.some((i) => i.service === canary.service && i.version === 'v2' && i.status === 'ready')
  return (
    <section className="panel mesh-panel">
      <div className="panel-head">
        <h2>Whole mesh</h2>
      </div>
      <Form
        draft={draft}
        applyLabel="Apply to mesh"
        actions={
          <button
            type="button"
            className="quiet end"
            title="Default settings, and no faults at single instances"
            onClick={() => draft.run(resetSettings)}
          >
            Reset all
          </button>
        }
      >
        <NumberField
          label="Generated traffic"
          unit="req/s"
          max={200}
          value={value.trafficRps}
          onChange={(trafficRps) => edit({ trafficRps })}
        />
        <NumberField
          label="Request deadline"
          note="0 = none"
          unit="ms"
          max={60000}
          value={value.deadlineMs}
          onChange={(deadlineMs) => edit({ deadlineMs })}
        />
        {value.deadlineMs > 0 && (
          <Checkbox
            label="Pass on the time left"
            checked={value.passDeadline}
            onChange={(passDeadline) => edit({ passDeadline })}
          />
        )}

        <Section title="Load balancing" summary={lbSummary(lb)} open>
          <label className="field choice">
            <span>Choose by</span>
            <select value={lb.algorithm} onChange={(e) => editIn('loadBalancing', 'algorithm')(e.target.value)}>
              {Object.entries(ALGORITHMS).map(([id, name]) => (
                <option key={id} value={id}>
                  {name}
                </option>
              ))}
            </select>
          </label>
          <NumberField
            label="Stay in datacenter"
            note="0 = any"
            unit="%"
            max={100}
            value={lb.localPercent}
            onChange={editIn('loadBalancing', 'localPercent')}
          />
          <p className="hint">
            {lb.localPercent === 0 && 'All instances are treated alike.'}
            {lb.localPercent === 100 && 'Others get calls only if no local instance is healthy.'}
            {lb.localPercent > 0 &&
              lb.localPercent < 100 &&
              'The datacenter is chosen first, then an instance in it. Slow instances are avoided only within a datacenter.'}
          </p>
          {canWarmUp(lb.algorithm) && (
            <>
              <NumberField
                label="Warm up instances"
                note="0 = off"
                unit="s"
                max={600}
                value={lb.warmUpSeconds}
                onChange={editIn('loadBalancing', 'warmUpSeconds')}
              />
              <p className="hint">New instances start with few requests.</p>
            </>
          )}
        </Section>

        <Section title="Subsets" summary={subsetSummary(value.subsets)}>
          <SubsetFields mesh={mesh} value={value.subsets} onChange={(subsets) => edit({ subsets })} />
        </Section>

        <Section
          title="Retries"
          summary={retries.service ? `${retries.max} to ${retries.service} after ${retries.perTryTimeoutMs} ms` : 'off'}
        >
          <label className="field choice">
            <span>Retry failed calls to</span>
            <select value={retries.service} onChange={(e) => editIn('retries', 'service')(e.target.value)}>
              <option value="">No service</option>
              {mesh.services.map((s) => (
                <option key={s}>{s}</option>
              ))}
            </select>
          </label>
          {retries.service && (
            <>
              <NumberField
                label="Timeout per attempt"
                unit="ms"
                max={60000}
                value={retries.perTryTimeoutMs}
                onChange={editIn('retries', 'perTryTimeoutMs')}
              />
              <NumberField
                label="Retries per call"
                min={1}
                max={5}
                value={retries.max}
                onChange={editIn('retries', 'max')}
              />
              <p className="hint">
                A retry prefers a different instance. Attempts that were given up still count as errors on the line to
                the slow or failing instance.
              </p>
              {lb.algorithm === 'least_request_full_scan' && (
                <p className="hint">
                  ▲ Full scan can send a retry back to the slow instance, which looks idle once the first attempt is
                  given up. Use best of 2, or allow 3 retries.
                </p>
              )}
            </>
          )}
        </Section>

        <Section
          title="Ejection"
          summary={ejection.failures ? `after ${ejection.failures} failures, ${ejection.seconds} s` : 'off'}
        >
          <NumberField
            label="Failures in a row"
            note="0 = off"
            max={1000}
            value={ejection.failures}
            onChange={editIn('ejection', 'failures')}
          />
          <NumberField
            label="Time without calls"
            unit="s"
            min={1}
            max={300}
            value={ejection.seconds}
            onChange={editIn('ejection', 'seconds')}
          />
          <p className="hint">
            Each caller stops calling an instance that keeps failing or timing out, for longer each time, but never more
            than half of a service's version.
          </p>
          <p className="hint">
            ▲ An instance that only passes on failures of a service it calls looks just as bad, and can be ejected too.
          </p>
        </Section>

        <Section title="Limits" summary={limitsSummary(limits)}>
          <NumberField
            label="Requests at a time"
            min={1}
            max={10000}
            value={limits.requests}
            onChange={editIn('limits', 'requests')}
          />
          <NumberField
            label="Retry budget"
            note="0 = fixed limit"
            unit="%"
            max={100}
            value={limits.retryBudgetPercent}
            onChange={editIn('limits', 'retryBudgetPercent')}
          />
          {limits.retryBudgetPercent === 0 ? (
            <NumberField
              label="Retries at a time"
              max={10000}
              value={limits.retries}
              onChange={editIn('limits', 'retries')}
            />
          ) : (
            <p className="hint">Retries may be this share of the requests in progress, and always at least one.</p>
          )}
          <p className="hint">From one instance to one version of a service. Calls over a limit fail at once.</p>
        </Section>

        <Section title="Canary" summary={canarySummary(canary)}>
          <label className="field choice">
            <span>Send calls to v2 of</span>
            <select value={canary.service} onChange={(e) => editIn('canary', 'service')(e.target.value)}>
              <option value="">No service</option>
              {mesh.services
                .filter((s) => mesh.versions[s].length > 1)
                .map((s) => (
                  <option key={s}>{s}</option>
                ))}
            </select>
          </label>
          {canary.service ? (
            <>
              {!hasV2 && (
                <p className="alert">
                  ▲ {canary.service} has no v2 instance, so {canary.mirror ? 'copies' : 'calls'} sent there fail. Add one in
                  the topology.
                </p>
              )}
              <NumberField
                label={canary.mirror ? 'Calls copied' : 'Share of calls'}
                unit="%"
                max={100}
                value={canary.percent}
                onChange={editIn('canary', 'percent')}
              />
              <Checkbox
                label="Only send copies, ignore answers"
                checked={canary.mirror}
                onChange={editIn('canary', 'mirror')}
              />
              {canary.mirror && (
                <p className="hint">v1 answers all calls except those of the users below. Copies still cause real calls further down.</p>
              )}
              <label className="field wide">
                <span>Users who always get v2</span>
                <input
                  type="text"
                  placeholder="user-1,user-2"
                  value={canary.users}
                  onChange={(e) => editIn('canary', 'users')(e.target.value.replaceAll(' ', ''))}
                />
              </label>
              <p className="hint">Generated users: user-0 to user-99.</p>
              {!canary.mirror && retries.service === canary.service && (
                <>
                  <Checkbox
                    label="Retry on the other version"
                    checked={canary.switchOnRetry}
                    onChange={editIn('canary', 'switchOnRetry')}
                  />
                  <p className="hint">
                    v1 makes up for a broken v2, but failed v1 calls also go to v2, on top of its share. Not for the users
                    above.
                  </p>
                </>
              )}
            </>
          ) : (
            <p className="hint">v2 instances get no calls until you choose their service here.</p>
          )}
        </Section>

        <Section title="Capacity" summary={workSummary(work)}>
          <label className="field choice">
            <span>Limit the work of</span>
            <select value={work.service} onChange={(e) => editIn('work', 'service')(e.target.value)}>
              <option value="">No service</option>
              {mesh.services.map((s) => (
                <option key={s}>{s}</option>
              ))}
            </select>
          </label>
          {work.service && (
            <>
              <NumberField
                label="Work, median"
                unit="ms"
                min={1}
                max={10000}
                value={work.medianMs}
                onChange={editIn('work', 'medianMs')}
              />
              <NumberField
                label="Work, p99"
                unit="ms"
                min={1}
                max={10000}
                value={work.p99Ms}
                onChange={editIn('work', 'p99Ms')}
              />
              <NumberField
                label="Workers per instance"
                min={1}
                max={1000}
                value={work.workers}
                onChange={editIn('work', 'workers')}
              />
              <NumberField
                label="Requests waiting"
                max={10000}
                value={work.queue}
                onChange={editIn('work', 'queue')}
              />
              <p className="hint">
                When more are waiting, an instance answers 503.
              </p>
              <Checkbox
                label="Stop when the caller gives up"
                checked={work.stopsWhenCancelled}
                onChange={editIn('work', 'stopsWhenCancelled')}
              />
            </>
          )}
        </Section>

        <Section title="Faults at every instance" summary={faultSummary(value.faults)}>
          <FaultFields value={value.faults} onChange={(faults) => edit({ faults })} />
        </Section>
      </Form>
    </section>
  )
}

function subsetSummary({ rules }: Subsets) {
  return rules.length === 0 ? 'off' : rules.length === 1 ? '1 rule' : `${rules.length} rules`
}

function lbSummary(lb: LoadBalancing) {
  const parts = [ALGORITHMS[lb.algorithm].toLowerCase()]
  if (lb.localPercent > 0) parts.push(`${lb.localPercent}% local`)
  if (lb.warmUpSeconds > 0 && canWarmUp(lb.algorithm)) parts.push(`${lb.warmUpSeconds} s warm-up`)
  return parts.join(', ')
}

function canarySummary(c: Canary) {
  if (!c.service) return 'off'
  const users = c.users ? `, ${c.users.split(',').length} users` : ''
  return `${c.mirror ? 'copy ' : ''}${c.percent}% to ${c.service} v2${users}`
}

function limitsSummary(l: Limits) {
  const retries = l.retryBudgetPercent ? `${l.retryBudgetPercent}% retries` : `${l.retries} retries`
  return `${l.requests} requests, ${retries}`
}

function workSummary(w: Work) {
  return w.service ? `${w.service}, ${w.workers} workers` : 'no limit'
}

function faultSummary(f: Faults) {
  const parts = []
  if (f.delayMs > 0 && f.delayPercent > 0) parts.push(`${f.delayMs} ms for ${f.delayPercent}%`)
  if (f.abortPercent > 0) parts.push(`${f.abortPercent}% fail`)
  return parts.join(', ') || 'none'
}
