// The AI provider's refusals, which pi passes on as one string: an HTTP
// status, then the provider's JSON answer, such as `402: {"message": ...}`.

export interface ProviderFailure {
  /** What went wrong, in a sentence. */
  text: string
  /** What the person can do about it, when the refusal says enough to know. */
  hint?: string
  /** A new chat may get past it: this conversation is what is too long. */
  newChat?: true
  /** The error as it came, for whoever runs the provider's account. */
  details: string
}

interface Body {
  message?: unknown
  code?: unknown
}

/** The provider's answer inside an error: what was said before it, its status and its message. */
function parse(message: string): { lead: string; status: number; said: string } | undefined {
  const at = message.indexOf('{')
  if (at < 0) return undefined
  let body: Body
  try {
    const all = JSON.parse(message.slice(at)) as Body & { error?: Body | null }
    body = typeof all.error === 'object' && all.error ? all.error : all
  } catch {
    return undefined
  }
  if (typeof body.message !== 'string' || body.message === '') return undefined
  const before = message.slice(0, at)
  const status = before.match(/\b([45]\d\d)\b\W*$/)
  return {
    lead: before.slice(0, status?.index).replace(/[\s:]+$/, ''),
    status: Number(status?.[1] ?? body.code),
    said: body.message,
  }
}

/** A provider's refusal in words a person can act on, or undefined for any other error. */
export function providerFailure(message: string): ProviderFailure | undefined {
  const p = parse(message)
  if (p?.status === 402 || (!p && /^402\b/.test(message))) {
    // OpenRouter's words when the key's remaining limit pays for fewer
    // tokens than the conversation already has.
    if (p && /prompt tokens limit exceeded/i.test(p.said)) {
      return {
        text: 'This conversation is too long for what is left of the AI provider\'s spending limit.',
        hint: 'Start a new chat, which uses less, or ask an admin to raise the limit at the provider.',
        newChat: true,
        details: message,
      }
    }
    return {
      text: 'The AI provider\'s spending limit or credit does not cover this reply.',
      hint: 'Ask an admin to raise the limit or add credit at the provider, then try again.',
      details: message,
    }
  }
  return p && { text: p.lead ? `${p.lead}: ${p.said}` : p.said, details: message }
}
