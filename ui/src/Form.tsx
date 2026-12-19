import { useState, type ReactNode } from 'react'
import type { Faults, Mesh } from './api'

/** Keeps edits separate from the polled value until they are applied or reset. */
export function useDraft<T>(saved: T, save: (v: T) => Promise<Mesh>, onUpdate: (m: Mesh) => void) {
  const [draft, setDraft] = useState<T | null>(null)
  const [error, setError] = useState('')
  const run = async (action: () => Promise<Mesh>) => {
    try {
      onUpdate(await action())
      setDraft(null)
      setError('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }
  return {
    value: draft ?? saved,
    dirty: draft !== null,
    error,
    edit: setDraft,
    apply: () => draft !== null && run(() => save(draft)),
    reset: () => {
      setDraft(null)
      setError('')
    },
    run,
  }
}

export function Form(props: {
  draft: { dirty: boolean; error: string; apply: () => void; reset: () => void }
  children: ReactNode
  actions?: ReactNode
  applyLabel?: string
}) {
  const { draft } = props
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        draft.apply()
      }}
    >
      <div className="form-fields">
        {props.children}
        {draft.error && <p className="alert">▲ {draft.error}</p>}
      </div>
      <div className="actions">
        <button type="submit" className="primary" disabled={!draft.dirty}>
          {props.applyLabel ?? 'Apply'}
        </button>
        <button type="button" disabled={!draft.dirty} onClick={draft.reset}>
          Discard
        </button>
        {props.actions}
      </div>
    </form>
  )
}

export function NumberField(props: {
  label: string
  note?: string
  unit?: string
  min?: number
  max: number
  value: number
  onChange: (v: number) => void
}) {
  return (
    <label className="field">
      <span>
        {props.label} {props.note && <span className="note">{props.note}</span>}
      </span>
      <span className="number">
        <input
          type="number"
          required
          min={props.min ?? 0}
          max={props.max}
          value={Number.isNaN(props.value) ? '' : props.value}
          onChange={(e) => props.onChange(e.target.valueAsNumber)}
        />
        {props.unit && <span className="unit">{props.unit}</span>}
      </span>
    </label>
  )
}

export function Checkbox(props: { label: string; checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <label className="check">
      <input type="checkbox" checked={props.checked} onChange={(e) => props.onChange(e.target.checked)} />
      {props.label}
    </label>
  )
}

/** A group of fields that shows its current values while closed. */
export function Section(props: { title: string; summary: string; open?: boolean; children: ReactNode }) {
  return (
    <details
      className="section"
      open={props.open}
      // The browser can't point at an invalid field in a closed section.
      onInvalidCapture={(e) => {
        e.currentTarget.open = true
      }}
    >
      <summary>
        <strong>{props.title}</strong>
        <span className="unit" title={props.summary}>
          {props.summary}
        </span>
      </summary>
      {props.children}
    </details>
  )
}

export function FaultFields({ value, onChange }: { value: Faults; onChange: (f: Faults) => void }) {
  const set = (key: keyof Faults) => (v: number) => onChange({ ...value, [key]: v })
  return (
    <>
      <NumberField label="Added latency" unit="ms" max={30000} value={value.delayMs} onChange={set('delayMs')} />
      <NumberField label="Requests delayed" unit="%" max={100} value={value.delayPercent} onChange={set('delayPercent')} />
      <NumberField label="Requests failed" unit="%" max={100} value={value.abortPercent} onChange={set('abortPercent')} />
      <NumberField label="Failure status" min={400} max={599} value={value.abortStatus} onChange={set('abortStatus')} />
    </>
  )
}
