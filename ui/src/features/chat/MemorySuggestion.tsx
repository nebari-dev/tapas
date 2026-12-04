// Under a message that holds something worth remembering: the model's
// suggestion, which the person can edit, then save or dismiss. Nothing is
// stored until they save it. A "remember:" message gets MemoryNote instead.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Brain } from 'lucide-react'
import { useId, useState } from 'react'
import { Link } from 'react-router'
import { saveMemory, suggestMemory, type MemoryView } from '../../api'
import { Button } from '../../components/Button'
import { Textarea } from '@/components/ui/textarea'
import { problemText } from '../../lib/http'
import { keys, useMemories } from '../../lib/queries'
import { readStored, writeStored } from '../../lib/storage'
import { useAgentStatus } from '../ai/ai'

/** Where dismissed suggestions are kept: the messages and the texts, so neither comes back. */
export const DISMISSED_KEY = 'tapas.memorySuggestions.dismissed'
/** How many dismissals are kept, newest last. */
const DISMISSED_MAX = 200
/** The longest memory the gateway saves. */
export const MEMORY_MAX = 1000

const norm = (s: string) =>
  s
    .trim()
    .replace(/\s+/g, ' ')
    .replace(/\.$/, '')
    .toLowerCase()

function dismissals(): string[] {
  try {
    const got: unknown = JSON.parse(readStored(DISMISSED_KEY) ?? '[]')
    return Array.isArray(got) ? got.filter((v): v is string => typeof v === 'string') : []
  } catch {
    return []
  }
}

function remember(...entries: string[]) {
  writeStored(DISMISSED_KEY, JSON.stringify([...dismissals(), ...entries].slice(-DISMISSED_MAX)))
}

interface Props {
  /** The message's id: a suggestion is asked for once per message. */
  messageId: string
  /** What the person typed. */
  text: string
  /** The message was sent while this page was open; one from the saved conversation gets no suggestion. */
  live: boolean
  /** The reply to the message has ended. */
  replied: boolean
}

export function MemorySuggestion({ messageId, text, live, replied }: Props) {
  const mode = useAgentStatus().data?.mode
  const memories = useMemories()
  const qc = useQueryClient()
  const id = useId()
  // Memory is off, or pi runs on the person's own key: the gateway sees
  // nothing, and the Memory chip is not there either.
  const on = mode === 'platform' && memories.data !== undefined
  const [gone, setGone] = useState(() => dismissals().includes(`message:${messageId}`))
  const suggestion = useQuery({
    queryKey: ['memories', 'suggest', messageId],
    enabled: on && live && replied && !gone,
    retry: false,
    staleTime: Infinity,
    gcTime: Infinity,
    queryFn: async ({ signal }) => (await suggestMemory({ body: { text }, signal, throwOnError: true })).data.memory,
  })
  const [draft, setDraft] = useState<string>()
  const save = useMutation({
    mutationFn: async (memory: string) => (await saveMemory({ body: { text: memory }, throwOnError: true })).data,
    onSuccess: (saved) => {
      qc.setQueryData<MemoryView[]>(keys.memories, (list) => [...(saved ?? []), ...(list ?? [])])
      void qc.invalidateQueries({ queryKey: keys.memories, exact: true })
    },
  })

  const suggested = suggestion.data
  if (!on || gone || !suggested) return null
  if (save.isSuccess) {
    return (
      <p className="msg-note" role="status">
        <Brain size={12} aria-hidden="true" />
        Saved to memory
        <Link className="textlink" to="/settings/memories">
          View
        </Link>
      </p>
    )
  }
  // A suggestion dismissed before, or one the person already has, is not shown again.
  const want = norm(suggested)
  if (dismissals().includes(`text:${want}`) || (memories.data ?? []).some((m) => norm(m.text) === want)) return null

  const value = draft ?? suggested
  const dismiss = () => {
    remember(`message:${messageId}`, `text:${want}`)
    setGone(true)
  }
  return (
    <form
      className="memory-suggestion"
      aria-labelledby={`${id}-title`}
      onSubmit={(e) => {
        e.preventDefault()
        if (value.trim()) save.mutate(value.trim())
      }}
    >
      <p className="memory-suggestion-title" id={`${id}-title`}>
        <Brain size={14} aria-hidden="true" />
        Remember this in future chats?
      </p>
      <label className="sr-only" htmlFor={`${id}-text`}>
        Memory
      </label>
      <Textarea id={`${id}-text`} value={value} maxLength={MEMORY_MAX} rows={2} onChange={(e) => setDraft(e.target.value)} disabled={save.isPending} />
      {save.isError && (
        <p className="errmsg" role="alert">
          {problemText(save.error)}
        </p>
      )}
      <div className="memory-suggestion-actions">
        <Button type="submit" size="sm" variant="primary" disabled={!value.trim() || save.isPending}>
          {save.isPending ? 'Saving' : 'Save'}
        </Button>
        <Button size="sm" variant="ghost" onClick={dismiss} disabled={save.isPending}>
          Dismiss
        </Button>
      </div>
    </form>
  )
}
