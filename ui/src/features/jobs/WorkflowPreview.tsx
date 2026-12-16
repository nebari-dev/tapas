// The small pictures on workflow cards. Those in Discover are examples of
// what a workflow produces, drawn with made-up content and hidden from screen
// readers; a job of the person's own shows its recent runs instead.
import type { ReactNode } from 'react'
import type { PreviewKind } from './discover'
import { RunStrip } from './RunStrip'

const Line = ({ width }: { width: number }) => <span className="wfp-line" style={{ width }} />

function Bars({ heights, labels }: { heights: number[]; labels?: string }) {
  const top = Math.max(...heights)
  return (
    <div className="wfp-bars">
      {heights.map((height, i) => (
        <span key={i} className="wfp-bar">
          <span className={height === top ? 'on' : undefined} style={{ height }} />
          {labels?.[i]}
        </span>
      ))}
    </div>
  )
}

const KINDS: Record<PreviewKind, { title: string; body: ReactNode }> = {
  brief: {
    title: "Today's brief",
    body: [72, 52, 60].map((w, i) => (
      <div key={w} className="wfp-row">
        <span className={i === 0 ? 'wfp-check on' : 'wfp-check'} />
        <Line width={w} />
      </div>
    )),
  },
  inbox: {
    title: 'Inbox',
    body: (['err', 'warn', 'idle'] as const).map((tone, i) => (
      <div key={tone} className="wfp-row">
        <span className={`wfp-dot ${tone}`} />
        <Line width={[70, 56, 64][i]} />
      </div>
    )),
  },
  recap: { title: 'Week 50', body: <Bars heights={[18, 30, 14, 40, 26]} /> },
  meetings: {
    title: 'Mon · 3 calls',
    body: ['10:00', '13:30', '16:00'].map((time, i) => (
      <div key={time} className="wfp-row">
        <span className="wfp-time">{time}</span>
        <Line width={[48, 40, 52][i]} />
      </div>
    )),
  },
  digest: {
    title: '12 docs changed',
    body: [66, 52, 60].map((w) => (
      <div key={w} className="wfp-row">
        <span className="wfp-doc" />
        <Line width={w} />
      </div>
    )),
  },
}

/** An example of what a workflow produces, as the small tilted card in its card's corner. */
export function WorkflowPreview({ kind, title }: { kind: PreviewKind; title?: string }) {
  return (
    <div className="wf-preview" aria-hidden="true">
      <span>{title ?? KINDS[kind].title}</span>
      {KINDS[kind].body}
    </div>
  )
}

/** A job's latest runs, in the same small card. */
export function RunsPreview({ recent }: { recent: string[] }) {
  return (
    <div className="wf-preview">
      <span>Recent runs</span>
      <RunStrip recent={recent} />
    </div>
  )
}

/** The larger example on a featured card. */
export function FeaturedPreview({ kind }: { kind: PreviewKind }) {
  if (kind === 'recap') {
    const stats = { decisions: 3, meetings: 7, 'docs changed': 4 }
    return (
      <div className="wf-feat-preview recap" aria-hidden="true">
        <div>
          <span>Week 50 recap</span>
          {Object.entries(stats).map(([what, n]) => (
            <span key={what} className="muted">
              <b>{n}</b> {what}
            </span>
          ))}
        </div>
        <Bars heights={[38, 62, 30, 80, 52]} labels="MTWTF" />
      </div>
    )
  }
  const mail = [
    ['err', 'Reply today', 'Northwind · contract redlines'],
    ['warn', 'This week', 'Meridian · onboarding dates'],
    ['idle', 'FYI', 'Halcyon · notes from Tuesday'],
  ]
  return (
    <div className="wf-feat-preview" aria-hidden="true">
      <span>Inbox · 3 need you today</span>
      {mail.map(([tone, tag, subject]) => (
        <span key={tag} className="wfp-mail muted">
          <span className={`wfp-tag ${tone}`}>{tag}</span>
          {subject}
        </span>
      ))}
    </div>
  )
}
