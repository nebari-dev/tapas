import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

const sha = '0123456789abcdef0123456789abcdef01234567'

function api(info: object) {
  mockApi({ 'GET /api/me': { body: me }, 'GET /api/info': { body: info } })
}

describe('Settings, About', () => {
  it('leaves Settings opening on its first section, Your agent', async () => {
    api({ apiDocs: false, version: 'v0.2.22', commit: sha })
    renderApp('/settings')
    const sections = await screen.findByRole('navigation', { name: 'Settings sections' })
    expect(sections.querySelector('a')?.textContent).toBe('Your agent')
    await screen.findByRole('link', { name: 'Your agent', current: 'page' })
  })

  it('is the last section of Settings', async () => {
    api({ apiDocs: false, version: 'v0.2.22', commit: sha })
    renderApp('/settings/about')
    const sections = await screen.findByRole('navigation', { name: 'Settings sections' })
    const links = sections.querySelectorAll('a')
    const last = links[links.length - 1]
    expect(last?.textContent).toBe('About')
    expect(last?.getAttribute('href')).toBe('/settings/about')
    expect(last?.classList.contains('active')).toBe(true)
  })

  it('has no appearance setting: that is in the account menu', async () => {
    api({ apiDocs: false, version: 'v0.2.22', commit: sha })
    renderApp('/settings/about')
    await screen.findByRole('link', { name: 'v0.2.22' })
    expect(screen.queryByRole('radiogroup', { name: 'Appearance' })).toBeNull()
  })

  it('links the running release to its release page, and shows the full commit', async () => {
    api({ apiDocs: false, version: 'v0.2.22', commit: sha })
    renderApp('/settings/about')
    const version = await screen.findByRole('link', { name: 'v0.2.22' })
    expect(version.getAttribute('href')).toBe('https://github.com/nebari-dev/tapas/releases/tag/v0.2.22')
    expect(screen.getByText(sha)).toBeTruthy()
  })

  it('shows a dev build by its short commit, linking to the commit', async () => {
    api({ apiDocs: false, version: 'dev', commit: sha })
    renderApp('/settings/about')
    const version = await screen.findByRole('link', { name: 'dev+0123456' })
    expect(version.getAttribute('href')).toBe(`https://github.com/nebari-dev/tapas/commit/${sha}`)
  })

  it('links the API docs only when the server serves them', async () => {
    api({ apiDocs: true, version: 'v0.2.22', commit: sha })
    renderApp('/settings/about')
    expect((await screen.findByRole('link', { name: /API docs/ })).getAttribute('href')).toBe('/api/docs/')
  })
})
