// Approving routine requests together: connector calls not marked as
// impossible to undo, and follow-up nudges. The person sees each one with
// what it sends before anything is approved; only the requests listed when
// the list opened are approved, each on its own, as its card would be.
import { CheckCheck } from 'lucide-react'
import { useState } from 'react'
import type { Plan } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { useDecidePlan } from '../ai/ai'
import { describe } from './copy'

/** The actions that may be approved together; anything else, or a change marked as impossible to undo, is decided on its own card. */
const ROUTINE = new Set(['connector-call', 'follow-up-done'])

export const isRoutine = (p: Plan) => p.state === 'pending' && ROUTINE.has(p.planned.action) && !p.planned.destructive

/** One listed request: its question, then what it sends (as its card shows them), else what it says. */
function Listed({ plan }: { plan: Plan }) {
  const r = describe(plan)
  return (
    <li>
      <b>{r.questionText}</b>
      {r.values && r.values.length > 0 ? (
        <dl className="values">
          {r.values.map((row) => (
            <div key={row.label}>
              <dt>{row.label}</dt>
              <dd>{row.value}</dd>
            </div>
          ))}
        </dl>
      ) : (
        <p>{plan.planned.summary}</p>
      )}
    </li>
  )
}

export function Together({ plans, onDecided }: { plans: Plan[]; onDecided: (p: Plan) => void }) {
  const decide = useDecidePlan()
  // The requests listed when the person opened the list; null while closed.
  const [listed, setListed] = useState<Plan[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const routine = plans.filter(isRoutine)
  const run = async (chosen: Plan[]) => {
    setBusy(true)
    setError(undefined)
    try {
      // Decided elsewhere since the list opened: left alone.
      for (const p of chosen.filter((c) => plans.some((x) => x.id === c.id && isRoutine(x)))) onDecided(await decide.mutateAsync({ id: p.id, approve: true }))
      setListed(null)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  if (routine.length < 2 && !listed) return null
  return (
    <div className="bar together">
      {routine.length >= 2 && (
        <Button icon={CheckCheck} onClick={() => setListed(routine)}>
          Approve {routine.length} routine requests
        </Button>
      )}
      {listed && (
        <Confirm
          title={`Approve ${listed.length} routine requests?`}
          body="Each one is approved as its own card would be, in this order. A message or email is sent as shown and cannot be called back."
          details={
            <ul className="together-list">
              {listed.map((p) => (
                <Listed key={p.id} plan={p} />
              ))}
            </ul>
          }
          confirm={`Approve ${listed.length}`}
          icon={CheckCheck}
          busy={busy}
          error={error}
          onConfirm={() => void run(listed)}
          onCancel={() => setListed(null)}
        />
      )}
    </div>
  )
}
