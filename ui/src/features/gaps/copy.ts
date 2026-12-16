import type { GapReportView } from '../../api'

export type Kind = 'bug' | 'feature'

type Field = keyof Pick<GapReportView, 'happened' | 'expected' | 'steps' | 'problem' | 'solution' | 'context'>

/** Each kind's fields, in the form's order, with their labels; the server requires the same ones. */
export const FIELDS: Record<Kind, { name: Field; label: string; required: boolean; hint?: string }[]> = {
  bug: [
    { name: 'happened', label: 'What happened', required: true },
    { name: 'expected', label: 'What you expected', required: true },
    { name: 'steps', label: 'Steps to reproduce', required: false, hint: 'Optional: what you did, one step a line.' },
  ],
  feature: [
    { name: 'problem', label: 'The problem', required: true, hint: 'What you are trying to do, and what gets in the way.' },
    { name: 'solution', label: 'Proposed solution', required: false, hint: 'Optional: what would help.' },
    { name: 'context', label: 'More context', required: false, hint: 'Optional: anything else that helps.' },
  ],
}

export const KIND_LABEL: Record<Kind, string> = { bug: 'Bug', feature: 'Feature request' }

export function kindOf(s: string | null | undefined): Kind {
  return s === 'feature' ? 'feature' : 'bug'
}

/** "15 Dec 2026". */
export function day(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' }).format(d)
}
