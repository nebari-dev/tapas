import { useMutation, useQuery, useQueryClient, type UseQueryResult } from '@tanstack/react-query'
import { Share2 } from 'lucide-react'
import { useId, useState } from 'react'
import type { JobDetail } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { workflowsApi, type PublishPreview } from './api'
import { BundleFiles } from './BundleFiles'
import { useSharingOn, workflowKeys } from './queries'

/** The dialog's body: the workflow SKILL.md names, what goes out, what is left out, what is refused, and what changed in the owner's words. */
function PublishDetails({ preview, changes, onChanges }: { preview: UseQueryResult<PublishPreview>; changes: string; onChanges: (v: string) => void }) {
  const changesId = useId()
  const p = preview.data
  return (
    <>
      {preview.isError && <span className="errmsg">{problemText(preview.error)}</span>}
      {!p && !preview.isError && <span className="muted">Reading the folder</span>}
      {p && (p.refused?.length ?? 0) > 0 && (
        <div className="stack">
          <span className="errmsg">These files look like credentials. Move them out of the folder, or exclude them in pixi.toml under [tool.nebi.bundle], then publish.</span>
          <ul className="plain" aria-label="Looks like credentials">
            {p.refused?.map((f) => (
              <li key={f}>
                <code>{visibleText(f)}</code>
              </li>
            ))}
          </ul>
        </div>
      )}
      {p && (
        <>
          <dl className="values" role="group" aria-label="From SKILL.md">
            <div>
              <dt>Name</dt>
              <dd>{visibleText(p.name)}</dd>
            </div>
            <div>
              <dt>What it does</dt>
              <dd>{visibleText(p.description)}</dd>
            </div>
          </dl>
          <span className="muted small">Files that go out, as they are now</span>
          <BundleFiles files={p.files} label="Files that go out" />
          {p.left.length > 0 && (
            <>
              <span className="muted small">Left out (.git, ignored files and pixi.toml's exclude list)</span>
              <ul className="plain muted small" aria-label="Left out">
                {p.left.map((f) => (
                  <li key={f}>{visibleText(f)}</li>
                ))}
              </ul>
            </>
          )}
        </>
      )}
      <div className="field">
        <label htmlFor={changesId}>What changed</label>
        <input id={changesId} value={changes} maxLength={2000} onChange={(e) => onChanges(e.target.value)} />
      </div>
    </>
  )
}

/** Publish on a job's page: the owner shares the job's folder as the next version of its workflow. */
export function PublishJob({ job }: { job: JobDetail }) {
  const sharing = useSharingOn()
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const [changes, setChanges] = useState('')
  // Read again each time the dialog opens: the folder may have changed since.
  const preview = useQuery({ queryKey: ['jobs', job.name, 'publish-preview'], enabled: open, staleTime: 0, queryFn: () => workflowsApi.publishPreview(job.name) })
  const publish = useMutation({
    mutationFn: (tag: string) => workflowsApi.publish(job.name, { changes, tag }),
    onSuccess: () => {
      setOpen(false)
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
    },
  })
  if (!sharing) return null
  const refused = (preview.data?.refused?.length ?? 0) > 0
  return (
    <>
      <Button icon={Share2} onClick={() => setOpen(true)}>
        Publish
      </Button>
      {publish.data && <span className="muted small">Published as version {publish.data.version.version}.</span>}
      {open && (
        <Confirm
          title={`Publish ${visibleText(job.displayName)}?`}
          body="Everyone who can make workflows can read the files below and install their own copy, which runs as them. A version holds the folder's files as they are now (notebooks without their outputs), never its secrets, variables, outputs or connector approvals, and it never changes."
          details={<PublishDetails preview={preview} changes={changes} onChanges={setChanges} />}
          confirm="Publish"
          icon={Share2}
          busy={publish.isPending || !preview.data || preview.isFetching || refused}
          error={publish.error}
          onConfirm={() => preview.data && publish.mutate(preview.data.tag)}
          onCancel={() => {
            publish.reset()
            setOpen(false)
          }}
        />
      )}
    </>
  )
}
