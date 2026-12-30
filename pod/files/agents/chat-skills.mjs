// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). It keeps pi off the skills the
// person turned off in Knowledge.
//
// The bridge names them before a message's prompt with the command
// /tapas-skills-off <json> (internal/chatbridge, SkillsCommand): a JSON array
// of each skill's folder, as a path in the home, such as
// ".pi/agent/skills/pdf-tools"; [] turns every skill back on. The list
// comes from Tapas with every message, so nothing in the home turns a skill
// back on. A list that does not read turns every skill off until the next.
//
// pi tells the model each skill's name, description and path in its system
// prompt (pi 1.4.0, docs/skills.md). Before each run this extension takes
// the off skills out of the run's systemPromptOptions, which pi builds that
// prompt from (docs/extensions.md, before_agent_start), so the model is not
// told of them; and a typed /skill:<name> of one is not expanded.
import { realpathSync } from 'node:fs'
import { homedir } from 'node:os'
import { dirname, isAbsolute, normalize, relative, sep } from 'node:path'

/** The command the bridge sets the list with (chatbridge.SkillsCommand). */
export const COMMAND = 'tapas-skills-off'

/** The most skills one list turns off (chatbridge.MaxSkillsOff). */
const MAX = 200

/** The folders a list names, or undefined when it is not a list of home paths. */
export function offOf(args) {
  let v
  try {
    v = JSON.parse(String(args ?? ''))
  } catch {
    return undefined
  }
  if (!Array.isArray(v) || v.length > MAX) return undefined
  const out = new Set()
  for (const p of v) {
    if (typeof p !== 'string' || p === '' || isAbsolute(p)) return undefined
    const n = normalize(p)
    if (n === '..' || n.startsWith('..' + sep)) return undefined
    out.add(n)
  }
  return out
}

/** The extension; `pi` is pi's extension API, `home` the home folder. */
export default function (pi, { home = homedir() } = {}) {
  // Nothing is off until the bridge says; ALL turns every skill off.
  const ALL = Symbol('all')
  let off = new Set()

  // Where a skill's folder is in the home, as written and with its links
  // resolved: either one named in the list turns it off.
  const folders = (skillFile) => {
    const dir = dirname(skillFile)
    const out = [relative(home, dir)]
    try {
      out.push(relative(home, realpathSync(dir)))
    } catch {
      // A folder that is gone is matched as written.
    }
    return out
  }
  const isOff = (skillFile) => off === ALL || folders(skillFile).some((f) => off.has(normalize(f)))

  pi.registerCommand(COMMAND, {
    description: 'Tapas: the skills turned off for this chat (set by the chat, not typed)',
    handler: async (args) => {
      off = offOf(args) ?? ALL
    },
  })

  pi.on('before_agent_start', (event) => {
    const o = event.systemPromptOptions
    if (Array.isArray(o?.skills)) o.skills = o.skills.filter((s) => !isOff(s.filePath))
  })

  pi.on('input', (event, ctx) => {
    const m = /^\/skill:(\S+)/.exec(event.text ?? '')
    if (!m) return { action: 'continue' }
    const cmd = pi.getCommands().find((c) => c.source === 'skill' && c.name === `skill:${m[1]}`)
    if (off !== ALL && !(cmd && isOff(cmd.sourceInfo.path))) return { action: 'continue' }
    ctx.ui.notify(`The skill ${m[1]} is off. Turn it on in Knowledge, under Skills, to use it.`, 'warning')
    return { action: 'handled' }
  })
}
