import type { UseQueryResult } from '@tanstack/react-query'
import { useId } from 'react'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import type { PublishPreview } from './api'
import { BundleFiles } from './BundleFiles'

/** What the person publishing reads before any folder goes out. */
export const PUBLISH_NOTICE =
  "Everyone who can make workflows can read the files below and install their own copy, which runs as them. A version holds the folder's files as they are now (notebooks without their outputs), never its secrets, variables, outputs or connector approvals, and it never changes."

/** Publish waits until the preview has answered, is not reading again, and refused nothing: only what was shown goes out. */
export function previewReady(preview: UseQueryResult<PublishPreview> | undefined): boolean {
  const p = preview?.data
  return !!p && !preview.isFetching && (p.refused?.length ?? 0) === 0
}

/** The dialog's body: the workflow SKILL.md names, what goes out, what is left out, what is refused, and what changed in the owner's words. */
export function PublishDetails({ preview, changes, onChanges }: { preview?: UseQueryResult<PublishPreview>; changes: string; onChanges: (v: string) => void }) {
  const changesId = useId()
  const p = preview?.data
  return (
    <>
      {preview?.isError && <span className="errmsg">{problemText(preview.error)}</span>}
      {preview && !p && !preview.isError && <span className="muted">Reading the folder</span>}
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
