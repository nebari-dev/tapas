import './lib/zod'
import { CSPProvider } from '@base-ui/react/csp-provider'
import { QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'
import { AppRoutes } from './app/App'
import { makeQueryClient } from './lib/queries'
import { loadAnalytics } from './lib/analytics'
import { applyBrand, loadBrand } from './lib/brand'
import { applyTheme, loadTheme } from './lib/theme'
import './styles/tailwind.css'
import './styles/fonts.css'
import './styles/theme.css'
import './styles/components.css'
import './styles/pages.css'
import './styles/motion.css'

applyTheme(loadTheme())
void loadAnalytics()

// The branding comes before the first render, so the default logo never flashes.
void loadBrand().then((b) => {
  applyBrand(b)
  createRoot(document.getElementById('root') as HTMLElement).render(
    <StrictMode>
      {/* The page policy (style-src 'self') refuses inline <style>: Base UI's own rules are in pages.css instead. */}
      <CSPProvider disableStyleElements>
        <QueryClientProvider client={makeQueryClient()}>
          <BrowserRouter>
            <AppRoutes />
          </BrowserRouter>
        </QueryClientProvider>
      </CSPProvider>
    </StrictMode>,
  )
})
