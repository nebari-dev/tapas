import { FolderInput, Upload, X } from 'lucide-react'
import { useState } from 'react'
import type { Workspace } from '../../api'
import { fieldErrors, problemText } from '../../lib/http'
import { useEditors, useMakeEditable, useSetEditors } from '../../lib/queries'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { PartIcon } from '../../components/Section'
import { Switch } from '../../components/Switch'
import { PeoplePicker, type Picked } from '../sharing/PeoplePicker'
import { brand, shortName } from '../../lib/brand'

/** An app whose files are still in its owner's home: keeping them in Tapas comes first. */
function MakeEditable({ ws }: { ws: Pick<Workspace, 'name' | 'displayName'> }) {
  const make = useMakeEditable(ws.name)
  const [asking, setAsking] = useState(false)
  return (
    <>
      <Button icon={FolderInput} onClick={() => setAsking(true)} disabled={make.isPending}>
        Keep the files in {shortName(brand().name)}
      </Button>
      {make.isError && <Banner tone="err" title={problemText(make.error)} />}
      {asking && (
        <Confirm
          title={`Keep the files of ${ws.displayName} in ${shortName(brand().name)}?`}
          body={`${shortName(brand().name)} copies the folder that holds the app's file from your home folder and keeps it as the app's first version. The app restarts and from then on runs from what ${shortName(brand().name)} keeps; the folder in your home is no longer read.`}
          confirm={`Keep them in ${shortName(brand().name)}`}
          icon={Upload}
          busy={make.isPending}
          onConfirm={() => {
            setAsking(false)
            make.mutate()
          }}
          onCancel={() => setAsking(false)}
        />
      )}
    </>
  )
}

/** The "Can edit" part of the Sharing tab: who besides the owner changes the app, and whether they publish. */
export function EditorsCard({ ws }: { ws: Pick<Workspace, 'name' | 'displayName' | 'source' | 'file'> }) {
  const q = useEditors(ws.name)
  const save = useSetEditors(ws.name)
  const [asking, setAsking] = useState(false)
  if (q.isError) return null
  const view = q.data
  if (!view) return null
  const people = view.editors ?? []
  const ids = people.map((p) => p.id)
  const send = (users: string[], editorsCanPublish: boolean) => save.mutate({ users, editorsCanPublish })
  const add = (p: Picked) => p.kind === 'user' && send([...ids, p.id], view.editorsCanPublish)
  const busy = save.isPending
  // Letting editors publish widens what the app's sharing hands out: only the owner does that.
  const mayTurnOn = view.editorsCanPublish || view.canAdd
  const kept = Boolean(ws.source?.managed)
  const errs = save.isError ? fieldErrors(save.error) : undefined
  const problems = errs ? [...Object.values(errs.fields), ...errs.other] : []
  return (
    <Card className="pad">
      <h2 className="label">
        <PartIcon part="editing" size={15} />
        Who can edit
      </h2>
      <p className="muted">
        People who can edit change the app in drafts of their own, each with a preview, and you publish them. They never get your secrets,
        settings or files. {view.noHome}
      </p>
      {view.refusal && <Banner tone="info" title={view.refusal} />}
      {!kept && !ws.source && view.canAdd && view.enabled && <MakeEditable ws={ws} />}
      {kept && view.canAdd && view.enabled && !view.refusal && <PeoplePicker taken={ids} onPick={add} disabled={busy} />}
      <ul className="people">
        {people.map((p) => (
          <li key={p.id}>
            <span className="initials" aria-hidden="true">
              {p.displayName.charAt(0).toUpperCase()}
            </span>
            <span className="grow">
              <b>{p.displayName}</b>
              {p.email && <span className="faint small block">{p.email}</span>}
            </span>
            <span className="faint small">Can edit</span>
            {view.canManage && (
              <Button variant="ghost" size="sm" icon={X} aria-label={`Remove ${p.displayName}`} disabled={busy} onClick={() => send(ids.filter((id) => id !== p.id), view.editorsCanPublish)} />
            )}
          </li>
        ))}
      </ul>
      {people.length > 0 && view.canManage && (
        <Switch
          name="Editors can publish"
          label="Editors can publish their drafts to the live app"
          checked={view.editorsCanPublish}
          disabled={busy || !mayTurnOn}
          onChange={(on) => (on ? setAsking(true) : send(ids, false))}
        />
      )}
      {people.length > 0 && view.canManage && !mayTurnOn && <p className="muted small">Only the owner can let editors publish.</p>}
      {problems.map((m) => (
        <Banner key={m} tone="err" title={m} />
      ))}
      {asking && (
        <Confirm
          title="Let editors publish?"
          body={view.publishRisk}
          confirm="Let them publish"
          icon={Upload}
          busy={busy}
          onConfirm={() => {
            setAsking(false)
            send(ids, true)
          }}
          onCancel={() => setAsking(false)}
        />
      )}
    </Card>
  )
}
