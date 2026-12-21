// The bar above an open conversation: its title, and a button that saves the
// conversation as a Markdown file. It is there from the first message on;
// the button waits for something to save.
import { Download } from 'lucide-react'
import type { UIMessage } from 'ai'
import { IconButton } from '../../components/IconButton'
import { brand, shortName } from '../../lib/brand'

/** A conversation as Markdown: its title, then each message's text under who said it. Reasoning and tool calls are left out. */
export function toMarkdown(title: string, messages: UIMessage[]): string {
  const turns = messages.flatMap((m) => {
    if (m.role !== 'user' && m.role !== 'assistant') return []
    const text = m.parts
      .flatMap((p) => (p.type === 'text' ? [p.text] : []))
      .join('')
      .trim()
    return text ? [`**${m.role === 'user' ? 'You' : shortName(brand().name)}**\n\n${text}`] : []
  })
  return [`# ${title || 'Conversation'}`, ...turns].join('\n\n') + '\n'
}

/** A file name for the conversation's export, from its title. */
export function exportName(title: string): string {
  const slug = title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 60)
  return `${slug || 'conversation'}.md`
}

function save(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  URL.revokeObjectURL(url)
}

interface Props {
  title: string
  /** The conversation's messages; absent or empty while there is nothing to export. */
  messages?: UIMessage[]
}

export function ChatHeader({ title, messages = [] }: Props) {
  const text = messages.length > 0 ? toMarkdown(title, messages) : ''
  // Only a title line: no message has text yet.
  const empty = !text.includes('\n\n')
  return (
    <header className="chat-header">
      <h1 className="chat-header-title" title={title}>
        {title}
      </h1>
      <span className="chat-header-spacer" />
      <IconButton icon={Download} label="Export the conversation" disabled={empty} onClick={() => save(exportName(title), text)} />
    </header>
  )
}
