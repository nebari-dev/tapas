// The model that answers in the chat. Where the admin allows more than one
// (GET /api/ai/agent, models), the person picks in the composer and the pick
// goes with each message: pi keeps a conversation on its model until a
// message names another. The pick is the browser's, kept across visits. With
// one allowed model, or on the person's own key, there is nothing to pick
// and no model is sent.
import { useSyncExternalStore } from 'react'
import type { UIMessage } from 'ai'
import { readStored, writeStored } from '../../lib/storage'
import { useAgentStatus } from '../ai/ai'

const KEY = 'tapas-chat-model'

let picked = readStored(KEY) ?? ''
const watchers = new Set<() => void>()

function watch(fn: () => void) {
  watchers.add(fn)
  return () => {
    watchers.delete(fn)
  }
}

/** Pick the model that answers the next message. */
export function pickChatModel(model: string) {
  picked = model
  writeStored(KEY, model)
  for (const fn of watchers) fn()
}

/**
 * The models to pick from, and the one picked: the admin's default until the
 * person picks, and again when their pick is no longer allowed. With nothing
 * to pick from, choices is empty and model is undefined.
 */
export function useChatModel(): { choices: string[]; model: string | undefined } {
  const agent = useAgentStatus().data
  const stored = useSyncExternalStore(watch, () => picked)
  const allowed = agent?.mode === 'platform' ? (agent.models ?? []) : []
  if (allowed.length < 2) return { choices: [], model: undefined }
  return { choices: allowed, model: allowed.includes(stored) ? stored : (agent?.model ?? allowed[0]) }
}

/**
 * Whether the model that answers the next message sees images (GET
 * /api/ai/agent, imageModels), and its name. Only the admin's models do: a
 * person's own model gets files by path.
 */
export function useModelSeesImages(): { vision: boolean; model: string | undefined } {
  const agent = useAgentStatus().data
  const picked = useChatModel().model
  if (agent?.mode !== 'platform') return { vision: false, model: agent?.model }
  const model = picked ?? agent.model
  return { vision: model !== undefined && (agent.imageModels ?? []).includes(model), model }
}

/** The model that wrote a reply, when the chat app said. */
export function modelOf(m: UIMessage): string | undefined {
  const model = (m.metadata as { model?: unknown } | undefined)?.model
  return typeof model === 'string' && model !== '' ? model : undefined
}

/**
 * The replies written by another model than the reply before them, by
 * message id, with that model: where the chat says which model answered.
 */
export function modelChanges(messages: UIMessage[]): Map<string, string> {
  const out = new Map<string, string>()
  let before: string | undefined
  for (const m of messages) {
    if (m.role !== 'assistant') continue
    const model = modelOf(m)
    if (!model) continue
    if (before !== undefined && model !== before) out.set(m.id, model)
    before = model
  }
  return out
}
