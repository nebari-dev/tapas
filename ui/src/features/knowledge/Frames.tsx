import { ChevronLeft, ChevronRight, GitFork, List } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import type { FrameSummary } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { SearchBox } from '../../components/SearchBox'
import { Segmented } from '../../components/Segmented'
import { problemText } from '../../lib/http'
import { useFrameHierarchy, useFrames } from '../../lib/queries'
import { SettingsPage } from '../settings/SettingsPage'
import { FrameHierarchy } from './FrameHierarchy'

/** Frames a page; a longer list gets Previous and Next. */
const PAGE_SIZE = 10

const INTRO =
  'Your organization’s context: its terms, style, goals and rules. The chat and your coding agents read these Frames when they work for you. You see the ones Frames lets you read.'

type View = 'list' | 'hierarchy'

const VIEWS = [
  { value: 'list' as const, label: 'List', icon: List },
  { value: 'hierarchy' as const, label: 'Hierarchy', icon: GitFork },
]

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

/** The Frames whose name or summary holds query. */
function matching(list: FrameSummary[], query: string): FrameSummary[] {
  const q = query.trim().toLowerCase()
  return q ? list.filter((f) => f.name.toLowerCase().includes(q) || f.description.toLowerCase().includes(q)) : list
}

/** The Frames a search left, ten a page. */
function FrameList({ shown, query }: { shown: FrameSummary[]; query: string }) {
  const [page, setPage] = useState(0)
  const pages = Math.max(1, Math.ceil(shown.length / PAGE_SIZE))
  // A search can leave fewer pages than the one open.
  const at = Math.min(page, pages - 1)
  const first = at * PAGE_SIZE
  const onPage = shown.slice(first, first + PAGE_SIZE)
  return (
    <>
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
    </>
  )
}

/** What the list or the hierarchy answered, or why there is nothing to show. */
function Answer({ query, children }: { query: ReturnType<typeof useFrames>; children: (frames: FrameSummary[], incomplete: boolean) => ReactNode }) {
  const answer = query.data
  if (query.isError) return <Banner tone="err" title={problemText(query.error)} />
  if (query.isPending) return <div className="muted">Loading</div>
  if (answer && answer.state !== 'ok') return <Banner tone={answer.state === 'not_connected' ? 'warn' : 'info'} title={answer.message ?? ''} />
  const frames = answer?.frames ?? []
  if (frames.length === 0) return <EmptyState title="No Frames you can read yet." body="Frames your organization shares with you show here." />
  return children(frames, answer?.incomplete === true)
}

/** The hierarchy, read only when it is shown: it reads Frames once per Frame. */
function HierarchyView() {
  const hierarchy = useFrameHierarchy()
  return (
    <Answer query={hierarchy}>
      {(frames, incomplete) => (
        <>
          {incomplete && <Banner tone="info" title="Some Frames could not be read, so links between them may be missing." />}
          <FrameHierarchy frames={frames} />
        </>
      )}
    </Answer>
  )
}

/** Knowledge, Frames: the organization's Frames the signed-in person may read, as a list or as what inherits from what. */
export function Frames() {
  const frames = useFrames()
  const [params, setParams] = useSearchParams()
  const view: View = params.get('view') === 'hierarchy' ? 'hierarchy' : 'list'
  const [query, setQuery] = useState('')
  const choose = (next: View) =>
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (next === 'list') p.delete('view')
        else p.set('view', next)
        return p
      },
      { replace: true },
    )
  const list = frames.data?.state === 'ok' ? (frames.data.frames ?? []) : []
  // The tools show once Frames answered with Frames to show.
  const ready = list.length > 0
  const searching = view === 'list' && query.trim() !== ''
  const shown = searching ? matching(list, query) : list
  const count = searching ? `${shown.length} of ${list.length} Frames` : `${list.length} ${list.length === 1 ? 'Frame' : 'Frames'}`
  return (
    <SettingsPage label="Frames" intro={INTRO}>
      <div className="stack-sm">
        {ready && (
          <div className="page-bar fr-bar">
            <p role="status">{count}</p>
            <div className="page-tools">
              <Segmented label="View" value={view} options={VIEWS} onChange={choose} />
              {/* The hierarchy draws every Frame, so the search waits until the list is back. */}
              <SearchBox label="Search Frames" value={query} onChange={setQuery} disabled={view === 'hierarchy'} />
            </div>
          </div>
        )}
        {view === 'hierarchy' && ready ? <HierarchyView /> : <Answer query={frames}>{() => <FrameList shown={shown} query={query} />}</Answer>}
      </div>
    </SettingsPage>
  )
}
