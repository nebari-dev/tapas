import { lazy, Suspense } from 'react'
import type { FeatureModule } from '..'

const TerminalPage = lazy(() => import('./TerminalPage').then((m) => ({ default: m.TerminalPage })))

/** The page that opens the person's own terminal app (the Terminal template). It has no sidebar item: Search lists it under Go to. */
export const terminalFeature: FeatureModule = {
  id: 'terminal',
  routes: [
    {
      path: 'terminal',
      element: (
        <Suspense>
          <TerminalPage />
        </Suspense>
      ),
    },
  ],
}
