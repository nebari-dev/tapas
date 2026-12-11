import { Calendar, ChartColumn, ClipboardCheck, PanelLeft, type LucideIcon } from 'lucide-react'

/** A prompt suggestion under a new chat's composer: choosing it fills the composer. */
export interface Suggestion {
  label: string
  icon: LucideIcon
  /** The icon's color, so the chips are easy to tell apart. */
  tone: 'blue' | 'amber' | 'green' | 'navy'
  prompt: string
}

export const SUGGESTIONS: Suggestion[] = [
  {
    label: 'Build a deal pipeline board',
    icon: PanelLeft,
    tone: 'blue',
    prompt: 'Build me a deal pipeline board app, with columns for Lead, Qualified, Proposal and Won, and cards I can drag between them.',
  },
  {
    label: 'Build a deal scorecard',
    icon: ClipboardCheck,
    tone: 'amber',
    prompt: 'Build me a deal scorecard app: score each deal against a list of criteria, with a total for each and a ranking of all of them.',
  },
  {
    label: 'Build a meeting scheduler',
    icon: Calendar,
    tone: 'green',
    prompt: 'Build me a meeting scheduler app: people mark the times they are free, and it shows the slots that work for everyone.',
  },
  {
    label: 'Build a pricing calculator',
    icon: ChartColumn,
    tone: 'navy',
    prompt: 'Build me a pricing calculator app: pick a plan, the number of seats and a discount, and see the monthly and yearly price.',
  },
]
