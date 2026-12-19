import type { UseQueryResult } from '@tanstack/react-query'
import { useId } from 'react'
import { formatSize } from '../../lib/files'
import { More } from '../../components/More'
import { problemText } from '../../lib/http'
import { visibleLines, visibleText } from '../../lib/visibleText'
import type { Preview } from './api'

/** The one sentence the person publishing reads first. */
export const PUBLISH_NOTICE = 'Colleagues install their own copy, which runs as them. Your secrets and settings stay with you.'

/** Publish's label for a job a coding agent made: pressing it is the owner's word that they checked it. */
export const PUBLISH_CHECKED = 'Publish, I checked what it runs'

// What that word does, said once above the button that gives it.
const AGENT_MADE = 'A coding agent made or last changed this job. Publishing lifts its agent limits: from then on it runs with your full access.'

// Who reads the files, at the top of their list.
const WHAT_IS_SHARED = 'Everyone who can make workflows can read these files, never your secrets, variables, outputs or approvals.'

/** What the person publishing may change. description is null until they press Edit: the preview's (SKILL.md's) stands. */
export interface PublishForm {
  description: string | null
  changes: string
}

export const EMPTY_FORM: PublishForm = { description: null, changes: '' }

const isFirst = (p: Preview) => !(p.latest > 0)
const descriptionOf = (p: Preview, form: PublishForm) => form.description ?? p.description

/** Why Publish is off, shown next to it; undefined when it is on. */
export function publishBlocked(preview: UseQueryResult<Preview> | undefined, form: PublishForm): string | undefined {
  if (!preview) return 'Choose the folder to publish.'
  if (preview.isError) return problemText(preview.error)
  const p = preview.data
  if (!p || preview.isFetching) return 'Reading the folder'
  const held = p.secrets?.[0]
  if (held) return `${held.path} holds the value of your secret ${held.secret}. Give the job the secret as a variable and read it there instead of writing the value in its command, then publish.`
  if (isFirst(p) && descriptionOf(p, form).trim() === '') return 'Say what it does.'
  return undefined
}

/**
 * What a publish sends: the plan of the files shown; for a first version,
 * what it does; from version 2 on, what changed; for a job a coding agent
 * made, the version of it the person checked (Publish says so).
 */
export function publishBody(p: Preview, form: PublishForm): { plan: string; folder?: string; description?: string; changes?: string; reviewed?: number } {
  return {
    plan: p.plan,
    ...(p.folder ? { folder: p.folder } : {}),
    ...(isFirst(p) ? { description: descriptionOf(p, form).trim() } : form.changes.trim() ? { changes: form.changes.trim() } : {}),
    ...(p.agentMade && p.jobVersion ? { reviewed: p.jobVersion } : {}),
  }
}

/**
 * The dialog's body: one line saying how many files go out and from where,
 * opening to the files (each the publisher's own, by path and size; a
 * file written from the job opens to its text) and those left out; what
 * it does, from SKILL.md, shown and never asked for (Edit rewords a first
 * version's); from version 2 on, what changed; what looks like a
 * credential; and for a job a coding agent made, what Publish then does.
 */
export function PublishDetails({ preview, form, onForm, from }: { preview?: UseQueryResult<Preview>; form: PublishForm; onForm: (f: PublishForm) => void; from: string }) {
  const ids = { description: useId(), changes: useId() }
  const p = preview?.data
  if (!p) return null
  const files = p.files ?? []
  const left = p.left ?? []
  const made = files.filter((f) => f.generated).length
  const count = `${files.length === 1 ? '1 file' : `${files.length} files`} from ${from}`
  const editing = isFirst(p) && form.description !== null
  return (
    <>
      <More closed={count} open={count}>
        <div className="publish-files small">
          {p.folder && (
            <span className="muted">
              In your home: <code>{visibleText(p.folder)}</code>
            </span>
          )}
          <span className="muted">{WHAT_IS_SHARED}</span>
          {made > 0 && (
            <span className="muted">
              {made === 1 ? '1 file is' : `${made} files are`} written from the job into the published copy only. Your folder is not changed.
            </span>
          )}
          <ul className="plain" aria-label="Files that go out">
            {files.map((f) => {
              const label = (
                <>
                  <code>{visibleText(f.path)}</code> <span className="muted">{formatSize(f.size)}</span>
                  {f.generated && (
                    <>
                      {' '}
                      <span className="muted">written from the job</span>
                    </>
                  )}
                </>
              )
              return (
                <li key={f.path}>
                  {f.text !== undefined ? (
                    <More closed={label} open={label}>
                      <pre className="evidence bundle-text">{visibleLines(f.text)}</pre>
                    </More>
                  ) : (
                    label
                  )}
                </li>
              )
            })}
          </ul>
          {left.length > 0 && (
            <>
              <span className="muted">Left out (.git, ignored files and pixi.toml's exclude list)</span>
              <ul className="plain muted" aria-label="Left out">
                {left.map((f) => (
                  <li key={f}>{visibleText(f)}</li>
                ))}
              </ul>
            </>
          )}
        </div>
      </More>
      <div className="field tight">
        {editing ? (
          <>
            <label htmlFor={ids.description}>What it does</label>
            <input id={ids.description} className="input" value={descriptionOf(p, form)} maxLength={1024} autoFocus onChange={(e) => onForm({ ...form, description: e.target.value })} />
          </>
        ) : (
          <>
            <span className="field-label">What it does</span>
            <p className="tight">
              {visibleText(p.description)}{' '}
              {isFirst(p) && (
                <button type="button" className="textlink small" aria-label="Edit what it does" onClick={() => onForm({ ...form, description: p.description })}>
                  Edit
                </button>
              )}
            </p>
          </>
        )}
      </div>
      {!isFirst(p) && (
        <div className="field tight">
          <label htmlFor={ids.changes}>What changed</label>
          <input id={ids.changes} className="input" value={form.changes} maxLength={2000} placeholder="Optional: colleagues read it before they move to this version" onChange={(e) => onForm({ ...form, changes: e.target.value })} />
        </div>
      )}
      {(p.warnings ?? []).length > 0 && (
        <div className="stack-sm">
          <span className="errmsg">These look like credentials. If they are, move them into secrets the job reads, then publish.</span>
          <ul className="plain small" aria-label="Looks like a credential">
            {(p.warnings ?? []).map((w, n) => (
              <li key={`${n}-${w.path}-${w.line}`}>
                {visibleText(w.path)}, line {w.line}: {visibleText(w.kind)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {p.secretsUnchecked && <span className="muted small">Not every one of your secrets could be checked against these files yet.</span>}
      {p.agentMade && <p className="tight muted small">{AGENT_MADE}</p>}
    </>
  )
}
