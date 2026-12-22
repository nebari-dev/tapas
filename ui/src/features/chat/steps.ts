// A work step's words: what pi's tool call does, in plain language, as the
// Intelligence Hub's work steps say it ("Read sales.csv"). While it runs the
// step says it in the present ("Reading sales.csv"). Pi's own tools are
// named; any other tool goes by its name. Every word a step shows is here:
// its title, its state, what a finished reply did, and the file it touched.

type Words = { doing: string; done: string }

/** The last part of a path, so a step stays one short line. */
function base(path: string): string {
  const parts = path.replace(/\/+$/, '').split('/')
  return parts.at(-1) || path
}

/** The first line of a command, cut to a length that fits the row. */
function short(text: string, max = 60): string {
  const line = text.trim().split('\n')[0]
  return line.length > max ? `${line.slice(0, max - 1)}…` : line
}

function str(input: unknown, key: string): string | undefined {
  if (!input || typeof input !== 'object') return undefined
  const v = (input as Record<string, unknown>)[key]
  return typeof v === 'string' && v.trim() ? v : undefined
}

/** "some_tool" reads as "Some tool". */
function humanize(name: string): string {
  const words = name.replace(/[_-]+/g, ' ').trim()
  return words ? words[0].toUpperCase() + words.slice(1) : name
}

/**
 * The tool name of a stage of a workflow run among its steps (a run shown
 * as a reply, features/jobs/runMessage.ts): its input is the stage and its
 * words, which are its title. Never one of pi's tools.
 */
export const STAGE_TOOL = 'run-step'

function wordsOf(tool: string, input: unknown): Words {
  const path = str(input, 'path')
  const file = path ? base(path) : undefined
  const pattern = str(input, 'pattern')
  const command = str(input, 'command')
  switch (tool) {
    case STAGE_TOOL: {
      const text = str(input, 'text') ?? 'A step of the run'
      return { doing: text, done: text }
    }
    case 'read':
      return file ? { doing: `Reading ${file}`, done: `Read ${file}` } : { doing: 'Reading a file', done: 'Read a file' }
    case 'write':
      return file ? { doing: `Writing ${file}`, done: `Wrote ${file}` } : { doing: 'Writing a file', done: 'Wrote a file' }
    case 'edit':
      return file ? { doing: `Editing ${file}`, done: `Edited ${file}` } : { doing: 'Editing a file', done: 'Edited a file' }
    case 'bash':
      return command ? { doing: `Running ${short(command)}`, done: `Ran ${short(command)}` } : { doing: 'Running a command', done: 'Ran a command' }
    case 'grep':
      return pattern ? { doing: `Searching for ${short(pattern, 40)}`, done: `Searched for ${short(pattern, 40)}` } : { doing: 'Searching files', done: 'Searched files' }
    case 'find':
      return pattern ? { doing: `Finding ${short(pattern, 40)}`, done: `Found ${short(pattern, 40)}` } : { doing: 'Finding files', done: 'Found files' }
    case 'ls':
      return { doing: `Listing ${file ?? 'the folder'}`, done: `Listed ${file ?? 'the folder'}` }
    default: {
      // Another MCP server's tool, as pi names it: mcp__frames__get_frame is "Frames: Get frame".
      const mcp = /^mcp__(.+?)__(.+)$/.exec(tool)
      const name = mcp ? `${humanize(mcp[1])}: ${humanize(mcp[2])}` : humanize(tool)
      return { doing: name, done: name }
    }
  }
}

/** The step's title: in the present while it runs, else in the past. */
export function stepTitle(tool: string, input: unknown, running: boolean): string {
  const w = wordsOf(tool, input)
  return running ? w.doing : w.done
}

/** Pi's reasoning as a step. */
export function thinkingTitle(running: boolean): string {
  return running ? 'Thinking' : 'Thought'
}

/**
 * What pi says it is thinking about: the last heading of its reasoning, when
 * the model writes them (a line that is only **bold**).
 */
export function thinkingTopic(text: string): string | undefined {
  const heads = [...text.matchAll(/^\s*\*\*([^*\n]+)\*\*\s*$/gm)]
  return heads.at(-1)?.[1].trim() || undefined
}

/** What a run's stage is doing, under its title in the live box. */
const STAGE_CAPTIONS: Record<string, string> = {
  queued: 'Waiting to start',
  waiting: 'Waiting for room',
  starting: 'Starting',
  pulling: 'Downloading the image',
  installing: 'Installing packages',
  running: 'Running',
}

/** The kind of work a running step is, under its title in the live box. */
export function stepCaption(tool: string, input?: unknown): string {
  switch (tool) {
    case STAGE_TOOL:
      return STAGE_CAPTIONS[str(input, 'stage') ?? ''] ?? 'Starting'

    case 'read':
      return 'Reading a file'
    case 'write':
    case 'edit':
      return 'Writing code'
    case 'bash':
      return 'Running a command'
    case 'grep':
    case 'find':
    case 'ls':
      return 'Looking through files'
    default:
      return 'Using a tool'
  }
}

/** Where a step is. A step whose reply stopped before it finished is stopped. */
export type StepState = 'running' | 'done' | 'failed' | 'blocked' | 'waiting' | 'declined' | 'stopped'

/** A step's state as a screen reader hears it after the title. */
export const STATE_SAID: Record<StepState, string> = {
  running: 'running',
  done: 'done',
  failed: 'failed',
  blocked: 'blocked',
  waiting: 'waiting for you',
  declined: 'declined',
  stopped: 'stopped',
}

/** A step's state as its line shows it. Running and done show in the title's tense alone. */
export const STATE_SHOWN: Partial<Record<StepState, string>> = {
  failed: 'Failed',
  blocked: 'Blocked',
  waiting: 'Waiting for you',
  declined: 'Declined',
  stopped: 'Stopped',
}

/** The header of a reply's steps while the reply is written. */
export const WORKING = 'Working…'

/** How long a reply's steps took, for their header once the reply is done: "Worked for 1m 25s". */
export function workedFor(ms: number): string {
  const s = Math.max(1, Math.round(ms / 1000))
  const m = Math.floor(s / 60)
  return `Worked for ${m > 0 ? `${m}m ` : ''}${s % 60}s`
}

/** The header of a reply's steps while pi waits for the person to decide a held change. */
export const WAITING = 'Waiting for you…'

/** A file a step read, wrote or edited, for the inline viewer. */
export interface StepFile {
  path: string
  name: string
  contents: string
}

/** The text pi's edit puts in: one edit's, or each of several with a gap between. */
function edited(input: unknown): string | undefined {
  const one = str(input, 'newText')
  if (one) return one
  const edits = (input as { edits?: unknown } | undefined)?.edits
  if (!Array.isArray(edits)) return undefined
  const texts = edits.flatMap((e) => str(e, 'newText') ?? [])
  return texts.length ? texts.join('\n⋯\n') : undefined
}

/**
 * The file of a read, write or edit step: what was read, what is written,
 * or the text an edit puts in. Undefined for any other step, and while there
 * is nothing to show yet.
 */
export function stepFile(tool: string, input: unknown, output: unknown): StepFile | undefined {
  const path = str(input, 'path')
  if (!path) return undefined
  let contents: string | undefined
  if (tool === 'write') contents = str(input, 'content')
  else if (tool === 'edit') contents = edited(input)
  else if (tool === 'read') contents = typeof output === 'string' && output ? output : undefined
  return contents === undefined ? undefined : { path, name: base(path), contents }
}

const count = (n: number, one: string, many: string) => (n === 1 ? one : `${n} ${many}`)

/** The kinds of step that fold into one line when pi does several in a row. */
export type GroupKind = 'read' | 'write' | 'edit' | 'run' | 'look'

const GROUPS: Record<GroupKind, { tools: string[]; doing: (n: number) => string; done: (n: number) => string }> = {
  read: { tools: ['read'], doing: (n) => `Reading ${n} files`, done: (n) => `Read ${n} files` },
  write: { tools: ['write'], doing: (n) => `Writing ${n} files`, done: (n) => `Wrote ${n} files` },
  edit: { tools: ['edit'], doing: (n) => `Editing ${n} files`, done: (n) => `Edited ${n} files` },
  run: { tools: ['bash'], doing: (n) => `Running ${n} commands`, done: (n) => `Ran ${n} commands` },
  look: { tools: ['grep', 'find', 'ls'], doing: () => 'Looking through files', done: () => 'Looked through files' },
}

/** The group a tool's steps fold into, or undefined for a step that always has its own line. */
export function groupKind(tool: string): GroupKind | undefined {
  return (Object.keys(GROUPS) as GroupKind[]).find((k) => GROUPS[k].tools.includes(tool))
}

/** The line of several steps of one kind in a row: "Wrote 3 files", in the present while one runs. */
export function groupTitle(kind: GroupKind, n: number, running: boolean): string {
  return running ? GROUPS[kind].doing(n) : GROUPS[kind].done(n)
}

/** How many steps of a group failed, as its line shows it. */
export function failedShown(n: number): string | undefined {
  return n > 0 ? `${n} failed` : undefined
}

const LANGUAGES: Record<string, string> = {
  python: 'Python', markdown: 'Markdown', json: 'JSON', yaml: 'YAML', javascript: 'JavaScript', jsx: 'JSX',
  typescript: 'TypeScript', tsx: 'TSX', html: 'HTML', css: 'CSS', sql: 'SQL', shell: 'Shell',
}

/**
 * What a file card says after the name: "TypeScript · 19 lines". The language
 * is the highlighter's (files/fileKind languageOf). An edit shows only part
 * of its file, so it has no line count.
 */
export function fileMeta(language: string, contents: string, whole: boolean): string {
  const lines = contents.replace(/\n$/, '').split('\n').length
  return [LANGUAGES[language], whole ? count(lines, '1 line', 'lines') : undefined].filter(Boolean).join(' · ')
}

/** What a group of steps did, by the kind of step. */
const DID: [kind: string, tools: string[], say: (n: number) => string][] = [
  ['think', [], () => 'thought'],
  ['read', ['read'], (n) => `read ${count(n, 'a file', 'files')}`],
  ['write', ['write'], (n) => `wrote ${count(n, 'a file', 'files')}`],
  ['edit', ['edit'], (n) => `edited ${count(n, 'a file', 'files')}`],
  ['run', ['bash'], (n) => `ran ${count(n, 'a command', 'commands')}`],
  ['look', ['grep', 'find', 'ls'], () => 'looked through files'],
  ['tool', [], (n) => `used ${count(n, 'a tool', 'tools')}`],
]

/**
 * What a finished reply did, for the header of its steps: "Thought, read 2
 * files and ran a command". Each step is its tool's name, or undefined for
 * reasoning. More than three kinds of work is a count of the steps.
 */
export function workSummary(steps: (string | undefined)[]): string {
  const counts = new Map<string, number>()
  for (const tool of steps) {
    const kind = tool === undefined ? 'think' : (DID.find(([, tools]) => tools.includes(tool))?.[0] ?? 'tool')
    counts.set(kind, (counts.get(kind) ?? 0) + 1)
  }
  if (counts.size > 3) return `Worked through ${steps.length} steps`
  const said = [...counts].map(([kind, n]) => DID.find(([k]) => k === kind)![2](n))
  const text = said.length > 1 ? `${said.slice(0, -1).join(', ')} and ${said.at(-1)}` : (said[0] ?? 'Worked')
  return text[0].toUpperCase() + text.slice(1)
}
