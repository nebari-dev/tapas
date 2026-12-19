import { describe, expect, it } from 'vitest'
import type { UIMessage } from 'ai'
import { timingOf, timingSteps } from './timing'

const reply = (metadata: unknown): UIMessage => ({ id: 'a1', role: 'assistant', parts: [], metadata }) as UIMessage

describe('a reply’s timing', () => {
  it('is read from the reply’s metadata, numbers only', () => {
    expect(timingOf(reply({ model: 'm', timing: { started: true, app: 3, chatApp: 3200, pi: 3000, setup: 150, prompt: 40, model: 900, planted: 'x' } }))).toEqual({
      started: true,
      app: 3,
      chatApp: 3200,
      pi: 3000,
      setup: 150,
      prompt: 40,
      model: 900,
    })
    expect(timingOf(reply({ model: 'm' }))).toBeUndefined()
    expect(timingOf(reply(undefined))).toBeUndefined()
  })

  it('says each step before the first output, and what the steps do not account for', () => {
    const steps = timingSteps({ started: true, app: 3, chatApp: 3200, pi: 3000, setup: 150, prompt: 40, model: 900 }, { firstChunk: 3300, firstOutput: 4400 })
    expect(steps).toEqual([
      { label: 'First output, from pressing Send', value: '4.4 s' },
      { label: 'Finding your chat app', value: '3 ms' },
      { label: 'Starting pi', value: '3.0 s' },
      { label: 'Setting the model and connectors', value: '150 ms' },
      { label: 'Pi taking the message', value: '40 ms' },
      { label: 'The model’s first output', value: '900 ms' },
      { label: 'Network and the rest', value: '297 ms' },
    ])
  })

  it('says pi was reached, not started, when it ran already, and leaves out what was not measured', () => {
    const steps = timingSteps({ pi: 2, setup: 1, prompt: 5, model: -1 }, undefined)
    expect(steps).toEqual([
      { label: 'Reaching pi', value: '2 ms' },
      { label: 'Setting the model and connectors', value: '1 ms' },
      { label: 'Pi taking the message', value: '5 ms' },
      { label: 'The model’s first output', value: 'none' },
    ])
  })
})
