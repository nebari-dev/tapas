// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). It keeps the slash commands a
// person typed in the chat in the saved conversation, so a conversation
// opened again shows each one as it was typed.
//
// The bridge (internal/chatbridge, record) sends the command
// /javo-command-record <json> after a command ran, with
// {text, note?, typed?, at}: text is what the person typed, note what the
// chat says ran (for a command with no reply), typed marks a prompt template
// or skill whose expanded text pi saved as the person's message, and at is
// when it ran, in milliseconds. The record is a custom entry of the session
// (pi 1.4.0, docs/session-format.md, CustomEntry), which the model never
// reads.

/** The command the bridge records with (chatbridge.RecordCommand). */
export const COMMAND = 'javo-command-record'

/** The custom entry's type (chatbridge.RecordEntry). */
export const ENTRY = 'javo-command'

/** The longest command kept, in characters (chatbridge.MaxMessage). */
const MAX_TEXT = 100_000

/** The record the command's arguments hold, or undefined when they hold none. */
export function recordOf(args) {
  let v
  try {
    v = JSON.parse(String(args ?? ''))
  } catch {
    return undefined
  }
  if (!v || typeof v.text !== 'string' || !v.text.startsWith('/') || v.text.length > MAX_TEXT) return undefined
  if (typeof v.at !== 'number' || !Number.isFinite(v.at)) return undefined
  const out = { text: v.text }
  if (typeof v.note === 'string' && v.note !== '') out.note = v.note
  if (v.typed === true) out.typed = true
  out.at = v.at
  return out
}

export default function (pi) {
  pi.registerCommand(COMMAND, {
    description: 'Tapas: keeps a command typed in the chat (set by the chat, not typed)',
    handler: async (args) => {
      const r = recordOf(args)
      if (r) pi.appendEntry(ENTRY, r)
    },
  })
}
