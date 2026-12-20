import { Plus } from 'lucide-react'
import { useId, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { CardGroup } from '../../components/CardGroup'
import { SearchBox } from '../../components/SearchBox'
import { TabList, TabPanel } from '../../components/Tabs'
import { problemText } from '../../lib/http'
import { useStorage, useTemplates, useWorkspaces } from '../../lib/queries'
import { useNewAppPath } from '../chat/queries'
import { AppSampleCard, appSamples } from '../templates/SampleCard'
import { AppGrid, AppsList, ShowFilter, shownApps, useShowFilter } from './AppsFilter'
import { AttentionSection, useAttention } from './Attention'
import { StorageNotices } from './StorageNotices'

const TABS = [
  { id: 'yours', label: 'Yours' },
  { id: 'discover', label: 'Discover' },
]

/**
 * Everything the person runs, and Discover, which has samples to start from.
 * Yours shows what needs them first, then storage notices and the apps. A
 * search looks in both. Home is the chat, so this is where a person without
 * chat lands.
 */
export function Apps() {
  const apps = useWorkspaces()
  const storage = useStorage()
  const templates = useTemplates()
  const attention = useAttention()
  const navigate = useNavigate()
  const newApp = useNewAppPath()
  const { show, setShow, shared } = useShowFilter()
  const [params, setParams] = useSearchParams()
  const [query, setQuery] = useState('')
  const base = useId()

  const tab = params.get('tab') === 'discover' ? 'discover' : 'yours'
  const open = (id: string) => {
    setQuery('')
    setParams(
      (p) => {
        if (id === 'discover') p.set('tab', id)
        else p.delete('tab')
        return p
      },
      { replace: true },
    )
  }

  const list = apps.data ?? []
  const running = list.filter((w) => w.phase === 'Running').length
  const samples = appSamples(templates.data ?? [])
  const typeName = (template: string) => templates.data?.find((t) => t.name === template)?.displayName

  const asked = query.trim()
  const matches = (...texts: (string | undefined)[]) => texts.some((t) => t?.toLowerCase().includes(asked.toLowerCase()))
  const appHits = shownApps(list, shared.data?.items ?? [], show).filter((a) =>
    a.mine
      ? matches(a.mine.displayName, a.mine.agentPrompt, typeName(a.mine.template))
      : matches(a.shared.displayName, a.shared.agentPrompt, typeName(a.shared.template), a.shared.owner.displayName),
  )
  const sampleHits = samples.filter((t) => matches(t.displayName, t.sample?.title))
  const hits = appHits.length + sampleHits.length
  const sampleCards = (ts: typeof samples) => (
    <ul className="wf-grid">
      {ts.map((t) => (
        <AppSampleCard key={t.name} template={t} />
      ))}
    </ul>
  )

  return (
    <>
      <div className="page-top">
        <div>
          <h1>Apps</h1>
          <p>
            {apps.data ? `${running} ${running === 1 ? 'app' : 'apps'} running. ` : ''}Stopped apps keep their settings and files.
          </p>
        </div>
        <Button variant="primary" icon={Plus} className="new-app" onClick={() => navigate(newApp)}>
          New app
        </Button>
      </div>
      <div className="page-bar">
        {/* Kept on the page while there is no search, so a screen reader hears the count when it comes. */}
        <p role="status" className={asked ? undefined : 'sr-only'}>
          {asked && `${hits === 0 ? 'No apps match' : hits === 1 ? '1 app matches' : `${hits} apps match`} “${asked}”`}
        </p>
        {!asked && <TabList label="Apps" tabs={TABS} selected={tab} onSelect={open} base={base} />}
        <div className="page-tools">
          {(tab === 'yours' || asked) && <ShowFilter show={show} onChange={setShow} />}
          <SearchBox label="Search apps" value={query} onChange={setQuery} />
        </div>
      </div>
      {apps.isError && show !== 'shared' && (tab === 'yours' || asked) && <Banner tone="err" title={problemText(apps.error)} />}
      {!asked ? (
        <TabPanel key={tab} base={base} id={tab}>
          {tab === 'discover' ? (
            samples.length === 0 ? (
              <p className="muted">There is nothing to discover yet.</p>
            ) : (
              <div className="wf-groups">
                <CardGroup title="Samples">{sampleCards(samples)}</CardGroup>
              </div>
            )
          ) : (
            <>
              <AttentionSection attention={attention} />
              {!!storage.data?.notices?.length && (
                <div className="section">
                  <StorageNotices notices={storage.data.notices} />
                </div>
              )}
              <div className="section quiet">
                {(apps.data || show === 'shared') && (
                  <AppsList mine={list} shared={shared} show={show} onDiscover={samples.length > 0 ? () => open('discover') : undefined} />
                )}
              </div>
            </>
          )}
        </TabPanel>
      ) : hits === 0 ? (
        <div className="wf-empty none">
          <h2>Nothing for “{asked}” yet</h2>
          <p>No app of yours or sample in Discover matches.</p>
          <div className="wf-actions">
            <Button variant="primary" onClick={() => navigate(newApp)}>
              Create an app
            </Button>
            <Button onClick={() => open('discover')}>Browse Discover</Button>
          </div>
        </div>
      ) : (
        <div className="wf-groups">
          {appHits.length > 0 && (
            <CardGroup title="Yours" count={appHits.length}>
              <div className="quiet">
                <AppGrid apps={appHits} />
              </div>
            </CardGroup>
          )}
          {sampleHits.length > 0 && (
            <CardGroup title="From Discover" count={sampleHits.length}>
              {sampleCards(sampleHits)}
            </CardGroup>
          )}
        </div>
      )}
    </>
  )
}
