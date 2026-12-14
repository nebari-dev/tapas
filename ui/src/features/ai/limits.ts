// Formatting for the AI spending limits. The calls and their types are the
// generated client's (getAiLimit, adminListAiLimits and the adminSetAiLimit*
// and adminDeleteAiLimit* functions in '../../api').

/** A limit as the pack stores it: decimal US dollars, or null for an entry that says "no limit". */
export type LimitValue = string | null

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
