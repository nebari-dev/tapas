import { MessagesSquare } from 'lucide-react'
import type { FeatureModule } from '..'
import { TalkPage } from './TalkPage'
import { Talks } from './Talks'
import { useTalksOn } from './queries'

export const talksFeature: FeatureModule = {
  id: 'talks',
  routes: [
    { path: 'talks', element: <Talks /> },
    { path: 'talks/:id', element: <TalkPage /> },
  ],
  // Shown only where an admin turned talks on (talks.enabled).
  nav: { to: '/talks', label: 'Talks', icon: MessagesSquare, useShown: useTalksOn },
}
