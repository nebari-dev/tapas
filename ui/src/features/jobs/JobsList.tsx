import { Clock, Plus, Search, Share2, X } from 'lucide-react'
import { useId, useRef, useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import type { JobView, Template } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Pill } from '../../components/Pill'
import { TabList, TabPanel } from '../../components/Tabs'
import { brand, shortName } from '../../lib/brand'
import { problemText } from '../../lib/http'
import { useTemplates } from '../../lib/queries'
import { usePendingPlans } from '../approvals/queries'
import { useChatStatus } from '../chat/queries'
import { chatWithPrompt } from '../chat/shell'
import { describePrompt, DISCOVER, type DiscoverSection } from './discover'
import { outcomeLabel, outcomeStatus, when } from './format'
import { useJobs } from './queries'
import { DiscoverCard, FeaturedCard, JobCard, jobSchedule, SampleCard } from './WorkflowCard'
import { WorkflowPreview } from './WorkflowPreview'
import { useSharingOn } from '../workflows/queries'

export function LastRunPill({ job }: { job: Pick<JobView, 'lastRun'> }) {
  const r = job.lastRun
  return r ? <Pill status={outcomeStatus(r.outcome)} label={outcomeLabel(r.outcome)} /> : <span className="faint small">Never run</span>
}

/** When a job runs next, or why it does not. */
export function NextRun({ job }: { job: Pick<JobView, 'schedule' | 'nextRuns'> }) {
  const s = job.schedule
  if (!s) return <span className="faint">On demand</span>
  if (s.paused) return <span className="faint">Paused</span>
  const next = job.nextRuns?.[0]
  return <>{next ? when(next, s.timeZone) : ''}</>
}

const TABS = [
  { id: 'yours', label: 'Yours' },
  { id: 'discover', label: 'Discover' },
]

/** The names of the jobs an agent asks to change, with the connector calls they may make: those plans wait for the person. */
function useWaitingJobs(): Set<string> {
  const plans = usePendingPlans().data ?? []
  return new Set(plans.filter((p) => p.planned.action === 'job-connectors').map((p) => p.planned.target))
}

/** A titled group of cards; count says how many a search found. */
function Group({ title, count, children }: { title: string; count?: number; children: ReactNode }) {
  const id = useId()
  return (
    <section className="wf-group" aria-labelledby={id}>
      <h2 id={id}>
        {title}
        {count !== undefined && <span className="wf-count">{count}</span>}
      </h2>
      {children}
    </section>
  )
}

/** Where a new workflow starts: the chat builds it with the person; without the chat they fill in the form. */
const newWorkflow = (chat: boolean, about?: string) => (chat ? chatWithPrompt(describePrompt(about)) : '/jobs/new')

/** The ways on from an empty page. */
function Actions({ chat, about, onDiscover }: { chat: boolean; about?: string; onDiscover: () => void }) {
  return (
    <div className="wf-actions">
      <Link className="btn primary" to={newWorkflow(chat, about)}>
        {chat ? 'Describe a workflow' : 'Create a workflow'}
      </Link>
      <Button onClick={onDiscover}>Browse Discover</Button>
    </div>
  )
}

function NoWorkflows({ chat, onDiscover }: { chat: boolean; onDiscover: () => void }) {
  return (
    <div className="wf-empty">
      <div className="wf-empty-art" aria-hidden="true">
        <WorkflowPreview kind="recap" />
        <WorkflowPreview kind="inbox" />
        <WorkflowPreview kind="brief" />
        <span className="wf-empty-clock">
          <Clock size={20} />
        </span>
      </div>
      <h2>Put your routine on autopilot</h2>
      <p>
        Workflows run on a schedule you set and leave the results here for you. Start from an example or {chat ? 'describe' : 'create'} your own.
      </p>
      <Actions chat={chat} onDiscover={onDiscover} />
    </div>
  )
}

function Discover({ sections, samples }: { sections: DiscoverSection[]; samples: Template[] }) {
  if (sections.length === 0 && samples.length === 0) return <p className="muted">There is nothing to discover yet.</p>
  return (
    <div className="wf-groups">
      {sections.map((s) => (
        <Group key={s.title} title={s.title}>
          <ul className={s.featured ? 'wf-grid featured' : 'wf-grid'}>
            {s.items.map((item) => (s.featured ? <FeaturedCard key={item.id} item={item} /> : <DiscoverCard key={item.id} item={item} />))}
          </ul>
        </Group>
      ))}
      {samples.length > 0 && (
        <Group title="Samples">
          <ul className="wf-grid">
            {samples.map((t) => (
              <SampleCard key={t.name} template={t} />
            ))}
          </ul>
        </Group>
      )}
    </div>
  )
}

const JobCards = ({ jobs, waiting }: { jobs: JobView[]; waiting: Set<string> }) => (
  <ul className="wf-grid yours">
    {jobs.map((j) => (
      <JobCard key={j.name} job={j} waiting={waiting.has(j.name)} />
    ))}
  </ul>
)

/** The Workflows page: the person's jobs, and Discover, which has workflows to start from. A search looks in both. */
export function JobsList() {
  const jobs = useJobs()
  const templates = useTemplates()
  const chat = useChatStatus().data?.enabled === true
  const sharing = useSharingOn()
  const waiting = useWaitingJobs()
  const [params, setParams] = useSearchParams()
  const [query, setQuery] = useState('')
  const field = useRef<HTMLInputElement>(null)
  const base = useId()

  const tab = params.get('tab') === 'discover' ? 'discover' : 'yours'
  const open = (id: string) => {
    setQuery('')
    setParams(id === 'discover' ? { tab: id } : {}, { replace: true })
  }

  const list = jobs.data ?? []
  // Discover's own workflows are built in the chat, so without it only the samples are offered.
  const sections = chat ? DISCOVER : []
  const samples = (templates.data ?? []).filter((t) => t.jobs?.sample)

  const asked = query.trim()
  const matches = (...texts: (string | undefined)[]) => texts.some((t) => t?.toLowerCase().includes(asked.toLowerCase()))
  const myHits = list.filter((j) => matches(j.displayName, j.command, j.source, jobSchedule(j)))
  const ideaHits = sections.flatMap((s) => s.items).filter((i) => matches(i.title, i.body, i.schedule))
  const sampleHits = samples.filter((t) => matches(t.jobs?.sample?.title, t.displayName))
  const discoverHits = ideaHits.length + sampleHits.length
  const hits = myHits.length + discoverHits

  return (
    <>
      <div className="page-top">
        <div>
          <h1>Workflows</h1>
          <p>Things that run in the background and do work for you, on a schedule or whenever you ask.</p>
        </div>
        {sharing && (
          <Link className="btn" to="/workflows/shared">
            <Share2 size={16} aria-hidden="true" />
            Shared workflows
          </Link>
        )}
        <Link className="btn primary" to={newWorkflow(chat)}>
          <Plus size={16} aria-hidden="true" />
          New workflow
        </Link>
      </div>

      <div className="page-bar">
        {/* Kept on the page while there is no search, so a screen reader hears the count when it comes. */}
        <p role="status" className={asked ? undefined : 'sr-only'}>
          {asked && `${hits === 0 ? 'No workflows match' : hits === 1 ? '1 workflow matches' : `${hits} workflows match`} “${asked}”`}
        </p>
        {!asked && <TabList label="Workflows" tabs={TABS} selected={tab} onSelect={open} base={base} />}
        {(tab === 'discover' || list.length > 0 || asked) && (
          <div className="wf-search">
            <Search size={14} aria-hidden="true" />
            <input
              ref={field}
              type="search"
              aria-label="Search workflows"
              placeholder="Search workflows"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            {query && (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => {
                  setQuery('')
                  field.current?.focus()
                }}
              >
                <X size={14} aria-hidden="true" />
              </button>
            )}
          </div>
        )}
      </div>

      {jobs.isError && (tab === 'yours' || asked) && <Banner tone="err" title={problemText(jobs.error)} />}
      {!asked ? (
        <TabPanel key={tab} base={base} id={tab}>
          {tab === 'discover' ? (
            <Discover sections={sections} samples={samples} />
          ) : (
            jobs.data && (list.length === 0 ? <NoWorkflows chat={chat} onDiscover={() => open('discover')} /> : <JobCards jobs={list} waiting={waiting} />)
          )}
        </TabPanel>
      ) : hits === 0 ? (
        <div className="wf-empty none">
          <h2>Nothing for “{asked}” yet</h2>
          <p>
            No workflow of yours or in Discover matches.
            {chat && ` Describe what you want and ${shortName(brand().name)} builds it with you.`}
          </p>
          <Actions chat={chat} about={asked} onDiscover={() => open('discover')} />
        </div>
      ) : (
        <div className="wf-groups">
          {myHits.length > 0 && (
            <Group title="Yours" count={myHits.length}>
              <JobCards jobs={myHits} waiting={waiting} />
            </Group>
          )}
          {discoverHits > 0 && (
            <Group title="From Discover" count={discoverHits}>
              <ul className="wf-grid">
                {ideaHits.map((i) => (
                  <DiscoverCard key={i.id} item={i} />
                ))}
                {sampleHits.map((t) => (
                  <SampleCard key={t.name} template={t} />
                ))}
              </ul>
            </Group>
          )}
        </div>
      )}
    </>
  )
}
