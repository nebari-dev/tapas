import type { FeatureModule } from '..'
import { TalkPage } from './TalkPage'
import { Talks } from './Talks'

// Talks has no sidebar entry: the new-chat screen links to it (TalksEntry)
// where an admin turned talks on (talks.enabled).
export const talksFeature: FeatureModule = {
  id: 'talks',
  routes: [
    { path: 'talks', element: <Talks /> },
    { path: 'talks/:id', element: <TalkPage /> },
  ],
}
