// The open conversation: its messages and the reply streaming in. Its own
// chunk, loaded when the composer first gets focus. useChat lives here, and
// this view stays mounted through Home's transition, so the stream is never
// owned by something that unmounts.
import { useChat } from '@ai-sdk/react'
import { useQuery } from '@tanstack/react-query'
import { DefaultChatTransport, type DynamicToolUIPart, type UIMessage } from 'ai'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { COPIED_MS } from '../../components/CopyButton'
import { ExternalLink } from 'lucide-react'
import { Link } from 'react-router'
import type { LinkSafetyConfig, LinkSafetyModalProps } from 'streamdown'
import { getChatConversation, stopChatReply } from '../../api'
import { Conversation, ConversationContent, ConversationScrollButton } from '@/components/ai-elements/conversation'
import { Message, MessageContent, MessageResponse } from '@/components/ai-elements/message'
import { Reasoning, ReasoningContent, ReasoningTrigger } from '@/components/ai-elements/reasoning'
import { TooltipProvider } from '@/components/ui/tooltip'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { ApiError, problemText } from '../../lib/http'
import { useMe } from '../../lib/queries'
import { StartSteps } from '../apps/AppDetail'
import { tapasCode } from './highlight'
import { MemoryNote, rememberText } from './MemoryNote'
import { MemorySuggestion } from './MemorySuggestion'
import { modelChanges, useChatModel } from './model'
import { Reason, reasonOf, useChatApp } from './queries'
import { setChatTitle, titleOf } from './shell'
import { ToolCall } from './ToolCall'

/** What the composer, which Home owns, needs from the conversation. */
export interface ChatControls {
  /** A reply is streaming, or the chat app is starting for the first message. */
  busy: boolean
  /** A reply streams: the composer's button stops it. */
  streaming: boolean
  send: (text: string) => void
  stop: () => void
}

interface Props {
  id: string
  /** The first message, when Home just started this conversation; absent when it is reloaded. */
  first?: string
  onControls: (c: ChatControls) => void
}

const HEADERS = { 'X-Javo-Request': '1' }

/** The text of a message's text parts. */
function textOf(m: UIMessage | undefined): string {
  return (m?.parts ?? []).flatMap((p) => (p.type === 'text' ? [p.text] : [])).join('')
}

/** The words a failed send or load shows: the gateway's problem title when it sent one. */
function errorWords(err: Error): string {
  try {
    const body = JSON.parse(err.message) as { title?: string; detail?: string }
    return body.detail || body.title || err.message
  } catch {
    return err.message || 'Something went wrong. Try again.'
  }
}

/**
 * Whether a link in a reply goes to Tapas itself, such as an app pi just
 * started. Those open at once, in a new tab; any other address asks first.
 * An app's address (/u/<owner>/...) counts only when it is the person's own
 * app: another person's app on this host runs with the viewer's session.
 */
export function ownAddress(href: string, me: string | undefined): boolean {
  let url: URL
  let path: string
  try {
    url = new URL(href, window.location.href)
    // The gateway routes on the decoded path: /%75/bob/ is bob's app.
    path = decodeURIComponent(url.pathname)
  } catch {
    return false
  }
  if (url.origin !== window.location.origin) return false
  // An escaped slash or a dot segment once decoded is not a plain address.
  if (/%2f|%5c/i.test(url.pathname) || /(^|\/)\.\.?(\/|$)/.test(path)) return false
  if (!path.startsWith('/u/')) return true
  return me !== undefined && path.split('/')[2] === me
}

/** Any other address asks first, in the app's own confirmation, which names where it goes. */
function LinkConfirm({ isOpen, url, onConfirm, onClose }: LinkSafetyModalProps) {
  if (!isOpen) return null
  return (
    <Confirm
      title="Open this link?"
      body="Pi wrote this link. Check where it goes before you open it in a new tab."
      details={<code className="break-all">{url}</code>}
      confirm="Open link"
      icon={ExternalLink}
      busy={false}
      onConfirm={() => {
        onConfirm()
        onClose()
      }}
      onCancel={onClose}
    />
  )
}

/** How links in replies and reasoning open, for the signed-in person. */
function useLinks(): LinkSafetyConfig {
  const me = useMe().data?.id
  return useMemo(() => ({ enabled: true, onLinkCheck: (href: string) => ownAddress(href, me), renderModal: (p: LinkSafetyModalProps) => <LinkConfirm {...p} /> }), [me])
}

/** A failed send or reply, in words a person can act on, and what trying again does. */
export function failureOf(err: Error, reason: string | undefined): { text: string; label: string; action: 'follow' | 'reconnect' | 'retry' } {
  if (reason === Reason.Busy) return { text: errorWords(err), label: 'Follow the reply', action: 'follow' }
  // fetch's own failure: the browser lost the connection, the gateway never answered.
  if (err.name === 'TypeError') return { text: 'The connection to your chat app dropped.', label: 'Reconnect', action: 'reconnect' }
  // A refused request (too many replies at once, pi failed), or the reply's
  // own error (the model refused, a rate limit, pi stopped): pi's words.
  return { text: errorWords(err), label: 'Try again', action: 'retry' }
}

/** A tool call's result as pi gave it to the model: its text blocks, else the whole value. */
function outputOf(p: DynamicToolUIPart): unknown {
  if (p.state !== 'output-available') return undefined
  const content = (p.output as { content?: { type?: string; text?: string }[] } | undefined)?.content
  if (Array.isArray(content)) {
    const text = content.flatMap((c) => (c.type === 'text' && c.text ? [c.text] : [])).join('\n')
    if (text) return text
  }
  return p.output
}

function Parts({
  message,
  streaming,
  links,
  onFollowUp,
}: {
  message: UIMessage
  streaming: boolean
  links: LinkSafetyConfig
  /** Sends what the person decided in an approval card, so pi goes on. */
  onFollowUp: (text: string) => void
}) {
  return (
    <>
      {message.parts.map((p, i) => {
        const key = `${message.id}-${i}`
        switch (p.type) {
          case 'text':
            return message.role === 'user' ? (
              <p key={key} className="whitespace-pre-wrap">
                {p.text}
              </p>
            ) : (
              <MessageResponse key={key} plugins={{ code: tapasCode }} linkSafety={links}>
                {p.text}
              </MessageResponse>
            )
          case 'reasoning':
            return (
              // Collapsed: the header says pi is thinking, or how long it thought; a click shows the reasoning.
              <Reasoning key={key} isStreaming={streaming && p.state === 'streaming'} defaultOpen={false}>
                <ReasoningTrigger />
                <ReasoningContent linkSafety={links}>{p.text}</ReasoningContent>
              </Reasoning>
            )
          case 'dynamic-tool':
            return <ToolCall key={key} part={p} output={outputOf(p)} onFollowUp={onFollowUp} />
          default:
            // step-start, and any part the chat does not draw yet.
            return null
        }
      })}
    </>
  )
}

/** Under a finished reply: Copy, which copies its text and says "Copied" for a moment. */
function ReplyActions({ message }: { message: UIMessage }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const t = setTimeout(() => setCopied(false), COPIED_MS)
    return () => clearTimeout(t)
  }, [copied])
  const text = textOf(message)
  if (!text) return null
  return (
    <div className="reply-actions">
      <button type="button" className="reply-action" onClick={() => void navigator.clipboard?.writeText(text).then(() => setCopied(true))}>
        {copied ? 'Copied' : 'Copy'}
      </button>
      <span role="status" className="sr-only">
        {copied ? 'Copied' : ''}
      </span>
    </div>
  )
}

export default function ChatSession({ id, first, onControls }: Props) {
  const fresh = first !== undefined
  const app = useChatApp()
  const ready = app.state.phase === 'ready'
  // Whether the last GET .../stream found a reply to follow (204: none).
  const resumed = useRef(false)
  // The model picked in the composer, read when a message goes.
  const picked = useRef<string | undefined>(undefined)
  picked.current = useChatModel().model
  const transport = useMemo(
    () =>
      new DefaultChatTransport<UIMessage>({
        fetch: async (input, init) => {
          const resp = await globalThis.fetch(input, init)
          if (String(input).endsWith('/stream')) resumed.current = resp.status !== 204
          return resp
        },
        api: `/api/chat/conversations/${id}/messages`,
        headers: HEADERS,
        // Pi keeps the conversation: only the new message is sent.
        prepareSendMessagesRequest: ({ messages }) => ({
          body: { text: textOf(messages.at(-1)), ...(picked.current ? { model: picked.current } : {}) },
        }),
        // A reply streaming now is followed from its start.
        prepareReconnectToStreamRequest: () => ({ api: `/api/chat/conversations/${id}/stream` }),
      }),
    [id],
  )
  const chat = useChat({ id, transport })
  const links = useLinks()
  const { messages, setMessages, sendMessage, regenerate, resumeStream, clearError, status, error } = chat
  // The last reply announced to screen readers (see below).
  const announced = useRef<string>(undefined)

  // The chat app is made ready on the first message, or to load a
  // conversation after a reload. A reload never creates the app: with none,
  // the conversation cannot exist.
  const asked = useRef(false)
  useEffect(() => {
    if (asked.current) return
    asked.current = true
    void app.ensure({ create: fresh })
  }, [app, fresh])

  // Read each time the conversation opens: useChat starts empty on every
  // open, and a copy kept from an earlier one lacks what was sent since.
  const history = useQuery({
    queryKey: ['chat', 'conversation', id],
    enabled: !fresh && ready,
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
    queryFn: async () => (await getChatConversation({ path: { id }, throwOnError: true })).data,
  })
  const [loaded, setLoaded] = useState(fresh)
  // The messages of the saved conversation, as opposed to those sent since it opened.
  const saved = useRef(new Set<string>())
  useEffect(() => {
    if (!history.data || loaded) return
    const old = history.data.messages as UIMessage[]
    announced.current = [...old].reverse().find((m) => m.role === 'assistant')?.id
    saved.current = new Set(old.map((m) => m.id))
    setMessages(old)
    setLoaded(true)
  }, [history.data, loaded, setMessages])

  // A reply that was streaming when the conversation loaded (a reload, or a
  // dropped connection) is followed from its start. One that ended before
  // it could be followed is in the saved conversation instead.
  const refetchHistory = history.refetch
  const follow = useCallback(async () => {
    resumed.current = false
    await resumeStream()
    if (resumed.current) return
    const saved = await refetchHistory()
    if (saved.data) setMessages(saved.data.messages as UIMessage[])
  }, [resumeStream, refetchHistory, setMessages])
  const followed = useRef(false)
  useEffect(() => {
    if (!loaded || !history.data?.replying || followed.current) return
    followed.current = true
    void follow()
  }, [loaded, history.data, follow])

  // After a dropped connection: the saved conversation, and the reply if it
  // is still streaming. The error stays, and with it the banner, when the
  // saved conversation cannot be read either.
  const reconnect = useCallback(async () => {
    // Followed here if it streams, not again by the effect above.
    followed.current = true
    const saved = await refetchHistory()
    if (saved.isError || !saved.data) return
    clearError()
    setMessages(saved.data.messages as UIMessage[])
    if (saved.data.replying) await follow()
  }, [refetchHistory, clearError, setMessages, follow])

  // A chat app that stopped while the page was open (idle), or was
  // deleted, is started again, and the message sent once it runs.
  const reason = error ? reasonOf(error) : undefined
  const [restarting, setRestarting] = useState(false)
  const ensure = app.ensure
  useEffect(() => {
    if (reason !== Reason.NotRunning && reason !== Reason.NoApp) return
    clearError()
    setRestarting(true)
    void ensure({ create: true })
  }, [reason, clearError, ensure])
  useEffect(() => {
    if (!restarting || !ready) return
    setRestarting(false)
    void regenerate()
  }, [restarting, ready, regenerate])

  // Messages wait here until the app runs and the history is in, then go
  // one at a time, each after the reply before it. The first message starts
  // here; one sent after a failed start waits behind it, and both go.
  const [pending, setPending] = useState<string[]>(first === undefined ? [] : [first])
  const sending = useRef(false)
  const [done, setDone] = useState(0)
  useEffect(() => {
    if (pending.length === 0 || !ready || !loaded || sending.current || status === 'submitted' || status === 'streaming') return
    const [next, ...rest] = pending
    sending.current = true
    setPending(rest)
    void sendMessage({ text: next }).finally(() => {
      sending.current = false
      setDone((n) => n + 1)
    })
  }, [pending, ready, loaded, sendMessage, done, status])

  // A dropped connection is reconnected once without asking: a proxy that
  // cut a quiet reply, a network blip. The banner shows only when that
  // fails too. Each message sent gets one try of its own.
  const dropped = error !== undefined && !restarting && failureOf(error, reason).action === 'reconnect'
  const triedReconnect = useRef(false)
  const [reconnecting, setReconnecting] = useState(false)
  useEffect(() => {
    if (!dropped || triedReconnect.current) return
    triedReconnect.current = true
    setReconnecting(true)
    void reconnect().finally(() => setReconnecting(false))
  }, [dropped, reconnect])

  const failed = app.state.phase === 'failed'
  const streaming = status === 'submitted' || status === 'streaming'
  const busy = streaming || restarting || reconnecting || (!failed && (pending.length > 0 || !loaded)) || (!fresh && history.isError)

  const controls = useRef<ChatControls>(null!)
  controls.current = {
    busy,
    streaming,
    send: (text) => {
      triedReconnect.current = false
      setPending((p) => [...p, text])
      // A chat app that stopped since is started again when the send is refused (see above).
      if (failed) void app.ensure({ create: true })
    },
    stop: () => {
      // Pi stops, and the stream ends with its finish.
      void stopChatReply({ path: { id } })
    },
  }
  useEffect(() => {
    onControls({ ...controls.current })
  }, [busy, streaming, failed, onControls])

  const failure = error && !restarting && !reconnecting ? failureOf(error, reason) : undefined
  const act = failure && {
    follow: () => {
      clearError()
      void follow()
    },
    reconnect: () => {
      setReconnecting(true)
      void reconnect().finally(() => setReconnecting(false))
    },
    retry: () => {
      clearError()
      void regenerate()
    },
  }[failure.action]

  // The header shows the conversation's title.
  const firstText = first ?? textOf(messages.find((m) => m.role === 'user'))
  useEffect(() => {
    setChatTitle(titleOf(firstText))
  }, [firstText])
  useEffect(() => () => setChatTitle(''), [])

  // Announce each finished reply to screen readers once, not every token.
  // Replies loaded from history are not announced.
  const [said, setSaid] = useState('')
  const lastReply = [...messages].reverse().find((m) => m.role === 'assistant')
  useEffect(() => {
    if (streaming || !lastReply || lastReply.id === announced.current) return
    announced.current = lastReply.id
    const text = textOf(lastReply)
    setSaid(text ? `pi replied: ${text.slice(0, 300)}` : 'pi replied.')
  }, [streaming, lastReply])

  // Waiting messages are shown as they will be.
  const shown: UIMessage[] = [...messages, ...pending.map((text, i): UIMessage => ({ id: `pending-${i}`, role: 'user', parts: [{ type: 'text', text }] }))]
  const last = shown.at(-1)
  const lastAsked = [...shown].reverse().find((m) => m.role === 'user')
  const changed = modelChanges(shown)
  const missing = history.error instanceof ApiError && history.error.status === 404

  return (
    <TooltipProvider>
      <Conversation className="chat-log" aria-label="Conversation" aria-live="off">
        <ConversationContent className="chat-column">
          {shown
            .filter((m) => m.role === 'user' || m.role === 'assistant')
            .map((m) => {
              const typed = m.role === 'user' ? textOf(m) : ''
              const said = typed ? rememberText(typed) : undefined
              const live = !saved.current.has(m.id)
              const replied = !(m === lastAsked && (streaming || m.id.startsWith('pending-')))
              return (
                <Message key={m.id} from={m.role as 'user' | 'assistant'}>
                  {changed.has(m.id) && <p className="msg-note model-note">Answered by {changed.get(m.id)}</p>}
                  <MessageContent>
                    <Parts message={m} streaming={streaming && m === last} links={links} onFollowUp={controls.current.send} />
                  </MessageContent>
                  {said && <MemoryNote said={said} live={live} replied={replied} />}
                  {typed && !said && <MemorySuggestion messageId={m.id} text={typed} live={live} replied={replied} />}
                  {m.role === 'assistant' && !(streaming && m === last) && <ReplyActions message={m} />}
                </Message>
              )
            })}
          {app.state.phase === 'starting' && (
            <Card className="chat-start" role="status">
              <p className="muted small">Starting your chat app. This takes a minute the first time.</p>
              {app.state.ws && <StartSteps ws={app.state.ws} />}
            </Card>
          )}
          {app.state.phase === 'failed' && (
            <Banner tone="err" title={app.state.message}>
              {app.state.ws ? (
                <span className="chat-actions">
                  <Button size="sm" onClick={() => void app.ensure({ create: false })}>
                    Try again
                  </Button>
                  <Link to={`/apps/${encodeURIComponent(app.state.ws.name)}`}>Open your chat app</Link>
                </span>
              ) : (
                <Link to="/chat">Start a new chat</Link>
              )}
            </Banner>
          )}
          {missing && (
            <Banner tone="err" title="There is no such conversation.">
              <Link to="/chat">Start a new chat</Link>
            </Banner>
          )}
          {reconnecting && (
            <p role="status" className="muted small">
              Reconnecting to your chat app.
            </p>
          )}
          {history.isError && !missing && !failure && !reconnecting && (
            <Banner tone="err" title={problemText(history.error)}>
              <Button size="sm" disabled={history.isFetching} onClick={() => void history.refetch()}>
                Try again
              </Button>
            </Banner>
          )}
          {failure && (
            <Banner tone="err" title={failure.text}>
              <Button size="sm" onClick={act}>
                {failure.label}
              </Button>
            </Banner>
          )}
        </ConversationContent>
        <ConversationScrollButton aria-label="Scroll to the latest message" />
      </Conversation>
      <p className="sr-only" aria-live="polite">
        {said}
      </p>
    </TooltipProvider>
  )
}
