// A pi extension the chat's pi loads (chat-start.sh passes it to javo
// chat-bridge, which starts pi with -e). While pi answers where others read
// it, a Slack channel, it keeps what is the person's alone from pi until the
// gateway knows, and has the answer go on in their direct messages
// (internal/gateway/openruns.go). It does nothing in any other conversation.
//
// The bridge says so before a message's prompt with the command
//   /javo-open on <conversation> <mark>   or   /javo-open off
// (internal/chatbridge, useOpen). A pi starts with it off, and the bridge
// sends no prompt until pi took the command.
//
// The gateway itself sees every call of a connector and of Tapas's API, and
// the model's own calls. What it cannot see is told to it here, first (say),
// and nothing private is read before it has answered:
//   - a shell command, and pi's read, edit and write, reach the folders the
//     gateway names (reach, POST /api/chat/open) and no other file of theirs:
//     the kernel refuses it (javo-sandbox). Those are this conversation's own
//     folder and its uploads, and the folder of an app that the platform
//     holds to it (internal/gateway/confine). It is asked before each call,
//     so what changed since the last one counts. When it answers that a file
//     is private, this pi is held back no more. Where the kernel cannot do
//     it, any of these tools says so first. What a command starts has the
//     mark, by which the bridge ends what is left of it with the answer
//     (internal/leftover).
//   - any tool that is not known here is the person's own, and says so first.
// Nothing here asks the model whether something is private.
import { spawn, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, realpathSync, statSync } from 'node:fs'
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

export const rules = (own) => `Others read this answer: it is written in a Slack channel.
- Work in ${own}: your shell starts there, and a new app goes in a folder of its own inside it, with its \`file\` named when you create it. This replaces the project folder of the other instructions, which your tools do not reach here.
- An app that an agent made: restart it first (\`POST /api/workspaces/NAME/restart\`). The platform then holds it to its own folder, says so in this thread, and your tools reach that folder: \`$TAPAS_OPEN_FOLDERS\` in your shell lists those they do. An app the person made is changed in their direct messages. One whose code Tapas keeps: \`javo-draft open OWNER/NAME DRAFT\` here, not \`javo-draft list\`.
- \`GET /api/workspaces\` and \`GET /api/jobs\` name what there is, and no more. With \`?full=true\` they say all, in private.
- Other files are refused ("Permission denied"). When the work needs one, open it with the read tool; when it needs anything else of theirs, just use it. The platform then moves this answer to their direct messages by itself, and you go on there.`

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

/** The folders of the home, among those the gateway names, that are there to open. */
export const foldersOf = (home, named) => [...new Set(named.map((p) => join(home, p)))].filter((p) => plain(home, p))

/** What a program needs of /dev and /proc. Not all of either: shared memory, and the command lines of what runs for the person's other chats, are theirs. */
const DEVICES = ['null', 'zero', 'full', 'random', 'urandom', 'tty', 'ptmx', 'pts'].map((f) => `/dev/${f}`)
const PROC = ['sys', 'meminfo', 'cpuinfo', 'stat', 'loadavg', 'uptime', 'version', 'filesystems'].map((f) => `/proc/${f}`)

/** javo-sandbox's command line up to the command it runs. */
export function lock({ home, folders, scratch, mark, env = process.env, exists = existsSync }) {
  const files = env.JAVO_FILES_DIR || '/opt/javo'
  const system = ['/usr', '/bin', '/sbin', '/lib', '/lib32', '/lib64', '/libx32', '/etc', files, env.JAVO_ENV_DIR || '/opt/javo-env', ...PROC, '/sys', '/home/AGENTS.md', join(home, '.javo/envs'), '/opt/envs']
  return [
    join(files, 'bin/javo-sandbox'), '--no-links-under', home, '--no-unix-sockets', '--mark', String(mark), '--rw-make', scratch,
    ...DEVICES.filter((p) => exists(p)).flatMap((p) => ['--rw', p]),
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
export function operations(argv, env, local, dir, folders) {
  const readFile = (p) => run([...argv, 'cat', '--', p], env)
  const writeFile = async (p, content) => void (await run([...argv, 'sh', '-c', 'cat > "$1"', 'sh', p], env, content))
  const access = async (p) => void (await run([...argv, 'test', '-r', p], env))
  const mkdir = async (p) => void (await run([...argv, 'mkdir', '-p', '--', p], env))
  return {
    read: { readFile, access },
    edit: { readFile, writeFile, access },
    write: { writeFile, mkdir },
    bash: { exec: (command, _cwd, o) => local.exec(`exec ${[...argv, 'bash', '-c', command].map(quote).join(' ')}`, dir, { ...o, env: { ...lockedEnv(o.env ?? env, env.TMPDIR), TAPAS_OPEN_FOLDERS: folders.join(' ') } }) },
  }
}

/** The state and handlers for one pi. */
export function opened({ sdk, home = homedir(), cwd = process.cwd(), env = process.env, get = fetch }) {
  // How this pi is held back: undefined, not at all.
  let held
  // The folder its tools work in: the conversation's own once it was held back.
  let dir = cwd
  const at = (path) => new URL(path, env.JAVO_API_URL || env.JAVO_URL)
  const post = (path, body, ms) =>
    get(at(path), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: AbortSignal.timeout(ms) })

  /** Tells the gateway that what is private is used next; true once it knows. */
  const say = async (what) => {
    try {
      if (!(await post('/api/chat/private', { what }, 20_000)).ok) return false
    } catch {
      return false
    }
    held = undefined
    return true
  }

  /** Asks the gateway which folders are open, for a call that names file; true once it answered. */
  const reach = async (names = {}) => {
    let got
    try {
      const res = await post('/api/chat/open', { conversation: held.id, ...names }, 20_000)
      if (!res.ok) return false
      got = await res.json()
    } catch {
      return false
    }
    dir = join(home, got.project)
    if (got.private) {
      held = undefined
      return true
    }
    if (got.folders.includes(got.project)) mkdirSync(dir, { recursive: true })
    const folders = foldersOf(home, got.folders)
    const argv = lock({ home, folders, scratch: held.scratch, mark: held.mark, env })
    held = { ...held, folders, ops: folders.includes(dir) ? operations(argv, held.env, sdk.createLocalBashOperations(), dir, folders) : undefined, argv }
    return true
  }

  const homely = (p) => (under(home, p) && p !== home ? relative(home, p) : undefined)
  const pathOf = (path) => resolve(dir, path.replace(/^@/, '').replace(/^~(?=\/|$)/, home))

  const reaches = (path) => {
    if (typeof path !== 'string') return false
    const p = pathOf(path)
    let at = p
    while (!existsSync(at) && dirname(at) !== at) at = dirname(at)
    const real = join(realpathSync(at), relative(at, p))
    return p === '/home/AGENTS.md' || held.folders.some((f) => under(realpathSync(f), real))
  }
  // What cannot be told is out of reach.
  const kept = (list, path) => (list ?? []).filter((x) => { try { return reaches(path(x)) } catch { return false } })

  /** Has the gateway know what the call takes that it would not see itself; false when it cannot be told. */
  const settle = async ({ toolName, input }) => {
    if (OURS.has(toolName) || toolName.startsWith(`mcp__${SERVER}__`)) return true
    const files = toolName === 'send_files'
    if (!files && !FILES.has(toolName)) return say('tools')
    if (!held.env) return say('files')
    if (toolName === 'bash') return (await reach()) && (!held || Boolean(held.ops) || say('files'))
    const paths = files ? input?.paths : [input?.path]
    if (!Array.isArray(paths) || !paths.length || !paths.every((p) => typeof p === 'string')) return say('files')
    for (const path of paths) {
      const p = files ? resolve(home, path) : pathOf(path)
      const file = homely(p)
      if (!(await reach(file && file.length < 4096 ? { file } : {}))) return false
      if (!held) return true
      if (!held.ops || !reaches(p)) return say('files')
    }
    return true
  }

  return {
    say,
    /** The command's handler. */
    async set(args) {
      const [on, id, mark] = String(args ?? '').trim().split(/\s+/)
      held = on === 'on' ? { folders: [] } : undefined
      if (!held) dir = cwd
      if (!held || !/^[A-Za-z0-9-]{1,64}$/.test(id ?? '') || !/^[1-9]\d*$/.test(mark ?? '')) return
      const scratch = join(tmpdir(), `${COMMAND}-${id}`)
      const locked = lockedEnv(env, scratch)
      held = { folders: [], id, mark, scratch, env: locked }
      const asked = await reach().catch(() => false)
      // Where the kernel cannot lock a command in, or the folders are not
      // known, none runs held back: pi's tools stay its own, and say so.
      if (!asked || !held?.ops || spawnSync(held.argv[0], [...held.argv.slice(1), 'true'], { env: locked, timeout: 10_000 }).status !== 0) held = { folders: [] }
    },
    /** pi's tool_call handler. */
    async gate(event) {
      if (!held) return undefined
      let known = false
      try {
        known = await settle(event)
      } catch {
        // A path that cannot be looked at is out of reach.
        known = !held || (await say('files'))
      }
      if (known) return undefined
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
      o.sections.channel = rules(dir)
      o.customPrompt = undefined
      o.appendSystemPrompt = ''
      o.contextFiles = kept(o.contextFiles, (f) => f.path)
      o.skills = kept(o.skills, (s) => s.filePath)
    },
    /** The folder pi's tools work in now. */
    dir: () => dir,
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
      const execute = (id, args, signal, update, ctx) => {
        const cwd = o.dir()
        const tool = o.ops(name) ? make(cwd, { operations: o.ops(name) }) : make(cwd)
        // pi's tools go by the folder of its session, which ctx has, before their own.
        return tool.execute(id, args, signal, update, ctx && Object.create(ctx, { cwd: { value: cwd } }))
      }
      pi.registerTool({ ...own, execute })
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
