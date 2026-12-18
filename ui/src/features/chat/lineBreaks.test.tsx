import { render } from '@testing-library/react'
import { Streamdown } from 'streamdown'
import { describe, expect, it } from 'vitest'
import { replyRemarkPlugins } from './lineBreaks'

const reply = (md: string) => render(<Streamdown remarkPlugins={replyRemarkPlugins}>{md}</Streamdown>).container

describe('lineBreaks', () => {
  it('keeps each bullet of a quoted draft on its own line', () => {
    const draft = ['Here is a draft:', '', '> Hi team, the guide is ready!', '>', '> • Where to find it', '> • What it covers', '> • Who to ask', '>', '> Take a look.'].join('\n')
    const quote = reply(draft).querySelector('blockquote')
    const bullets = quote?.querySelectorAll('p')[1]
    expect(bullets?.querySelectorAll('br')).toHaveLength(2)
    expect(bullets?.textContent).toBe('• Where to find it\n• What it covers\n• Who to ask')
  })

  it('breaks a plain paragraph at each newline too', () => {
    expect(reply('First line\nsecond line').querySelectorAll('p br')).toHaveLength(1)
  })

  it('leaves lists, code and paragraphs as markdown makes them', () => {
    const md = '- one\n- two\n\nNext paragraph.\n\n```\na\nb\n```'
    const plain = render(<Streamdown>{md}</Streamdown>).container
    expect(reply(md).innerHTML).toBe(plain.innerHTML)
  })
})
