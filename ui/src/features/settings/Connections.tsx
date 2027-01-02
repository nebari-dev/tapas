import { Link2, RefreshCw, Unlink } from 'lucide-react'
import { useId, useState } from 'react'
import { useSearchParams } from 'react-router'
import type { AccessEnded, MyConnector, MyShared } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { InlineConfirm, useAsking } from '../../components/InlineConfirm'
import { ConnectorLogo } from '../../components/KindLogo'
import { ApiError, problemText } from '../../lib/http'
import { useCheckConnection, useChooseConnection, useConnectAccount, useDisconnectAccount, useMyConnectors } from '../../lib/queries'
import { sharedInUse, UNNAMED_ACCOUNT } from '../../lib/sharedAccount'
import { visibleText } from '../../lib/visibleText'
import { AccessEndedNote } from './AccessEndedNote'
import { AppAsk, AppConsents } from './AppAccess'
import { SettingsPage } from './SettingsPage'
import { brand, shortName } from '../../lib/brand'

/** "2 Nov 2026". */
function day(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' }).format(d)
}

/** "2 Nov 2026, 14:03" on the reader's clock. */
function dayTime(iso: string): string {
  const d = new Date(iso)
  const f = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  return Number.isNaN(d.getTime()) ? iso : f.format(d)
}

type Status = { text: string; tone: 'ok' | 'warn' | 'off'; action?: 'connect' | 'reconnect' }

/** What the person sees as the connection's state, its tone, and the button that fixes it. */
function statusOf(c: MyConnector): Status {
  switch (c.state) {
    case 'not_connected':
      return { text: 'Not connected', tone: 'off', action: 'connect' }
    case 'connected': {
      const since = c.stateSince ?? c.connectedAt
      return { text: since ? `Connected since ${day(since)}` : 'Connected', tone: 'ok' }
    }
    case 'needs_reconnect':
      return { text: 'Needs reconnecting: the service no longer accepts it', tone: 'warn', action: 'reconnect' }
    case 'settings_changed':
      return { text: "Needs reconnecting: the connector's settings changed since you connected", tone: 'warn', action: 'reconnect' }
    case 'unavailable': {
      const tried = c.stateSince ? `. Last tried ${dayTime(c.stateSince)}` : ''
      return { text: `Not working right now: the service did not answer${tried}`, tone: 'warn' }
    }
  }
}

/** "Tools: a, b; c asks you first", with each tool's name as the connector's server calls it. */
function toolsLine(c: MyConnector): string {
  const tools = c.tools ?? []
  if (tools.length === 0) return ''
  const bare = (n: string) => (n.startsWith(`${c.slug}__`) ? n.slice(c.slug.length + 2) : n)
  const reads = tools.filter((t) => t.mode === 'read').map((t) => bare(t.name))
  const writes = tools.filter((t) => t.mode === 'write').map((t) => bare(t.name))
  const parts = [reads.join(', '), writes.length ? `${writes.join(', ')} ${writes.length === 1 ? 'asks' : 'ask'} you first` : ''].filter(Boolean)
  return `Tools: ${parts.join('; ')}`
}

const sharedStates: Record<MyShared['state'], string> = {
  connected: '',
  needs_reconnect: 'An admin must connect it again.',
  settings_changed: 'An admin must connect it again.',
  unavailable: 'The service did not answer the last try.',
}

/**
 * Which account the person's calls to c use: their own, or one shared with
 * them, each with the account it is. Nothing is chosen for them: without an
 * own account and without a choice, calls use none.
 */
function AccountChoice({ c, busy, onChoose }: { c: MyConnector; busy: boolean; onChoose: (shared: string) => void }) {
  const group = useId()
  const shared = c.shared ?? []
  const inUse = sharedInUse(c)
  if (shared.length === 0 && !inUse) return null
  return (
    <div role="radiogroup" aria-label={`Account your agents use for ${c.name}`} className="con-accts">
      <span className="small">Your agents use</span>
      <label className="con-acct">
        <input type="radio" name={group} checked={!c.using} disabled={busy} onChange={() => onChoose('')} />
        <span>
          Your own account{' '}
          <span className="faint small block">{c.connected ? 'The one you connected.' : 'Not connected, so calls do not work.'}</span>
        </span>
      </label>
      {shared.map((s) => (
        <label key={s.id} className="con-acct">
          <input type="radio" name={group} checked={c.using === s.id} disabled={busy} onChange={() => onChoose(s.id)} />
          <span>
            {visibleText(s.name)} (shared){' '}
            <span className="faint small block">{[s.account ? visibleText(s.account) : UNNAMED_ACCOUNT, sharedStates[s.state]].filter(Boolean).join(' ')}</span>
          </span>
        </label>
      ))}
      {inUse === 'gone' && <span className="small con-status warn">The shared account you chose is no longer open to you, so calls do not work. Choose another.</span>}
      {shared.length > 0 && <span className="faint small">A shared account is not yours: everyone it is shared with sees what it can see.</span>}
    </div>
  )
}

function ConnectionRow({ c, onError }: { c: MyConnector; onError: (msg: string) => void }) {
  const connect = useConnectAccount()
  const disconnect = useDisconnectAccount()
  const check = useCheckConnection()
  const choose = useChooseConnection()
  const { asking, trigger, ask, cancel, close } = useAsking()
  const [ended, setEnded] = useState<AccessEnded>()
  const st = statusOf(c)
  const tools = toolsLine(c)
  const go = () => {
    onError('')
    connect.mutate(c.id, { onSuccess: (url) => window.location.assign(url), onError: (err) => onError(problemText(err)) })
  }
  return (
    <li className="con-row" aria-label={c.name}>
      <ConnectorLogo catalogId={c.catalogId} />
      <div className="con-main">
        <h3 className="con-name">{c.name}</h3>
        <span className={`con-status ${st.tone}`}>{st.text}</span>
        {ended && !c.connected && <AccessEndedNote ended={ended} service={c.name} />}
        {tools && <span className="faint small con-tools-line">{tools}</span>}
        <AccountChoice
          c={c}
          busy={choose.isPending}
          onChoose={(shared) => {
            onError('')
            choose.mutate({ id: c.id, shared }, { onError: (err) => onError(problemText(err)) })
          }}
        />
      </div>
      <div className="con-row-act row">
        {c.connected && (
          <Button
            size="sm"
            variant="ghost"
            icon={RefreshCw}
            aria-label={`Check ${c.name}`}
            disabled={check.isPending}
            onClick={() => {
              onError('')
              check.mutate(c.id, { onError: (err) => onError(problemText(err)) })
            }}
          >
            Check
          </Button>
        )}
        {c.connected && !asking && (
          <Button ref={trigger} size="sm" variant="ghost" icon={Unlink} aria-label={`Disconnect ${c.name}`} onClick={ask}>
            Disconnect
          </Button>
        )}
        {st.action && (
          <Button
            size="sm"
            variant={st.action === 'reconnect' ? 'primary' : undefined}
            icon={Link2}
            aria-label={`${st.action === 'reconnect' ? 'Reconnect' : 'Connect'} ${c.name}`}
            disabled={connect.isPending}
            onClick={go}
          >
            {st.action === 'reconnect' ? 'Reconnect' : 'Connect'}
          </Button>
        )}
      </div>
      {asking && (
        <InlineConfirm
          title={`Disconnect ${c.name}?`}
          body={`Your agents stop using ${c.name} as you at once. ${shortName(brand().name)} deletes the sign-in here and asks ${c.name} to forget it, unless another connected account would stop too. You can connect again any time.`}
          confirm="Disconnect"
          icon={Unlink}
          danger
          busy={disconnect.isPending}
          error={disconnect.isError ? disconnect.error : undefined}
          onConfirm={() => 
            disconnect.mutate(c.id, {
              onSuccess: (how) => {
                setEnded(how)
                close()
              },
            })
          }
          onCancel={() => {
            disconnect.reset()
            cancel()
          }}
        />
      )}
    </li>
  )
}

/** The list answers 409 only when connectors are off on the platform. */
const isOff = (err: unknown) => err instanceof ApiError && err.status === 409

/** Settings, Connected accounts: every connector the person may use, and their own sign-in to each. */
export function Connections() {
  const q = useMyConnectors()
  const [error, setError] = useState('')
  const list = q.data ?? []
  const [params, setParams] = useSearchParams()
  const app = params.get('app') ?? ''
  return (
    <SettingsPage
      label="Connected accounts"
      intro={`Connect your accounts at other services so your agents can use them as you, through ${shortName(brand().name)}. Agents never see your password or token, and anything that changes something waits for you to approve it.`}
    >
      {error && <Banner tone="err" title={error} />}
      {app && (
        <AppAsk
          id={app}
          onDone={() =>
            setParams((p) => {
              p.delete('app')
              return p
            })
          }
        />
      )}
      {isOff(q.error) ? (
        <EmptyState title="Connectors are not turned on" body="An admin turns them on for this platform. Then the services you may use show here to connect." />
      ) : q.isError ? (
        <Banner tone="err" title={problemText(q.error)} />
      ) : q.isPending ? (
        <div className="muted">Loading</div>
      ) : list.length === 0 ? (
        <EmptyState title="No connectors yet" body="When an admin adds a service you may use, such as Slack or GitHub, it shows here to connect." />
      ) : (
        <Card>
          <ul className="con-list" aria-label="Connected accounts">
            {list.map((c) => (
              <ConnectionRow key={c.id} c={c} onError={setError} />
            ))}
          </ul>
        </Card>
      )}
      <AppConsents />
    </SettingsPage>
  )
}
