import { Plus, Trash2 } from 'lucide-react'
import { Fragment, useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { Button } from '../../components/Button'
import { IconButton } from '../../components/IconButton'
import { SearchBox } from '../../components/SearchBox'
import { Switch } from '../../components/Switch'
import { fileViewUrl } from '../../lib/files'
import { problemText } from '../../lib/http'
import { useWarmHome } from '../../lib/queries'
import { HomeTree, useShowHidden } from './HomeTree'
import { ConfirmDelete } from './DeleteFile'
import { folderMayGo, saveHomeFile } from './fileApi'
import { folderCrumbs } from './FileView'

const join = (dir: string, name: string) => (dir ? `${dir}/${name}` : name)

/** A form for a new, empty file in dir; it opens the file once made. */
function NewFile({ dir, onDone }: { dir: string; onDone: () => void }) {
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const n = name.trim()
    if (!n || n === '.' || n === '..' || n.includes('/')) {
      setError('Give the file a name without a slash.')
      return
    }
    setBusy(true)
    try {
      await saveHomeFile(join(dir, n), '', null)
      navigate(`/files/view?path=${encodeURIComponent(join(dir, n))}`)
    } catch (err) {
      setError(problemText(err))
      setBusy(false)
    }
  }
  return (
    <form className="fb-new" onSubmit={(e) => void submit(e)}>
      <input className="input mono" aria-label="File name" placeholder="notes.md" value={name} autoFocus onChange={(e) => setName(e.target.value)} />
      <Button type="submit" variant="primary" disabled={busy}>
        Create
      </Button>
      <Button onClick={onDone}>Cancel</Button>
      {error && <span className="fb-err">{error}</span>}
    </form>
  )
}

/** The row that takes the place of the one el is in, and of what is open under it: the next, else the one before. */
function rowBeside(el: HTMLElement): HTMLElement | undefined {
  const row = el.closest<HTMLElement>('[role=treeitem]')
  const rows = [...(el.closest('[role=tree]')?.querySelectorAll<HTMLElement>('[role=treeitem]') ?? [])]
  const i = rows.findIndex((r) => r === row)
  const level = (r?: HTMLElement | null) => Number(r?.getAttribute('aria-level'))
  return rows.slice(i + 1).find((r) => level(r) <= level(row)) ?? rows[i - 1]
}

/**
 * The home folder as a tree: folders open in place, files in the file view.
 * The folder last opened is where a new file goes, and the address names it.
 */
export function FilesPage() {
  useWarmHome()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const dir = params.get('path') ?? ''
  const [query, setQuery] = useState('')
  const [showHidden, setShowHidden] = useShowHidden()
  const [creating, setCreating] = useState(false)
  // The file or folder a delete is asked for, the button that asked, and the row the focus goes to once it is gone.
  const [deleting, setDeleting] = useState<{ path: string; name: string; kind: 'file' | 'dir'; button: HTMLElement; beside?: HTMLElement } | null>(null)
  const [deleted, setDeleted] = useState('')
  const crumbs = folderCrumbs(dir)

  return (
    <>
      <div className="page-top">
        <div>
          <h1>Files</h1>
          <p>Your home folder. Open a file to read it, or to edit a text file.</p>
        </div>
        <Button variant="primary" icon={Plus} onClick={() => setCreating(true)}>
          New file
        </Button>
      </div>
      <div className="page-bar">
        <nav className="crumbs" aria-label="Breadcrumbs">
          {crumbs.map((c, i) => (
            <Fragment key={c.to}>
              {i > 0 && ' / '}
              {i === crumbs.length - 1 ? <span aria-current="page">{c.label}</span> : <Link to={c.to}>{c.label}</Link>}
            </Fragment>
          ))}
        </nav>
        <div className="page-tools">
          <Switch label="Show hidden files and folders" checked={showHidden} onChange={setShowHidden} />
          <SearchBox label="Search files" value={query} onChange={setQuery} />
        </div>
      </div>
      {creating && <NewFile dir={dir} onDone={() => setCreating(false)} />}
      <p className="fb-said" role="status">
        {deleted && `Deleted ${deleted}`}
      </p>
      <div className="fb-list">
        <HomeTree
          label="Your home"
          query={query}
          showHidden={showHidden}
          meta
          openAt={dir ? [`${dir}/`] : []}
          reveal={dir || undefined}
          look={(e) => ({
            selected: e.path === dir ? true : undefined,
            className: e.path === dir ? 'sel' : undefined,
            trail:
              e.kind === 'file' || folderMayGo(e.path) ? (
                <IconButton
                  icon={Trash2}
                  label={e.kind === 'file' ? `Delete ${e.name}` : `Delete the folder ${e.name}`}
                  onClick={(ev) => {
                    setDeleted('')
                    setDeleting({ path: e.path, name: e.name, kind: e.kind, button: ev.currentTarget, beside: rowBeside(ev.currentTarget) })
                  }}
                />
              ) : (
                <span className="fb-nokey" />
              ),
          })}
          onActivate={(e, toggle) => {
            if (e.kind === 'file') {
              navigate(fileViewUrl(e.path))
              return
            }
            toggle()
            navigate(`/files?path=${encodeURIComponent(e.path)}`, { replace: true })
          }}
        />
      </div>
      {deleting && (
        <ConfirmDelete
          path={deleting.path}
          kind={deleting.kind}
          onDeleted={() => {
            setDeleted(deleting.name)
            // The address named the folder, or one in it: its parent is open now.
            if (`${dir}/`.startsWith(`${deleting.path}/`)) {
              navigate(`/files?path=${encodeURIComponent(deleting.path.slice(0, deleting.path.lastIndexOf('/')))}`, { replace: true })
            }
            setDeleting(null)
            deleting.beside?.focus()
          }}
          onCancel={() => {
            setDeleting(null)
            deleting.button.focus()
          }}
        />
      )}
    </>
  )
}
