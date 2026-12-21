import { House } from 'lucide-react'
import { Link } from 'react-router'
import { Card } from '../components/Card'

/** Any address the web UI has no page for: says so, and leads back Home. */
export function NotFound() {
  return (
    <>
      <h1>Page not found</h1>
      <Card className="pad section not-found">
        <p>There is no page at this address. The link may be mistyped, or the page may have moved.</p>
        <div className="bar">
          <Link to="/" className="btn primary">
            <House size={16} aria-hidden="true" />
            Go to Home
          </Link>
        </div>
      </Card>
    </>
  )
}
