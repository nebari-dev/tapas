import { ExternalLink, Link2, Pencil, Plus, RefreshCw, Save, Trash2 } from 'lucide-react'
import { useId, useState, type FormEvent, type KeyboardEvent, type ReactNode } from 'react'
import type { AdminConnector, CatalogEntry, ConnectorInput, SavedConnector } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { InlineConfirm, useAsking } from '../../../components/InlineConfirm'
import { useDialogMotion } from '../../../components/useDialogMotion'
import { CopyButton } from '../../../components/CopyButton'
import { Segmented } from '../../../components/Segmented'
import { Switch } from '../../../components/Switch'
import { ApiError, fieldErrors, problemText } from '../../../lib/http'
import { ConnectorLogo } from '../../../components/KindLogo'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import {
  useConnectShared,
  useConnectorCatalog,
  useConnectors,
  useCreateConnector,
  useDeleteConnector,
  useDeleteShared,
  useIsAdmin,
  useRefreshConnectorTools,
  useReloadConnectors,
  useSetShared,
  useUpdateConnector,
} from './queries'
import { when } from './format'
import { SettingsPage } from '../SettingsPage'

const TOOL_MODES = [
  { value: 'read', label: 'Read' },
  { value: 'write', label: 'Write' },
  { value: 'off', label: 'Off' },
] as const

type ToolMode = (typeof TOOL_MODES)[number]['value']

/** A tool the connector has not set is a write (the server's rule). */
const DEFAULT_MODE: ToolMode = 'write'

const isConflict = (err: unknown) => err instanceof ApiError && err.status === 409

/** The form's fields; lists are kept as the text typed. */
interface Draft {
  catalogId: string
  slug: string
  name: string
  url: string
  enabled: boolean
  clientId: string
  authorizeUrl: string
  tokenUrl: string
  revokeUrl: string
  scopes: string
  groups: string
  modes: Record<string, string>
}

const words = (s: string) => s.split(/[\s,]+/).filter(Boolean)

function draftOf(c: AdminConnector): Draft {
  return {
    catalogId: c.catalogId,
    slug: c.slug,
    name: c.name,
    url: c.url,
    enabled: c.enabled,
    clientId: c.oauth.clientId,
    authorizeUrl: c.oauth.authorizeUrl ?? '',
    tokenUrl: c.oauth.tokenUrl ?? '',
    revokeUrl: c.oauth.revokeUrl ?? '',
    scopes: (c.scopes ?? []).join(' '),
    groups: (c.allowedGroups ?? []).join(', '),
    modes: { ...c.toolModes },
  }
}

function draftFrom(e: CatalogEntry | null): Draft {
  return {
    catalogId: e?.id ?? '',
    slug: e?.slug ?? '',
    name: e?.name ?? '',
    url: e?.url ?? '',
    enabled: true,
    clientId: '',
    authorizeUrl: e?.oauth.authorizeUrl ?? '',
    tokenUrl: e?.oauth.tokenUrl ?? '',
    revokeUrl: e?.oauth.revokeUrl ?? '',
    scopes: (e?.scopes ?? []).join(' '),
    groups: '',
    modes: { ...e?.toolModes },
  }
}

/**
 * d with a mode for every tool the server listed: what the admin set, else
 * read for a tool the server says only reads, else write. The server's word
 * only prefills; what is saved is what the admin sees here.
 */
function withTools(d: Draft, tools: AdminConnector['tools']): Draft {
  const modes = { ...d.modes }
  for (const t of tools ?? []) if (!Object.hasOwn(modes, t.name)) modes[t.name] = t.readOnlyHint ? 'read' : DEFAULT_MODE
  return { ...d, modes }
}

/**
 * The request body for d. A PUT replaces the whole connector, so the OAuth
 * endpoints go back as read; the client secret goes only when one was typed.
 */
function inputOf(d: Draft, secret: string, rev?: string): ConnectorInput {
  const oauth: ConnectorInput['oauth'] = { clientId: d.clientId.trim() }
  if (secret) oauth.clientSecret = secret
  if (d.authorizeUrl) oauth.authorizeUrl = d.authorizeUrl
  if (d.tokenUrl) oauth.tokenUrl = d.tokenUrl
  if (d.revokeUrl) oauth.revokeUrl = d.revokeUrl
  return {
    ...(d.catalogId ? { catalogId: d.catalogId } : {}),
    slug: d.slug.trim(),
    name: d.name.trim(),
    url: d.url.trim(),
    enabled: d.enabled,
    oauth,
    scopes: words(d.scopes),
    allowedGroups: words(d.groups),
    toolModes: d.modes,
    ...(rev ? { rev } : {}),
  }
}

/** The redirect address with a copy button, or why there is none yet. */
function RedirectAddress({ uri, needsSlug }: { uri?: string; needsSlug?: boolean }) {
  if (uri === undefined) return <span className="hint">Loading</span>
  if (needsSlug) return <span className="hint">Shown here once the short name is filled in.</span>
  if (!uri) return <span className="hint">The platform config sets no public address, so there is no redirect address yet.</span>
  return (
    <div className="row con-redirect">
      <code className="mono">{uri}</code>
      <CopyButton text={() => uri} label="Copy the redirect address" />
    </div>
  )
}

/** A read, write or off control per tool, and a way to add a tool the server has not listed yet. */
function ToolModes({
  tools,
  modes,
  onChange,
  refresh,
}: {
  tools?: AdminConnector['tools']
  modes: Record<string, string>
  onChange: (m: Record<string, string>) => void
  /** The Refresh tools control, for a connector already saved. */
  refresh?: ReactNode
}) {
  const ids = { head: useId(), add: useId() }
  const [name, setName] = useState('')
  const about = new Map((tools ?? []).map((t) => [t.name, t]))
  const names = [...new Set([...about.keys(), ...Object.keys(modes)])]
  const add = () => {
    const n = name.trim()
    if (!n) return
    if (!Object.hasOwn(modes, n)) onChange({ ...modes, [n]: DEFAULT_MODE })
    setName('')
  }
  return (
    <div className="field" role="group" aria-labelledby={ids.head}>
      <span id={ids.head} className="field-label">
        Tools
      </span>
      <span className="hint">
        Read tools run at once. Write tools become plans the agent's owner approves first. Off tools are hidden from agents.
      </span>
      {refresh}
      {names.length === 0 ? (
        <p className="tight muted small">
          No tools are known yet: the list has not been read from the server. Add a tool by name to set its mode now. A tool not set here
          counts as a write.
        </p>
      ) : (
        <div className="card atable-wrap">
          <table className="atable con-tools">
            <caption className="sr-only">Tools</caption>
            <thead>
              <tr>
                <th scope="col">Tool</th>
                <th scope="col">Mode</th>
              </tr>
            </thead>
            <tbody>
              {names.map((n) => {
                const t = about.get(n)
                return (
                  <tr key={n}>
                    <th scope="row">
                      <div className="atable-name">
                        <span className="mono">{n}</span>
                        {t?.description && <span className="faint small">{t.description}</span>}
                        {t?.readOnlyHint && <span className="faint small">The server says it only reads.</span>}
                      </div>
                    </th>
                    <td>
                      <Segmented
                        label={n}
                        value={Object.hasOwn(modes, n) ? (modes[n] as ToolMode) : DEFAULT_MODE}
                        options={[...TOOL_MODES]}
                        onChange={(v) => onChange({ ...modes, [n]: v })}
                      />
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <div className="row con-add-tool">
        <input
          id={ids.add}
          className="input mono"
          aria-label="Add a tool by name"
          placeholder="tool_name"
          value={name}
          maxLength={128}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setName(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'Enter') return
            e.preventDefault()
            add()
          }}
        />
        <Button icon={Plus} disabled={!name.trim()} onClick={add}>
          Add tool
        </Button>
      </div>
    </div>
  )
}

/** Reads the tool list from the connector's server again, signed in as the admin. */
function RefreshTools({ id, onFresh }: { id: string; onFresh: (c: AdminConnector) => void }) {
  const refresh = useRefreshConnectorTools()
  return (
    <div className="con-refresh">
      <div className="row con-refresh-row">
        <Button icon={RefreshCw} disabled={refresh.isPending} onClick={() => refresh.mutate(id, { onSuccess: onFresh })}>
          {refresh.isPending ? 'Refreshing tools' : 'Refresh tools'}
        </Button>
        <span className="hint">
          {refresh.isSuccess ? 'Read just now. New tools are listed below; save to keep the modes.' : 'Reads the list again from the server, signed in as you, or with the shared account when you have none of your own.'}
        </span>
      </div>
      {refresh.isError && <span className="hint err">{problemText(refresh.error)}</span>}
    </div>
  )
}

/** What the shared account holds and who added it, or that it needs attention. */
function sharedLine(s: NonNullable<AdminConnector['shared']>): { text: string; tone: 'ok' | 'warn' } {
  const what = s.credential === 'key' ? `A key, sent in ${s.header || 'Authorization as a bearer token'}` : 'A signed-in account'
  const by = `${what}. Added by ${s.connectedBy} on ${when(s.connectedAt)}.`
  if (s.state === 'connected') return { text: by, tone: 'ok' }
  if (s.state === 'unavailable') return { text: `${by} The service did not answer the last try.`, tone: 'warn' }
  return { text: `${by} The service no longer accepts it: connect it again or give a new key.`, tone: 'warn' }
}

/**
 * One account people in some groups use as themselves: an account an admin
 * signs in with, or a key the service gave. Saved on its own, not with the
 * connector's form, and never shown again once given.
 */
function SharedAccount({ c }: { c: AdminConnector }) {
  const ids = { head: useId(), groups: useId(), key: useId(), header: useId() }
  const connect = useConnectShared()
  const set = useSetShared()
  const remove = useDeleteShared()
  const { asking, trigger, ask, cancel, close } = useAsking()
  const [groups, setGroups] = useState((c.shared?.groups ?? []).join(', '))
  const [key, setKey] = useState('')
  const [header, setHeader] = useState(c.shared?.header ?? '')
  const errs = set.isError ? fieldErrors(set.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  const err = (f: string) => errs.fields[f] && <span className="hint err">{errs.fields[f]}</span>
  const line = c.shared && sharedLine(c.shared)
  const save = () => {
    const body = { groups: words(groups), ...(key ? { key, header: header.trim() } : {}) }
    set.mutate({ id: c.id, body }, { onSuccess: () => setKey('') })
  }
  // Enter in these fields must not save the connector's form around them.
  const noSubmit = (e: KeyboardEvent) => e.key === 'Enter' && e.preventDefault()
  const signIn = () => connect.mutate({ id: c.id, groups: words(groups) }, { onSuccess: (url) => window.location.assign(url) })
  return (
    <div className="field" role="group" aria-labelledby={ids.head}>
      <span id={ids.head} className="field-label">
        Shared account
      </span>
      <span className="hint">
        One account that people in some groups use as themselves, for a team account or a service that only gives a key. Everyone in these groups
        sees what this account can see.
      </span>
      {line && <span className={`small con-status ${line.tone}`}>{line.text}</span>}
      {errs.other.length > 0 && <span className="hint err">{errs.other.join(' ')}</span>}
      {connect.isError && <span className="hint err">{problemText(connect.error)}</span>}
      <div className="field">
        <label htmlFor={ids.groups}>Groups that share it</label>
        <input
          id={ids.groups}
          className="input mono"
          value={groups}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setGroups(e.target.value)}
          onKeyDown={noSubmit}
        />
        <span className="hint">Separated by commas, among the allowed groups. * means everyone allowed.</span>
        {err('groups')}
      </div>
      <div className="field">
        <label htmlFor={ids.key}>Key</label>
        <input
          id={ids.key}
          className="input mono"
          type="password"
          value={key}
          maxLength={4096}
          autoComplete="off"
          onChange={(e) => setKey(e.target.value)}
          onKeyDown={noSubmit}
        />
        <span className="hint">
          {c.shared ? 'Paste a new key to replace what it holds, or leave empty to keep it.' : 'From the service. Or connect an account below instead.'}
        </span>
        {err('key')}
      </div>
      <div className="field">
        <label htmlFor={ids.header}>Header</label>
        <input
          id={ids.header}
          className="input mono"
          value={header}
          placeholder="Authorization: Bearer"
          maxLength={64}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setHeader(e.target.value)}
          onKeyDown={noSubmit}
        />
        <span className="hint">The header the service reads the key from, such as X-Api-Key. Leave empty to send it as a bearer token.</span>
        {err('header')}
      </div>
      {asking ? (
        <InlineConfirm
          title="Remove the shared account?"
          body="Calls that use it stop at once. People with their own account go on with it."
          confirm="Remove"
          icon={Trash2}
          danger
          busy={remove.isPending}
          error={remove.isError ? remove.error : undefined}
          onConfirm={() => remove.mutate(c.id, { onSuccess: close })}
          onCancel={() => {
            remove.reset()
            cancel()
          }}
        />
      ) : (
        <div className="row con-refresh-row">
          <Button icon={Save} disabled={set.isPending || (!c.shared && !key)} onClick={save}>
            Save shared account
          </Button>
          <Button icon={Link2} disabled={connect.isPending} onClick={signIn}>
            Connect shared account
          </Button>
          {c.shared && (
            <Button ref={trigger} variant="ghost" icon={Trash2} onClick={ask}>
              Remove shared account
            </Button>
          )}
        </div>
      )}
    </div>
  )
}

// A connector's slug, as the server takes it (connectors.ValidSlug).
const SLUG = /^[a-z][a-z0-9]{1,30}$/

/** The redirect address to show: the saved connector's own, or the prefix and the slug being typed. */
function redirectOf(existing: AdminConnector | undefined, prefix: string | undefined, slug: string): { uri?: string; needsSlug?: boolean } {
  if (existing) return { uri: existing.redirectUri ?? '' }
  if (prefix === undefined || !prefix) return { uri: prefix }
  return SLUG.test(slug) ? { uri: prefix + slug } : { uri: '', needsSlug: true }
}

/**
 * Whether saving d over c needs the client secret pasted again: the server
 * sends a stored secret only to the client and address it was saved for
 * (registry.Update), so a new client id, a new address or trusting a moved
 * sign-in server needs it. An empty client id drops the secret instead, and
 * so does a move of a client Tapas registered itself: it registers one
 * again where sign-ins go now.
 */
function needsSecret(c: AdminConnector | undefined, d: Draft): boolean {
  const id = d.clientId.trim()
  if (!c?.oauth.secretStored || !id) return false
  if (id !== c.oauth.clientId) return true
  const moved = d.url.trim() !== c.url || (!!c.oauth.serverMoved && d.enabled)
  return moved && c.oauth.registration !== 'dynamic'
}

/** Said after a save whose client id and secret the vendor could not be asked about. */
const UNVERIFIED =
  'Saved. The vendor could not be asked whether the client id and secret belong together (its token endpoint is found at the first sign-in, it did not answer, or it gave another answer). The first sign-in will tell.'

function ConnectorForm({
  start,
  existing,
  entry,
  redirectPrefix,
  notice,
  onDone,
  onConflict,
}: {
  start: Draft
  existing?: AdminConnector
  entry?: CatalogEntry | null
  /** Each connector's redirect address is this followed by its slug. */
  redirectPrefix?: string
  /** A save that failed outside the form's fields, such as a change someone else saved first: said at the top of the dialog. */
  notice?: string
  /** The form is done; note is what a save has to say, such as that the client could not be checked. */
  onDone: (note?: string) => void
  /** A save at rev found the connector changed: the page says so, and makes the form again from the fresh copy. */
  onConflict: (msg: string, rev?: string) => void
}) {
  const create = useCreateConnector()
  const update = useUpdateConnector()
  const remove = useDeleteConnector()
  const { asking, trigger, ask, cancel } = useAsking()
  const save = existing ? update : create
  const ids = { name: useId(), slug: useId(), url: useId(), id: useId(), secret: useId(), scopes: useId(), groups: useId() }
  const [d, setD] = useState(start)
  const [secret, setSecret] = useState('')
  // The connector as a tool refresh answered it: newer tools and rev than existing.
  const [fresh, setFresh] = useState<AdminConnector>()
  // The connector as the form was opened. Its rev is what a save sends, so a
  // change saved meanwhile (the row's switch, a first sign-in) answers a
  // conflict instead of being overwritten, and what was typed stays.
  const [opened] = useState(existing)
  const cur = fresh ?? opened
  const reload = useReloadConnectors()
  // The dialog plays its exit, then the list takes the form away.
  const { root, close } = useDialogMotion(() => onDone())
  const done = (note?: string) =>
    close(() => {
      // The list still has the rev from before the refresh.
      if (fresh) reload()
      onDone(note)
    })
  // The client's status is news only when this save asked the vendor.
  const saved = (c: SavedConnector) => done(c.clientChecked && c.oauth.clientStatus === 'unverified' ? UNVERIFIED : undefined)
  const set = <K extends keyof Draft>(k: K, v: Draft[K]) => setD((x) => ({ ...x, [k]: v }))
  const errs = save.isError && !(existing && isConflict(save.error)) ? fieldErrors(save.error) : { fields: {} as Record<string, string>, other: [] as string[] }
  // A refused save is said at the top too: a message under a field further
  // down is easy to miss, and the form stays open with nothing saved.
  const refused = [...errs.other, ...Object.values(errs.fields)]
  const secretNeeded = needsSecret(cur, d)
  const title = existing ? existing.name : entry ? `Add ${entry.name}` : 'Add a custom connector'

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (cur)
      update.mutate(
        { id: cur.id, body: inputOf(d, secret, cur.rev) },
        { onSuccess: saved, onError: (err) => isConflict(err) && onConflict(problemText(err), cur.rev) },
      )
    else create.mutate(inputOf(d, secret), { onSuccess: saved })
  }

  const err = (f: string) => errs.fields[f] && <span className="hint err">{errs.fields[f]}</span>

  return (
    // A dialog over the list. Escape or a click outside closes it as Cancel does, unless the remove question is open: Escape answers that first.
    <Dialog {...root} onOpenChange={(o) => !o && !asking && done()}>
      <DialogContent className="provider-dialog connector-dialog">
        <form onSubmit={submit} noValidate aria-label={title} className="tok-form">
          <DialogTitle className="provider-dialog-title">{title}</DialogTitle>
          {notice && (
            <div className="field">
              <Banner tone="err" title={notice} />
            </div>
          )}
          {entry?.setup && (
            <p className="sub con-setup">
              {entry.setup}
              {entry.docs && (
                <>
                  {' '}
                  <a href={entry.docs} target="_blank" rel="noopener noreferrer">
                    The vendor's guide <ExternalLink size={13} aria-hidden="true" />
                  </a>
                </>
              )}
            </p>
          )}
          {refused.length > 0 && (
            <div className="field">
              <Banner tone="err" title="Not saved">
                {refused.join(' ')}
              </Banner>
            </div>
          )}
          <div className="field">
            <label htmlFor={ids.name}>Name</label>
            <input id={ids.name} className="input" value={d.name} maxLength={100} autoComplete="off" onChange={(e) => set('name', e.target.value)} />
            <span className="hint">What people see, such as Slack.</span>
            {err('name')}
          </div>
          <div className="field">
            <label htmlFor={ids.slug}>Short name</label>
            <input
              id={ids.slug}
              className="input mono"
              value={d.slug}
              maxLength={31}
              autoComplete="off"
              spellCheck={false}
              readOnly={!!existing}
              onChange={(e) => set('slug', e.target.value)}
            />
            <span className="hint">
              {existing
                ? 'Fixed once added. Agents see its tools as this name, then two underscores, then the tool.'
                : '2 to 31 lowercase letters and digits, such as slack. Agents see its tools as slack__post_message. It cannot change later.'}
            </span>
            {err('slug')}
          </div>
          <div className="field">
            <label htmlFor={ids.url}>Address of the MCP server</label>
            <input
              id={ids.url}
              className="input mono"
              value={d.url}
              placeholder="https://mcp.example.org/mcp"
              maxLength={2048}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => set('url', e.target.value)}
            />
            {existing && <span className="hint">Changing it disconnects everyone who connected.</span>}
            {err('url')}
          </div>
          <div className="field">
            <span className="field-label">Redirect address</span>
            <RedirectAddress {...redirectOf(existing, redirectPrefix, d.slug)} />
            <span className="hint">Paste this at the vendor as the OAuth redirect (callback) address.</span>
            {cur?.oauth.issuer && <span className="hint">Sign-ins go to {cur.oauth.issuer}, found at the first sign-in.</span>}
            {cur?.oauth.serverMoved && (
              <span className="hint con-status warn">
                The server now names another sign-in server. Saving it turned on trusts the new sign-in server, disconnects everyone and needs the client
                secret again.
              </span>
            )}
          </div>
          <div className="field">
            <label htmlFor={ids.id}>OAuth client id</label>
            <input id={ids.id} className="input mono" value={d.clientId} maxLength={512} autoComplete="off" spellCheck={false} onChange={(e) => set('clientId', e.target.value)} />
            <span className="hint">From the OAuth app you made at the vendor. Leave empty when the vendor lets this platform register itself.</span>
            {cur?.oauth.clientStatus === 'rejected' && (
              <span className="hint con-status warn">
                The vendor rejected this client id and secret at a sign-in (invalid_client). Paste both again from the same OAuth client at the
                vendor.
              </span>
            )}
            {err('oauth.clientId')}
          </div>
          <div className="field">
            <label htmlFor={ids.secret}>OAuth client secret</label>
            <input
              id={ids.secret}
              className="input mono"
              type="password"
              value={secret}
              maxLength={4096}
              autoComplete="off"
              required={secretNeeded}
              onChange={(e) => setSecret(e.target.value)}
            />
            <span className="hint">
              {secretNeeded
                ? 'Paste the client secret again: it is required when the client id, the address or the sign-in server changes. A stored secret is only sent where it was saved for.'
                : cur?.oauth.secretStored && !d.clientId.trim()
                  ? 'With no client id, the stored secret is removed when you save.'
                  : cur?.oauth.secretStored
                    ? 'A secret is stored, encrypted. Leave this empty to keep it, or paste a new one to replace it.'
                    : 'Stored encrypted and never shown again.'}
            </span>
            {err('oauth.clientSecret')}
          </div>
          <div className="field">
            <label htmlFor={ids.scopes}>Scopes</label>
            <input id={ids.scopes} className="input mono" value={d.scopes} autoComplete="off" spellCheck={false} onChange={(e) => set('scopes', e.target.value)} />
            <span className="hint">What this platform asks the vendor for, separated by spaces.</span>
            {err('scopes')}
          </div>
          <div className="field">
            <label htmlFor={ids.groups}>Allowed groups</label>
            <input id={ids.groups} className="input mono" value={d.groups} autoComplete="off" spellCheck={false} onChange={(e) => set('groups', e.target.value)} />
            <span className="hint">
              Members of these groups may use it, separated by commas. * means every member. Empty means nobody, admins included.
            </span>
            {err('allowedGroups')}
          </div>
          {existing && <SharedAccount c={existing} />}
          <ToolModes
            tools={cur?.tools}
            modes={d.modes}
            onChange={(m) => set('modes', m)}
            refresh={
              cur && (
                <RefreshTools
                  id={cur.id}
                  onFresh={(c) => {
                    setFresh(c)
                    setD((x) => withTools(x, c.tools))
                  }}
                />
              )
            }
          />
          <div className="field fit">
            <Switch label={d.enabled ? 'On' : 'Off'} name="Turned on" checked={d.enabled} onChange={(on) => set('enabled', on)} />
            <span className="hint">Off, no agent sees its tools and nobody can connect to it.</span>
          </div>
          {existing && asking ? (
            <InlineConfirm
              title={`Remove ${existing.name}?`}
              body="Everyone's connection to it is removed and agents lose its tools at once. This cannot be undone."
              confirm="Remove"
              icon={Trash2}
              danger
              busy={remove.isPending}
              error={remove.isError ? remove.error : undefined}
              onConfirm={() => remove.mutate(existing.id, { onSuccess: () => done() })}
              onCancel={() => {
                remove.reset()
                cancel()
              }}
            />
          ) : (
            <div className="row tok-form-act con-act">
              {existing && (
                <Button ref={trigger} variant="ghost" icon={Trash2} className="con-remove" onClick={ask}>
                  Remove connector
                </Button>
              )}
              <Button variant="ghost" onClick={() => done()}>
                Cancel
              </Button>
              <Button type="submit" variant="primary" disabled={save.isPending}>
                {existing ? 'Save' : 'Add connector'}
              </Button>
            </div>
          )}
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** The catalogue to start from, or an empty form for any MCP server. */
/** How many people connected their own account. */
function connectionsOf(c: AdminConnector): { text: string; tone: 'ok' | 'warn' | 'off' } {
  if (c.oauth.serverMoved) {
    return { text: 'Its server now sends sign-ins to another server: nobody can connect until you check and save it', tone: 'warn' }
  }
  if (c.oauth.clientStatus === 'rejected') {
    return { text: 'OAuth client rejected by the vendor at a sign-in: check the client id and secret and save them again', tone: 'warn' }
  }
  const n = c.connections
  return { text: n === 0 ? 'Nobody connected yet' : n === 1 ? '1 person connected' : `${n} people connected`, tone: n > 0 ? 'ok' : 'off' }
}

function ConnectorRow({ c, onEdit, onError }: { c: AdminConnector; onEdit: () => void; onError: (msg: string) => void }) {
  const update = useUpdateConnector()
  const conn = connectionsOf(c)
  const turn = (enabled: boolean) => {
    // Turning on a connector whose sign-in server moved trusts the new
    // server and disconnects everyone: the form says so and asks for the
    // secret, so the switch opens it instead of saving at once.
    if (enabled && c.oauth.serverMoved) return onEdit()
    update.mutate({ id: c.id, body: inputOf({ ...draftOf(c), enabled }, '', c.rev) }, { onError: (err) => onError(problemText(err)) })
  }
  return (
    <tr>
      <th scope="row">
        <div className="atable-app">
          <ConnectorLogo catalogId={c.catalogId} />
          <div className="atable-name">
            <b>{c.name}</b>
            <span className="mono faint small">{c.slug}</span>
            <span className={`small con-status ${conn.tone}`}>{conn.text}</span>
            {c.shared && (
              <span className={`small con-status ${c.shared.state === 'connected' ? 'ok' : 'warn'}`}>
                Shared account for {(c.shared.groups ?? []).join(', ') || 'nobody yet'}
              </span>
            )}
          </div>
        </div>
      </th>
      <td>
        <Switch label={c.enabled ? 'On' : 'Off'} name={`Turn on ${c.name}`} checked={c.enabled} disabled={update.isPending} onChange={turn} />
      </td>
      <td className="col-act">
        <Button size="sm" variant="ghost" icon={Pencil} aria-label={`Edit ${c.name}`} onClick={onEdit}>
          <span className="atable-act-label">Edit</span>
        </Button>
      </td>
    </tr>
  )
}

// A catalogue entry no connector was made from yet: one click opens its form.
function SetupRow({ e, disabled, onSetUp }: { e: CatalogEntry; disabled: boolean; onSetUp: () => void }) {
  return (
    <tr>
      <th scope="row">
        <div className="atable-app">
          <ConnectorLogo catalogId={e.id} />
          <div className="atable-name">
            <b>{e.name}</b>
          </div>
        </div>
      </th>
      <td className="faint">Not set up</td>
      <td className="col-act">
        <Button size="sm" icon={Plus} aria-label={`Set up ${e.name}`} disabled={disabled} onClick={onSetUp}>
          <span className="atable-act-label">Set up</span>
        </Button>
      </td>
    </tr>
  )
}

type Open = { kind: 'new'; entry: CatalogEntry | null } | { kind: 'edit'; id: string } | null

const INTRO = 'Connectors let agents use other services, such as Slack or GitHub, through this platform. Agents never see a password or token. Tools that write become plans their owner approves.'

/**
 * Admin, Connectors (platform admins): the MCP servers agents may reach
 * through Tapas (each person connects their own account, or uses a shared
 * one an admin connected for their group), and which of their
 * tools only read.
 */
export function AdminConnectors() {
  const admin = useIsAdmin()
  const q = useConnectors(admin)
  const cat = useConnectorCatalog(admin)
  const [open, setOpenState] = useState<Open>(null)
  // The open form is made again only after a save that conflicted, once the
  // list holds a newer rev than the one that save sent; any other change to
  // the connector leaves it, and what was typed, alone.
  const [conflictedRev, setConflictedRev] = useState<string>()
  const [formGen, setFormGen] = useState(0)
  // A save that failed outside the form: a change someone else made first, or a switch in the list.
  const [notice, setNotice] = useState('')
  // What the last save had to say.
  const [note, setNote] = useState('')
  const setOpen = (o: Open) => {
    setOpenState(o)
    setNotice('')
    setNote('')
  }
  if (!admin) return null
  if (q.isError)
    return (
      <SettingsPage label="Connectors" intro={INTRO}>
        <Banner tone="err" title={problemText(q.error)} />
      </SettingsPage>
    )
  if (!q.data)
    return (
      <SettingsPage label="Connectors" intro={INTRO}>
        <div className="muted">Loading</div>
      </SettingsPage>
    )
  const list = q.data
  const redirectPrefix = cat.data?.redirectUriPrefix
  const editing = open?.kind === 'edit' ? list.find((c) => c.id === open.id) : undefined
  if (editing && conflictedRev !== undefined && editing.rev !== conflictedRev) {
    setConflictedRev(undefined)
    setFormGen((g) => g + 1)
  }
  const close = (said?: string) => {
    setOpen(null)
    setNote(said ?? '')
  }
  const rows = listRows(list, cat.data?.items ?? [])
  return (
    <SettingsPage label="Connectors" intro={INTRO}>
      {notice && !open && <Banner tone="err" title={notice} />}
      {note && <Banner tone="info" title={note} />}
      {cat.isError && <Banner tone="err" title={problemText(cat.error)} />}
      {open?.kind === 'new' && (
        <ConnectorForm start={draftFrom(open.entry)} entry={open.entry} redirectPrefix={redirectPrefix} notice={notice} onDone={close} onConflict={setNotice} />
      )}
      {editing && (
        <ConnectorForm
          key={`${editing.id}:${formGen}`}
          start={withTools(draftOf(editing), editing.tools)}
          existing={editing}
          redirectPrefix={redirectPrefix}
          notice={notice}
          onDone={close}
          onConflict={(msg, rev) => {
            setNotice(msg)
            setConflictedRev(rev)
          }}
        />
      )}
      <div className="card atable-wrap">
        <table className="atable">
          <caption className="sr-only">Connectors</caption>
          <thead>
            <tr>
              <th scope="col">Connector</th>
              <th scope="col">Status</th>
              <th scope="col" className="col-act">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) =>
              r.kind === 'connector' ? (
                <ConnectorRow key={r.c.id} c={r.c} onEdit={() => setOpen({ kind: 'edit', id: r.c.id })} onError={setNotice} />
              ) : (
                <SetupRow key={`catalog-${r.e.id}`} e={r.e} disabled={open !== null} onSetUp={() => setOpen({ kind: 'new', entry: r.e })} />
              ),
            )}
          </tbody>
        </table>
      </div>
      <div className="row">
        <Button icon={Plus} disabled={open !== null} onClick={() => setOpen({ kind: 'new', entry: null })}>
          Add a custom MCP server
        </Button>
      </div>
    </SettingsPage>
  )
}


type ListRow = { kind: 'connector'; c: AdminConnector } | { kind: 'catalog'; e: CatalogEntry }

// Every catalogue entry in catalogue order, as the connectors made from it or,
// when there are none, as an entry to set up; then the custom connectors.
function listRows(list: AdminConnector[], catalog: CatalogEntry[]): ListRow[] {
  const ids = new Set(catalog.map((e) => e.id))
  const rows: ListRow[] = []
  for (const e of catalog) {
    const made = list.filter((c) => c.catalogId === e.id)
    if (made.length === 0) rows.push({ kind: 'catalog', e })
    for (const c of made) rows.push({ kind: 'connector', c })
  }
  for (const c of list) if (!ids.has(c.catalogId)) rows.push({ kind: 'connector', c })
  return rows
}
