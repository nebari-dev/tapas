import { describe, expect, it } from 'vitest'
import { groupModels, modelNames } from './modelNames'

const nameOf = (model: string) => modelNames([model]).get(model)

describe('modelNames', () => {
  it.each([
    ['anthropic/claude-sonnet-5.5', 'Sonnet 5.5'],
    ['claude-opus-5-5', 'Opus 5.5'],
    ['claude-sonnet-5', 'Sonnet 5'],
    ['claude-sonnet-4-20250514', 'Sonnet 4'],
    ['openai/gpt-6.1-sol', 'GPT-6.1 Sol'],
    ['openai/gpt-oss-120b', 'GPT-OSS 120B'],
    ['o3-mini', 'o3 Mini'],
    ['google/gemini-4-argon', 'Gemini 4 Argon'],
    ['moonshotai/kimi-k3.1-pro', 'Kimi K3.1 Pro'],
    ['deepseek-ai/DeepSeek-V4.1-Flash', 'DeepSeek V4.1 Flash'],
    ['Qwen/Qwen3.7-Max', 'Qwen3.7 Max'],
    ['minimaxai/minimax-m2.7', 'MiniMax M2.7'],
    ['mistral-large-latest', 'Mistral Large'],
  ])('names %s %s', (model, name) => {
    expect(nameOf(model)).toBe(name)
  })

  it('leaves a name it does not know the maker of as the admin wrote it', () => {
    expect(nameOf('local/team-coder')).toBe('team-coder')
    expect(nameOf('my-own-model')).toBe('my-own-model')
  })

  it('keeps the ids of models that would share a name, so they can be told apart', () => {
    const models = ['claude-sonnet-5', 'anthropic/claude-sonnet-5', 'openai/gpt-5.5']
    expect([...modelNames(models).values()]).toEqual(['claude-sonnet-5', 'anthropic/claude-sonnet-5', 'GPT-5.5'])
  })
})

describe('groupModels', () => {
  it('groups by who makes the model, in the order the models come', () => {
    expect(groupModels(['openai/gpt-5.5', 'claude-opus-5', 'gpt-6-sol', 'local/coder', 'mine'])).toEqual([
      { label: 'OpenAI', models: ['openai/gpt-5.5', 'gpt-6-sol'] },
      { label: 'Anthropic', models: ['claude-opus-5'] },
      { label: 'local', models: ['local/coder'] },
      { label: 'Other', models: ['mine'] },
    ])
  })
})
