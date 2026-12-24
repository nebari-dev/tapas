import { getBranding, type BrandingView } from '../api'
// Configures the API client (base URL, errors) before the first request.
import './http'

/** The install's white-label look, from GET /api/branding. */
export type Brand = BrandingView

/** The built-in look: the PowerShift | Intelligence Hub name, the Tapas ring mark, the favicon and the navy accent. */
export const DEFAULT_BRAND: Brand = { name: 'PowerShift | Intelligence Hub' }

/** The theme theme.css is: an install on it, or on none, needs no mark on the page. */
export const DEFAULT_THEME = 'powershift'

/**
 * The name where there is room for one word, such as the sidebar's header and the tab title:
 * the part before " | ", so "PowerShift | Intelligence Hub" shows as "PowerShift".
 */
export function shortName(name: string): string {
  return name.split(' | ')[0].trim() || name
}

let current: Brand = DEFAULT_BRAND

/** The look in use; set once at start, before the first render. */
export function brand(): Brand {
  return current
}

/** Asks the server for the branding; anything but an answer keeps the built-in look. */
export async function loadBrand(): Promise<Brand> {
  try {
    const { data } = await getBranding()
    return data?.name ? data : DEFAULT_BRAND
  } catch {
    return DEFAULT_BRAND
  }
}

const ACCENT_TOKENS = ['--accent', '--accent-soft', '--accent-text', '--on-ink']

/** Uses b for the title, favicon and accent tokens, and for every later brand() call. */
export function applyBrand(b: Brand): void {
  current = b
  // The tab has room for one word, as the sidebar's header does.
  document.title = shortName(b.name)
  // The install's theme (branding.theme): brand-themes.css has the tokens of each theme other than the built-in one, under this mark.
  if (b.theme && b.theme !== DEFAULT_THEME) document.documentElement.dataset.brand = b.theme
  else delete document.documentElement.dataset.brand
  const root = document.documentElement.style
  if (b.accent) {
    // One colour for both themes; the soft and text shades mix it with the theme's own surface and text.
    root.setProperty('--accent', b.accent)
    root.setProperty('--accent-soft', `color-mix(in srgb, ${b.accent} 14%, var(--surface))`)
    root.setProperty('--accent-text', `color-mix(in srgb, ${b.accent} 80%, var(--text))`)
    // The dark theme's own accent is a light blue under dark text; a brand colour takes white in both themes.
    root.setProperty('--on-ink', '#ffffff')
  } else {
    for (const t of ACCENT_TOKENS) root.removeProperty(t)
  }
  if (b.favicon) {
    document.head.querySelectorAll('link[rel~="icon"],link[rel="apple-touch-icon"]').forEach((l) => l.remove())
    const link = document.createElement('link')
    link.rel = 'icon'
    link.href = b.favicon
    document.head.append(link)
  }
}
