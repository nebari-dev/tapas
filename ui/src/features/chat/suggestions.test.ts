import { describe, expect, it } from 'vitest'
import type { MyConnector } from '../../api'
import { DEFAULTS, pickSuggestions, usableConnectors, type SuggestionContext } from './suggestions'

const none: SuggestionContext = { connectors: [], apps: false, workflows: false, files: false }
const labels = (c: Partial<SuggestionContext>) => pickSuggestions({ ...none, ...c }).map((s) => s.label)

const connector = (over: Partial<MyConnector>): MyConnector => ({
  id: 'c1',
  slug: 'github',
  catalogId: 'github',
  name: 'GitHub',
  connected: true,
  status: 'active',
  state: 'connected',
  connectUrl: '/settings/connections',
  shared: [],
  using: '',
  tools: [{ name: 'github__list_issues', mode: 'read' }],
  ...over,
})

describe('pickSuggestions', () => {
  it('shows the four defaults when there is nothing to draw on', () => {
    expect(labels({})).toEqual(DEFAULTS.map((s) => s.label))
    expect(DEFAULTS).toHaveLength(4)
  })

  it('always picks four, each with its own label and color', () => {
    const picked = pickSuggestions({
      connectors: [
        { catalogId: 'github', name: 'GitHub' },
        { catalogId: 'google-gmail', name: 'Gmail' },
        { catalogId: 'slack', name: 'Slack' },
      ],
      apps: true,
      workflows: true,
      files: true,
    })
    expect(picked).toHaveLength(4)
    expect(new Set(picked.map((s) => s.label)).size).toBe(4)
    expect(new Set(picked.map((s) => s.tone)).size).toBe(4)
  })

  it('leads with the connected accounts, two at most and one for each', () => {
    const got = labels({
      connectors: [
        { catalogId: 'google-gmail', name: 'Gmail' },
        { catalogId: 'github', name: 'GitHub' },
        { catalogId: 'slack', name: 'Slack' },
      ],
    })
    expect(got.slice(0, 2)).toEqual(['Review my open pull requests', 'Catch me up on email'])
    expect(got.slice(2)).toEqual(DEFAULTS.slice(0, 2).map((s) => s.label))
  })

  it('gives a lone connector its second suggestion', () => {
    expect(labels({ connectors: [{ catalogId: 'github', name: 'GitHub' }] }).slice(0, 2)).toEqual(['Review my open pull requests', "Summarize a repo's week"])
  })

  it('suggests nothing about a connector the person has not connected', () => {
    const all = pickSuggestions(none).concat(pickSuggestions({ ...none, apps: true, workflows: true, files: true }))
    expect(all.some((s) => /GitHub|Gmail|Slack|Notion|Drive|Calendar|HubSpot|Greenhouse/.test(s.label + s.prompt))).toBe(false)
  })

  it('names a connector it has no prompt for, such as one an admin added', () => {
    const [first] = pickSuggestions({ ...none, connectors: [{ catalogId: '', name: 'Acme CRM' }] })
    expect(first.label).toBe('See what Acme CRM can do')
    expect(first.prompt).toContain('Acme CRM')
  })

  it('adds one suggestion about what the person already has: apps before workflows before files', () => {
    expect(labels({ apps: true, workflows: true, files: true })[0]).toBe('Improve one of my apps')
    expect(labels({ workflows: true, files: true })[0]).toBe('Check on my workflows')
    expect(labels({ files: true })[0]).toBe('Explore my files')
    expect(labels({ apps: true, workflows: true, files: true }).slice(1)).toEqual(DEFAULTS.slice(0, 3).map((s) => s.label))
  })
})

describe('usableConnectors', () => {
  it('keeps a connected, working connector that is on and has a tool to read with', () => {
    expect(usableConnectors([connector({})], [])).toEqual([{ catalogId: 'github', name: 'GitHub' }])
  })

  it('drops one used with a shared account, which is not their own mail or calendar', () => {
    expect(usableConnectors([connector({ shared: [{ id: 's-1', name: 'Sales', account: '', state: 'connected' }], using: 's-1' })], [])).toEqual([])
  })

  it('drops one that is not connected, needs connecting again, is turned off, or has no tool to read with', () => {
    expect(usableConnectors([connector({ connected: false, status: undefined })], [])).toEqual([])
    expect(usableConnectors([connector({ status: 'needs_reauth' })], [])).toEqual([])
    expect(usableConnectors([connector({})], ['github'])).toEqual([])
    expect(usableConnectors([connector({ tools: [] })], [])).toEqual([])
    expect(usableConnectors([connector({ tools: null })], [])).toEqual([])
    expect(usableConnectors([connector({ tools: [{ name: 'github__create_issue', mode: 'write' }] })], [])).toEqual([])
  })
})
