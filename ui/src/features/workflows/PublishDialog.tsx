import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { FolderOpen, Share2 } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { HomePicker } from '../files/HomePicker'
import type { Preview, Published } from './api'
import { EMPTY_FORM, publishBlocked, publishBody, PUBLISH_CHECKED, PUBLISH_NOTICE, PublishDetails, type PublishForm } from './PublishDetails'
import { workflowKeys } from './queries'

/**
 * The publish dialog, for a job or a folder. A job's folder is the one the
 * server finds from the job, shown as one line with its files, and Publish
 * is on as soon as it is read; only when the server finds none, or refuses
 * it, is another folder offered. A folder publish reads the folder typed or
 * picked by itself. What goes out is what was shown, by the preview's plan.
 * For a job a coding agent made, Publish itself says the person checked
 * what it runs. Publish off always comes with what fixes it: another
 * folder, or what it does to say again.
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
  /** Under the folder field of a folder publish. */
  hint?: string
}) {
  const qc = useQueryClient()
  const folderId = useId()
  const [picking, setPicking] = useState(false)
  // typed is the folder field (a folder publish only).
  const [typed, setTyped] = useState('')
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
  const readFolder = (folder: string) => {
    setRead(folder)
    setForm(EMPTY_FORM)
  }
  // A typed folder is read by itself once typing pauses: no button to press.
  useEffect(() => {
    const folder = typed.trim()
    if (props.proposes || folder === '' || folder === read) return
    const t = setTimeout(() => readFolder(folder), 400)
    return () => clearTimeout(t)
  }, [typed, read, props.proposes])
  const current = props.proposes ? preview : read !== undefined && read === typed.trim() ? preview : undefined
  const publish = useMutation({
    mutationFn: props.send,
    onSuccess: (p) => {
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
      props.onPublished(p)
    },
  })
  const waiting = !props.proposes && typed.trim() !== '' && current === undefined
  const seconds = useSecondsWhile(!!current?.isFetching)
  const blocked = waiting ? 'Reading the folder' : publishBlocked(current, form)
  // A slow folder counts up, so the person sees it is still being read; the
  // server stops a read that takes too long and says why.
  const reason = blocked === 'Reading the folder' && seconds > 0 ? `Reading the folder (${seconds} s)` : blocked
  // Publish off because the folder cannot be published, or none is given:
  // the fix is another folder, picked right there. Anything else to do is
  // in view (what it does, to say again).
  const fix =
    reason !== undefined && !waiting && (current === undefined || current.isError) ? (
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
          setTyped(p)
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
          {!props.proposes && (
            <div className="field">
              <label htmlFor={folderId}>Folder</label>
              <div className="publish-folder">
                <input id={folderId} className="input mono grow" value={typed} placeholder="flows/sales" spellCheck={false} autoComplete="off" onChange={(e) => setTyped(e.target.value)} />
                <Button size="sm" icon={FolderOpen} onClick={() => setPicking(true)}>
                  Choose
                </Button>
              </div>
              <span className="muted small">{props.hint}</span>
            </div>
          )}
          <PublishDetails preview={current} form={form} onForm={setForm} from={props.proposes ? "the job's folder" : 'this folder'} />
        </>
      }
      confirm={p?.agentMade ? PUBLISH_CHECKED : 'Publish'}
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

/** Whole seconds since on became true, 0 while it is false. */
function useSecondsWhile(on: boolean): number {
  const [seconds, setSeconds] = useState(0)
  useEffect(() => {
    setSeconds(0)
    if (!on) return
    const started = Date.now()
    const t = setInterval(() => setSeconds(Math.floor((Date.now() - started) / 1000)), 1000)
    return () => clearInterval(t)
  }, [on])
  return seconds
}
