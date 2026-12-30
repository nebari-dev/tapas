// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). It gives pi two tools for what the
// person sees besides the answer: report_progress says what it is doing, and
// send_files gives them files. The tools do nothing but check their input:
// who shows the reply reads the calls (chat.Ask, internal/gateway/chat), so
// nothing has to be guessed from pi's text, its reasoning or its commands.
import { statSync } from 'node:fs'
import { homedir } from 'node:os'
import { join, posix } from 'node:path'

/** What one message takes (internal/gateway/slackbot/share.go). */
export const MAX = { files: 5, bytes: 50 << 20 }

/** What is wrong with paths, a line each, for pi to fix; none when they can be sent. */
export function problems(paths, home = homedir()) {
  if (!Array.isArray(paths) || paths.length === 0 || paths.length > MAX.files) return [`paths: give 1 to ${MAX.files}.`]
  const out = []
  for (const p of paths) {
    if (typeof p !== 'string' || p === '' || p.startsWith('/') || posix.normalize(p) !== p || p.split('/').some((s) => s.startsWith('.'))) {
      out.push(`${p}: give its path in the home folder, such as out/plot.png, with no hidden part.`)
      continue
    }
    const s = statSync(join(home, p), { throwIfNoEntry: false })
    if (!s?.isFile()) out.push(`${p}: there is no such file.`)
    else if (s.size === 0) out.push(`${p}: it is empty.`)
    else if (s.size > MAX.bytes) out.push(`${p}: it is over 50 MiB.`)
  }
  return out
}

export default function (pi) {
  pi.registerTool({
    name: 'report_progress',
    label: 'Say what you are doing',
    description:
      'Tell the person what you are doing now, while they wait: in Slack it is all they see until you answer. Call it with your first step, together with that step, and again each time you turn to something else, such as from looking for people to comparing their calendars. Not for every call, and not when you can answer at once.',
    promptSnippet: 'Tell the person what you are doing while they wait',
    parameters: {
      type: 'object',
      required: ['message'],
      properties: {
        message: {
          type: 'string',
          minLength: 1,
          maxLength: 150,
          description: 'What you are doing, in 3 to 10 words for someone who does not code, starting with a verb: "Comparing your calendar with Bob\'s". No commands, tool names or file paths.',
        },
      },
    },
    async execute() {
      return { content: [{ type: 'text', text: 'Shown.' }], details: undefined }
    },
  })
  pi.registerTool({
    name: 'send_files',
    label: 'Send files',
    description:
      'Give the person files from the home folder: in Slack they are posted in the thread, under your answer. Call it for each file they asked for, once it is finished, and only for those. Naming or linking a file does not send it.',
    promptSnippet: 'Give the person files, posted in the Slack thread',
    parameters: {
      type: 'object',
      required: ['paths'],
      properties: {
        paths: { type: 'array', minItems: 1, maxItems: MAX.files, items: { type: 'string' }, description: 'Their paths in the home folder, such as out/plot.png.' },
      },
    },
    async execute(_id, { paths }) {
      const wrong = problems(paths)
      if (wrong.length > 0) throw new Error(`Nothing was sent. Fix this and call it again:\n${wrong.join('\n')}`)
      return { content: [{ type: 'text', text: 'They go with your answer.' }], details: undefined }
    },
  })
}
