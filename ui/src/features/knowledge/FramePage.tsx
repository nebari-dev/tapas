import { ArrowLeft } from 'lucide-react'
import { lazy, Suspense } from 'react'
import { Link, useParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { ApiError, problemText } from '../../lib/http'
import { useFrame } from '../../lib/queries'
import { SettingsPage } from '../settings/SettingsPage'

// The Markdown renderer loads when a Frame is first opened.
const FrameMarkdown = lazy(() => import('./FrameMarkdown').then((m) => ({ default: m.FrameMarkdown })))

/** Knowledge, one Frame: its Markdown as an agent reads it, with what it inherits. */
export function FramePage() {
  const { name = '' } = useParams()
  const frame = useFrame(name)
  const answer = frame.data
  return (
    <SettingsPage
      label={name}
      intro={
        <Link className="textlink row" to="/knowledge/frames">
          <ArrowLeft size={14} aria-hidden="true" />
          All Frames
        </Link>
      }
    >
      {frame.isError ? (
        <Banner tone={frame.error instanceof ApiError && frame.error.status === 404 ? 'info' : 'err'} title={problemText(frame.error)} />
      ) : frame.isPending ? (
        <div className="muted">Loading</div>
      ) : answer && answer.state !== 'ok' ? (
        <Banner tone={answer.state === 'not_connected' ? 'warn' : 'info'} title={answer.message ?? ''} />
      ) : (
        <Suspense fallback={<div className="muted">Loading</div>}>
          <FrameMarkdown name={name} text={answer?.markdown ?? ''} />
        </Suspense>
      )}
    </SettingsPage>
  )
}
