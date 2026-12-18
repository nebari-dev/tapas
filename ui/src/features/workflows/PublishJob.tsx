import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Share2 } from 'lucide-react'
import { useState } from 'react'
import type { JobDetail } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { visibleText } from '../../lib/visibleText'
import { workflowsApi } from './api'
import { previewReady, PUBLISH_NOTICE, PublishDetails } from './PublishDetails'
import { useSharingOn, workflowKeys } from './queries'

/** Publish on a job's page: the owner shares the job's folder as the next version of its workflow. */
export function PublishJob({ job }: { job: JobDetail }) {
  const sharing = useSharingOn()
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const [changes, setChanges] = useState('')
  // Read again each time the dialog opens: the folder may have changed since.
  const preview = useQuery({ queryKey: ['jobs', job.name, 'publish-preview'], enabled: open, staleTime: 0, queryFn: () => workflowsApi.publishPreview(job.name) })
  const publish = useMutation({
    mutationFn: (plan: string) => workflowsApi.publish(job.name, { changes, plan }),
    onSuccess: () => {
      setOpen(false)
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
    },
  })
  if (!sharing) return null
  return (
    <>
      <Button icon={Share2} onClick={() => setOpen(true)}>
        Publish
      </Button>
      {publish.data && <span className="muted small">Published as version {publish.data.version.version}.</span>}
      {open && (
        <Confirm
          title={`Publish ${visibleText(job.displayName)}?`}
          body={PUBLISH_NOTICE}
          details={<PublishDetails preview={preview} changes={changes} onChanges={setChanges} />}
          confirm="Publish"
          icon={Share2}
          busy={publish.isPending || !previewReady(preview)}
          error={publish.error}
          onConfirm={() => preview.data && publish.mutate(preview.data.plan)}
          onCancel={() => {
            publish.reset()
            setOpen(false)
          }}
        />
      )}
    </>
  )
}
