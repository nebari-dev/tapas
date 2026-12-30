package store

import (
	"context"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SlackThreadsKept is how long after its last use a SlackThread is known.
const SlackThreadsKept = 30 * 24 * time.Hour

// SlackThreads is the slack_threads table: who mentioned the app in which
// thread of a Slack channel.
type SlackThreads struct{ s *Store }

// SlackThreads returns the slack_threads table.
func (s *Store) SlackThreads() *SlackThreads { return &SlackThreads{s} }

// SlackThread is a thread of a channel of the workspace Team, and the Slack
// account Sender in it.
type SlackThread struct{ Team, Channel, Thread, Sender string }

// Use records that t's sender mentioned the app in t, or wrote to it there
// again, at now. Those not used for SlackThreadsKept are forgotten first.
func (x *SlackThreads) Use(ctx context.Context, t SlackThread, now time.Time) error {
	if _, err := x.s.q.SweepSlackThreads(ctx, dbtime.From(now.Add(-SlackThreadsKept))); err != nil {
		return err
	}
	return x.s.q.UseSlackThread(ctx, sqlcgen.UseSlackThreadParams{Team: t.Team, Channel: t.Channel, Thread: t.Thread, Sender: t.Sender, UsedAt: dbtime.From(now)})
}

// Known reports whether t was used within SlackThreadsKept of now.
func (x *SlackThreads) Known(ctx context.Context, t SlackThread, now time.Time) (bool, error) {
	n, err := x.s.q.CountSlackThread(ctx, sqlcgen.CountSlackThreadParams{
		Team: t.Team, Channel: t.Channel, Thread: t.Thread, Sender: t.Sender, UsedAt: dbtime.From(now.Add(-SlackThreadsKept)),
	})
	return n > 0, err
}

// Tell reports whether t's sender is to be told, on the event id, that the
// app does not know them: the first in t, on any replica, and again when it
// asks again.
func (x *SlackThreads) Tell(ctx context.Context, t SlackThread, id string) (bool, error) {
	n, err := x.s.q.TellSlackThread(ctx, sqlcgen.TellSlackThreadParams{Told: id, Team: t.Team, Channel: t.Channel, Thread: t.Thread, Sender: t.Sender})
	return n == 1, err
}

// Answered records that t's sender was answered as a person the app knows,
// so that Tell is true again should that end.
func (x *SlackThreads) Answered(ctx context.Context, t SlackThread) error {
	return x.s.q.AnswerSlackThread(ctx, sqlcgen.AnswerSlackThreadParams{Team: t.Team, Channel: t.Channel, Thread: t.Thread, Sender: t.Sender})
}
