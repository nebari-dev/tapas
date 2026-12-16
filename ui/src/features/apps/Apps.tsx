import { Plus } from 'lucide-react'
import { useNavigate } from 'react-router'
import { Button } from '../../components/Button'
import { AppsList, ShowFilter, useShowFilter } from './AppsFilter'
import { useAppsView, ViewSwitch } from './AppViews'
import { AttentionSection, useAttention } from './Attention'
import { Banner } from '../../components/Banner'
import { SampleGallery } from '../templates/SampleGallery'
import { StorageNotices } from './StorageNotices'
import { problemText } from '../../lib/http'
import { useStorage, useTemplates, useWorkspaces } from '../../lib/queries'

/**
 * Everything the person runs: what needs them first, then storage notices,
 * the apps, and "Try a sample" (first of all while they have no apps). Home
 * is the chat, so this is where a person without chat lands.
 */
export function Apps() {
  const apps = useWorkspaces()
  const storage = useStorage()
  const templates = useTemplates()
  const attention = useAttention()
  const navigate = useNavigate()
  const [view, setView] = useAppsView()
  const { show, setShow, shared, sharedCount } = useShowFilter()
  const list = apps.data ?? []
  const running = list.filter((w) => w.phase === 'Running').length
  const samples = <SampleGallery templates={templates.data ?? []} />
  const none = !!apps.data && list.length === 0 && sharedCount === 0
  return (
    <>
      <div className="page-top">
        <div>
          <h1>Apps</h1>
          <p>
            {apps.data ? `${running} ${running === 1 ? 'app' : 'apps'} running. ` : ''}Stopped apps keep their settings and files.
          </p>
        </div>
        <Button variant="primary" icon={Plus} className="new-app" onClick={() => navigate('/apps/new')}>
          New app
        </Button>
      </div>
      <div className="page-bar">
        <ShowFilter show={show} onChange={setShow} />
        <ViewSwitch view={view} onChange={setView} />
      </div>
      <AttentionSection attention={attention} />
      {!!storage.data?.notices?.length && (
        <div className="section">
          <StorageNotices notices={storage.data.notices} />
        </div>
      )}
      {none && samples}
      <div className="section quiet">
        {apps.isError && show !== 'shared' ? (
          <Banner tone="err" title={problemText(apps.error)} />
        ) : (
          (apps.data || show === 'shared') && <AppsList mine={list} shared={shared} show={show} view={view} />
        )}
      </div>
      {!none && samples}
    </>
  )
}
