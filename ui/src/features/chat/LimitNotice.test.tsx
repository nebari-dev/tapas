import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { when } from '../settings/admin/format'
import { LimitNotice } from './LimitNotice'

const RESETS = '2027-01-01T00:00:00Z'
const over = { enabled: true, over: true, spent: '12.3456', limit: '10', source: 'group' as const, resetsAt: RESETS }

describe('LimitNotice', () => {
  it('shows what was spent, the limit and when it resets to a person over their limit', () => {
    render(<LimitNotice limit={over} />)
    const notice = screen.getByRole('status')
    expect(notice.textContent).toContain('You have reached your AI spending limit')
    expect(notice.textContent).toContain('Spent: $12.35.')
    expect(notice.textContent).toContain('Limit: $10.00.')
    expect(notice.textContent).toContain(`Resets: ${when(RESETS)}.`)
    expect(notice.querySelector('time')?.getAttribute('datetime')).toBe(RESETS)
  })

  it.each([
    ['limits are off', { enabled: false }],
    ['the person is under their limit', { ...over, over: false }],
    ['the limit is not known yet', undefined],
  ])('shows nothing when %s', (_, limit) => {
    const { container } = render(<LimitNotice limit={limit} />)
    expect(container.textContent).toBe('')
  })

  it.each([
    ['empty', ''],
    ['null', null],
    ['absent', undefined],
  ])('says "No limit" when the limit is %s', (_, limit) => {
    render(<LimitNotice limit={{ ...over, limit }} />)
    expect(screen.getByRole('status').textContent).toContain('Limit: No limit.')
  })

  it('refuses at a limit of 0', () => {
    render(<LimitNotice limit={{ ...over, spent: '0', limit: '0' }} />)
    expect(screen.getByRole('status').textContent).toContain('Spent: $0.00. Limit: $0.00.')
  })
})
