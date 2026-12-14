import { Power } from 'lucide-react'
import { useState } from 'react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { More } from '../../components/More'
import { useAgentAccess, useRevokeAgentAccess } from '../../lib/queries'
import { SettingsSection } from './SettingsPage'

const DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })

/** "30 Nov 2026"; the text as it came when it is not a time. */
export function agentSince(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : DAY.format(d)
}

/**
 * Settings, agent access: whether the coding agents a person runs can act for
 * them, and a way to turn that off until the next sign-in. Nothing shows
 * while the platform switch is off.
 */
export function AgentAccess() {
  const q = useAgentAccess()
  const revoke = useRevokeAgentAccess()
  const [asking, setAsking] = useState(false)
  const s = q.data
  if (!s?.enabled) return null
  return (
    <SettingsSection part="trust" title="Acting for you in other services">
      <Card className="pad stack-sm">
        {s.blocked ? (
          <p className="tight">An admin turned off agent access for you. Ask them if you need it back.</p>
        ) : s.active ? (
          <>
            <p className="tight">
              When you sign in, this app may act for you: your coding agents can use your access in other services
              {s.since ? `, since ${agentSince(s.since)}` : ''}. Signing out of this app does not turn it off, so agents keep working.
            </p>
            <div className="row">
              <Button icon={Power} onClick={() => setAsking(true)}>
                Turn off for this session
              </Button>
            </div>
            <More closed="What turning it off does" open="Hide">
              <p className="tight muted small">
                Turning it off turns it off for this session and signs you out. It lasts until your next sign-in, which can be automatic: a
                sign-in that collects it turns it on again.
              </p>
            </More>
          </>
        ) : (
          <p className="tight">Agents cannot act for you yet. Sign out and in again to turn it on.</p>
        )}
      </Card>
      {asking && (
        <Confirm
          title="Turn off agent access?"
          body="Agents stop acting for you now. It turns off until your next sign-in, which can happen without a click."
          details="This also signs you out, and the next sign-in can turn it on again."
          confirm="Turn off"
          icon={Power}
          danger
          busy={revoke.isPending}
          error={revoke.isError ? revoke.error : undefined}
          onConfirm={() => revoke.mutate(undefined, { onSuccess: () => setAsking(false) })}
          onCancel={() => setAsking(false)}
        />
      )}
    </SettingsSection>
  )
}
