// Approving routine requests together: messages and emails a connector
// sends once, and follow-up nudges, none of them marked as impossible to
// undo. The person sees each one listed before anything is approved, and
// each is approved on its own, as its card would.
import { CheckCheck } from 'lucide-react'
import { useState } from 'react'
import type { Plan } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { useDecidePlan } from '../ai/ai'
import { describe } from './copy'

/** The actions that may be approved together; anything else, or a change that cannot be undone, is decided on its own card. */
const ROUTINE = new Set(['connector-call', 'follow-up-done'])

export const isRoutine = (p: Plan) => p.state === 'pending' && ROUTINE.has(p.planned.action) && !p.planned.destructive

export function Together({ plans, onDecided }: { plans: Plan[]; onDecided: (p: Plan) => void }) {
  const decide = useDecidePlan()
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const routine = plans.filter(isRoutine)
  if (routine.length < 2) return null
  const n = routine.length
  const run = async () => {
    setBusy(true)
    setError(undefined)
    try {
      for (const p of routine) onDecided(await decide.mutateAsync({ id: p.id, approve: true }))
      setAsking(false)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="bar together">
      <Button icon={CheckCheck} onClick={() => setAsking(true)}>
        Approve {n} routine requests
      </Button>
      {asking && (
        <Confirm
          title={`Approve ${n} routine requests?`}
          body="Each one is approved as its own card would be, in this order. Requests that cannot be undone are not among them."
          details={
            <ul>
              {routine.map((p) => (
                <li key={p.id}>{describe(p).questionText}</li>
              ))}
            </ul>
          }
          confirm={`Approve ${n}`}
          icon={CheckCheck}
          busy={busy}
          error={error}
          onConfirm={() => void run()}
          onCancel={() => setAsking(false)}
        />
      )}
    </div>
  )
}
