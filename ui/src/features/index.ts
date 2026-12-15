import type { LucideIcon } from 'lucide-react'
import type { RouteObject } from 'react-router'
import { approvalsFeature } from './approvals'
import { chatFeature } from './chat'
import { deviceFeature } from './device'
import { filesFeature } from './files'
import { homeFeature } from './home'
import { jobsFeature } from './jobs'
import { talksFeature } from './talks'
import { terminalFeature } from './terminal'

export interface NavEntry {
  to: string
  label: string
  icon: LucideIcon
  /** A hook: how many things wait there, shown as a count beside the label. */
  useCount?: () => number
  /** A hook: whether the entry shows at all (the feature may be off on the server); shown when absent. */
  useShown?: () => boolean
  /** Listed above Apps; the rest come after it. */
  first?: boolean
}

/** One line of the Apps page's "Needs your attention", whichever feature it comes from. */
export interface AttentionEntry {
  key: string
  to: string
  name: string
  note?: string
  failed: boolean
  action: string
}

/** What a feature adds to the shell: its pages, a nav entry and attention items. */
export interface FeatureModule {
  id: string
  routes: RouteObject[]
  nav?: NavEntry
  /** A hook, called on every render of the shell and the Apps page in the same order. */
  useAttention?: () => AttentionEntry[]
}

/** Static: a feature exists in the UI when it is listed here. */
export const features: FeatureModule[] = [homeFeature, chatFeature, jobsFeature, filesFeature, terminalFeature, approvalsFeature, talksFeature, deviceFeature]

export function useFeatureAttention(): AttentionEntry[] {
  return features.flatMap((f) => f.useAttention?.() ?? [])
}
