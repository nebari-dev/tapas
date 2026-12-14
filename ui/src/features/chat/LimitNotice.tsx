import type { ReactNode } from 'react'
import { Banner } from '../../components/Banner'
import type { AiLimit } from '../../api'
import { dollars, limitWords } from '../ai/limits'
import { when } from '../settings/admin/format'

/**
 * What a person over their monthly AI spending limit reads in chat, in place
 * of the reply's bare error: what they spent, their limit and when it resets.
 * Nothing when limits are off or they are under theirs.
 */
export function LimitNotice({ limit, children }: { limit: AiLimit | undefined; children?: ReactNode }) {
  if (!limit?.enabled || !limit.over) return null
  return (
    <Banner tone="warn" title="You have reached your AI spending limit for this month.">
      <p className="tight">
        Spent: <b>{limit.spent ? dollars(limit.spent) : 'Unknown'}</b>. Limit: <b>{limitWords(limit.limit)}</b>.
        {limit.resetsAt && (
          <>
            {' '}
            Resets: <time dateTime={limit.resetsAt}>{when(limit.resetsAt)}</time>.
          </>
        )}
      </p>
      <p className="tight">Chat and the other AI features work again then, or sooner if an admin raises your limit.</p>
      {children}
    </Banner>
  )
}
