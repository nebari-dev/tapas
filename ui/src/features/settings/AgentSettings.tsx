import { useId, useState, type FormEvent, type ReactNode } from 'react'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { ModelLogo } from '../../components/ModelLogo'
import { Select } from '../../components/Select'
import { fieldErrors, problemText } from '../../lib/http'
import { keyNeededAgain, onAnotherServer, useAgentStatus, useDeleteAgentSettings, useSaveAgentSettings } from '../ai/ai'
import { setDefaultChatModel, useDefaultChatModel } from '../chat/model'
import { modelNames } from '../chat/modelNames'
import { SettingsPage } from './SettingsPage'

/** What model is in effect, in one line. The admin's model wins over a key of your own, so with one there is nothing to set. */
function inEffect(mode: string, model?: string): ReactNode {
  const mark = model ? <ModelLogo model={model} /> : null
  if (mode === 'platform') return <>{mark} {`${model || 'A model'}, set by your admin.`}</>
  if (mode === 'own') return <>{mark} {`${model || 'Your model'}, on your own key.`}</>
  return 'No model yet. Add your own OpenAI-compatible address, model and key below, or sign in inside the agent with /login.'
}

function keyHint(last4: string | undefined, moved: boolean): string {
  if (!last4) return 'Stored encrypted and never shown again; only your coding-agent apps get it.'
  if (moved) return keyNeededAgain(last4)
  return `Stored, ending in ${last4}. Leave empty to keep it.`
}

/** The model the person's new chats start on, where the admin allows more than one. */
function DefaultModel() {
  const { choices, model, platform } = useDefaultChatModel()
  const ids = { select: useId(), hint: useId() }
  if (choices.length === 0) return null
  const names = modelNames(choices)
  return (
    <Card className="pad tok-form">
      <div className="field tight">
        <label htmlFor={ids.select}>Default model</label>
        <Select id={ids.select} value={model} onValueChange={setDefaultChatModel} aria-describedby={ids.hint}>
          <option value="">{`Platform default (${names.get(platform ?? '') ?? platform})`}</option>
          {choices.map((m) => (
            <option key={m} value={m}>
              {names.get(m)}
            </option>
          ))}
        </Select>
        <span id={ids.hint} className="hint">
          New chats start on this model. Picking another one in a chat changes only that chat. Saved in this browser.
        </span>
      </div>
    </Card>
  )
}

/**
 * Settings, Model: which model the person's coding agents use, and their
 * own OpenAI-compatible model and key for when the admin set none up. With
 * the admin's models, the one new chats start on is picked here. The key
 * is write-only: only its last four characters come back.
 */
export function AgentSettings() {
  const status = useAgentStatus()
  // With models to pick from, Default model below names the admin's.
  const { choices } = useDefaultChatModel()
  const save = useSaveAgentSettings()
  const remove = useDeleteAgentSettings()
  const s = status.data
  const ids = { url: useId(), model: useId(), key: useId() }
  const [baseURL, setBaseURL] = useState('')
  const [model, setModel] = useState('')
  const [apiKey, setApiKey] = useState('')
  if (!s?.available) return null
  const errs = save.isError ? fieldErrors(save.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({ baseURL: baseURL.trim(), model: model.trim(), ...(apiKey ? { apiKey } : {}) }, { onSuccess: () => setApiKey('') })
  }
  return (
    <SettingsPage label="Model" intro={choices.length > 0 ? 'The model that answers in your chats. Your admin chooses which ones you can use.' : inEffect(s.mode, s.model)}>
      <DefaultModel />
      {s.mode !== 'platform' && (
        <Card className="pad tok-form">
          <form onSubmit={submit} noValidate aria-label="Your own agent model">
            {(errs.other.length > 0 || save.isError) && Object.keys(errs.fields).length === 0 && (
              <div className="field">
                <Banner tone="err" title={problemText(save.error)} />
              </div>
            )}
            <div className="field">
              <label htmlFor={ids.url}>API address</label>
              <input id={ids.url} className="input mono" value={baseURL} placeholder={s.baseURL || 'https://openrouter.ai/api/v1'} onChange={(e) => setBaseURL(e.target.value)} />
              {errs.fields.baseURL && <span className="hint err">{errs.fields.baseURL}</span>}
            </div>
            <div className="field">
              <label htmlFor={ids.model}>Model id</label>
              <input id={ids.model} className="input mono" value={model} placeholder={s.mode === 'own' ? s.model : 'anthropic/claude-sonnet-5.5'} onChange={(e) => setModel(e.target.value)} />
              {errs.fields.model && <span className="hint err">{errs.fields.model}</span>}
            </div>
            <div className="field">
              <label htmlFor={ids.key}>API key</label>
              <input id={ids.key} className="input mono" type="password" autoComplete="off" value={apiKey} onChange={(e) => setApiKey(e.target.value)} />
              <span className="hint">{keyHint(s.keyLast4, onAnotherServer(baseURL, s.baseURL ?? ''))}</span>
              {errs.fields.apiKey && <span className="hint err">{errs.fields.apiKey}</span>}
            </div>
            <div className="row">
              <Button type="submit" variant="primary" disabled={save.isPending}>
                Save
              </Button>
              {s.mode === 'own' && (
                <Button type="button" disabled={remove.isPending} onClick={() => remove.mutate()}>
                  Remove my key
                </Button>
              )}
            </div>
          </form>
        </Card>
      )}
    </SettingsPage>
  )
}
