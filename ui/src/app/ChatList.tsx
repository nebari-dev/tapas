// The sidebar's conversations: "All", a search that filters them in place,
// and the book that opens every conversation in a sheet (ChatHistory, which
// can also start a stopped chat app). Under it, the conversations by day.
// Listing needs the person's chat app to run, so while it is stopped the
// list is empty and the sheet says how to start it; while it starts, the
// list says so. Each conversation has a
// delete button, shown on hover and focus, that asks first.
import { Search, Trash2, X } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { NavLink, useLocation, useNavigate } from 'react-router'
import type { ChatConversation } from '../api'
import { Confirm } from '../components/Confirm'
import ChatHistory from '../features/chat/ChatHistory'
import { groupByDay, matching } from '../features/chat/history'
import { isChatAppStarting, useChatConversations, useChatStatus, useDeleteConversation } from '../features/chat/queries'
import { isChatPath } from '../features/chat/shell'

/** How many conversations the sidebar lists; the sheet has them all. */
const LISTED = 30

const titleOf = (c: ChatConversation) => c.title || 'Untitled conversation'

/** One conversation of the list: a link that opens it, and a button that asks to delete it. */
function ChatRow({ c, onDelete }: { c: ChatConversation; onDelete: (c: ChatConversation, from: HTMLButtonElement) => void }) {
  const title = titleOf(c)
  return (
    <li className="side-chat">
      <NavLink to={`/chat/${c.id}`} title={title}>
        {title}
      </NavLink>
      <button type="button" className="side-icon side-chat-delete" aria-label={`Delete ${title}`} title="Delete" onClick={(e) => onDelete(c, e.currentTarget)}>
        <Trash2 size={14} aria-hidden="true" />
      </button>
    </li>
  )
}

export function ChatList() {
  const { pathname } = useLocation()
  const navigate = useNavigate()
  // The conversation being deleted, asked about here (not in its row, which leaves the list once it is gone).
  const [asking, setAsking] = useState<{ c: ChatConversation; from: HTMLButtonElement }>()
  const remove = useDeleteConversation()
  const confirmDelete = (c: ChatConversation) =>
    remove.mutate(c.id, {
      onSuccess: () => {
        setAsking(undefined)
        // The open conversation is gone: start a new one.
        if (pathname === `/chat/${c.id}`) navigate('/chat', { replace: true })
      },
    })
  const list = useChatConversations(true)
  const { refetch } = list
  // A conversation started or reopened moves to the top: read the list again on each move in the chat.
  const inChat = isChatPath(pathname)
  useEffect(() => {
    if (inChat) void refetch()
  }, [inChat, pathname, refetch])
  // The chat app lists them only while it runs: read the list again once it does (Home starts it).
  const status = useChatStatus().data
  const running = status?.app?.phase === 'Running'
  // Home starts a stopped app in the background: say so while the list waits for it.
  const starting = isChatAppStarting(status)
  const wasRunning = useRef(running)
  useEffect(() => {
    if (running && !wasRunning.current) void refetch()
    wasRunning.current = running
  }, [running, refetch])

  const [searching, setSearching] = useState(false)
  const [query, setQuery] = useState('')
  const field = useRef<HTMLInputElement>(null)
  const searchButton = useRef<HTMLButtonElement>(null)
  const headId = useId()
  useEffect(() => {
    if (searching) field.current?.focus()
  }, [searching])
  const closeSearch = () => {
    setSearching(false)
    setQuery('')
    // The field is gone: focus goes back to the button that opened it.
    requestAnimationFrame(() => searchButton.current?.focus())
  }

  const shown = matching(list.data ?? [], query).slice(0, LISTED)
  return (
    <nav className="side-chats" aria-labelledby={headId}>
      <div className="side-chats-head">
        {searching ? (
          <div className="side-chats-search">
            <Search size={14} aria-hidden="true" />
            <input
              ref={field}
              type="search"
              aria-label="Search conversations"
              placeholder="Search conversations"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape') closeSearch()
              }}
            />
            <button type="button" className="side-icon" aria-label="Close search" onClick={closeSearch}>
              <X size={14} aria-hidden="true" />
            </button>
          </div>
        ) : (
          <>
            <h2 id={headId} className="side-chats-title">
              All
            </h2>
            <button
              ref={searchButton}
              type="button"
              className="side-icon"
              aria-label="Search conversations"
              title="Search conversations"
              onClick={() => setSearching(true)}
            >
              <Search size={16} aria-hidden="true" />
            </button>
            <ChatHistory />
          </>
        )}
      </div>
      {/* While searching, the heading is gone; the list keeps its name. */}
      {searching && (
        <span id={headId} className="sr-only">
          Conversations
        </span>
      )}
      {starting && (
        <p className="side-chats-none" role="status">
          Starting your chat app…
        </p>
      )}
      {searching && query && shown.length === 0 && <p className="side-chats-none">No conversation matches.</p>}
      {groupByDay(shown).map((g) => (
        <section key={g.label} className="side-chats-group" aria-label={g.label}>
          <h3 className="side-chats-day">{g.label}</h3>
          <ul>
            {g.items.map((c) => (
              <ChatRow
                key={c.id}
                c={c}
                onDelete={(c, from) => {
                  remove.reset()
                  setAsking({ c, from })
                }}
              />
            ))}
          </ul>
        </section>
      ))}
      {asking && (
        <Confirm
          title={`Delete “${titleOf(asking.c)}”?`}
          body="The conversation and its replies are removed from your chat app. This cannot be undone."
          confirm="Delete"
          icon={Trash2}
          danger
          busy={remove.isPending}
          error={remove.isError ? remove.error : undefined}
          onConfirm={() => confirmDelete(asking.c)}
          onCancel={() => {
            setAsking(undefined)
            asking.from.focus()
          }}
        />
      )}
    </nav>
  )
}
