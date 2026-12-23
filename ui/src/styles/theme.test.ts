import { describe, expect, it } from 'vitest'
import themeCss from './theme.css?raw'

// The custom properties of the first rule whose selector matches.
function tokens(selector: RegExp): Record<string, string> {
  const m = selector.exec(themeCss)
  if (!m) throw new Error(`no rule ${selector}`)
  const body = themeCss.slice(m.index + m[0].length, themeCss.indexOf('}', m.index + m[0].length))
  return Object.fromEntries([...body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)].map((d) => [d[1], d[2].trim()]))
}

// WCAG 2 relative luminance and contrast ratio of two #rrggbb colours.
function luminance(hex: string): number {
  const m = /^#([0-9a-f]{6})$/i.exec(hex)
  if (!m) throw new Error(`not a #rrggbb colour: ${hex}`)
  const [r, g, b] = [0, 2, 4].map((i) => {
    const c = parseInt(m[1].slice(i, i + 2), 16) / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

const themes = {
  light: tokens(/^:root\{/m),
  'dark (system)': tokens(/:root:not\(\[data-theme="light"\]\)\{/),
  'dark (chosen)': tokens(/:root\[data-theme="dark"\]\{/),
}

// The surfaces a log line sits on: the log itself and the tint behind error and warning rows.
const SURFACES = ['--log-bg', '--log-err-bg', '--log-warn-bg']

describe('log colours', () => {
  it('both dark rules set the same log colours', () => {
    const log = (t: Record<string, string>) => Object.entries(t).filter(([k]) => k.startsWith('--log-'))
    expect(log(themes['dark (system)'])).toEqual(log(themes['dark (chosen)']))
  })

  for (const [theme, t] of Object.entries(themes)) {
    const colours = ['--text', ...Object.keys(t).filter((k) => k.startsWith('--log-') && !SURFACES.includes(k) && k !== '--log-head')]
    it(`every log colour reads at WCAG AA (4.5:1) on each log surface in the ${theme} theme`, () => {
      expect(colours.length).toBeGreaterThan(10)
      const low: string[] = []
      for (const s of SURFACES) {
        for (const c of colours) {
          const r = contrast(t[c], t[s])
          if (r < 4.5) low.push(`${c} ${t[c]} on ${s} ${t[s]}: ${r.toFixed(2)}`)
        }
      }
      expect(low).toEqual([])
    })
  }
})

// The grounds ordinary text sits on: the page, the sidebar, cards, and the raised rows and panels inside them.
const GROUNDS = ['--bg', '--chrome', '--surface', '--surface-2']

describe('text colours', () => {
  for (const [theme, t] of Object.entries(themes)) {
    it(`every text colour reads at WCAG AA (4.5:1) on each ground in the ${theme} theme`, () => {
      const low: string[] = []
      for (const g of GROUNDS) {
        for (const c of ['--text', '--text-body', '--text-2', '--text-3', '--display-text', '--accent-text']) {
          const r = contrast(t[c], t[g])
          if (r < 4.5) low.push(`${c} ${t[c]} on ${g} ${t[g]}: ${r.toFixed(2)}`)
        }
      }
      expect(low).toEqual([])
    })
  }
})

describe('ink', () => {
  for (const [theme, t] of Object.entries(themes)) {
    it(`primary controls fill with the accent, and their text reads at WCAG AA on it, in the ${theme} theme`, () => {
      expect(t['--ink']).toBe('var(--accent)')
      expect(contrast(t['--on-ink'], t['--accent'])).toBeGreaterThanOrEqual(4.5)
    })
  }
})

describe('dark theme', () => {
  it('the system and the chosen dark rules set the same tokens', () => {
    expect(themes['dark (system)']).toEqual(themes['dark (chosen)'])
  })
})

describe('focus ring', () => {
  for (const [theme, t] of Object.entries(themes)) {
    it(`reads at WCAG 1.4.11 (3:1) on each ground in the ${theme} theme`, () => {
      const low = GROUNDS.filter((g) => contrast(t['--border-focus'], t[g]) < 3).map((g) => `${g} ${t[g]}`)
      expect(low).toEqual([])
    })
  }
})

describe('fonts', () => {
  const sheets = import.meta.glob('./*.css', { query: '?raw', import: 'default', eager: true }) as Record<string, string>
  const FACES = ['Fira Code', 'Inter', 'Inter Tight']

  it('loads only the design system faces: Inter, Inter Tight, and Fira Code for code', () => {
    const faces = [...sheets['./fonts.css'].matchAll(/@font-face\{font-family:'([^']+)'/g)].map((m) => m[1])
    expect([...new Set(faces)].sort()).toEqual(FACES)
  })

  it('no stylesheet or font token names a face that is not loaded', () => {
    const named = Object.values(sheets).flatMap((css) => [...css.matchAll(/font-family:\s*'([^']+)'/g)].map((m) => m[1]))
    const tokens = Object.values(themes.light).flatMap((v) => [...v.matchAll(/'([^']+)'/g)].map((m) => m[1]))
    expect([...named, ...tokens].filter((f) => !FACES.includes(f))).toEqual([])
  })
})
