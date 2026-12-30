package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SlackPostsKept is how long a post waits for its person to press Post.
// One that ended is remembered for good, without what it said, so that no
// press ever posts it again.
const SlackPostsKept = 30 * 24 * time.Hour

// The states of a SlackPost.
const (
	SlackPostWaiting int64 = iota
	SlackPostPressed
	// SlackPostSending is from just before Slack is asked to post it: one
	// found so later may have been posted.
	SlackPostSending
	SlackPostEnded
)

// SlackPosts is the slack_posts table: what people were shown to post in a
// Slack channel, posted at most once, on any replica.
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
}

func slackPostOf(r sqlcgen.SlackPost) SlackPost {
	return SlackPost{ID: r.ID, Person: r.Person, Post: []byte(r.Post), Card: r.Card, State: r.State}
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

// Get is person's post id, or ErrNotFound.
func (x *SlackPosts) Get(ctx context.Context, id, person string) (SlackPost, error) {
	r, err := x.s.q.GetSlackPost(ctx, sqlcgen.GetSlackPostParams{ID: id, Person: person})
	if errors.Is(err, sql.ErrNoRows) {
		return SlackPost{}, ErrNotFound
	}
	return slackPostOf(r), err
}

// Forget drops person's post id while it waits.
func (x *SlackPosts) Forget(ctx context.Context, id, person string) error {
	_, err := x.s.q.ForgetSlackPost(ctx, sqlcgen.ForgetSlackPostParams{ID: id, Person: person})
	return err
}

// Press takes person's press on the card of the post id, held by the caller
// until until; false when it no longer waited.
func (x *SlackPosts) Press(ctx context.Context, id, person, card string, until time.Time) (bool, error) {
	n, err := x.s.q.PressSlackPost(ctx, sqlcgen.PressSlackPostParams{Card: card, HeldUntil: dbtime.From(until), ID: id, Person: person})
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

// Reopen has the pressed id, which was not posted, wait for another press.
func (x *SlackPosts) Reopen(ctx context.Context, id string) error {
	_, err := x.s.q.ReopenSlackPost(ctx, id)
	return err
}

// End ends the post id, in the state from, and forgets what it said; false
// when it was in another.
func (x *SlackPosts) End(ctx context.Context, id string, from int64) (bool, error) {
	n, err := x.s.q.EndSlackPost(ctx, sqlcgen.EndSlackPostParams{ID: id, State: from})
	return n == 1, err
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
