import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AI_PROVIDERS } from '../features/settings/admin/aiProviders'
import { ModelLogo, modelProvider, PROVIDER_TINTS } from './ModelLogo'

// Every model id Settings > AI offers, across its providers.
const OFFERED = [...new Set(AI_PROVIDERS.flatMap((p) => p.models))]

describe('modelProvider', () => {
  it.each([
    ['anthropic/claude-opus-5.5', 'anthropic'],
    ['moonshotai/kimi-k3', 'moonshotai'],
    ['openai/gpt-6.1-sol', 'openai'],
    ['google/gemini-4-argon', 'google'],
    ['x-ai/grok-4.7', 'xai'],
    ['deepseek-ai/DeepSeek-V4-Pro-0813', 'deepseek'],
    ['Qwen/Qwen3.7-Max', 'qwen'],
    ['MiniMaxAI/MiniMax-M3', 'minimax'],
    ['meta-models/muse-spark-open', 'meta'],
    ['mistralai/mistral-large', 'mistral'],
  ])('reads the provider of %s from its prefix', (model, provider) => {
    expect(modelProvider(model)).toBe(provider)
  })

  it('reads the model maker of an id with a gateway before it', () => {
    expect(modelProvider('openrouter/anthropic/claude-opus-5.5')).toBe('anthropic')
  })

  it.each([
    ['claude-opus-5-5', 'anthropic'],
    ['gpt-6.1-sol', 'openai'],
    ['gemini-3.8-flash', 'google'],
    ['mistral-large-latest', 'mistral'],
    ['deepseek-flash', 'deepseek'],
    ['grok-4.7', 'xai'],
    ['llama-3.3-70b-versatile', 'meta'],
  ])('reads the provider of %s, which has no prefix, from its name', (model, provider) => {
    expect(modelProvider(model)).toBe(provider)
  })

  it.each(['', 'vendor/m1', 'my-own-model', 'admin/default'])('knows no provider for %j', (model) => {
    expect(modelProvider(model)).toBeUndefined()
  })
})

describe('ModelLogo', () => {
  it('reads the models Settings > AI offers', () => {
    expect(OFFERED).toContain('anthropic/claude-opus-5.5')
    expect(OFFERED.length).toBeGreaterThanOrEqual(40)
  })

  it.each(OFFERED)('draws the provider logo for %s', (model) => {
    const { container } = render(<ModelLogo model={model} />)
    expect(container.querySelector('svg.lucide')).toBeNull()
    expect(container.querySelector('.mark')).not.toBeNull()
  })

  it.each(['', 'vendor/m1', 'my-own-model'])('draws a neutral icon, and no image, for a provider it does not know (%j)', (model) => {
    const { container } = render(<ModelLogo model={model} />)
    expect(container.querySelector('svg.lucide-cpu')).not.toBeNull()
    expect(container.querySelector('img')).toBeNull()
  })

  it('is left out of what a screen reader says, since the model id is beside it', () => {
    const { container } = render(<ModelLogo model="anthropic/claude-opus-5.5" />)
    expect(container.firstElementChild?.getAttribute('aria-hidden')).toBe('true')
  })
})

// WCAG 1.4.11 asks 3:1 of a graphic against what is behind it.
describe('provider logo colors', () => {
  const luminance = (hex: string) => {
    const [r, g, b] = [1, 3, 5].map((i) => {
      const v = parseInt(hex.slice(i, i + 2), 16) / 255
      return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
    })
    return 0.2126 * r + 0.7152 * g + 0.0722 * b
  }
  const contrast = (a: string, b: string) => {
    const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
    return (hi + 0.05) / (lo + 0.05)
  }
  // The lightest surface a logo sits on, and the lightest dark one (the composer's menu).
  const SURFACES = ['#ffffff', '#262931']

  it.each(Object.entries(PROVIDER_TINTS).filter(([, tint]) => tint.startsWith('#')))('%s is legible in light and dark mode', (_, tint) => {
    for (const surface of SURFACES) expect(contrast(tint, surface)).toBeGreaterThanOrEqual(3)
  })
})
