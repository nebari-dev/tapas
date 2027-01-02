import type { MyConnector, MyShared } from '../api'

/** What to say where a service gave no name for the account behind a sign-in or a key. */
export const UNNAMED_ACCOUNT = 'The service did not say which account this is.'

/** The shared account the person's calls to c use, as they chose; undefined while they use their own, 'gone' when the one they chose is no longer open to them. */
export function sharedInUse(c: MyConnector): MyShared | 'gone' | undefined {
  if (!c.using) return undefined
  return c.shared?.find((s) => s.id === c.using) ?? 'gone'
}

/** Whether calls to c have an account the service still accepts: the person's own, or the shared one they chose. */
export function hasWorkingAccount(c: MyConnector): boolean {
  const s = sharedInUse(c)
  if (s === 'gone') return false
  return s ? s.state === 'connected' || s.state === 'unavailable' : c.connected && c.status !== 'needs_reauth'
}
