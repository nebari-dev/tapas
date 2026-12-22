import { FileSearch, Import } from 'lucide-react'
import { useId, useState } from 'react'
import { useNavigate } from 'react-router'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { Segmented } from '../../components/Segmented'
import { importPath } from './api'

type From = 'git' | 'oci'

/**
 * Import a workflow made outside: a folder of a Git repository, or a bundle
 * in a registry. The dialog only asks where it is; Review opens the page
 * that reads it and shows every file before anything is added.
 */
export function ImportDialog() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button icon={Import} onClick={() => setOpen(true)}>
        Import
      </Button>
      {open && <AskSource onClose={() => setOpen(false)} />}
    </>
  )
}

function AskSource({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate()
  const ids = { url: useId(), ref: useId(), path: useId(), oci: useId() }
  const [from, setFrom] = useState<From>('git')
  const [url, setURL] = useState('')
  const [ref, setRef] = useState('')
  const [path, setPath] = useState('')
  const [oci, setOCI] = useState('')
  const missing = from === 'git' ? (url.trim() === '' ? 'Give the repository address' : undefined) : oci.trim() === '' ? 'Give the reference' : undefined
  const review = () =>
    navigate(importPath(from === 'git' ? { git: { url: url.trim(), ref: ref.trim(), path: path.trim().replace(/^\/+|\/+$/g, '') } } : { oci: { ref: oci.trim() } }))
  return (
    <Confirm
      title="Import a workflow?"
      body="From a folder of a Git repository, at one commit, or from a bundle in a registry, by its digest. You see every file before it is added to Shared workflows; nothing runs."
      details={
        <div className="stack">
          <Segmented<From>
            label="From"
            value={from}
            options={[
              { value: 'git', label: 'Git repository' },
              { value: 'oci', label: 'Registry' },
            ]}
            onChange={setFrom}
          />
          {from === 'git' ? (
            <>
              <div className="field">
                <label htmlFor={ids.url}>Repository</label>
                <input id={ids.url} className="input mono" value={url} placeholder="https://github.com/example/flows" spellCheck={false} autoComplete="off" onChange={(e) => setURL(e.target.value)} />
              </div>
              <div className="field">
                <label htmlFor={ids.ref}>Branch, tag or commit</label>
                <input id={ids.ref} className="input mono" value={ref} placeholder="The default branch" spellCheck={false} autoComplete="off" onChange={(e) => setRef(e.target.value)} />
              </div>
              <div className="field">
                <label htmlFor={ids.path}>Folder</label>
                <input id={ids.path} className="input mono" value={path} placeholder="workflows/report" spellCheck={false} autoComplete="off" onChange={(e) => setPath(e.target.value)} />
                <span className="muted small">Holding SKILL.md, pixi.toml and pixi.lock. Empty for the repository's root.</span>
              </div>
            </>
          ) : (
            <div className="field">
              <label htmlFor={ids.oci}>Reference</label>
              <input id={ids.oci} className="input mono" value={oci} placeholder="registry.example.com/flows/report@sha256:..." spellCheck={false} autoComplete="off" onChange={(e) => setOCI(e.target.value)} />
              <span className="muted small">Pinned by its digest (@sha256:...), not a tag.</span>
            </div>
          )}
        </div>
      }
      confirm="Review"
      icon={FileSearch}
      busy={false}
      blocked={missing}
      onConfirm={review}
      onCancel={onClose}
    />
  )
}
