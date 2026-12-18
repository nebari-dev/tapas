// All conversations: a sheet from the book button beside "All" in the
// sidebar, newest first, each one a link that reopens it. Pi keeps them in the person's chat app, so
// the app must run to list them; a stopped app says so and starts on ask.
import { BookOpen } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { Button } from '../../components/Button'
import { ago } from '../../lib/ago'
import { problemText } from '../../lib/http'
import { isChatAppStarting, Reason, reasonOf, useChatApp, useChatConversations, useChatStatus } from './queries'

export default function ChatHistory() {
  const [open, setOpen] = useState(false)
  const current = /^\/chat\/([^/]+)/.exec(useLocation().pathname)?.[1]
  const list = useChatConversations(open)
  const app = useChatApp()
  const status = useChatStatus().data
  // Started here, or elsewhere (Home, the composer, a message): the status shows either.
  const starting = app.state.phase === 'starting' || app.state.phase === 'checking' || isChatAppStarting(status)
  const reason = list.isError ? reasonOf(list.error) : undefined
  const refetch = list.refetch

  // Once the app it started runs, the list is read again.
  const ready = app.state.phase === 'ready'
  useEffect(() => {
    if (ready && open) void refetch()
  }, [ready, open, refetch])

  let body
  if (starting) {
    body = <p className="muted small">Starting your chat app. This takes a minute the first time.</p>
  } else if (reason === Reason.NotRunning) {
    body = (
      <div className="chat-history-note">
        <p className="muted small">Your chat app is stopped. Your conversations are kept; start it to see them.</p>
        <Button size="sm" onClick={() => void app.ensure({ create: false })}>
          Start your chat app
        </Button>
      </div>
    )
  } else if (app.state.phase === 'failed') {
    body = <p className="muted small">{app.state.message}</p>
  } else if (reason === Reason.NoApp || list.data?.length === 0) {
    body = <p className="muted small">No conversations yet. Start one with New.</p>
  } else if (list.isError) {
    body = (
      <div className="chat-history-note">
        <p className="muted small">{problemText(list.error)}</p>
        <Button size="sm" onClick={() => void refetch()}>
          Try again
        </Button>
      </div>
    )
  } else if (!list.data) {
    body = <p className="muted small">Loading your conversations…</p>
  } else {
    body = (
      <ul className="chat-history-list">
        {list.data.map((c) => (
          <li key={c.id}>
            <Link to={`/chat/${c.id}`} aria-current={c.id === current ? 'page' : undefined} onClick={() => setOpen(false)}>
              <span className="one-line">{c.title || 'Untitled conversation'}</span>
              <span className="faint small">{ago(c.updatedAt)}</span>
            </Link>
          </li>
        ))}
      </ul>
    )
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<button type="button" className="side-icon" aria-label="All conversations" title="All conversations" />}>
        <BookOpen size={16} aria-hidden="true" />
      </DialogTrigger>
      <DialogContent className="chat-history">
        <DialogTitle className="chat-history-title">Conversations</DialogTitle>
        <DialogDescription className="sr-only">Your past conversations, the most recent first.</DialogDescription>
        {body}
      </DialogContent>
    </Dialog>
  )
}
