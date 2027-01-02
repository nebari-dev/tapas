import { ChevronDown, ShieldCheck } from 'lucide-react'
import { useId, useState } from 'react'
import { Link } from 'react-router'
import type { Plan } from '../../api'
import { Card } from '../../components/Card'
import { ConnectorLogo } from '../../components/KindLogo'
import { ago } from '../../lib/ago'
import { useMyConnectors } from '../../lib/queries'
import { Diff } from '../ai/Plan'
import { agentOf, askedLine } from './copy'
import { Actions, AgentMark, Chips, Result, useDecision } from './parts'
import { Fields } from './values'

/**
 * One request, as a question: the logo of what it acts in (a connector's, else
 * the asking agent's), the question and who asked, a box with what happens
 * and exactly what is sent, its consequences as chips, and the buttons. The
 * technical details, raw values included, fold under Details. Once decided
 * it shrinks to one line: what became of it, then the question.
 * With link, a pill opens the request on its own page (for a card in the chat).
 */
export function ApprovalCard({ plan, onDecided, toast, link = false }: { plan: Plan; onDecided?: (p: Plan) => void; toast?: (t: string) => void; link?: boolean }) {
  const d = useDecision(plan, { onDecided, toast })
  const [open, setOpen] = useState(false)
  const detailsId = useId()
  const titleId = useId()
  const agent = agentOf(plan)
  const connectors = useMyConnectors({ enabled: d.r.connector !== undefined }).data
  const logo =
    d.r.connector !== undefined ? (
      <span className="agent">
        <ConnectorLogo catalogId={connectors?.find((c) => c.slug === d.r.connector)?.catalogId ?? ''} inline />
      </span>
    ) : (
      <AgentMark plan={plan} />
    )
  if (d.decided) {
    return (
      <Card className={d.current.state === 'rejected' ? 'rq decided declined' : 'rq decided'} role="article" aria-labelledby={titleId}>
        {logo}
        <Result d={d} />
        <h2 id={titleId}>{d.r.question}</h2>
        {d.confirm}
      </Card>
    )
  }
  return (
    <Card className="rq" role="article" aria-labelledby={titleId}>
      <header className="rq-head">
        {logo}
        <div>
          <h2 id={titleId}>{d.r.question}</h2>
          <p className="rq-asked">
            <b>{agent.name}</b> <span>{plan.source === 'app' ? [agent.made, ago(plan.createdAt)].filter(Boolean).join(', ') : askedLine(plan)}</span>
          </p>
        </div>
        {link && (
          <Link className="rq-pill" to={`/approvals/${encodeURIComponent(plan.id)}`} title="Nothing happens until you decide">
            <ShieldCheck size={12} aria-hidden="true" />
            View in approvals
            <ChevronDown size={12} aria-hidden="true" />
          </Link>
        )}
      </header>
      {(d.r.say || (d.r.values && d.r.values.length > 0)) && (
        <div className="rq-sum">
          {d.r.say && <p className="say">{d.r.say}</p>}
          {d.r.values && <Fields fields={d.r.values} onAll={d.onAllShown} />}
        </div>
      )}
      {d.r.body}
      <Chips items={d.r.chips} />
      <div className="bar">
        <button type="button" className="det-btn" aria-expanded={open} aria-controls={detailsId} onClick={() => setOpen(!open)}>
          Details
          <ChevronDown size={14} aria-hidden="true" />
        </button>
        <span className="grow" />
        <Actions d={d} />
      </div>
      {open && (
        <div className="det" id={detailsId} role="group" aria-label="Details">
          <dl>
            {d.r.details.map((row) => (
              <div key={row.label}>
                <dt>{row.label}</dt>
                <dd>{row.value}</dd>
              </div>
            ))}
          </dl>
          <Diff changes={plan.planned.changes} />
        </div>
      )}
      {d.confirm}
    </Card>
  )
}
