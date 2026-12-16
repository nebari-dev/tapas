// The open conversation: its messages and the reply streaming in. Its own
// chunk, loaded when the composer first gets focus. useChat lives here, and
// this view stays mounted through Home's transition, so the stream is never
// owned by something that unmounts.
import { useChat } from '@ai-sdk/react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { DefaultChatTransport, type UIMessage } from 'ai'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { COPIED_MS } from '../../components/CopyButton'
import { ExternalLink, FileText } from 'lucide-react'
import { Link } from 'react-router'
import type { LinkSafetyConfig, LinkSafetyModalProps } from 'streamdown'
import { getChatConversation, stopChatReply } from '../../api'
import { Conversation, ConversationContent, ConversationScrollButton } from '@/components/ai-elements/conversation'
import { Message, MessageContent, MessageResponse } from '@/components/ai-elements/message'
import { HubMark, type MarkState } from '@/components/HubMark'
import { TooltipProvider } from '@/components/ui/tooltip'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { ModelLabel } from '../../components/ModelLogo'
import { ApiError, problemText } from '../../lib/http'
import { keys, useMe } from '../../lib/queries'
import { StartSteps } from '../apps/AppDetail'
import { ChatSkeleton } from './ChatSkeleton'
import { tapasCode } from './highlight'
import { MemoryNote, rememberText } from './MemoryNote'
import { useConnectorsOff } from './connectors'
import { modelChanges, useChatModel } from './model'
import { LimitNotice } from './LimitNotice'
import { Reason, reasonOf, useChatApp, useListedTitle, useModelLimit } from './queries'
import { ChatHeader } from './ChatHeader'
import { setChatTitle, titleOf } from './shell'
import { ToolNotice, markOf } from './ToolCall'
import { ReplyApps, useReplyApps, withoutLinks } from './ReplyApps'
import { type WorkPart, WorkSteps, isStep } from './WorkSteps'
import { type SentFile, filePart, folderOf, imagesOf, pathOf, pathsOf } from './uploads'

/** How long after a reply the memory list is read once more: learning runs after the reply, in the background. */
const MEMORY_LEARN_MS = 30_000

/** A message on its way: its text, and the files of the home folder that go with it. */
export interface Outgoing {
  text: string
  files: SentFile[]
}

/** What the composer, which Home owns, needs from the conversation. */
export interface ChatControls {
  /** A reply is streaming, or the chat app is starting for the first message. */
  busy: boolean
  /** A reply streams: the composer's button stops it. */
  streaming: boolean
  send: (text: string, files?: SentFile[]) => void
  stop: () => void
}

interface Props {
  id: string
  /** The first message, when Home just started this conversation; absent when it is reloaded. */
  first?: Outgoing
  onControls: (c: ChatControls) => void
}

const HEADERS = { 'X-Javo-Request': '1' }

/** The text of a message's text parts. */
function textOf(m: UIMessage | undefined): string {
  return (m?.parts ?? []).flatMap((p) => (p.type === 'text' ? [p.text] : [])).join('')
}

/** What a command with no reply did (the chat bridge's data-command part), or undefined. */
export function commandNoteOf(p: UIMessage['parts'][number]): string | undefined {
  if (p.type !== 'data-command') return undefined
  const note = (p.data as { note?: unknown } | undefined)?.note
  return typeof note === 'string' && note !== '' ? note : undefined
}

/**
 * The words a failed send or load shows: the gateway's problem when it sent
 * one, by the first field it refused when it names one (its detail then only
 * says that something was not valid).
 */
function errorWords(err: Error): string {
  try {
    const body = JSON.parse(err.message) as { title?: string; detail?: string; errors?: { message?: string }[] }
    return body.errors?.[0]?.message || body.detail || body.title || err.message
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

/**
 * The files a person sent with a message, under its text: each by name and
 * where it is in the home folder, opening the file in a new tab.
 */
function MessageFiles({ message }: { message: UIMessage }) {
  const files = message.parts.flatMap((p) => {
    const path = pathOf(p)
    return path && p.type === 'file' ? [{ path, name: p.filename || path.split('/').pop() || path, url: p.url, image: p.mediaType.startsWith('image/') && p.mediaType !== 'image/svg+xml' }] : []
  })
  if (files.length === 0) return null
  return (
    <ul className="message-files" aria-label="Files sent">
      {files.map((f) => (
        <li key={f.path} className="composer-file">
          {f.image ? (
            <img className="message-file-thumb" src={f.url} alt={`Preview of ${f.name}`} loading="lazy" />
          ) : (
            <span className="composer-file-icon" aria-hidden="true">
              <FileText size={16} />
            </span>
          )}
          <span className="composer-file-text">
            <a className="composer-file-name" href={f.url} target="_blank" rel="noopener noreferrer" title={f.path}>
              {f.name}
            </a>
            <span className="composer-file-meta">{folderOf(f.path)}</span>
          </span>
        </li>
      ))}
    </ul>
  )
}

/**
 * The agent's ring beside a reply's answer. Beside an answer just written
 * it starts open, as it was beside the steps, and closes there.
 */
function ReplyMark({ state, live }: { state: MarkState; live: boolean }) {
  const [shown, setShown] = useState<MarkState>(live ? 'thinking' : state)
  useEffect(() => setShown(state), [state])
  return <HubMark className="hub-mark reply-mark" state={shown} />
}

/**
 * A message's parts in order. A reply's reasoning and tool calls are drawn
 * as a block of steps where the first of them is. What pi says between
 * steps is in the block, where pi said it. While the reply is written all
 * of its text from the block's first step on is in the block, so text is
 * drawn where it is written and never moves when a step follows it. Once
 * the reply is done, the text after the last step is the answer, under the
 * block.
 *
 * A reply has one ring, in the gutter beside its current line. While pi
 * works that is the last thing pi said, in the block or over it, and the
 * block has no header; a reply that has said nothing yet has the block's
 * header ("Working…") instead. Once done it is the answer, or the header
 * of the block the reply ended on when it has no answer.
 *
 * A call Tapas holds open for the person's approval ends a block: pi waits
 * for it, so its card comes right under the block, and what pi does once
 * the person decided is the reply's next block. What any other call asks of
 * the person (a policy notice, or the card of a change the call was only
 * answered with, which pi did not wait for) comes last, in the order the
 * calls were made.
 *
 * Last, under a finished answer, come the apps the reply made or changed,
 * each a card with a button that opens it, and the answer is drawn without
 * its links to them (ReplyApps).
 */
function Parts({
  message,
  streaming,
  newest,
  links,
  onFollowUp,
}: {
  message: UIMessage
  streaming: boolean
  /** The message is the conversation's last: its newest block stays open once done. */
  newest: boolean
  links: LinkSafetyConfig
  /** Sends what the person decided in an approval card, so pi goes on. */
  onFollowUp: (text: string) => void
}) {
  const parts = message.parts
  const first = parts.findIndex(isStep)
  const last = parts.map((p) => isStep(p)).lastIndexOf(true)
  /** Whether pi waited on this call for the person's decision. */
  const isHeld = (p: UIMessage['parts'][number]) => {
    const mark = p.type === 'dynamic-tool' ? markOf(p) : undefined
    return mark?.kind === 'approval' && mark.held
  }
  // The calls held open for approval: each ends a block of steps.
  const held = parts.flatMap((p, i) => (isHeld(p) ? [i] : []))
  /** The block a part is of: how many held calls come before it. */
  const blockOf = (i: number) => held.filter((h) => h < i).length
  // Each block's first and last step, -1 for a block with none.
  const blocks = Array.from({ length: held.length + 1 }, (_, b) => {
    const steps = parts.flatMap((p, i) => (isStep(p) && blockOf(i) === b ? [i] : []))
    return { first: steps[0] ?? -1, last: steps.at(-1) ?? -1 }
  })
  // The block pi works in now is the last one with a step.
  const current = blocks.map((b) => b.first >= 0).lastIndexOf(true)
  // The reply was written while this was on screen: its ring starts open beside the answer.
  const live = useRef(streaming)
  if (streaming) live.current = true
  /** The text is in a block of steps, not under it. */
  const within = (p: UIMessage['parts'][number], i: number) => {
    const b = blockOf(i)
    const { first, last } = blocks[b]
    return p.type === 'text' && first >= 0 && i > first && (i < last || (streaming && b === current))
  }
  const work = (b: number) => parts.filter((p, i): p is WorkPart => blockOf(i) === b && (isStep(p) || (within(p, i) && p.type === 'text' && p.text.trim() !== '')))
  const say = (text: string) => (
    <MessageResponse className="reply-text" plugins={{ code: tapasCode }} linkSafety={links}>
      {text}
    </MessageResponse>
  )
  // Pi writes its answer: the last part is text that still streams.
  const end = parts.at(-1)
  const answering = streaming && end?.type === 'text' && end.state === 'streaming'
  const assistant = message.role === 'assistant'
  // Done, the ring is beside the answer: the first text under the last step, or the reply's first text when it has no steps.
  const answerAt = assistant ? parts.findIndex((p, i) => p.type === 'text' && i > last && !within(p, i) && p.text.trim() !== '') : -1
  // While pi works, it is beside the last thing pi said since the last held call.
  const saidAt = assistant && streaming ? parts.map((p, i) => p.type === 'text' && p.text.trim() !== '' && blockOf(i) === Math.max(current, 0)).lastIndexOf(true) : -1
  const saidWithin = saidAt >= 0 && within(parts[saidAt], saidAt)
  // The text outside a block that has the ring, and whether the block pi works in has it.
  const markAt = streaming ? (saidWithin ? -1 : saidAt) : answerAt
  const markInBlock = streaming ? saidAt < 0 || saidWithin : answerAt < 0
  const mark: MarkState = streaming ? 'thinking' : 'done'
  const isAnswer = (p: UIMessage['parts'][number], i: number) => assistant && p.type === 'text' && !within(p, i)
  const apps = useReplyApps(parts, parts.map((p, i) => (isAnswer(p, i) && p.type === 'text' ? p.text : '')).join('\n'), !streaming)
  return (
    <>
      {parts.map((p, i) => {
        const key = `${message.id}-${i}`
        switch (p.type) {
          case 'text':
            if (within(p, i)) return null
            return message.role === 'user' ? (
              <p key={key} className="whitespace-pre-wrap">
                {p.text}
              </p>
            ) : (
              <div key={key} className="reply-line">
                {i === markAt && <ReplyMark state={mark} live={live.current && first >= 0} />}
                <MessageResponse className="reply-text" plugins={{ code: tapasCode }} linkSafety={links}>
                  {apps.length > 0 ? withoutLinks(p.text, apps) : p.text}
                </MessageResponse>
              </div>
            )
          case 'reasoning':
          case 'dynamic-tool': {
            const b = blockOf(i)
            // The first block keeps the reply's own id, as when it was the only one.
            const id = b === 0 ? message.id : `${message.id}-${b}`
            const block = i === blocks[b].first && <WorkSteps key={`${id}-steps`} id={id} parts={work(b)} streaming={streaming && b === current} answering={answering} newest={newest && b === current} mark={markInBlock && b === current ? mark : undefined} said={saidAt >= 0} links={links} say={say} />
            const card = held.includes(i) && p.type === 'dynamic-tool' && <ToolNotice key={`${p.toolCallId}-notice`} part={p} onFollowUp={onFollowUp} />
            return block || card ? [block, card] : null
          }
          case 'data-command': {
            const note = commandNoteOf(p)
            return note ? (
              <p key={key} className="msg-note command-note">
                {note}
              </p>
            ) : null
          }
          default:
            // step-start, and any part the chat does not draw yet.
            return null
        }
      })}
      {parts.map((p) => p.type === 'dynamic-tool' && !isHeld(p) && <ToolNotice key={p.toolCallId} part={p} onFollowUp={onFollowUp} />)}
      <ReplyApps apps={apps} />
      {message.role === 'user' && <MessageFiles message={message} />}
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
  // The connectors turned off in the composer, read when a message goes.
  const off = useRef<string[]>([])
  off.current = useConnectorsOff()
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
          body: {
            text: textOf(messages.at(-1)),
            ...(pathsOf(messages.at(-1)).length > 0 ? { files: pathsOf(messages.at(-1)) } : {}),
            ...(imagesOf(messages.at(-1)).length > 0 ? { images: imagesOf(messages.at(-1)) } : {}),
            ...(picked.current ? { model: picked.current } : {}),
            ...(off.current.length > 0 ? { connectorsOff: off.current } : {}),
          },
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
  const [pending, setPending] = useState<Outgoing[]>(first === undefined ? [] : [first])
  const sending = useRef(false)
  const [done, setDone] = useState(0)
  useEffect(() => {
    if (pending.length === 0 || !ready || !loaded || sending.current || status === 'submitted' || status === 'streaming') return
    const [next, ...rest] = pending
    sending.current = true
    setPending(rest)
    void sendMessage({ text: next.text, ...(next.files.length > 0 ? { files: next.files.map(filePart) } : {}) }).finally(() => {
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
  // A reply can leave a new memory: the gateway learns from the turn in the
  // background, so the list is read again when the reply ends and once more
  // after the learning has had time to finish.
  const qc = useQueryClient()
  const wasStreaming = useRef(false)
  useEffect(() => {
    if (streaming) {
      wasStreaming.current = true
      return
    }
    if (!wasStreaming.current) return
    wasStreaming.current = false
    const again = () => void qc.invalidateQueries({ queryKey: keys.memories, exact: true })
    again()
    const late = setTimeout(again, MEMORY_LEARN_MS)
    return () => clearTimeout(late)
  }, [streaming, qc])
  const busy = streaming || restarting || reconnecting || (!failed && (pending.length > 0 || !loaded)) || (!fresh && history.isError)

  const controls = useRef<ChatControls>(null!)
  controls.current = {
    busy,
    streaming,
    send: (text, files = []) => {
      triedReconnect.current = false
      setPending((p) => [...p, { text, files }])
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
  // A failed reply may be the model refusing a person over their spending
  // limit: the limit is asked first, and says so in place of pi's error.
  const { limit, checking } = useModelLimit(failure?.action === 'retry' ? error : undefined)
  const overLimit = limit?.enabled === true && limit.over === true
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

  // The header and the browser tab show the conversation's title: the one
  // the sidebar lists, so the two agree when pi names the session, and the
  // first message's first line until the list has it.
  const firstText = first?.text ?? textOf(messages.find((m) => m.role === 'user'))
  const title = useListedTitle(id) ?? titleOf(firstText)
  useEffect(() => {
    setChatTitle(title)
  }, [title])
  useEffect(() => () => setChatTitle(''), [])

  // Announce each finished reply to screen readers once, not every token.
  // Replies loaded from history are not announced.
  const [said, setSaid] = useState('')
  const lastReply = [...messages].reverse().find((m) => m.role === 'assistant')
  useEffect(() => {
    if (streaming || !lastReply || lastReply.id === announced.current) return
    announced.current = lastReply.id
    const text = textOf(lastReply)
    const note = lastReply.parts.map(commandNoteOf).find(Boolean)
    setSaid(text ? `pi replied: ${text.slice(0, 300)}` : (note ?? 'pi replied.'))
  }, [streaming, lastReply])

  // Waiting messages are shown as they will be.
  const shown: UIMessage[] = [...messages, ...pending.map((m, i): UIMessage => ({ id: `pending-${i}`, role: 'user', parts: [{ type: 'text', text: m.text }, ...m.files.map(filePart)] }))]
  const last = shown.at(-1)
  const lastAsked = [...shown].reverse().find((m) => m.role === 'user')
  const changed = modelChanges(shown)
  const missing = history.error instanceof ApiError && history.error.status === 404

  return (
    <TooltipProvider>
      <ChatHeader title={title} messages={messages} />
      <Conversation className="chat-log" aria-label="Conversation" aria-live="off">
        <ConversationContent className="chat-column">
          {shown
            .filter((m) => m.role === 'user' || m.role === 'assistant')
            .map((m) => {
              const said = m.role === 'user' ? rememberText(textOf(m)) : undefined
              return (
                <Message key={m.id} from={m.role as 'user' | 'assistant'} className={saved.current.has(m.id) ? 'chat-saved' : undefined}>
                  {changed.has(m.id) && <p className="msg-note model-note">Answered by <ModelLabel model={changed.get(m.id) ?? ''} /></p>}
                  <MessageContent>
                    <Parts message={m} streaming={streaming && m === last} newest={m === last} links={links} onFollowUp={controls.current.send} />
                  </MessageContent>
                  {said && <MemoryNote said={said} live={!saved.current.has(m.id)} replied={!(m === lastAsked && (streaming || m.id.startsWith('pending-')))} />}
                  {m.role === 'assistant' && !(streaming && m === last) && <ReplyActions message={m} />}
                </Message>
              )
            })}
          {/* A saved conversation on its way: its shape, until its messages are here. */}
          {!loaded && !history.isError && app.state.phase !== 'starting' && app.state.phase !== 'failed' && <ChatSkeleton />}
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
          {failure && !checking && overLimit && (
            <LimitNotice limit={limit}>
              <Button size="sm" onClick={act}>
                {failure.label}
              </Button>
            </LimitNotice>
          )}
          {failure && !checking && !overLimit && (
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
