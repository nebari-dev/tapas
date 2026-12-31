// What the chat knows of the gateway's "remember that" rule
// (internal/ai/agentproxy/memory.go): which messages it saves as a memory, and
// how long one may be. The gateway drops a longer one and reports nothing back,
// so the chat says so itself.

/** The longest text the gateway saves as a memory, in characters (its maxRememberRunes). */
export const MAX_REMEMBER = 1000

// The gateway's own trigger (rememberRE): a message that starts with "remember that" or "remember:".
const REMEMBER_RE = /^\s*remember(?:\s+that|:)\s+(.+)$/is

/** What a message asks to have stored as written; undefined for any other message. */
export function rememberText(message: string): string | undefined {
  const got = REMEMBER_RE.exec(message)?.[1].trim()
  return got || undefined
}

/** Why text is too long to save as a memory; undefined when it fits. */
export function tooLongToRemember(text: string): string | undefined {
  // Characters as the gateway counts them: an emoji is one, not two.
  const n = [...text.trim()].length
  if (n <= MAX_REMEMBER) return undefined
  return `A memory holds at most ${MAX_REMEMBER.toLocaleString('en-US')} characters, and this has ${n.toLocaleString('en-US')}.`
}
