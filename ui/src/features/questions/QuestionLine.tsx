import { Ban, MessageCircleQuestion, Send } from 'lucide-react'
import { useId, useState } from 'react'
import { Link } from 'react-router'
import type { PersonQuestion } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { useReply } from './queries'

/** "Alice's workflow Talk", or "Your workflow Talk" for the person's own. */
export function askerOf(q: PersonQuestion): string {
  return q.ownerIsYou ? `Your workflow ${visibleText(q.workflow)}` : `${visibleText(q.owner)}'s workflow ${visibleText(q.workflow)}`
}

/** "Due 24 Dec" when the question has a due date; empty otherwise. */
export function dueText(q: PersonQuestion): string {
  if (!q.dueAt) return ''
  return `Due ${new Date(q.dueAt).toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`
}

/** The answer dialog: a choice to pick, or the person's own words. */
function AnswerDialog({ q, onDone }: { q: PersonQuestion; onDone: () => void }) {
  const reply = useReply(q.id)
  const [text, setText] = useState('')
  const textId = useId()
  const choices = q.choices ?? []
  const send = () => reply.mutate(text.trim(), { onSuccess: onDone })
  return (
    <Confirm
      title={`${askerOf(q)} asks`}
      body={visibleText(q.question)}
      details={
        <div className="stack q-answer">
          {q.context && <p className="tight muted small q-context">{visibleLines(q.context)}</p>}
          {choices.length > 0 && (
            <div className="q-choices" role="group" aria-label="Choices">
              {choices.map((c) => (
                <Button key={c} variant={text === c ? 'primary' : 'default'} aria-pressed={text === c} onClick={() => setText(c)}>
                  {visibleText(c)}
                </Button>
              ))}
            </div>
          )}
          <div className="field">
            <label htmlFor={textId}>{choices.length > 0 ? 'Or in your own words' : 'Your answer'}</label>
            <textarea id={textId} className="input" rows={3} maxLength={2000} value={text} onChange={(e) => setText(e.target.value)} />
          </div>
          <p className="tight muted small">The workflow gets your answer and nothing else about you.</p>
        </div>
      }
      confirm="Send answer"
      icon={Send}
      busy={reply.isPending}
      blocked={text.trim() === '' ? 'Pick a choice or write an answer.' : undefined}
      error={reply.error}
      onConfirm={send}
      onCancel={onDone}
    />
  )
}

/** Asks before declining: the workflow learns only that the person declined. */
function DeclineDialog({ q, onDone }: { q: PersonQuestion; onDone: () => void }) {
  const reply = useReply(q.id)
  return (
    <Confirm
      title="Decline this question?"
      body={`${askerOf(q)} is told you declined, and nothing else.`}
      confirm="Decline"
      icon={Ban}
      danger
      busy={reply.isPending}
      error={reply.error}
      onConfirm={() => reply.mutate(undefined, { onSuccess: onDone })}
      onCancel={onDone}
    />
  )
}

/** Answer and Decline for an open question, each through its dialog. */
export function ReplyButtons({ q }: { q: PersonQuestion }) {
  const [open, setOpen] = useState<'answer' | 'decline' | ''>('')
  return (
    <span className="q-actions">
      <Button variant="primary" onClick={() => setOpen('answer')}>
        Answer
      </Button>
      <Button onClick={() => setOpen('decline')}>Decline</Button>
      {open === 'answer' && <AnswerDialog q={q} onDone={() => setOpen('')} />}
      {open === 'decline' && <DeclineDialog q={q} onDone={() => setOpen('')} />}
    </span>
  )
}

/** One question waiting on the person, as one line: who asks what, linking to its thread, with Answer and Decline. */
export function QuestionLine({ q }: { q: PersonQuestion }) {
  const due = dueText(q)
  return (
    <div className="attn-item q-line">
      <span className="attn-ico s-pending">
        <MessageCircleQuestion size={17} aria-hidden="true" />
      </span>
      <span className="grow">
        <Link to={`/questions/${encodeURIComponent(q.id)}`} className="attn-name q-text">
          {askerOf(q)} asks: {visibleText(q.question)}
        </Link>
        {due && <span className="muted small block">{due}</span>}
      </span>
      <ReplyButtons q={q} />
    </div>
  )
}
