import { Pencil, X } from 'lucide-react'
import { useId, useState, type FormEvent } from 'react'
import type { AiSettings } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { IconButton } from '../../../components/IconButton'
import { ModelLabel } from '../../../components/ModelLogo'
import { SearchSelect } from '../../../components/SearchSelect'
import { Select } from '../../../components/Select'
import { fieldErrors, problemText } from '../../../lib/http'
import { keyNeededAgain, onAnotherServer } from '../../ai/ai'
import { addressOf, AI_PROVIDERS, providerAt } from './aiProviders'
import {
  useAISettings,
  useIsAdmin,
  useProviderModels,
  useResetAIModels,
  useResetAISettings,
  useSaveAIModels,
  useSaveAISettings,
} from './queries'
import { SettingsPage } from '../SettingsPage'

const CUSTOM = 'custom'

const FORM_FIELDS = new Set(['baseURL', 'model', 'apiKey'])

/** What the key in force is, in a line under the key field. */
function keyHint(s: AiSettings, baseURL: string): string {
  if (s.keyStored && onAnotherServer(baseURL, addressOf(s.provider, s.baseURL))) return keyNeededAgain(s.keyLast4)
  if (s.keyStored) return `Stored encrypted, ending in ${s.keyLast4 || '****'}. Leave empty to keep it.`
  if (s.keyFrom === 'config') return "The platform config's key is used. It is sent only to the provider and address set there."
  return 'No key is sent. Paste one to store it encrypted; only its last four characters are shown again.'
}

/** The key in force, in a few words on the page. */
function keySummary(s: AiSettings): string {
  if (s.keyStored) return `Stored encrypted, ending in ${s.keyLast4 || '****'}`
  if (s.keyFrom === 'config') return "The platform config's key"
  return 'None'
}

function where(s: AiSettings): string {
  const address = addressOf(s.provider, s.baseURL)
  const what = [providerAt(address)?.label ?? address, s.model].filter(Boolean).join(', ')
  return s.overridden ? `Set here: ${what}.` : `From the platform config: ${what}.`
}

/** A model on the list, and whether it takes images as the admin says. */
interface Row {
  id: string
  images: boolean
}

/**
 * The models people pick among in the chat, which the coding agents use too:
 * the default first. The provider's list offers what to add and, where it
 * says, which take images; the admin says for any other. Saved here, they
 * replace the platform config's ai.agent lists, while the provider and key
 * stay as they are.
 */
function ChatModels({ s }: { s: AiSettings }) {
  const save = useSaveAIModels()
  const reset = useResetAIModels()
  const provider = useProviderModels(true)
  const ids = { typed: useId(), add: useId(), title: useId() }
  const [rows, setRows] = useState<Row[]>(() => (s.agent?.models ?? []).map((id) => ({ id, images: (s.agent?.imageModels ?? []).includes(id) })))
  const [typed, setTyped] = useState('')
  const known = new Map((provider.data?.models ?? []).map((m) => [m.id, m.images]))
  const says = (id: string): boolean | undefined => known.get(id) ?? undefined
  const sees = (r: Row) => says(r.id) ?? r.images
  const errs = save.isError ? fieldErrors(save.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  const problems = [...errs.other, ...Object.values(errs.fields)]

  const add = (id: string) => {
    const m = id.trim()
    if (!m || rows.some((r) => r.id === m)) return
    setRows((rs) => [...rs, { id: m, images: false }])
  }
  const makeDefault = (id: string) => setRows((rs) => [...rs.filter((r) => r.id === id), ...rs.filter((r) => r.id !== id)])
  const remove = (id: string) => setRows((rs) => rs.filter((r) => r.id !== id))
  const tick = (id: string, images: boolean) => setRows((rs) => rs.map((r) => (r.id === id ? { ...r, images } : r)))
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const [first, ...more] = rows
    if (!first) return
    save.mutate({ model: first.id, models: more.map((r) => r.id), imageModels: rows.filter(sees).map((r) => r.id) })
  }
  const offered = (provider.data?.models ?? []).map((m) => m.id).filter((id) => !rows.some((r) => r.id === id))

  return (
    <Card className="pad" role="region" aria-labelledby={ids.title}>
      <h2 id={ids.title} className="card-h">
        Chat models
      </h2>
      <p className="sub card-sub">
        People pick among these in the chat, and the coding agents may use them; new conversations and agents start on the default. The
        chat sends a message&apos;s images only to a model that sees them. Agent apps use a change when they restart.{' '}
        <span className="models-where">
          {s.agent?.overridden ? 'Set here.' : 'Set in the platform config: ai.agent.models and ai.agent.imageModels.'}
        </span>
      </p>
      <form className="models-form" onSubmit={submit} noValidate aria-label="Chat models">
        <ul className="model-list" aria-label="Chat models">
          {rows.map((r, i) => {
            const word = says(r.id)
            return (
              <li key={r.id} data-model={r.id}>
                <input
                  type="radio"
                  name="default-model"
                  checked={i === 0}
                  onChange={() => makeDefault(r.id)}
                  aria-label={`Make ${r.id} the default`}
                />
                <span className="mono">
                  <ModelLabel model={r.id} />
                </span>
                {i === 0 && <span className="muted small">Default</span>}
                <span className="model-input small">
                  {word === undefined ? (
                    <label className="check">
                      <input type="checkbox" checked={r.images} onChange={(e) => tick(r.id, e.target.checked)} aria-label={`${r.id} sees images`} />
                      Sees images
                    </label>
                  ) : (
                    <span className="muted">{word ? 'Sees images' : 'Text only'}</span>
                  )}
                </span>
                <IconButton icon={X} label={`Remove ${r.id}`} onClick={() => remove(r.id)} disabled={rows.length === 1} />
              </li>
            )
          })}
        </ul>
        {provider.data?.error ? (
          <>
            <Banner tone="warn" title={provider.data.error} />
            <div className="field">
              <label htmlFor={ids.typed}>Model id to add</label>
              <div className="row">
                <input id={ids.typed} className="input mono" value={typed} onChange={(e) => setTyped(e.target.value)} spellCheck={false} />
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => {
                    add(typed)
                    setTyped('')
                  }}
                >
                  Add
                </Button>
              </div>
            </div>
          </>
        ) : (
          <SearchSelect id={ids.add} label="Add a model" options={offered} value="" onChange={add} />
        )}
        {problems.length > 0 && <Banner tone="err" title={problems.join(' ')} />}
        <div className="row">
          <Button type="submit" variant="primary" disabled={save.isPending || rows.length === 0}>
            Save models
          </Button>
          {s.agent?.overridden && (
            <Button type="button" variant="ghost" onClick={() => reset.mutate()} disabled={reset.isPending}>
              Use the platform config&apos;s models
            </Button>
          )}
        </div>
      </form>
    </Card>
  )
}

/**
 * The form, started from the settings in force; remade after each save (key), so it shows what was stored.
 * onDone is called once a save or a reset to the platform config went through; removing the key keeps it open.
 */
function AIForm({ s, onDone }: { s: AiSettings; onDone: () => void }) {
  const save = useSaveAISettings()
  const reset = useResetAISettings()
  const ids = { url: useId(), model: useId(), modelId: useId(), key: useId(), prov: useId() }
  const [baseURL, setBaseURL] = useState(() => addressOf(s.provider, s.baseURL))
  const [choice, setChoice] = useState(() => providerAt(baseURL)?.id ?? CUSTOM)
  const preset = AI_PROVIDERS.find((p) => p.id === choice)
  const [model, setModel] = useState(s.model ?? '')
  const [customModel, setCustomModel] = useState(() => !preset?.models.includes(model))
  const [apiKey, setApiKey] = useState('')
  const errs = save.isError ? fieldErrors(save.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  const other = [...errs.other, ...Object.entries(errs.fields).filter(([f]) => !FORM_FIELDS.has(f)).map(([, m]) => m)]
  const fields = { baseURL: baseURL.trim(), model: model.trim() }

  const pickProvider = (id: string) => {
    setChoice(id)
    const p = AI_PROVIDERS.find((x) => x.id === id)
    if (!p) return
    setBaseURL(p.baseURL)
    if (!customModel && !p.models.includes(model)) setModel(p.models[0])
  }
  const typeURL = (v: string) => {
    setBaseURL(v)
    setChoice(providerAt(v)?.id ?? CUSTOM)
  }
  const pickModel = (v: string) => {
    if (v === CUSTOM) {
      setCustomModel(true)
      return
    }
    setCustomModel(false)
    setModel(v)
  }
  const modelChoice = customModel || !preset?.models.includes(model) ? CUSTOM : model

  // A save remakes this form (key), and a mutation's own callbacks do not run
  // once its component is gone: the promise still settles. A failure shows
  // through save.isError.
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutateAsync({ ...fields, ...(apiKey ? { apiKey } : {}) }).then(onDone, () => {})
  }

  return (
    <div className="tok-form">
      <form onSubmit={submit} noValidate aria-label="AI settings">
        {(other.length > 0 || reset.isError) && (
          <div className="field">
            <Banner tone="err" title={reset.isError ? problemText(reset.error) : other.join(' ')} />
          </div>
        )}
        <div className="field">
          <label htmlFor={ids.prov}>Provider</label>
          <Select id={ids.prov} value={choice} onValueChange={pickProvider}>
            {AI_PROVIDERS.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label}
              </option>
            ))}
            <option value={CUSTOM}>Custom</option>
          </Select>
        </div>
        <div className="field">
          <label htmlFor={ids.url}>API address</label>
          <input
            id={ids.url}
            className="input mono"
            value={baseURL}
            placeholder="https://llm.example.com/v1"
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => typeURL(e.target.value)}
            aria-invalid={errs.fields.baseURL ? true : undefined}
          />
          <span className="hint">The https address of an OpenAI-compatible API. Pick a provider to fill it, or type any.</span>
          {errs.fields.baseURL && <span className="hint err">{errs.fields.baseURL}</span>}
        </div>
        {preset && (
          <div className="field">
            <label htmlFor={ids.model}>Model</label>
            <Select id={ids.model} value={modelChoice} onValueChange={pickModel}>
              {preset.models.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
              <option value={CUSTOM}>Custom</option>
            </Select>
            {modelChoice !== CUSTOM && errs.fields.model && <span className="hint err">{errs.fields.model}</span>}
          </div>
        )}
        {modelChoice === CUSTOM && (
          <div className="field">
            <label htmlFor={ids.modelId}>Model id</label>
            <input
              id={ids.modelId}
              className="input mono"
              value={model}
              maxLength={200}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setModel(e.target.value)}
              aria-invalid={errs.fields.model ? true : undefined}
            />
            {errs.fields.model && <span className="hint err">{errs.fields.model}</span>}
          </div>
        )}
        <div className="field">
          <label htmlFor={ids.key}>API key</label>
          <input
            id={ids.key}
            className="input mono"
            type="password"
            autoComplete="off"
            value={apiKey}
            maxLength={4096}
            onChange={(e) => setApiKey(e.target.value)}
            aria-invalid={errs.fields.apiKey ? true : undefined}
          />
          <span className="hint">{keyHint(s, baseURL)}</span>
          {errs.fields.apiKey && <span className="hint err">{errs.fields.apiKey}</span>}
        </div>
        <div className="row">
          <Button type="submit" variant="primary" disabled={save.isPending || !model.trim() || !baseURL.trim()}>
            Save
          </Button>
          {s.keyStored && (
            <Button type="button" disabled={save.isPending} onClick={() => save.mutate({ ...fields, removeKey: true }, { onSuccess: () => setApiKey('') })}>
              Remove key
            </Button>
          )}
          {s.overridden && (
            <Button type="button" variant="ghost" disabled={reset.isPending} onClick={() => reset.mutateAsync().then(onDone, () => {})}>
              Use the platform config
            </Button>
          )}
          <DialogClose render={<Button type="button" variant="ghost" />}>Cancel</DialogClose>
        </div>
      </form>
    </div>
  )
}

/**
 * The provider in force, on the page, and the button that opens its form in
 * a dialog: an admin sets it once and seldom changes it.
 */
function ProviderCard({ s }: { s: AiSettings }) {
  const [open, setOpen] = useState(false)
  const address = addressOf(s.provider, s.baseURL)
  const titleId = useId()
  return (
    <Card className="pad" role="region" aria-labelledby={titleId}>
      <div className="row provider-head">
        <h2 id={titleId} className="card-h">
          AI provider
        </h2>
        <Button icon={Pencil} onClick={() => setOpen(true)}>
          Change provider
        </Button>
      </div>
      <dl className="kv">
        <dt>Provider</dt>
        <dd>{providerAt(address)?.label ?? 'Custom'}</dd>
        <dt>API address</dt>
        <dd className="mono">{address || 'None'}</dd>
        <dt>Model</dt>
        <dd className="mono">{s.model ? <ModelLabel model={s.model} /> : 'None'}</dd>
        <dt>API key</dt>
        <dd>{keySummary(s)}</dd>
      </dl>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="provider-dialog">
          <DialogTitle className="provider-dialog-title">AI provider</DialogTitle>
          <DialogDescription className="sub">Every AI feature and the coding agents use this at once.</DialogDescription>
          <AIForm key={`${s.updatedAt ?? 'config'}-${s.keyFrom}`} s={s} onDone={() => setOpen(false)} />
        </DialogContent>
      </Dialog>
    </Card>
  )
}

/**
 * The form in person mode: the model alone. Every call is made with the
 * asking person's own sign-in, so there is no key to keep, and the server
 * refuses a change of provider, address or key.
 */
function PersonModelForm({ s }: { s: AiSettings }) {
  const save = useSaveAISettings()
  const reset = useResetAISettings()
  const id = useId()
  const [model, setModel] = useState(s.model ?? '')
  const errs = save.isError ? fieldErrors(save.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  const other = [...errs.other, ...Object.entries(errs.fields).filter(([f]) => f !== 'model').map(([, m]) => m)]
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({ model: model.trim() })
  }
  return (
    <Card className="pad tok-form">
      <form onSubmit={submit} noValidate aria-label="AI settings">
        {(other.length > 0 || reset.isError) && (
          <div className="field">
            <Banner tone="err" title={reset.isError ? problemText(reset.error) : other.join(' ')} />
          </div>
        )}
        <div className="field">
          <label htmlFor={id}>Model id</label>
          <input
            id={id}
            className="input mono"
            value={model}
            maxLength={200}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setModel(e.target.value)}
            aria-invalid={errs.fields.model ? true : undefined}
          />
          <span className="hint">
            The model AI features and new chats start with, exactly as the model gateway names it. A person whose groups do not allow it gets
            the first model they are allowed.
          </span>
          {errs.fields.model && <span className="hint err">{errs.fields.model}</span>}
        </div>
        <div className="row">
          <Button type="submit" variant="primary" disabled={save.isPending || !model.trim()}>
            Save
          </Button>
          {s.overridden && (
            <Button type="button" variant="ghost" disabled={reset.isPending} onClick={() => reset.mutate()}>
              Use the platform config
            </Button>
          )}
        </div>
      </form>
    </Card>
  )
}

/**
 * Settings, AI (platform admins): the OpenAI-compatible address, model and key every
 * AI feature and the coding agents use, in place of the platform config's.
 * A change applies at once. The key is write-only. In person mode (ai.identity:
 * person) it shows whose identity calls are made under, and only the model.
 */
export function AdminAI() {
  const admin = useIsAdmin()
  const q = useAISettings(admin)
  if (!admin) return null
  if (q.isError)
    return (
      <SettingsPage label="Models" title="Models" part="ai">
        <Banner tone="err" title={problemText(q.error)} />
      </SettingsPage>
    )
  if (!q.data)
    return (
      <SettingsPage label="Models" title="Models" part="ai">
        <div className="muted">Loading</div>
      </SettingsPage>
    )
  const s = q.data
  if (!s.enabled)
    return (
      <SettingsPage
        label="AI"
        intro={
          <>
            AI is turned off for this platform. To turn it on, set <code>ai.enabled: true</code> in the Helm values and upgrade. Then you can
            choose the model and key here.
          </>
        }
      />
    )
  if (s.identity === 'person')
    return (
      <SettingsPage
        label="Models"
        title="Models"
        part="ai"
        intro={`Identity: each person. Every AI call is made as the person who asked, with their own sign-in, so no key is kept here and the address comes from the platform config. ${s.model ? (s.overridden ? `Model set here: ${s.model}. ` : `Model from the platform config: ${s.model}. `) : ''}Only the model can be changed. Each change is on the audit log.`}
      >
        <PersonModelForm key={s.updatedAt ?? 'config'} s={s} />
      </SettingsPage>
    )
  return (
    <SettingsPage label="Models" title="Models" part="ai" intro={`${where(s)} Every AI feature and the coding agents use these at once. Each change is on the audit log, never the key.`}>
      <ProviderCard s={s} />
      {(s.agent?.models?.length ?? 0) > 0 && <ChatModels key={`${s.agent?.updatedAt ?? 'config'}-${s.agent?.models?.join(',')}`} s={s} />}
    </SettingsPage>
  )
}
