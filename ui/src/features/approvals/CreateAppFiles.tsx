import { ChevronDown } from 'lucide-react'
import { useId, useState } from 'react'
import { formatSize } from '../../lib/files'
import { visibleLines, visibleText } from '../../lib/visibleText'

/** One file a create-app plan writes: its path in the app's folder, its size, and its text when it came as text. */
export interface PlanFile {
  path: string
  size: number
  text?: string
}

/** A param that holds a JSON object, as an object; anything else is none. */
function object(raw: string | undefined): Record<string, unknown> {
  try {
    const v: unknown = JSON.parse(raw ?? '')
    return v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}

/** The bytes that base64 text decodes to. */
const decodedSize = (b64: string) => Math.floor((b64.length * 3) / 4) - (b64.endsWith('==') ? 2 : b64.endsWith('=') ? 1 : 0)

/** The files a create-app plan writes, from the params Tapas pinned (files as text, filesBase64 as base64), by path. */
export function planFiles(params: Record<string, string> | null | undefined): PlanFile[] {
  const out: PlanFile[] = []
  for (const [path, v] of Object.entries(object(params?.files))) {
    if (typeof v === 'string') out.push({ path, size: new TextEncoder().encode(v).length, text: v })
  }
  for (const [path, v] of Object.entries(object(params?.filesBase64))) {
    if (typeof v === 'string') out.push({ path, size: decodedSize(v) })
  }
  return out.sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0))
}

/** One file: its path and size, and for a text file a button that shows its text, as plain text. */
function FileRow({ file }: { file: PlanFile }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const path = visibleText(file.path)
  return (
    <div className="wide">
      <dt>{path}</dt>
      <dd>
        {formatSize(file.size)}
        {file.text !== undefined && (
          <button type="button" className="det-btn" aria-label={`${open ? 'Hide' : 'Show'} ${path}`} aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
            {open ? 'Hide' : 'Show'}
            <ChevronDown size={14} aria-hidden="true" />
          </button>
        )}
        {open && file.text !== undefined && (
          <pre id={id} tabIndex={0}>
            {visibleLines(file.text)}
          </pre>
        )}
      </dd>
    </div>
  )
}

/**
 * What a create-app plan writes before it makes the app: the new folder, then
 * each file with its size. A text file opens as plain text, never as a page,
 * so the person reads exactly what is written.
 */
export function CreateAppFiles({ folder, files }: { folder: string; files: PlanFile[] }) {
  return (
    <div className="rq-sum">
      <p className="say">
        Writes {files.length === 1 ? 'this file' : `these ${files.length} files`} to <code>{visibleText(folder)}</code>, a new folder of your home:
      </p>
      <dl className="rq-fields" role="group" aria-label="Files it writes">
        {files.map((f) => (
          <FileRow key={f.path} file={f} />
        ))}
      </dl>
    </div>
  )
}
