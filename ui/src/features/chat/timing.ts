// How long a reply took to start, step by step: the chat app's steps and
// the gateway's come on the reply's finish (metadata.timing,
// docs/architecture/contracts.md), and the browser adds what it saw, from
// pressing Send. Only replies written while the page is open have it: a
// saved reply does not keep it. It shows only once /timing turns it on,
// which this browser keeps.
import { useSyncExternalStore } from 'react'
import type { UIMessage } from 'ai'
import { readStored, writeStored } from '../../lib/storage'

const KEY = 'tapas-chat-timing'

let shown = readStored(KEY) === 'on'
const watchers = new Set<() => void>()

function watch(fn: () => void) {
  watchers.add(fn)
  return () => {
    watchers.delete(fn)
  }
}

/** Show or hide the timing under replies (/timing), in this browser. */
export function setShowTiming(on: boolean) {
  shown = on
  writeStored(KEY, on ? 'on' : 'off')
  for (const fn of watchers) fn()
}

/** Whether replies say how long they took to start. Off until /timing turns it on. */
export function useShowTiming(): boolean {
  return useSyncExternalStore(watch, () => shown)
}

/** The steps the chat app and the gateway measured, in milliseconds. */
export interface ReplyTiming {
  /** This message started pi: pi includes pi loading. */
  started?: boolean
  /** The gateway finding the person's chat app. */
  app?: number
  /** The chat app taking the message: pi, setup and prompt, and what the chat app did around them. */
  chatApp?: number
  /** Until pi answered its first command. */
  pi?: number
  /** Setting the message's model and connectors. */
  setup?: number
  /** Until pi took the prompt. */
  prompt?: number
  /** From pi taking the prompt to its first output; -1 when there was none. */
  model?: number
}

/** What the browser saw of a reply, in milliseconds from pressing Send. */
export interface SeenTiming {
  /** The reply's first chunk. */
  firstChunk: number
  /** Its first text, reasoning or tool call. */
  firstOutput?: number
}

const STEPS = ['app', 'chatApp', 'pi', 'setup', 'prompt', 'model'] as const

/** A reply's timing, when its metadata has one; fields that are not numbers are left out. */
export function timingOf(m: UIMessage): ReplyTiming | undefined {
  const raw = (m.metadata as { timing?: unknown } | undefined)?.timing
  if (!raw || typeof raw !== 'object') return undefined
  const t = raw as Record<string, unknown>
  const out: ReplyTiming = {}
  if (t.started === true) out.started = true
  for (const k of STEPS) if (typeof t[k] === 'number' && Number.isFinite(t[k])) out[k] = t[k]
  return out
}

/** Milliseconds in words: "340 ms", or "4.2 s" from a second up. */
function duration(ms: number): string {
  return ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`
}

/** Whether a reply has shown the person something: text, reasoning or a tool call. */
export function hasOutput(m: UIMessage): boolean {
  return m.parts.some((p) => p.type === 'dynamic-tool' || ((p.type === 'text' || p.type === 'reasoning') && p.text !== ''))
}

/**
 * The steps before a reply's first output, in order, each in words, with
 * what they do not account for (the network, the gateway passing the stream
 * on) when the browser saw the first output. A step not measured is left out.
 */
export function timingSteps(t: ReplyTiming, seen: SeenTiming | undefined): { label: string; value: string }[] {
  const steps: { label: string; value: string }[] = []
  const add = (label: string, ms: number | undefined) => {
    if (ms !== undefined) steps.push({ label, value: ms < 0 ? 'none' : duration(ms) })
  }
  add('First output, from pressing Send', seen?.firstOutput)
  add('Finding your chat app', t.app)
  add(t.started ? 'Starting pi' : 'Reaching pi', t.pi)
  add('Setting the model and connectors', t.setup)
  add('Pi taking the message', t.prompt)
  add('The model’s first output', t.model)
  if (seen?.firstOutput !== undefined && t.app !== undefined && t.chatApp !== undefined && t.model !== undefined && t.model >= 0) {
    add('Network and the rest', Math.max(0, seen.firstOutput - t.app - t.chatApp - t.model))
  }
  return steps
}
