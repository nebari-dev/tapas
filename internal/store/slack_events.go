package store

import (
	"context"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SlackEventsKept is how long a Slack event id is remembered. Slack retries
// a delivery three times within the hour.
const SlackEventsKept = 24 * time.Hour

// SlackEvents is the slack_events table: the Slack event ids already taken.
type SlackEvents struct{ s *Store }

// SlackEvents returns the slack_events table.
func (s *Store) SlackEvents() *SlackEvents { return &SlackEvents{s} }

// First records the event id as taken at now and reports whether this
// caller is the first to take it, on any replica. Ids older than
// SlackEventsKept are forgotten first.
func (x *SlackEvents) First(ctx context.Context, id string, now time.Time) (bool, error) {
	if _, err := x.s.q.SweepSlackEvents(ctx, dbtime.From(now.Add(-SlackEventsKept))); err != nil {
		return false, err
	}
	n, err := x.s.q.InsertSlackEvent(ctx, sqlcgen.InsertSlackEventParams{EventID: id, TakenAt: dbtime.From(now)})
	return n == 1, err
}
