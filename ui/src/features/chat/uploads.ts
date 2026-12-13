// Files going with the next message: uploads from the person's computer,
// saved in their home folder as they are added, and files picked from the
// home folder. A message names each by its path there (the gateway lists
// them after the text), so pi opens them with its own tools and a large file
// never fills the prompt.
import type { FileUIPart, UIMessage } from 'ai'
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, problemText } from '../../lib/http'

/** The most files one message may name (the gateway's MaxFiles). */
export const MAX_FILES = 10

/** How many times an upload is tried again while the home folder starts (503 with Retry-After). */
const STARTING_TRIES = 10

/** A file of the home folder that goes with a message. */
export interface SentFile {
  /** Its path in the home folder. */
  path: string
  /** Its name, as shown. */
  name: string
}

/** A file in the composer. */
export interface ComposerFile {
  key: string
  name: string
  /** Its path in the home folder, once it is there. */
  path?: string
  /** An upload from the computer, or a file picked from the home folder. */
  source: 'upload' | 'home'
  state: 'uploading' | 'done' | 'failed'
  /** 0 to 1, while it uploads. */
  progress: number
  /** Why it failed, in the gateway's words. */
  error?: string
}

interface Uploaded {
  path: string
  name: string
  size: number
}

/**
 * Sends file to conversation's uploads, telling onProgress how much of it
 * has gone (0 to 1). XMLHttpRequest, not fetch: fetch says nothing of an
 * upload's progress.
 */
export function uploadFile(conversation: string, file: File, onProgress: (done: number) => void, signal: AbortSignal): Promise<Uploaded> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('PUT', `/api/chat/conversations/${conversation}/uploads?name=${encodeURIComponent(file.name)}`)
    xhr.setRequestHeader('X-Javo-Request', '1')
    xhr.setRequestHeader('Content-Type', 'application/octet-stream')
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && e.total > 0) onProgress(e.loaded / e.total)
    }
    xhr.onload = () => {
      let body: unknown = {}
      try {
        body = JSON.parse(xhr.responseText)
      } catch {
        // A proxy's page, not the gateway's answer.
      }
      if (xhr.status >= 200 && xhr.status < 300) resolve(body as Uploaded)
      else reject(new ApiError(xhr.status, body, new Headers({ 'Retry-After': xhr.getResponseHeader('Retry-After') ?? '' })))
    }
    xhr.onerror = () => reject(new ApiError(0, {}))
    xhr.onabort = () => reject(new DOMException('The upload was stopped.', 'AbortError'))
    signal.addEventListener('abort', () => xhr.abort(), { once: true })
    xhr.send(file)
  })
}

/** Waits seconds, or until signal aborts. */
function pause(seconds: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const t = setTimeout(resolve, seconds * 1000)
    signal.addEventListener('abort', () => (clearTimeout(t), resolve()), { once: true })
  })
}

/** The folder a file is in, as shown under its name. */
export function folderOf(path: string): string {
  if (/^chat-uploads\/[^/]+\/[^/]+$/.test(path)) return 'Uploaded'
  return path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : 'Home folder'
}

/** A file of the home folder as a message part, as the gateway sends it back with a saved message. */
export function filePart(f: SentFile): FileUIPart {
  return { type: 'file', mediaType: 'application/octet-stream', filename: f.name, url: `/api/files/raw?path=${encodeURIComponent(f.path)}` }
}

/** The path of a file part that names a file of the home folder; undefined for any other. */
export function pathOf(p: UIMessage['parts'][number]): string | undefined {
  if (p.type !== 'file' || !p.url.startsWith('/api/files/raw?')) return undefined
  return new URLSearchParams(p.url.slice('/api/files/raw?'.length)).get('path') ?? undefined
}

/** The paths of a message's files. */
export function pathsOf(m: UIMessage | undefined): string[] {
  return (m?.parts ?? []).flatMap((p) => pathOf(p) ?? [])
}

let next = 0

/**
 * The composer's files for conversation: uploads start as they are added,
 * and each says how far it is, or why it failed with a way to try again.
 * notice says why files were not added (more than MAX_FILES). The files
 * are the conversation's: a change of conversation empties them.
 */
export function useComposerFiles(conversation: string) {
  const [files, setFiles] = useState<ComposerFile[]>([])
  const [notice, setNotice] = useState<string>()
  // What each upload needs to start again or stop: its file and its abort.
  const own = useRef(new Map<string, { file: File; stop?: AbortController }>())
  const count = useRef(0)
  count.current = files.length
  const conv = useRef(conversation)
  conv.current = conversation

  const patch = useCallback((key: string, change: Partial<ComposerFile>) => setFiles((fs) => fs.map((f) => (f.key === key ? { ...f, ...change } : f))), [])

  const start = useCallback(
    (key: string) => {
      const mine = own.current.get(key)
      if (!mine) return
      const stop = new AbortController()
      mine.stop = stop
      patch(key, { state: 'uploading', progress: 0, error: undefined })
      void (async () => {
        for (let tries = 1; ; tries++) {
          try {
            const got = await uploadFile(conv.current, mine.file, (progress) => patch(key, { progress }), stop.signal)
            patch(key, { state: 'done', progress: 1, path: got.path, name: got.name })
            return
          } catch (err) {
            if (stop.signal.aborted) return
            if (err instanceof ApiError && err.status === 503 && err.retryAfter && tries < STARTING_TRIES) {
              await pause(err.retryAfter, stop.signal)
              if (stop.signal.aborted) return
              continue
            }
            patch(key, { state: 'failed', error: problemText(err) })
            return
          }
        }
      })()
    },
    [patch],
  )

  /** Uploads files from the computer, as many as fit. */
  const addFiles = useCallback(
    (incoming: File[] | FileList) => {
      const list = Array.from(incoming)
      const room = Math.max(0, MAX_FILES - count.current)
      setNotice(list.length > room ? `Send at most ${MAX_FILES} files with one message.` : undefined)
      const added: ComposerFile[] = list.slice(0, room).map((file) => {
        const key = `upload-${++next}`
        own.current.set(key, { file })
        return { key, name: file.name, source: 'upload', state: 'uploading', progress: 0 }
      })
      count.current += added.length
      if (added.length === 0) return
      setFiles((fs) => [...fs, ...added])
      for (const f of added) start(f.key)
    },
    [start],
  )

  /** Adds a file of the home folder, by its path; once only. */
  const addHome = useCallback((path: string) => {
    setFiles((fs) => {
      if (fs.some((f) => f.path === path)) return fs
      if (fs.length >= MAX_FILES) {
        setNotice(`Send at most ${MAX_FILES} files with one message.`)
        return fs
      }
      return [...fs, { key: `home-${++next}`, name: path.split('/').pop() || path, path, source: 'home', state: 'done', progress: 1 }]
    })
  }, [])

  /** Takes a file back; an upload still going is stopped. */
  const remove = useCallback((key: string) => {
    own.current.get(key)?.stop?.abort()
    own.current.delete(key)
    setNotice(undefined)
    setFiles((fs) => fs.filter((f) => f.key !== key))
  }, [])

  /** Empties the composer once its message went. */
  const clear = useCallback(() => {
    own.current.clear()
    setNotice(undefined)
    setFiles([])
  }, [])

  // Another conversation starts with no files: these are in this one's
  // folder, which goes when it is deleted. Uploads still going are stopped.
  const shown = useRef(conversation)
  useEffect(() => {
    if (shown.current === conversation) return
    shown.current = conversation
    for (const m of own.current.values()) m.stop?.abort()
    clear()
  }, [conversation, clear])

  // Uploads still going when the page goes are stopped.
  useEffect(() => {
    const mine = own.current
    return () => {
      for (const m of mine.values()) m.stop?.abort()
    }
  }, [])

  const sent: SentFile[] = files.flatMap((f) => (f.state === 'done' && f.path ? [{ path: f.path, name: f.name }] : []))
  return {
    files,
    notice,
    /** Some file is still uploading: Send waits. */
    uploading: files.some((f) => f.state === 'uploading'),
    /** Some upload failed: it must be tried again or removed before Send. */
    failed: files.some((f) => f.state === 'failed'),
    sent,
    addFiles,
    addHome,
    remove,
    retry: start,
    clear,
  }
}

export type ComposerFiles = ReturnType<typeof useComposerFiles>
