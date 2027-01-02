package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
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
	// Holder is the claimer's token, for Hold, Asked and Done.
	Holder string
	// Tries counts this one.
	Tries int
	// Asked is set when a holder before sent its question to the chat.
	Asked bool
	// Progress is what a holder before kept of its work (Keep), nil when
	// it kept nothing.
	Progress []byte
}

// SlackTurn is what decides when a message's turn comes (Begin): the
// conversation it is part of, and the Slack account that sent it. Message,
// when set, tells the message from others whatever event it came in.
type SlackTurn struct{ Conversation, Sender, Message string }

// Take records the event id as taken at now, with its payload, held for
// hold by the caller, and reports whether this caller is the first to take
// it, and its turn's Message, on any replica, with the token it holds it by. Ids older than
// SlackEventsKept are forgotten first.
func (x *SlackEvents) Take(ctx context.Context, id string, payload []byte, turn SlackTurn, now time.Time, hold time.Duration) (string, bool, error) {
	if _, err := x.s.q.SweepSlackEvents(ctx, dbtime.From(now.Add(-SlackEventsKept))); err != nil {
		return "", false, err
	}
	holder := rand.Text()
	n, err := x.s.q.InsertSlackEvent(ctx, sqlcgen.InsertSlackEventParams{
		EventID: id, TakenAt: dbtime.From(now), Payload: string(payload), HeldUntil: dbtime.From(now.Add(hold)), Holder: holder,
		Conversation: turn.Conversation, Sender: turn.Sender, Message: turn.Message,
	})
	return holder, n == 1, err
}

// uniqueViolation is Postgres's code for a row an index refuses: another of
// the conversation's messages began at the same moment. SQLite writes one at
// a time, so there the query itself tells.
const uniqueViolation = "23505"

// Begin reports whether it is the turn of the event id, held by holder and
// sent by sender: on any replica, the messages of one conversation have their
// turn one at a time, in the order they were taken, and one sender's at most
// atOnce. An event that had its turn keeps it until it is Done, whoever
// holds it.
func (x *SlackEvents) Begin(ctx context.Context, id, holder, sender string, atOnce int) (bool, error) {
	var n int64
	// One sender's messages begin one after the other, so that two at the
	// same moment cannot both count the turns before either.
	err := x.s.inTxFirst(ctx, func(tx *sql.Tx) error { return x.s.lockPerson(ctx, tx, "slack/"+sender) },
		func(q *sqlcgen.Queries) (_ []Change, err error) {
			n, err = q.BeginSlackEvent(ctx, sqlcgen.BeginSlackEventParams{EventID: id, Holder: holder, Column3: int64(atOnce)})
			return nil, err
		})
	if pg := (interface{ SQLState() string })(nil); errors.As(err, &pg) && pg.SQLState() == uniqueViolation {
		return false, nil
	}
	return n == 1 && err == nil, err
}

// Move makes the event id, held by holder, part of conversation, where the
// work on it goes on, with its turn when it has it.
func (x *SlackEvents) Move(ctx context.Context, id, holder, conversation string) error {
	_, err := x.s.q.MoveSlackEvent(ctx, sqlcgen.MoveSlackEventParams{Conversation: conversation, EventID: id, Holder: holder})
	return err
}

// Waits reports whether a message of conversation waits for its turn, on
// any replica.
func (x *SlackEvents) Waits(ctx context.Context, conversation string) (bool, error) {
	n, err := x.s.q.CountWaitingSlackEvents(ctx, conversation)
	return n > 0, err
}

// Card reports whether the event id is the one that shows the card of the
// plan with the stored id plan: the first to ask, on any replica, and again
// when it asks again. Cards older than SlackEventsKept are forgotten first.
func (x *SlackEvents) Card(ctx context.Context, plan, id string, now time.Time) (bool, error) {
	if _, err := x.s.q.SweepSlackPlanCards(ctx, dbtime.From(now.Add(-SlackEventsKept))); err != nil {
		return false, err
	}
	n, err := x.s.q.CardSlackPlan(ctx, sqlcgen.CardSlackPlanParams{PlanID: plan, EventID: id, CardedAt: dbtime.From(now)})
	return n == 1, err
}

// Hold keeps the event id, not done yet, holder's until until, and reports
// whether holder still held it.
func (x *SlackEvents) Hold(ctx context.Context, id, holder string, until time.Time) (bool, error) {
	n, err := x.s.q.HoldSlackEvent(ctx, sqlcgen.HoldSlackEventParams{HeldUntil: dbtime.From(until), EventID: id, Holder: holder})
	return n == 1, err
}

// Asked records that holder sent the event id's question to the chat at
// now.
func (x *SlackEvents) Asked(ctx context.Context, id, holder string, now time.Time) error {
	_, err := x.s.q.AskSlackEvent(ctx, sqlcgen.AskSlackEventParams{AskedAt: dbtime.NullTime{Time: dbtime.From(now), Valid: true}, EventID: id, Holder: holder})
	return err
}

// Keep replaces what is kept of how far holder's work on the event id came,
// for whoever claims it next.
func (x *SlackEvents) Keep(ctx context.Context, id, holder string, progress []byte) error {
	_, err := x.s.q.KeepSlackEvent(ctx, sqlcgen.KeepSlackEventParams{Progress: string(progress), EventID: id, Holder: holder})
	return err
}

// Release gives up holder's hold of the event id, not done yet, so that it
// is claimed at once. The try it gives up does not count.
func (x *SlackEvents) Release(ctx context.Context, id, holder string) error {
	_, err := x.s.q.ReleaseSlackEvent(ctx, sqlcgen.ReleaseSlackEventParams{HeldUntil: dbtime.From(time.UnixMilli(0)), EventID: id, Holder: holder})
	return err
}

// Done records the event id as done at now and forgets its payload and progress, when
// holder holds it, and reports whether it did. Its id is still remembered.
func (x *SlackEvents) Done(ctx context.Context, id, holder string, now time.Time) (bool, error) {
	n, err := x.s.q.FinishSlackEvent(ctx, sqlcgen.FinishSlackEventParams{DoneAt: dbtime.NullTime{Time: dbtime.From(now), Valid: true}, EventID: id, Holder: holder})
	return n == 1, err
}

// Claim takes, for hold, at most limit events not done whose hold ran out
// before now, oldest first. Each is claimed by one caller only, on any
// replica, under a new holder token.
func (x *SlackEvents) Claim(ctx context.Context, now time.Time, hold time.Duration, limit int) ([]SlackEvent, error) {
	rows, err := x.s.q.UnheldSlackEvents(ctx, sqlcgen.UnheldSlackEventsParams{HeldUntil: dbtime.From(now), Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	var out []SlackEvent
	for _, r := range rows {
		holder := rand.Text()
		n, err := x.s.q.ClaimSlackEvent(ctx, sqlcgen.ClaimSlackEventParams{
			HeldUntil: dbtime.From(now.Add(hold)), Holder: holder, EventID: r.EventID, HeldUntil_2: r.HeldUntil, Holder_2: r.Holder,
		})
		if err != nil {
			return out, err
		}
		if n == 1 {
			ev := SlackEvent{ID: r.EventID, Payload: []byte(r.Payload), Holder: holder, Tries: int(r.Tries) + 1, Asked: r.AskedAt.Valid}
			if r.Progress != "" {
				ev.Progress = []byte(r.Progress)
			}
			out = append(out, ev)
		}
	}
	return out, nil
}
