// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). It has pi say, with every step, what
// it is doing, for the person who waits: each tool the model is offered,
// pi's own and every MCP server's, has one more required field, step_text.
// The bridge shows it as the step's title (internal/chatbridge, StepField),
// as the model wrote it. No tool ever sees it.
//
// How, in pi 1.4.0 (docs/extensions.md; dist/core/agent-session.js):
// before_provider_request adds the field to the request itself, so there is
// one place for all tools and none has to know of it. message_end takes the
// words out of the calls of the finished message, which is before pi checks
// a call against its tool's own schema (some allow no other field) and runs
// it; they are kept beside the arguments. context puts them back in what the
// model is sent, so it sees that it gave them and goes on giving them.

/** The field's name (chatbridge.StepField). */
export const FIELD = 'step_text'

const SPEC = {
  type: 'string',
  description:
    'What you are doing with this call, for the person who waits: they see it at once, and it is all they see until you answer. 3 to 10 words for someone who does not code, starting with a verb, such as "Comparing your calendar with Bob\'s". No commands, tool names or file paths.',
}

export default function (pi) {
  // The tools the field was added to: one that has such a field itself keeps it.
  const asked = new Set()

  pi.on('before_provider_request', ({ payload }) => {
    if (!Array.isArray(payload?.tools)) return payload
    const tools = payload.tools.map((t) => {
      const schema = t?.function?.parameters
      if (schema?.type !== 'object') return t
      if (schema.properties && Object.hasOwn(schema.properties, FIELD)) {
        asked.delete(t.function.name)
        return t
      }
      asked.add(t.function.name)
      // First, so the model writes it before the rest of the call.
      const parameters = { ...schema, properties: { [FIELD]: SPEC, ...schema.properties }, required: [FIELD, ...(schema.required ?? [])] }
      return { ...t, function: { ...t.function, parameters } }
    })
    return { ...payload, tools }
  })

  const ours = (b) => b?.type === 'toolCall' && asked.has(b.name) && b.arguments && Object.hasOwn(b.arguments, FIELD)
  pi.on('message_end', ({ message }) => {
    if (message?.role !== 'assistant' || !Array.isArray(message.content) || !message.content.some(ours)) return undefined
    const content = message.content.map((b) => {
      if (!ours(b)) return b
      const { [FIELD]: words, ...args } = b.arguments
      return { ...b, arguments: args, [FIELD]: words }
    })
    return { message: { ...message, content } }
  })

  pi.on('context', ({ messages }) => ({
    messages: messages.map((m) => {
      if (m.role !== 'assistant' || !Array.isArray(m.content)) return m
      return { ...m, content: m.content.map((b) => (b.type === 'toolCall' && b[FIELD] !== undefined ? { ...b, arguments: { [FIELD]: b[FIELD], ...b.arguments } } : b)) }
    }),
  }))
}
