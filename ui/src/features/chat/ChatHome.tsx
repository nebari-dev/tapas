// The chat with pi. At /chat, with no conversation open, it is the mark,
// "How can I help?", the composer in the middle of the screen and prompt
// suggestions under it; the first message opens
// /chat/{id}, and the composer moves to the bottom as the reply streams in.
// The composer stays mounted through that move, and so does the open
// conversation (ChatSession), which owns the stream. /chat?prompt= fills the
// composer without sending, for links that open a chat with a prompt.
import { ArrowUp } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, Navigate, useNavigate, useParams, useSearchParams } from 'react-router'
import {
  PromptInput,
  PromptInputBody,
  PromptInputFooter,
  PromptInputProvider,
  PromptInputSubmit,
  PromptInputTextarea,
  usePromptInputController,
} from '@/components/ai-elements/prompt-input'
import { Banner } from '../../components/Banner'
import { BrandLogo } from '../../components/BrandLogo'
import { useHomeFolder, useMe, useMyConnectors, useWorkspaces } from '../../lib/queries'
import { useAgentStatus } from '../ai/ai'
import { useJobs } from '../jobs/queries'
import { useConnectorsOff } from './connectors'
import { ChatHeader } from './ChatHeader'
import type { ChatControls } from './ChatSession'
import { ChatSkeleton } from './ChatSkeleton'
import { conversationsKey, newConversationId, noteStarted, useChatStatus, useWarmChatApp } from './queries'
import { AttachButton, Attachments, ConnectorsChip, MemoryChip, ModelChip, VoiceButton, withFiles } from './ComposerTools'
import { titleOf, useChatTitle, withTransition } from './shell'
import { pickSuggestions, usableConnectors, type Suggestion, type SuggestionContext } from './suggestions'

const loadSession = () => import('./ChatSession')

/** The composer's state while the open conversation's code loads: nothing can be sent yet. */
const LOADING: ChatControls = { busy: true, streaming: false, send: () => {}, stop: () => {} }
const ChatSession = lazy(loadSession)

/** The longest prompt /chat?prompt= puts in the composer. */
const MAX_PREFILL = 4000

interface ComposerProps {
  controls?: ChatControls
  /** Put the cursor in the composer: it holds a prompt to read over and send. */
  focus?: boolean
  onSend: (text: string) => void
}

function Composer({ controls, focus, onSend }: ComposerProps) {
  const { textInput } = usePromptInputController()
  // Writing a message starts the chat app, or creates it, so the message waits less.
  const warm = useWarmChatApp()
  // Files of the home folder going with the next message, by their path.
  const [files, setFiles] = useState<string[]>([])
  const busy = controls?.busy ?? false
  const empty = textInput.value.trim() === ''
  const submit = (text: string) => {
    if (!text.trim() || busy) return
    onSend(withFiles(text, files))
    setFiles([])
  }
  return (
    <PromptInput className="chat-composer" onSubmit={({ text }) => submit(text)}>
      {/* The text box stays enabled while pi replies, so it keeps focus and the next
          message can be typed; Enter sends nothing until the reply ends. */}
      <PromptInputBody
        onKeyDownCapture={(e) => {
          if (busy && e.key === 'Enter' && !e.shiftKey) {
            e.preventDefault()
            e.stopPropagation()
          }
        }}
      >
        <Attachments files={files} onRemove={(f) => setFiles((fs) => fs.filter((x) => x !== f))} />
        <PromptInputTextarea
          aria-label="Message pi"
          placeholder="Ask or build anything"
          autoFocus={focus}
          // Load the conversation's code now, so the move to it does not wait on a download.
          onFocus={() => {
            void loadSession()
            warm()
          }}
          onInput={warm}
        />
      </PromptInputBody>
      <PromptInputFooter className="composer-bar">
        <AttachButton onAdd={(f) => setFiles((fs) => (fs.includes(f) ? fs : [...fs, f]))} />
        <ConnectorsChip />
        <MemoryChip />
        <span className="composer-spacer" />
        <ModelChip />
        <VoiceButton />
        {controls?.streaming ? (
          <PromptInputSubmit status="streaming" type="button" className="composer-send" aria-label="Stop the reply" onClick={controls.stop} />
        ) : (
          <PromptInputSubmit status={busy ? 'submitted' : 'ready'} className="composer-send" aria-label="Send" disabled={busy || empty}>
            {busy ? undefined : <ArrowUp className="size-4" aria-hidden="true" />}
          </PromptInputSubmit>
        )}
      </PromptInputFooter>
    </PromptInput>
  )
}

/** A read is over once it answered or failed once: a retry that comes good later is not waited for. */
const answered = (q: { isPending: boolean; failureCount: number }) => !q.isPending || q.failureCount > 0

/**
 * The suggestions for the signed-in person, from what their browser already
 * reads about them: their connectors, apps, workflows and home folder.
 * Undefined until each of those has answered or failed. What they hold then
 * is kept, so the suggestions do not change under the pointer when a list
 * is fetched again; turning a connector off in the composer still takes
 * its suggestions away at once.
 */
function useSuggestions(): Suggestion[] | undefined {
  const roles = useMe().data?.roles
  // Only members and platform admins have a home folder (useWarmHome).
  const hasHome = !!roles && (roles.includes('member') || roles.includes('platform-admin'))
  const connectors = useMyConnectors()
  const apps = useWorkspaces()
  const jobs = useJobs()
  const home = useHomeFolder('', hasHome)
  const off = useConnectorsOff()
  const [found, setFound] = useState<{ connectors: NonNullable<typeof connectors.data> } & Omit<SuggestionContext, 'connectors'>>()
  const ready = roles !== undefined && answered(connectors) && answered(apps) && answered(jobs) && (!hasHome || answered(home))
  if (ready && !found) {
    setFound({
      connectors: connectors.data ?? [],
      // The chat's own app is not one the person made.
      apps: (apps.data ?? []).some((a) => a.kind !== 'chat'),
      workflows: (jobs.data ?? []).length > 0,
      // A home folder still opening counts as empty; hidden files are not shown to the person either.
      files: home.data?.kind === 'listed' && home.data.folder.entries.some((e) => !e.name.startsWith('.')),
    })
  }
  return useMemo(() => found && pickSuggestions({ ...found, connectors: usableConnectors(found.connectors, off) }), [found, off])
}

/**
 * Prompt suggestions under a new chat's composer, until the first message is
 * sent: choosing one fills it in. The list is there, empty, while they are
 * picked, and keeps its height, so the composer does not move when they come.
 */
function Suggestions() {
  const { textInput } = usePromptInputController()
  const suggestions = useSuggestions()
  return (
    <ul className="chat-suggestions" aria-label="Suggestions" aria-busy={!suggestions}>
      {suggestions?.map(({ label, icon: Icon, tone, prompt }) => (
        <li key={label}>
          <button type="button" className="chat-suggestion" onClick={() => textInput.setInput(prompt)}>
            <Icon size={16} className={`tone-${tone}`} aria-hidden="true" />
            {label}
          </button>
        </li>
      ))}
    </ul>
  )
}

/**
 * The mark over a new chat: a closed ring until the composer holds text, then
 * the open, drifting one. It closes again when the text is cleared.
 */
function IntroMark() {
  const { textInput } = usePromptInputController()
  return <BrandLogo mark={textInput.value === '' ? 'done' : 'idle'} />
}

export function ChatHome() {
  const status = useChatStatus()
  const agent = useAgentStatus()
  const { id } = useParams()
  const navigate = useNavigate()
  // A prompt handed over in the address fills the composer once, and leaves
  // the address so a reload or Back does not bring it again.
  const [params, setParams] = useSearchParams()
  const [prefill] = useState(() => (params.get('prompt') ?? '').slice(0, MAX_PREFILL))
  useEffect(() => {
    if (!params.has('prompt')) return
    setParams(
      (p) => {
        p.delete('prompt')
        return p
      },
      { replace: true },
    )
  }, [params, setParams])
  // The first message of the conversation Home just started, sent once its chat app runs.
  const [first, setFirst] = useState<{ id: string; text: string }>()
  const [controls, setControls] = useState<ChatControls>()
  const onControls = useCallback((c: ChatControls) => setControls(c), [])
  // When a reply ends, pi has saved the conversation: the sidebar reads the
  // list again, for its title and to move it to the top.
  const qc = useQueryClient()
  const wasBusy = useRef(false)
  const busy = controls?.busy ?? false
  useEffect(() => {
    if (wasBusy.current && !busy) void qc.invalidateQueries({ queryKey: conversationsKey })
    wasBusy.current = busy
  }, [busy, qc])
  // The first message goes once. Once another conversation, or Home, is
  // open it is dropped, so returning to its conversation (Back, or
  // Conversations) loads it rather than sending it again.
  useEffect(() => {
    setFirst((f) => (f?.id === id ? f : undefined))
  }, [id])

  // The open conversation's title names the browser tab.
  const title = useChatTitle()
  useEffect(() => {
    if (!title) return
    const before = document.title
    document.title = `${title} · ${before}`
    return () => {
      document.title = before
    }
  }, [title])

  // Apps when chat is off, or when its status never loaded; a failed refetch keeps what is shown.
  if ((status.isError && !status.data) || status.data?.enabled === false) return <Navigate to="/apps" replace />
  if (!status.data) return null

  const noModel = agent.data?.mode === 'login'

  const send = (text: string) => {
    if (id) {
      controls?.send(text)
      return
    }
    const next = newConversationId()
    // It shows in the sidebar now, not once pi has saved it.
    noteStarted(qc, next, titleOf(text))
    withTransition(() => {
      setControls(undefined)
      setFirst({ id: next, text })
      navigate(`/chat/${next}`)
    })
  }

  return (
    <PromptInputProvider initialInput={id ? '' : prefill}>
      <div className={`chat ${id ? 'chat-open' : 'chat-empty'}`}>
        {id ? (
          <Suspense
            fallback={
              <>
                <ChatHeader title={first?.id === id ? titleOf(first.text) : ''} />
                <div className="chat-log">{first?.id !== id && <div className="chat-column"><ChatSkeleton /></div>}</div>
              </>
            }
          >
            <ChatSession key={id} id={id} first={first?.id === id ? first.text : undefined} onControls={onControls} />
          </Suspense>
        ) : (
          <div className="chat-intro">
            <div className="chat-mark" aria-hidden="true">
              <IntroMark />
            </div>
            <h1 className="chat-hello">How can I help?</h1>
          </div>
        )}
        <div className="chat-dock">
          {noModel ? (
            <Banner tone="info" title="Pi needs a model before it can chat.">
              Add your own model key in <Link to="/settings/secrets">Settings</Link>, or ask an admin to set one for everyone.
            </Banner>
          ) : (
            <>
              <Composer controls={id ? (controls ?? LOADING) : undefined} focus={!id && prefill !== ''} onSend={send} />
              {!id && <Suggestions />}
            </>
          )}
        </div>
      </div>
    </PromptInputProvider>
  )
}

export default ChatHome
