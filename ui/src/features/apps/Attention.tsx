import { CircleAlert, Hourglass } from 'lucide-react'
import { Link } from 'react-router'
import { Card } from '../../components/Card'
import { More } from '../../components/More'
import { PartTitle } from '../../components/Section'
import { useFeatureAttention, type AttentionEntry } from '..'
import { count } from '../../lib/plural'
import { useWorkspaces } from '../../lib/queries'
import { problemStep } from './status'

const SHOWN_ATTENTION = 2

export function AttentionItem({ item }: { item: AttentionEntry }) {
  const Icon = item.failed ? CircleAlert : Hourglass
  return (
    <Link to={item.to} className="attn-item">
      <span className={`attn-ico ${item.failed ? 's-failed' : 's-pending'}`}>
        <Icon size={17} aria-hidden="true" />
      </span>
      <span className="grow">
        <span className="attn-name">{item.name}</span>
        <span className="muted small block">{item.note}</span>
      </span>
      <span className="btn sm">{item.action}</span>
    </Link>
  )
}

/**
 * What needs the person: apps that failed or are stuck, and each feature's
 * items (failed jobs, waiting approvals). The Apps page lists them and the
 * Apps nav item shows how many.
 */
export function useAttention(): AttentionEntry[] {
  const list = useWorkspaces().data ?? []
  const featureAttention = useFeatureAttention()
  return [
    ...list
      .filter((w) => problemStep(w))
      .map((w) => ({
        key: `app:${w.name}`,
        to: `/apps/${encodeURIComponent(w.name)}`,
        name: w.displayName,
        note: problemStep(w)?.title,
        failed: w.phase === 'Failed',
        action: w.phase === 'Failed' ? 'See fix' : 'Details',
      })),
    ...featureAttention,
  ]
}

/** "Needs your attention", the first two items and a fold for the rest; nothing when there are none. */
export function AttentionSection({ attention }: { attention: AttentionEntry[] }) {
  if (attention.length === 0) return null
  return (
    <section className="section quiet" aria-labelledby="attn-h">
      <div className="section-head">
        <PartTitle part="attention" id="attn-h">
          Needs your attention
        </PartTitle>
        <span className="sub">
          {attention.length} {attention.length === 1 ? 'item' : 'items'}
        </span>
      </div>
      <Card className="attn">
        {attention.slice(0, SHOWN_ATTENTION).map((a) => (
          <AttentionItem key={a.key} item={a} />
        ))}
        {attention.length > SHOWN_ATTENTION && (
          <div className="attn-more">
            <More closed={`Show ${count(attention.length - SHOWN_ATTENTION, 'more item')}`} open={`Hide ${count(attention.length - SHOWN_ATTENTION, 'item')}`}>
              {attention.slice(SHOWN_ATTENTION).map((a) => (
                <AttentionItem key={a.key} item={a} />
              ))}
            </More>
          </div>
        )}
      </Card>
    </section>
  )
}
