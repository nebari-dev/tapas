// The person's meeting follow-ups on the Activity page, under what waits on
// them: work a meeting
// left someone to do, with its owner and due date. Hidden while follow-ups
// are off on the platform (the list answers 404).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Trash2 } from 'lucide-react'
import { deleteFollowUp, finishFollowUp, listFollowUps, type FollowUp } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Pill } from '../../components/Pill'
import { PartTitle } from '../../components/Section'
import { ApiError, problemText } from '../../lib/http'

const FOLLOW_UPS = ['follow-ups'] as const

/** Today in UTC, as YYYY-MM-DD: an item due before it is overdue, as the server counts it. */
const today = () => new Date().toISOString().slice(0, 10)

/** "From Weekly sync, added by chat": where an item came from and which app, job or token added it. */
function origin(f: FollowUp): string {
  const by = f.addedBy.app ? `added by ${f.addedBy.app}` : f.addedBy.token ? `added with your API token ${f.addedBy.token}` : f.addedBy.job ? 'added by one of your jobs' : ''
  const from = f.meeting ? `From ${f.meeting}` : ''
  const line = [from, by].filter(Boolean).join(', ')
  return line.charAt(0).toUpperCase() + line.slice(1)
}

export function FollowUps() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: FOLLOW_UPS, queryFn: async () => (await listFollowUps({ throwOnError: true })).data, retry: false })
  const change = useMutation({
    mutationFn: async ({ id, done }: { id: string; done: boolean }) =>
      done ? await finishFollowUp({ path: { id }, throwOnError: true }) : await deleteFollowUp({ path: { id }, throwOnError: true }),
    onSettled: () => qc.invalidateQueries({ queryKey: FOLLOW_UPS }),
  })
  if (q.error instanceof ApiError && q.error.status === 404) return null
  const open = (q.data ?? []).filter((f) => f.state === 'open')
  const now = today()
  return (
    <section className="section quiet act-sec" aria-labelledby="follow-ups-h">
      <div className="section-head">
        <PartTitle part="followUps" id="follow-ups-h">
          Follow-ups
        </PartTitle>
        <span className="sub">Work your meetings left someone to do. Once one is overdue, it is asked about above.</span>
      </div>
      {q.isError && <Card className="empty">{problemText(q.error)}</Card>}
      {change.isError && <Card className="empty">{problemText(change.error)}</Card>}
      {q.isSuccess && open.length === 0 && <p className="muted">No open follow-ups. Ask pi in the chat to keep track of the work a meeting left.</p>}
      {open.length > 0 && (
        <ul className="rq-stack follow-ups" aria-label="Follow-ups">
          {open.map((f) => (
            <li key={f.id}>
              <Card className="follow-up">
                <div>
                  <b>{f.title}</b>
                  <div className="muted">
                    {f.owner} · due {f.due} {f.due < now && <Pill status="failed" label="Overdue" />}
                  </div>
                  {origin(f) && <div className="muted">{origin(f)}</div>}
                </div>
                <div className="follow-up-actions">
                  <Button icon={Check} disabled={change.isPending} aria-label={`Mark ${f.title} done`} onClick={() => change.mutate({ id: f.id, done: true })}>
                    Done
                  </Button>
                  <Button variant="ghost" icon={Trash2} disabled={change.isPending} aria-label={`Remove ${f.title}`} onClick={() => change.mutate({ id: f.id, done: false })} />
                </div>
              </Card>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
