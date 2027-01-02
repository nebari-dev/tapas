// The prompt suggestions under a new chat's composer, picked for the person
// from a fixed list: what their connected accounts can read, what they
// already have here (apps, workflows, files), and defaults anyone can act
// on. Nothing is asked of a model, and every signal is one the person's own
// browser already reads, so a suggestion shows them nothing new.
import {
  Blocks,
  Calendar,
  ChartColumn,
  Clock,
  FileSearch,
  FolderSearch,
  GitPullRequest,
  History,
  Mail,
  MessagesSquare,
  NotebookText,
  Plug,
  Sparkles,
  TrendingUp,
  Users,
  Wrench,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import type { MyConnector } from '../../api'

type Tone = 'blue' | 'amber' | 'green' | 'navy'

/** A suggestion as the list holds it: choosing it fills the composer with its prompt. */
interface Entry {
  label: string
  icon: LucideIcon
  prompt: string
}

/** A prompt suggestion under a new chat's composer: choosing it fills the composer. */
export interface Suggestion extends Entry {
  /** The icon's color, so the chips are easy to tell apart. */
  tone: Tone
}

/** A connector pi may use for the person now. */
export interface UsableConnector {
  /** The catalog entry it was made from; empty for one an admin added by hand. */
  catalogId: string
  name: string
}

/** What the person has that a suggestion may draw on. */
export interface SuggestionContext {
  connectors: UsableConnector[]
  /** They have an app besides the chat's own. */
  apps: boolean
  workflows: boolean
  /** Their home folder holds something. */
  files: boolean
}

/** How many suggestions are shown. */
const COUNT = 4
/** The most of them that are about connected accounts. */
const MAX_CONNECTOR = 2
/** The chips' colors, by position. */
const TONES: Tone[] = ['blue', 'amber', 'green', 'navy']

// What each connector of the shipped catalog (internal/connectors/catalog)
// is asked, by its catalog id, in the order they are preferred. Each prompt
// only reads: a write would wait for an approval, or for a tool the
// connector may not have.
const BY_CONNECTOR: [catalogId: string, entries: Entry[]][] = [
  [
    'github',
    [
      {
        label: 'Review my open pull requests',
        icon: GitPullRequest,
        prompt: 'List the pull requests waiting on my review in GitHub, oldest first, with a one-line summary of each.',
      },
      {
        label: "Summarize a repo's week",
        icon: History,
        prompt: 'Summarize what changed this week in one of my GitHub repositories: merged pull requests, new issues, and releases. Ask me which repository.',
      },
    ],
  ],
  [
    'google-gmail',
    [
      {
        label: 'Catch me up on email',
        icon: Mail,
        prompt: 'Summarize my unread Gmail from the last two days. Group it by what needs a reply, what is only for my information, and what I can ignore.',
      },
    ],
  ],
  [
    'google-calendar',
    [
      {
        label: 'Plan my week',
        icon: Calendar,
        prompt: 'Look at my Google Calendar for this week. List my meetings by day and point out conflicts and my longest free blocks.',
      },
    ],
  ],
  [
    'slack',
    [
      {
        label: 'Catch me up on Slack',
        icon: MessagesSquare,
        prompt: 'Summarize what I missed on Slack today.',
      },
    ],
  ],
  [
    'google-drive',
    [
      {
        label: 'Find and summarize a document',
        icon: FileSearch,
        prompt: 'Find a document in my Google Drive and summarize it. Ask me what it is about.',
      },
    ],
  ],
  [
    'notion',
    [
      {
        label: 'Search my Notion',
        icon: NotebookText,
        prompt: 'Search my Notion workspace and summarize what it says about a topic. Ask me for the topic.',
      },
    ],
  ],
  [
    'hubspot',
    [
      {
        label: 'Review my open deals',
        icon: TrendingUp,
        prompt: 'List my open HubSpot deals by stage, with the amount and the last activity on each, and flag the ones with no activity in two weeks.',
      },
    ],
  ],
  [
    'greenhouse',
    [
      {
        label: 'Review open roles',
        icon: Users,
        prompt: 'List our open roles in Greenhouse with the number of candidates at each stage.',
      },
    ],
  ],
]

/** For a connector the list has no prompt for, such as one an admin added by hand. */
const forConnector = (name: string): Entry => ({
  label: `See what ${name} can do`,
  icon: Plug,
  prompt: `Show me what you can do with ${name}, with two or three examples I could try.`,
})

const MY_APPS: Entry = {
  label: 'Improve one of my apps',
  icon: Wrench,
  prompt: 'List my apps and suggest one improvement for each. Then ask me which to make.',
}
const MY_WORKFLOWS: Entry = {
  label: 'Check on my workflows',
  icon: Zap,
  prompt: "Show my workflows' recent runs and explain any that failed.",
}
const MY_FILES: Entry = {
  label: 'Explore my files',
  icon: FolderSearch,
  prompt: 'Look through my home folder and tell me what data is there and what I could build from it.',
}

const withTones = (entries: Entry[]): Suggestion[] => entries.map((e, i) => ({ ...e, tone: TONES[i % TONES.length] }))

/** What anyone can act on: the whole set where there is nothing to draw on, and the rest of it otherwise. */
export const DEFAULTS: Suggestion[] = withTones([
  {
    label: 'Build a dashboard from a CSV',
    icon: ChartColumn,
    prompt: 'Build me a dashboard app from a CSV file: a table I can filter and two charts. Use sample data if I have no file yet.',
  },
  {
    label: 'Schedule a daily report',
    icon: Clock,
    prompt: 'Set up a workflow that runs every morning and writes a short report to a file in my home folder. Ask me what it should report on.',
  },
  {
    label: 'Build a small tool for my team',
    icon: Blocks,
    prompt: 'Build me a small web app my team can use. Ask me what it should do, then build it and share it.',
  },
  {
    label: 'Show me what you can do',
    icon: Sparkles,
    prompt: 'Tell me what you can do here: the kinds of apps and workflows you can build, and what you can reach from my connected accounts.',
  },
])

/**
 * The connectors pi may use for the person now: connected, still accepted by
 * the vendor, not turned off in the composer (off, by slug), and with a tool
 * that reads, since that is all a suggestion asks of one. Not one they use a
 * shared account for: a suggestion speaks of their own mail or calendar.
 */
export function usableConnectors(all: MyConnector[], off: string[]): UsableConnector[] {
  return all
    .filter((c) => c.connected && !c.using && c.status !== 'needs_reauth' && !off.includes(c.slug) && (c.tools ?? []).some((t) => t.mode === 'read'))
    .map((c) => ({ catalogId: c.catalogId, name: c.name }))
}

/** The suggestions about the person's connected accounts: one for each, in the list's order, then a lone connector's second. */
function connectorEntries(connectors: UsableConnector[]): Entry[] {
  const known = BY_CONNECTOR.filter(([id]) => connectors.some((c) => c.catalogId === id))
  const others = connectors.filter((c) => !BY_CONNECTOR.some(([id]) => id === c.catalogId))
  const first = [...known.map(([, entries]) => entries[0]), ...others.map((c) => forConnector(c.name))]
  const second = known.flatMap(([, entries]) => entries.slice(1))
  return (first.length < MAX_CONNECTOR ? [...first, ...second] : first).slice(0, MAX_CONNECTOR)
}

/**
 * The suggestions to show a person: up to two about their connected
 * accounts, one about what they already have here, and defaults for the
 * rest. The same context always gives the same four, in the same order.
 */
export function pickSuggestions(ctx: SuggestionContext): Suggestion[] {
  const own = ctx.apps ? [MY_APPS] : ctx.workflows ? [MY_WORKFLOWS] : ctx.files ? [MY_FILES] : []
  return withTones([...connectorEntries(ctx.connectors), ...own, ...DEFAULTS].slice(0, COUNT))
}
