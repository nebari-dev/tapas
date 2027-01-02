// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). It gives pi send_files, which gives
// the person files besides the answer, and post_in_channel, which shows them a
// post for the Slack channel they asked in. The tools do nothing but check their
// input: who shows the reply reads the call (chat.Ask, internal/gateway/chat),
// so nothing has to be guessed from pi's text or its commands.
import { statSync } from 'node:fs'
import { homedir } from 'node:os'
import { join, posix } from 'node:path'

/** What one message takes (internal/gateway/slackbot/share.go, post.go). */
export const MAX = { files: 5, bytes: 50 << 20, text: 3000 }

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

// What does not show, and is no part of an emoji, and blank space nobody would
// see: the gateway refuses both (hides, padded in slackbot/decide.go), so the
// agent is told here to write the text again.
const SYMBOL = String.raw`(?:(?![\u2800\ufffc\u{1d159}])[\p{So}\p{Sm}\p{Sk}\u203c\u2049\u3030])(?<![\0-\u00a8\u00aa-\u00ad\u00af-\u00ff])`
const EMOJI = new RegExp(String.raw`(?<=${SYMBOL})[\ufe0e\ufe0f]|(?<=[0-9#*])[\ufe0e\ufe0f](?=\u20e3)|(?<=${SYMBOL}\ufe0f?)\u200d(?=${SYMBOL})`, 'gu')
const UNSEEN = /(?![\n\t])[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\u2800\ufffc\u{13441}\u{13442}\u{16fe4}\u{1d159}]|\p{M}{5}|(?<![\u05e9\u05bc])\u05c2/u
const PADDED = [/ {3}$/m, /\t *$/m, /(?:^|\n)[ \t]*\n[ \t]*\n[ \t]*(?:\n|$)/, / {41}|\t{11}/, / \t+ |\t +\t/, /(?![ \u00a0\u202f])\p{Zs}/u, /(?<!\S)[\u00a0\u202f]|[\u00a0\u202f](?!\S)/]

/** What in text does not show, a line each, for pi to fix. */
function unseen(text) {
  const out = []
  if (UNSEEN.test(text.replace(EMOJI, ''))) out.push('text: it has characters that do not show. Write it again without them.')
  if (PADDED.some((re) => re.test(text)) || (text.match(/[\u00a0\u202f]/g) ?? []).length > 16) {
    out.push('text: it has blank space that does not show. Write it again with plain spaces, at most 2 at the end of a line and 40 in a row, no tab at the end of a line, and at most 2 blank lines in a row.')
  }
  return out
}

/** What is wrong with a post for the channel, a line each; none when the person can be shown it. */
export function postProblems({ text, files = [], place }, home = homedir()) {
  const out = []
  if (typeof text !== 'string' || text.trim() === '' || [...text].length > MAX.text) out.push(`text: write 1 to ${MAX.text} characters.`)
  else out.push(...unseen(text))
  if (place !== 'channel' && place !== 'thread') out.push('place: say channel or thread.')
  return !Array.isArray(files) || files.length > 0 ? [...out, ...problems(files, home)] : out
}

/** The tool that gives the person files. */
export const sendFiles = {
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
}

export default function (pi) {
  pi.registerTool(sendFiles)
  pi.registerTool({
    name: 'post_in_channel',
    label: 'Prepare a post for the channel',
    description:
      'Prepare a message for the Slack channel the person asked you in, with files from the home folder, for everyone there to see. They get it on a card under your answer in their direct messages, with the text as you wrote it, and are sent the files to look at; it is posted only when they press Post. Use it when they ask to post, share or announce something in the channel. It works only when they asked by mentioning you in a channel (their message then ends with its id), and only for that channel: for another, tell them to mention you there. A file over 50 MiB cannot go with it: put its link in the text.',
    promptSnippet: 'Prepare a message, with files, for the Slack channel they asked in; they press Post',
    parameters: {
      type: 'object',
      required: ['text', 'place'],
      properties: {
        text: { type: 'string', minLength: 1, maxLength: MAX.text, description: 'The whole message, in Markdown, written for the people in the channel, with any link whole. Nothing is added but who shared it.' },
        files: { type: 'array', maxItems: MAX.files, items: { type: 'string' }, description: 'Paths in the home folder of the files that go with it, such as out/launch.mp4. They need not go in send_files too.' },
        place: { type: 'string', enum: ['channel', 'thread'], description: 'As they asked: channel is a new message in the channel, thread a reply in the thread they asked in. "Share it in the channel" is channel.' },
      },
    },
    async execute(_id, post) {
      const wrong = postProblems(post)
      if (wrong.length > 0) throw new Error(`No post was prepared. Fix this and call it again:\n${wrong.join('\n')}`)
      return { content: [{ type: 'text', text: 'They get it on a card under your answer. It is not posted yet: say in one sentence that it waits for them to press Post, and do not repeat it.' }], details: undefined }
    },
  })
}
