import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { deleteChatConversation, getAiLimit, getChatStatus, listChatConversations, startWorkspace, type AiLimit, type ChatConversation, type ChatStatus, type Workspace } from '../../api'
import { ApiError, problemText } from '../../lib/http'
import { createWorkspaceFor, isSettling, keys, POLL_MS, templatesQuery, useWorkspace } from '../../lib/queries'

export const chatStatusKey = ['chat', 'status'] as const

const fetchStatus = async (): Promise<ChatStatus> => (await getChatStatus({ throwOnError: true })).data

/** Whether the person may chat, which template their chat app comes from, and that app's state; polled while the app settles. */
export function useChatStatus() {
  return useQuery({
    queryKey: chatStatusKey,
    queryFn: fetchStatus,
    staleTime: 30_000,
    refetchInterval: (q) => (q.state.data?.app && isSettling(q.state.data.app) ? POLL_MS : false),
  })
}

/** Where a plain "New app" leads: a new chat where chat is on, and the form otherwise. */
export function useNewAppPath(): string {
  return useChatStatus().data?.enabled === true ? '/chat' : '/apps/new'
}

/** Whether the person's chat app is on its way up, whoever started it: Home, the composer or a message. */
export function isChatAppStarting(s: ChatStatus | undefined): boolean {
  return s?.app?.phase === 'Starting' || s?.app?.phase === 'Pending'
}

/** A new conversation's id: the browser picks it, so the address changes before the server answers. */
export function newConversationId(): string {
  return crypto.randomUUID().toLowerCase()
}

/** The display name of the chat app Home creates. */
export const CHAT_APP_NAME = 'Chat'

/** What preparing the chat app found or did. */
export type Prepared =
  | { result: 'off' }
  | { result: 'none' }
  | { result: 'ready' }
  /** Started or created, or already on its way: follow the app by its name. */
  | { result: 'starting'; name: string }

// The preparation in flight in this tab. A second caller waits on it rather
// than starting or creating the app again: the composer's focus and the
// first message come close together, and a person has one chat app.
let inflight: { create: boolean; p: Promise<Prepared> } | undefined

/**
 * Make the person's chat app ready: start it when it is stopped, and create
 * it when they have none and create is set. It does not wait for the app
 * to run. maxAge is how old the cached status may be (0 asks again).
 */
export function prepareChatApp(qc: QueryClient, { create, maxAge = 0 }: { create: boolean; maxAge?: number }): Promise<Prepared> {
  // One that may create answers one that may not; not the other way around.
  if (inflight && (inflight.create || !create)) return inflight.p
  const p = doPrepare(qc, create, maxAge).finally(() => {
    if (inflight?.p === p) inflight = undefined
  })
  inflight = { create, p }
  return p
}

async function doPrepare(qc: QueryClient, create: boolean, maxAge: number): Promise<Prepared> {
  const s = await qc.fetchQuery({ queryKey: chatStatusKey, queryFn: fetchStatus, staleTime: maxAge })
  if (!s.enabled || !s.template) return { result: 'off' }
  if (s.app?.phase === 'Running') return { result: 'ready' }
  // Already starting: a start now would only repeat it.
  if (s.app && isSettling(s.app) && s.app.phase !== 'Stopping') return { result: 'starting', name: s.app.name }
  if (s.app) {
    const ws = (await startWorkspace({ path: { name: s.app.name }, throwOnError: true })).data
    qc.setQueryData(keys.workspace(s.app.name), ws)
    noteAppPhase(qc, s.app.name, ws.phase)
    void qc.invalidateQueries({ queryKey: keys.workspaces, exact: true })
    return { result: 'starting', name: s.app.name }
  }
  if (!create) return { result: 'none' }
  // The template's starter project, when it has one, is the folder pi works in.
  const tpl = (await qc.fetchQuery(templatesQuery)).items?.find((t) => t.name === s.template)
  const ws = await createWorkspaceFor(qc, { displayName: CHAT_APP_NAME, template: s.template, ...(tpl?.sample ? { sample: true } : {}) })
  noteAppPhase(qc, ws.name, ws.phase)
  return { result: 'starting', name: ws.name }
}

/** Put the chat app's new phase in the status, so the status polls until it runs. */
function noteAppPhase(qc: QueryClient, name: string, phase: string) {
  qc.setQueryData<ChatStatus>(chatStatusKey, (s) => (s ? { ...s, app: { name, phase } } : s))
}

/**
 * Start a person's stopped chat app in the background while active (Home
 * is open), when chat.startOnHome is on. It never creates one: a person who
 * never chatted gets no app by opening Home.
 */
export function useStartChatInBackground(active: boolean) {
  const qc = useQueryClient()
  const status = useChatStatus().data
  const stopped = active && status?.enabled === true && status.startOnHome === true && status.app?.phase === 'Stopped'
  useEffect(() => {
    // A failure here shows nowhere: the first message starts the app again and says what went wrong.
    if (stopped) prepareChatApp(qc, { create: false }).catch(() => {})
  }, [stopped, qc])
}

/**
 * Make the chat app ready as the person moves to write, so the first message
 * waits less: on focus or typing in the composer. It creates the app when
 * they have none. Failures show when the message is sent.
 */
export function useWarmChatApp() {
  const qc = useQueryClient()
  // Once per composer: an app that will not start or cannot be created is not asked again on every key.
  const tried = useRef(false)
  return useCallback(() => {
    const s = qc.getQueryData<ChatStatus>(chatStatusKey)
    if (tried.current || !s?.enabled || s.app?.phase === 'Running' || (s.app && isSettling(s.app))) return
    tried.current = true
    prepareChatApp(qc, { create: true, maxAge: 5_000 }).catch(() => {})
  }, [qc])
}

export type ChatAppState =
  | { phase: 'idle' }
  /** Asking whether the app runs, before a message goes. */
  | { phase: 'checking' }
  | { phase: 'starting'; ws?: Workspace }
  | { phase: 'ready' }
  | { phase: 'failed'; message: string; ws?: Workspace }

/**
 * The person's chat app, made ready on demand: created when they have none,
 * started when it is stopped, then followed until it runs. `ensure` runs on
 * loading a conversation, which needs the app, and before each message,
 * since the app may have stopped since. Home may have started it already
 * (useStartChatInBackground), and the composer's focus (useWarmChatApp).
 */
export function useChatApp() {
  const qc = useQueryClient()
  const [state, setState] = useState<ChatAppState>({ phase: 'idle' })
  const [name, setName] = useState('')
  // useWorkspace polls while the app settles.
  const watched = useWorkspace(name, name !== '').data

  useEffect(() => {
    if (state.phase !== 'starting' || !watched || watched.name !== name) return
    if (watched.phase === 'Running') {
      setState({ phase: 'ready' })
      void qc.invalidateQueries({ queryKey: chatStatusKey })
    } else if (watched.phase === 'Failed') {
      setState({ phase: 'failed', message: 'Your chat app did not start. Open it in Apps to see why.', ws: watched })
    }
  }, [state.phase, watched, name, qc])

  /**
   * Makes the app ready. create false (a reloaded conversation) does not
   * create one: with none, there is no such conversation. maxAge is how old
   * the cached status may be: a message that follows a status just read does
   * not wait on another read. After a refusal it is 0 (the default), since
   * the cache said Running then too.
   */
  const ensure = useCallback(
    async ({ create, maxAge = 0 }: { create: boolean; maxAge?: number }) => {
      setState({ phase: 'checking' })
      // Not followed until the start answers: the app's cached state may still say Running.
      setName('')
      try {
        const r = await prepareChatApp(qc, { create, maxAge })
        if (r.result === 'off') setState({ phase: 'failed', message: 'Chat is not available to you.' })
        else if (r.result === 'none') setState({ phase: 'failed', message: 'There is no such conversation.' })
        else if (r.result === 'ready') setState({ phase: 'ready' })
        else {
          setState({ phase: 'starting' })
          setName(r.name)
        }
      } catch (err) {
        setState({ phase: 'failed', message: problemText(err) })
      }
    },
    [qc],
  )

  const ws = state.phase === 'starting' && watched?.name === name ? watched : undefined
  return { state: state.phase === 'starting' ? { phase: 'starting' as const, ws } : state, ensure }
}

export const conversationsKey = ['chat', 'conversations'] as const

// Ids of conversations started in this tab that pi has not saved yet: the
// first message waits for the chat app, and pi saves the session as it
// replies. A list read again keeps them first until the chat app lists them
// itself. They are kept by id, not by object: the cache's structural sharing
// copies an entry put where another conversation was, so the object in the
// cache is not the one noteStarted made.
const unsaved = new Set<string>()

/** List a conversation just started, at once, before pi saves it. */
export function noteStarted(qc: QueryClient, id: string, title: string) {
  const now = new Date().toISOString()
  const c: ChatConversation = { id, title, createdAt: now, updatedAt: now }
  unsaved.add(id)
  qc.setQueryData<ChatConversation[]>(conversationsKey, (list) => [c, ...(list ?? []).filter((x) => x.id !== id)])
}

/** The person's saved conversations, the most recent first. Their chat app must run to list them. */
export function useChatConversations(enabled: boolean) {
  const qc = useQueryClient()
  return useQuery({
    queryKey: conversationsKey,
    enabled,
    retry: false,
    queryFn: async () => {
      const saved = (await listChatConversations({ throwOnError: true })).data.items ?? []
      for (const c of saved) unsaved.delete(c.id)
      const pending = (qc.getQueryData<ChatConversation[]>(conversationsKey) ?? []).filter((c) => unsaved.has(c.id))
      return [...pending, ...saved]
    },
  })
}

/**
 * A conversation's title as the sidebar lists it, or undefined while the
 * list does not have it. It reads the list the sidebar keeps and asks for
 * nothing itself.
 */
export function useListedTitle(id: string): string | undefined {
  const list = useQuery<ChatConversation[]>({ queryKey: conversationsKey, enabled: false }).data
  return list?.find((c) => c.id === id)?.title || undefined
}

/** Delete a conversation for good. It leaves the list at once; pi refuses while it is replying in it. */
export function useDeleteConversation() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => {
      await deleteChatConversation({ path: { id }, throwOnError: true })
    },
    onSuccess: (_, id) => {
      unsaved.delete(id)
      qc.setQueryData<{ id: string }[]>(conversationsKey, (list) => list?.filter((c) => c.id !== id))
      void qc.invalidateQueries({ queryKey: conversationsKey })
    },
  })
}

/** The reasons of the chat problems the UI acts on (the gateway's message codes). */
export const Reason = {
  NotRunning: 'ChatNotRunning',
  NoApp: 'ChatNoApp',
  Busy: 'ChatBusy',
} as const

/**
 * A chat problem's reason, from a failed API call (ApiError) or a failed
 * send in useChat (the AI SDK's error, which carries the response body).
 */
export function reasonOf(err: unknown): string | undefined {
  if (err instanceof ApiError) return err.body.reason
  const body = (err as { responseBody?: unknown } | null)?.responseBody
  if (typeof body !== 'string') return undefined
  try {
    return (JSON.parse(body) as { reason?: string }).reason
  } catch {
    return undefined
  }
}

export const modelLimitKey = ['ai', 'limit'] as const

/**
 * The person's AI spending limit, asked when a reply fails: the model's
 * refusal reaches chat as pi's words, so the limit route is what says whether
 * the person is over. Pass the failure (a new one asks again) or nothing.
 * While checking, the caller shows neither the notice nor the bare error.
 * Where limits are off (shared mode) it is asked once.
 */
export function useModelLimit(failed: unknown): { limit: AiLimit | undefined; checking: boolean } {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: modelLimitKey, queryFn: async () => (await getAiLimit({ throwOnError: true })).data, enabled: false, retry: false })
  const { refetch } = q
  const [checked, setChecked] = useState<unknown>(undefined)
  useEffect(() => {
    if (!failed) return
    if (qc.getQueryData<AiLimit>(modelLimitKey)?.enabled === false) {
      setChecked(failed)
      return
    }
    let live = true
    void refetch({ cancelRefetch: false }).finally(() => {
      if (live) setChecked(failed)
    })
    return () => {
      live = false
    }
  }, [failed, qc, refetch])
  // A check that failed says nothing: the reply's own error is shown.
  return { limit: q.isError ? undefined : q.data, checking: !!failed && checked !== failed }
}
