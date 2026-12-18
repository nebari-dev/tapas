import type { UseQueryResult } from '@tanstack/react-query'
import { useId } from 'react'
import { formatSize } from '../../lib/files'
import { problemText } from '../../lib/http'
import { visibleLines, visibleText } from '../../lib/visibleText'
import type { Preview } from './api'

/** The one line the person publishing reads first; WHAT_IS_SHARED has the rest. */
export const PUBLISH_NOTICE = 'Colleagues can install their own copy, which runs as them. Secrets and settings are never shared.'

// At most two lines in the dialog.
const WHAT_IS_SHARED = 'Everyone who can make workflows can read these files. Never your secrets, variables, outputs or approvals.'

/** What the person publishing fills in. description is null until they edit it: SKILL.md's stands in. */
export interface PublishForm {
  description: string | null
  changes: string
  checked: boolean
}

export const EMPTY_FORM: PublishForm = { description: null, changes: '', checked: false }

const isFirst = (p: Preview) => !(p.latest > 0)
const descriptionOf = (p: Preview, form: PublishForm) => form.description ?? p.description

/** Why Publish is off, shown next to it; undefined when it is on. */
export function publishBlocked(preview: UseQueryResult<Preview> | undefined, form: PublishForm): string | undefined {
  if (!preview) return 'Read the folder first.'
  if (preview.isError) return problemText(preview.error)
  const p = preview.data
  if (!p || preview.isFetching) return 'Reading the folder'
  const held = p.secrets?.[0]
  if (held) return `${held.path} holds the value of your secret ${held.secret}. Give the job the secret as a variable and read it there instead of writing the value in its command, then publish.`
  if (isFirst(p) && descriptionOf(p, form).trim() === '') return 'Say what it does.'
  if (p.agentMade && !form.checked) return 'Tick that you checked what this runs.'
  return undefined
}

/**
 * What a publish sends: the plan of the files shown; for a first version,
 * what it does; from version 2 on, what changed; for a job a coding agent
 * made, the version of it the person checked.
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
 * The dialog's body: what is shared, the workflow's name, what it does (a
 * field for a first version, filled in from SKILL.md) or what changed, the
 * files that go out (collapsed; by path and size, as they are the owner's
 * own) and those left out, and for a job a coding agent made the owner's
 * word that they checked what it runs. A folder the server refuses shows
 * the server's words next to Publish (publishBlocked).
 */
export function PublishDetails({ preview, form, onForm }: { preview?: UseQueryResult<Preview>; form: PublishForm; onForm: (f: PublishForm) => void }) {
  const ids = { description: useId(), changes: useId() }
  const p = preview?.data
  const files = p?.files ?? []
  const left = p?.left ?? []
  const made = files.filter((f) => f.generated).length
  return (
    <>
      <details className="small">
        <summary>What is shared?</summary>
        <p className="tight muted">{WHAT_IS_SHARED}</p>
      </details>
      {p && (
        <>
          <dl className="values" role="group" aria-label="From SKILL.md">
            <div>
              <dt>Name</dt>
              <dd>{visibleText(p.name)}</dd>
            </div>
            {!isFirst(p) && (
              <div>
                <dt>What it does</dt>
                <dd>{visibleText(p.description)}</dd>
              </div>
            )}
          </dl>
          {isFirst(p) ? (
            <div className="field">
              <label htmlFor={ids.description}>What does it do?</label>
              <input id={ids.description} value={descriptionOf(p, form)} maxLength={1024} onChange={(e) => onForm({ ...form, description: e.target.value })} />
            </div>
          ) : (
            <div className="field">
              <label htmlFor={ids.changes}>What changed</label>
              <input id={ids.changes} value={form.changes} maxLength={2000} onChange={(e) => onForm({ ...form, changes: e.target.value })} />
            </div>
          )}
          {(p.warnings ?? []).length > 0 && (
            <div className="stack">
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
          {p.secretsUnchecked && <span className="muted small">Tapas could not check every one of your secrets against these files yet.</span>}
          {made > 0 && (
            <span className="muted small">
              Tapas adds the {made === 1 ? 'workflow file' : `${made} workflow files`} this folder lacks, written from the job, to the version. Your folder is not changed.
            </span>
          )}
          <details className="small">
            <summary>{files.length === 1 ? '1 file goes out' : `${files.length} files go out`}</summary>
            <div className="publish-files">
            <ul className="plain" aria-label="Files that go out">
              {files.map((f) => (
                <li key={f.path}>
                  {f.text !== undefined ? (
                    <details>
                      <summary>
                        <code>{visibleText(f.path)}</code> <span className="muted">{formatSize(f.size)}</span> <span className="muted">written by Tapas from the job</span>
                      </summary>
                      <pre className="evidence bundle-text">{visibleLines(f.text)}</pre>
                    </details>
                  ) : (
                    <>
                      <code>{visibleText(f.path)}</code> <span className="muted">{formatSize(f.size)}</span>
                      {f.generated && <span className="muted"> written by Tapas from the job</span>}
                    </>
                  )}
                </li>
              ))}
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
          </details>
          {p.agentMade && (
            <div className="stack">
              <label className="publish-check">
                <input type="checkbox" checked={form.checked} onChange={(e) => onForm({ ...form, checked: e.target.checked })} />I checked what this runs
              </label>
              <span className="muted small">A coding agent made or last changed this job. Publishing records that you checked it, as saving it yourself would: its agent limits come off, and from then on it runs with your full access.</span>
            </div>
          )}
        </>
      )}
    </>
  )
}
