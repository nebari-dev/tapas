import { Link, useParams } from 'react-router'
import { Drafts, History } from './DraftsAndHistory'

/** Another person's app the viewer can edit: its drafts and its history. They have no management page for it. */
export function EditingPage() {
  const { owner = '', name = '' } = useParams()
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/apps">Apps</Link> / {name}
      </nav>
      <h1>Drafts of {name}</h1>
      <div className="section two">
        <Drafts name={name} owner={owner} />
        <History name={name} owner={owner} />
      </div>
    </>
  )
}
