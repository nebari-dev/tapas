// A run as the chat shows a reply: one assistant message whose steps are
// where the run's time went (each stage with how long it took), the command
// it ran with its output, every connector call it made, what an agent step
// did, and, once it is over, how it ended with the output under it. The
// chat's own components draw it (ReplyParts), so a run reads like a reply.
import type { DynamicToolUIPart, UIMessage } from 'ai'
import type { RunActivity, RunMessage, RunStep } from '../../api'
import { STAGE_TOOL } from '../chat/steps'
import { inWords } from './format'

/** What a stage step (STAGE_TOOL) carries as its input; its text is its title. */
export interface StageInput {
  stage: RunStep['stage']
  text: string
}

export interface RunInputs {
  activity: RunActivity
  /** What the run runs, as one line: the command, or the engine and its file. */
  command: string
  /** What the run printed so far. */
  log: string
  /** What its agent steps said and did (GET .../agent). */
  agent?: RunMessage[]
}

const ms = (iso: string) => Date.parse(iso)
const text = (t: string) => ({ content: [{ type: 'text', text: t }] })

/** The last lines of a log, at most this many, under how the run ended. */
const TAIL_LINES = 20

/** A fence longer than any run of backticks in s, so the output shows as it is. */
function fenced(s: string): string {
  const longest = Math.max(2, ...[...s.matchAll(/`+/g)].map((m) => m[0].length))
  const fence = '`'.repeat(longest + 1)
  return `${fence}text\n${s}\n${fence}`
}

function tail(log: string): string {
  return log.replace(/\n+$/, '').split('\n').slice(-TAIL_LINES).join('\n')
}

/** A part as the AI SDK types it; the run's parts are made here, not streamed. */
const part = (p: Record<string, unknown>) => p as unknown as DynamicToolUIPart

/**
 * The run as one assistant message, and how long it took from being asked
 * for to its end (undefined while it goes). A stage still going is the one
 * the live box shows; the command streams its output so far as a
 * preliminary output, as a tool does while it runs.
 */
export function runMessage({ activity, command, log, agent = [] }: RunInputs): { message: UIMessage; took?: number } {
  const run = activity.run
  const steps = activity.steps ?? []
  const going = !activity.done
  const stages = steps.filter((s) => s.kind === 'stage' && s.id !== 'ended')
  const newest = stages.at(-1)
  const parts: UIMessage['parts'] = [{ type: 'step-start' }]
  const id = (s: string) => `${run.id}-${s}`

  const commandPart = (step: RunStep | undefined) => {
    const failed = !!step?.problem
    const base = { type: 'dynamic-tool', toolName: 'bash', toolCallId: id('command'), input: { command } }
    const note = step?.until ? inWords(ms(step.until) - ms(step.at)) : undefined
    const meta = note ? { toolMetadata: { run: { note } } } : {}
    if (going && !step?.until) return log ? part({ ...base, ...meta, state: 'output-available', preliminary: true, output: text(log) }) : part({ ...base, ...meta, state: 'input-available' })
    if (failed) return part({ ...base, ...meta, state: 'output-error', errorText: [step?.text, tail(log)].filter(Boolean).join('\n\n') })
    return part({ ...base, ...meta, state: 'output-available', output: text(log) })
  }
  const agentParts = () =>
    agent.filter((m) => m.role === 'assistant').flatMap((m) => (m.parts ?? []) as unknown as UIMessage['parts'])

  let ranCommand = false
  const addCommand = (step: RunStep | undefined) => {
    if (ranCommand) return
    ranCommand = true
    parts.push(commandPart(step), ...agentParts())
  }

  for (const s of steps) {
    if (s.id === 'ended') continue
    if (s.kind === 'call' && s.call) {
      // A call is made while the command runs.
      addCommand(undefined)
      const c = s.call
      const asked = Object.fromEntries((c.asked ?? []).map((a) => [a.name, a.value]))
      const note = (c.asked ?? []).map((a) => `${a.name} ${a.value}`).join(' · ') || undefined
      const base = { type: 'dynamic-tool', toolName: `mcp__tapas__${c.tool}`, toolCallId: id(s.id), input: asked }
      if (!c.allowed) {
        parts.push(part({ ...base, state: 'output-error', errorText: c.rule, toolMetadata: { tapas: { kind: 'denied', message: c.rule }, run: { note } } }))
      } else if (s.problem) {
        parts.push(part({ ...base, state: 'output-error', errorText: s.text, toolMetadata: { run: { note } } }))
      } else {
        parts.push(part({ ...base, state: 'output-available', output: text(`Allowed: ${c.rule}`), toolMetadata: { run: { note } } }))
      }
      continue
    }
    if (s.stage === 'running' && s.id.endsWith('/command')) {
      addCommand(s)
      continue
    }
    const lasting = s.until !== undefined
    const note = lasting ? inWords(ms(s.until!) - ms(s.at)) : undefined
    const base = { type: 'dynamic-tool', toolName: STAGE_TOOL, toolCallId: id(s.id), input: { stage: s.stage, text: s.text } satisfies StageInput, ...(note ? { toolMetadata: { run: { note } } } : {}) }
    if (going && s === newest && !lasting) parts.push(part({ ...base, state: 'input-available' }))
    else if (s.problem) parts.push(part({ ...base, state: 'output-error', errorText: s.detail || s.text }))
    else parts.push(part({ ...base, state: 'output-available', output: s.detail ? text(s.detail) : undefined }))
  }
  // A run whose pods are gone has no step for its command: it ran once Tapas started it.
  if (!ranCommand && steps.some((s) => s.id === 'started') && (going || run.outcome === 'Succeeded' || log)) addCommand(undefined)

  const ended = steps.find((s) => s.id === 'ended')
  let took: number | undefined
  if (ended && !going) {
    took = ms(ended.at) - ms(steps[0].at)
    // What the run or the platform said is fenced, so it shows as text.
    const said = [ended.detail, tail(log)].filter((t): t is string => !!t).map(fenced)
    parts.push({ type: 'text', state: 'done', text: [`${ended.text}.`, ...said].join('\n\n') })
  }
  return { message: { id: run.id, role: 'assistant', parts }, took }
}
