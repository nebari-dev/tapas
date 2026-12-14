import { CircleAlert, CircleCheck, Power, ShieldCheck } from 'lucide-react'
import { useId } from 'react'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { ApprovalCard } from './ApprovalCard'
import { Chips, useToast } from './parts'
import { RequestCard } from './RequestCard'
import { useInbox, useRequestInbox } from './useInbox'

/** "2 requests need your decision. ..."; once every one shown is decided, says so. */
function helper(waiting: number): string {
  if (waiting === 0) return 'All decided. Nothing else needs you.'
  const n = waiting === 1 ? '1 request needs' : `${waiting} requests need`
  return `${n} your decision. Nothing happens until you decide.`
}

/** Nothing waits: what lands here, and the chips each request carries. */
function Empty() {
  return (
    <Card className="rq-empty">
      <span className="agent" aria-hidden="true">
        <ShieldCheck size={22} />
      </span>
      <h2>No approvals waiting</h2>
      <p>Agents ask here before they use your secrets or start, stop, restart, resize or delete an app.</p>
      <div className="legend">
        <p>Each request shows what it does to you:</p>
        <Chips
          label="Kinds of consequence"
          items={[
            { tone: 'ok', icon: CircleCheck, text: 'Safe or reversible', detail: '' },
            { tone: 'warn', icon: Power, text: 'Interrupts an app', detail: '' },
            { tone: 'err', icon: CircleAlert, text: "Can't be undone", detail: '' },
          ]}
        />
      </div>
    </Card>
  )
}

/** The requests apps sent the person, under their own heading; nothing when none wait. */
function FromApps({ inbox }: { inbox: ReturnType<typeof useRequestInbox> }) {
  const headingId = useId()
  const { q, requests, onDecided } = inbox
  if (!q.isError && requests.length === 0) return null
  return (
    <section className="section rq-stack" aria-labelledby={headingId}>
      <h2 id={headingId}>From apps</h2>
      {q.isError && <Card className="empty">{problemText(q.error)}</Card>}
      {requests.map((r) => (
        <RequestCard key={r.id} request={r} onDecided={onDecided} />
      ))}
    </section>
  )
}

/** The person's approvals inbox: every change an agent, a rule or a search proposed, and every request from an app, waiting for them. */
export function Approvals() {
  const { q, plans, onDecided, waiting } = useInbox()
  const fromApps = useRequestInbox()
  const toast = useToast()
  const shown = plans.length + fromApps.requests.length
  return (
    <>
      <h1>Approvals</h1>
      {shown > 0 && <p className="sub">{helper(waiting + fromApps.waiting)}</p>}
      <div className="section rq-stack">
        {q.isError && <Card className="empty">{problemText(q.error)}</Card>}
        {(q.isPending || fromApps.q.isPending) && <div className="muted">Loading</div>}
        {q.isSuccess && !fromApps.q.isPending && shown === 0 && <Empty />}
        {plans.map((p) => (
          <ApprovalCard key={p.id} plan={p} onDecided={onDecided} toast={toast.show} />
        ))}
      </div>
      <FromApps inbox={fromApps} />
      {toast.node}
    </>
  )
}
