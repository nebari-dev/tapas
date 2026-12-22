import { CircleCheck } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link, useParams } from 'react-router'
import type { Talk, TalkMessage } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { useMe } from '../../lib/queries'
import { useAcceptTalkSteps, usePostTalkMessage, useTalk } from './queries'

/** The name a message shows: the person's, or Facilitator. */
function authorOf(talk: Talk, m: TalkMessage): string {
  if (m.role === 'facilitator') return 'Facilitator (AI)'
  return m.role === 'starter' ? talk.starter.displayName : talk.invitee.displayName
}

/** The facilitator's last proposal of next steps, who accepted it, and the person's Accept. */
function NextSteps({ talk, me }: { talk: Talk; me: string }) {
  const accept = useAcceptTalkSteps(talk.id)
  const steps = talk.steps
  const items = steps.items ?? []
  if (items.length === 0) return null
  const accepted = steps.acceptedBy ?? []
  const names = accepted.map((id) => (id === me ? 'You' : id === talk.starter.id ? talk.starter.displayName : talk.invitee.displayName))
  return (
    <Card className="pad talk-steps">
      <section>
        <h2 className="card-h">Next steps</h2>
        <ol>
          {items.map((s, i) => (
            <li key={i}>
              {s.what} <span className="muted">({s.owner.displayName}, by {s.due})</span>
            </li>
          ))}
        </ol>
        {talk.agreedAt ? (
          <p className="rq-done">
            <CircleCheck size={16} aria-hidden="true" />
            You both accepted these next steps. The talk is closed.
          </p>
        ) : (
          <>
            {names.length > 0 && <p className="muted">{names.join(' and ')} accepted.</p>}
            {accept.isError && <p className="err-text">{problemText(accept.error)}</p>}
            {!accepted.includes(me) && (
              <Button variant="primary" onClick={() => accept.mutate(steps.rev)} disabled={accept.isPending}>
                Accept next steps
              </Button>
            )}
          </>
        )}
      </section>
    </Card>
  )
}

/** Write to the talk; the facilitator answers. */
function Composer({ id }: { id: string }) {
  const [text, setText] = useState('')
  // Set when Send is pressed with nothing written.
  const [empty, setEmpty] = useState(false)
  const post = usePostTalkMessage(id)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!text.trim()) {
      setEmpty(true)
      return
    }
    setEmpty(false)
    post.mutate(text.trim(), { onSuccess: () => setText('') })
  }
  return (
    <form className="talk-composer" onSubmit={submit} noValidate>
      <label htmlFor="talk-message" className="field-label">
        Your message
      </label>
      <textarea id="talk-message" className="input" rows={3} maxLength={8000} value={text} onChange={(e) => setText(e.target.value)} />
      {empty && !text.trim() && <p className="err-text">Write your message first.</p>}
      {post.isError && <p className="err-text">{problemText(post.error)}</p>}
      {post.data?.note && <p className="muted">{post.data.note}</p>}
      <div className="row talk-act">
        <Button type="submit" variant="primary" disabled={post.isPending}>
          {post.isPending ? 'Sending' : 'Send'}
        </Button>
      </div>
    </form>
  )
}

/** One talk: its messages, the next steps and, until it is agreed, the composer. */
export function TalkPage() {
  const { id = '' } = useParams()
  const q = useTalk(id)
  const me = useMe().data?.id ?? ''
  if (q.isError)
    return (
      <Card className="empty">
        {problemText(q.error)} <Link to="/talks">See your talks</Link>
      </Card>
    )
  if (!q.data) return <div className="muted">Loading</div>
  const { talk } = q.data
  const messages = q.data.messages ?? []
  return (
    <>
      <h1>{talk.topic}</h1>
      <p className="sub">
        {talk.starter.displayName} and {talk.invitee.displayName}, with an AI facilitator. Only the two of you read this talk; the facilitator's model reads it to answer.
      </p>
      <div className="section talk-stack">
        <div className="talk-messages" aria-label="Messages">
          {messages.map((m) => (
            <article key={m.seq} className={`talk-msg ${m.role}${m.author === me ? ' mine' : ''}`}>
              <strong>{authorOf(talk, m)}</strong>
              <p>{m.text}</p>
            </article>
          ))}
        </div>
        <NextSteps talk={talk} me={me} />
        {!talk.agreedAt && <Composer id={talk.id} />}
      </div>
    </>
  )
}
