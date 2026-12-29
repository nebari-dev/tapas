import type { DynamicToolUIPart, ReasoningUIPart, TextUIPart } from 'ai'
import { Brain } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { type LinkSafetyConfig, Streamdown } from 'streamdown'
import { Step, StepContent, StepHeader, StepLive, StepLiveSlot } from '@/components/ai-elements/step'
import { Work, WorkContent, WorkHeader } from '@/components/ai-elements/work'
import { type MarkState, WaveMark } from '@/components/WaveMark'
import { ASK_TOOL } from './QuestionCard'
import { type GroupKind, STATE_SAID, WAITING, WORKING, groupKind, thinkingTitle, thinkingTopic, workSummary, workedFor } from './steps'
import { type Live, StepGroup, StepIcon, ToolStep, streamsOutput, useToolLive, waits } from './ToolCall'

/** A part of a reply that is work behind it: pi's reasoning, or a tool call. */
export type StepPart = ReasoningUIPart | DynamicToolUIPart

/** Whether a part is work; a question to the person is not: it is part of the answer. */
export function isStep(p: { type: string; toolName?: string }): p is StepPart {
  return p.type === 'reasoning' || (p.type === 'dynamic-tool' && p.toolName !== ASK_TOOL)
}

/** What a reply's block holds: its steps, and what pi said to the person between them. */
export type WorkPart = StepPart | TextUIPart

/** Whether pi works on this step now: its reasoning streams, or its call has no result yet or streams its output so far. */
function runs(p: WorkPart, streaming: boolean): boolean {
  if (!streaming || p.type === 'text') return false
  return p.type === 'reasoning' ? p.state === 'streaming' : p.state === 'input-streaming' || p.state === 'input-available' || streamsOutput(p)
}

/** All of pi's reasoning in a block, once thought, as one line that opens to the text, in the order pi thought it. */
function ThinkingStep({ parts, links }: { parts: ReasoningUIPart[]; links: LinkSafetyConfig }) {
  return (
    <Step>
      <StepHeader icon={<StepIcon icon={Brain} />} title={thinkingTitle(false)} said={STATE_SAID.done} />
      <StepContent>
        {parts.map((part, i) => (
          <div key={i} className="work-step-thought">
            <Streamdown linkSafety={links}>{part.text}</Streamdown>
          </div>
        ))}
      </StepContent>
    </Step>
  )
}

/** What a reply's block draws: a tool step or what pi said, one at a time, several steps of one kind in a row as a group, or all of pi's reasoning as one line. */
type Row = { key: string; part: DynamicToolUIPart | TextUIPart } | { key: string; kind: GroupKind; parts: DynamicToolUIPart[] } | { key: string; thoughts: ReasoningUIPart[] }

/**
 * Folds steps of one kind that follow each other into a group. One alone
 * keeps its own line, and what pi says between two steps keeps them apart.
 * A row is named by its first step, so a line that
 * becomes a group when a second step joins it is the same row: it changes
 * its words in place instead of leaving and coming back.
 *
 * Pi's reasoning is one row however many times it reasoned, where it first
 * did: later reasoning joins that row, and does not keep two steps of one
 * kind apart. Reasoning with no words is left out.
 */
export function rowsOf(parts: { part: WorkPart; key: string }[]): Row[] {
  const rows: Row[] = []
  let run: { key: string; kind: GroupKind; parts: DynamicToolUIPart[] } | undefined
  let thought: { key: string; thoughts: ReasoningUIPart[] } | undefined
  const close = () => {
    if (!run) return
    rows.push(run.parts.length > 1 ? run : { key: run.key, part: run.parts[0] })
    run = undefined
  }
  for (const { part, key } of parts) {
    if (part.type === 'reasoning') {
      if (part.text.trim() === '') continue
      if (!thought) {
        close()
        thought = { key, thoughts: [] }
        rows.push(thought)
      }
      thought.thoughts.push(part)
      continue
    }
    const kind = part.type === 'dynamic-tool' ? groupKind(part.toolName) : undefined
    if (part.type === 'dynamic-tool' && kind) {
      if (run?.kind !== kind) close()
      run ??= { key, kind, parts: [] }
      run.parts.push(part)
      continue
    }
    close()
    rows.push({ key, part })
  }
  close()
  return rows
}

/** A step must have run this long before the live box turns to it: one that is over sooner goes straight to its line. */
export const APPEAR_MS = 150
/** Once the live box shows a step, it shows it at least this long, so no step flashes by. */
export const HOLD_MS = 600

/**
 * What the live box shows, given the step that runs now. It trails the
 * steps a little so it can be read: it turns to a step only once the step
 * has run for APPEAR_MS, and keeps each one for HOLD_MS. In a gap between
 * steps it keeps the last one, idle. With `over` (no step runs and none
 * will take the box: the reply ended, or pi writes its answer) it empties.
 */
export function useHeld(running: Live | undefined, over: boolean): { live: Live | undefined; idle: boolean } {
  const [shown, setShown] = useState<{ key: string; at: number }>()
  // The step shown, as it last was: what the box keeps once the step is over.
  const kept = useRef<Live>(undefined)
  const latest = useRef(running)
  latest.current = running
  if (running && running.key === shown?.key) kept.current = running

  const key = running?.key
  useEffect(() => {
    if (key === shown?.key) return
    if (key === undefined && !over) return
    const held = shown ? Math.max(0, shown.at + HOLD_MS - Date.now()) : 0
    const t = setTimeout(
      () => {
        const now = latest.current
        if (now?.key !== key) return
        kept.current = now
        setShown(now ? { key: now.key, at: Date.now() } : undefined)
      },
      Math.max(key === undefined ? 0 : APPEAR_MS, held),
    )
    return () => clearTimeout(t)
  }, [key, shown, over])

  if (!shown) return { live: undefined, idle: false }
  const current = running?.key === shown.key
  return { live: current ? running : kept.current, idle: !current }
}

/**
 * What the live box shows of pi's reasoning: that pi thinks, and about what
 * when pi names a topic, which is then the title over "Thinking". The
 * reasoning itself is not written out as it comes: it is in the block's
 * "Thought" line for whoever wants to read it.
 */
function thinkingLive(part: ReasoningUIPart, key: string): Live {
  const topic = thinkingTopic(part.text)
  return { key, title: topic ?? thinkingTitle(true), caption: topic && thinkingTitle(true), text: '' }
}

/**
 * The live box of a reply: one box for all of its steps, under the lines of
 * the steps already done. It shows the step that runs now, turns to the next
 * one in place, and closes when the work is over.
 */
function Now({ step, over }: { step: { part: WorkPart; key: string } | undefined; over: boolean }) {
  const tool = useToolLive(step?.part.type === 'dynamic-tool' ? step.part : undefined)
  const running = step?.part.type === 'reasoning' ? thinkingLive(step.part, step.key) : tool
  const { live, idle } = useHeld(running, over)
  return (
    <StepLiveSlot>
      {live && <StepLive id={live.key} title={live.title} caption={live.caption} text={live.text} language={live.language} idle={idle} said={idle ? undefined : STATE_SAID.running} />}
    </StepLiveSlot>
  )
}

/**
 * All of a reply's reasoning and tool calls in one block. While the reply
 * is written the block has no header once pi has said something: the
 * agent's ring is beside the last thing pi said, and the steps are under
 * it. Until pi says something the header says pi works ("Working…").
 * While the reply is written the block is open: each finished step is one
 * line, and under them one live box shows the step that runs now, with what
 * pi writes. Steps of one kind in a row are one line ("Wrote 3 files"), and
 * all of pi's reasoning is one line ("Thought"). A
 * new line eases in, and the box turns from one step to the next in place,
 * so nothing flashes by. What pi says to the person between steps is in the
 * block too, where pi said it, so the block reads in the order things
 * happened. Once the reply is done the block gets its header, which says
 * how long pi worked when the reply was written on screen ("Worked for
 * 1m 25s"), and what was done for a reply loaded from history, which
 * carries no times. A block written on screen stays open while it is the
 * conversation's newest, so nothing the person reads moves when the reply
 * ends, and closes once a newer one comes (the person sends again, or pi
 * goes on after an approval). A reply loaded from history starts closed.
 * Approval cards and policy notices are not in here (ToolNotice): a change
 * held for approval ends the block, the reply shows its card under it, and
 * what pi does once the person decided is the reply's next block. While pi
 * waits for that decision the header says so and the live box is empty.
 */
export function WorkSteps({
  id,
  parts,
  streaming,
  answering = false,
  newest = false,
  mark,
  said: spoke = false,
  links,
  say,
  took: ran,
  open: opened = false,
}: {
  id: string
  parts: WorkPart[]
  streaming: boolean
  /** How long the work took, when it is known otherwise than by watching it (a workflow run's times): the header says so. */
  took?: number
  /** The block starts open, as a workflow run's does: its steps are what the person came to see. */
  open?: boolean
  /** Pi writes the reply's text now: the work is over, though the reply still streams. */
  answering?: boolean
  /** The block is the conversation's newest: no message or block came after it. */
  newest?: boolean
  /** The agent's ring is in this block: beside the last thing pi said in it, else beside its header. */
  mark?: MarkState
  /** Pi has said something in this stretch of the reply, in the block or over it: while pi works the block has no header. */
  said?: boolean
  links: LinkSafetyConfig
  /** Draws what pi said between steps, as the reply draws its text. */
  say?: (text: string) => ReactNode
}) {
  const [picked, setPicked] = useState<boolean>()
  // The block was written while on screen: done, it stays open until a newer one comes.
  const watched = useRef(false)
  if (streaming) watched.current = true
  const keyed = parts.map((part, i) => ({ part, key: part.type === 'dynamic-tool' ? part.toolCallId : `${id}-${i}` }))
  const running = keyed.filter((s) => runs(s.part, streaming))
  const done = keyed.filter((s) => !runs(s.part, streaming))
  // Pi waits for the person: the block's last step is a call held open for their decision.
  const end = parts.at(-1)
  const waiting = streaming && running.length === 0 && end?.type === 'dynamic-tool' && waits(end)
  // How long pi worked in this block, when it was written while on screen.
  const began = useRef<number>(undefined)
  const took = useRef<number>(undefined)
  if (streaming) {
    began.current ??= Date.now()
    took.current = undefined
  } else if (began.current !== undefined) {
    took.current = Date.now() - began.current
    began.current = undefined
  }
  const summary = ran !== undefined ? workedFor(ran) : took.current !== undefined ? workedFor(took.current) : workSummary(parts.filter(isStep).map((p) => (p.type === 'reasoning' ? undefined : p.toolName)))
  const headless = streaming && spoke
  const rows = rowsOf(done)
  // The last thing pi said in the block has the ring while pi works.
  const lastSaid = headless && mark ? [...rows].reverse().find((row) => 'part' in row && row.part.type === 'text')?.key : undefined
  return (
    <Work open={picked ?? (streaming || opened || (watched.current && newest))} onOpenChange={setPicked} data-working={streaming || undefined}>
      {!headless && <WorkHeader working={streaming} workingText={waiting ? WAITING : WORKING} summary={summary} mark={mark} />}
      <WorkContent>
        {rows.map((row) => {
          const said = 'part' in row && row.part.type === 'text' ? row.part.text : undefined
          // What pi said fades in where it is written and stays there.
          if (said !== undefined)
            return (
              <div key={row.key} className={streaming ? 'work-said work-said-in' : 'work-said'}>
                {row.key === lastSaid && mark && <WaveMark className="wave-mark reply-mark" state={mark} />}
                {say ? say(said) : said}
              </div>
            )
          // A line that arrives while pi works eases in; the lines of a saved reply are just there.
          return (
            <div key={row.key} className={streaming ? 'work-row work-row-in' : 'work-row'}>
              {'kind' in row ? <StepGroup kind={row.kind} parts={row.parts} /> : 'thoughts' in row ? <ThinkingStep parts={row.thoughts} links={links} /> : row.part.type === 'dynamic-tool' ? <ToolStep part={row.part} /> : null}
            </div>
          )
        })}
        <Now step={running.at(-1)} over={!streaming || answering || waiting} />
      </WorkContent>
    </Work>
  )
}
