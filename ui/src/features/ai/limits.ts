// The limit routes of slice 27 (contracts T14 and T15), called by hand until
// they are in ui/openapi.json. Once `make openapi && pnpm gen:api` has them,
// swap each call here for its generated function and take the types from
// '../../api'; nothing outside this file names a path or a body shape.
import { client } from '../../api/client.gen'

/** The caller's spend and limit for the month (GET /api/ai/limit). Shared mode answers enabled false and nothing else. */
export interface ModelLimit {
  enabled: boolean
  over?: boolean
  /** Decimal US dollars. */
  spent?: string
  /** Decimal US dollars; empty or absent when there is no limit. */
  limit?: string | null
  source?: 'person' | 'group' | 'default' | 'none'
  resetsAt?: string
}

/** A limit as the pack stores it: decimal US dollars, or null for an entry that says "no limit". */
export type LimitValue = string | null

export interface GroupLimit {
  group: string
  limit: LimitValue
}

export interface PersonLimit {
  /** The person's `sub` at the identity provider. */
  subject: string
  username?: string
  limit: LimitValue
}

/** Every limit set in the pack (GET /api/admin/ai/limits). No default entry means no limit by default. */
export interface AdminLimitSet {
  default?: { limit: LimitValue } | null
  groups?: GroupLimit[] | null
  people?: PersonLimit[] | null
}

const JSON_BODY = { 'Content-Type': 'application/json' }

export async function getModelLimit(): Promise<ModelLimit> {
  return (await client.get<{ 200: ModelLimit }, unknown, true>({ url: '/api/ai/limit', throwOnError: true })).data
}

export async function adminGetLimits(): Promise<AdminLimitSet> {
  return (await client.get<{ 200: AdminLimitSet }, unknown, true>({ url: '/api/admin/ai/limits', throwOnError: true })).data
}

export async function adminSetDefaultLimit(limit: LimitValue): Promise<void> {
  await client.put<{ 200: unknown }, unknown, true>({ url: '/api/admin/ai/limits/default', body: { limit }, headers: JSON_BODY, throwOnError: true })
}

export async function adminRemoveDefaultLimit(): Promise<void> {
  await client.delete<{ 204: void }, unknown, true>({ url: '/api/admin/ai/limits/default', throwOnError: true })
}

export async function adminSetGroupLimit(body: GroupLimit): Promise<void> {
  await client.put<{ 200: unknown }, unknown, true>({ url: '/api/admin/ai/limits/groups', body, headers: JSON_BODY, throwOnError: true })
}

/** The group travels in the query, so a nested path such as /org/team-a needs no path escaping. */
export async function adminRemoveGroupLimit(group: string): Promise<void> {
  await client.delete<{ 204: void }, unknown, true>({ url: '/api/admin/ai/limits/groups', query: { group }, throwOnError: true })
}

export async function adminSetPersonLimit(body: { subject: string; limit: LimitValue; name?: string }): Promise<void> {
  await client.put<{ 200: unknown }, unknown, true>({ url: '/api/admin/ai/limits/people', body, headers: JSON_BODY, throwOnError: true })
}

export async function adminRemovePersonLimit(subject: string): Promise<void> {
  await client.delete<{ 204: void }, unknown, true>({ url: '/api/admin/ai/limits/people', query: { subject }, throwOnError: true })
}

const USD = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' })

/** "$12.50" for a decimal amount; the text as it came when it is not a number. */
export function dollars(amount: string): string {
  const n = Number(amount)
  return amount.trim() !== '' && Number.isFinite(n) ? USD.format(n) : amount
}

/** A limit in words: "$10.00", or "No limit" when there is none. */
export function limitWords(limit: LimitValue | undefined): string {
  return limit ? dollars(limit) : 'No limit'
}

/** An amount as the pack takes it: digits with at most one decimal point, such as 0, 10 or 10.50. */
export function isAmount(text: string): boolean {
  return /^\d+(\.\d+)?$/.test(text)
}
