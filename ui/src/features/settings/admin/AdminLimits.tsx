import { Plus, Trash2 } from 'lucide-react'
import { useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { Confirm } from '../../../components/Confirm'
import { useDialogMotion } from '../../../components/useDialogMotion'
import { ApiError, problemText } from '../../../lib/http'
import { isAmount, limitWords, type LimitValue } from '../../ai/limits'
import { SettingsPage } from '../SettingsPage'
import { useAdminLimits, useAISettings, useIsAdmin, useRemoveLimit, useSaveLimit, type LimitTarget } from './queries'

/** The pack's refusal of an admin without its limits rights. */
function refusal(err: unknown): ApiError | undefined {
  return err instanceof ApiError && err.status === 403 ? err : undefined
}

/** The amount field's text as a limit: empty is "no limit" (null); undefined when it is not an amount. */
function limitOf(text: string): LimitValue | undefined {
  const t = text.trim()
  if (t === '') return null
  return isAmount(t) ? t : undefined
}

const AMOUNT_HINT = 'US dollars per calendar month, such as 25 or 25.50. Leave empty for no limit.'

interface Shared {
  /** The screen is read-only: the pack refused this admin. */
  readOnly: boolean
  /** A change the pack refused with 403. */
  onRefused: (err: ApiError) => void
}

/** What a failed change shows under its form; a 403 makes the screen read-only instead. */
function useChange({ onRefused }: Shared) {
  const save = useSaveLimit()
  const remove = useRemoveLimit()
  const onError = (err: unknown) => {
    const r = refusal(err)
    if (r) onRefused(r)
  }
  const failed = [save.error, remove.error].find((e) => e && !refusal(e))
  return { save, remove, onError, busy: save.isPending || remove.isPending, error: failed ? problemText(failed) : '' }
}

function Amount({ id, value, onChange, disabled }: { id: string; value: string; onChange: (v: string) => void; disabled: boolean }) {
  const hint = useId()
  const bad = limitOf(value) === undefined
  return (
    <div className="field">
      <label htmlFor={id}>Limit</label>
      <input
        id={id}
        className={`input mono${bad ? ' err' : ''}`}
        value={value}
        inputMode="decimal"
        autoComplete="off"
        spellCheck={false}
        maxLength={20}
        placeholder="No limit"
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={bad ? true : undefined}
        aria-describedby={hint}
      />
      <span id={hint} className={bad ? 'hint err' : 'hint'}>
        {bad ? 'Type an amount in dollars with digits only, such as 25 or 25.50.' : AMOUNT_HINT}
      </span>
    </div>
  )
}

/**
 * Asks before a limit is removed: the people it covered fall to the next rule,
 * which can let them spend more. A 403 closes it, and the screen turns read-only.
 */
function RemoveLimit({ target, title, body, onClose, ...shared }: { target: LimitTarget; title: string; body: string; onClose: () => void } & Shared) {
  const c = useChange(shared)
  return (
    <Confirm
      title={title}
      body={body}
      confirm="Remove"
      icon={Trash2}
      danger
      busy={c.remove.isPending}
      error={c.remove.isError && !refusal(c.remove.error) ? c.remove.error : undefined}
      onConfirm={() =>
        c.remove.mutate(target, {
          onError: (err) => {
            c.onError(err)
            if (refusal(err)) onClose()
          },
          onSuccess: onClose,
        })
      }
      onCancel={onClose}
    />
  )
}

/** The form that sets the default limit, over the page. */
function DefaultDialog({ entry, onClose, ...shared }: { entry: { limit: LimitValue } | null | undefined; onClose: () => void } & Shared) {
  const id = useId()
  const { root, close } = useDialogMotion(onClose)
  const c = useChange(shared)
  const [amount, setAmount] = useState(entry?.limit ?? '')
  const limit = limitOf(amount)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (limit === undefined) return
    c.save.mutate(
      { target: { kind: 'default' }, limit },
      {
        // A refusal of the admin closes the form too: the screen is read-only from then on.
        onError: (err) => {
          c.onError(err)
          if (refusal(err)) close()
        },
        onSuccess: () => close(),
      },
    )
  }
  return (
    <Dialog {...root} onOpenChange={(open) => !open && close()}>
      <DialogContent className="sm:max-w-md">
        <DialogTitle>{entry ? 'Change the default limit' : 'Set a default limit'}</DialogTitle>
        <DialogDescription className="sr-only">{DEFAULT_WHO}</DialogDescription>
        <form onSubmit={submit} noValidate aria-label="Default limit">
          <Amount id={id} value={amount} onChange={setAmount} disabled={c.busy} />
          {c.error && <span className="errmsg">{c.error}</span>}
          <div className="row tok-form-act">
            <Button type="button" variant="ghost" onClick={() => close()}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={c.busy || limit === undefined}>
              Save
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  )
}

const DEFAULT_WHO = 'Everyone with no personal limit and no group limit.'

/** The limit of everyone with no personal limit and no group limit: what it is, and the buttons that change or remove it. */
function DefaultLimit({ entry, ...shared }: { entry: { limit: LimitValue } | null | undefined } & Shared) {
  const [open, setOpen] = useState<'edit' | 'remove'>()
  return (
    <>
      <div className="row lim-head">
        <h3>Default</h3>
      </div>
      <Card>
        <ul className="lim-list" aria-label="Default limit">
          <li className="lim-row">
            <div className="lim-who">
              <span>{DEFAULT_WHO}</span>
            </div>
            <span className="lim-amount">{entry ? limitWords(entry.limit) : 'Not set: no limit'}</span>
            {!shared.readOnly && (
              <div className="row">
                <Button size="sm" variant="ghost" aria-label={entry ? 'Change the default limit' : 'Set a default limit'} onClick={() => setOpen('edit')}>
                  {entry ? 'Change' : 'Set'}
                </Button>
                {entry && (
                  <Button size="sm" variant="ghost" aria-label="Remove the default limit" onClick={() => setOpen('remove')}>
                    Remove
                  </Button>
                )}
              </div>
            )}
          </li>
        </ul>
      </Card>
      {open === 'edit' && !shared.readOnly && <DefaultDialog entry={entry} onClose={() => setOpen(undefined)} {...shared} />}
      {open === 'remove' && !shared.readOnly && (
        <RemoveLimit
          target={{ kind: 'default' }}
          title="Remove the default limit?"
          body="Everyone with no personal limit and no group limit can then spend without limit."
          onClose={() => setOpen(undefined)}
          {...shared}
        />
      )}
    </>
  )
}

interface Row {
  /** The group, or the person's `sub`. */
  id: string
  /** A person's username, when the pack knows one. */
  name?: string
  limit: LimitValue
}

const WORDS = {
  group: {
    title: 'Groups',
    list: 'Group limits',
    add: 'Add a group limit',
    form: 'Limit for a group',
    id: 'Group',
    placeholder: '/org/team-a',
    idHint: 'The group as the identity provider names it.',
    none: 'No group has a limit.',
    removed: "Its members fall to their other groups' limits, then the default. That can let them spend more.",
  },
  person: {
    title: 'People',
    list: 'Personal limits',
    add: 'Add a personal limit',
    form: 'Limit for a person',
    id: 'Subject',
    placeholder: '8c1f0a52-...',
    idHint: "The person's id at the identity provider (the token's sub).",
    none: 'No one has a personal limit.',
    removed: "The person falls to their groups' limits, then the default. That can let them spend more.",
  },
} as const

/**
 * The form that adds a limit, or changes a listed one, over the page. Changing
 * keeps whose limit it is: another group or person is another entry.
 */
function LimitDialog({ kind, row, onClose, ...shared }: { kind: 'group' | 'person'; row: Row | undefined; onClose: () => void } & Shared) {
  const w = WORDS[kind]
  const ids = { id: useId(), name: useId(), amount: useId(), idHint: useId() }
  const { root, close } = useDialogMotion(onClose)
  const c = useChange(shared)
  const [key, setKey] = useState(row?.id ?? '')
  const [name, setName] = useState(row?.name ?? '')
  const [amount, setAmount] = useState(row?.limit ?? '')
  const amountBox = useRef<HTMLDivElement>(null)
  const limit = limitOf(amount)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const id = key.trim()
    if (limit === undefined || !id) return
    const n = name.trim()
    const target: LimitTarget = kind === 'group' ? { kind, group: id } : { kind, subject: id, ...(n ? { name: n } : {}) }
    c.save.mutate(
      { target, limit },
      {
        // A refusal of the admin closes the form too: the screen is read-only from then on.
        onError: (err) => {
          c.onError(err)
          if (refusal(err)) close()
        },
        onSuccess: () => close(),
      },
    )
  }
  return (
    <Dialog {...root} onOpenChange={(open) => !open && close()}>
      <DialogContent className="sm:max-w-md" initialFocus={row ? () => amountBox.current?.querySelector('input') ?? null : undefined}>
        <DialogTitle>{row ? `Change the limit of ${row.name || row.id}` : w.add}</DialogTitle>
        <DialogDescription className="sr-only">{AMOUNT_HINT}</DialogDescription>
        <form onSubmit={submit} noValidate aria-label={w.form}>
          <div className="field">
            <label htmlFor={ids.id}>{w.id}</label>
            <input
              id={ids.id}
              className="input mono"
              value={key}
              placeholder={w.placeholder}
              autoComplete="off"
              spellCheck={false}
              maxLength={256}
              readOnly={!!row}
              onChange={(e) => setKey(e.target.value)}
              aria-describedby={ids.idHint}
            />
            <span id={ids.idHint} className="hint">
              {w.idHint}
            </span>
          </div>
          {kind === 'person' && (
            <div className="field">
              <label htmlFor={ids.name}>Name</label>
              <input id={ids.name} className="input" value={name} autoComplete="off" maxLength={128} onChange={(e) => setName(e.target.value)} />
              <span className="hint">Optional. Shown in the list until the person is seen under their own username.</span>
            </div>
          )}
          <div ref={amountBox}>
            <Amount id={ids.amount} value={amount} onChange={setAmount} disabled={c.busy} />
          </div>
          {c.error && <span className="errmsg">{c.error}</span>}
          <div className="row tok-form-act">
            <Button type="button" variant="ghost" onClick={() => close()}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={c.busy || limit === undefined || !key.trim()}>
              Save
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** The limits of one kind, groups or people: each with Change and Remove, and a button that adds one. */
function Entries({ kind, rows, ...shared }: { kind: 'group' | 'person'; rows: Row[] } & Shared) {
  const w = WORDS[kind]
  // The form over the page: for a new entry, or the listed one being changed.
  const [editing, setEditing] = useState<Row | 'new'>()
  const [removing, setRemoving] = useState<Row>()
  const target = (id: string): LimitTarget => (kind === 'group' ? { kind, group: id } : { kind, subject: id })
  return (
    <>
      <div className="row lim-head">
        <h3>{w.title}</h3>
        {!shared.readOnly && (
          <Button icon={Plus} onClick={() => setEditing('new')}>
            {w.add}
          </Button>
        )}
      </div>
      {rows.length === 0 ? (
        <p className="tight muted">{w.none}</p>
      ) : (
        <Card>
          <ul className="lim-list" aria-label={w.list}>
            {rows.map((r) => (
              <li key={r.id} className="lim-row">
                <div className="lim-who">
                  {r.name && <span>{r.name}</span>}
                  <span className={r.name ? 'mono faint' : 'mono'}>{r.id}</span>
                </div>
                <span className="lim-amount">{limitWords(r.limit)}</span>
                {!shared.readOnly && (
                  <div className="row">
                    <Button size="sm" variant="ghost" aria-label={`Change the limit of ${r.name || r.id}`} onClick={() => setEditing(r)}>
                      Change
                    </Button>
                    <Button size="sm" variant="ghost" aria-label={`Remove the limit of ${r.name || r.id}`} onClick={() => setRemoving(r)}>
                      Remove
                    </Button>
                  </div>
                )}
              </li>
            ))}
          </ul>
        </Card>
      )}
      {removing && !shared.readOnly && (
        <RemoveLimit
          target={target(removing.id)}
          title={`Remove the limit of ${removing.name || removing.id}?`}
          body={w.removed}
          onClose={() => setRemoving(undefined)}
          {...shared}
        />
      )}
      {editing && !shared.readOnly && <LimitDialog kind={kind} row={editing === 'new' ? undefined : editing} onClose={() => setEditing(undefined)} {...shared} />}
    </>
  )
}

const INTRO =
  "The most each person may spend on AI in a calendar month (UTC), in US dollars, counted across chat, coding agents, jobs and their own keys. A personal limit comes first, then the highest limit among the person's groups, then the default. The model gateway keeps the limits and enforces them."

/**
 * Admin, Limits (platform admins, in person mode): how much each person
 * may spend on AI in a calendar month. The limits live in the model gateway
 * (llm-serving), and every change is made there with the admin's own rights:
 * an admin the gateway refuses sees the screen read-only, with its reason.
 */
export function AdminLimits() {
  const admin = useIsAdmin()
  // Limits are per person: with one shared key there is nothing to limit, so the section shows only in person mode.
  const personMode = useAISettings(admin).data?.identity === 'person'
  const q = useAdminLimits(admin && personMode)
  const [refused, setRefused] = useState<ApiError>()
  if (!admin || !personMode) return null
  const denied = refusal(q.error) ?? refused
  const page = (children: ReactNode) => (
    <SettingsPage label="Limits" intro={INTRO}>
      {children}
    </SettingsPage>
  )
  if (q.isError && !denied) return page(<Banner tone="err" title={problemText(q.error)} />)
  if (!q.data && !denied) return page(<div className="muted">Loading</div>)
  const shared: Shared = { readOnly: !!denied, onRefused: setRefused }
  const set = q.data
  return page(
    <>
      {denied && (
        <div className="section-sm">
          <Banner tone="info" title="You cannot change limits. This screen is read-only.">
            {problemText(denied)}
          </Banner>
        </div>
      )}
      {set && (
        <>
          <div className="section-sm">
            <DefaultLimit entry={set.default} {...shared} />
          </div>
          <div className="section-sm">
            <Entries kind="group" rows={(set.groups ?? []).map((g) => ({ id: g.group, limit: g.limit }))} {...shared} />
          </div>
          <div className="section-sm">
            <Entries kind="person" rows={(set.people ?? []).map((p) => ({ id: p.subject, name: p.username, limit: p.limit }))} {...shared} />
          </div>
        </>
      )}
    </>,
  )
}
