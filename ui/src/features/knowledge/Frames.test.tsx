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

  it('filters a long list by name and summary', async () => {
    const many = Array.from({ length: 9 }, (_, i) => ({ name: `team-${i}`, version: '1.0.0', description: i === 4 ? 'On-call rota' : 'Team norms' }))
    setup({ 'GET /api/frames': ok(many) })
    renderApp('/knowledge/frames')
    await userEvent.type(await screen.findByRole('searchbox', { name: 'Filter Frames' }), 'rota')
    expect(within(screen.getByRole('list', { name: 'Frames' })).getAllByRole('listitem')).toHaveLength(1)
    await userEvent.clear(screen.getByRole('searchbox', { name: 'Filter Frames' }))
    await userEvent.type(screen.getByRole('searchbox', { name: 'Filter Frames' }), 'nothing')
    expect(screen.getByText('No Frame matches "nothing".')).toBeTruthy()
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
