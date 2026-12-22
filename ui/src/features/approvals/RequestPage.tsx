import { Link, useParams } from 'react-router'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { usePendingCount, useApprovalRequest } from './queries'
import { RequestCard } from './RequestCard'

/** The page a link from an app opens: the one request, as the same card the inbox shows. */
export function RequestPage() {
  const { id = '' } = useParams()
  const q = useApprovalRequest(id)
  const waiting = usePendingCount()
  if (q.isError) {
    return (
      <Card className="empty">
        {problemText(q.error)} <Link to="/activity">See your activity</Link>
      </Card>
    )
  }
  if (!q.data) return <div className="muted">Loading</div>
  return (
    <>
      <h1>Approval</h1>
      <p className="sub">
        <Link to="/activity">{waiting > 0 ? `See everything waiting on you (${waiting})` : 'See your activity'}</Link>
      </p>
      <div className="section rq-stack">
        <RequestCard request={q.data} />
      </div>
    </>
  )
}
