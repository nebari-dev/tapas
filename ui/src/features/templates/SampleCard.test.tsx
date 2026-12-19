import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Template } from '../../api'
import { location, mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

function tpl(kind: string, displayName: string, withSample = true): Template {
  const t: Template = { name: kind, displayName, description: `${displayName} app`, category: 'other', kind, fileExtensions: [], maxSharing: 'Private', apiAccessDefault: 'None', defaultIdleStopMinutes: 60, maxApiAccess: 'ReadWrite', basePath: 'Prefix', appLogin: 'Disabled', userCommand: 'None', userImage: false, fromRepo: 'None', port: 8080 }
  return withSample ? { ...t, sample: { title: `${displayName} tour`, file: `samples/${kind}`, command: '' } } : t
}

// Display names sort alphabetically after the popular kinds: alpha, bravo, ...
const twelve = [
  tpl('zeta', 'Zeta'),
  tpl('bokeh', 'Bokeh'),
  tpl('streamlit', 'Streamlit'),
  tpl('marimo', 'Marimo'),
  tpl('jupyterlab', 'JupyterLab'),
  tpl('voila', 'Voila'),
  tpl('dash', 'Dash'),
  tpl('panel', 'Panel'),
  tpl('gradio', 'Gradio'),
  tpl('alpha', 'Alpha'),
  tpl('fastapi', 'FastAPI'),
  tpl('rstudio', 'RStudio'),
]

function home(items: Template[], extra: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/workspaces': { body: { items: [] } },
    'GET /api/templates': { body: { items } },
    ...extra,
  })
}

async function gallery() {
  return within(await screen.findByRole('region', { name: 'Samples' }))
}

const shown = (g: Awaited<ReturnType<typeof gallery>>) =>
  g.getAllByRole('link', { name: / sample: / }).map((l) => (l.closest('[data-template]') as HTMLElement).getAttribute('data-template'))

describe('Samples on the Apps page', () => {
  it('shows every sample on Discover, the six popular kinds first and nothing folded away', async () => {
    home(twelve)
    renderApp('/apps?tab=discover')
    const g = await gallery()
    expect(shown(g)).toEqual(['jupyterlab', 'streamlit', 'panel', 'dash', 'gradio', 'voila', 'alpha', 'bokeh', 'fastapi', 'marimo', 'rstudio', 'zeta'])
    expect(g.queryByRole('button', { name: /more sample/ })).toBeNull()
  })

  it('has no card for a template without a sample', async () => {
    home([tpl('jupyterlab', 'JupyterLab'), tpl('streamlit', 'Streamlit', false)])
    renderApp('/apps?tab=discover')
    const g = await gallery()
    expect(shown(g)).toEqual(['jupyterlab'])
    expect(g.queryByText('Streamlit')).toBeNull()
  })

  it('says there is nothing to discover when no template has a sample, and Yours offers no way there', async () => {
    home([tpl('jupyterlab', 'JupyterLab', false)])
    const { unmount } = renderApp('/apps?tab=discover')
    expect(await screen.findByText('There is nothing to discover yet.')).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Samples' })).toBeNull()
    unmount()
    renderApp('/apps')
    await screen.findByRole('heading', { name: 'No apps yet' })
    expect(screen.queryByRole('button', { name: 'Browse Discover' })).toBeNull()
  })

  it('leads a person with no apps from Yours to the samples', async () => {
    home(twelve)
    renderApp('/apps')
    await screen.findByRole('heading', { name: 'No apps yet' })
    expect(screen.queryByRole('region', { name: 'Samples' })).toBeNull()
    await userEvent.click(await screen.findByRole('button', { name: 'Browse Discover' }))
    expect(location()).toBe('/apps?tab=discover')
    expect(shown(await gallery())).toHaveLength(12)
  })

  it('a search finds samples by template or sample title, whichever tab is open', async () => {
    home(twelve)
    renderApp('/apps')
    await screen.findByRole('heading', { name: 'No apps yet' })
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search apps' }), 'mari')
    const found = within(await screen.findByRole('region', { name: /^From Discover/ }))
    expect(shown(found)).toEqual(['marimo'])
    expect(screen.getByText('1 app matches “mari”')).toBeTruthy()
    expect(screen.queryByRole('tab')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(screen.getByRole('tab', { name: 'Yours' }).getAttribute('aria-selected')).toBe('true')
  })

  it('opens New app with an image sample filled in for a template that runs images', async () => {
    const container: Template = {
      ...tpl('container', 'Container image', false),
      userImage: true,
      sample: { title: 'Toolbox', file: '', command: '', image: 'example.com/toolbox:1', port: 9000 },
    }
    home([container])
    renderApp('/apps?tab=discover')
    const g = await gallery()
    await userEvent.click(g.getByRole('link', { name: /Container image sample: Toolbox/ }))
    await waitFor(() => expect(location()).toBe('/apps/new?template=container&sample=1'))
    expect(((await screen.findByLabelText('Image')) as HTMLInputElement).value).toBe('example.com/toolbox:1')
  })

  it('opens New app with the template and its sample already chosen, without creating anything', async () => {
    const api = home(twelve)
    renderApp('/apps?tab=discover')
    const g = await gallery()
    await userEvent.click(g.getByRole('link', { name: /Streamlit/ }))
    await waitFor(() => expect(location()).toBe('/apps/new?template=streamlit'))
    expect(await screen.findByRole('button', { name: 'Streamlit, change' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Code: Home folder · Sample: Streamlit tour, change' })).toBeTruthy()
    expect((screen.getByRole('textbox', { name: 'Name' }) as HTMLInputElement).value).toBe('Streamlit app')
    expect(api.count('POST', '/api/samples/streamlit')).toBe(0)
  })
})
