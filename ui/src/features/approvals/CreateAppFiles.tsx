import { useQuery } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { useId, useState } from 'react'
import { getPlanFile } from '../../api'
import { formatSize } from '../../lib/files'
import { visibleLines, visibleText } from '../../lib/visibleText'

/** One file a create-app plan writes, as the plan lists it: its path in the app's folder, its size, and whether it is text. */
export interface PlanFile {
  path: string
  size: number
  text: boolean
}

/** The files a create-app plan writes, from the list Tapas pinned (param fileList), by path; none for any other plan. */
export function planFiles(params: Record<string, string> | null | undefined): PlanFile[] {
  let v: unknown
  try {
    v = JSON.parse(params?.fileList ?? '[]')
  } catch {
    return []
  }
  if (!Array.isArray(v)) return []
  return v
    .filter((f): f is PlanFile => typeof f?.path === 'string' && typeof f?.size === 'number' && typeof f?.text === 'boolean')
    .sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0))
}

/** The text of one file, read from the plan when the person opens it. */
function FileText({ plan, path, id }: { plan: string; path: string; id: string }) {
  const q = useQuery({
    queryKey: ['plan-file', plan, path],
    queryFn: async ({ signal }) => (await getPlanFile({ path: { id: plan }, query: { path }, parseAs: 'text', signal, throwOnError: true })).data as unknown as string,
    staleTime: Infinity,
  })
  if (q.isPending) return <p className="say" id={id}>Reading…</p>
  if (q.isError) return <p className="say" id={id}>This file could not be read. Nothing is written until you approve.</p>
  return (
    <pre id={id} tabIndex={0}>
      {visibleLines(q.data)}
    </pre>
  )
}

/** One file: its path and size, and for a text file a button that shows its text, as plain text. */
function FileRow({ plan, file }: { plan: string; file: PlanFile }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const path = visibleText(file.path)
  return (
    <div className="wide">
      <dt>{path}</dt>
      <dd>
        {formatSize(file.size)}
        {file.text && (
          <button type="button" className="det-btn" aria-label={`${open ? 'Hide' : 'Show'} ${path}`} aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
            {open ? 'Hide' : 'Show'}
            <ChevronDown size={14} aria-hidden="true" />
          </button>
        )}
        {open && <FileText plan={plan} path={file.path} id={id} />}
      </dd>
    </div>
  )
}

/**
 * What a create-app plan writes before it makes the app: the new folder, then
 * each file with its size. A text file is read when opened and shown as plain
 * text, never as a page, so the person reads exactly what is written.
 */
export function CreateAppFiles({ plan, folder, files }: { plan: string; folder: string; files: PlanFile[] }) {
  return (
    <div className="rq-sum">
      <p className="say">
        Writes {files.length === 1 ? 'this file' : `these ${files.length} files`} to <code>{visibleText(folder)}</code>, a new folder of your home:
      </p>
      <dl className="rq-fields" role="group" aria-label="Files it writes">
        {files.map((f) => (
          <FileRow key={f.path} plan={plan} file={f} />
        ))}
      </dl>
    </div>
  )
}
