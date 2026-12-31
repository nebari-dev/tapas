import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { HOME_PLACE, type HomeFolderRead } from '../../lib/files'
import { keys, useHomeFolder, useWorkspaces } from '../../lib/queries'
import { useJobs } from '../jobs/queries'
import { deleteHomeFile, deleteHomeFolder, fileKey } from './fileApi'
import { usedBy } from './usedBy'

const split = (path: string) => {
  const at = path.lastIndexOf('/')
  return { dir: at < 0 ? '' : path.slice(0, at), name: path.slice(at + 1) }
}

/** Asks before a file or a folder of the home is deleted, deletes it, and takes it out of the listing of its folder. */
export function ConfirmDelete({ path, kind = 'file', onDeleted, onCancel }: { path: string; kind?: 'file' | 'dir'; onDeleted: () => void; onCancel: () => void }) {
  const qc = useQueryClient()
  const { dir, name } = split(path)
  const folder = kind === 'dir'
  const listing = keys.files(HOME_PLACE, dir)
  const inside = useHomeFolder(path, folder).data
  const holds = inside?.kind === 'listed' ? inside.folder : undefined
  const del = useMutation({
    mutationFn: () => (folder ? deleteHomeFolder(path) : deleteHomeFile(path)),
    onSuccess: () => {
      // Out of the listing at once, so the page does not show it while the folder is read again.
      qc.setQueryData<HomeFolderRead>(listing, (d) =>
        d?.kind === 'listed' ? { ...d, folder: { ...d.folder, entries: d.folder.entries.filter((e) => e.name !== name) } } : d,
      )
      onDeleted()
      // What was read of it, and of what a folder held.
      const gone = (p: unknown) => p === path || (typeof p === 'string' && p.startsWith(`${path}/`))
      qc.removeQueries({ predicate: ({ queryKey: k }) => (k[0] === fileKey(path)[0] && gone(k[1])) || (k[0] === listing[0] && k[1] === HOME_PLACE && gone(k[2])) })
    },
    // Also after a failure: it may be gone already, or a folder in part.
    onSettled: () => void qc.invalidateQueries({ queryKey: listing }),
  })
  return (
    <Confirm
      title={folder ? `Delete the folder ${name}?` : `Delete ${name}?`}
      body={
        folder
          ? 'The folder and everything in it are deleted from your home folder, and apps and workflows that use them no longer find them. This cannot be undone.'
          : 'The file is deleted from your home folder, and apps and workflows that use it no longer find it. This cannot be undone.'
      }
      details={
        <>
          {holds && <HoldsLine count={holds.entries.length} more={holds.truncated} />}
          <UsedLine path={path} />
        </>
      }
      confirm="Delete"
      icon={Trash2}
      danger
      busy={del.isPending}
      error={del.error ?? undefined}
      onConfirm={() => del.mutate()}
      onCancel={onCancel}
    />
  )
}

/** How many apps and workflows UsedLine names before it only counts the rest. */
const NAMED = 5

/** Which of the person's apps and workflows name path: a warning, since the delete may be what they want. */
function UsedLine({ path }: { path: string }) {
  const apps = useWorkspaces()
  const jobs = useJobs()
  // What is known is said even when one of the lists could not be read.
  const users = usedBy(path, apps.data ?? [], jobs.data ?? [])
  const named = users.slice(0, NAMED).map((u) => `the ${u.kind} ${u.name}`)
  if (users.length > NAMED) named.push(`${users.length - NAMED} more`)
  const last = named.pop()
  return (
    <>
      {last && <p className="tight small del-used">In use by {named.length ? `${named.join(', ')} and ${last}` : last}.</p>}
      {(apps.isError || jobs.isError) && <p className="tight small">Could not check which apps and workflows use it.</p>}
    </>
  )
}

/** How much is directly in a folder, so a full one is not taken for an empty one. */
function HoldsLine({ count, more }: { count: number; more: boolean }) {
  if (count === 0) return <p className="tight small">It is empty.</p>
  return (
    <p className="tight small">
      It holds {more && 'more than '}
      {count} {count === 1 ? 'item' : 'items'}, hidden ones included.
    </p>
  )
}

/** The file view's Delete: once the file is gone, its folder opens. */
export function DeleteButton({ path }: { path: string }) {
  const navigate = useNavigate()
  const [asking, setAsking] = useState(false)
  const button = useRef<HTMLButtonElement>(null)
  const { dir } = split(path)
  return (
    <>
      <Button ref={button} icon={Trash2} onClick={() => setAsking(true)}>
        Delete
      </Button>
      {asking && (
        <ConfirmDelete
          path={path}
          onDeleted={() => navigate(dir ? `/files?path=${encodeURIComponent(dir)}` : '/files', { replace: true })}
          onCancel={() => {
            setAsking(false)
            button.current?.focus()
          }}
        />
      )}
    </>
  )
}
