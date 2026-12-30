import { Brain } from 'lucide-react'
import { Navigate } from 'react-router'
import type { FeatureModule } from '..'
import { FramePage } from './FramePage'
import { Knowledge } from './Knowledge'
import { KNOWLEDGE } from './sections'
import { SkillPage } from './SkillPage'

export const knowledgeFeature: FeatureModule = {
  id: 'knowledge',
  routes: [
    {
      path: 'knowledge',
      element: <Knowledge />,
      children: [
        // Knowledge opens on its first tab.
        { index: true, element: <Navigate to={KNOWLEDGE[0].slug} replace /> },
        ...KNOWLEDGE.map((t) => ({ path: t.slug, element: t.element })),
        { path: 'frames/:name', element: <FramePage /> },
        { path: 'skills/*', element: <SkillPage /> },
      ],
    },
  ],
  nav: { to: '/knowledge', label: 'Knowledge', icon: Brain },
}
