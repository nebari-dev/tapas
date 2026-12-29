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

// SlackEvents is the slack_events table: the Slack event ids already taken,
// and the body of each until it is done, so a gateway that stops before an
// event is answered leaves it to another.
type SlackEvents struct{ s *Store }

// SlackEvents returns the slack_events table.
func (s *Store) SlackEvents() *SlackEvents { return &SlackEvents{s} }

// SlackEvent is an event taken again (Claim).
type SlackEvent struct {
	ID      string
	Payload []byte
	// Tries counts this one.
	Tries int
}

// Take records the event id as taken at now, with its payload, held by the
// caller for hold, and reports whether this caller is the first to take
// it, on any replica. Ids older than SlackEventsKept are forgotten first.
func (x *SlackEvents) Take(ctx context.Context, id string, payload []byte, now time.Time, hold time.Duration) (bool, error) {
	if _, err := x.s.q.SweepSlackEvents(ctx, dbtime.From(now.Add(-SlackEventsKept))); err != nil {
		return false, err
	}
	n, err := x.s.q.InsertSlackEvent(ctx, sqlcgen.InsertSlackEventParams{
		EventID: id, TakenAt: dbtime.From(now), Payload: string(payload), HeldUntil: dbtime.From(now.Add(hold)),
	})
	return n == 1, err
}

// Hold keeps the event id, not done yet, its taker's until until.
func (x *SlackEvents) Hold(ctx context.Context, id string, until time.Time) error {
	_, err := x.s.q.HoldSlackEvent(ctx, sqlcgen.HoldSlackEventParams{HeldUntil: dbtime.From(until), EventID: id})
	return err
}

// Done records the event id as done at now and forgets its payload. Its id
// is still remembered.
func (x *SlackEvents) Done(ctx context.Context, id string, now time.Time) error {
	_, err := x.s.q.FinishSlackEvent(ctx, sqlcgen.FinishSlackEventParams{DoneAt: dbtime.NullTime{Time: dbtime.From(now), Valid: true}, EventID: id})
	return err
}

// Claim takes, for hold, at most limit events not done whose hold ran out
// before now, oldest first. Each is claimed by one caller only, on any
// replica.
func (x *SlackEvents) Claim(ctx context.Context, now time.Time, hold time.Duration, limit int) ([]SlackEvent, error) {
	rows, err := x.s.q.UnheldSlackEvents(ctx, sqlcgen.UnheldSlackEventsParams{HeldUntil: dbtime.From(now), Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	var out []SlackEvent
	for _, r := range rows {
		n, err := x.s.q.ClaimSlackEvent(ctx, sqlcgen.ClaimSlackEventParams{
			HeldUntil: dbtime.From(now.Add(hold)), EventID: r.EventID, HeldUntil_2: r.HeldUntil,
		})
		if err != nil {
			return out, err
		}
		if n == 1 {
			out = append(out, SlackEvent{ID: r.EventID, Payload: []byte(r.Payload), Tries: int(r.Tries) + 1})
		}
	}
	return out, nil
}
