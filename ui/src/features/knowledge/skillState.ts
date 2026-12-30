import type { SkillView } from '../../api'

/** What a skill's state says beside its name; a confirmed skill says nothing. */
export const STATE_LABEL: Record<SkillView['state'], string | undefined> = {
  confirmed: undefined,
  new: 'Not confirmed',
  changed: 'Changed, not confirmed',
  unchecked: 'Not checked',
  removed: 'Removed',
  missing: 'Deleted without your approval',
}

/** A skill's folder as the person finds it in their home. */
export const where = (s: SkillView) => `~/${s.path}`
