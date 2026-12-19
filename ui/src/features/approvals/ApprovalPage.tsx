import { Link, useParams } from 'react-router'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { usePlan } from '../ai/ai'
import { ApprovalCard } from './ApprovalCard'
import { useToast } from './parts'
import { usePendingCount } from './queries'

/** The page an agent's approve link opens: the one request, as the same card the inbox shows. */
export function ApprovalPage() {
  const { id = '' } = useParams()
  const q = usePlan(id)
  const waiting = usePendingCount()
  const toast = useToast()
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
        <ApprovalCard plan={q.data} toast={toast.show} />
      </div>
      {toast.node}
    </>
  )
}
