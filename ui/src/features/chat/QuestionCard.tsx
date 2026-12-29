import type { DynamicToolUIPart } from 'ai'
import { type FormEvent, useId, useState } from 'react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Select } from '../../components/Select'

/** The agent's tool to ask the person with buttons, menus or a form (pod/files/agents/chat-ask.mjs). Slack draws the same question in internal/gateway/slackbot/question.go. */
export const ASK_TOOL = 'ask_person'

interface Option {
  label?: string
  detail?: string
  start?: string
  end?: string
}
interface Field {
  name: string
  label: string
  kind: 'choice' | 'choices' | 'text' | 'date'
  options?: Option[]
  optional?: boolean
  long?: boolean
}
interface Person {
  name: string
  zone: string
}
interface Question {
  question: string
  fields: Field[]
  people?: Person[]
}

/** The question a call asks; undefined when the call holds none, or the tool refused it. */
function questionOf(part: DynamicToolUIPart): Question | undefined {
  const q = part.input as Question | undefined
  return part.state === 'output-available' && q?.question && Array.isArray(q.fields) && q.fields.length > 0 ? q : undefined
}

const clock = (at: Date, zone: string | undefined, over: Intl.DateTimeFormatOptions) => {
  const parts = new Intl.DateTimeFormat('en-GB', { timeZone: zone, ...over }).formatToParts(at)
  return (type: Intl.DateTimeFormatPartTypes) => parts.find((p) => p.type === type)?.value ?? ''
}

/** A time as the agent is told it, the same as from Slack: in UTC, which it can take only one way. */
function utc(o: Option): string {
  const say = (s: string) => {
    const at = clock(new Date(s), 'UTC', { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    return { day: `${at('weekday')} ${at('day')} ${at('month')}`, year: at('year'), time: `${at('hour')}:${at('minute')}` }
  }
  const start = say(o.start!)
  const from = `${start.day} ${start.year}, ${start.time}`
  if (!o.end) return `${from} UTC`
  const end = say(o.end)
  return `${from} to ${end.day === start.day ? '' : `${end.day} `}${end.time} UTC`
}

const answerOf = (o: Option) => (o.start ? utc(o) : (o.label ?? '').trim())

/** A time as the person reads it, in their own zone and their browser's way of writing it. */
function here(o: Option): string {
  const start = new Date(o.start!)
  const day = start.toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' })
  const time = (at: Date) => at.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
  return `${day}, ${time(start)}${o.end ? ` to ${time(new Date(o.end))}` : ''} ${zoneName(start)}`
}

const shownOf = (o: Option) => (o.start ? here(o) : answerOf(o))

/** What a time zone is called at a time, such as EST, or its distance from GMT. English names a zone only where it is used, so each is asked. */
function zoneName(at: Date, zone?: string): string {
  const names = ['en-US', 'en-GB', 'en-IN', 'en-AU', 'en-ZA', 'en-NZ'].map((l) => new Intl.DateTimeFormat(l, { timeZone: zone, timeZoneName: 'short' }).formatToParts(at).find((p) => p.type === 'timeZoneName')?.value ?? '')
  return names.find((n) => !/^GMT[+-]/.test(n)) ?? names[0]
}

/** What a time is for the others it is for: those whose clocks agree together, those for whom it is outside work hours (8:00 to 18:00 on a weekday) first. */
export function zonesOf(people: Person[], o: Option): { time: string; names: string; off: boolean }[] {
  if (!o.start) return []
  const start = new Date(o.start)
  const length = o.end ? (Date.parse(o.end) - start.getTime()) / 60_000 : 0
  const zones = new Map<string, { time: string; names: string[]; off: boolean }>()
  for (const p of people) {
    try {
      const at = clock(start, p.zone, { weekday: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
      const [day, hour, minute] = [at('weekday'), Number(at('hour')), at('minute')]
      const clockTime = `${day} ${hour % 12 || 12}:${minute} ${hour < 12 ? 'AM' : 'PM'}`
      const from = hour * 60 + Number(minute)
      const zone = zones.get(clockTime) ?? { time: `${clockTime} ${zoneName(start, p.zone)}`, names: [], off: day === 'Sat' || day === 'Sun' || from < 8 * 60 || from + length > 18 * 60 }
      zone.names.push(p.name)
      zones.set(clockTime, zone)
    } catch {
      // Not a time zone this browser knows.
    }
  }
  return [...zones.values()].sort((a, b) => Number(b.off) - Number(a.off) || b.names.length - a.names.length).map((z) => ({ ...z, names: z.names.join(', ') }))
}

/** What helps to choose an option, under it. */
function Detail({ option, people }: { option: Option; people: Person[] }) {
  const zones = zonesOf(people, option)
  if (!option.detail && zones.length === 0) return null
  return (
    <span className="ask-detail">
      {option.detail && <span>{option.detail}</span>}
      {zones.map((z) => (
        <span key={z.time}>
          {z.time} ({z.names}){z.off && ', outside work hours'}
        </span>
      ))}
    </span>
  )
}

/** The most choices drawn one by one; more are a menu. */
const LISTED = 10

function FieldInput({ field, people, value, onChange }: { field: Field; people: Person[]; value: string[]; onChange: (v: string[]) => void }) {
  const id = useId()
  const options = field.options ?? []
  const label = field.optional ? `${field.label} (optional)` : field.label
  if (field.kind === 'choice' && options.length > LISTED) {
    return (
      <div className="ask-field">
        <span id={id}>{label}</span>
        <Select value={value[0] ?? ''} onValueChange={(v) => onChange(v ? [v] : [])} aria-labelledby={id}>
          <option value="">Choose one</option>
          {options.map((o) => (
            <option key={answerOf(o)} value={answerOf(o)}>
              {shownOf(o)}
            </option>
          ))}
        </Select>
      </div>
    )
  }
  if (field.kind === 'choice' || field.kind === 'choices') {
    const many = field.kind === 'choices'
    const pick = (a: string, on: boolean) => onChange(many ? options.map(answerOf).filter((x) => (x === a ? on : value.includes(x))) : [a])
    return (
      <fieldset className="ask-field">
        <legend>{label}</legend>
        {options.map((o) => {
          const a = answerOf(o)
          return (
            <label key={a} className="ask-option">
              <input type={many ? 'checkbox' : 'radio'} name={id} checked={value.includes(a)} onChange={(e) => pick(a, e.target.checked)} />
              <span>
                {shownOf(o)}
                <Detail option={o} people={people} />
              </span>
            </label>
          )
        })}
      </fieldset>
    )
  }
  const input = { id, className: 'input', value: value[0] ?? '', maxLength: 3000, onChange: (e: { target: { value: string } }) => onChange([e.target.value]) }
  return (
    <div className="ask-field">
      <label htmlFor={id}>{label}</label>
      {field.kind === 'date' ? <input type="date" {...input} /> : field.long ? <textarea rows={3} {...input} /> : <input type="text" {...input} />}
    </div>
  )
}

function Form({ question, onAnswer }: { question: Question; onAnswer: (text: string) => void }) {
  const [values, setValues] = useState<Record<string, string[]>>({})
  const filled = (f: Field) => (values[f.name] ?? []).map((v) => v.trim()).filter(Boolean)
  const answer = question.fields.flatMap((f) => (filled(f).length > 0 ? [`${f.label}: ${filled(f).join(', ')}`] : [])).join('\n')
  const ready = answer !== '' && question.fields.every((f) => f.optional || filled(f).length > 0)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (ready) onAnswer(answer)
  }
  return (
    <form className="ask-form" onSubmit={submit}>
      {question.fields.map((f) => (
        <FieldInput key={f.name} field={f} people={question.people ?? []} value={values[f.name] ?? []} onChange={(v) => setValues((old) => ({ ...old, [f.name]: v }))} />
      ))}
      <Button type="submit" variant="primary" disabled={!ready}>
        Send
      </Button>
    </form>
  )
}

/**
 * A question the agent asks, to answer here: one choice with one press,
 * anything else as a form. The answer is the person's next message. Once
 * the conversation went on (not open), only the question is left.
 */
export function QuestionCard({ part, open, onAnswer }: { part: DynamicToolUIPart; open: boolean; onAnswer?: (text: string) => void }) {
  const [sent, setSent] = useState(false)
  const question = questionOf(part)
  if (!question) return null
  const live = open && !sent && onAnswer
  const answer = (text: string) => {
    setSent(true)
    onAnswer?.(text)
  }
  const [field] = question.fields
  const options = field.options ?? []
  const quick = question.fields.length === 1 && field.kind === 'choice' && !field.optional && options.length <= LISTED
  const people = question.people ?? []
  const rows = options.some((o) => o.detail || o.start)
  return (
    <Card className="pad ask">
      <p className="ask-question">{question.question}</p>
      {live && quick && (
        <div className={rows ? 'ask-rows' : 'ask-buttons'}>
          {options.map((o) => (
            <Button key={answerOf(o)} className={rows ? 'ask-row' : undefined} onClick={() => answer(answerOf(o))}>
              {rows ? (
                <span>
                  {shownOf(o)}
                  <Detail option={o} people={people} />
                </span>
              ) : (
                shownOf(o)
              )}
            </Button>
          ))}
        </div>
      )}
      {live && !quick && <Form question={question} onAnswer={answer} />}
    </Card>
  )
}
