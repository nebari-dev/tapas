import { describe, expect, it } from 'vitest'
import { allCommands, CHAT_COMMANDS, chatCommands, matchCommands, matchModels, menuQuery, outcomeOf, reportedReply, type CommandContext, type SlashCommand } from './commands'

const full: CommandContext = { open: true, conversation: 'c-1', models: ['anthropic/claude-sonnet', 'openai/gpt-5'], memory: true, gaps: true }
const bare: CommandContext = { open: false, models: ['one/model'], memory: false, gaps: false }
const names = (cs: SlashCommand[]) => cs.map((c) => c.name)

describe('the commands the menu lists', () => {
  it("lists the chat's own that apply now", () => {
    expect(names(chatCommands(full))).toEqual(['new', 'clear', 'compact', 'model', 'name', 'remember', 'report'])
    // No conversation, one model, memory off.
    expect(names(chatCommands(bare))).toEqual(['new', 'clear'])
  })

  it("adds pi's after them, never a name the chat has or a javo- command", () => {
    const pi: SlashCommand[] = [
      { name: 'fix-tests', description: '', source: 'prompt' },
      { name: 'compact', description: 'a template that shadows it', source: 'prompt' },
      { name: 'javo-connectors-off', description: '', source: 'extension' },
    ]
    expect(names(allCommands(full, pi))).toEqual([...names(CHAT_COMMANDS), 'fix-tests'])
  })

  it('finds /clear by what is typed, names that start with it first', () => {
    expect(names(matchCommands(CHAT_COMMANDS, 'cl'))).toEqual(['clear'])
    expect(names(matchCommands(CHAT_COMMANDS, 'm'))).toEqual(['model', 'compact', 'name', 'remember'])
    expect(names(matchCommands(CHAT_COMMANDS, ''))).toEqual(names(CHAT_COMMANDS))
  })

  it("finds a model by its name with or without the provider's", () => {
    expect(matchModels(full.models, 'gpt')).toEqual(['openai/gpt-5'])
    expect(matchModels(full.models, 'anthropic')).toEqual(['anthropic/claude-sonnet'])
    expect(matchModels(full.models, '')).toEqual(full.models)
  })
})

describe('what the menu shows for the text', () => {
  it('shows commands while the first word is typed', () => {
    expect(menuQuery('/', full)).toEqual({ kind: 'commands', query: '' })
    expect(menuQuery('/com', full)).toEqual({ kind: 'commands', query: 'com' })
    expect(menuQuery('/compact focus', full)).toBeUndefined()
    expect(menuQuery('hello /new', full)).toBeUndefined()
  })

  it('shows models after /model, where there are models to pick', () => {
    expect(menuQuery('/model ', full)).toEqual({ kind: 'models', query: '' })
    expect(menuQuery('/model gp', full)).toEqual({ kind: 'models', query: 'gp' })
    expect(menuQuery('/model gp', bare)).toBeUndefined()
  })
})

describe('what sending a command does', () => {
  it('starts a new chat for /new and /clear', () => {
    expect(outcomeOf('/new', full)).toMatchObject({ newChat: true })
    expect(outcomeOf('/clear', bare)).toMatchObject({ newChat: true })
  })

  it('picks a model by its full or short name', () => {
    expect(outcomeOf('/model gpt-5', full)).toEqual({ note: 'openai/gpt-5 answers from your next message.', model: 'openai/gpt-5' })
    expect(outcomeOf('/model Anthropic/Claude-Sonnet', full)).toMatchObject({ model: 'anthropic/claude-sonnet' })
    expect(outcomeOf('/model nope', full)).toMatchObject({ keep: true })
    expect(outcomeOf('/model', full)).toMatchObject({ keep: true })
    expect(outcomeOf('/model gpt-5', bare)).not.toHaveProperty('model')
  })

  it('saves a memory the way the gateway does, where memory is on', () => {
    expect(outcomeOf('/remember  I prefer metric units ', full)).toEqual({ send: 'remember: I prefer metric units' })
    expect(outcomeOf('/remember', full)).toMatchObject({ keep: true })
    expect(outcomeOf('/remember metric', bare)).toMatchObject({ keep: true })
  })

  it('keeps a /remember longer than a memory can be, and says how long it is', () => {
    expect(outcomeOf(`/remember ${'x'.repeat(1000)}`, full)).toEqual({ send: `remember: ${'x'.repeat(1000)}` })
    expect(outcomeOf(`/remember ${'x'.repeat(1240)}`, full)).toEqual({
      note: 'A memory holds at most 1,000 characters, and this has 1,240. Shorten it to save it.',
      keep: true,
    })
  })

  it('sends /compact and /name to the chat app, in a conversation', () => {
    expect(outcomeOf('/compact keep the plan', full)).toEqual({ send: '/compact keep the plan' })
    expect(outcomeOf('/name Launch plan', full)).toEqual({ send: '/name Launch plan' })
    expect(outcomeOf('/name', full)).toMatchObject({ keep: true })
    expect(outcomeOf('/compact', bare)).toMatchObject({ keep: true })
  })

  it("sends pi's commands and any other text as typed", () => {
    expect(outcomeOf('/frame Roadmap', full)).toEqual({ send: '/frame Roadmap' })
    expect(outcomeOf('/usr/bin is missing', full)).toEqual({ send: '/usr/bin is missing' })
    expect(outcomeOf('hello', full)).toEqual({ send: 'hello' })
  })
})

describe('/report', () => {
  it('asks the agent to draft a report with this conversation attached, for the person to approve', () => {
    expect(outcomeOf('/report  the sales chart stays empty ', full)).toEqual({
      send: 'Report a gap: the sales chart stays empty\n\nAttach this chat (c-1).\n\nFile it only with report_gap, for me to approve on its card. Never post it anywhere else: no GitHub issue, no Slack message, no other tool.',
    })
  })

  it('works before a conversation exists, attaching none', () => {
    expect(outcomeOf('/report I need PDF export', { ...full, open: false, conversation: undefined })).toEqual({
      send: 'Report a gap: I need PDF export\n\nFile it only with report_gap, for me to approve on its card. Never post it anywhere else: no GitHub issue, no Slack message, no other tool.',
    })
  })

  it('sends what is written about a reply as the report, naming the reply', () => {
    const reply = { id: 'a1', starts: 'Here is the sales chart.' }
    const report =
      'Report a gap: the chart is empty\n\nIt is about your reply that starts "Here is the sales chart." (a1).\n\nAttach this chat (c-1).\n\nFile it only with report_gap, for me to approve on its card. Never post it anywhere else: no GitHub issue, no Slack message, no other tool.'
    expect(outcomeOf('the chart is empty', { ...full, reply })).toEqual({ send: report })
    expect(outcomeOf('/report the chart is empty', { ...full, reply })).toEqual({ send: report })
    // A path is part of the report; the chat's own commands still run.
    expect(outcomeOf('/usr/bin is missing', { ...full, reply })).toEqual({ send: expect.stringMatching(/^Report a gap: \/usr\/bin is missing\n/) })
    expect(outcomeOf('/model gpt-5', { ...full, reply })).toMatchObject({ model: 'openai/gpt-5' })
    expect(outcomeOf('the chart is empty', { ...full, gaps: false, reply })).toMatchObject({ keep: true })
  })

  it('names a reply by its first line, cut when it is long', () => {
    expect(reportedReply('a1', '\n  It failed.\n\nMore about it.')).toEqual({ id: 'a1', starts: 'It failed.' })
    expect(reportedReply('a1', 'x'.repeat(100)).starts).toBe(`${'x'.repeat(80)}...`)
  })

  it('asks what to report when nothing follows it, and is not offered while Report a gap is off', () => {
    expect(outcomeOf('/report', full)).toMatchObject({ keep: true })
    expect(outcomeOf('/report broken', bare)).toMatchObject({ keep: true })
  })
})
