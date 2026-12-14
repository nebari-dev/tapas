// XMLHttpRequest does not go through fetch, so neither mockApi (tests) nor
// the mock UI (pnpm mock) can answer it. FakeXHR sends each request with
// fetch instead, and reports half of the body sent before the answer and
// all of it once it comes.
type Listener = ((e: ProgressEvent) => void) | null

export class FakeXHR {
  static installed: typeof XMLHttpRequest | undefined

  /** Replaces XMLHttpRequest until restore. */
  static install() {
    FakeXHR.installed = globalThis.XMLHttpRequest
    globalThis.XMLHttpRequest = FakeXHR as unknown as typeof XMLHttpRequest
  }

  static restore() {
    if (FakeXHR.installed) globalThis.XMLHttpRequest = FakeXHR.installed
  }

  upload: { onprogress: Listener } = { onprogress: null }
  onload: (() => void) | null = null
  onerror: (() => void) | null = null
  onabort: (() => void) | null = null
  status = 0
  responseText = ''
  private method = 'GET'
  private url = ''
  private headers: Record<string, string> = {}
  private answer?: Headers
  private aborted = false

  open(method: string, url: string) {
    this.method = method
    this.url = url
  }

  setRequestHeader(name: string, value: string) {
    this.headers[name] = value
  }

  getResponseHeader(name: string): string | null {
    return this.answer?.get(name) ?? null
  }

  abort() {
    this.aborted = true
    this.onabort?.()
  }

  send(body?: Blob) {
    const size = body?.size ?? 0
    const progress = (loaded: number) => this.upload.onprogress?.({ lengthComputable: true, loaded, total: size } as ProgressEvent)
    void (async () => {
      progress(size / 2)
      let resp: Response
      try {
        resp = await fetch(new Request(new URL(this.url, window.location.origin), { method: this.method, headers: this.headers, body: body ? await body.text() : undefined }))
      } catch {
        if (!this.aborted) this.onerror?.()
        return
      }
      if (this.aborted) return
      progress(size)
      this.status = resp.status
      this.answer = resp.headers
      this.responseText = await resp.text()
      this.onload?.()
    })()
  }
}
