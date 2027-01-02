import type { JobView, Workspace } from '../../api'
import { HOME_DIR } from '../../lib/homeLinks'

/** An app or workflow of the person that names a path of their home. */
export interface User {
  kind: 'app' | 'workflow'
  name: string
}

/** path without . and .. steps; null when it climbs out of the home. */
function clean(path: string): string | null {
  const out: string[] = []
  for (const part of path.split('/')) {
    if (part === '' || part === '.') continue
    if (part !== '..') out.push(part)
    else if (out.pop() === undefined) return null
  }
  return out.join('/')
}

/** word as a path of the home, read from the folder at; null for one elsewhere. */
function inHome(word: string, at: string): string | null {
  for (const home of [HOME_DIR, '~', '$HOME', '${HOME}', '{{.Home}}']) {
    if (word === home) return ''
    if (word.startsWith(`${home}/`)) return clean(word.slice(home.length + 1))
  }
  return word.startsWith('/') ? null : clean(`${at}/${word}`)
}

/** The words of a command that may be paths, without quotes, operators and the option or variable they are the value of. */
const words = (command: string) => command.split(/[\s"'`()<>;|&=]+/).filter((w) => w && !w.startsWith('-'))

const parent = (path: string) => (path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '')

function pathsOfApp(w: Workspace): (string | null)[] {
  // The file of an app from Git is in its clone, not in the home, and so is what its command names.
  const own = w.source ? [] : [w.file, ...words(w.command ?? '').flatMap((c) => [...new Set([parent(w.file), w.file])].map((at) => inHome(c, at)))]
  const agent = w.folders ? [w.folders.project, ...(w.folders.grants ?? []).map((g) => g.path)].map((p) => inHome(p, '')) : []
  return [...own, ...agent]
}

/**
 * The person's apps and workflows that name path, or something in it: the
 * file or folder they open, what an agent was let into, a path in their
 * command. What their code reads by itself is not known here.
 */
export function usedBy(path: string, apps: Workspace[], jobs: JobView[]): User[] {
  const hit = (p: string | null) => !!p && (p === path || p.startsWith(`${path}/`))
  return [
    ...apps.filter((w) => pathsOfApp(w).some(hit)).map((w): User => ({ kind: 'app', name: w.displayName })),
    ...jobs.filter((j) => [j.source, ...words(j.command ?? '').map((c) => inHome(c, ''))].some(hit)).map((j): User => ({ kind: 'workflow', name: j.displayName })),
  ]
}
