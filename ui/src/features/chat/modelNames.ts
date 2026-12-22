// How the composer shows the models: by a name a person reads (Sonnet 5.5,
// not anthropic/claude-sonnet-5.5), under who makes them. The gateway sends
// ids only, so the names are read from the ids.
import { modelProvider, type Provider } from '../../components/ModelLogo'

const PROVIDER_NAMES: Record<Provider, string> = {
  anthropic: 'Anthropic',
  openai: 'OpenAI',
  google: 'Google',
  moonshotai: 'Moonshot AI',
  xai: 'xAI',
  deepseek: 'DeepSeek',
  mistral: 'Mistral AI',
  meta: 'Meta',
  qwen: 'Qwen',
  minimax: 'MiniMax',
}

// Words that capitalizing the first letter gets wrong.
const WORDS: Record<string, string> = { gpt: 'GPT', chatgpt: 'ChatGPT', oss: 'OSS', deepseek: 'DeepSeek', minimax: 'MiniMax' }

function word(w: string): string {
  if (WORDS[w.toLowerCase()]) return WORDS[w.toLowerCase()]
  // OpenAI writes o3 in lower case; a size (120b) is written 120B.
  if (/^o\d/.test(w)) return w
  if (/^\d+b$/.test(w)) return w.toUpperCase()
  return w.charAt(0).toUpperCase() + w.slice(1)
}

function displayName(model: string): string {
  const id = model.slice(model.lastIndexOf('/') + 1)
  const provider = modelProvider(model)
  // An admin's own name for a model says what they meant it to.
  if (!provider) return id
  let name = id.replace(/[-@]\d{8}$/, '').replace(/-latest$/, '')
  // Anthropic's API writes 5.5 as 5-5, and its logo and heading already say Claude.
  if (provider === 'anthropic') name = name.replace(/^claude-/, '').replace(/(\d)-(\d)/g, '$1.$2')
  return name.split('-').filter(Boolean).map(word).join(' ').replace(/^GPT /, 'GPT-') || id
}

/** Each model's display name, by id. Models that would share one keep their ids. */
export function modelNames(models: string[]): Map<string, string> {
  const names = models.map(displayName)
  return new Map(models.map((m, i) => [m, names.indexOf(names[i]) === names.lastIndexOf(names[i]) ? names[i] : m]))
}

/** The models under who makes them, both in the order they come. A maker not known here goes by the id's prefix. */
export function groupModels(models: string[]): { label: string; models: string[] }[] {
  const groups = new Map<string, string[]>()
  for (const m of models) {
    const provider = modelProvider(m)
    const label = provider ? PROVIDER_NAMES[provider] : m.split('/').at(-2) || 'Other'
    groups.set(label, [...(groups.get(label) ?? []), m])
  }
  return [...groups].map(([label, models]) => ({ label, models }))
}
