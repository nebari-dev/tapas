import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import type { FrameSummary } from '../../api'
import { location, mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

const voice: FrameSummary = { name: 'brand-voice', version: '1.2.0', description: 'How we write: tone, words to use and avoid' }
const platform: FrameSummary = { name: 'nebari-platform', version: '0.3.1', description: 'Terms: app, job, template' }
const ok = (frames: FrameSummary[]) => ({ body: { state: 'ok', frames } })

function setup(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/memories': { body: [] },
    'GET /api/frames': ok([voice, platform]),
    'GET /api/frames/brand-voice': { body: { state: 'ok', name: 'brand-voice', markdown: '# Brand voice\n\nWrite **plainly**.\n\n![logo](https://cdn.example.com/logo.png)' } },
    ...routes,
  })
}

const tabs = async () => screen.findByRole('navigation', { name: 'Knowledge sections' })

describe('Knowledge, Frames', () => {
  it('has a Frames tab when Frames is on', async () => {
    setup()
    renderApp('/knowledge/memories')
    await userEvent.click(await within(await tabs()).findByRole('link', { name: 'Frames' }))
    await waitFor(() => expect(location()).toBe('/knowledge/frames'))
  })

  it('has no Frames tab when Frames is off', async () => {
    setup({ 'GET /api/frames': { body: { state: 'off', message: 'Frames is not set up on this platform.', frames: [] } } })
    renderApp('/knowledge/memories')
    const nav = await tabs()
    expect(within(nav).getByRole('link', { name: 'Memories' })).toBeTruthy()
    await waitFor(() => expect(within(nav).queryByRole('link', { name: 'Frames' })).toBeNull())
  })

  it('lists each Frame with its version and summary', async () => {
    setup()
    renderApp('/knowledge/frames')
    const list = await screen.findByRole('list', { name: 'Frames' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByRole('link', { name: 'brand-voice' }).getAttribute('href')).toBe('/knowledge/frames/brand-voice')
    expect(within(rows[0]).getByText('1.2.0')).toBeTruthy()
    expect(within(rows[0]).getByText('How we write: tone, words to use and avoid')).toBeTruthy()
    expect(screen.getByText('2 Frames')).toBeTruthy()
  })

  it('says there are no Frames yet', async () => {
    setup({ 'GET /api/frames': ok([]) })
    renderApp('/knowledge/frames')
    expect(await screen.findByText('No Frames you can read yet.')).toBeTruthy()
    expect(screen.queryByRole('list', { name: 'Frames' })).toBeNull()
  })

  it('tells a person to sign in again when Tapas holds no token for them', async () => {
    setup({ 'GET /api/frames': { body: { state: 'not_connected', message: "Sign out of Tapas and sign in again to read your organization's Frames.", frames: [] } } })
    renderApp('/knowledge/frames')
    expect(await screen.findByText("Sign out of Tapas and sign in again to read your organization's Frames.")).toBeTruthy()
    expect(screen.queryByRole('list', { name: 'Frames' })).toBeNull()
  })

  it('shows Frames failing as an error', async () => {
    setup({ 'GET /api/frames': { status: 502, body: { title: 'Frames could not be read just now. Try again in a few minutes.', status: 502 } } })
    renderApp('/knowledge/frames')
    const banner = (await screen.findByText('Frames could not be read just now. Try again in a few minutes.')).closest('.banner')
    expect(banner?.classList.contains('err')).toBe(true)
  })

  it('searches the list by name and summary, from the first Frame', async () => {
    setup()
    renderApp('/knowledge/frames')
    const search = await screen.findByRole('searchbox', { name: 'Search Frames' })
    await userEvent.type(search, 'terms')
    expect(within(screen.getByRole('list', { name: 'Frames' })).getAllByRole('listitem')).toHaveLength(1)
    expect(screen.getByRole('link', { name: 'nebari-platform' })).toBeTruthy()
    expect(screen.getByText('1 of 2 Frames')).toBeTruthy()
    await userEvent.clear(search)
    await userEvent.type(search, 'nothing')
    expect(screen.getByText('No Frame matches "nothing".')).toBeTruthy()
  })

  it('pages a long list', async () => {
    const many = Array.from({ length: 12 }, (_, i) => ({ name: `team-${String(i).padStart(2, '0')}`, version: '1.0.0', description: 'Team norms' }))
    setup({ 'GET /api/frames': ok(many) })
    renderApp('/knowledge/frames')
    expect(within(await screen.findByRole('list', { name: 'Frames' })).getAllByRole('listitem')).toHaveLength(10)
    await userEvent.click(screen.getByRole('button', { name: 'Next page' }))
    expect(within(screen.getByRole('list', { name: 'Frames' })).getAllByRole('listitem')).toHaveLength(2)
  })

  it('switches to the hierarchy, kept in the address, and back to the list', async () => {
    const api = setup()
    renderApp('/knowledge/frames')
    const view = await screen.findByRole('radiogroup', { name: 'View' })
    expect(within(view).getByRole('radio', { name: 'List' }).getAttribute('aria-checked')).toBe('true')
    await userEvent.click(within(view).getByRole('radio', { name: 'Hierarchy' }))
    await waitFor(() => expect(location()).toBe('/knowledge/frames?view=hierarchy'))
    expect(await screen.findByRole('group', { name: 'Frame hierarchy' })).toBeTruthy()
    expect(api.calls.some((c) => c.path === '/api/frames?parents=true')).toBe(true)
    expect((screen.getByRole('searchbox', { name: 'Search Frames' }) as HTMLInputElement).disabled).toBe(true)
    await userEvent.click(within(screen.getByRole('radiogroup', { name: 'View' })).getByRole('radio', { name: 'List' }))
    await waitFor(() => expect(location()).toBe('/knowledge/frames'))
    expect(await screen.findByRole('list', { name: 'Frames' })).toBeTruthy()
  })

  it('draws each Frame under the Frames it inherits from, and names a parent it cannot open', async () => {
    setup({
      'GET /api/frames': ok([
        voice,
        { ...platform, parents: [{ ref: 'openteams/brand-voice', name: 'brand-voice', version: '1.2.0' }, { ref: 'acme/legal', name: 'legal', version: '2.0.0' }] },
      ]),
    })
    renderApp('/knowledge/frames?view=hierarchy')
    const graph = await screen.findByRole('group', { name: 'Frame hierarchy' })
    const child = within(graph).getByRole('link', { name: /^nebari-platform/ })
    expect(child.getAttribute('href')).toBe('/knowledge/frames/nebari-platform')
    expect(child.getAttribute('aria-label')).toBe('nebari-platform, version 0.3.1, inherits from brand-voice and legal')
    const parent = within(graph).getByRole('link', { name: /^brand-voice/ })
    // A parent sits in a row above its child.
    expect(Number(parent.closest('[data-level]')?.getAttribute('data-level'))).toBeLessThan(Number(child.closest('[data-level]')?.getAttribute('data-level')))
    expect(within(graph).queryByRole('link', { name: /^legal/ })).toBeNull()
    expect(within(graph).getByText('legal')).toBeTruthy()
    expect(within(graph).getByText('Not one you can read')).toBeTruthy()
  })

  it('says when the hierarchy may miss links', async () => {
    setup({ 'GET /api/frames': { body: { state: 'ok', frames: [voice, platform], incomplete: true } } })
    renderApp('/knowledge/frames?view=hierarchy')
    expect(await screen.findByText('Some Frames could not be read, so links between them may be missing.')).toBeTruthy()
  })

  it('opens a Frame as rendered Markdown, with the way back to the list', async () => {
    setup()
    renderApp('/knowledge/frames')
    await userEvent.click(await screen.findByRole('link', { name: 'brand-voice' }))
    await waitFor(() => expect(location()).toBe('/knowledge/frames/brand-voice'))
    const article = await screen.findByRole('article', { name: 'brand-voice' })
    expect(within(article).getByRole('heading', { name: 'Brand voice' })).toBeTruthy()
    expect(within(article).getByText('plainly').getAttribute('data-streamdown')).toBe('strong')
    expect(within(await tabs()).getByRole('link', { name: 'Frames' }).getAttribute('aria-current')).toBe('page')
    await userEvent.click(screen.getByRole('link', { name: 'All Frames' }))
    await waitFor(() => expect(location()).toBe('/knowledge/frames'))
  })

  it('does not load a picture in a Frame', async () => {
    setup()
    renderApp('/knowledge/frames/brand-voice')
    const article = await screen.findByRole('article', { name: 'brand-voice' })
    await within(article).findByRole('heading', { name: 'Brand voice' })
    expect(article.querySelector('img')).toBeNull()
    expect(within(article).getByText(/Picture: logo/)).toBeTruthy()
  })

  it('says a Frame is not there, or not one the person may read', async () => {
    setup({ 'GET /api/frames/secret-plans': { status: 404, body: { title: 'There is no Frame named secret-plans that you can read.', status: 404 } } })
    renderApp('/knowledge/frames/secret-plans')
    expect(await screen.findByText('There is no Frame named secret-plans that you can read.')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'All Frames' })).toBeTruthy()
  })

  it('finds Frames in the command palette under Knowledge', async () => {
    setup()
    renderApp('/knowledge/memories')
    await tabs()
    await userEvent.keyboard('{Meta>}k{/Meta}')
    const dialog = await screen.findByRole('dialog', { name: 'Search and commands' })
    await userEvent.type(within(dialog).getByRole('combobox'), 'frames')
    const option = await within(within(dialog).getByRole('group', { name: 'Go to' })).findByRole('option', { name: /^Frames/ })
    expect(option.textContent).toContain('Knowledge')
  })
})
