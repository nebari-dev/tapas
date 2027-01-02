// The chat with pi. At /chat, with no conversation open, it is the mark,
// "How can I help?", the composer in the middle of the screen and prompt
// suggestions under it; the first message opens
// /chat/{id}, and the composer moves to the bottom as the reply streams in.
// The composer stays mounted through that move, and so does the open
// conversation (ChatSession), which owns the stream. /chat?prompt= fills the
// composer without sending, for links that open a chat with a prompt.
import { ArrowUp, Flag, X } from 'lucide-react'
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
import type { ChatControls, Outgoing } from './ChatSession'
import { ChatSkeleton } from './ChatSkeleton'
import { conversationsKey, newConversationId, noteStarted, useChatStatus, useWarmChatApp } from './queries'
import { AttachButton, Attachments, ConnectorsChip, ModelChip, VoiceButton } from './ComposerTools'
import { pickChatModel, useModelSeesImages } from './model'
import { outcomeOf, useCommandContext, type CommandContext, type Outcome, type ReportedReply } from './commands'
import { useSlashMenu } from './SlashMenu'
import { type ComposerFiles, type SentFile, useComposerFiles, withImages } from './uploads'
import { titleOf, useChatTitle, withTransition } from './shell'
import { pickSuggestions, usableConnectors, type Suggestion, type SuggestionContext } from './suggestions'

const loadSession = () => import('./ChatSession')

/** The composer's state while the open conversation's code loads: nothing can be sent yet. */
const LOADING: ChatControls = { busy: true, streaming: false, send: () => {}, stop: () => {} }
const ChatSession = lazy(loadSession)

/** A mouse or trackpad: there the cursor goes in a new chat's composer. A phone would open its keyboard over the page. */
const finePointer = () => typeof window.matchMedia === 'function' && window.matchMedia('(pointer: fine)').matches

/** The longest prompt /chat?prompt= puts in the composer. */
const MAX_PREFILL = 4000

interface ComposerProps {
  controls?: ChatControls
  /** The open conversation's id; none for a new chat. */
  conversation?: string
  /** The id the model is picked for: the open conversation's, or the one a new chat will have. */
  modelFor: string
  /** Put the cursor in the composer: a new chat opened, or it holds a prompt to read over and send. */
  focus?: boolean
  /** The files going with the next message. */
  uploads: ComposerFiles
  onSend: (text: string, files: SentFile[]) => void
  /** Runs a command the chat runs itself (commands.ts), which sends nothing. */
  onCommand: (o: Extract<Outcome, { note: string }>) => void
  /** What the last command run here did, until the text changes. */
  commandNote?: string
  onClearNote: () => void
  /** The reply a report is being written about: the next message is that report. */
  report?: ReportedReply
  onCancelReport: () => void
}

/** Puts the cursor in the composer, after what it holds. */
function focusComposer() {
  const box = document.querySelector<HTMLTextAreaElement>('.chat-composer textarea')
  box?.focus()
  box?.setSelectionRange(box.value.length, box.value.length)
}

/** Thrown from the composer's submit to keep its text: PromptInput clears it only on success. */
const KEEP = new Error('kept')

/** Why Send waits on the composer's files, if it does: a failed upload says why it failed, in the gateway's words. */
function filesWait(uploads: ComposerFiles): string | undefined {
  const failed = uploads.files.find((f) => f.state === 'failed')
  if (failed) return `${failed.name} did not upload. ${failed.error ?? ''} Try it again, or remove it, to send.`.replace(/\s+/g, ' ')
  if (uploads.uploading) return 'Send waits until your files finish uploading.'
  return undefined
}

function Composer({ controls, conversation, modelFor, focus, uploads, onSend, onCommand, commandNote, onClearNote, report, onCancelReport }: ComposerProps) {
  const { textInput } = usePromptInputController()
  // Writing a message starts the chat app, or creates it, so the message waits less.
  const warm = useWarmChatApp()
  // On each new chat, not only the first: the composer stays mounted when the person starts another.
  useEffect(() => {
    if (focus) focusComposer()
  }, [focus])
  useEffect(() => {
    if (report) focusComposer()
  }, [report])
  const busy = controls?.busy ?? false
  const empty = textInput.value.trim() === ''
  const waits = filesWait(uploads)
  const held = busy || waits !== undefined
  // Which files the model sees as images, and which go by path only.
  const sees = useModelSeesImages(modelFor)
  const outgoing = withImages(uploads.sent, sees.vision, sees.model)
  const base = useCommandContext(controls !== undefined, conversation)
  const ctx: CommandContext = { ...base, reply: report }
  /** Sends text, or runs it when it is one of the chat's own commands; false keeps it in the composer. */
  const go = (text: string, as = ctx): boolean => {
    if (!text.trim()) return true
    const o = outcomeOf(text, as)
    if ('note' in o) {
      onCommand(o)
      return !o.keep
    }
    if (held) return false
    onSend(o.send, outgoing.files)
    uploads.clear()
    return true
  }
  const submit = (text: string) => {
    if (!go(text)) throw KEEP
  }
  // A command picked in the menu that takes nothing more runs at once, as that command also while a report is written.
  const slash = useSlashMenu(base, (text) => {
    if (go(text, base)) textInput.clear()
    else textInput.setInput(text)
  })
  // A command's note stays until the person types again.
  const typed = textInput.value
  const noteAt = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (commandNote === undefined) noteAt.current = undefined
    else if (noteAt.current === undefined) noteAt.current = typed
    else if (typed !== noteAt.current) onClearNote()
  }, [commandNote, typed, onClearNote])
  const note = commandNote ?? uploads.notice ?? waits ?? ([outgoing.note, uploads.textNote].filter(Boolean).join(' ') || undefined)
  return (
    <PromptInput className="chat-composer" multiple onSubmit={({ text }) => submit(text)}>
      {/* The text box stays enabled while pi replies or files upload, so it keeps focus and the
          next message can be typed; Enter sends nothing until the reply ends and the files are in. */}
      <PromptInputBody
        onKeyDownCapture={(e) => {
          if (slash.onKeyDown(e)) return
          // A command the chat runs itself may go while pi replies.
          if (held && e.key === 'Enter' && !e.shiftKey && !('note' in outcomeOf(textInput.value, ctx))) {
            e.preventDefault()
            e.stopPropagation()
          }
        }}
      >
        {slash.menu}
        {report && (
          <div className="composer-report">
            <Flag size={14} aria-hidden="true" />
            <span role="status">Report a gap about a reply</span>
            <button
              type="button"
              className="composer-file-remove"
              aria-label="Cancel the report"
              onClick={() => {
                onCancelReport()
                focusComposer()
              }}
            >
              <X size={14} aria-hidden="true" />
            </button>
          </div>
        )}
        <Attachments files={uploads.files} onRemove={uploads.remove} onRetry={uploads.retry} />
        {note && (
          <p className="composer-files-note" role="status">
            {note}
          </p>
        )}
        <PromptInputTextarea
          {...slash.inputProps}
          aria-label={report ? 'Tell us what went wrong' : 'Message the chat'}
          placeholder={report ? "Tell us what went wrong. You can review it before it's sent." : 'Ask or build anything, or type / for commands'}
          // Load the conversation's code now, so the move to it does not wait on a download.
          onFocus={() => {
            void loadSession()
            warm()
          }}
          onInput={warm}
        />
      </PromptInputBody>
      <PromptInputFooter className="composer-bar">
        <AttachButton onAdd={uploads.addHome} />
        <ConnectorsChip />
        <span className="composer-spacer" />
        <ModelChip conversation={modelFor} />
        <VoiceButton />
        {controls?.streaming ? (
          <PromptInputSubmit status="streaming" type="button" className="composer-send" aria-label="Stop the reply" onClick={controls.stop} />
        ) : (
          <PromptInputSubmit status={busy ? 'submitted' : 'ready'} className="composer-send" aria-label="Send" disabled={(held && !('note' in outcomeOf(textInput.value, ctx))) || empty}>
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
  const [first, setFirst] = useState<{ id: string } & Outgoing>()
  // A new chat's id, picked before its first message so the files added to it upload there and the model picked in it is its own.
  const draft = useRef(newConversationId())
  const uploads = useComposerFiles(id ?? draft.current)
  const [controls, setControls] = useState<ChatControls>()
  // What the last command run in the browser did (/new, /model, ...).
  const [commandNote, setCommandNote] = useState<string>()
  const clearNote = useCallback(() => setCommandNote(undefined), [])
  const onControls = useCallback((c: ChatControls) => setControls(c), [])
  // The reply a report is being written about, until it is sent, canceled or another conversation opens.
  const [report, setReport] = useState<ReportedReply>()
  const cancelReport = useCallback(() => setReport(undefined), [])
  useEffect(() => setReport(undefined), [id])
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

  const command = (o: Extract<Outcome, { note: string }>) => {
    setCommandNote(o.note)
    if (o.model) pickChatModel(id ?? draft.current, o.model)
    if (o.newChat && id) withTransition(() => navigate('/chat'))
  }

  const send = (text: string, files: SentFile[]) => {
    setCommandNote(undefined)
    setReport(undefined)
    if (id) {
      controls?.send(text, files)
      return
    }
    const next = draft.current
    draft.current = newConversationId()
    // It shows in the sidebar now, not once pi has saved it.
    noteStarted(qc, next, titleOf(text))
    withTransition(() => {
      setControls(undefined)
      setFirst({ id: next, text, files })
      navigate(`/chat/${next}`)
    })
  }

  return (
    <PromptInputProvider initialInput={id ? '' : prefill} onFiles={uploads.addFiles}>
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
            <ChatSession key={id} id={id} first={first?.id === id ? { text: first.text, files: first.files } : undefined} onControls={onControls} onReport={setReport} />
          </Suspense>
        ) : (
          <div className="chat-intro">
            <div className="chat-mark" aria-hidden="true">
              <BrandLogo />
            </div>
            <h1 className="chat-hello">How can I help?</h1>
          </div>
        )}
        <div className="chat-dock">
          {noModel ? (
            <Banner tone="info" title="The chat needs a model before it can answer.">
              Add your own model key in <Link to="/settings/model">Settings</Link>, or ask an admin to set one for everyone.
            </Banner>
          ) : (
            <>
              <Composer
                controls={id ? (controls ?? LOADING) : undefined}
                conversation={id || undefined}
                modelFor={id ?? draft.current}
                focus={!id && (prefill !== '' || finePointer())}
                uploads={uploads}
                onSend={send}
                onCommand={command}
                commandNote={commandNote}
                onClearNote={clearNote}
                report={report}
                onCancelReport={cancelReport}
              />
              {!id && <Suggestions />}
            </>
          )}
        </div>
      </div>
    </PromptInputProvider>
  )
}

export default ChatHome
