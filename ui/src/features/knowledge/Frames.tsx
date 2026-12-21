import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useId, useState } from 'react'
import { Link } from 'react-router'
import type { FrameSummary } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { useFrames } from '../../lib/queries'
import { SettingsPage } from '../settings/SettingsPage'

/** From this many Frames on, the list gets a filter. */
const FILTER_FROM = 8

/** Frames a page; a longer list gets Previous and Next. */
const PAGE_SIZE = 10

const INTRO =
  'Your organization’s context: its terms, style, goals and rules. The chat and your coding agents read these Frames when they work for you. You see the ones Frames lets you read.'

function FrameRow({ f }: { f: FrameSummary }) {
  return (
    <li className="tok-row sec-row">
      <div className="tok-main">
        <Link className="textlink" to={`/knowledge/frames/${encodeURIComponent(f.name)}`}>
          {f.name}
        </Link>
        {f.description && <span className="muted small">{f.description}</span>}
      </div>
      <dl className="tok-facts sec-facts">
        <div>
          <dt>Version</dt>
          <dd>{f.version}</dd>
        </div>
      </dl>
    </li>
  )
}

/** Knowledge, Frames: the organization's Frames the signed-in person may read, each opening as its own page. */
export function Frames() {
  const frames = useFrames()
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(0)
  const filterId = useId()
  const answer = frames.data
  const list = answer?.state === 'ok' ? (answer.frames ?? []) : []
  const q = query.trim().toLowerCase()
  const shown = q ? list.filter((f) => f.name.toLowerCase().includes(q) || f.description.toLowerCase().includes(q)) : list
  const pages = Math.max(1, Math.ceil(shown.length / PAGE_SIZE))
  // A filter can leave fewer pages than the one open.
  const at = Math.min(page, pages - 1)
  const first = at * PAGE_SIZE
  const onPage = shown.slice(first, first + PAGE_SIZE)
  const count = q ? `${shown.length} of ${list.length} Frames` : `${list.length} ${list.length === 1 ? 'Frame' : 'Frames'}`
  return (
    <SettingsPage label="Frames" intro={INTRO}>
      {frames.isError ? (
        <Banner tone="err" title={problemText(frames.error)} />
      ) : frames.isPending ? (
        <div className="muted">Loading</div>
      ) : answer && answer.state !== 'ok' ? (
        <Banner tone={answer.state === 'not_connected' ? 'warn' : 'info'} title={answer.message ?? ''} />
      ) : list.length === 0 ? (
        <EmptyState title="No Frames you can read yet." body="Frames your organization shares with you show here." />
      ) : (
        <div className="stack-sm">
          <div className="mem-bar">
            <span className="muted small" role="status">
              {count}
            </span>
            {list.length >= FILTER_FROM && (
              <>
                <label htmlFor={filterId} className="sr-only">
                  Filter Frames
                </label>
                <input
                  id={filterId}
                  type="search"
                  className="input mem-filter"
                  placeholder="Filter Frames"
                  value={query}
                  onChange={(e) => {
                    setQuery(e.target.value)
                    setPage(0)
                  }}
                />
              </>
            )}
          </div>
          {shown.length === 0 ? (
            <p className="muted tight">No Frame matches "{query.trim()}".</p>
          ) : (
            <>
              <Card>
                <ul className="tok-list" aria-label="Frames">
                  {onPage.map((f) => (
                    <FrameRow key={f.name} f={f} />
                  ))}
                </ul>
              </Card>
              {pages > 1 && (
                <nav className="mem-pager" aria-label="Frame pages">
                  <Button size="sm" variant="ghost" icon={ChevronLeft} aria-label="Previous page" disabled={at === 0} onClick={() => setPage(at - 1)} />
                  <span className="muted small">
                    Page {at + 1} of {pages}
                  </span>
                  <Button size="sm" variant="ghost" icon={ChevronRight} aria-label="Next page" disabled={at === pages - 1} onClick={() => setPage(at + 1)} />
                </nav>
              )}
            </>
          )}
        </div>
      )}
    </SettingsPage>
  )
}
