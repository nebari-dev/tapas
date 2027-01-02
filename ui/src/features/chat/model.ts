// The model that answers in the chat. Where the admin allows more than one
// (GET /api/ai/agent, models), a new chat starts on the person's default
// (Settings, Model), and a pick in the composer is that chat's alone. The
// model goes with each message: pi keeps a conversation on its model until a
// message names another. Each reply says which model wrote it, so a chat's
// model is read from its last reply and only the default is stored, in the
// browser. With one allowed model, or on the person's own key, there is
// nothing to pick and no model is sent.
import { useCallback, useSyncExternalStore } from 'react'
import type { UIMessage } from 'ai'
import { readStored, writeStored } from '../../lib/storage'
import { useAgentStatus } from '../ai/ai'

// Until picks were each chat's own, this held the last pick made in any chat:
// a browser that has one starts with it as the default.
const KEY = 'tapas-chat-model'

let byDefault = readStored(KEY) ?? ''
/** By conversation id: the model picked, until a reply by it comes. */
const picks = new Map<string, string>()
/** By conversation id: the model that wrote its last reply. */
const answered = new Map<string, string>()
const watchers = new Set<() => void>()

function watch(fn: () => void) {
  watchers.add(fn)
  return () => {
    watchers.delete(fn)
  }
}

function changed() {
  for (const fn of watchers) fn()
}

/** Set the model new chats start on; the empty string follows the platform's default. */
export function setDefaultChatModel(model: string) {
  byDefault = model
  writeStored(KEY, model)
  changed()
}

/** Pick the model that answers a conversation's next message, and those after it. */
export function pickChatModel(conversation: string, model: string) {
  if (answered.get(conversation) === model) picks.delete(conversation)
  else picks.set(conversation, model)
  changed()
}

/** Say which model wrote a conversation's last reply: the chat stays on it. A pick no reply has used yet still comes first. */
export function noteAnswered(conversation: string, model: string | undefined) {
  if (!model) return
  answered.set(conversation, model)
  if (picks.get(conversation) === model) picks.delete(conversation)
  changed()
}

/** The models the admin lets the person pick from: empty with one, or on the person's own key. */
function useChoices(): string[] {
  const agent = useAgentStatus().data
  const allowed = agent?.mode === 'platform' ? (agent.models ?? []) : []
  return allowed.length < 2 ? [] : allowed
}

/**
 * The person's default among choices, or the empty string while they follow
 * the platform's, which is platform. A default no longer allowed counts as none.
 */
export function useDefaultChatModel(): { choices: string[]; model: string; platform: string | undefined } {
  const agent = useAgentStatus().data
  const choices = useChoices()
  const stored = useSyncExternalStore(watch, () => byDefault)
  return { choices, model: choices.includes(stored) ? stored : '', platform: agent?.model ?? choices[0] }
}

/**
 * The models to pick from in a conversation, and the one that answers next:
 * the one picked there, or else the one that last answered, or else the
 * default. One no longer allowed is passed over for the default. With
 * nothing to pick from, choices is empty and model is undefined.
 */
export function useChatModel(conversation: string): { choices: string[]; model: string | undefined } {
  const { choices, model, platform } = useDefaultChatModel()
  const own = useSyncExternalStore(
    watch,
    useCallback(() => picks.get(conversation) ?? answered.get(conversation), [conversation]),
  )
  if (choices.length === 0) return { choices, model: undefined }
  return { choices, model: own !== undefined && choices.includes(own) ? own : model || platform }
}

/**
 * Whether the model that answers a conversation's next message sees images (GET
 * /api/ai/agent, imageModels), and its name. Only the admin's models do: a
 * person's own model gets files by path.
 */
export function useModelSeesImages(conversation: string): { vision: boolean; model: string | undefined } {
  const agent = useAgentStatus().data
  const picked = useChatModel(conversation).model
  if (agent?.mode !== 'platform') return { vision: false, model: agent?.model }
  const model = picked ?? agent.model
  return { vision: model !== undefined && (agent.imageModels ?? []).includes(model), model }
}

/** The model that wrote a reply, when the chat app said. */
export function modelOf(m: UIMessage): string | undefined {
  const model = (m.metadata as { model?: unknown } | undefined)?.model
  return typeof model === 'string' && model !== '' ? model : undefined
}

/** The model that wrote the last reply that says so. */
export function lastModel(messages: UIMessage[]): string | undefined {
  for (let i = messages.length - 1; i >= 0; i--) {
    const model = messages[i].role === 'assistant' ? modelOf(messages[i]) : undefined
    if (model) return model
  }
  return undefined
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
