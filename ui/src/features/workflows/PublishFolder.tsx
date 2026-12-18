import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { FolderOpen, Share2 } from 'lucide-react'
import { useId, useState } from 'react'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { visibleText } from '../../lib/visibleText'
import { HomePicker } from '../files/HomePicker'
import { workflowsApi } from './api'
import { EMPTY_FORM, publishBlocked, publishBody, PUBLISH_NOTICE, PublishDetails, type PublishForm } from './PublishDetails'
import { workflowKeys } from './queries'

/**
 * Publish a folder of the person's home that no job runs from. The folder is
 * read first (SKILL.md's name and description, what goes out, what is left
 * out); Publish waits for that, and a changed folder path must be read again,
 * so what goes out is the folder that was shown, by its plan.
 */
export function PublishFolder() {
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const [picking, setPicking] = useState(false)
  const [folder, setFolder] = useState('')
  const [read, setRead] = useState('')
  const [form, setForm] = useState<PublishForm>(EMPTY_FORM)
  const folderId = useId()
  const preview = useQuery({
    queryKey: ['workflows', 'folder-preview', read],
    enabled: open && read !== '',
    staleTime: 0,
    retry: false,
    queryFn: () => workflowsApi.folderPreview(read),
  })
  const current = read !== '' && read === folder.trim() ? preview : undefined
  const publish = useMutation({
    mutationFn: (body: ReturnType<typeof publishBody>) => workflowsApi.publishFolder({ folder: read, ...body }),
    onSuccess: () => {
      setOpen(false)
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
    },
  })
  // What the person filled in belongs to the folder read: another starts afresh.
  const readFolder = (p: string) => {
    setRead(p)
    setForm(EMPTY_FORM)
  }
  const close = () => {
    publish.reset()
    setOpen(false)
    setRead('')
  }
  return (
    <>
      <Button icon={Share2} onClick={() => setOpen(true)}>
        Publish a folder
      </Button>
      {publish.data && (
        <span className="muted small">
          Published {visibleText(publish.data.workflow.name)} as version {publish.data.version.version}.
        </span>
      )}
      {/* The picker takes the dialog's place while it is open: the dialog closes on Escape from anywhere, the picker's own Escape included. */}
      {open && picking && (
        <HomePicker
          folders
          extensions={[]}
          acceptReason="A workflow is a folder"
          onChoose={(p) => {
            setFolder(p)
            readFolder(p)
            setPicking(false)
          }}
          onClose={() => setPicking(false)}
        />
      )}
      {open && !picking && (
        <Confirm
          title="Publish a folder?"
          body={PUBLISH_NOTICE}
          details={
            <>
              <div className="field">
                <label htmlFor={folderId}>Folder</label>
                <div className="row">
                  <input id={folderId} className="input mono grow" value={folder} placeholder="flows/sales" spellCheck={false} autoComplete="off" onChange={(e) => setFolder(e.target.value)} />
                  <Button size="sm" icon={FolderOpen} onClick={() => setPicking(true)}>
                    Choose
                  </Button>
                  <Button size="sm" disabled={folder.trim() === ''} onClick={() => readFolder(folder.trim())}>
                    Read the folder
                  </Button>
                </div>
                <span className="muted small">In your home folder, holding SKILL.md, workflow.yaml, pixi.toml and pixi.lock.</span>
              </div>
              <PublishDetails preview={current} form={form} onForm={setForm} />
            </>
          }
          confirm="Publish"
          icon={Share2}
          busy={publish.isPending}
          blocked={publishBlocked(current, form)}
          error={publish.error}
          onConfirm={() => current?.data && publish.mutate(publishBody(current.data, form))}
          onCancel={close}
        />
      )}
    </>
  )
}
