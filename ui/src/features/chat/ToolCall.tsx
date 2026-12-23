import type { DynamicToolUIPart } from 'ai'
import { CircleCheck, CircleX, Clock, Download, FilePen, FileText, type LucideIcon, Package, Play, Search, Server, SquareTerminal, Wrench } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import type { Plan } from '../../api'
import { FileViewer } from '@/components/ai-elements/code-block'
import { Step, StepContent, StepHeader, ToolInput, ToolOutput } from '@/components/ai-elements/step'
import { Banner } from '../../components/Banner'
import { ConnectorLogo } from '../../components/KindLogo'
import { actionName } from '../../lib/actionName'
import { ApiError, problemText } from '../../lib/http'
import { useMyConnectors } from '../../lib/queries'
import { usePlan } from '../ai/ai'
import { ApprovalCard } from '../approvals/ApprovalCard'
import { useToast } from '../approvals/parts'
import { languageOf } from '../files/fileKind'
import { type GroupKind, STAGE_TOOL, STATE_SAID, STATE_SHOWN, type StepFile, type StepState, failedShown, fileMeta, groupTitle, stepCaption, stepFile, stepTitle } from './steps'
import { brand, shortName } from '../../lib/brand'

/** The icon of each of pi's own tools, before its step's title. */
const TOOL_ICONS: Record<string, LucideIcon> = { read: FileText, write: FilePen, edit: FilePen, bash: SquareTerminal, grep: Search, find: Search, ls: Search }

/** The icon of each stage of a workflow run (STAGE_TOOL). */
const STAGE_ICONS: Record<string, LucideIcon> = {
  queued: Clock,
  waiting: Clock,
  starting: Server,
  pulling: Download,
  installing: Package,
  running: Play,
  finished: CircleCheck,
  failed: CircleX,
  stopped: CircleX,
}

/** The icon before a step's title that is not a connector's call. */
function iconOf(part: DynamicToolUIPart): LucideIcon {
  if (part.toolName === STAGE_TOOL) return STAGE_ICONS[(part.input as { stage?: string } | undefined)?.stage ?? ''] ?? Server
  return TOOL_ICONS[part.toolName] ?? Wrench
}

/**
 * What a step of a workflow run says after its title: how long a stage
 * took, or what a connector call asked (features/jobs/runMessage.ts puts
 * it in the part's metadata). Undefined for a chat's step.
 */
export function noteOf(p: DynamicToolUIPart): string | undefined {
  const note = (p.toolMetadata as { run?: { note?: unknown } } | undefined)?.run?.note
  return typeof note === 'string' && note ? note : undefined
}

/** The icon of a group of steps of one kind. */
const GROUP_ICONS: Record<GroupKind, LucideIcon> = { read: FileText, write: FilePen, edit: FilePen, run: SquareTerminal, look: Search }

/** The tile before a step's title: an icon, or the logo of the service called. */
export function StepIcon({ icon: Icon, children }: { icon?: LucideIcon; children?: ReactNode }) {
  return (
    <span className="work-step-icon" aria-hidden="true">
      {Icon ? <Icon size={17} /> : children}
    </span>
  )
}

/** The start of the name pi gives a tool of Tapas's MCP endpoint (pi-setup.mjs names the server tapas). */
const TAPAS = 'mcp__tapas__'

/** What the chat bridge marked a Tapas tool call as (internal/chatbridge, toolMetadata). */
export type Mark =
  | {
      kind: 'approval'
      planId: string
      /** Tapas kept the call open until the person decided, so pi waited for it and has its result. */
      held: boolean
    }
  | { kind: 'denied'; message: string }

/** The bridge's mark on a tool call, or undefined when it has none. */
export function markOf(p: DynamicToolUIPart): Mark | undefined {
  const t = (p.toolMetadata as { tapas?: Record<string, unknown> } | undefined)?.tapas
  if (!t) return undefined
  if (t.kind === 'approval' && typeof t.planId === 'string' && t.planId) return { kind: 'approval', planId: t.planId, held: t.held === true }
  if (t.kind === 'denied' && typeof t.message === 'string') return { kind: 'denied', message: t.message }
  return undefined
}

/**
 * What a tool is, from the name pi gives it: one of Tapas's, a connector's
 * when the name is mcp__tapas__<slug>__<tool> (the broker's slug__tool), or
 * pi's own (bash, read).
 */
export function toolOf(name: string): { tapas: boolean; connector?: string; tool: string } {
  if (!name.startsWith(TAPAS)) return { tapas: false, tool: name }
  const rest = name.slice(TAPAS.length)
  const i = rest.indexOf('__')
  return i > 0 ? { tapas: true, connector: rest.slice(0, i), tool: rest.slice(i + 2) } : { tapas: true, tool: rest }
}

/**
 * Whether a tool call is held open now for the person's decision: Tapas has
 * said which change it waits on (a preliminary output marked as an
 * approval), and its own result comes once the person decides. Pi waits
 * for it.
 */
export function waits(p: DynamicToolUIPart): boolean {
  return p.state === 'output-available' && p.preliminary === true && markOf(p)?.kind === 'approval'
}

/**
 * Whether a tool still runs and has said something so far: a preliminary
 * output that is not a held call's (a workflow run's command, with its
 * output so far).
 */
export function streamsOutput(p: DynamicToolUIPart): boolean {
  return p.state === 'output-available' && p.preliminary === true && !waits(p)
}

export { actionName }

/** Pi writes a tool's - as _ in the names it gives the model, so notes__notes-search is called notes__notes_search. */
function sameTool(a: string, b: string): boolean {
  return a.replaceAll('-', '_') === b.replaceAll('-', '_')
}

/** The policy's words without the lead-in the broker puts before them. */
function reasonOf(message: string): string {
  return message.replace(/^Not allowed by the platform's policy:\s*/, '')
}

/**
 * The change a decided plan made, in the words the chat tells pi, and what
 * became of it once approved: a connector's call by its tool and service
 * ("notes-create-page in Notes", it ran), a change pi proposed with Tapas's
 * propose_plan by the plan's summary (it was applied: a job it creates has
 * not run yet), or a report (it was sent).
 */
function changeOf(p: Plan, t: { connector?: string; tool: string }, service: string | undefined): [what: string, done: string] {
  if (p.planned.action === 'report-gap') return [`"${p.planned.summary}"`, 'it was sent']
  return t.connector ? [`${t.tool} in ${service ?? t.connector}`, 'it ran'] : [`"${p.planned.summary}"`, 'it was applied']
}

/** Whether a plan can no longer be read because it is no longer kept: Tapas deletes a decided plan after 30 days. */
function noLongerKept(plan: ReturnType<typeof usePlan>): boolean {
  return plan.error instanceof ApiError && plan.error.status === 404
}

/**
 * What the chat tells pi once the person decides a change in the chat
 * that the call was answered with (Tapas did not keep the call open), so pi
 * goes on: pi only learned the change waits. Undefined for a plan not
 * decided yet or still applying. A call Tapas held open needs
 * none: its result is the decision's.
 */
export function followUpOf(p: Plan, what: string, done = 'it ran'): string | undefined {
  switch (p.state) {
    case 'applied':
      return `I approved ${what}, and ${done}.${p.message ? ` ${p.message}` : ''} Continue with what you were doing.`
    case 'rejected':
      return `I declined ${what}. Don't make that change.`
    case 'failed':
      return `I approved ${what}, but it failed: ${p.error || 'no reason given'}.`
    default:
      return undefined
  }
}

/** A tool's output as pi gives it: its text blocks, else the whole value. */
function textOf(output: unknown): unknown {
  const content = (output as { content?: { type?: string; text?: string }[] } | undefined)?.content
  if (Array.isArray(content)) {
    const text = content.flatMap((c) => (c.type === 'text' && c.text ? [c.text] : [])).join('\n')
    if (text) return text
  }
  return output
}

/** A tool call's result as pi gave it to the model: its text blocks, else the whole value. */
export function outputOf(p: DynamicToolUIPart): unknown {
  // A held call's output so far is only the plan it waits on, which the card shows.
  if (p.state !== 'output-available' || p.preliminary) return undefined
  return textOf(p.output)
}

/** What a tool call is and where it stands: its service, its mark, and the plan a held change waits on. */
export function useToolCall(part: DynamicToolUIPart) {
  const mark = markOf(part)
  const t = toolOf(part.toolName)
  const connectors = useMyConnectors({ enabled: t.connector !== undefined }).data
  const conn = t.connector !== undefined ? connectors?.find((c) => c.slug === t.connector) : undefined
  const mode = conn?.tools?.find((x) => sameTool(x.name, `${t.connector}__${t.tool}`))?.mode ?? (mark?.kind === 'approval' && t.connector ? 'write' : undefined)
  const plan = usePlan(mark?.kind === 'approval' ? mark.planId : '', { watch: true })
  // A connector not on the person's list (the built-in Frames, or one turned off since) has only its slug: frames reads as Frames.
  const service = conn?.name ?? (t.connector !== undefined ? actionName(t.connector) : undefined)
  return { mark, t, conn, mode, plan, service }
}

/** A call's title: pi's own tool in the words of steps.ts, any other by its service and action. */
function titleOf(part: DynamicToolUIPart, t: ReturnType<typeof toolOf>, service: string | undefined, unfinished: boolean): string {
  const action = actionName(t.tool, t.connector)
  return !t.tapas ? stepTitle(part.toolName, part.input, unfinished) : service ? `${service}: ${action}` : `${shortName(brand().name)}: ${action}`
}

/** What the live box shows of a step: its words, and what pi writes. */
export interface Live {
  /** Names the step, so the box can tell one from the next. */
  key: string
  title: string
  caption?: string
  text: string
  language?: string
}

/** A part that stands for "no tool call", so the hooks below run the same on every render. */
const NO_CALL = { type: 'dynamic-tool', toolName: '', toolCallId: '', state: 'input-available', input: undefined } as DynamicToolUIPart

/** What the live box shows of a running tool call; undefined with no call. */
export function useToolLive(part: DynamicToolUIPart | undefined): Live | undefined {
  const { t, mode, service } = useToolCall(part ?? NO_CALL)
  if (!part) return undefined
  const reads = mode && (mode === 'write' ? 'Writes' : 'Reads')
  const file = t.tapas ? undefined : stepFile(part.toolName, part.input, undefined)
  return {
    key: part.toolCallId,
    title: titleOf(part, t, service, true),
    caption: t.tapas ? [reads, service ?? shortName(brand().name)].filter(Boolean).join(' · ') : stepCaption(part.toolName, part.input),
    ...liveOf(part, file),
  }
}

/** What a running call writes, for the live box: the file's text, what it printed so far, the command, else its input. */
function liveOf(part: DynamicToolUIPart, file: StepFile | undefined): { text: string; language: string } {
  if (file) return { text: file.contents, language: languageOf(file.name) }
  if (streamsOutput(part)) return { text: String(textOf(part.output) ?? ''), language: 'text' }
  if (part.toolName === STAGE_TOOL) return { text: '', language: 'text' }
  const command = (part.input as { command?: unknown } | undefined)?.command
  if (part.toolName === 'bash' && typeof command === 'string') return { text: command, language: 'shell' }
  return { text: part.input === undefined ? '' : JSON.stringify(part.input, null, 2), language: 'json' }
}

/**
 * A tool call among a reply's steps, once it is done (while it runs, the
 * live box shows it): one line. A connector's call says which service it
 * reaches and whether it reads or writes. Open, the line shows the file it
 * read or wrote, or what went in and what came out. A call whose reply
 * ended before it finished says it was stopped.
 */
export function ToolStep({ part }: { part: DynamicToolUIPart }) {
  const { mark, t, conn, mode, plan, service } = useToolCall(part)
  const [picked, setPicked] = useState<boolean>()

  const unfinished = part.state === 'input-streaming' || part.state === 'input-available'
  let state: StepState = unfinished ? 'stopped' : part.state === 'output-error' ? 'failed' : 'done'
  if (mark?.kind === 'denied') state = 'blocked'
  else if (mark?.kind === 'approval') {
    // A held call's own result says how it ended; any other was only answered with its plan.
    if (plan.data?.state === 'rejected') state = 'declined'
    else if (mark.held) state = waits(part) ? 'waiting' : part.state === 'output-error' ? 'failed' : 'done'
    else state = noLongerKept(plan) || (plan.data && plan.data.state !== 'pending') ? 'done' : 'waiting'
  }

  const title = titleOf(part, t, service, unfinished)
  const reads = mode && (mode === 'write' ? 'Writes' : 'Reads')
  const note = noteOf(part)
  const output = outputOf(part)
  const file = t.tapas ? undefined : stepFile(part.toolName, part.input, output)
  const error = part.state === 'output-error' ? part.errorText : undefined
  const command = (part.input as { command?: unknown } | undefined)?.command

  return (
    <Step open={picked ?? false} onOpenChange={setPicked}>
      <StepHeader
        title={title}
        said={STATE_SAID[state]}
        shown={STATE_SHOWN[state]}
        tone={state === 'failed' ? 'error' : state === 'stopped' || state === 'declined' ? 'quiet' : 'warn'}
        icon={conn ? <StepIcon><ConnectorLogo catalogId={conn.catalogId} inline /></StepIcon> : <StepIcon icon={iconOf(part)} />}
        extra={
          (reads || note) && (
            <>
              {reads && <span className="work-step-mode">{reads}</span>}
              {note && <span className="work-step-note">{note}</span>}
            </>
          )
        }
      />
      <StepContent>
        {file ? (
          <div className="work-step-part">
            <StepFileCard part={part} file={file} />
          </div>
        ) : (
          <>
            {part.toolName === STAGE_TOOL ? null : part.toolName === 'bash' && typeof command === 'string' ? (
              <ToolInput input={part.input} label="Command" code={{ text: command, language: 'shell' }} />
            ) : (
              <ToolInput input={part.input} />
            )}
            <ToolOutput output={output} errorText={error} />
          </>
        )}
        {file && error && <ToolOutput output={undefined} errorText={error} />}
      </StepContent>
    </Step>
  )
}

/** A step's file as a card: its name, what it is, and its contents. */
function StepFileCard({ part, file, defaultOpen, note }: { part: DynamicToolUIPart; file: StepFile; defaultOpen?: boolean; note?: ReactNode }) {
  const language = languageOf(file.name)
  return <FileViewer name={file.name} path={file.path} meta={fileMeta(language, file.contents, part.toolName !== 'edit')} note={note} code={file.contents} language={language} defaultOpen={defaultOpen} />
}

/**
 * Several finished steps of one kind in a row, as one line: "Wrote 3
 * files". Open, a group of files is their cards, the first one open; any
 * other group, and a step with no file to show (it failed, or was stopped),
 * is the steps' own lines.
 */
export function StepGroup({ kind, parts }: { kind: GroupKind; parts: DynamicToolUIPart[] }) {
  const [picked, setPicked] = useState<boolean>()
  const unfinished = (p: DynamicToolUIPart) => p.state === 'input-streaming' || p.state === 'input-available'
  const failed = failedShown(parts.filter((p) => p.state === 'output-error').length)
  let opened = false
  return (
    <Step open={picked ?? false} onOpenChange={setPicked}>
      <StepHeader icon={<StepIcon icon={GROUP_ICONS[kind]} />} title={groupTitle(kind, parts.length, false)} said={[STATE_SAID.done, failed].filter(Boolean).join(', ')} shown={failed} tone="error" />
      <StepContent>
        <div className="work-group">
          {parts.map((p) => {
            const file = unfinished(p) ? undefined : stepFile(p.toolName, p.input, outputOf(p))
            if (!file) return <ToolStep key={p.toolCallId} part={p} />
            const first = !opened
            opened = true
            const error = p.state === 'output-error' ? p.errorText : undefined
            return (
              <div key={p.toolCallId} className="work-group-file">
                <StepFileCard part={p} file={file} defaultOpen={first} note={error && <span className="work-step-state error">{STATE_SHOWN.failed}</span>} />
                {error && <ToolOutput output={undefined} errorText={error} />}
              </div>
            )
          })}
        </div>
      </StepContent>
    </Step>
  )
}

/**
 * What a tool call asks of the person, not folded away with the steps: a
 * change held for approval as the card the Activity page shows, to decide
 * here, or why the policy denied the call. Nothing for any other call. The
 * reply puts a card where the call was made, between the steps before it
 * and those after, and policy notices at its end.
 */
export function ToolNotice({ part, onFollowUp }: { part: DynamicToolUIPart; onFollowUp?: (text: string) => void }) {
  const { mark, t, plan, service } = useToolCall(part)
  // Pi learns the decision once, wherever the person made it (this card, the
  // Activity page, another tab), and only for a change seen waiting here: one
  // decided before the conversation opened was told already, or never will be.
  // Pi waits on a held call and gets its result: there is nothing to tell it.
  const sawPending = useRef(false)
  const told = useRef(false)
  const tell = mark?.kind === 'approval' && !mark.held ? plan.data : undefined
  useEffect(() => {
    if (!tell || told.current) return
    if (tell.state === 'pending') {
      sawPending.current = true
      return
    }
    if (!sawPending.current) return
    const [what, done] = changeOf(tell, t, service)
    const text = followUpOf(tell, what, done)
    if (!text) return
    told.current = true
    onFollowUp?.(text)
  }, [tell, t, service, onFollowUp])
  if (!mark) return null
  return (
    <div className="chat-tool">
      {mark.kind === 'denied' && (
        <Banner tone="warn" title="Blocked by the platform's policy">
          {reasonOf(mark.message)} Asking again will not help. Change the request, or ask an admin about the policy.
        </Banner>
      )}
      {mark.kind === 'approval' && (
        <Approval
          id={mark.planId}
          plan={plan}
          // A change decided long ago is no longer kept: the step's own line says how the call ended.
          gone={mark.held ? !waits(part) : noLongerKept(plan)}
        />
      )}
    </div>
  )
}

/** The change waiting for the person, as the Activity page shows it, read again until it is decided. With gone, a change that cannot be read shows nothing. */
function Approval({ id, plan, gone }: { id: string; plan: ReturnType<typeof usePlan>; gone: boolean }) {
  const toast = useToast()
  if (plan.isError) {
    if (gone) return null
    return (
      <Banner tone="warn" title="This change waits for your approval">
        {problemText(plan.error)} <Link to={`/approvals/${id}`}>Open the approval</Link>
      </Banner>
    )
  }
  if (!plan.data) return gone ? null : <p className="muted">Loading the change</p>
  return (
    <div className="rq-stack chat-approval">
      <ApprovalCard plan={plan.data} toast={toast.show} link />
      {toast.node}
    </div>
  )
}
