import { X } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { useMe } from '../../lib/queries'
import { problemText } from '../../lib/http'
import { PeoplePicker } from '../sharing/PeoplePicker'
import { useStartTalk, useTalks } from './queries'

/** Start a talk: one other person and what it is about. */
function StartTalk() {
  const [who, setWho] = useState<{ id: string; label: string } | null>(null)
  const [topic, setTopic] = useState('')
  const start = useStartTalk()
  const navigate = useNavigate()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!who || !topic.trim()) return
    start.mutate({ invitee: who.id, topic: topic.trim() }, { onSuccess: (t) => void navigate(`/talks/${t.id}`) })
  }
  return (
    <Card className="talk-start">
      <h2>Start a talk</h2>
      <form onSubmit={submit}>
        {who ? (
          <div className="field">
            <span className="label">Talk with</span>
            <span className="talk-who">
              {who.label}
              <Button variant="ghost" size="sm" icon={X} aria-label={`Pick someone other than ${who.label}`} onClick={() => setWho(null)} />
            </span>
          </div>
        ) : (
          <PeoplePicker
            taken={[]}
            onPick={(p) => p.kind === 'user' && setWho({ id: p.id, label: p.label })}
            peopleOnly={{ label: 'Talk with', hint: "Only the two of you read the talk. The facilitator is the platform's AI model: it reads the talk to answer." }}
          />
        )}
        <div className="field">
          <label htmlFor="talk-topic">What about</label>
          <input id="talk-topic" className="input" value={topic} maxLength={200} onChange={(e) => setTopic(e.target.value)} />
        </div>
        {start.isError && <p className="err">{problemText(start.error)}</p>}
        <Button type="submit" variant="primary" disabled={!who || !topic.trim() || start.isPending}>
          Start talk
        </Button>
      </form>
    </Card>
  )
}

/** The talks the person started or was invited to, and a form to start one. */
export function Talks() {
  const q = useTalks()
  const me = useMe().data
  return (
    <>
      <h1>Talks</h1>
      <p className="sub">Work through a disagreement with one other person. A facilitator keeps the talk on the points that matter and ends it with next steps you both accept.</p>
      <div className="section talk-stack">
        <StartTalk />
        {q.isError && <Card className="empty">{problemText(q.error)}</Card>}
        {q.isSuccess && q.data.length > 0 && (
          <ul className="talk-list" aria-label="Your talks">
            {q.data.map((t) => {
              const other = t.starter.id === me?.id ? t.invitee : t.starter
              return (
                <li key={t.id}>
                  <Link to={`/talks/${t.id}`} className="card talk-row">
                    <strong>{t.topic}</strong>
                    <span className="muted">
                      with {other.displayName}
                      {t.agreedAt ? ', agreed' : ''}
                    </span>
                  </Link>
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </>
  )
}
