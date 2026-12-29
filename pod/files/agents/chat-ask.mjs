// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). It gives pi one tool, ask_person,
// to ask with buttons, menus and fields instead of in prose. The tool does
// nothing but check the question and end the run: the chat draws the call's
// input, in the browser (ui QuestionCard.tsx) and in Slack
// (internal/gateway/slackbot/question.go), and the answer comes as the
// person's next message.

const KINDS = ['choice', 'choices', 'text', 'date']
/** What fits in one Slack message. */
export const MAX = { fields: 8, options: 50, times: 10, people: 50, question: 1000, label: 75, detail: 200 }

const text = (description, maxLength) => ({ type: 'string', description, maxLength })

const parameters = {
  type: 'object',
  required: ['question', 'fields'],
  properties: {
    question: text('The question, in one or two sentences, with what they need to know to answer it.', MAX.question),
    fields: {
      type: 'array',
      minItems: 1,
      maxItems: MAX.fields,
      description: 'What they fill in. One field of kind choice is a button per option, answered with one press; anything else is a form with a button to send it.',
      items: {
        type: 'object',
        required: ['name', 'label', 'kind'],
        properties: {
          name: text('A short id, unique in the question.', 40),
          label: text('What the field is, in a few words.', MAX.label),
          kind: { type: 'string', enum: KINDS, description: 'choice: one of the options. choices: any of them. text: words of their own. date: a day.' },
          options: {
            type: 'array',
            maxItems: MAX.options,
            description: `For choice and choices. An option is a label, or a time (start, and end when it has one): give a time only as start and end, never in a label. At most ${MAX.times} times.`,
            items: {
              type: 'object',
              properties: {
                label: text('The words of the option.', MAX.label),
                detail: text('One short line that helps to choose, when needed.', MAX.detail),
                start: { type: 'string', description: 'RFC 3339 with an offset, such as 2026-01-05T14:00:00Z.' },
                end: { type: 'string', description: 'RFC 3339 with an offset.' },
              },
            },
          },
          optional: { type: 'boolean', description: 'They may leave it empty.' },
          long: { type: 'boolean', description: 'For text: more than one line.' },
        },
      },
    },
    people: {
      type: 'array',
      maxItems: MAX.people,
      description: 'With options that are times: everyone else the time is for, with their time zone. The chat shows each time in the zone of whoever reads it, and what it is for these people, those in one zone together.',
      items: {
        type: 'object',
        required: ['name', 'zone'],
        properties: { name: text('Their first name.', 60), zone: { type: 'string', description: 'An IANA time zone, such as America/New_York.' } },
      },
    },
  },
}

const INSTANT = /^\d{4}-\d\d-\d\dT\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d)$/
const instant = (s) => (typeof s === 'string' && INSTANT.test(s) ? Date.parse(s) : NaN)
const said = (s) => typeof s === 'string' && s.trim() !== ''

function knownZone(zone) {
  try {
    return said(zone) && Boolean(new Intl.DateTimeFormat('en', { timeZone: zone }))
  } catch {
    return false
  }
}

function optionProblems(field, at) {
  const out = []
  const options = field.options ?? []
  if (options.length === 0) out.push(`${at}.options: give at least one option.`)
  if (options.length > MAX.options) out.push(`${at}.options: give at most ${MAX.options}.`)
  if (options.filter((o) => o.start).length > MAX.times) out.push(`${at}.options: give at most ${MAX.times} times.`)
  options.forEach((o, i) => {
    const here = `${at}.options[${i}]`
    if (!o.start) {
      if (!said(o.label)) out.push(`${here}: give a label, or a start.`)
      return
    }
    if (Number.isNaN(instant(o.start))) out.push(`${here}.start: give a date and time with an offset, such as 2026-01-05T14:00:00Z.`)
    if (o.end && !(instant(o.end) > instant(o.start))) out.push(`${here}.end: give a time with an offset, after the start.`)
  })
  const keys = options.map((o) => (o.start ? `${instant(o.start)} ${o.end ? instant(o.end) : ''}` : String(o.label).trim()))
  if (new Set(keys).size < keys.length) out.push(`${at}.options: two options are the same.`)
  return out
}

/** What is wrong with a question, a line each, for pi to fix; none when it can be shown. */
export function problems(q) {
  const out = []
  if (!said(q.question)) out.push('question: write the question.')
  const fields = q.fields ?? []
  if (fields.length === 0 || fields.length > MAX.fields) out.push(`fields: give 1 to ${MAX.fields}.`)
  if (new Set(fields.map((f) => f.name)).size < fields.length) out.push('fields: each needs a name of its own.')
  fields.forEach((f, i) => {
    const at = `fields[${i}]`
    if (!said(f.name) || !said(f.label)) out.push(`${at}: give a name and a label.`)
    if (!KINDS.includes(f.kind)) out.push(`${at}.kind: one of ${KINDS.join(', ')}.`)
    else if (f.kind.startsWith('choice')) out.push(...optionProblems(f, at))
  })
  for (const p of q.people ?? []) if (!knownZone(p.zone)) out.push(`people: "${p.zone}" is not a time zone; use an IANA name such as America/New_York.`)
  return out
}

export default function (pi) {
  pi.registerTool({
    name: 'ask_person',
    label: 'Ask the person',
    description:
      'Ask the person something with buttons, menus or a form, in the browser and in Slack. Use it whenever you need them to choose or fill in something to go on: pick a time, a person, a file, an option, or give a few details. Do not list the choices in your text as well. It ends your turn; their answer is their next message. Not for approving a change: the platform asks for that itself.',
    promptSnippet: 'Ask the person to choose or fill in something, with buttons, menus or a form',
    parameters,
    async execute(_id, question) {
      const wrong = problems(question)
      if (wrong.length > 0) throw new Error(`The question was not shown. Fix this and ask again:\n${wrong.join('\n')}`)
      return { content: [{ type: 'text', text: 'Shown to the person. Their answer is their next message.' }], details: undefined, terminate: true }
    },
  })
}
