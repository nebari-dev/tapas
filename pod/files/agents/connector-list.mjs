// A pi extension that tells pi which of the person's accounts are connected:
// a line for each at the end of what pi's tool_search says of itself, with
// the account's name and what its tools are called. pi-setup.mjs keeps the
// tools themselves out of every request (MCP_ENTRY): pi loads those it needs
// with tool_search. The terminal's pi loads this file (pi-start.sh); the
// chat's gets the same from chat-connectors.mjs, without the connectors
// turned off there.
//
// Not a section of the system prompt: pi waits for its MCP servers only
// after the before_agent_start handlers of extensions like this one, so the
// first request would lack the list, and the second start differently from
// the first (pi 1.4.0). prepareLoadout (docs/extensions.md) runs after that.
//
// The list is made from the tools the tapas server gave pi, which are those
// Tapas's broker offers the person, so it names what is connected now and
// needs no list of its own. Of a tool only its name goes in, which pi has
// reduced to letters, digits and _, and never the rest of its description.
import { createToolSearchExtension } from '@earendil-works/pi-coding-agent'
import { SERVER } from './chat-results.mjs'

const PREFIX = `mcp__${SERVER}__`
export const SLUG = /^[a-z][a-z0-9]{1,30}$/
/** The characters of tool names a connector's line has at most. */
const NAMES = 900

/** The connector a pi tool belongs to, by its slug, or undefined for any other tool. */
export function slugOf(toolName) {
  if (typeof toolName !== 'string' || !toolName.startsWith(PREFIX)) return undefined
  const rest = toolName.slice(PREFIX.length)
  const cut = rest.indexOf('__')
  const slug = cut > 0 ? rest.slice(0, cut) : ''
  return SLUG.test(slug) ? slug : undefined
}

const INTRO =
  "The person's connected accounts, each with how its tools' names start and what they are. They are not declared to you yet: " +
  'load the ones you need with tool_search, by the account and what to do ("github list issues"), then call them.'

/** names on one line, as many as fit. */
function fit(names) {
  let n = 0
  for (let size = 0; n < names.length && (size += names[n].length + 2) <= NAMES; ) n++
  return names.slice(0, n).join(', ') + (n < names.length ? `, and ${names.length - n} more` : '')
}

/** The list for tools ({name, description}); "" when no account is connected. */
export function listed(tools) {
  const accounts = new Map()
  for (const { name, description } of tools) {
    const slug = slugOf(name)
    if (!slug) continue
    // The broker starts each description with the connector's name (offered,
    // internal/connectors/broker/tools.go).
    if (!accounts.has(slug)) accounts.set(slug, { title: /^(.{1,100}?): /.exec(description)?.[1] ?? slug, names: [] })
    accounts.get(slug).names.push(name.slice(PREFIX.length + slug.length + 2))
  }
  if (accounts.size === 0) return ''
  return [INTRO, ...[...accounts].map(([slug, { title, names }]) => `- ${title} (${PREFIX}${slug}__): ${fit(names)}`)].join('\n')
}

/**
 * Registers pi's own tool_search in place of the built-in one (docs/mcp.md),
 * with the list, and without the tools isOff names: the built-in one finds
 * and loads any tool that is not active.
 */
export function searchConnectors(pi, isOff = () => false) {
  const view = {
    registerTool: (tool) =>
      pi.registerTool({
        ...tool,
        prepareLoadout: ({ registered, getExposure }) => {
          const list = listed(registered.filter((t) => getExposure(t.name) !== 'hidden' && !isOff(t.name)))
          return list ? { descriptions: { [tool.name]: `${tool.description}\n\n${list}` } } : {}
        },
      }),
    getActiveTools: () => pi.getActiveTools(),
    setActiveTools: (names) => pi.setActiveTools(names),
    getAllTools: () => pi.getAllTools().filter((tool) => !isOff(tool.name)),
  }
  // Not while pi loads: it would warn the person at every start that the
  // built-in one was not loaded. Of two tools with one name pi takes the
  // first extension's, and its own extensions come last.
  pi.on('session_start', () => createToolSearchExtension()(view))
}

export default function (pi) {
  searchConnectors(pi)
}
