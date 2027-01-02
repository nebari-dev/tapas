import { useState } from 'react'
import { Button } from './Button'

// How many rows a list draws at a time: one of tens of thousands would hold the page.
const ROWS = 200

/** Whether a list of n rows is not all shown at first: nothing in it is approved until the person has shown the rest. */
export const longList = (n = 0) => n > ROWS

/** Why the button that approves is off meanwhile. */
export const SHOW_ALL_FIRST = 'To approve, first show all the values.'

/**
 * The first rows of a list, and under them, while there are more, how many
 * there are and a button for the next. onAll hears that a long list
 * (longList) is all shown.
 */
export function useFirstRows<T>(rows: T[], onAll?: () => void) {
  const [upTo, setUpTo] = useState(ROWS)
  const left = rows.length - upTo
  return {
    first: rows.slice(0, upTo),
    more:
      left > 0 ? (
        <p className="more-rows muted small">
          <span>{`Showing ${upTo} of ${rows.length} values.`}</span>
          <Button
            size="sm"
            onClick={() => {
              setUpTo(upTo + ROWS)
              if (left <= ROWS) onAll?.()
            }}
          >
            Show {Math.min(left, ROWS)} more
          </Button>
        </p>
      ) : null,
  }
}
