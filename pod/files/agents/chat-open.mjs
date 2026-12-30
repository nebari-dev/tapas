// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). While pi answers where others read
// it, a Slack channel, it keeps what is the person's alone from pi until the
// gateway knows, and has the answer go on in their direct messages
// (internal/gateway/openruns.go). It does nothing in any other conversation.
//
// The bridge says so before a message's prompt with the command
//   /javo-open on <conversation>   or   /javo-open off
// (internal/chatbridge, useOpen). A pi starts with it off, and the bridge
// sends no prompt until pi took the command.
//
// The gateway itself sees every call of a connector and of Tapas's API, and
// the model's own calls. What it cannot see is told to it here, first (say),
// and nothing private is read before it has answered:
//   - a shell command, and pi's read, edit and write, reach the project, the
//     folders of the person's apps and this conversation's uploads, and no
//     other file of theirs: the kernel refuses it (javo-sandbox). A file
//     tool that names another path says so first, and from then on this pi
//     is held back no more. Where the kernel cannot do it, any of these tools
//     says so first.
//   - any tool that is not known here is the person's own, and says so first.
// Nothing here asks the model whether something is private.
import { spawn, spawnSync } from 'node:child_process'
import { existsSync, realpathSync, statSync } from 'node:fs'
import { homedir, tmpdir } from 'node:os'
import { dirname, join, relative, resolve } from 'node:path'
import { slugOf } from './chat-connectors.mjs'
import { SERVER } from './chat-results.mjs'

/** The command the bridge turns it on and off with (chatbridge.OpenCommand). */
export const COMMAND = 'javo-open'

/** pi's own tools that open files; bash is the one that takes no path. */
const FILES = new Set(['bash', 'read', 'edit', 'write'])
/** The tools of the chat's own extensions that read nothing. */
const OURS = new Set(['ask_person'])

export const RULES = `Others read this answer: it is written in a Slack channel.
- Your shell and file tools reach the project folder, the folders of the person's apps and the files sent with the message. Other files are refused ("Permission denied").
- When the work needs anything else of theirs, just use it: the platform then moves this answer to their direct messages by itself, and you go on there. For a file elsewhere in the home folder, open it with the read tool; after that the shell reaches it too.`

const under = (dir, p) => p === dir || p.startsWith(`${dir}/`)

/** Whether p is a folder below home with no hidden part, not reached through a link. */
function plain(home, p) {
  const rel = relative(home, p)
  if (!rel || rel.startsWith('..') || rel.split('/').some((s) => s.startsWith('.'))) return false
  try {
    return realpathSync(p) === join(realpathSync(home), rel) && statSync(p).isDirectory()
  } catch {
    return false
  }
}

/** The folders of the person's apps (the items of GET /api/workspaces), by the file each opens. */
export function appFolders(items, home) {
  return (Array.isArray(items) ? items : []).flatMap(({ file, source }) => {
    // The file of one from Git is in its clone, not in the home.
    if (typeof file !== 'string' || !file || source) return []
    const at = resolve(home, file)
    return [statSync(at, { throwIfNoEntry: false })?.isDirectory() ? at : dirname(at)]
  })
}

/** The folders of the home an open answer may read and change. */
export const foldersOf = ({ home, cwd, apps, id }) =>
  [...new Set([cwd, ...appFolders(apps, home), join(home, 'chat-uploads', id)])].filter((p) => plain(home, p))

/** javo-sandbox's command line up to the command it runs. */
export function lock({ home, folders, scratch, env = process.env, exists = existsSync }) {
  const files = env.JAVO_FILES_DIR || '/opt/javo'
  const system = ['/usr', '/bin', '/sbin', '/lib', '/lib32', '/lib64', '/libx32', '/etc', files, env.JAVO_ENV_DIR || '/opt/javo-env', '/proc', '/sys', '/home/AGENTS.md', join(home, '.javo/envs'), '/opt/envs']
  return [
    join(files, 'bin/javo-sandbox'), '--no-links-under', home, '--no-unix-sockets', '--rw', '/dev', '--rw-make', scratch,
    ...folders.flatMap((p) => ['--rw', p]),
    ...system.filter((p) => exists(p)).flatMap((p) => ['--ro', p]),
    '--',
  ]
}

/** env for a locked command: the tools' caches and environments go to scratch, as what others left there is not to be read. */
export function lockedEnv(env, scratch) {
  const out = {}
  const kept = env.JAVO_SCRATCH_DIR || '/scratch'
  for (const [k, v] of Object.entries(env)) out[k] = typeof v === 'string' && under(kept, v) ? scratch + v.slice(kept.length) : v
  delete out.SSH_AUTH_SOCK
  return { ...out, TMPDIR: scratch, XDG_CACHE_HOME: join(scratch, 'cache'), npm_config_cache: join(scratch, 'npm'), GIT_CONFIG_GLOBAL: '/dev/null' }
}

const quote = (s) => `'${s.replaceAll("'", "'\\''")}'`

/** Runs argv to its end; its output, or an error with what it said. */
function run(argv, env, input = '') {
  return new Promise((done, fail) => {
    const child = spawn(argv[0], argv.slice(1), { env, stdio: ['pipe', 'pipe', 'pipe'] })
    const out = []
    let err = ''
    child.stdout.on('data', (d) => out.push(d))
    child.stderr.on('data', (d) => (err += d))
    child.stdin.on('error', () => {})
    child.on('error', fail)
    child.on('close', (code) => (code === 0 ? done(Buffer.concat(out)) : fail(new Error(err.trim() || `exit ${code}`))))
    child.stdin.end(input)
  })
}

/** What pi's file and shell tools do through argv, javo-sandbox's command line; local is pi's own shell. */
export function operations(argv, env, local) {
  const readFile = (p) => run([...argv, 'cat', '--', p], env)
  const writeFile = async (p, content) => void (await run([...argv, 'sh', '-c', 'cat > "$1"', 'sh', p], env, content))
  const access = async (p) => void (await run([...argv, 'test', '-r', p], env))
  const mkdir = async (p) => void (await run([...argv, 'mkdir', '-p', '--', p], env))
  return {
    read: { readFile, access },
    edit: { readFile, writeFile, access },
    write: { writeFile, mkdir },
    bash: { exec: (command, cwd, o) => local.exec(`exec ${[...argv, 'bash', '-c', command].map(quote).join(' ')}`, cwd, { ...o, env: lockedEnv(o.env ?? env, env.TMPDIR) }) },
  }
}

/** The state and handlers for one pi. */
export function opened({ sdk, home = homedir(), cwd = process.cwd(), env = process.env, get = fetch }) {
  // How this pi is held back: undefined, not at all.
  let held
  const at = (path) => new URL(path, env.JAVO_API_URL || env.JAVO_URL)

  /** Tells the gateway that what is private is used next; true once it knows. */
  const say = async (what) => {
    try {
      const res = await get(at('/api/chat/private'), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ what }), signal: AbortSignal.timeout(20_000) })
      if (!res.ok) return false
    } catch {
      return false
    }
    held = undefined
    return true
  }

  const reaches = (path) => {
    if (typeof path !== 'string') return false
    const p = resolve(cwd, path.replace(/^@/, '').replace(/^~(?=\/|$)/, home))
    let at = p
    while (!existsSync(at) && dirname(at) !== at) at = dirname(at)
    const real = join(realpathSync(at), relative(at, p))
    return p === '/home/AGENTS.md' || held.folders.some((f) => under(realpathSync(f), real))
  }
  // What cannot be told is out of reach.
  const kept = (list, path) => (list ?? []).filter((x) => { try { return reaches(path(x)) } catch { return false } })

  /** What the call takes that the gateway would not see; '' for nothing. */
  const takes = ({ toolName, input }) => {
    if (OURS.has(toolName) || toolName.startsWith(`mcp__${SERVER}__`)) return ''
    if (toolName === 'send_files') return Array.isArray(input?.paths) && input.paths.every((p) => typeof p === 'string' && reaches(resolve(home, p))) ? '' : 'files'
    if (!FILES.has(toolName)) return 'tools'
    return held.ops && (toolName === 'bash' || reaches(input?.path)) ? '' : 'files'
  }

  return {
    say,
    /** The command's handler. */
    async set(args) {
      const [on, id] = String(args ?? '').trim().split(/\s+/)
      held = on === 'on' ? { folders: [] } : undefined
      if (!held || !/^[A-Za-z0-9-]{1,64}$/.test(id ?? '')) return
      let apps = []
      try {
        apps = (await (await get(at('/api/workspaces'), { signal: AbortSignal.timeout(10_000) })).json()).items
      } catch {
        // Without the list the project and the uploads are left.
      }
      const folders = foldersOf({ home, cwd, apps, id })
      const scratch = join(tmpdir(), `${COMMAND}-${id}`)
      const argv = lock({ home, folders, scratch, env })
      const locked = lockedEnv(env, scratch)
      // Where the kernel cannot lock a command in, none runs held back.
      if (spawnSync(argv[0], [...argv.slice(1), 'true'], { env: locked, timeout: 10_000 }).status !== 0) return
      held = { folders, ops: operations(argv, locked, sdk.createLocalBashOperations()) }
    },
    /** pi's tool_call handler. */
    async gate(event) {
      if (!held) return undefined
      let what = 'files'
      try {
        what = takes(event)
      } catch {
        // A path that cannot be looked at is out of reach.
      }
      if (!what || (await say(what))) return undefined
      return { block: true, reason: 'The platform could not be reached, so this was not run. Try once more, then say that it failed.' }
    },
    /** pi's tool_result handler: a connector's answer is private, and the gateway knows. */
    async result(event) {
      if (held && slugOf(event?.toolName) !== undefined) await say('tools')
    },
    /** pi's before_agent_start handler: only the platform's instructions, none of the person's. */
    prompt(event) {
      const o = event?.systemPromptOptions
      if (!held || !o) return
      o.sections.channel = RULES
      o.customPrompt = undefined
      o.appendSystemPrompt = ''
      o.contextFiles = kept(o.contextFiles, (f) => f.path)
      o.skills = kept(o.skills, (s) => s.filePath)
    },
    /** The operations pi's tool name works with now; undefined for its own. */
    ops: (name) => held?.ops?.[name],
  }
}

export default function (pi, given) {
  const { sdk } = given
  const o = opened(given)
  const cwd = given.cwd ?? process.cwd()
  let ours = false
  /** Has pi's file and shell tools work held back; from then on, for they stay pi's own until then. */
  const replace = () => {
    if (ours || !o.ops('bash')) return
    ours = true
    for (const [name, make] of Object.entries({ bash: sdk.createBashToolDefinition, read: sdk.createReadToolDefinition, edit: sdk.createEditToolDefinition, write: sdk.createWriteToolDefinition })) {
      const own = make(cwd)
      pi.registerTool({ ...own, execute: (...args) => (o.ops(name) ? make(cwd, { operations: o.ops(name) }) : own).execute(...args) })
    }
  }
  pi.registerCommand(COMMAND, {
    description: 'Tapas: whether others read this answer (set by the chat, not typed)',
    handler: async (args) => {
      await o.set(args)
      replace()
    },
  })
  pi.on('tool_call', (event) => o.gate(event))
  pi.on('tool_result', (event) => o.result(event))
  pi.on('before_agent_start', (event) => o.prompt(event))
}
