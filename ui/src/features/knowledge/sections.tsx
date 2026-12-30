import type { Place } from '../settings/sections'
import { useFrames } from '../../lib/queries'
import { Frames } from './Frames'
import { Memories } from './Memories'
import { Skills } from './Skills'

/**
 * Knowledge: what the chat and a person's agents know, one tab each. Memories
 * is what they remember about the person; Frames is the organization's
 * context, from Frames.
 */
export const KNOWLEDGE: Place[] = [
  { slug: 'memories', label: 'Memories', icon: 'memories', element: <Memories />, keywords: ['remember', 'memory', 'agent'] },
  { slug: 'frames', label: 'Frames', icon: 'frames', element: <Frames />, keywords: ['context', 'organization', 'terminology', 'style'] },
  { slug: 'skills', label: 'Skills', icon: 'skills', element: <Skills />, keywords: ['skill', 'SKILL.md', 'instructions', 'agent'] },
]

/**
 * The Knowledge tabs this platform has. Frames is listed once Frames
 * answers that it is set up here; until then, and where it is not, it is
 * left out.
 */
export function useKnowledgePlaces(): Place[] {
  const frames = useFrames()
  const on = frames.isError || (frames.data !== undefined && frames.data.state !== 'off')
  return KNOWLEDGE.filter((p) => p.slug !== 'frames' || on)
}
