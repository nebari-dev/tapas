import { ArrowLeft } from 'lucide-react'
import { Link, useLocation } from 'react-router'

/** Everyone's reports, for platform admins and reviewers. */
export const ADMIN_REPORTS = '/admin/feedback'
/** The reports the person sent: an entry of the Settings dialog. */
export const YOUR_FEEDBACK = '/settings/feedback'

/** Where a report is shown: a page of its own, under Admin's tabs, or in the Settings dialog. The last two have a title above it. */
export type Place = 'page' | 'admin' | 'settings'
export const REPORTS_AT: Record<Place, string> = { page: '/reports', admin: ADMIN_REPORTS, settings: YOUR_FEEDBACK }
/** The heading level of a report's title there: under Admin's h1, and under the h2 of the dialog's entry. */
export const TITLE_AT = { page: 'h1', admin: 'h2', settings: 'h3' } as const

/** The filters of Admin's list a report was opened from (its address's "?..."), kept in the history entry; empty when it was opened by its address. */
export function useListFilters(): string {
  const list: unknown = (useLocation().state as { list?: unknown } | null)?.list
  return typeof list === 'string' && list.startsWith('?') ? list : ''
}

/** The way back from a page to the one above it; list goes along, so Admin's list is found as it was left. */
export function BackLink({ to, list, children }: { to: string; list?: string; children: string }) {
  return (
    <Link to={to} state={list ? { list } : undefined} className="policy-back">
      <ArrowLeft size={14} aria-hidden="true" /> {children}
    </Link>
  )
}
