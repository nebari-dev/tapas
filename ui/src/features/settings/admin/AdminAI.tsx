import { useId, useState, type FormEvent } from 'react'
import type { AiSettings } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { Select } from '../../../components/Select'
import { fieldErrors, problemText } from '../../../lib/http'
import { keyNeededAgain, onAnotherServer } from '../../ai/ai'
import { addressOf, AI_PROVIDERS, providerAt } from './aiProviders'
import { useAISettings, useIsAdmin, useResetAISettings, useSaveAISettings, type AISettingsView } from './queries'

const CUSTOM = 'custom'

const FORM_FIELDS = new Set(['baseURL', 'model', 'apiKey'])

/** What the key in force is, in a line under the key field. */
function keyHint(s: AiSettings, baseURL: string): string {
  if (s.keyStored && onAnotherServer(baseURL, addressOf(s.provider, s.baseURL))) return keyNeededAgain(s.keyLast4)
  if (s.keyStored) return `Stored encrypted, ending in ${s.keyLast4 || '****'}. Leave empty to keep it.`
  if (s.keyFrom === 'config') return "The platform config's key is used. It is sent only to the provider and address set there."
  return 'No key is sent. Paste one to store it encrypted; only its last four characters are shown again.'
}

function where(s: AiSettings): string {
  const address = addressOf(s.provider, s.baseURL)
  const what = [providerAt(address)?.label ?? address, s.model].filter(Boolean).join(', ')
  return s.overridden ? `Set here: ${what}.` : `From the platform config: ${what}.`
}

/** The form, started from the settings in force; remade after each save (key), so it shows what was stored. */
function AIForm({ s }: { s: AiSettings }) {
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

  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({ ...fields, ...(apiKey ? { apiKey } : {}) }, { onSuccess: () => setApiKey('') })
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
 * The form in person mode: the model alone. Every call is made with the
 * asking person's own sign-in, so there is no key to keep, and the server
 * refuses a change of provider, address or key.
 */
function PersonModelForm({ s }: { s: AISettingsView }) {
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
  if (q.isError) return <Banner tone="err" title={problemText(q.error)} />
  if (!q.data) return <div className="muted">Loading</div>
  const s = q.data
  return (
    <section className="section" aria-label="AI">
      {!s.enabled ? (
        <p className="sub">
          AI is turned off for this platform. To turn it on, set <code>ai.enabled: true</code> in the Helm values and upgrade. Then you can
          choose the model and key here.
        </p>
      ) : s.identity === 'person' ? (
        <>
          <p className="sub">
            Identity: each person. Every AI call is made as the person who asked, with their own sign-in, so no key is kept here and the
            address comes from the platform config. {s.model ? (s.overridden ? `Model set here: ${s.model}.` : `Model from the platform config: ${s.model}.`) : ''}{' '}
            Only the model can be changed. Each change is on the audit log.
          </p>
          <div className="section-sm">
            <PersonModelForm key={s.updatedAt ?? 'config'} s={s} />
          </div>
        </>
      ) : (
        <>
          <p className="sub">
            {where(s)} Every AI feature and the coding agents use these at once. Each change is on the audit log, never the key.
          </p>
          <div className="section-sm">
            <AIForm key={`${s.updatedAt ?? 'config'}-${s.keyFrom}`} s={s} />
          </div>
        </>
      )}
    </section>
  )
}
