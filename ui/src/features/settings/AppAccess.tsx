import { Check, Undo2 } from 'lucide-react'
import type { Ask, AskCall, AskRule } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { InlineConfirm, useAsking } from '../../components/InlineConfirm'
import { ApiError, problemText } from '../../lib/http'
import { useAgreeAppCalls, useAppCallAsk, useAppCallConsents, useWithdrawAppCalls } from '../../lib/queries'
import { visibleText } from '../../lib/visibleText'
import { SettingsSection } from './SettingsPage'

/** "4 Jan 2027". */
function day(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' }).format(d)
}

/** "echo" of "fake__echo". */
const bare = (c: AskCall) => (c.tool.startsWith(`${c.connector}__`) ? c.tool.slice(c.connector.length + 2) : c.tool)

/**
 * One call in plain words: a read, a change within the owner's limits, or
 * a change the person approves each time (no rule checks what it sends).
 */
function callWords(c: AskCall, rules: AskRule[]): string {
  const where = `${visibleText(bare(c))} in ${visibleText(c.connectorName || c.connector)}`
  if (c.mode === 'read') return `Read with ${where}`
  const limits = rules.filter((r) => r.tool === c.tool)
  if (limits.length === 0) return `Change things with ${where}. You approve each change.`
  return `Change things with ${where} without asking you each time, only within its limits: ${limits.map((r) => visibleText(r.description)).join(' ')}`
}

function TakeBack({ ask, label }: { ask: Ask; label: string }) {
  const withdraw = useWithdrawAppCalls()
  const { asking, trigger, ask: open, cancel, close } = useAsking()
  const name = visibleText(ask.app.displayName)
  return (
    <>
      {!asking && (
        <Button ref={trigger} size="sm" variant="ghost" icon={Undo2} aria-label={label} onClick={open}>
          Take back
        </Button>
      )}
      {asking && (
        <InlineConfirm
          title={`Stop ${name} using your accounts?`}
          body={`Its next call as you is refused. It asks you again if you open it later.`}
          confirm="Take back"
          icon={Undo2}
          danger
          busy={withdraw.isPending}
          error={withdraw.isError ? withdraw.error : undefined}
          onConfirm={() => withdraw.mutate(ask.app.id, { onSuccess: close })}
          onCancel={() => {
            withdraw.reset()
            cancel()
          }}
        />
      )}
    </>
  )
}

/**
 * What app id asks to do as the person, from the link the app gave them:
 * which app, whose it is, each call in plain words, and Allow. Shown on
 * Connected accounts while the address names the app.
 */
export function AppAsk({ id, onDone }: { id: string; onDone: () => void }) {
  const q = useAppCallAsk(id)
  const agree = useAgreeAppCalls()
  if (q.isPending) return <div className="muted">Loading</div>
  if (q.isError) {
    const gone = q.error instanceof ApiError && (q.error.status === 404 || q.error.status === 409)
    return <Banner tone="err" title={gone ? 'This app is not available to you, or its owner has not approved what it may do.' : problemText(q.error)} />
  }
  const ask = q.data
  const name = visibleText(ask.app.displayName)
  const calls = ask.calls ?? []
  const rules = ask.rules ?? []
  return (
    <SettingsSection part="app" title={`${name} wants to use your accounts`}>
      <Card className="pad app-ask">
        <p>
          {`${visibleText(ask.app.ownerName)} made this app. It acts as you, with the accounts you connected here, and only in the ways below. Allow it only if you trust ${visibleText(ask.app.ownerName)}.`}
        </p>
        <ul className="app-ask-calls" aria-label="What it may do as you">
          {calls.map((c) => (
            <li key={c.tool}>{callWords(c, rules)}</li>
          ))}
        </ul>
        <p>{"The app gets what it reads as you, and can keep it and show it to others. The app's code can change after you allow it, and you may not be asked again."}</p>
        {ask.until && <p className="faint small">{`Its owner's approval ends ${day(ask.until)}.`}</p>}
        {agree.isError && <Banner tone="err" title={problemText(agree.error)} />}
        {ask.agreed ? (
          <div className="row app-ask-act">
            <span className="con-status ok">{`You allowed this on ${ask.agreedAt ? day(ask.agreedAt) : 'an earlier visit'}. You can take it back at any time.`}</span>
            <TakeBack ask={ask} label="Take back" />
          </div>
        ) : (
          <div className="row app-ask-act">
            <Button variant="primary" icon={Check} disabled={agree.isPending} onClick={() => agree.mutate({ id, plan: ask.plan })}>
              Allow
            </Button>
            <Button variant="ghost" onClick={onDone}>
              Not now
            </Button>
          </div>
        )}
      </Card>
    </SettingsSection>
  )
}

/** Since when app a may act as the person, and whether it can now. */
function allowedWords(a: Ask): string {
  if (!a.agreed) return 'What it may do changed: it asks you again.'
  const since = `Allowed since ${a.agreedAt ? day(a.agreedAt) : 'earlier'}.`
  return a.unavailable ? `${since} It cannot use your accounts now, but may again later unless you take it back.` : since
}

/** The apps the person let use their accounts, each with Take back; nothing where there are none. */
export function AppConsents() {
  const q = useAppCallConsents()
  const list = q.data ?? []
  if (q.isError || q.isPending || list.length === 0) return null
  return (
    <SettingsSection part="app" title="Apps that use your accounts" sub="Apps other people made that you let act as you. Take one back to stop it.">
      <Card>
        <ul className="con-list" aria-label="Apps that use your accounts">
          {list.map((a) => (
            <li key={a.app.id} className="con-row app-consent" aria-label={visibleText(a.app.displayName)}>
              <div className="con-main">
                <h3 className="con-name">{visibleText(a.app.displayName)}</h3>
                <span className={`con-status ${a.agreed && !a.unavailable ? 'ok' : 'warn'}`}>
                  {`By ${visibleText(a.app.ownerName)}. ${allowedWords(a)}`}
                </span>
              </div>
              <div className="con-row-act row">
                <TakeBack ask={a} label={`Take back ${visibleText(a.app.displayName)}`} />
              </div>
            </li>
          ))}
        </ul>
      </Card>
    </SettingsSection>
  )
}
