import { afterEach, describe, expect, it } from 'vitest'
import { mockApi } from '../test/api'
import { loadAnalytics, sendPageView } from './analytics'

const ON = { url: 'https://analytics.example.com', websiteId: 'e818221e-c910-52c4-8164-7aa8e911e55d' }

describe('analytics', () => {
  afterEach(async () => {
    mockApi({ 'GET /api/analytics': { body: {} } })
    await loadAnalytics()
  })

  it('sends the page and nothing that names a person or what they work on', async () => {
    window.history.replaceState(null, '', '/apps/payroll-forecast?token=s3cret')
    document.title = 'Layoff plan · PowerShift'
    const { calls } = mockApi({ 'GET /api/analytics': { body: ON }, 'POST /api/send': { body: {} } })
    await loadAnalytics()
    await sendPageView('/apps/:name')
    const sent = calls.filter((c) => c.path === '/api/send')
    expect(sent).toHaveLength(1)
    expect(sent[0].body).toEqual({
      type: 'event',
      payload: {
        website: ON.websiteId,
        hostname: window.location.hostname,
        url: '/apps/:name',
        language: navigator.language,
        screen: `${window.screen.width}x${window.screen.height}`,
      },
    })
    window.history.replaceState(null, '', '/')
  })

  it('sends nothing when the install has no analytics', async () => {
    const { calls } = mockApi({ 'GET /api/analytics': { body: {} } })
    await loadAnalytics()
    await sendPageView('/')
    expect(calls.map((c) => c.path)).toEqual(['/api/analytics'])
  })

  it('stays quiet when the settings or the analytics server cannot be reached', async () => {
    mockApi({ 'GET /api/analytics': { status: 503 } })
    await loadAnalytics()
    await expect(sendPageView('/')).resolves.toBeUndefined()

    mockApi({ 'GET /api/analytics': { body: ON } })
    await loadAnalytics()
    globalThis.fetch = () => Promise.reject(new TypeError('Failed to fetch'))
    await expect(sendPageView('/')).resolves.toBeUndefined()
  })
})
