import { Trash2 } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import type { MemoryView } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { EmptyState } from '../../components/EmptyState'
import { ApiError, problemText } from '../../lib/http'
import { useDeleteMemory, useMemories } from '../../lib/queries'
import { useAgentStatus } from '../ai/ai'
import { SettingsPage } from './SettingsPage'

const HINT = 'Tell pi or a coding agent "remember that ..." to add one.'

/** From this many memories on, the list gets a filter. */
const FILTER_FROM = 8

/** Whether both times fall on the same day as the list shows it. */
const sameDay = (a: string, b: string) => day(a) === day(b)

/** "27 Nov 2026". */
function day(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' }).format(d)
}

function MemoryRow({ m }: { m: MemoryView }) {
  const del = useDeleteMemory(m.id)
  const [asking, setAsking] = useState(false)
  const btn = useRef<HTMLButtonElement>(null)
  return (
    <li className="tok-row sec-row">
      <div className="tok-main">
        <span>{m.text}</span>
      </div>
      <dl className="tok-facts sec-facts">
        <div>
          <dt>Saved</dt>
          <dd>{day(m.createdAt)}</dd>
        </div>
        {!sameDay(m.createdAt, m.updatedAt) && (
          <div>
            <dt>Updated</dt>
            <dd>{day(m.updatedAt)}</dd>
          </div>
        )}
      </dl>
      <div className="tok-act sec-act row">
        <Button ref={btn} size="sm" variant="ghost" icon={Trash2} aria-label={`Delete the memory: ${m.text}`} onClick={() => setAsking(true)}>
          <span className="tok-act-label">Delete</span>
        </Button>
      </div>
      {asking && (
        <Confirm
          title="Delete this memory?"
          body={`Agents stop recalling this within 2 minutes: ${m.text}`}
          confirm="Delete"
          icon={Trash2}
          danger
          busy={del.isPending}
          error={del.isError ? del.error : undefined}
          onConfirm={() => del.mutate()}
          onCancel={() => {
            del.reset()
            setAsking(false)
            btn.current?.focus()
          }}
        />
      )}
    </li>
  )
}

/** Settings, Memories: what the platform's memory service holds about the signed-in person, each of which they can delete. */
export function Memories() {
  const memories = useMemories()
  // On their own key a person's agents never reach the platform's memory.
  const own = useAgentStatus().data?.mode === 'own'
  const [query, setQuery] = useState('')
  const filterId = useId()
  const list = memories.data ?? []
  const q = query.trim().toLowerCase()
  const shown = q ? list.filter((m) => m.text.toLowerCase().includes(q)) : list
  const filtering = list.length >= FILTER_FROM
  return (
    <SettingsPage
      label="Memories"
      title="Memories"
      part="memories"
      intro={
        <>
          What pi and your coding agents remember about you. They pick up lasting things you tell them, such as your role, the tools
          you prefer and the projects you work on, and use them in later conversations. {HINT}
        </>
      }
    >
      {own && !memories.isError && <Banner tone="info" title="Your agents run on your own key, so they do not use or add memories." />}
      {memories.isError ? (
        <Banner tone={memories.error instanceof ApiError && memories.error.status === 404 ? 'info' : 'err'} title={problemText(memories.error)} />
      ) : memories.isPending ? (
        <div className="muted">Loading</div>
      ) : list.length === 0 ? (
        <EmptyState title="Nothing remembered yet." body={HINT} />
      ) : (
        <div className="stack-sm">
          <div className="mem-bar">
            <span className="muted small" role="status">
              {q ? `${shown.length} of ${list.length} memories` : `${list.length} ${list.length === 1 ? 'memory' : 'memories'}`}
            </span>
            {filtering && (
              <>
                <label htmlFor={filterId} className="sr-only">
                  Filter memories
                </label>
                <input id={filterId} type="search" className="input mem-filter" placeholder="Filter memories" value={query} onChange={(e) => setQuery(e.target.value)} />
              </>
            )}
          </div>
          {shown.length === 0 ? (
            <p className="muted tight">No memory matches "{query.trim()}".</p>
          ) : (
            <Card>
              <ul className="tok-list" aria-label="Memories">
                {shown.map((m) => (
                  <MemoryRow key={m.id} m={m} />
                ))}
              </ul>
            </Card>
          )}
        </div>
      )}
    </SettingsPage>
  )
}
