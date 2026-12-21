import { describe, expect, it } from 'vitest'
import { homeTarget, markdownUrl } from './markdownLinks'

describe('homeTarget', () => {
  it('resolves a relative address against the folder of the file', () => {
    expect(homeTarget('other.md', 'docs/guide')).toBe('docs/guide/other.md')
    expect(homeTarget('./images/plot.png', 'docs/guide')).toBe('docs/guide/images/plot.png')
    expect(homeTarget('../top.md', 'docs/guide')).toBe('docs/top.md')
    expect(homeTarget('notes.md', '')).toBe('notes.md')
  })

  it('reads escaped characters, and leaves out a query and a fragment', () => {
    expect(homeTarget('plot%201.png', 'a')).toBe('a/plot 1.png')
    expect(homeTarget('other.md#setup', 'a')).toBe('a/other.md')
    expect(homeTarget('other.md?x=1', 'a')).toBe('a/other.md')
  })

  it('keeps the slash of a folder, and names the home itself as empty', () => {
    expect(homeTarget('sub/', 'a')).toBe('a/sub/')
    expect(homeTarget('..', 'a')).toBe('')
  })

  it('maps a path under the pod\u2019s home folder', () => {
    expect(homeTarget('/home/user/reports/q3.md', 'a')).toBe('reports/q3.md')
  })

  it('answers null for anything that is not a file of the home', () => {
    expect(homeTarget('https://example.com/a.md', 'a')).toBeNull()
    expect(homeTarget('//example.com/a.png', 'a')).toBeNull()
    expect(homeTarget('javascript:alert(1)', 'a')).toBeNull()
    expect(homeTarget('mailto:a@example.com', 'a')).toBeNull()
    expect(homeTarget('/api/files/raw?path=x', 'a')).toBeNull()
    expect(homeTarget('/etc/passwd', 'a')).toBeNull()
    expect(homeTarget('#setup', 'a')).toBeNull()
    expect(homeTarget('', 'a')).toBeNull()
    expect(homeTarget('../../up.md', 'a')).toBeNull()
    expect(homeTarget('%E0%A4%A', 'a')).toBeNull()
    expect(homeTarget('\\\\example.com\\a.png', 'a')).toBeNull()
  })
})

describe('markdownUrl', () => {
  it('sends a link to a home file to the file view, and one to a folder to the file browser', () => {
    expect(markdownUrl('./other.md', 'href', 'docs')).toBe('/files/view?path=docs%2Fother.md')
    expect(markdownUrl('sub/', 'href', 'docs')).toBe('/files?path=docs%2Fsub')
    expect(markdownUrl('..', 'href', 'docs')).toBe('/files')
  })

  it('leaves any other link as it is written', () => {
    expect(markdownUrl('https://example.com/', 'href', 'docs')).toBe('https://example.com/')
    expect(markdownUrl('#setup', 'href', 'docs')).toBe('#setup')
  })

  it('loads a picture only from the home', () => {
    expect(markdownUrl('images/plot.png', 'src', 'docs')).toBe('/api/files/raw?path=docs%2Fimages%2Fplot.png')
    expect(markdownUrl('https://example.com/t.png', 'src', 'docs')).toBe('')
    expect(markdownUrl('/u/bob-bbbbbbbb/report/x.png', 'src', 'docs')).toBe('')
    expect(markdownUrl('data:image/png;base64,AAAA', 'src', 'docs')).toBe('')
  })
})
