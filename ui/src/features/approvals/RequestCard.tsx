import { AppWindow, CircleAlert, CircleCheck } from 'lucide-react'
import { useId, useState } from 'react'
import type { ApprovalRequest, ApprovalStep, Approver } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { ago, fromNow } from '../../lib/ago'
import { problemText } from '../../lib/http'
import { useDecideRequest } from './queries'

/** The app's name as people know it. */
export function appName(r: ApprovalRequest): string {
  return r.app.displayName || r.app.name
}

/** "Bob", or "anyone in finance" for a group. */
function approverText(a: Approver): string {
  return a.group ? `anyone in ${a.group}` : a.displayName || a.person || ''
}

/** What became of a step: who approved or turned it down and what they said, Waiting for the current one, nothing for later ones. */
function stepStatus(r: ApprovalRequest, s: ApprovalStep, i: number): string {
  const d = s.decision
  if (d) {
    const said = `${d.decision === 'approve' ? 'Approved' : 'Turned down'} by ${d.byName || d.by}`
    return d.comment ? `${said}: ${d.comment}` : said
  }
  return r.state === 'pending' && i === r.step ? 'Waiting' : ''
}

/** The line for a request that no longer waits, on its own page or after it changed elsewhere. */
function stateLine(r: ApprovalRequest): string {
  switch (r.state) {
    case 'approved':
      return 'This request was approved.'
    case 'declined':
      return 'This request was turned down.'
    case 'expired':
      return 'This request expired before anyone decided.'
    case 'cancelled':
      return `${appName(r)} withdrew this request.`
    default:
      return ''
  }
}

/**
 * One request from an app, laid out as an agent's approval is: the app's mark,
 * the title, and which app asks and whose it is; a box with who it says asked,
 * its details as the app wrote them, and the steps with who decided them; the
 * expiry, a comment and the buttons. Once it no longer waits it shrinks to
 * what became of it and the title, with the steps under them. The app's text
 * is only ever shown as text. onDecided hears every answer, so a list can
 * keep the card on screen with its result.
 */
export function RequestCard({ request, onDecided }: { request: ApprovalRequest; onDecided?: (r: ApprovalRequest) => void }) {
  const decide = useDecideRequest()
  const [current, setCurrent] = useState(request)
  const [comment, setComment] = useState('')
  const [result, setResult] = useState<{ text: string; ok: boolean }>()
  const titleId = useId()
  const commentId = useId()
  const app = appName(current)
  const run = (decision: 'approve' | 'decline') =>
    decide.mutate(
      { id: current.id, decision, comment },
      {
        onSuccess: (r) => {
          setCurrent(r)
          setResult({ ok: true, text: decision === 'approve' ? `You approved this. ${app} is told.` : `You turned this down. ${app} is told.` })
          onDecided?.(r)
        },
        onError: (e) => {
          setResult({ ok: false, text: problemText(e) })
          onDecided?.(current)
        },
      },
    )
  const done = result ? result.text : stateLine(current)
  const expires = current.state === 'pending' ? fromNow(current.expiresAt) : ''
  const logo = (
    <span className="agent">
      <AppWindow size={20} aria-hidden="true" />
    </span>
  )
  const steps = (
    <ol className="rq-steps" aria-label="Steps">
      {(current.steps ?? []).map((s, i) => {
        const status = stepStatus(current, s, i)
        return (
          <li key={i}>
            <span>{(s.approvers ?? []).map(approverText).join(' or ')}</span>
            {status && <span className={s.decision ? 'st' : 'st now'}>{status}</span>}
          </li>
        )
      })}
    </ol>
  )
  if (done) {
    const bad = result !== undefined && !result.ok
    const declined = current.state !== 'approved' && current.state !== 'pending'
    return (
      <Card className={declined ? 'rq decided declined' : 'rq decided'} role="article" aria-labelledby={titleId}>
        {logo}
        <p className={bad ? 'rq-done bad' : 'rq-done'} role={bad ? 'alert' : undefined}>
          {bad ? <CircleAlert size={17} aria-hidden="true" /> : <CircleCheck size={17} aria-hidden="true" />}
          <span>{done}</span>
        </p>
        <h2 id={titleId}>{current.title}</h2>
        {steps}
      </Card>
    )
  }
  return (
    <Card className="rq" role="article" aria-labelledby={titleId}>
      <header className="rq-head">
        {logo}
        <div>
          <h2 id={titleId}>{current.title}</h2>
          <p className="rq-asked">
            <b>{app}</b> <span>{`${current.app.ownerName || current.app.owner}'s app`}</span>, <span>{ago(current.createdAt)}</span>
          </p>
        </div>
      </header>
      <div className="rq-sum">
        {current.requestedBy && <p className="say">{`Asked by ${current.requestedBy.displayName || current.requestedBy.id}, as the app says`}</p>}
        {current.details && <p className="rq-details">{current.details}</p>}
        {steps}
      </div>
      {expires && <p className="rq-when">{`Expires ${expires}`}</p>}
      <div className="field tight">
        <label htmlFor={commentId}>Comment (optional)</label>
        <textarea id={commentId} className="input" rows={2} maxLength={2000} value={comment} onChange={(e) => setComment(e.target.value)} />
      </div>
      <div className="bar">
        <span className="grow" />
        <Button variant="ghost" disabled={decide.isPending} onClick={() => run('decline')}>
          Turn down
        </Button>
        <Button variant="primary" disabled={decide.isPending} onClick={() => run('approve')}>
          Approve
        </Button>
      </div>
    </Card>
  )
}
