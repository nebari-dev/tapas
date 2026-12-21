import { Bug, ImageUp, Lightbulb, X } from 'lucide-react'
import { useId, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import type { ChatConversation, GapChatPick, GapFileView, GapReport } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Segmented } from '../../components/Segmented'
import { fieldErrors, problemText } from '../../lib/http'
import { FIELDS, kindOf, type Kind } from './copy'
import { useChatConversations, useChatStatus } from '../chat/queries'
import { uploadGapFile, useGapStatus, useSendGapReport } from './queries'

const OFF = 'Reporting a gap is off on this platform.'
const TURN_ON = 'A platform admin turns it on with the chart value gapReports.enabled.'

function FieldError({ id, msg }: { id: string; msg?: string }) {
  return msg ? (
    <span id={id} className="errmsg">
      {msg}
    </span>
  ) : null
}

/** One text field of the form, with its hint and the server's words when it refused it. */
function TextField(props: { label: string; value: string; onChange: (v: string) => void; error?: string; hint?: string; rows?: number }) {
  const id = useId()
  const errId = useId()
  const { label, value, onChange, error, hint, rows } = props
  const Tag = rows ? 'textarea' : 'input'
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <Tag
        id={id}
        className={`input${error ? ' err' : ''}`}
        value={value}
        rows={rows}
        onChange={(e: { target: { value: string } }) => onChange(e.target.value)}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? errId : undefined}
      />
      {hint && <span className="hint">{hint}</span>}
      <FieldError id={errId} msg={error} />
    </div>
  )
}

/** Screenshots: each is uploaded when picked, and sent with the report by its id. */
function Screenshots({ files, onChange, error }: { files: GapFileView[]; onChange: (f: GapFileView[]) => void; error?: string }) {
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState('')
  const pick = async (picked: FileList | null) => {
    if (!picked?.length) return
    setBusy(true)
    setFailed('')
    const got: GapFileView[] = []
    try {
      for (const f of Array.from(picked)) got.push(await uploadGapFile(f))
    } catch (err) {
      setFailed(problemText(err))
    }
    onChange([...files, ...got])
    setBusy(false)
  }
  return (
    <div className="field">
      <label htmlFor={id}>Screenshots</label>
      <input
        ref={input}
        id={id}
        className="sr-only"
        type="file"
        accept="image/png,image/jpeg"
        multiple
        onChange={(e) => {
          const picked = e.target.files
          void pick(picked).then(() => {
            e.target.value = ''
          })
        }}
      />
      <div className="row">
        <Button icon={ImageUp} disabled={busy} onClick={() => input.current?.click()}>
          {busy ? 'Uploading...' : 'Add screenshots'}
        </Button>
      </div>
      <span className="hint">Optional: up to 5 PNG or JPEG pictures, each under 8 MB.</span>
      {files.length > 0 && (
        <ul className="gap-files">
          {files.map((f) => (
            <li key={f.id}>
              <span>{f.name}</span>
              <button type="button" className="icon-btn" aria-label={`Remove ${f.name}`} onClick={() => onChange(files.filter((x) => x.id !== f.id))}>
                <X size={14} aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      )}
      {(failed || error) && <span className="errmsg">{failed || error}</span>}
    </div>
  )
}

/** Chats to attach: the reply the form was opened from, and whole conversations ticked in the list. */
function Chats(props: {
  list: ChatConversation[]
  ticked: string[]
  onTick: (ticked: string[]) => void
  reply: string | null
  onDropReply: () => void
  tools: boolean
  onTools: (on: boolean) => void
  error?: string
}) {
  const { list, ticked, onTick, reply, onDropReply, tools, onTools, error } = props
  if (list.length === 0 && !reply) return null
  return (
    <fieldset className="field gap-chats">
      <legend>Chats</legend>
      <span className="hint">Optional: the team reads a copy of the messages you attach, as they are now, and nothing else of your chats.</span>
      {reply && (
        <ul className="gap-files">
          <li>
            <span>{`A reply from ${reply}`}</span>
            <button type="button" className="icon-btn" aria-label="Remove the reply" onClick={onDropReply}>
              <X size={14} aria-hidden="true" />
            </button>
          </li>
        </ul>
      )}
      {list.slice(0, 10).map((c) => (
        <label key={c.id} className="check">
          <input
            type="checkbox"
            checked={ticked.includes(c.id)}
            onChange={(e) => onTick(e.target.checked ? [...ticked, c.id] : ticked.filter((id) => id !== c.id))}
          />
          {c.title || 'Chat'}
        </label>
      ))}
      {(reply || ticked.length > 0) && (
        <label className="check">
          <input type="checkbox" checked={tools} onChange={(e) => onTools(e.target.checked)} />
          Also attach the commands the assistant ran and what they returned (they may show file contents or answers from your connected accounts)
        </label>
      )}
      {error && <span className="errmsg">{error}</span>}
    </fieldset>
  )
}

/** The Report a gap form: a bug or a feature request, sent to the team. /report?kind=feature opens on a feature request. */
export function ReportGap() {
  const [params] = useSearchParams()
  const status = useGapStatus()
  const send = useSendGapReport()
  const navigate = useNavigate()
  const [kind, setKind] = useState<Kind>(kindOf(params.get('kind')))
  const [title, setTitle] = useState('')
  const [text, setText] = useState<Record<string, string>>({})
  const [files, setFiles] = useState<GapFileView[]>([])
  // Chats: the reply the form was opened from (?chat=&message=), and whole conversations ticked.
  const chatOn = useChatStatus().data?.enabled === true
  const conversations = useChatConversations(chatOn).data ?? []
  const from = params.get('chat')
  const reply = params.get('message')
  const [replyOn, setReplyOn] = useState(!!(from && reply))
  const [ticked, setTicked] = useState<string[]>([])
  const [tools, setTools] = useState(false)
  const titleOf = (id: string) => conversations.find((c) => c.id === id)?.title || 'Chat'
  const chats: GapChatPick[] = [
    ...(replyOn && from && reply ? [{ conversation: from, title: titleOf(from), messages: [reply] }] : []),
    ...ticked.map((id) => ({ conversation: id, title: titleOf(id) })),
  ].map((p) => (tools ? { ...p, tools } : p))
  const errs = send.isError ? fieldErrors(send.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  const own = new Set(['kind', 'title', 'files', 'chats', ...FIELDS[kind].map((f) => f.name)])
  const other = [...errs.other, ...Object.entries(errs.fields).filter(([f]) => !own.has(f)).map(([, m]) => m)]

  const submit = (e: FormEvent) => {
    e.preventDefault()
    // An empty field is left out; the server names a required one that is.
    const filled = FIELDS[kind].map((f) => [f.name, (text[f.name] ?? '').trim()]).filter(([, v]) => v)
    const body: GapReport = { kind, title: title.trim(), ...Object.fromEntries(filled), ...(files.length ? { files: files.map((f) => f.id) } : {}), ...(chats.length ? { chats } : {}) }
    send.mutate(body, { onSuccess: (r) => r && navigate(`/reports/${encodeURIComponent(r.id)}`) })
  }

  return (
    <>
      <div className="section-head page-head">
        <h1 className="flush">Report a gap</h1>
        {status.data?.enabled && (
          <div className="right">
            <Link to="/reports" className="btn">
              Your reports
            </Link>
          </div>
        )}
      </div>
      <p className="sub">Tell the team about something that went wrong, or ask for something you need.</p>
      {status.data?.enabled && status.data.repository && (
        <div className="section">
          <Banner
            tone="info"
            title={`What you write in this form is filed as an issue in the GitHub repository ${status.data.repository}. Your screenshots, chats, name and email stay here, for the team only.`}
          />
        </div>
      )}
      {status.data?.enabled === false && (
        <div className="section">
          <Banner tone="info" title={OFF}>
            {TURN_ON}
          </Banner>
        </div>
      )}
      {status.data?.enabled && (
        <section className="section">
          <Card className="pad">
            <form onSubmit={submit} noValidate>
              {other.length > 0 && (
                <div className="field">
                  <Banner tone="err" title={other.join(' ')} />
                </div>
              )}
              <div className="field">
                <Segmented
                  label="Kind of report"
                  value={kind}
                  onChange={setKind}
                  options={[
                    { value: 'bug', label: 'Bug', icon: Bug },
                    { value: 'feature', label: 'Feature request', icon: Lightbulb },
                  ]}
                />
              </div>
              <TextField label="Title" value={title} onChange={setTitle} error={errs.fields.title} hint="One line the team will know it by." />
              {FIELDS[kind].map((f) => (
                <TextField
                  key={f.name}
                  label={f.label}
                  rows={4}
                  hint={f.hint}
                  value={text[f.name] ?? ''}
                  onChange={(v) => setText({ ...text, [f.name]: v })}
                  error={errs.fields[f.name]}
                />
              ))}
              <Screenshots files={files} onChange={setFiles} error={errs.fields.files} />
              <Chats
                list={conversations}
                ticked={ticked}
                onTick={setTicked}
                reply={replyOn && from && reply ? titleOf(from) : null}
                onDropReply={() => setReplyOn(false)}
                tools={tools}
                onTools={setTools}
                error={errs.fields.chats}
              />
              <div className="row">
                <Button type="submit" variant="primary" disabled={send.isPending}>
                  Send report
                </Button>
              </div>
            </form>
          </Card>
        </section>
      )}
    </>
  )
}
