import { visibleText } from '../../lib/visibleText'
import { Field } from '../apps/LaunchFields'
import type { WorkflowInput } from './api'

/** Each input's default to start with. */
export function startingInputs(inputs: WorkflowInput[]): Record<string, string> {
  return Object.fromEntries(inputs.map((i) => [i.name, i.default ?? '']))
}

/** True when a required input is left empty. */
export function missingAny(inputs: WorkflowInput[], values: Record<string, string>): boolean {
  return inputs.some((i) => i.required && (values[i.name] ?? '').trim() === '')
}

/**
 * A field per input the publisher declared, its default filled in. The
 * labels and hints are the publisher's words, so hidden characters show.
 * checked marks empty required fields once the person tried to go on.
 */
export function InputFields(props: { inputs: WorkflowInput[]; values: Record<string, string>; onChange: (values: Record<string, string>) => void; checked: boolean }) {
  const { inputs, values, onChange, checked } = props
  return (
    <>
      {inputs.map((i, n) => (
        <Field
          key={`${n}-${i.name}`}
          label={visibleText(i.label || i.name)}
          value={values[i.name] ?? ''}
          onChange={(v) => onChange({ ...values, [i.name]: v })}
          hint={visibleText(i.description ?? '')}
          error={checked && i.required && (values[i.name] ?? '').trim() === '' ? 'Fill this in.' : undefined}
        />
      ))}
    </>
  )
}
