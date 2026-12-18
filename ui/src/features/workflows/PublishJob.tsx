import { Share2 } from 'lucide-react'
import { useState } from 'react'
import type { JobDetail } from '../../api'
import { Button } from '../../components/Button'
import { visibleText } from '../../lib/visibleText'
import { workflowsApi, type Published } from './api'
import { PublishDialog } from './PublishDialog'
import { useSharingOn } from './queries'

/**
 * Publish on a job's page: the owner shares the folder of the job's file,
 * or of the script a command job runs, or a folder they choose, as the
 * next version of its workflow.
 */
export function PublishJob({ job }: { job: JobDetail }) {
  const sharing = useSharingOn()
  const [open, setOpen] = useState(false)
  const [published, setPublished] = useState<Published | null>(null)
  if (!sharing) return null
  return (
    <>
      <Button icon={Share2} onClick={() => setOpen(true)}>
        Publish
      </Button>
      {published && <span className="muted small">Published as version {published.version.version}.</span>}
      {open && (
        <PublishDialog
          title={`Publish ${visibleText(job.displayName)}?`}
          // Read again each time the dialog opens: the folder may have changed since.
          previewKey={['jobs', job.name, 'publish-preview']}
          readPreview={(folder) => workflowsApi.publishPreview(job.name, folder)}
          proposes
          hint="In your home folder. Tapas writes the workflow files the folder lacks from the job."
          send={(body) => workflowsApi.publish(job.name, body)}
          onPublished={(p) => {
            setPublished(p)
            setOpen(false)
          }}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  )
}
