// The line under a message that asked pi to remember something: whether the
// memory was saved. The gateway stores it in the background after the reply
// and reports nothing back, so this reads the person's memories and looks for
// it there. It can say that a memory was not saved, not why.
import { useQueryClient } from '@tanstack/react-query'
import { Brain } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { keys, useMemories } from '../../lib/queries'
import { useAgentStatus } from '../ai/ai'

/** How often the memories are read again while a save is awaited. */
export const MEMORY_POLL_MS = 3000
/** How long after the reply a save is awaited before it counts as not saved. */
export const MEMORY_WAIT_MS = 30_000

// The gateway's own trigger (internal/memory/remember.go, rememberRE): a
// message that starts with "remember:" or "please remember that".
const REMEMBER_RE = /^\s*(?:remember:|please\s+remember\s+that)\s+(.+)$/is

/** What a message asks to have stored as written; undefined for any other message. */
export function rememberText(message: string): string | undefined {
  const got = REMEMBER_RE.exec(message)?.[1].trim()
  return got || undefined
}

const norm = (s: string) => s.trim().replace(/\s+/g, ' ').toLowerCase()

interface Props {
  /** What the message asked to have remembered (rememberText). */
  said: string
  /** The message was sent while this page was open; one from the saved conversation shows only a memory that is still there. */
  live: boolean
  /** The reply to the message has ended: the gateway saves after it. */
  replied: boolean
}

export function MemoryNote({ said, live, replied }: Props) {
  const memories = useMemories()
  const mode = useAgentStatus().data?.mode
  const qc = useQueryClient()
  const list = memories.data
  // The memories there were before this message, so one saved for it can be
  // told apart even when the memory service changed its wording.
  const before = useRef<Set<string> | null>(null)
  if (live && list && !before.current) before.current = new Set(list.map((m) => m.id))
  const want = norm(said)
  const saved = (list ?? []).some((m) => {
    const text = norm(m.text)
    if (text === want) return true
    return live && before.current !== null && !before.current.has(m.id) && (text.includes(want) || want.includes(text))
  })

  const [gaveUp, setGaveUp] = useState(false)
  const waiting = live && replied && !saved && !gaveUp && list !== undefined
  useEffect(() => {
    if (!waiting) return
    const again = () => void qc.invalidateQueries({ queryKey: keys.memories, exact: true })
    again()
    const poll = setInterval(again, MEMORY_POLL_MS)
    const stop = setTimeout(() => setGaveUp(true), MEMORY_WAIT_MS)
    return () => {
      clearInterval(poll)
      clearTimeout(stop)
    }
  }, [waiting, qc])

  // Memory is off, or pi runs on the person's own key: nothing is saved, and the Memory chip is not there either.
  if (mode !== 'platform' || !list) return null
  if (!saved && !live) return null
  return (
    <p className="msg-note" role="status">
      <Brain size={12} aria-hidden="true" />
      {saved ? (
        <>
          Saved to memory
          <Link className="textlink" to="/settings/memories">
            View
          </Link>
        </>
      ) : gaveUp ? (
        <>
          Not saved to memory
          <Link className="textlink" to="/settings/memories">
            See your memories
          </Link>
        </>
      ) : (
        'Saving to memory'
      )}
    </p>
  )
}
