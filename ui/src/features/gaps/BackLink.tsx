import { ArrowLeft } from 'lucide-react'
import { Link, useLocation } from 'react-router'

/** Everyone's reports, for platform admins and reviewers. */
export const ADMIN_REPORTS = '/admin/feedback'
/** The reports the person sent: an entry of the Settings dialog. */
export const YOUR_REPORTS = '/settings/reports'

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
