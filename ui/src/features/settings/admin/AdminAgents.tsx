import { Ban, Undo2 } from 'lucide-react'
import { useId, useState, type FormEvent } from 'react'
import type { DirectoryPerson } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { Confirm } from '../../../components/Confirm'
import { Switch } from '../../../components/Switch'
import { problemText } from '../../../lib/http'
import { useAgentAccess, useDirectory } from '../../../lib/queries'
import { agentSince } from '../AgentAccess'
import { useAgentAccessOf, useAgentSettings, useAllowAgentAccessFor, useIsAdmin, useRevokeAgentAccessFor, useSetAgentSettings } from './queries'
import { SettingsPage, SettingsSection } from '../SettingsPage'

// The directory search answers an empty list, without searching, for text shorter than this.
// It duplicates store.MinSearchLen (internal/store/people.go), so keep the two the same.
const MIN_SEARCH = 3

/** A person's agent access: their state, and the one action that applies. The routes take the identity name. */
function PersonAccess({ person, all }: { person: DirectoryPerson; all: boolean }) {
  const noun = all ? 'AI access' : 'agent access'
  const state = useAgentAccessOf(person.id)
  const revoke = useRevokeAgentAccessFor()
  const allow = useAllowAgentAccessFor()
  const [asking, setAsking] = useState(false)
  const [done, setDone] = useState('')
  const who = person.displayName || person.id
  if (state.isError) return <Banner tone="err" title={problemText(state.error)} />
  if (!state.data) return <div className="muted">Loading</div>
  const s = state.data
  return (
    <div className="field fit tight">
      <p className="tight">
        {`${who}: ${s.blocked ? 'blocked by an admin' : s.active ? `${all ? 'AI can' : 'can'} act since ${s.since ? agentSince(s.since) : 'their last sign-in'}` : 'no token stored'}.`}
      </p>
      {s.blocked ? (
        <Button
          icon={Undo2}
          disabled={allow.isPending}
          onClick={() => allow.mutate(person.id, { onSuccess: () => setDone(`${who} gets ${noun} back at their next sign-in.`) })}
        >
          {`Allow ${noun} again`}
        </Button>
      ) : (
        <Button icon={Ban} onClick={() => setAsking(true)}>
          {`Revoke ${noun}`}
        </Button>
      )}
      {allow.isError && <span className="errmsg">{problemText(allow.error)}</span>}
      {done && <span className="hint">{done}</span>}
      {asking && (
        <Confirm
          title={`Revoke ${noun} for ${who}?`}
          body={
            all
              ? "All AI made as them, including coding agents, chat, apps, scheduled jobs and the platform's AI features, stops now, and it stays off until you allow it again."
              : 'Their agents stop acting for them now, and it stays off until you allow it again.'
          }
          details="This also ends the session they signed in with, so they are signed out and sign in again."
          confirm="Revoke"
          icon={Ban}
          danger
          busy={revoke.isPending}
          error={revoke.isError ? revoke.error : undefined}
          onConfirm={() =>
            revoke.mutate(person.id, {
              onSuccess: () => {
                setAsking(false)
                setDone(`${all ? 'AI access' : 'Agent access'} revoked for ${who}. It stays off until you allow it again.`)
              },
            })
          }
          onCancel={() => setAsking(false)}
        />
      )}
    </div>
  )
}

/** Look a person up by username, email or name, then show their agent access. */
function AgentAccessForm({ all }: { all: boolean }) {
  const id = useId()
  const [text, setText] = useState('')
  const [term, setTerm] = useState('')
  const [chosen, setChosen] = useState<DirectoryPerson | null>(null)
  const dir = useDirectory(term)
  const people = dir.data?.people ?? []
  const person = chosen ?? (people.length === 1 ? people[0] : null)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setChosen(null)
    setTerm(text.trim())
  }
  return (
    <Card className="pad">
      <form onSubmit={submit} noValidate aria-label={all ? 'AI access for a person' : 'Agent access for a person'}>
        <div className="field fit tight">
          <label htmlFor={id}>Person</label>
          <input id={id} className="input" value={text} placeholder="Username, email or name" onChange={(e) => setText(e.target.value)} />
          <span className="hint">
            {all ? 'Revoking turns off all AI for them' : 'Revoking turns agent access off for them'} and ends their session at the identity
            provider, so they are signed out. It stays off until you allow it again.
          </span>
        </div>
        <div className="row">
          <Button type="submit" disabled={text.trim() === ''}>
            Look up
          </Button>
        </div>
      </form>
      {term !== '' && dir.isError && <Banner tone="err" title={problemText(dir.error)} />}
      {term !== '' && term.length < MIN_SEARCH && <p className="tight muted">Type at least {MIN_SEARCH} characters</p>}
      {term.length >= MIN_SEARCH && dir.isSuccess && people.length === 0 && <p className="tight muted">{`No one matches “${term}”. Try a username, email or name.`}</p>}
      {!chosen && people.length > 1 && (
        <div className="field fit tight" role="group" aria-label="Matching people">
          <p className="tight">Several people match. Pick one.</p>
          {people.map((p) => (
            <Button key={p.id} onClick={() => setChosen(p)}>
              {`${p.displayName || p.id} (${p.email || p.id})`}
            </Button>
          ))}
        </div>
      )}
      {person && <PersonAccess key={person.id} person={person} all={all} />}
    </Card>
  )
}

/**
 * Settings, Agents (platform admins): whether owners may let their coding
 * agents act without asking. Off, no one can turn it on and every agent that
 * acts without asking asks again at once.
 */
export function AdminAgents() {
  const admin = useIsAdmin()
  const q = useAgentSettings(admin)
  const set = useSetAgentSettings()
  const access = useAgentAccess()
  if (!admin) return null
  const intro =
    'An owner can let their coding agent act as them without asking, for up to 24 hours. Then a web page, file or package that tricks the agent can act as its owner.'
  if (q.isError)
    return (
      <SettingsPage label="Agents" title="Agents" part="trust" intro={intro}>
        <Banner tone="err" title={problemText(q.error)} />
      </SettingsPage>
    )
  if (!q.data)
    return (
      <SettingsPage label="Agents" title="Agents" part="trust" intro={intro}>
        <div className="muted">Loading</div>
      </SettingsPage>
    )
  const s = q.data
  return (
    <SettingsPage label="Agents" title="Agents" part="trust" intro={intro}>
      <Card className="pad">
          {s.configAllows ? (
            <div className="field fit tight">
              <Switch label="Owners may let their agents act without asking" checked={s.allowTrusted} onChange={(on) => set.mutate(on)} />
              <span className="hint">
                {s.allowTrusted
                  ? 'Turning this off makes every agent ask again at once.'
                  : 'No one can turn it on. Agents propose changes and their owners approve them.'}
              </span>
              {set.isError && <span className="errmsg">{problemText(set.error)}</span>}
            </div>
          ) : (
            <p className="tight muted small">Off for everyone: agents.allowTrusted is false in the platform config.</p>
          )}
      </Card>
      {access.data?.enabled && (
        <SettingsSection part="access" title={access.data.allAI ? 'AI access' : 'Agent access'}>
          <AgentAccessForm all={access.data.allAI} />
        </SettingsSection>
      )}
    </SettingsPage>
  )
}
