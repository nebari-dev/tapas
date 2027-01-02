import { act, render } from '@testing-library/react'
import { StrictMode } from 'react'
import { MemoryRouter, Navigate, Route, Routes, useNavigate, type NavigateFunction } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { pageOf } from './App'
import { usePageViews } from './pageViews'

const sent = vi.hoisted(() => [] as string[])
vi.mock('../lib/analytics', () => ({ sendPageView: (page: string) => void sent.push(page) }))

describe('pageOf', () => {
  it.each([
    ['/', '/'],
    ['/login', '/login'],
    ['/apps', '/apps'],
    ['/apps/new', '/apps/new'],
    ['/apps/payroll-forecast', '/apps/:name'],
    ['/editing/alice/payroll-forecast', '/editing/:owner/:name'],
    ['/chat/3f2c', '/chat/:id'],
    ['/admin/models', '/admin/models'],
    ['/settings', '/settings'],
    ['/settings/tokens', '/settings/tokens'],
    ['/settings/feedback/42/chats/7', '/settings/feedback/:id/chats/:chat'],
    ['/settings/connections/callback/acme-crm', '/settings/connections/callback/:slug'],
    ['/no/such/payroll-page', '/*'],
  ])('%s is the page %s', (address, page) => {
    expect(pageOf(address)).toBe(page)
  })
})

describe('usePageViews', () => {
  let go: NavigateFunction
  const same = (pathname: string) => pathname
  function Views() {
    go = useNavigate()
    usePageViews(same)
    return (
      <Routes>
        <Route path="/old" element={<Navigate to="/new" replace />} />
        <Route path="*" element={null} />
      </Routes>
    )
  }
  const settle = () => act(() => vi.advanceTimersByTimeAsync(1000))

  beforeEach(() => {
    vi.useFakeTimers()
    sent.length = 0
  })
  afterEach(() => vi.useRealTimers())

  it('counts each page once, not its query and not a page that only leads on', async () => {
    render(
      <StrictMode>
        <MemoryRouter initialEntries={['/a']}>
          <Views />
        </MemoryRouter>
      </StrictMode>,
    )
    await settle()
    expect(sent).toEqual(['/a'])
    await act(async () => void go('/a?show=shared'))
    await settle()
    expect(sent).toEqual(['/a'])
    await act(async () => void go('/old'))
    await settle()
    expect(sent).toEqual(['/a', '/new'])
  })
})
