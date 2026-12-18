import { ExternalLink, GitMerge, GitPullRequest, X } from 'lucide-react'
import { useState } from 'react'
import type { ChangeView, CollaboratorsView } from '../../api'
import { ago } from '../../lib/ago'
import { fieldErrors, problemText } from '../../lib/http'
import { useChanges, useCollaborators, useMergeChange, useSetCollaborators } from '../../lib/queries'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { Pill, type Status } from '../../components/Pill'
import { PartIcon } from '../../components/Section'
import { Switch } from '../../components/Switch'
import { PeoplePicker, type Picked } from '../sharing/PeoplePicker'

/** What each state of a change reads as. */
const STATE: Record<ChangeView['state'], { label: string; status: Status }> = {
  Requested: { label: 'Opening pull request', status: 'pending' },
  Open: { label: 'Open', status: 'running' },
  Merging: { label: 'Merging', status: 'starting' },
  Merged: { label: 'Merged', status: 'stopped' },
  Conflict: { label: 'Not merged', status: 'failed' },
  Failed: { label: 'Failed', status: 'failed' },
  Closed: { label: 'Closed', status: 'stopped' },
}

/** The people besides the owner who change the app's code, and whether they merge. */
function People({ name, owner, view }: { name: string; owner: string; view: CollaboratorsView }) {
  const save = useSetCollaborators(name, owner)
  const people = view.collaborators ?? []
  const ids = people.map((p) => p.id)
  const [askMerge, setAskMerge] = useState(false)
  const send = (users: string[], collaboratorsMayMerge: boolean) => save.mutate({ users, collaboratorsMayMerge })
  const add = (p: Picked) => p.kind === 'user' && send([...ids, p.id], view.collaboratorsMayMerge)
  const busy = save.isPending
  const errs = save.isError ? fieldErrors(save.error) : undefined
  const problems = errs ? [...Object.values(errs.fields), ...errs.other] : []
  const canPick = view.canAdd && view.enabled && !view.refusal
  return (
    <Card className="pad">
      <h2 className="label">
        <PartIcon part="collaborators" size={15} />
        Who changes this app's code
      </h2>
      {view.refusal && <Banner tone="info" title={view.refusal} />}
      {!view.enabled && view.canAdd && <Banner tone="info" title="Collaborators are not turned on for this platform." />}
      <p className="muted">
        Collaborators change the app's code on branches of its repository and open it as people it is shared with do. They never get your
        secrets, settings or files. {view.noHome}
      </p>
      {canPick && <PeoplePicker taken={ids} onPick={add} disabled={busy} />}
      <ul className="people">
        {people.map((p) => (
          <li key={p.id}>
            <span className="initials" aria-hidden="true">
              {p.displayName.charAt(0).toUpperCase()}
            </span>
            <span className="grow">
              <b>{p.displayName}</b>
              <span className="faint small block">{p.email}</span>
              {p.note && <span className="small block err-text">{p.note}</span>}
            </span>
            <span className="faint small">Can change code</span>
            {view.canManage && (
              <Button
                variant="ghost"
                size="sm"
                icon={X}
                aria-label={`Remove ${p.displayName}`}
                disabled={busy}
                onClick={() => send(ids.filter((id) => id !== p.id), view.collaboratorsMayMerge)}
              />
            )}
          </li>
        ))}
      </ul>
      {people.length > 0 && view.canManage && (
        <Switch
          name="Collaborators may merge"
          label="Collaborators may merge their changes into the live app"
          checked={view.collaboratorsMayMerge}
          disabled={busy || (!view.collaboratorsMayMerge && !view.canAdd)}
          onChange={(on) => (on ? setAskMerge(true) : send(ids, false))}
        />
      )}
      {problems.map((m) => (
        <Banner key={m} tone="err" title={m} />
      ))}
      {askMerge && (
        <Confirm
          title="Let collaborators merge?"
          body={view.mergeRisk}
          confirm="Let them merge"
          icon={GitMerge}
          busy={busy}
          onConfirm={() => {
            setAskMerge(false)
            send(ids, true)
          }}
          onCancel={() => setAskMerge(false)}
        />
      )}
    </Card>
  )
}

function ChangeRow({ c, canMerge, onMerge }: { c: ChangeView; canMerge: boolean; onMerge: (c: ChangeView) => void }) {
  const st = STATE[c.state]
  const mergeable = canMerge && (c.state === 'Open' || c.state === 'Conflict') && c.headSha !== ''
  return (
    <li className="prow">
      <div className="grow">
        <div className="ptitle">{c.title}</div>
        <div className="muted small">
          By {c.author.displayName} from <span className="mono">{c.branch}</span>, {ago(c.createdAt)}
          {c.mergedBy && <> · merged by {c.mergedBy.displayName}</>}
          {!c.mergedBy && c.mergeRequestedBy && <> · merge asked by {c.mergeRequestedBy.displayName}</>}
        </div>
        {c.message && <div className="small err-text">{c.message}</div>}
      </div>
      <div className="row">
        <Pill status={st.status} label={st.label} />
        {c.pullURL && (
          <a className="btn sm" href={c.pullURL} target="_blank" rel="noopener noreferrer">
            <GitPullRequest size={16} aria-hidden="true" />#{c.pullNumber}
          </a>
        )}
        {c.preview && (
          <a className="btn sm" href={c.preview.url} target="_blank" rel="noopener noreferrer" aria-label={`Open the preview of ${c.title}`}>
            <ExternalLink size={16} aria-hidden="true" />
            Preview
          </a>
        )}
        {mergeable && (
          <Button size="sm" icon={GitMerge} aria-label={`Merge ${c.title}`} onClick={() => onMerge(c)}>
            Merge
          </Button>
        )}
      </div>
    </li>
  )
}

/** The changes proposed to the app's code, newest first, with who made and merged each. */
function Changes({ name, owner, canMerge }: { name: string; owner: string; canMerge: boolean }) {
  const q = useChanges(name, owner)
  const merge = useMergeChange(name, owner)
  const [asking, setAsking] = useState<ChangeView | null>(null)
  const items = q.data?.items ?? []
  return (
    <Card className="pad">
      <h2 className="label">
        <PartIcon part="previews" size={15} />
        Changes
      </h2>
      {q.isError && <Banner tone="err" title={problemText(q.error)} />}
      {q.data && items.length === 0 && (
        <p className="muted tight">
          No changes yet. A collaborator asks their chat to change the app: their agent pushes a branch, and the change shows here with its
          pull request and a preview.
        </p>
      )}
      <ul className="plist">
        {items.map((c) => (
          <ChangeRow key={c.id} c={c} canMerge={canMerge} onMerge={setAsking} />
        ))}
      </ul>
      {merge.isError && <Banner tone="err" title={problemText(merge.error)} />}
      {asking && (
        <Confirm
          title={`Merge ${asking.title}?`}
          body={`Merges ${asking.author.displayName}'s change at commit ${asking.headSha.slice(0, 7)} into the branch the app runs from, then restarts the app on it. Merged code runs as this app, with its secrets.`}
          confirm="Merge"
          icon={GitMerge}
          busy={merge.isPending}
          onConfirm={() => {
            const c = asking
            setAsking(null)
            merge.mutate({ id: c.id, head: c.headSha })
          }}
          onCancel={() => setAsking(null)}
        />
      )}
    </Card>
  )
}

/** The Collaborators tab of an app: who changes its code, and their changes. owner is empty for the caller's own app. */
export function CollaboratorsPanel({ name, owner = '' }: { name: string; owner?: string }) {
  const q = useCollaborators(name, owner)
  if (q.isError) return <Banner tone="err" title={problemText(q.error)} />
  if (!q.data) return <div className="muted">Loading</div>
  return (
    <div className="two">
      <People name={name} owner={owner} view={q.data} />
      <Changes name={name} owner={owner} canMerge={q.data.canMerge} />
    </div>
  )
}
