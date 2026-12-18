// Files going with the next message: uploads from the person's computer,
// saved in their home folder as they are added, and files picked from the
// home folder. A message names each by its path there (the gateway lists
// them after the text), so pi opens them with its own tools and a large file
// never fills the prompt.
import type { FileUIPart, UIMessage } from 'ai'
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, problemText } from '../../lib/http'

/** The most files one message may attach. The gateway's MaxFiles is twice this: each with the text read from it. */
export const MAX_FILES = 10

/** How many times an upload is tried again while the home folder starts (503 with Retry-After). */
const STARTING_TRIES = 10

/** The most images one message may show the model (the chat app's MaxImages). */
export const MAX_IMAGES = 4

/** The largest image the model may see (the chat app's MaxImageBytes). */
export const MAX_IMAGE_BYTES = 5 * 1024 * 1024

/** The images a model may see, by their name; the chat app checks the bytes. */
const IMAGE_TYPES: Record<string, string> = { png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', webp: 'image/webp' }

/** A file of the home folder that goes with a message. */
export interface SentFile {
  /** Its path in the home folder. */
  path: string
  /** Its name, as shown. */
  name: string
  /** Its size in bytes, when known. */
  size?: number
  /** The model sees it as an image, besides its path. */
  image?: boolean
  /** Where its text was saved, for a document the chat app read: pi gets this path too. */
  text?: string
}

/** The image type of a file by its name, or undefined when the model cannot see it. */
export function imageType(name: string): string | undefined {
  const ext = name.includes('.') ? name.slice(name.lastIndexOf('.') + 1).toLowerCase() : ''
  return IMAGE_TYPES[ext]
}

/**
 * Which of files the model sees as images: on a model that takes images
 * (vision), the first MAX_IMAGES images of at most MAX_IMAGE_BYTES. note
 * says which images go by path only, and why.
 */
export function withImages(files: SentFile[], vision: boolean, model = 'This model'): { files: SentFile[]; note?: string } {
  const images = files.filter((f) => imageType(f.name))
  if (images.length === 0) return { files }
  if (!vision) return { files, note: `${model} cannot see images. The chat can still open them as files.` }
  const large = images.filter((f) => f.size !== undefined && f.size > MAX_IMAGE_BYTES)
  const shown = new Set(images.filter((f) => !large.includes(f)).slice(0, MAX_IMAGES).map((f) => f.path))
  const notes: string[] = []
  if (large.length === 1) notes.push(`${large[0].name} is larger than 5 MiB, the most the model can see.`)
  if (large.length > 1) notes.push(`${large.length} images are larger than 5 MiB, the most the model can see.`)
  if (images.length - large.length > MAX_IMAGES) notes.push(`The model sees the first ${MAX_IMAGES} images; the chat can still open the others as files.`)
  else if (large.length > 0) notes.push(large.length > 1 ? 'The chat can still open them as files.' : 'The chat can still open it as a file.')
  return { files: files.map((f) => (shown.has(f.path) ? { ...f, image: true } : f)), note: notes.length > 0 ? notes.join(' ') : undefined }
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
  /** Its size in bytes, when known. */
  size?: number
  /** Why it failed, in the gateway's words. */
  error?: string
  /** Where the text of a document was saved. */
  text?: string
  /** What to know about the text of a document: why it was not read, or that it was cut. */
  textNote?: string
}

interface Uploaded {
  path: string
  name: string
  size: number
  text?: string
  textTruncated?: boolean
  textError?: string
}

/** What a composer file says of its text, from its upload's answer. */
function textNote(got: Uploaded): string | undefined {
  if (got.textError) return `The text of ${got.name} was not read. ${got.textError}`
  if (got.text && got.textTruncated) return `Only the first 4 MiB of the text of ${got.name} was saved.`
  return undefined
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

/** A file of the home folder as a message part, as the gateway sends it back with a saved message. One the model sees as an image says so in its metadata. */
export function filePart(f: SentFile): FileUIPart {
  return {
    type: 'file',
    mediaType: imageType(f.name) ?? 'application/octet-stream',
    filename: f.name,
    url: `/api/files/raw?path=${encodeURIComponent(f.path)}`,
    ...(f.image || f.text ? { providerMetadata: { tapas: { ...(f.image ? { image: true } : {}), ...(f.text ? { text: f.text } : {}) } } } : {}),
  }
}

/** The path of a file part that names a file of the home folder; undefined for any other. */
export function pathOf(p: UIMessage['parts'][number]): string | undefined {
  if (p.type !== 'file' || !p.url.startsWith('/api/files/raw?')) return undefined
  return new URLSearchParams(p.url.slice('/api/files/raw?'.length)).get('path') ?? undefined
}

/** The paths of a message's files, each followed by the path of its text when the chat app read one. */
export function pathsOf(m: UIMessage | undefined): string[] {
  return (m?.parts ?? []).flatMap((p) => {
    const path = pathOf(p)
    if (!path) return []
    const text = p.type === 'file' ? p.providerMetadata?.tapas?.text : undefined
    return typeof text === 'string' && text ? [path, text] : [path]
  })
}

/** The paths of a message's files the model sees as images (filePart). */
export function imagesOf(m: UIMessage | undefined): string[] {
  return (m?.parts ?? []).flatMap((p) => (p.type === 'file' && p.providerMetadata?.tapas?.image === true ? (pathOf(p) ?? []) : []))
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
            patch(key, { state: 'done', progress: 1, path: got.path, name: got.name, text: got.text, textNote: textNote(got) })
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
        return { key, name: file.name, source: 'upload', state: 'uploading', progress: 0, size: file.size }
      })
      count.current += added.length
      if (added.length === 0) return
      setFiles((fs) => [...fs, ...added])
      for (const f of added) start(f.key)
    },
    [start],
  )

  /** Adds a file of the home folder, by its path, with its size when known; once only. */
  const addHome = useCallback((path: string, size?: number) => {
    setFiles((fs) => {
      if (fs.some((f) => f.path === path)) return fs
      if (fs.length >= MAX_FILES) {
        setNotice(`Send at most ${MAX_FILES} files with one message.`)
        return fs
      }
      return [...fs, { key: `home-${++next}`, name: path.split('/').pop() || path, path, source: 'home', state: 'done', progress: 1, size }]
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

  const sent: SentFile[] = files.flatMap((f) =>
    f.state === 'done' && f.path ? [{ path: f.path, name: f.name, size: f.size, ...(f.text ? { text: f.text } : {}) }] : [],
  )
  return {
    files,
    notice,
    /** What to know about the text of the documents attached, if anything. */
    textNote: files.flatMap((f) => (f.state === 'done' && f.textNote ? [f.textNote] : [])).join(' ') || undefined,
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
