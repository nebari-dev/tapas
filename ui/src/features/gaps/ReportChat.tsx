import { useParams } from 'react-router'
import type { ChatMessage } from '../../api'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { ADMIN_REPORTS, BackLink, useListFilters } from './BackLink'
import { useGapChat } from './queries'

/** One part of a message, as plain text: what was said, a tool's call and answer, a file's name. */
function Part({ part }: { part: Record<string, unknown> }) {
  const str = (v: unknown) => (typeof v === 'string' ? v : JSON.stringify(v, null, 2))
  switch (part.type) {
    case 'text':
    case 'reasoning':
      return <p className={part.type === 'reasoning' ? 'gap-msg-text muted' : 'gap-msg-text'}>{str(part.text)}</p>
    case 'dynamic-tool':
      return (
        <details className="gap-msg-tool">
          <summary>{`Tool: ${str(part.toolName)}`}</summary>
          {part.input !== undefined && <pre>{str(part.input)}</pre>}
          {part.output !== undefined && <pre>{str(part.output)}</pre>}
          {part.errorText !== undefined && <pre>{str(part.errorText)}</pre>}
        </details>
      )
    case 'file':
      return <p className="gap-msg-text muted">{`File: ${str(part.filename)}`}</p>
    default:
      return null
  }
}

function Message({ m }: { m: ChatMessage }) {
  return (
    <li className="gap-msg">
      <span className="gap-msg-who">{m.role === 'user' ? 'Reporter' : 'Assistant'}</span>
      {(m.parts ?? []).map((p, i) => (
        <Part key={i} part={p} />
      ))}
    </li>
  )
}

/** A chat attached to a report, read only, as it was when the report was sent. */
export function ReportChat({ inAdmin }: { inAdmin?: boolean }) {
  const list = useListFilters()
  const Title = inAdmin ? 'h2' : 'h1'
  const { id = '', chat = '' } = useParams()
  const c = useGapChat(id, chat)
  const page = (
    <>
      <BackLink to={`${inAdmin ? ADMIN_REPORTS : '/reports'}/${encodeURIComponent(id)}`} list={list}>
        The report
      </BackLink>
      {c.isError && (
        <div className="section">
          <Banner tone="err" title={problemText(c.error)} />
        </div>
      )}
      {c.data && (
        <>
          <div className="section-head page-head">
            <Title className="flush">{c.data.title}</Title>
          </div>
          <p className="sub">The messages the reporter attached, as they were when the report was sent.</p>
          <section className="section">
            <Card className="pad">
              <ol className="gap-msgs">
                {(c.data.messages ?? []).map((m) => (
                  <Message key={m.id} m={m} />
                ))}
              </ol>
            </Card>
          </section>
        </>
      )}
    </>
  )
  return inAdmin ? (
    <section className="section gap-admin" aria-label="Attached chat">
      {page}
    </section>
  ) : (
    page
  )
}
