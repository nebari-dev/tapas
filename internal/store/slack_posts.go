package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SlackPostsKept is how long a post waits for its person to press Post: a
// later press is not taken.
// One that ended is remembered for good, without what it said, so that no
// press ever posts it again.
const SlackPostsKept = 24 * time.Hour

// The states of a SlackPost.
const (
	SlackPostWaiting int64 = iota
	SlackPostPressed
	// SlackPostSending is from just before Slack is asked to post it: one
	// found so later may have been posted.
	SlackPostSending
	SlackPostEnded
)

// SlackPosts is the slack_posts table: what people post in a Slack
// channel with a press, posted at most once, on any replica.
type SlackPosts struct{ s *Store }

// SlackPosts returns the slack_posts table.
func (s *Store) SlackPosts() *SlackPosts { return &SlackPosts{s} }

// SlackPost is one: Post is what is posted and Card where its card is, both
// the caller's to read.
type SlackPost struct {
	ID, Person string
	Post       []byte
	Card       string
	State      int64
	// PressedAt is when Press was last taken.
	PressedAt time.Time
}

func slackPostOf(r sqlcgen.SlackPost) SlackPost {
	return SlackPost{ID: r.ID, Person: r.Person, Post: []byte(r.Post), Card: r.Card, State: r.State, PressedAt: r.PressedAt.Time()}
}

// Add keeps post for person to press, unless id is there already, and
// returns the one that is. Those that waited longer than SlackPostsKept are
// forgotten first.
func (x *SlackPosts) Add(ctx context.Context, id, person string, post []byte, now time.Time) (SlackPost, error) {
	if _, err := x.s.q.SweepSlackPosts(ctx, dbtime.From(now.Add(-SlackPostsKept))); err != nil {
		return SlackPost{}, err
	}
	if _, err := x.s.q.AddSlackPost(ctx, sqlcgen.AddSlackPostParams{ID: id, Person: person, Post: string(post), CreatedAt: dbtime.From(now)}); err != nil {
		return SlackPost{}, err
	}
	return x.Get(ctx, id, person)
}

// AddPressed keeps post as pressed by person at now, on card, held by the
// caller until until; false when id is there already. It forgets old ones as
// Add does.
func (x *SlackPosts) AddPressed(ctx context.Context, id, person string, post []byte, card string, now, until time.Time) (bool, error) {
	if _, err := x.s.q.SweepSlackPosts(ctx, dbtime.From(now.Add(-SlackPostsKept))); err != nil {
		return false, err
	}
	first := false
	err := x.s.mutate(ctx, model.Actor{Person: person}, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.AddSlackPost(ctx, sqlcgen.AddSlackPostParams{ID: id, Person: person, Post: string(post), CreatedAt: dbtime.From(now)})
		if err != nil || n == 0 {
			return effect{}, err
		}
		n, err = q.PressSlackPost(ctx, sqlcgen.PressSlackPostParams{
			Card: card, PressedAt: dbtime.From(now), HeldUntil: dbtime.From(until), ID: id, Person: person, CreatedAt: dbtime.From(now),
		})
		first = n == 1
		return effect{}, err
	})
	return first && err == nil, err
}

// Get is person's post id, or ErrNotFound.
func (x *SlackPosts) Get(ctx context.Context, id, person string) (SlackPost, error) {
	r, err := x.s.q.GetSlackPost(ctx, sqlcgen.GetSlackPostParams{ID: id, Person: person})
	if errors.Is(err, sql.ErrNoRows) {
		return SlackPost{}, ErrNotFound
	}
	return slackPostOf(r), err
}

// Cancel ends person's post id while it waits, or, with again, forgets it, so
// that it can be added again; false when it did not wait. It is audited as
// slack_post.cancel by person with detail.
func (x *SlackPosts) Cancel(ctx context.Context, id, person string, again bool, detail map[string]any) (bool, error) {
	return x.close(ctx, "slack_post.cancel", id, person, detail, func(q *sqlcgen.Queries) (int64, error) {
		if again {
			return q.ForgetSlackPost(ctx, sqlcgen.ForgetSlackPostParams{ID: id, Person: person})
		}
		return q.EndSlackPost(ctx, sqlcgen.EndSlackPostParams{ID: id, Person: person, State: SlackPostWaiting})
	})
}

// close makes one change of person's post id, audited as action by person
// with detail in the same transaction; false, and no row, when it changed
// nothing.
func (x *SlackPosts) close(ctx context.Context, action, id, person string, detail map[string]any, change func(*sqlcgen.Queries) (int64, error)) (bool, error) {
	done := false
	err := x.s.mutate(ctx, model.Actor{Person: person}, func(q *sqlcgen.Queries) (effect, error) {
		n, err := change(q)
		if done = n == 1; err != nil || !done {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: action, kind: "slack_post", id: id, owner: person, detail: detail}}, nil
	})
	return done && err == nil, err
}

// Press takes person's press, at now, on the card of the post id, held by the
// caller until until; false when it no longer waited, or waited longer than
// SlackPostsKept.
func (x *SlackPosts) Press(ctx context.Context, id, person, card string, now, until time.Time) (bool, error) {
	n, err := x.s.q.PressSlackPost(ctx, sqlcgen.PressSlackPostParams{
		Card: card, PressedAt: dbtime.From(now), HeldUntil: dbtime.From(until), ID: id, Person: person, CreatedAt: dbtime.From(now.Add(-SlackPostsKept)),
	})
	return n == 1, err
}

// Send records that Slack is asked to post the pressed id now; false when
// another caller did.
func (x *SlackPosts) Send(ctx context.Context, id string) (bool, error) {
	n, err := x.s.q.SendSlackPost(ctx, id)
	return n == 1, err
}

// Release gives up the hold of the pressed id, so that it is claimed at once.
func (x *SlackPosts) Release(ctx context.Context, id string) error {
	_, err := x.s.q.ReleaseSlackPost(ctx, id)
	return err
}

// Reopen has person's pressed post id, which was not posted, wait for
// another press, or, with again, forgets it, so that it can be added again;
// audited as End does.
func (x *SlackPosts) Reopen(ctx context.Context, id, person string, again bool, detail map[string]any) error {
	_, err := x.close(ctx, "slack_post.post", id, person, detail, func(q *sqlcgen.Queries) (int64, error) {
		n, err := q.ReopenSlackPost(ctx, sqlcgen.ReopenSlackPostParams{ID: id, Person: person})
		if err != nil || n == 0 || !again {
			return n, err
		}
		return q.ForgetSlackPost(ctx, sqlcgen.ForgetSlackPostParams{ID: id, Person: person})
	})
	return err
}

// End ends person's post id, in the state from, and forgets what it said;
// false when it was in another. It is audited as slack_post.post by person
// with detail: what became of their press.
func (x *SlackPosts) End(ctx context.Context, id, person string, from int64, detail map[string]any) (bool, error) {
	return x.close(ctx, "slack_post.post", id, person, detail, func(q *sqlcgen.Queries) (int64, error) {
		return q.EndSlackPost(ctx, sqlcgen.EndSlackPostParams{ID: id, Person: person, State: from})
	})
}

// Claim takes, until until, at most limit posts that were pressed and whose
// hold ran out before now, oldest first, each for one caller only.
func (x *SlackPosts) Claim(ctx context.Context, now, until time.Time, limit int) ([]SlackPost, error) {
	rows, err := x.s.q.UnheldSlackPosts(ctx, sqlcgen.UnheldSlackPostsParams{HeldUntil: dbtime.From(now), Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	var out []SlackPost
	for _, r := range rows {
		n, err := x.s.q.ClaimSlackPost(ctx, sqlcgen.ClaimSlackPostParams{HeldUntil: dbtime.From(until), ID: r.ID, State: r.State, HeldUntil_2: r.HeldUntil})
		if err != nil {
			return out, err
		}
		if n == 1 {
			out = append(out, slackPostOf(r))
		}
	}
	return out, nil
}
