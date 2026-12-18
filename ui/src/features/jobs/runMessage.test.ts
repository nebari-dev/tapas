import type { DynamicToolUIPart } from 'ai'
import { describe, expect, it } from 'vitest'
import { MORNING_COMMAND, MORNING_LOG, morningActivity, morningGoing } from './runFixtures'
import { STAGE_TOOL } from '../chat/steps'
import { noteOf } from '../chat/ToolCall'
import { runMessage } from './runMessage'

const tools = (parts: ReturnType<typeof runMessage>['message']['parts']) => parts.filter((p): p is DynamicToolUIPart => p.type === 'dynamic-tool')

describe('a run as a chat reply', () => {
  it('says where the time went, then the command with its output, then each call in order, then how it ended', () => {
    const { message, took } = runMessage({ activity: morningActivity, command: MORNING_COMMAND, log: MORNING_LOG })
    const steps = tools(message.parts)
    expect(steps.map((p) => (p.toolName === STAGE_TOOL ? (p.input as { text: string }).text : p.toolName))).toEqual([
      'You asked for this run',
      'Tapas started the run',
      'Waiting for a machine with enough memory',
      'Placed on a machine',
      'Downloaded the image ghcr.io/example/jobs-python:1.4 in 12.3s',
      'Prepared the run',
      'Installed the packages',
      'bash',
      'mcp__tapas__github__search_pull_requests',
      'mcp__tapas__github__search_pull_requests',
      'mcp__tapas__google-gmail__send_message',
    ])
    expect(steps.map((p) => noteOf(p))).toEqual(['2s', undefined, '18s', undefined, '12s', '2s', '1m 17s', '46s', 'query is:open review-requested:@me', 'query is:open author:@me', 'to alice@example.com · subject Morning PR summary'])
    expect(steps.every((p) => p.state === 'output-available')).toBe(true)

    const command = steps[7]
    expect(command.input).toEqual({ command: MORNING_COMMAND })
    expect(command.output).toEqual({ content: [{ type: 'text', text: MORNING_LOG }] })
    const mail = steps[10]
    expect(mail.input).toEqual({ to: 'alice@example.com', subject: 'Morning PR summary' })
    expect(mail.output).toEqual({ content: [{ type: 'text', text: 'Allowed: Mail goes only to you' }] })

    const end = message.parts.at(-1)
    expect(end).toEqual({ type: 'text', state: 'done', text: 'Finished in 2m 43s.\n\n```text\nreview requests: 39, own PRs: 84, sent: True\n```' })
    expect(took).toBe(163_000)
  })

  it('shows a run that goes as working: its command streams its output so far, and nothing says how it ended', () => {
    const { message, took } = runMessage({ activity: morningGoing, command: MORNING_COMMAND, log: 'review requests: 39\n' })
    const steps = tools(message.parts)
    const command = steps.find((p) => p.toolName === 'bash')!
    expect(command.state).toBe('output-available')
    expect(command.state === 'output-available' && command.preliminary).toBe(true)
    expect(command.output).toEqual({ content: [{ type: 'text', text: 'review requests: 39\n' }] })
    expect(message.parts.some((p) => p.type === 'text')).toBe(false)
    expect(took).toBeUndefined()
  })

  it('says why a failed run failed in its own words, as text, before its output', () => {
    const steps = morningActivity.steps!.slice(0, -1)
    const failed = { ...morningActivity, steps: [...steps, { id: 'ended', kind: 'stage' as const, stage: 'failed' as const, at: steps.at(-1)!.at, text: 'Failed in 2m 43s: The command failed', detail: 'exit 2: <b>```</b>', problem: true }] }
    const { message } = runMessage({ activity: failed, command: MORNING_COMMAND, log: 'boom\n' })
    expect(message.parts.at(-1)).toEqual({ type: 'text', state: 'done', text: 'Failed in 2m 43s: The command failed.\n\n````text\nexit 2: <b>```</b>\n````\n\n```text\nboom\n```' })
  })

  it('shows a refused call as blocked, with the words it was answered with', () => {
    const refused = {
      ...morningActivity.steps![10],
      id: 'call/3',
      problem: true,
      call: { ...morningActivity.steps![10].call!, allowed: false, outcome: 'denied_job_policy', rule: "Mail goes only to the job's owner.", asked: [{ name: 'to', value: 'bob@example.com' }] },
    }
    const { message } = runMessage({ activity: { ...morningActivity, steps: [...morningActivity.steps!.slice(0, -1), refused, morningActivity.steps!.at(-1)!] }, command: MORNING_COMMAND, log: '' })
    const step = tools(message.parts).at(-1)!
    expect(step.state).toBe('output-error')
    expect(step.errorText).toBe("Mail goes only to the job's owner.")
    expect(step.toolMetadata).toMatchObject({ tapas: { kind: 'denied', message: "Mail goes only to the job's owner." } })
  })

  it('puts an agent step after the command, as the chat shows its reply', () => {
    const agent = [
      { id: 's0-m0', role: 'user' as const, parts: [{ type: 'text', text: 'Summarise my PRs' }] },
      { id: 's0-m1', role: 'assistant' as const, parts: [{ type: 'step-start' }, { type: 'dynamic-tool', toolCallId: 's0-m1-1-t1', toolName: 'bash', state: 'output-available', input: { command: 'gh pr list' }, output: { content: [] } }, { type: 'text', text: 'One open PR.', state: 'done' }] },
    ]
    const { message } = runMessage({ activity: morningActivity, command: 'pi -p "Summarise my PRs"', log: '', agent })
    const names = tools(message.parts).map((p) => p.toolCallId)
    expect(names.indexOf('s0-m1-1-t1')).toBe(names.indexOf(`${morningActivity.run.id}-command`) + 1)
    expect(message.parts.filter((p) => p.type === 'text').map((p) => (p as { text: string }).text)).toEqual(['One open PR.', 'Finished in 2m 43s.'])
  })
})
