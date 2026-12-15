package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Follow-up states.
const (
	FollowUpOpen = "open"
	FollowUpDone = "done"
)

// MaxOpenFollowUps is how many open items one person's list holds, so a
// runaway agent cannot fill the table.
const MaxOpenFollowUps = 200

// LimitOpenFollowUps names the MaxOpenFollowUps cap in a LimitError.
const LimitOpenFollowUps Limit = "openFollowUps"

// FollowUp is one row of follow_ups: work a meeting left Owner to do by Due
// (YYYY-MM-DD), on Person's list. Owner is a name or address as the meeting
// named them, not necessarily a Tapas user.
type FollowUp struct {
	ID, Person, Title, Owner, Due string
	// Meeting is the meeting's title and MeetingID its calendar event id;
	// either may be empty.
	Meeting, MeetingID string
	// AddedBy is the credential that added it, as JSON, kept as given; ""
	// is stored as {}.
	AddedBy   string
	State     string
	CreatedAt time.Time
	// DoneAt is when it was marked done; zero while open.
	DoneAt time.Time
}

// FollowUps is the follow_ups table. Not audited: an item changes nothing
// outside the person's own list.
type FollowUps struct{ s *Store }

// FollowUps returns the follow_ups table.
func (s *Store) FollowUps() *FollowUps { return &FollowUps{s} }

// Create stores f as open. A person already holding MaxOpenFollowUps open
// items is refused with a *LimitError.
func (f *FollowUps) Create(ctx context.Context, in FollowUp) error {
	return f.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		if err := within(ctx, q, in.Person, capCheck{LimitOpenFollowUps, MaxOpenFollowUps, func() (int64, error) {
			return q.CountOpenFollowUps(ctx, in.Person)
		}}); err != nil {
			return err
		}
		return q.InsertFollowUp(ctx, sqlcgen.InsertFollowUpParams{
			ID: in.ID, Person: in.Person, Title: in.Title, Owner: in.Owner, Due: in.Due,
			Meeting: in.Meeting, MeetingID: in.MeetingID, AddedBy: addedBy(in.AddedBy), State: FollowUpOpen, CreatedAt: dbtime.From(in.CreatedAt),
		})
	})
}

// List is person's items: open ones first, soonest due first, then the
// ones done.
func (f *FollowUps) List(ctx context.Context, person string) ([]FollowUp, error) {
	rows, err := f.s.q.ListFollowUps(ctx, person)
	if err != nil {
		return nil, err
	}
	out := make([]FollowUp, 0, len(rows))
	for _, r := range rows {
		out = append(out, followUpOf(r))
	}
	return out, nil
}

// Get is person's item id, or ErrNotFound, also for another person's item.
func (f *FollowUps) Get(ctx context.Context, person, id string) (FollowUp, error) {
	r, err := f.s.q.GetFollowUp(ctx, sqlcgen.GetFollowUpParams{Person: person, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return FollowUp{}, ErrNotFound
	}
	if err != nil {
		return FollowUp{}, err
	}
	return followUpOf(r), nil
}

// Done marks person's item id done at at. Another person's item is
// ErrNotFound, the same as a missing one; an item already done stays as it
// was.
func (f *FollowUps) Done(ctx context.Context, person, id string, at time.Time) error {
	n, err := f.s.q.FinishFollowUp(ctx, sqlcgen.FinishFollowUpParams{
		DoneAt: dbtime.NullTime{Time: dbtime.From(at), Valid: true}, Person: person, ID: id,
	})
	if err != nil || n > 0 {
		return err
	}
	_, err = f.Get(ctx, person, id)
	return err
}

// Delete removes person's item id. Another person's item is ErrNotFound,
// the same as a missing one.
func (f *FollowUps) Delete(ctx context.Context, person, id string) error {
	return f.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.DeleteFollowUp(ctx, sqlcgen.DeleteFollowUpParams{Person: person, ID: id})
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// DeleteFor removes all of person's items; none is fine.
func (f *FollowUps) DeleteFor(ctx context.Context, person string) error {
	return f.s.inTx(ctx, func(q *sqlcgen.Queries) error { return q.DeleteFollowUpsFor(ctx, person) })
}

func followUpOf(r sqlcgen.FollowUp) FollowUp {
	return FollowUp{
		ID: r.ID, Person: r.Person, Title: r.Title, Owner: r.Owner, Due: r.Due, Meeting: r.Meeting,
		MeetingID: r.MeetingID, AddedBy: r.AddedBy, State: r.State, CreatedAt: r.CreatedAt.Time(), DoneAt: timeOf(r.DoneAt),
	}
}

func addedBy(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}
