import { Power } from 'lucide-react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { InlineConfirm, useAsking } from '../../components/InlineConfirm'
import { More } from '../../components/More'
import { useAgentAccess, useRevokeAgentAccess } from '../../lib/queries'
import { SettingsPage } from './SettingsPage'

const DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })

/** "30 Nov 2026"; the text as it came when it is not a time. */
export function agentSince(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : DAY.format(d)
}

/**
 * Settings, Acting for you: whether the coding agents a person runs can act
 * for them, and a way to turn that off until the next sign-in. Nothing shows
 * while the platform switch is off.
 */
export function AgentAccess() {
  const q = useAgentAccess()
  const revoke = useRevokeAgentAccess()
  const { asking, trigger, ask, cancel, close } = useAsking()
  const s = q.data
  if (!s?.enabled) return null
  // In person mode (allAI) the switch covers every AI call made as the person.
  const all = s.allAI
  return (
    <SettingsPage label={all ? 'AI acting for you' : 'Acting for you in other services'} intro={all ? 'Whether AI on this platform may act as you.' : 'Whether your coding agents may act as you in other services.'}>
      <Card className="pad stack-sm">
        {s.blocked ? (
          <p className="tight">{`An admin turned off ${all ? 'your AI' : 'agent'} access${all ? '' : ' for you'}. Ask them if you need it back.`}</p>
        ) : s.active ? (
          <>
            <p className="tight">
              {all
                ? "When you sign in, this app may act for you: all AI that uses your access runs as you, including your coding agents, chat, apps, scheduled jobs and the platform's AI features"
                : 'When you sign in, this app may act for you: your coding agents can use your access in other services'}
              {s.since ? `, since ${agentSince(s.since)}` : ''}. Signing out of this app does not turn it off, so {all ? 'AI keeps working' : 'agents keep working'}.
            </p>
            {!asking && (
              <div className="row">
                <Button ref={trigger} icon={Power} onClick={ask}>
                  Turn off for this session
                </Button>
              </div>
            )}
            {asking && (
              <InlineConfirm
                title={all ? 'Turn off all AI?' : 'Turn off agent access?'}
                body={
                  all
                    ? "All AI made as you, including coding agents, chat, apps, scheduled jobs and the platform's AI features, stops now. It turns off until your next sign-in, which can happen without a click."
                    : 'Agents stop acting for you now. It turns off until your next sign-in, which can happen without a click.'
                }
                details="This also signs you out, and the next sign-in can turn it on again."
                confirm="Turn off"
                icon={Power}
                danger
                busy={revoke.isPending}
                error={revoke.isError ? revoke.error : undefined}
                onConfirm={() => revoke.mutate(undefined, { onSuccess: close })}
                onCancel={() => {
                  revoke.reset()
                  cancel()
                }}
              />
            )}
            <More closed="What turning it off does" open="Hide">
              <p className="tight muted small">
                {all ? 'Turning it off turns off all AI for you' : 'Turning it off turns it off'} for this session and signs you out. It lasts until your next sign-in, which can be automatic: a
                sign-in that collects it turns it on again.
              </p>
            </More>
          </>
        ) : (
          <p className="tight">{all ? 'AI' : 'Agents'} cannot act for you yet. Sign out and in again to turn it on.</p>
        )}
      </Card>
    </SettingsPage>
  )
}
