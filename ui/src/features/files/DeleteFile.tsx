import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { HOME_PLACE, type HomeFolderRead } from '../../lib/files'
import { keys } from '../../lib/queries'
import { deleteHomeFile, fileKey } from './fileApi'

const split = (path: string) => {
  const at = path.lastIndexOf('/')
  return { dir: at < 0 ? '' : path.slice(0, at), name: path.slice(at + 1) }
}

/** Asks before a file of the home is deleted, deletes it, and takes it out of the listing of its folder. */
export function ConfirmDelete({ path, onDeleted, onCancel }: { path: string; onDeleted: () => void; onCancel: () => void }) {
  const qc = useQueryClient()
  const { dir, name } = split(path)
  const listing = keys.files(HOME_PLACE, dir)
  const del = useMutation({
    mutationFn: () => deleteHomeFile(path),
    onSuccess: () => {
      // Out of the listing at once, so the page does not show it while the folder is read again.
      qc.setQueryData<HomeFolderRead>(listing, (d) =>
        d?.kind === 'listed' ? { ...d, folder: { ...d.folder, entries: d.folder.entries.filter((e) => e.name !== name) } } : d,
      )
      onDeleted()
      qc.removeQueries({ queryKey: fileKey(path) })
    },
    // Also after a failure: the file may be gone already.
    onSettled: () => void qc.invalidateQueries({ queryKey: listing }),
  })
  return (
    <Confirm
      title={`Delete ${name}?`}
      body="The file is deleted from your home folder, and apps and workflows that use it no longer find it. This cannot be undone."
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
