import { fileViewUrl, rawFileUrl } from '../../lib/files'
import { HOME_DIR } from '../../lib/homeLinks'

/**
 * The file of the home that an address in a Markdown file names, as a path
 * from the home: an address relative to dir (the file's folder), or a path
 * under the pod's home folder. A folder keeps its closing slash, and the home
 * itself is "". Null for anything else: another site, another page of Tapas,
 * a place in the same file, or a path that climbs out of the home.
 */
export function homeTarget(url: string, dir: string): string | null {
  // Browsers read a backslash as a slash, so it is never a file name here.
  if (!url || url.startsWith('#') || url.includes('\\') || /^[a-z][a-z0-9+.-]*:/i.test(url)) return null
  let from = dir
  let rest = url.replace(/[?#].*$/, '')
  if (rest.startsWith('/')) {
    if (rest !== HOME_DIR && !rest.startsWith(`${HOME_DIR}/`)) return null
    from = ''
    rest = rest.slice(HOME_DIR.length + 1)
  }
  const parts = from ? from.split('/') : []
  for (const raw of rest.split('/')) {
    let part: string
    try {
      part = decodeURIComponent(raw)
    } catch {
      return null
    }
    // An escaped slash is not one name.
    if (part.includes('/')) return null
    if (part === '' || part === '.') continue
    if (part !== '..') parts.push(part)
    else if (parts.pop() === undefined) return null
  }
  const path = parts.join('/')
  return path && rest.endsWith('/') ? `${path}/` : path
}

/**
 * Where an address in a Markdown file of the home goes, for the attribute it
 * is in. A link (href) to a home file opens the file view, one to a folder
 * the file browser, and any other link stays as written. Every other
 * attribute loads something into the page (a picture's src), so it is served
 * only from the home: an address elsewhere becomes empty and nothing is
 * fetched.
 */
export function markdownUrl(url: string, key: string, dir: string): string {
  const target = homeTarget(url, dir)
  if (key !== 'href') return target ? rawFileUrl(target) : ''
  if (target === null) return url
  if (target === '') return '/files'
  return target.endsWith('/') ? `/files?path=${encodeURIComponent(target.slice(0, -1))}` : fileViewUrl(target)
}
