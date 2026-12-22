// Time zones for a schedule, by their current IANA names.

/**
 * Zones IANA renamed that browsers still list under the old name (ICU keeps
 * old ids stable). Kubernetes accepts both; people look for the current one.
 */
const RENAMED: Record<string, string> = {
  'Africa/Asmera': 'Africa/Asmara',
  'America/Godthab': 'America/Nuuk',
  'Asia/Calcutta': 'Asia/Kolkata',
  'Asia/Katmandu': 'Asia/Kathmandu',
  'Asia/Rangoon': 'Asia/Yangon',
  'Asia/Saigon': 'Asia/Ho_Chi_Minh',
  'Atlantic/Faeroe': 'Atlantic/Faroe',
  'Europe/Kiev': 'Europe/Kyiv',
}

/** Every IANA zone the browser knows under its current name, plus UTC and the current value, sorted. */
export function zoneChoices(current: string): string[] {
  const all = new Set(Intl.supportedValuesOf('timeZone').map((z) => RENAMED[z] ?? z))
  all.add('UTC')
  if (current) all.add(current)
  return [...all].sort()
}

export const localZone = (): string => {
  try {
    const z = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
    return RENAMED[z] ?? z
  } catch {
    return 'UTC'
  }
}
