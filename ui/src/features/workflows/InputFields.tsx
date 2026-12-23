import { Switch } from '../../components/Switch'
import { visibleText } from '../../lib/visibleText'
import { Field } from '../apps/LaunchFields'
import type { WorkflowInput } from './api'

/** Each input's default to start with. */
export function startingInputs(inputs: WorkflowInput[]): Record<string, string> {
  return Object.fromEntries(inputs.map((i) => [i.name, i.default ?? '']))
}

/** An input with no default is one the person must fill in; an empty default ("") is a value, so it is optional. */
const required = (i: WorkflowInput): boolean => i.default === undefined || i.default === null

/** "report_day" as "Report day": the input's name, read as a label. */
export function labelOf(i: WorkflowInput): string {
  const words = i.name.replace(/[_-]+/g, ' ').trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}

/** True when a required input is left empty. */
export function missingAny(inputs: WorkflowInput[], values: Record<string, string>): boolean {
  return inputs.some((i) => required(i) && (values[i.name] ?? '').trim() === '')
}

/** A true/false value as the job's code reads it. */
const isTrue = (v: string) => ['1', 't', 'true'].includes(v.trim().toLowerCase())

/**
 * A field per input the publisher declared, its default filled in: a
 * switch for a true/false one. The labels and hints are the publisher's
 * words, so hidden characters show. checked marks empty required fields
 * once the person tried to go on.
 */
export function InputFields(props: { inputs: WorkflowInput[]; values: Record<string, string>; onChange: (values: Record<string, string>) => void; checked: boolean }) {
  const { inputs, values, onChange, checked } = props
  return (
    <>
      {inputs.map((i, n) =>
        i.type === 'boolean' ? (
          <div key={`${n}-${i.name}`} className="field">
            <Switch label={visibleText(labelOf(i))} checked={isTrue(values[i.name] ?? '')} onChange={(on) => onChange({ ...values, [i.name]: on ? 'true' : 'false' })} />
            {i.description && <span className="hint">{visibleText(i.description)}</span>}
          </div>
        ) : (
        <Field
          key={`${n}-${i.name}`}
          label={visibleText(labelOf(i))}
          value={values[i.name] ?? ''}
          onChange={(v) => onChange({ ...values, [i.name]: v })}
          hint={visibleText(i.description ?? '')}
          numeric={i.type === 'integer' || i.type === 'number'}
          error={checked && required(i) && (values[i.name] ?? '').trim() === '' ? 'Fill this in.' : undefined}
        />
        ),
      )}
    </>
  )
}
