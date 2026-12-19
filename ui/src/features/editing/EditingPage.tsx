import { Link, useParams } from 'react-router'
import { useShared } from '../../lib/queries'
import { Drafts, History } from './DraftsAndHistory'

/** Another person's app the viewer can edit: its drafts and its history. They have no management page for it. */
export function EditingPage() {
  const { owner = '', name = '' } = useParams()
  const app = useShared().data?.items?.find((a) => a.owner.id === owner && a.name === name)
  // Until the list arrives, and for an app no longer shared, the name is all there is.
  const title = app?.displayName ?? name
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/apps">Apps</Link> / {title}
      </nav>
      <h1>Drafts of {title}</h1>
      <div className="section two">
        <Drafts name={name} owner={owner} app={{ displayName: title, ownerName: app?.owner.displayName ?? 'its owner' }} />
        <History name={name} owner={owner} />
      </div>
    </>
  )
}
