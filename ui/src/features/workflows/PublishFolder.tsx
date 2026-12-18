import { Share2 } from 'lucide-react'
import { useState } from 'react'
import { Button } from '../../components/Button'
import { visibleText } from '../../lib/visibleText'
import { workflowsApi, type Published } from './api'
import { PublishDialog } from './PublishDialog'

/**
 * Publish a folder of the person's home that no job runs from. The folder is
 * read first (SKILL.md's name and description, what goes out, what is left
 * out); Publish waits for that, and a changed folder path must be read again,
 * so what goes out is the folder that was shown, by its plan.
 */
export function PublishFolder() {
  const [open, setOpen] = useState(false)
  const [published, setPublished] = useState<Published | null>(null)
  return (
    <>
      <Button icon={Share2} onClick={() => setOpen(true)}>
        Publish a folder
      </Button>
      {published && (
        <span className="muted small">
          Published {visibleText(published.workflow.name)} as version {published.version.version}.
        </span>
      )}
      {open && (
        <PublishDialog
          title="Publish a folder?"
          previewKey={['workflows', 'folder-preview']}
          readPreview={(folder) => workflowsApi.folderPreview(folder ?? '')}
          proposes={false}
          hint="In your home folder, holding SKILL.md, workflow.yaml, pixi.toml and pixi.lock."
          send={(body) => workflowsApi.publishFolder({ ...body, folder: body.folder ?? '' })}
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
