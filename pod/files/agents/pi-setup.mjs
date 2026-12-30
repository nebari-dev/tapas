#!/usr/bin/env node
// pi-setup sets up the pi coding agent of a Tapas coding-agent app (the pi
// template's start script, pi-start.sh, runs it):
//
//   pi-setup.mjs              point pi at the app's model (JAVO_AGENT_MODE,
//                             JAVO_AGENT_MODEL, JAVO_AGENT_BASE_URL) and at
//                             the other models the admin allows
//                             (JAVO_AGENT_MODELS), saying which take images
//                             (JAVO_AGENT_IMAGE_MODELS) and how long each
//                             one's context and answers may be (modelLimits)
//   pi-setup.mjs first-start  exit 0 the first time this app starts with its
//                             first prompt (JAVO_AGENT_PROMPT), 1 after
//
// It writes pi's models.json, settings.json (pi 1.4.0, docs/models.md and
// docs/settings.md), APPEND_SYSTEM.md (see ownAppendSystem) and, behind the
// helper (JAVO_MCP_URL, or a model the helper serves), the tapas server in
// mcp.json (see ownMcp) in the agent folder
// ($PI_CODING_AGENT_DIR, default ~/.pi/agent). The javo provider in
// models.json is always pi-setup's: it is rewritten on every start, so code
// that can write the home cannot point it at another server, and no other
// provider in models.json or auth.json may name $JAVO_AGENT_KEY. Everything
// else in those files is the person's and is kept. settings.json is written
// only when it is missing or still what pi-setup wrote last (its sha256 is
// kept in .javo-managed.json), and not once pi is signed in (auth.json). No
// key is written, nor in pi's environment: JAVO_AGENT_BASE_URL is the local
// address of the app's credential helper (internal/agenthelper), which adds
// the key, and models.json holds a placeholder key that names no variable.
// On a machine that runs apps as its own processes (javo local) there is no
// helper: the base URL is the model's own and the key is in pi's
// environment, so models.json names $JAVO_AGENT_KEY for pi to read at
// request time. Nothing there is isolated from the person's account.
import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const PROVIDER = 'javo'
const MANAGED = '.javo-managed.json'

const sha = (s) => createHash('sha256').update(s).digest('hex')
const agentDir = (env) => env.PI_CODING_AGENT_DIR || join(env.HOME, '.pi', 'agent')

function readText(p) {
  try {
    return readFileSync(p, 'utf8')
  } catch {
    return undefined
  }
}

// The files pi should have for env, or null for none. limits is what
// modelLimits read.
function wanted(env, limits) {
  const mode = env.JAVO_AGENT_MODE
  if ((mode !== 'platform' && mode !== 'own') || !env.JAVO_AGENT_MODEL || !env.JAVO_AGENT_BASE_URL) return null
  const images = new Set(env.JAVO_AGENT_MODE === 'platform' ? names(env.JAVO_AGENT_IMAGE_MODELS) : [])
  const provider = {
    name: 'Tapas',
    baseUrl: env.JAVO_AGENT_BASE_URL,
    api: 'openai-completions',
    apiKey: behindHelper(env.JAVO_AGENT_BASE_URL) || !env[KEY] ? HELPER_KEY : `$${KEY}`,
    models: modelIds(env).map((id) => ({ id, name: id, ...tokenLimits(limits[id]), ...(images.has(id) ? IMAGE_INPUT : {}), ...promptCache(id) })),
    // Behind the helper pi cannot tell the provider from the address, so it
    // sends only what every OpenAI-compatible server takes.
    compat: { supportsStore: false, supportsDeveloperRole: false, supportsReasoningEffort: false, maxTokensField: 'max_tokens' },
  }
  return {
    provider,
    'settings.json': JSON.stringify({ defaultProvider: PROVIDER, defaultModel: env.JAVO_AGENT_MODEL, compaction: { keepRecentTokens: KEEP_RECENT } }, null, 2) + '\n',
  }
}

// modelIds are the models pi may use: the app's model first, which pi starts
// on, then the other models the admin allows (JAVO_AGENT_MODELS, a JSON
// array of names, set only on the admin's model). The chat switches among
// them (internal/chatbridge); any other name the gateway replaces with the
// first. A list that does not read as JSON adds nothing.
function modelIds(env) {
  const more = env.JAVO_AGENT_MODE === 'platform' ? names(env.JAVO_AGENT_MODELS) : []
  return [...new Set([env.JAVO_AGENT_MODEL, ...more])]
}

// MAX_ANSWER is the most tokens pi asks a model to write in one answer, its
// thinking included; less when the provider says the model writes less.
// The agent proxy caps a request at 32000 (agentproxy.DefaultMaxOutput).
const MAX_ANSWER = 16384
// KEEP_RECENT is about how many of the newest tokens pi keeps word for word
// when it compacts a conversation; it summarizes the rest. Pi's own 20000
// (pi 1.4.0, docs/compaction.md) is more than most chats hold, so /compact
// found nothing to do in them and left a long one large.
const KEEP_RECENT = 4000
// UNKNOWN_CONTEXT is the context window pi is given for a model whose
// window neither the admin (ai.agent.limits) nor the provider's list says. Without one pi assumes 128000 (pi 1.4.0,
// core/provider-composer.js), and pi-ai asks for at most that window less
// the conversation less 4096 tokens of answer (api/simple-options.js,
// clampMaxTokensToContext): a long conversation on a model with a larger
// window got room for 1 token, and pi never compacted it. With this window
// pi always asks for a whole answer and leaves it to the provider to say
// the conversation is too long, which pi answers by compacting it and
// trying again (core/agent-session.js, isContextOverflow).
const UNKNOWN_CONTEXT = 1000000

// tokenLimits are a model's contextWindow and maxTokens in models.json.
function tokenLimits(l) {
  return { contextWindow: l?.context || UNKNOWN_CONTEXT, maxTokens: Math.min(MAX_ANSWER, l?.maxOutput || MAX_ANSWER) }
}

// LIMITS_WAIT is the longest pi-setup waits for the model list.
const LIMITS_WAIT = 10000

const count = (n) => (Number.isSafeInteger(n) && n > 0 ? n : undefined)

// modelLimits reads, from the model endpoint's GET /models, each model's
// context window (context_length) and longest answer
// (top_provider.max_completion_tokens), as OpenRouter lists them and Tapas's
// agent proxy passes them on from the admin's provider. It is
// {id: {context?, maxOutput?}} with the models that say either; anything
// it cannot read, or an answer slower than timeoutMs, is none. Behind the
// helper the helper adds the key; without one (javo local) the key in
// pi's environment goes with the request, to the address pi sends it to.
export async function modelLimits(env, { timeoutMs = LIMITS_WAIT } = {}) {
  const base = env.JAVO_AGENT_BASE_URL
  if (!base || (env.JAVO_AGENT_MODE !== 'platform' && env.JAVO_AGENT_MODE !== 'own')) return {}
  const headers = !behindHelper(base) && env[KEY] ? { authorization: `Bearer ${env[KEY]}` } : {}
  let body
  try {
    const res = await fetch(base.replace(/\/+$/, '') + '/models', { headers, signal: AbortSignal.timeout(timeoutMs) })
    if (!res.ok) return {}
    body = await res.json()
  } catch {
    return {}
  }
  const out = {}
  for (const m of Array.isArray(body?.data) ? body.data : []) {
    if (!isObject(m) || typeof m.id !== 'string') continue
    const l = { context: count(m.context_length), maxOutput: count(m.top_provider?.max_completion_tokens) }
    if (l.context || l.maxOutput) out[m.id] = Object.fromEntries(Object.entries(l).filter(([, v]) => v))
  }
  return out
}

// promptCache is a model's compat for Anthropic's prompt cache. Anthropic
// caches only what a request marks (cache_control); Kimi, OpenAI and others
// cache on their own. pi marks the system prompt, the last tool and the
// last message when the model's compat says cacheControlFormat "anthropic"
// (pi-ai 1.4.0, api/openai-completions.js), but guesses that only for a
// provider named openrouter, which javo is not. pi merges this over the
// provider's compat per field (core/provider-composer.js, mergeCompat).
function promptCache(id) {
  return id.startsWith('anthropic/') ? { compat: { cacheControlFormat: 'anthropic' } } : {}
}

// names reads a JSON array of model names; anything else is none.
function names(list) {
  if (!list) return []
  try {
    const v = JSON.parse(list)
    return Array.isArray(v) ? v.filter((m) => typeof m === 'string' && m !== '') : []
  } catch {
    return []
  }
}

// IMAGE_INPUT marks a model the admin says takes images
// (JAVO_AGENT_IMAGE_MODELS, set only on the admin's model): pi sends it the
// images of a prompt, and of read, instead of a placeholder. Pi resizes each
// before it enters the conversation, to at most 1 MiB encoded, so a
// conversation's images stay small next to the gateway's request cap
// (ai.agent.maxRequestBytes); the chat bridge counts on that size
// (chatbridge.MaxImageEncoded).
const IMAGE_INPUT = Object.freeze({
  input: ['text', 'image'],
  inputLimits: { images: { resize: { maxWidth: 1568, maxHeight: 1568, maxBytes: 1048576 } } },
})

const KEY = 'JAVO_AGENT_KEY'
// HELPER_KEY is what pi sends as its key; the helper replaces it.
const HELPER_KEY = 'javo-agent-helper'
// The helper's model address (internal/agenthelper); any other base URL is
// the model's own, reached without a helper.
const HELPER_URL = 'http://127.0.0.1:7690/'
const behindHelper = (baseUrl) => baseUrl.startsWith(HELPER_URL)
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v)

// dropKeyRefs removes, in place, every string in v that names the key ($NAME,
// ${NAME} or a !command), so no provider but javo's can be given it.
function dropKeyRefs(v) {
  if (Array.isArray(v)) {
    for (let i = v.length - 1; i >= 0; i--) {
      if (typeof v[i] === 'string' && v[i].includes(KEY)) v.splice(i, 1)
      else dropKeyRefs(v[i])
    }
  } else if (isObject(v)) {
    for (const [k, x] of Object.entries(v)) {
      if (typeof x === 'string' && x.includes(KEY)) delete v[k]
      else dropKeyRefs(x)
    }
  }
}

const stripBom = (s) => (s.charCodeAt(0) === 0xfeff ? s.slice(1) : s)

function writePrivate(dir, path, content) {
  mkdirSync(dir, { recursive: true, mode: 0o700 })
  writeFileSync(path, content, { mode: 0o600 })
}

// ownModels makes models.json's javo provider exactly provider and drops the
// key from every other provider; it creates the file only when create is
// set. A file pi-setup cannot read as JSON (pi also takes comments) is
// replaced, its text kept in models.json.javo-bak. It returns what the file
// now holds, or undefined when there is none.
function ownModels(dir, provider, create) {
  const path = join(dir, 'models.json')
  const cur = readText(path)
  if (cur === undefined && !create) return undefined
  let models
  try {
    models = cur === undefined ? {} : JSON.parse(stripBom(cur))
  } catch {
    models = undefined
  }
  if (!isObject(models) || (models.providers !== undefined && !isObject(models.providers))) {
    if (cur !== undefined) writePrivate(dir, path + '.javo-bak', cur)
    models = {}
  }
  models.providers ??= {}
  delete models.providers[PROVIDER]
  dropKeyRefs(models)
  models.providers[PROVIDER] = provider
  const content = JSON.stringify(models, null, 2) + '\n'
  if (content !== cur) writePrivate(dir, path, content)
  return content
}

// ownAuth drops a stored javo credential (it would replace the key) and the
// key from every other stored credential. pi reads auth.json as plain JSON,
// so a file that does not parse gives pi nothing either.
function ownAuth(dir) {
  const path = join(dir, 'auth.json')
  const cur = readText(path)
  let auth
  try {
    auth = JSON.parse(stripBom(cur ?? ''))
  } catch {
    return
  }
  if (!isObject(auth)) return
  const before = JSON.stringify(auth)
  delete auth[PROVIDER]
  dropKeyRefs(auth)
  if (JSON.stringify(auth) !== before) writePrivate(dir, path, JSON.stringify(auth, null, 2) + '\n')
}

// signedIn is whether pi holds credentials of its own (/login): pi writes an
// empty auth file at its first start.
function signedIn(dir) {
  try {
    return Object.keys(JSON.parse(readText(join(dir, 'auth.json')) ?? '{}')).length > 0
  } catch {
    return true
  }
}

// ourSettings is cur with pi's default model set to want's, while pi still
// defaults to the javo provider (or names none); undefined when the person
// picked another provider. pi adds keys of its own (lastChangelogVersion),
// which are kept, and so is how the person has pi compact.
function ourSettings(cur, want) {
  let s
  try {
    s = JSON.parse(cur)
  } catch {
    return undefined
  }
  if (s.defaultProvider !== undefined && s.defaultProvider !== PROVIDER) return undefined
  const w = JSON.parse(want)
  return JSON.stringify({ ...s, ...w, compaction: { ...w.compaction, ...s.compaction } }, null, 2) + '\n'
}

// nextSettings writes settings.json while it is pi-setup's (removes it when
// there is no model) and returns what it wrote.
function nextSettings(dir, want, managed) {
  const name = 'settings.json'
  const path = join(dir, name)
  const cur = readText(path)
  let content = want?.[name]
  if (cur !== undefined && managed[name] !== sha(cur)) {
    // pi edits its settings itself; they stay ours while it defaults to javo.
    if (!managed[name] || !want) return undefined
    content = ourSettings(cur, want[name])
    if (content === undefined) return undefined
  }
  if (!want) {
    if (cur !== undefined) rmSync(path)
    return undefined
  }
  writePrivate(dir, path, content)
  return content
}

// pi shows what its write and edit tools put in a file with syntax
// highlighting, and a bash command (a heredoc's file included) as plain text
// (pi 1.4.0, core/tools/renderers/write.js and bash.js). APPEND_SYSTEM.md in
// the agent folder is added to pi's system prompt (docs/configuration.md);
// pi-system.md asks pi to write files with those tools. It is written while
// it is missing or still what pi-setup wrote last, so a person's own file is
// kept. Not the --append-system-prompt flag: that would hide the person's
// APPEND_SYSTEM.md from pi.
const APPEND_SYSTEM = 'APPEND_SYSTEM.md'
const appendSystem = () => readFileSync(new URL('./pi-system.md', import.meta.url), 'utf8')

function ownAppendSystem(dir, managed) {
  const path = join(dir, APPEND_SYSTEM)
  const cur = readText(path)
  if (cur !== undefined && managed[APPEND_SYSTEM] !== sha(cur)) return undefined
  const content = appendSystem()
  if (content !== cur) writePrivate(dir, path, content)
  return content
}

// MCP_SERVER is pi's MCP server for Tapas (docs/mcp.md): the helper's /mcp,
// which adds the app's token, so pi gets its owner's connectors (tools
// mcp__tapas__<connector>__<tool>) holding no token. The entry is always
// pi-setup's, rewritten on every start; the person's other servers are kept.
const MCP_SERVER = 'tapas'
const MCP_URL = new URL('mcp', HELPER_URL).href

// SKILL_TOOLS are internal/mcp's read tools of the person's skills
// (GET /api/skills, /api/skills/detail and /api/skills/version).
const SKILL_TOOLS = ['list_skills', 'get_skill', 'get_skill_version']

// MCP_ENTRY declares the connectors' tools to the model directly, so a
// connector call is a tool call of its own that the chat can draw (its
// service, an approval, a denial). Pi's default exposure, codemode, reaches
// them only from scripts, as one codemode call. The broker names a
// connector's tool <connector>__<tool>; Tapas's own tools have no __ and
// stay hidden, but for two kinds. propose_plan (internal/mcp,
// ProposePlanTool) is direct, so a change the agent proposes is a Tapas
// tool call whose plan the chat shows as a card, and so is report_gap
// (ReportGapTool), whose report the person approves the same way (the
// chat's /report asks for it). SKILL_TOOLS, the read tools of the
// person's skills, are direct too, so the chat manages them when asked
// (each change to one is a skill-change plan). APP_TOOLS, the read tools
// of the person's apps and jobs, take the admin's ai.agent.appTools
// (JAVO_AGENT_APP_TOOLS): hidden (also with no or another value), deferred
// (pi's tool_search finds them, and the server is described in the system
// prompt, DEFERRED_DESCRIPTION) or direct (declared on every request).
const MCP_ENTRY = {
  url: MCP_URL,
  exposure: 'hidden',
  toolExposure: { '*__*': 'direct', propose_plan: 'direct', report_gap: 'direct', ...Object.fromEntries(SKILL_TOOLS.map((t) => [t, 'direct'])) },
}

// APP_TOOLS are internal/mcp's read tools (the API's GET operations, in
// snake case) of the person's apps and jobs.
export const APP_TOOLS = ['list_workspaces', 'get_workspace', 'get_diagnosis', 'list_workspace_events', 'get_workspace_logs', 'list_shared', 'list_jobs', 'get_job']
const APP_EXPOSURES = new Set(['hidden', 'deferred', 'direct'])
const DEFERRED_DESCRIPTION = "Tapas, where this agent runs: the person's apps and jobs, already signed in as the person. Find a tool with tool_search: list apps, read one app, its diagnosis, events and logs, list jobs."

// mcpEntry is the tapas server's entry for appTools (JAVO_AGENT_APP_TOOLS)
// and hold.
function mcpEntry(appTools, hold) {
  const mode = APP_EXPOSURES.has(appTools) ? appTools : 'hidden'
  const entry = { ...MCP_ENTRY, toolExposure: { ...MCP_ENTRY.toolExposure } }
  if (mode !== 'hidden') for (const t of APP_TOOLS) entry.toolExposure[t] = mode
  if (mode === 'deferred') entry.description = DEFERRED_DESCRIPTION
  if (hold) entry.headers = HOLD_HEADERS
  return entry
}

// ownPublic is whether a server entry points at this platform's own public
// /mcp (publicURL is JAVO_URL): from the pod that address has no sign-in
// that works, and the tapas server is the same server with the person's
// access already. An agent once added one, and told the person to sign in.
function ownPublic(entry, publicURL) {
  if (!publicURL || !isObject(entry) || typeof entry.url !== 'string') return false
  try {
    const u = new URL(entry.url)
    return u.host === new URL(publicURL).host && u.pathname.replace(/\/+$/, '') === '/mcp'
  } catch {
    return false
  }
}

// HOLD_HEADERS ask Tapas to keep a write that needs approval open until the
// person decides (internal/mcp, HoldHeader), instead of answering with the
// plan. Only the chat asks (chat-start.sh sets JAVO_MCP_HOLD=approval): it
// shows the plan as a card while the call is open. In the terminal nothing
// would show it, so pi there gets the plan and its approve link.
const HOLD = 'approval'
const HOLD_HEADERS = { 'X-Javo-Hold': HOLD }

// OLD_FRAMES_URL is where the helper served Frames before Frames became one
// of Tapas's connectors: a frames entry pi-setup wrote with it is taken away.
const OLD_FRAMES_URL = new URL('frames', HELPER_URL).href

// ownMcp sets mcp.json's tapas server when tapas is true, and with tapas
// false takes away a tapas server pi-setup wrote, which would point at a
// helper that is not there. The organization's Frames are among the tapas
// server's tools; a frames server pi-setup once wrote (OLD_FRAMES_URL) is
// taken away, and a person's own frames server is kept. The tapas entry is
// Tapas's, rewritten on every start, and the person's other servers and
// settings are kept; a file with nothing of Tapas's to change is left byte
// for byte, and with nothing to write no file is made. A file that is not
// JSON, not an object, or whose mcpServers is not an object (an array,
// null, a string) is replaced, its text kept in mcp.json.javo-bak, when the
// tapas entry is set, and left alone otherwise. With hold the tapas entry
// also carries HOLD_HEADERS. appTools is JAVO_AGENT_APP_TOOLS (mcpEntry).
// Any entry for this platform's own public /mcp (publicURL, JAVO_URL) is
// taken away (ownPublic); a person's own entry on the helper, such as one
// pi mcp add made, is kept.
export function ownMcp(dir, tapas, hold, appTools, publicURL) {
  const path = join(dir, 'mcp.json')
  const cur = readText(path)
  if (cur === undefined && !tapas) return
  let cfg
  try {
    cfg = cur === undefined ? {} : JSON.parse(stripBom(cur))
  } catch {
    cfg = undefined
  }
  if (!isObject(cfg) || (cfg.mcpServers !== undefined && !isObject(cfg.mcpServers))) {
    if (!tapas) return
    if (cur !== undefined) writePrivate(dir, path + '.javo-bak', cur)
    cfg = {}
  }
  let changed = Boolean(tapas)
  if (tapas) {
    cfg.mcpServers ??= {}
    cfg.mcpServers[MCP_SERVER] = mcpEntry(appTools, hold)
  } else if (cfg.mcpServers?.[MCP_SERVER]?.url === MCP_URL) {
    delete cfg.mcpServers[MCP_SERVER]
    changed = true
  }
  if (cfg.mcpServers?.frames?.url === OLD_FRAMES_URL) {
    delete cfg.mcpServers.frames
    changed = true
  }
  for (const [name, entry] of Object.entries(isObject(cfg.mcpServers) ? cfg.mcpServers : {})) {
    if (name !== MCP_SERVER && ownPublic(entry, publicURL)) {
      delete cfg.mcpServers[name]
      changed = true
    }
  }
  if (!changed) return
  const content = JSON.stringify(cfg, null, 2) + '\n'
  if (content !== cur) writePrivate(dir, path, content)
}

// configure writes pi's files for env; limits is what modelLimits read for
// it, none by default.
export function configure(env, limits = {}) {
  const dir = agentDir(env)
  const want = wanted(env, limits)
  if (want) ownAuth(dir)
  const signed = signedIn(dir)
  let managed = {}
  try {
    managed = JSON.parse(readText(join(dir, MANAGED)) ?? '{}')
  } catch {
    managed = {}
  }
  const next = {}
  if (want) {
    const models = ownModels(dir, want.provider, !signed)
    if (models !== undefined) next['models.json'] = sha(models)
  } else {
    const path = join(dir, 'models.json')
    const cur = readText(path)
    if (cur !== undefined && managed['models.json'] === sha(cur)) rmSync(path)
  }
  const settings = signed ? undefined : nextSettings(dir, want, managed)
  if (settings !== undefined) next['settings.json'] = sha(settings)
  // The helper serves /mcp whenever it holds the app's API token
  // (JAVO_MCP_URL), with or without a model behind it: a person who signs
  // in to pi with their own provider still reaches their connectors.
  ownMcp(dir, Boolean(env.JAVO_MCP_URL) || (Boolean(want) && behindHelper(env.JAVO_AGENT_BASE_URL)), env.JAVO_MCP_HOLD === HOLD, env.JAVO_AGENT_APP_TOOLS, env.JAVO_URL)
  if (env.JAVO_MCP_HOLD === HOLD) ownPublicDir(dir, want)
  const append = ownAppendSystem(dir, managed)
  if (append !== undefined) next[APPEND_SYSTEM] = sha(append)
  if (Object.keys(next).length > 0 || existsSync(join(dir, MANAGED))) {
    writePrivate(dir, join(dir, MANAGED), JSON.stringify(next) + '\n')
  }
}

// PUBLIC_DIR is the agent folder, in the person's, of a pi that answers in
// a Slack channel (chat-public.mjs): the platform's model and nothing else,
// so none of the person's settings, instructions, servers or sign-ins.
// NO_MEMORY_HEADER (agentproxy.NoMemoryHeader) keeps their memories out of
// its model calls.
export const PUBLIC_DIR = 'public'
const NO_MEMORY_HEADER = 'Tapas-No-Memory'

function ownPublicDir(dir, want) {
  const own = join(dir, PUBLIC_DIR)
  rmSync(own, { recursive: true, force: true })
  if (!want) return
  const provider = { ...want.provider, headers: { [NO_MEMORY_HEADER]: '1' } }
  writePrivate(own, join(own, 'models.json'), JSON.stringify({ providers: { [PROVIDER]: provider } }, null, 2) + '\n')
  writePrivate(own, join(own, 'settings.json'), want['settings.json'])
}

// themeArgs are pi's flags for its colours. pi's default theme, "system",
// builds its palette from the colours the terminal reports; behind tmux part
// of that answer never comes, and pi stays in its grey placeholder, code
// included. So pi follows the page's light or dark look with its own
// palettes, unless the person picked a theme (settings.json "theme").
export function themeArgs(env) {
  try {
    if (JSON.parse(readText(join(agentDir(env), 'settings.json')) ?? '{}').theme) return []
  } catch {
    // An unreadable settings file names no theme.
  }
  return ['--use-theme', 'light/dark']
}

// firstStart reports whether this app (its pod's host name, which is the
// app's) has not yet run this first prompt, and records that it now has.
export function firstStart(env) {
  const prompt = env.JAVO_AGENT_PROMPT
  if (!prompt) return false
  const dir = join(env.HOME, '.javo', 'agent-prompts')
  const marker = join(dir, `${env.HOSTNAME || 'app'}-${sha(prompt).slice(0, 16)}`)
  if (existsSync(marker)) return false
  mkdirSync(dir, { recursive: true, mode: 0o700 })
  writeFileSync(marker, new Date().toISOString() + '\n', { mode: 0o600 })
  return true
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  try {
    if (process.argv[2] === 'first-start') {
      process.exit(firstStart(process.env) ? 0 : 1)
    }
    if (process.argv[2] === 'theme-args') {
      process.stdout.write(themeArgs(process.env).join(' ') + '\n')
      process.exit(0)
    }
    configure(process.env, await modelLimits(process.env))
  } catch (err) {
    process.stderr.write(`javo: could not set up pi's model (${err.message}); use /login in pi instead.\n`)
    process.exit(process.argv[2] === 'first-start' ? 1 : 0)
  }
}
