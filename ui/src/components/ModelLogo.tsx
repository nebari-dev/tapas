import { Cpu } from 'lucide-react'
import claude from '../assets/logos/claude.svg'
import deepseek from '../assets/logos/deepseek.svg'
import gemini from '../assets/logos/googlegemini.svg'
import grok from '../assets/logos/grok.svg'
import meta from '../assets/logos/meta.svg'
import minimax from '../assets/logos/minimax.svg'
import mistral from '../assets/logos/mistralai.svg'
import moonshot from '../assets/logos/moonshotai.svg'
import openai from '../assets/logos/openai.svg'
import qwen from '../assets/logos/qwen.svg'
import { Mark, type Logo } from './KindLogo'

// The color each provider's mark is drawn in. A brand color is used where it
// stands out on both a light and a dark surface (ModelLogo.test.tsx checks);
// a mark whose own color is black, or too dark for dark mode, takes the text color.
export const PROVIDER_TINTS = {
  anthropic: '#d97757',
  openai: 'var(--text)',
  google: '#8e75b2',
  moonshotai: 'var(--text)',
  xai: 'var(--text)',
  deepseek: '#5786fe',
  mistral: '#fa520f',
  meta: 'var(--text)',
  qwen: 'var(--text)',
  minimax: '#e73562',
} as const

export type Provider = keyof typeof PROVIDER_TINTS

// Provider marks vendored from pinned sources; ui/LOGOS.md records each one.
const SOURCES: Record<Provider, string> = {
  // Anthropic's models go by Claude's mark, not the company's.
  anthropic: claude,
  openai,
  google: gemini,
  moonshotai: moonshot,
  xai: grok,
  deepseek,
  mistral,
  meta,
  qwen,
  minimax,
}

// The prefixes model ids carry for each provider: OpenRouter's, Together's and Groq's spellings.
const PREFIXES: Record<string, Provider> = {
  anthropic: 'anthropic',
  openai: 'openai',
  google: 'google',
  moonshotai: 'moonshotai',
  moonshot: 'moonshotai',
  'x-ai': 'xai',
  xai: 'xai',
  deepseek: 'deepseek',
  'deepseek-ai': 'deepseek',
  mistralai: 'mistral',
  mistral: 'mistral',
  meta: 'meta',
  'meta-llama': 'meta',
  'meta-models': 'meta',
  qwen: 'qwen',
  alibaba: 'qwen',
  minimax: 'minimax',
  minimaxai: 'minimax',
}

// A provider's own API lists its models with no prefix (claude-opus-5-5): the name's first word says whose it is.
const FAMILIES: [RegExp, Provider][] = [
  [/^claude\b/, 'anthropic'],
  [/^(gpt|chatgpt|o\d)\b/, 'openai'],
  [/^(gemini|gemma)\b/, 'google'],
  [/^(kimi|moonshot)\b/, 'moonshotai'],
  [/^grok\b/, 'xai'],
  [/^deepseek\b/, 'deepseek'],
  [/^(mistral|codestral|devstral|magistral|ministral|pixtral)\b/, 'mistral'],
  [/^(llama|muse)\b/, 'meta'],
  [/^qwen/, 'qwen'],
  [/^minimax\b/, 'minimax'],
]

/**
 * Who makes a model, read from its id: the prefix before the name
 * (anthropic/claude-opus-5.5), or the name itself where there is none
 * (claude-opus-5-5). Undefined for a provider with no logo here.
 */
export function modelProvider(model: string): Provider | undefined {
  const parts = model.trim().toLowerCase().split('/')
  const name = parts.pop() ?? ''
  // Nearest the name first: in openrouter/anthropic/claude, Anthropic makes the model.
  for (const prefix of parts.reverse()) {
    const p = PREFIXES[prefix]
    if (p) return p
  }
  if (parts.length > 0) return undefined
  return FAMILIES.find(([re]) => re.test(name))?.[1]
}

/** A model's mark, at icon size: its provider's logo, or a neutral chip icon for a provider with none here. */
export function ModelLogo({ model }: { model: string }) {
  const provider = modelProvider(model)
  const logo: Logo | undefined = provider && { src: SOURCES[provider], tint: PROVIDER_TINTS[provider] }
  return <Mark logo={logo} icon={Cpu} inline />
}

/** A model's id, or its display name with the id as the tooltip, with its provider's mark before it, on one line. */
export function ModelLabel({ model, name }: { model: string; name?: string }) {
  return (
    <span className="model-label" title={name && model}>
      <ModelLogo model={model} />
      {name ?? model}
    </span>
  )
}
