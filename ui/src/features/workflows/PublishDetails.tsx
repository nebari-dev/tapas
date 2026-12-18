import type { UseQueryResult } from '@tanstack/react-query'
import { useId } from 'react'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { formatSize } from '../../lib/files'
import type { Preview } from './api'

/** What the person publishing reads before any folder goes out. */
export const PUBLISH_NOTICE =
  "Everyone who can make workflows can read the files below and install their own copy, which runs as them. A version holds the folder's files as they are now (notebooks without their outputs), never its secrets, variables, outputs or connector approvals, and it never changes."

/** Publish waits until the preview has answered and is not reading again: its plan sends only what was shown. */
export function previewReady(preview: UseQueryResult<Preview> | undefined): boolean {
  return !!preview?.data && !preview.isFetching
}

/**
 * The dialog's body: the name and description SKILL.md gives, the files that
 * go out (by path and size: they are the owner's own), what is left out, and
 * what changed in the owner's words. A folder the server refuses (one with
 * files that look like credentials, say) shows the server's words instead.
 */
export function PublishDetails({ preview, changes, onChanges }: { preview?: UseQueryResult<Preview>; changes: string; onChanges: (v: string) => void }) {
  const changesId = useId()
  const p = preview?.data
  return (
    <>
      {preview?.isError && <span className="errmsg">{problemText(preview.error)}</span>}
      {preview && !p && !preview.isError && <span className="muted">Reading the folder</span>}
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
          <ul className="plain small" aria-label="Files that go out">
            {(p.files ?? []).map((f) => (
              <li key={f.path}>
                <code>{visibleText(f.path)}</code> <span className="muted">{formatSize(f.size)}</span>
              </li>
            ))}
          </ul>
          {(p.left ?? []).length > 0 && (
            <>
              <span className="muted small">Left out (.git, ignored files and pixi.toml's exclude list)</span>
              <ul className="plain muted small" aria-label="Left out">
                {(p.left ?? []).map((f) => (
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
