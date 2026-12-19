import { ExternalLink, History as HistoryIcon, RotateCcw, Upload } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import type { AppDraftView, AppVersionView } from '../../api'
import { ago } from '../../lib/ago'
import { problemText } from '../../lib/http'
import { useDrafts, useEditors, useMe, usePublishDraft, useRestoreVersion, useVersions } from '../../lib/queries'
import { useChatStatus } from '../chat/queries'
import { chatWithPrompt } from '../chat/shell'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { PartIcon } from '../../components/Section'

/** "Bob's draft: Add a priority column". */
export function draftLabel(d: Pick<AppDraftView, 'author' | 'title' | 'name'>): string {
  return `${d.author.displayName}'s draft: ${d.title || d.name}`
}

/** The app a draft belongs to, as its author's chat is asked about it: "my app Report", "the app Report (shared by Alice)". */
export interface AppWords {
  displayName: string
  /** The owner's display name; empty for the person's own app. */
  ownerName?: string
}

/** What the author's chat is asked, to bring their draft up to date: in plain words, with what it needs to find the draft. */
export function upToDatePrompt(d: Pick<AppDraftView, 'title' | 'name' | 'conflicts'>, app: AppWords): string {
  const which = app.ownerName ? `the app ${app.displayName} (shared by ${app.ownerName})` : `my app ${app.displayName}`
  return `My draft "${d.title || d.name}" of ${which} and the live app both changed ${(d.conflicts ?? []).join(', ')}. Bring my draft up to date with the live app, and where they differ, ask me which to keep.`
}

function DraftRow({ d, mine, chat, app, mayPublish, onPublish }: { d: AppDraftView; mine: boolean; chat: boolean; app: AppWords; mayPublish: boolean; onPublish: (d: AppDraftView) => void }) {
  const label = draftLabel(d)
  const changed = (d.conflicts ?? []).join(', ')
  const blocked = changed !== ''
  return (
    <li className="prow">
      <div className="grow">
        <div className="ptitle">{label}</div>
        <div className="muted small">Changed {ago(d.updatedAt)}</div>
        {blocked && !mine && (
          <div className="small err-text">
            This draft and the live app both changed {changed} since the draft began. Ask {d.author.displayName} to bring it up to date: their chat
            will ask which to keep.
          </div>
        )}
        {blocked && mine && (
          <div className="small err-text">
            You and the live app both changed {changed} since your draft began, so it can't be published yet.{' '}
            {chat ? 'Bring it up to date: your chat asks you which to keep.' : 'Ask your coding agent to bring it up to date: it asks you which to keep.'}
          </div>
        )}
      </div>
      <div className="row">
        {d.preview && (
          <a className="btn sm" href={d.preview.url} target="_blank" rel="noopener noreferrer" aria-label={`Open the preview of ${label}`}>
            <ExternalLink size={16} aria-hidden="true" />
            Preview
          </a>
        )}
        {blocked && mine && chat && (
          <Link className="btn sm" to={chatWithPrompt(upToDatePrompt(d, app))}>
            Bring it up to date
          </Link>
        )}
        {mayPublish && !blocked && (
          <Button size="sm" icon={Upload} aria-label={`Publish ${label}`} onClick={() => onPublish(d)}>
            Publish
          </Button>
        )}
      </div>
    </li>
  )
}

/** The drafts of an app: whose each is, its preview, and Publish. owner is empty for the caller's own app. */
export function Drafts({ name, owner = '', app }: { name: string; owner?: string; app: AppWords }) {
  const q = useDrafts(name, owner)
  const me = useMe().data?.id
  const chat = useChatStatus().data?.enabled === true
  const who = useEditors(name, owner)
  const publish = usePublishDraft(name, owner)
  const [asking, setAsking] = useState<AppDraftView | null>(null)
  const [done, setDone] = useState('')
  // The owner and editors may press Publish; an editor without leave sends it to the owner.
  const mayPublish = Boolean(who.data && (who.data.canPublish || !who.data.canManage))
  const items = q.data?.items ?? []
  return (
    <Card className="pad">
      <h2 className="label">
        <PartIcon part="previews" size={15} />
        Drafts
      </h2>
      {q.isError && <Banner tone="err" title={problemText(q.error)} />}
      {q.data && items.length === 0 && (
        <p className="muted tight">No drafts yet. Ask your chat to change the app: the change becomes a draft here, with its own preview.</p>
      )}
      <ul className="plist">
        {items.map((d) => (
          <DraftRow
            key={`${d.author.id}/${d.name}`}
            d={d}
            mine={d.author.id === me}
            chat={chat}
            app={app}
            mayPublish={mayPublish}
            onPublish={setAsking}
          />
        ))}
      </ul>
      {done && <Banner tone="info" title={done} />}
      {publish.isError && <Banner tone="err" title={problemText(publish.error)} />}
      {asking && (
        <Confirm
          title={`Publish ${draftLabel(asking)}?`}
          body="The live app becomes this draft, as you saw it, and restarts on it. A published change runs as the app, with its secrets."
          confirm="Publish"
          icon={Upload}
          busy={publish.isPending}
          onConfirm={() => {
            const d = asking
            setAsking(null)
            setDone('')
            publish.mutate(
              { author: d.author.id, draft: d.name, head: d.head },
              { onSuccess: (r) => setDone(r?.state === 'awaiting-approval' ? 'Sent to the owner for approval.' : 'Published. The app restarts on it.') },
            )
          }}
          onCancel={() => setAsking(null)}
        />
      )}
    </Card>
  )
}

/** What a version's line says of how it became live. */
export function how(v: AppVersionView): string {
  switch (v.kind) {
    case 'publish':
      return `${v.author?.displayName ?? v.by.displayName}'s draft, published by ${v.by.displayName}`
    case 'restore':
      return `Brought back by ${v.by.displayName}`
    default:
      return `First version, by ${v.by.displayName}`
  }
}

/** The app's history, newest first, with Restore for whoever may publish. */
export function History({ name, owner = '' }: { name: string; owner?: string }) {
  const q = useVersions(name, owner)
  const who = useEditors(name, owner)
  const restore = useRestoreVersion(name, owner)
  const [asking, setAsking] = useState<AppVersionView | null>(null)
  const mayRestore = Boolean(who.data?.canPublish)
  return (
    <Card className="pad">
      <h2 className="label">
        <HistoryIcon size={15} aria-hidden="true" />
        History
      </h2>
      {q.isError && <Banner tone="err" title={problemText(q.error)} />}
      <ul className="plist">
        {(q.data?.items ?? []).map((v) => (
          <li key={v.id} className="prow">
            <div className="grow">
              <div className="ptitle">{v.title}</div>
              <div className="muted small">
                {how(v)}, {ago(v.at)}
                {v.current && <> · live now</>}
              </div>
            </div>
            {mayRestore && !v.current && (
              <Button size="sm" variant="ghost" icon={RotateCcw} aria-label={`Restore this version: ${v.title}`} onClick={() => setAsking(v)}>
                Restore this version
              </Button>
            )}
          </li>
        ))}
      </ul>
      {restore.isError && <Banner tone="err" title={problemText(restore.error)} />}
      {asking && (
        <Confirm
          title={`Bring back "${asking.title}"?`}
          body="The live app goes back to this version, as a new version on top, and restarts. Nothing in the history is lost."
          confirm="Restore"
          icon={RotateCcw}
          busy={restore.isPending}
          onConfirm={() => {
            const v = asking
            setAsking(null)
            restore.mutate(v.id)
          }}
          onCancel={() => setAsking(null)}
        />
      )}
    </Card>
  )
}
