import type { Place } from '../settings/sections'
import { Memories } from './Memories'

/**
 * Knowledge: what the chat and a person's agents know, one tab each. Memories
 * is what they remember about the person.
 */
export const KNOWLEDGE: Place[] = [{ slug: 'memories', label: 'Memories', icon: 'memories', element: <Memories />, keywords: ['remember', 'memory', 'agent'] }]
