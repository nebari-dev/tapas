import { Link, useParams } from 'react-router'
import { CollaboratorsPanel } from './CollaboratorsPanel'

/** Another person's app the viewer collaborates on: its collaborators and changes. They have no management page for it. */
export function CollabPage() {
  const { owner = '', name = '' } = useParams()
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/apps">Apps</Link> / {name}
      </nav>
      <h1>Changes to {name}</h1>
      <div className="section">
        <CollaboratorsPanel name={name} owner={owner} />
      </div>
    </>
  )
}
