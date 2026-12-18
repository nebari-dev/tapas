import { describe, expect, it } from 'vitest'
import { allCommands, CHAT_COMMANDS, chatCommands, matchCommands, matchModels, menuQuery, outcomeOf, type CommandContext, type SlashCommand } from './commands'

const full: CommandContext = { open: true, models: ['anthropic/claude-sonnet', 'openai/gpt-5'], memory: true, timing: false }
const bare: CommandContext = { open: false, models: ['one/model'], memory: false, timing: false }
const names = (cs: SlashCommand[]) => cs.map((c) => c.name)

describe('the commands the menu lists', () => {
  it("lists the chat's own that apply now", () => {
    expect(names(chatCommands(full))).toEqual(['new', 'clear', 'compact', 'model', 'name', 'remember', 'timing'])
    // No conversation, one model, memory off.
    expect(names(chatCommands(bare))).toEqual(['new', 'clear', 'timing'])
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
    expect(names(matchCommands(CHAT_COMMANDS, 'm'))).toEqual(['model', 'compact', 'name', 'remember', 'timing'])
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

describe('/timing', () => {
  it('turns the timing under replies on and off, in this browser', () => {
    expect(outcomeOf('/timing', full)).toEqual({ note: 'Each reply now says how long it took to start, under it. Type /timing again to hide it.', timing: true })
    expect(outcomeOf('/timing', { ...full, timing: true })).toEqual({ note: 'Replies no longer say how long they took to start.', timing: false })
    expect(outcomeOf('/timing on', { ...full, timing: true })).toMatchObject({ timing: true })
    expect(outcomeOf('/TIMING off', full)).toMatchObject({ timing: false })
    expect(outcomeOf('/timing later', full)).toEqual({ note: 'Type /timing, /timing on or /timing off.', keep: true })
  })
})
