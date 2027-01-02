import { getAnalytics, type AnalyticsView } from '../api'
// Configures the API client (base URL, errors) before the first request.
import './http'

let settings: Promise<AnalyticsView | undefined> = Promise.resolve(undefined)

/** Asks the server where page views go. Nothing waits for it but the page views themselves. */
export function loadAnalytics(): Promise<unknown> {
  settings = getAnalytics().then(
    ({ data }) => data,
    () => undefined,
  )
  return settings
}

/**
 * Tells the install's Umami server that a page was opened, where it has one.
 *
 * Tapas sends this itself rather than load Umami's script.js, which would run
 * with everything the signed-in person may do, and would send the page's title
 * and whole address. page is a route's pattern (/apps/:name), so no name, id,
 * title or query leaves the browser. A failure is nobody's concern: a blocker
 * or an outage only means the view is not counted.
 */
export async function sendPageView(page: string): Promise<void> {
  const to = await settings
  if (!to?.url || !to.websiteId) return
  try {
    await fetch(`${to.url}/api/send`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'omit',
      referrerPolicy: 'no-referrer',
      keepalive: true,
      body: JSON.stringify({
        type: 'event',
        payload: {
          website: to.websiteId,
          hostname: window.location.hostname,
          url: page,
          language: navigator.language,
          screen: `${window.screen.width}x${window.screen.height}`,
        },
      }),
    })
  } catch {
    // Not counted.
  }
}
