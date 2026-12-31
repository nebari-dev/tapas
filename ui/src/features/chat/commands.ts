// Slash commands in the chat's composer. Typing / at the start of a message
// opens a menu of them: the chat's own (/new and its alias /clear, /compact,
// /model, /name, /remember) and pi's prompt templates, skills and extension
// commands in the person's chat app (GET /api/chat/commands), which lists
// /frames and /frame where the chat reaches Frames. /new, /clear, /model and
// /remember run in the browser; every other command goes to the chat app as
// the message, and the bridge runs /compact and /name (internal/chatbridge).
import { useQuery } from '@tanstack/react-query'
import { listChatCommands } from '../../api'
import { useMemories } from '../../lib/queries'
import { useAgentStatus } from '../ai/ai'
import { useGapsShown } from '../gaps/queries'
import { useDefaultChatModel } from './model'
import { tooLongToRemember } from './remember'
import { useChatStatus } from './queries'

export interface SlashCommand {
  name: string
  description: string
  /** What follows the name, as the menu shows it: <required>, [optional]. */
  hint?: string
  /** The chat's own command, or where pi's comes from. */
  source: 'chat' | 'prompt' | 'skill' | 'extension'
  /** Runs once picked: it takes nothing after its name. */
  bare?: boolean
}

/** The chat's own commands, as the menu lists them. */
/** What every /report says to the agent, whatever guide it was set up with: a report goes only to this platform, on a card the person approves. */
const REPORT_ONLY =
  'File it only with report_gap, for me to approve on its card. Never post it anywhere else: no GitHub issue, no Slack message, no other tool.'

export const CHAT_COMMANDS: SlashCommand[] = [
  { name: 'new', description: 'Start a new chat', source: 'chat', bare: true },
  { name: 'clear', description: 'Start a new chat (same as /new)', source: 'chat', bare: true },
  { name: 'compact', description: 'Summarize the conversation so far, to free up room', hint: '[instructions]', source: 'chat' },
  { name: 'model', description: 'Pick the model that answers', hint: '<model>', source: 'chat' },
  { name: 'name', description: 'Rename this conversation', hint: '<title>', source: 'chat' },
  { name: 'remember', description: 'Save something to your memory', hint: '<what to remember>', source: 'chat' },
  { name: 'report', description: 'Report a bug or ask for a feature', hint: '<what went wrong or what you need>', source: 'chat' },
]

/** What the chat can do now, which decides the commands it lists and how they run. */
export interface CommandContext {
  /** A conversation is open: /compact and /name have one to act on. */
  open: boolean
  /** The models the person may pick from; fewer than two leaves /model out. */
  models: string[]
  /** Memory is on for the person: /remember saves to it. */
  memory: boolean
  /** Report a gap is on: /report asks the agent to draft a report. */
  gaps: boolean
  /** The open conversation's id, which /report attaches. */
  conversation?: string
  /** The reply the person pressed Report a gap under: what they write next is the report about it. */
  reply?: ReportedReply
}

/** A reply a report is about. */
export interface ReportedReply {
  id: string
  /** How the reply starts, so the agent and the person can tell which it is. */
  starts: string
}

/** The longest start of a reply a report quotes. */
const MAX_STARTS = 80

/** The reply with this id and text, as a report names it. */
export function reportedReply(id: string, text: string): ReportedReply {
  const line = text.trim().split('\n', 1)[0].trim()
  const chars = [...line]
  return { id, starts: chars.length > MAX_STARTS ? `${chars.slice(0, MAX_STARTS).join('').trimEnd()}...` : line }
}

/** The chat's own commands that apply in ctx. */
export function chatCommands(ctx: CommandContext): SlashCommand[] {
  return CHAT_COMMANDS.filter((c) => {
    if (c.name === 'compact' || c.name === 'name') return ctx.open
    if (c.name === 'model') return ctx.models.length > 1
    if (c.name === 'remember') return ctx.memory
    if (c.name === 'report') return ctx.gaps
    return true
  })
}

/** What the menu shows for the composer's text, or undefined when it shows nothing. */
export type MenuQuery = { kind: 'commands'; query: string } | { kind: 'models'; query: string }

/** The menu for text: commands while the first word is being typed after /, models after /model and a space. */
export function menuQuery(text: string, ctx: CommandContext): MenuQuery | undefined {
  if (!text.startsWith('/')) return undefined
  const word = /^\/(\S*)$/.exec(text)
  if (word) return { kind: 'commands', query: word[1] }
  const model = /^\/model\s+(\S*)$/i.exec(text)
  if (model && ctx.models.length > 1) return { kind: 'models', query: model[1] }
  return undefined
}

/** The commands whose name starts with query, then those whose name has it, in the order given. */
export function matchCommands(all: SlashCommand[], query: string): SlashCommand[] {
  const q = query.toLowerCase()
  const starts = all.filter((c) => c.name.toLowerCase().startsWith(q))
  const has = all.filter((c) => !starts.includes(c) && c.name.toLowerCase().includes(q))
  return [...starts, ...has]
}

/** The models whose name has query, those it starts first; a provider prefix (anthropic/) counts as a start. */
export function matchModels(models: string[], query: string): string[] {
  const q = query.toLowerCase()
  const starts = (m: string) => m.toLowerCase().startsWith(q) || m.toLowerCase().slice(m.lastIndexOf('/') + 1).startsWith(q)
  return [...models.filter(starts), ...models.filter((m) => !starts(m) && m.toLowerCase().includes(q))]
}

/** What sending text does. */
export type Outcome =
  /** The text goes to the chat app as the message. */
  | { send: string }
  /** It runs here. note says what happened; keep leaves the text in the composer to fix. */
  | { note: string; keep?: boolean; newChat?: boolean; model?: string }

/** Text starts with one of the chat's own commands. */
function ownCommand(text: string): boolean {
  const name = /^\/(\S+)/.exec(text.trim())?.[1].toLowerCase()
  return CHAT_COMMANDS.some((c) => c.name === name)
}

/**
 * What sending text does in ctx. Any text that is not one of the chat's own
 * commands is sent as it is, or as the report while one about a reply is
 * being written (ctx.reply).
 */
export function outcomeOf(typed: string, ctx: CommandContext): Outcome {
  const text = ctx.reply && !ownCommand(typed) ? `/report ${typed}` : typed
  const m = /^\/(\S+)(?:\s+([\s\S]*))?$/.exec(text.trim())
  if (!m) return { send: text }
  const name = m[1].toLowerCase()
  const args = (m[2] ?? '').trim()
  switch (name) {
    case 'new':
    case 'clear':
      if (args) return { send: text }
      return { note: 'Started a new chat.', newChat: true }
    case 'model': {
      if (ctx.models.length < 2) return { note: 'There is only one model to answer with here.' }
      if (!args) return { note: "Type a model's name after /model, or pick one from the list.", keep: true }
      const want = args.toLowerCase()
      const found = ctx.models.find((x) => x.toLowerCase() === want) ?? ctx.models.find((x) => x.toLowerCase().slice(x.lastIndexOf('/') + 1) === want)
      if (!found) return { note: `There is no model named ${args}. Pick one from the list.`, keep: true }
      return { note: `${found} answers from your next message.`, model: found }
    }
    case 'remember': {
      if (!ctx.memory) return { note: 'Memory is off for you, so nothing can be saved.', keep: true }
      if (!args) return { note: 'Write what to remember after /remember.', keep: true }
      const tooLong = tooLongToRemember(args)
      if (tooLong) return { note: `${tooLong} Shorten it to save it.`, keep: true }
      // The gateway saves a message that starts so (internal/ai/agentproxy).
      return { send: `remember: ${args}` }
    }
    case 'report':
      if (!ctx.gaps) return { note: 'Reporting a gap is not turned on here.', keep: true }
      if (!args) return { note: 'Write what went wrong, or what you need, after /report.', keep: true }
      // In plain words: the agents' guide tells the agent to draft it with the MCP
      // tool report_gap, attaching the chat named here, and the person approves its card.
      return { send: `Report a gap: ${args}${ctx.reply ? `\n\nIt is about your reply that starts "${ctx.reply.starts}" (${ctx.reply.id}).` : ''}${ctx.conversation ? `\n\nAttach this chat (${ctx.conversation}).` : ''}\n\n${REPORT_ONLY}` }
    case 'compact':
      if (!ctx.open) return { note: 'There is no conversation to compact yet.', keep: true }
      return { send: text }
    case 'name':
      if (!ctx.open) return { note: 'Start the conversation first, then name it.', keep: true }
      if (!args) return { note: 'Write a title after /name.', keep: true }
      return { send: text }
    default:
      return { send: text }
  }
}

/** pi's commands in the person's chat app, read once it runs; none while it does not, or with an app too old to list them. */
export function usePiCommands(): SlashCommand[] {
  const running = useChatStatus().data?.app?.phase === 'Running'
  const q = useQuery({
    queryKey: ['chat', 'commands'],
    enabled: running,
    retry: false,
    staleTime: 60_000,
    queryFn: async () => (await listChatCommands({ throwOnError: true })).data.items ?? [],
  })
  return (q.data ?? []).map((c) => ({ name: c.name, description: c.description ?? '', source: c.source, ...(c.name === 'frames' ? { bare: true } : {}), ...(c.name === 'frame' ? { hint: '<name>' } : {}) }))
}

/** The chat's state that commands depend on. */
export function useCommandContext(open: boolean, conversation?: string): CommandContext {
  const models = useDefaultChatModel().choices
  const mode = useAgentStatus().data?.mode
  const memories = useMemories()
  const gaps = useGapsShown()
  return { open, conversation, models, memory: mode === 'platform' && memories.data !== undefined, gaps }
}

/** Every command the menu offers in ctx: the chat's own first, then pi's, each name once. */
export function allCommands(ctx: CommandContext, pi: SlashCommand[]): SlashCommand[] {
  const own = chatCommands(ctx)
  const taken = new Set(CHAT_COMMANDS.map((c) => c.name))
  return [...own, ...pi.filter((c) => !taken.has(c.name) && !c.name.startsWith('javo-'))]
}
