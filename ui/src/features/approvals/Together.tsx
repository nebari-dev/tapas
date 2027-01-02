// Approving routine requests together: connector calls not marked as
// impossible to undo. The person sees each one with what it sends before
// anything is approved; only the requests listed when the list opened are
// approved, each on its own, as its card would be.
import { CheckCheck } from 'lucide-react'
import { useState } from 'react'
import type { Plan } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { longList, SHOW_ALL_FIRST } from '../../components/FirstRows'
import { useDecidePlan } from '../ai/ai'
import { describe } from './copy'
import { Fields } from './values'

/**
 * The actions that may be approved together; anything else, a change marked as impossible to undo, or one an app asks for
 * (this list does not say who asks) is decided on its own card.
 */
const ROUTINE = new Set(['connector-call'])

export const isRoutine = (p: Plan) => p.state === 'pending' && p.source !== 'app' && ROUTINE.has(p.planned.action) && !p.planned.destructive

/** One listed request: its question, then what it sends (as its card shows them), else what it says. */
function Listed({ plan, onAll }: { plan: Plan; onAll: () => void }) {
  const r = describe(plan)
  return (
    <li>
      <b>{r.questionText}</b>
      {r.values && r.values.length > 0 ? (
        <Fields fields={r.values} onAll={onAll} />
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
  // Those of the listed whose long list of values the person has shown whole.
  const [shown, setShown] = useState<string[]>([])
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
    <>
      {routine.length >= 2 && (
        <Button icon={CheckCheck} onClick={() => {
          setShown([])
          setListed(routine)
        }}>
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
                <Listed key={p.id} plan={p} onAll={() => setShown((ids) => [...ids, p.id])} />
              ))}
            </ul>
          }
          confirm={`Approve ${listed.length}`}
          icon={CheckCheck}
          busy={busy}
          blocked={listed.some((p) => longList(p.planned.changes?.length) && !shown.includes(p.id)) && SHOW_ALL_FIRST}
          error={error}
          onConfirm={() => void run(listed)}
          onCancel={() => setListed(null)}
        />
      )}
    </>
  )
}
