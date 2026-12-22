import { Link, useParams } from 'react-router'
import type { PersonQuestion } from '../../api'
import { Card } from '../../components/Card'
import { PartTitle } from '../../components/Section'
import { ago } from '../../lib/ago'
import { problemText } from '../../lib/http'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { askerOf, dueText, ReplyButtons } from './QuestionLine'
import { useQuestionThread } from './queries'

const STATE_TEXT: Record<string, string> = {
  open: 'Waiting on your answer',
  answered: 'You answered',
  declined: 'You declined',
  overdue: 'It passed its due date',
  withdrawn: 'The workflow was removed',
}

/** One question of the thread: what it asked, when, and how it ended. */
function Asked({ q, current }: { q: PersonQuestion; current?: boolean }) {
  const due = dueText(q)
  return (
    <li className="q-item" aria-current={current || undefined}>
      <p className="tight">
        <b>{visibleText(q.question)}</b>
      </p>
      {q.context && <p className="tight muted small q-context">{visibleLines(q.context)}</p>}
      {(q.choices ?? []).length > 0 && <p className="tight muted small">Choices: {(q.choices ?? []).map(visibleText).join(', ')}</p>}
      <p className="tight muted small">
        Asked {ago(q.askedAt)}
        {due && ` · ${due}`} · {STATE_TEXT[q.state] ?? q.state}
      </p>
      {q.state === 'answered' && <p className="tight q-said">{visibleLines(q.answer ?? '')}</p>}
    </li>
  )
}

/**
 * A question asked of the person and its thread: every question the same
 * workflow copy asked them, with their answers, read-only but for answering
 * the open one. It shows nothing else of the workflow's owner.
 */
export function QuestionPage() {
  const { id = '' } = useParams()
  const q = useQuestionThread(id)
  if (q.isError) {
    return (
      <Card className="empty">
        {problemText(q.error)} <Link to="/activity">See your activity</Link>
      </Card>
    )
  }
  if (!q.data) return <div className="muted">Loading</div>
  const { question, thread } = q.data
  const earlier = thread.filter((t) => t.id !== question.id)
  return (
    <>
      <div className="page-top">
        <div>
          <h1>{askerOf(question)} asks</h1>
          <p>
            <Link to="/activity">Back to your activity</Link>
          </p>
        </div>
      </div>
      <section className="section quiet" aria-labelledby="q-now">
        <div className="section-head">
          <PartTitle part="attention" id="q-now">
            {question.state === 'open' ? 'Waiting on you' : 'This question'}
          </PartTitle>
        </div>
        <Card className="pad stack">
          <ul className="plain q-thread">
            <Asked q={question} current />
          </ul>
          {question.state === 'open' && (
            <div>
              <ReplyButtons q={question} />
            </div>
          )}
        </Card>
      </section>
      <section className="section quiet" aria-labelledby="q-earlier">
        <div className="section-head">
          <PartTitle part="history" id="q-earlier">
            Its other questions to you
          </PartTitle>
        </div>
        {earlier.length === 0 ? (
          <p className="muted">This workflow asked you nothing else.</p>
        ) : (
          <Card className="pad">
            <ul className="plain q-thread">
              {earlier.map((t) => (
                <Asked key={t.id} q={t} />
              ))}
            </ul>
          </Card>
        )}
      </section>
    </>
  )
}
