import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { FolderOpen, Share2 } from 'lucide-react'
import { useId, useState } from 'react'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { visibleText } from '../../lib/visibleText'
import { HomePicker } from '../files/HomePicker'
import type { Preview, Published } from './api'
import { EMPTY_FORM, publishBlocked, publishBody, PUBLISH_NOTICE, PublishDetails, type PublishForm } from './PublishDetails'
import { workflowKeys } from './queries'

/**
 * The publish dialog, for a job or a folder: the folder (proposed by the
 * server for a job, typed or picked from the home otherwise) is read
 * first, then what goes out is shown and Publish sends exactly that, by the
 * preview's plan. A folder changed in the field must be read again. Publish
 * off always comes with the action that fixes it next to the reason: read
 * the folder, or choose another.
 */
export function PublishDialog(props: {
  title: string
  /** The preview of folder, or of the job's own folder when undefined. */
  readPreview: (folder: string | undefined) => Promise<Preview>
  previewKey: readonly unknown[]
  /** True when the server proposes the folder (a job): it is read at once. */
  proposes: boolean
  send: (body: ReturnType<typeof publishBody>) => Promise<Published>
  onPublished: (p: Published) => void
  onClose: () => void
  /** Under the folder field, when the folder names no script. */
  hint: string
}) {
  const qc = useQueryClient()
  const folderId = useId()
  const [picking, setPicking] = useState(false)
  // typed is the field as the person left it; null until they touch it.
  const [typed, setTyped] = useState<string | null>(null)
  // read is the folder last read; undefined reads the job's own.
  const [read, setRead] = useState<string | undefined>(undefined)
  const [form, setForm] = useState<PublishForm>(EMPTY_FORM)
  const preview = useQuery({
    queryKey: [...props.previewKey, read ?? ''],
    enabled: props.proposes || read !== undefined,
    staleTime: 0,
    retry: false,
    queryFn: () => props.readPreview(read),
  })
  const field = typed ?? preview.data?.folder ?? read ?? ''
  const fresh = typed === null || typed.trim() === (read ?? preview.data?.folder)
  const current = (props.proposes || read !== undefined) && fresh ? preview : undefined
  const publish = useMutation({
    mutationFn: props.send,
    onSuccess: (p) => {
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
      props.onPublished(p)
    },
  })
  const readFolder = (folder: string) => {
    setTyped(folder)
    setRead(folder)
    setForm(EMPTY_FORM)
  }
  const reason = publishBlocked(current, form)
  // Publish off because the folder cannot be published, or none is given:
  // the fix is another folder, picked next to the reason. A folder typed and
  // not read yet has Read the folder beside it; what to fill in is in view.
  const fix =
    reason !== undefined && (current?.isError || (current === undefined && field.trim() === '')) ? (
      <Button size="sm" icon={FolderOpen} onClick={() => setPicking(true)}>
        Choose a folder
      </Button>
    ) : null
  // The picker takes the dialog's place while it is open: the dialog closes on Escape from anywhere, the picker's own Escape included.
  if (picking) {
    return (
      <HomePicker
        folders
        extensions={[]}
        acceptReason="A workflow is a folder"
        onChoose={(p) => {
          readFolder(p)
          setPicking(false)
        }}
        onClose={() => setPicking(false)}
      />
    )
  }
  const p = current?.data
  return (
    <Confirm
      title={props.title}
      body={PUBLISH_NOTICE}
      details={
        <>
          <div className="field">
            <label htmlFor={folderId}>Folder</label>
            <div className="publish-folder">
              <input id={folderId} className="input mono grow" value={field} placeholder="flows/sales" spellCheck={false} autoComplete="off" onChange={(e) => setTyped(e.target.value)} />
              <Button size="sm" icon={FolderOpen} onClick={() => setPicking(true)}>
                Choose
              </Button>
              <Button size="sm" disabled={field.trim() === '' || (fresh && current !== undefined)} onClick={() => readFolder(field.trim())}>
                Read the folder
              </Button>
            </div>
            <span className="muted small">{p?.script ? `The job runs ${visibleText(p.script)}.` : props.hint}</span>
          </div>
          <PublishDetails preview={current} form={form} onForm={setForm} />
        </>
      }
      confirm="Publish"
      icon={Share2}
      busy={publish.isPending}
      blocked={
        reason === undefined ? undefined : (
          <>
            {reason} {fix}
          </>
        )
      }
      error={publish.error}
      onConfirm={() => p && publish.mutate({ ...publishBody(p, form), ...(read ? { folder: read } : {}) })}
      onCancel={() => {
        publish.reset()
        props.onClose()
      }}
    />
  )
}
