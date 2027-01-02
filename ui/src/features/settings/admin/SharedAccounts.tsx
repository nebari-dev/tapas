import { Check, KeyRound, Link2, Plus, Save, Trash2 } from 'lucide-react'
import { useId, useState, type KeyboardEvent } from 'react'
import type { AccessEnded, AdminConnector, AdminShared } from '../../../api'
import { Button } from '../../../components/Button'
import { InlineConfirm, useAsking } from '../../../components/InlineConfirm'
import { fieldErrors, problemText } from '../../../lib/http'
import { UNNAMED_ACCOUNT } from '../../../lib/sharedAccount'
import { visibleText } from '../../../lib/visibleText'
import { AccessEndedNote } from '../AccessEndedNote'
import { when } from './format'
import { useAddSharedKey, useConfirmShared, useConnectShared, useDeleteShared, useRenewSharedKey, useSetSharedGroups } from './queries'

const words = (s: string) => s.split(/[\s,]+/).filter(Boolean)

/** Who may use a shared account, in words. */
export function groupsText(groups: string[] | null): string {
  const g = groups ?? []
  if (g.includes('*')) return 'everyone allowed'
  return g.join(', ') || 'nobody yet'
}

/** Enter in these fields must not save the connector's form around them. */
const noSubmit = (e: KeyboardEvent) => e.key === 'Enter' && e.preventDefault()

/** What the account is, who added it, and whether it needs attention. */
function lineOf(s: AdminShared): { text: string; tone: 'ok' | 'warn' } {
  const what = s.credential === 'key' ? `A key, sent in ${s.header || 'Authorization as a bearer token'}` : 'A signed-in account'
  const by = `${what}. Added by ${s.connectedBy} on ${when(s.connectedAt)}.`
  if (s.state === 'needs_reconnect' || s.state === 'settings_changed')
    return { text: `${by} The service no longer accepts it: ${s.credential === 'key' ? 'give a new key' : 'connect it again'}.`, tone: 'warn' }
  if (s.state === 'unavailable') return { text: `${by} The service did not answer the last try.`, tone: 'warn' }
  return { text: by, tone: 'ok' }
}

interface FieldProps {
  label: string
  hint?: string
  error?: string
  value: string
  onChange: (v: string) => void
  secret?: boolean
  mono?: boolean
  maxLength?: number
  placeholder?: string
}

function Field(p: FieldProps) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>{p.label}</label>
      <input
        id={id}
        className={`input${p.mono ? ' mono' : ''}`}
        type={p.secret ? 'password' : 'text'}
        value={p.value}
        maxLength={p.maxLength}
        placeholder={p.placeholder}
        autoComplete="off"
        spellCheck={false}
        onChange={(e) => p.onChange(e.target.value)}
        onKeyDown={noSubmit}
      />
      {p.hint && <span className="hint">{p.hint}</span>}
      {p.error && <span className="hint err">{p.error}</span>}
    </div>
  )
}

const GROUPS_HINT = 'Separated by commas, among the allowed groups. * means everyone allowed.'

/** One shared account: which it is, who may use it, and what an admin may do with it. */
function Account({ c, s, onRemoved }: { c: AdminConnector; s: AdminShared; onRemoved: (ended: AccessEnded) => void }) {
  const head = useId()
  const confirm = useConfirmShared()
  const connect = useConnectShared()
  const setGroups = useSetSharedGroups()
  const renew = useRenewSharedKey()
  const remove = useDeleteShared()
  const confirming = useAsking()
  // What the admin looks at while asked: a credential replaced meanwhile is not confirmed.
  const [seen, setSeen] = useState(s.rev)
  const renewing = useAsking()
  const removing = useAsking()
  const [groups, setDraft] = useState((s.groups ?? []).join(', '))
  const [secret, setSecret] = useState('')
  const line = lineOf(s)
  const at = { id: c.id, shared: s.id }
  const changed = words(groups).join() !== (s.groups ?? []).join()
  const groupsErr = setGroups.isError ? fieldErrors(setGroups.error) : undefined
  const which = s.account ? visibleText(s.account) : `the account behind ${s.credential === 'key' ? 'this key' : 'this sign-in'}`
  return (
    <li className="shared-acct" aria-labelledby={head}>
      <div className="con-main">
        <h4 id={head} className="con-name">
          {visibleText(s.name)}
        </h4>
        <span className="small">{s.account ? visibleText(s.account) : UNNAMED_ACCOUNT}</span>
        {!s.confirmed && <span className="small con-status warn">Nobody can use it until you confirm that it is the right account.</span>}
        <span className={`small con-status${line.tone === 'warn' ? ' warn' : ''}`}>{line.text}</span>
      </div>
      <Field
        label="Groups that may use it"
        hint={GROUPS_HINT}
        mono
        value={groups}
        onChange={setDraft}
        error={groupsErr && (groupsErr.fields.groups ?? groupsErr.other.join(' '))}
      />
      {connect.isError && <span className="hint err">{problemText(connect.error)}</span>}
      {confirming.asking ? (
        <InlineConfirm
          title={`Share ${visibleText(s.name)}?`}
          body={`${s.account ? '' : `${UNNAMED_ACCOUNT} Check where it came from first. `}People it is shared with (${groupsText(s.groups)}) can read and do all that ${which} can.`}
          confirm="Confirm"
          icon={Check}
          busy={confirm.isPending}
          error={confirm.isError ? confirm.error : undefined}
          onConfirm={() => confirm.mutate({ ...at, rev: seen }, { onSuccess: confirming.close })}
          onCancel={() => {
            confirm.reset()
            confirming.cancel()
          }}
        />
      ) : renewing.asking ? (
        <InlineConfirm
          title={`Give a new key for ${visibleText(s.name)}?`}
          body="A key does not say whose it is. Use one of the same account: what people chose and approved stays on it. Nobody can use it until you confirm the account again. For another account, add a new shared account."
          details={<Field label="New key" mono secret maxLength={4096} value={secret} onChange={setSecret} />}
          confirm="It is the same account"
          icon={KeyRound}
          blocked={secret ? undefined : 'Paste the key first.'}
          busy={renew.isPending}
          error={renew.isError ? renew.error : undefined}
          onConfirm={() =>
            renew.mutate(
              { ...at, key: secret },
              {
                onSuccess: () => {
                  setSecret('')
                  renewing.close()
                },
              },
            )
          }
          onCancel={() => {
            setSecret('')
            renew.reset()
            renewing.cancel()
          }}
        />
      ) : removing.asking ? (
        <InlineConfirm
          title={`Remove ${visibleText(s.name)}?`}
          body="Calls that use it stop at once. People who chose it pick another account in Connected accounts."
          confirm="Remove"
          icon={Trash2}
          danger
          busy={remove.isPending}
          error={remove.isError ? remove.error : undefined}
          onConfirm={() =>
            remove.mutate(at, {
              onSuccess: (ended) => {
                onRemoved(ended)
                removing.close()
              },
            })
          }
          onCancel={() => {
            remove.reset()
            removing.cancel()
          }}
        />
      ) : (
        <div className="row con-refresh-row">
          {!s.confirmed && (
            <Button
              ref={confirming.trigger}
              variant="primary"
              icon={Check}
              onClick={() => {
                setSeen(s.rev)
                confirming.ask()
              }}
              aria-label={`Confirm ${s.name}`}
            >
              Confirm
            </Button>
          )}
          {changed && (
            <Button icon={Save} disabled={setGroups.isPending} onClick={() => setGroups.mutate({ ...at, groups: words(groups) })} aria-label={`Save groups of ${s.name}`}>
              Save groups
            </Button>
          )}
          {s.credential === 'key' ? (
            <Button ref={renewing.trigger} icon={KeyRound} onClick={renewing.ask} aria-label={`New key for ${s.name}`}>
              New key
            </Button>
          ) : (
            <Button
              icon={Link2}
              disabled={connect.isPending}
              onClick={() => connect.mutate({ id: c.id, body: { connection: s.id } }, { onSuccess: (url) => window.location.assign(url) })}
              aria-label={`Connect again ${s.name}`}
            >
              Connect again
            </Button>
          )}
          <Button ref={removing.trigger} variant="ghost" icon={Trash2} onClick={removing.ask} aria-label={`Remove ${s.name}`}>
            Remove
          </Button>
        </div>
      )}
    </li>
  )
}

/** A new shared account: its name and groups, then the vendor's sign-in, or a key. */
function AddAccount({ c, onDone }: { c: AdminConnector; onDone: () => void }) {
  const connect = useConnectShared()
  const add = useAddSharedKey()
  const [name, setName] = useState('')
  const [groups, setGroups] = useState('')
  const [secret, setSecret] = useState('')
  const [header, setHeader] = useState('')
  const failed = add.error ?? connect.error
  const errs = failed ? fieldErrors(failed) : { fields: {} as Record<string, string>, other: [] as string[] }
  const account = { name: name.trim(), groups: words(groups) }
  const signIn = () => connect.mutate({ id: c.id, body: account }, { onSuccess: (url) => window.location.assign(url) })
  const save = () =>
    add.mutate({ id: c.id, body: { ...account, key: secret, ...(header.trim() ? { header: header.trim() } : {}) } }, { onSuccess: onDone })
  return (
    <div className="shared-acct" role="group" aria-label="Add a shared account">
      <Field label="What people see it as" hint="Such as Sales mailbox." maxLength={60} value={name} onChange={setName} error={errs.fields.name} />
      <Field label="Groups that may use it" hint={GROUPS_HINT} mono value={groups} onChange={setGroups} error={errs.fields.groups} />
      <Field
        label="Key"
        hint="From the service. Leave empty to sign in to the account instead."
        mono
        secret
        maxLength={4096}
        value={secret}
        onChange={setSecret}
        error={errs.fields['key']}
      />
      {secret && (
        <Field
          label="Header"
          hint="The header the service reads the key from, such as X-Api-Key. Leave empty to send it as a bearer token."
          mono
          maxLength={64}
          placeholder="Authorization: Bearer"
          value={header}
          onChange={setHeader}
          error={errs.fields.header}
        />
      )}
      {errs.other.length > 0 && <span className="hint err">{errs.other.join(' ')}</span>}
      <div className="row con-refresh-row">
        {secret ? (
          <Button variant="primary" icon={Save} disabled={add.isPending || !account.name} onClick={save}>
            Add key
          </Button>
        ) : (
          <Button variant="primary" icon={Link2} disabled={connect.isPending || !account.name} onClick={signIn}>
            Sign in to the account
          </Button>
        )}
        <Button variant="ghost" onClick={onDone}>
          Cancel
        </Button>
      </div>
    </div>
  )
}

/**
 * The accounts people in some groups may choose instead of their own: each one
 * an admin signed in to, or has a key of, and confirmed. Saved on their own,
 * not with the connector's form, and a key is never shown again once given.
 */
export function SharedAccounts({ c }: { c: AdminConnector }) {
  const head = useId()
  const [adding, setAdding] = useState(false)
  const [ended, setEnded] = useState<AccessEnded>()
  const all = c.shared ?? []
  return (
    <div className="field" role="group" aria-labelledby={head}>
      <span id={head} className="field-label">
        Shared accounts
      </span>
      <span className="hint">
        Accounts people in some groups may use instead of their own, such as a team mailbox. Everyone in these groups sees what the account can see.
      </span>
      {all.length > 0 && (
        <ul className="plain" aria-label="Shared accounts">
          {all.map((s) => (
            <Account key={s.id} c={c} s={s} onRemoved={setEnded} />
          ))}
        </ul>
      )}
      {ended && <AccessEndedNote ended={ended} service={c.name} />}
      {adding ? (
        <AddAccount c={c} onDone={() => setAdding(false)} />
      ) : (
        <div className="row con-refresh-row">
          <Button icon={Plus} onClick={() => setAdding(true)}>
            Add shared account
          </Button>
        </div>
      )}
    </div>
  )
}
