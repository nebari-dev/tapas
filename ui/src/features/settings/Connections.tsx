import { Link2, RefreshCw, Unlink } from 'lucide-react'
import { useState } from 'react'
import type { MyConnector } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { InlineConfirm, useAsking } from '../../components/InlineConfirm'
import { ConnectorLogo } from '../../components/KindLogo'
import { Segmented } from '../../components/Segmented'
import { ApiError, problemText } from '../../lib/http'
import { useCheckConnection, useChooseConnection, useConnectAccount, useDisconnectAccount, useMyConnectors } from '../../lib/queries'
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
      if (c.shared?.inUse) {
        return c.shared.state === 'connected'
          ? { text: 'Uses the shared account', tone: 'ok', action: 'connect' }
          : { text: 'The shared account needs an admin to reconnect it', tone: 'warn', action: 'connect' }
      }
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

function ConnectionRow({ c, onError }: { c: MyConnector; onError: (msg: string) => void }) {
  const connect = useConnectAccount()
  const disconnect = useDisconnectAccount()
  const check = useCheckConnection()
  const choose = useChooseConnection()
  const { asking, trigger, ask, cancel, close } = useAsking()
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
        {tools && <span className="faint small con-tools-line">{tools}</span>}
        {c.shared && <span className="faint small">Shared with your group: everyone in it sees what this account can see.</span>}
        {c.shared && c.connected && (
          <div className="row">
            <span className="faint small">Calls use</span>
            <Segmented
              label={`Account ${c.name} uses`}
              value={c.shared.inUse ? 'shared' : 'own'}
              options={[
                { value: 'own', label: 'Mine', disabled: choose.isPending },
                { value: 'shared', label: 'Shared', disabled: choose.isPending },
              ]}
              onChange={(v) => {
                if ((v === 'shared') === c.shared?.inUse) return
                onError('')
                choose.mutate({ id: c.id, shared: v === 'shared' }, { onError: (err) => onError(problemText(err)) })
              }}
            />
          </div>
        )}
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
          body={`Your agents stop using ${c.name} as you at once. ${shortName(brand().name)} asks ${c.name} to forget the sign-in and deletes it here. You can connect again any time.`}
          confirm="Disconnect"
          icon={Unlink}
          danger
          busy={disconnect.isPending}
          error={disconnect.isError ? disconnect.error : undefined}
          onConfirm={() => disconnect.mutate(c.id, { onSuccess: close })}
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
  return (
    <SettingsPage
      label="Connected accounts"
      intro={`Connect your accounts at other services so your agents can use them as you, through ${shortName(brand().name)}. Agents never see your password or token, and anything that changes something waits for you to approve it.`}
    >
      {error && <Banner tone="err" title={error} />}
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
    </SettingsPage>
  )
}
