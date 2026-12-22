import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it } from 'vitest'
import { applyBrand, DEFAULT_BRAND } from '../lib/brand'
import { BrandLogo, SideBrand } from './BrandLogo'

afterEach(() => applyBrand(DEFAULT_BRAND))

describe('BrandLogo', () => {
  it("is the product's mark, in a drawing for each theme, when the install has no logo of its own", () => {
    const { container } = render(<BrandLogo />)
    const marks = [...container.querySelectorAll('img')]
    expect(marks.map((m) => m.className)).toEqual(['brand-mark brand-logo-light', 'brand-mark brand-logo-dark'])
    expect(new Set(marks.map((m) => m.getAttribute('src'))).size).toBe(2)
    expect(marks.every((m) => m.getAttribute('alt') === '')).toBe(true)
  })

  it("is the install's logo when it has one", () => {
    applyBrand({ name: 'Acme Lab', logoLight: '/branding/logo-light?v=1' })
    const { container } = render(<BrandLogo />)
    expect([...container.querySelectorAll('img')].map((m) => m.getAttribute('src'))).toEqual(['/branding/logo-light?v=1'])
  })
})

describe('SideBrand', () => {
  it('links home with the mark and the short name', () => {
    render(
      <MemoryRouter>
        <SideBrand />
      </MemoryRouter>,
    )
    const link = screen.getByRole('link')
    expect(link.getAttribute('href')).toBe('/')
    expect(link.querySelectorAll('img.side-brand-mark')).toHaveLength(2)
    expect(link.querySelector('.side-brand-name')?.textContent).toBeTruthy()
  })
})
