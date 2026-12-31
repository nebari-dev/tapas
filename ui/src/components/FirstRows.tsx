import { useState } from 'react'
import { Button } from './Button'

// How many rows a list draws at a time: one of tens of thousands would hold the page.
const ROWS = 200

/** The first rows of a list, and under them, while there are more, how many there are and a button for the next. */
export function useFirstRows<T>(rows: T[]) {
  const [upTo, setUpTo] = useState(ROWS)
  const left = rows.length - upTo
  return {
    first: rows.slice(0, upTo),
    more:
      left > 0 ? (
        <p className="more-rows muted small">
          <span>{`Showing ${upTo} of ${rows.length} values.`}</span>
          <Button size="sm" onClick={() => setUpTo(upTo + ROWS)}>
            Show {Math.min(left, ROWS)} more
          </Button>
        </p>
      ) : null,
  }
}
