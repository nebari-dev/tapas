import { afterEach, describe, expect, it } from 'vitest'
import { mockApi } from '../test/api'
import { applyBrand, DEFAULT_BRAND, loadBrand, shortName } from './brand'

const icons = () => [...document.head.querySelectorAll('link[rel~="icon"],link[rel="apple-touch-icon"]')].map((l) => l.getAttribute('href'))

describe('brand', () => {
  afterEach(() => {
    document.head.innerHTML = ''
  })

  it('loads the branding the server answers', async () => {
    mockApi({ 'GET /api/branding': { body: { name: 'Acme Lab', accent: '#0a7d55' } } })
    expect(await loadBrand()).toEqual({ name: 'Acme Lab', accent: '#0a7d55' })
  })

  it('falls back to the default brand when the server cannot answer', async () => {
    mockApi({ 'GET /api/branding': { status: 503 } })
    expect(await loadBrand()).toEqual(DEFAULT_BRAND)
  })

  it('sets the title, the favicon and the accent tokens', () => {
    document.head.innerHTML = '<link rel="icon" type="image/svg+xml" href="/favicon.svg"><link rel="apple-touch-icon" href="/favicon.png">'
    applyBrand({ name: 'Acme Lab', favicon: '/branding/favicon?v=1', accent: '#0a7d55' })
    expect(document.title).toBe('Acme Lab')
    expect(icons()).toEqual(['/branding/favicon?v=1'])
    const style = document.documentElement.style
    expect(style.getPropertyValue('--accent')).toBe('#0a7d55')
    expect(style.getPropertyValue('--accent-soft')).toContain('#0a7d55')
    expect(style.getPropertyValue('--accent-text')).toContain('#0a7d55')
  })

  it('writes white on a branded accent, whatever the theme', () => {
    // The dark theme's own accent is a light blue that takes dark text; an install's accent is a brand colour that takes white.
    applyBrand({ name: 'Acme Lab', accent: '#0a7d55' })
    expect(document.documentElement.style.getPropertyValue('--on-ink')).toBe('#ffffff')
    applyBrand(DEFAULT_BRAND)
    expect(document.documentElement.style.getPropertyValue('--on-ink')).toBe('')
  })

  it('marks the page with the install\'s theme, for the rules of the themes other than the built-in one', () => {
    applyBrand({ name: 'Acme Lab', theme: 'openteams' })
    expect(document.documentElement.dataset.brand).toBe('openteams')
    // The built-in look needs no mark: theme.css is it.
    applyBrand(DEFAULT_BRAND)
    expect(document.documentElement.dataset.brand).toBeUndefined()
    applyBrand({ name: 'Acme Lab', theme: 'powershift' })
    expect(document.documentElement.dataset.brand).toBeUndefined()
  })

  it('keeps the built-in favicon and accent without branding', () => {
    document.head.innerHTML = '<link rel="icon" href="/favicon.svg">'
    applyBrand({ name: 'Acme Lab', accent: '#0a7d55' })
    applyBrand(DEFAULT_BRAND)
    expect(document.title).toBe('PowerShift')
    expect(icons()).toEqual(['/favicon.svg'])
    expect(document.documentElement.style.getPropertyValue('--accent')).toBe('')
  })
})

describe('shortName', () => {
  it('keeps the part before " | ", or the whole name', () => {
    expect(shortName('PowerShift | Intelligence Hub')).toBe('PowerShift')
    expect(shortName('Acme Data')).toBe('Acme Data')
  })
})
