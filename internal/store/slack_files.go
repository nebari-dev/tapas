package store

import (
	"context"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SlackFilesKept is how long a SlackFile is tried again, and SlackFilesMost
// how many are kept for one conversation.
const (
	SlackFilesKept = 7 * 24 * time.Hour
	SlackFilesMost = 10
)

// SlackFiles is the slack_files table: the files of Slack messages that could
// not be saved for a conversation yet.
type SlackFiles struct{ s *Store }

// SlackFiles returns the slack_files table.
func (s *Store) SlackFiles() *SlackFiles { return &SlackFiles{s} }

// SlackFile is the Slack file File, found in the Slack channel Channel, that
// Person's chat Conversation is to have. Sharer is who shared it: a Slack
// account, SlackFileOfApp, or "" for Person.
type SlackFile struct{ Conversation, File, Person, Channel, Sharer string }

// SlackFileOfApp is the Sharer of a file an app shared.
const SlackFileOfApp = "app"

// Keep has f tried again, from now on for SlackFilesKept, unless it is
// already or its conversation has SlackFilesMost of them. Those kept longer
// are forgotten first.
func (x *SlackFiles) Keep(ctx context.Context, f SlackFile, now time.Time) error {
	if err := x.s.q.SweepSlackFiles(ctx, dbtime.From(now.Add(-SlackFilesKept))); err != nil {
		return err
	}
	// Only the conversation's one message at work adds to it.
	kept, err := x.In(ctx, f.Person, f.Conversation, now)
	if err != nil || len(kept) >= SlackFilesMost {
		return err
	}
	return x.s.q.AddSlackFile(ctx, sqlcgen.AddSlackFileParams{
		Conversation: f.Conversation, File: f.File, Person: f.Person, Channel: f.Channel, Sharer: f.Sharer, CreatedAt: dbtime.From(now),
	})
}

// In are the files of person's conversation to try again at now, oldest
// first.
func (x *SlackFiles) In(ctx context.Context, person, conversation string, now time.Time) ([]SlackFile, error) {
	rows, err := x.s.q.ListSlackFiles(ctx, sqlcgen.ListSlackFilesParams{Conversation: conversation, Person: person, CreatedAt: dbtime.From(now.Add(-SlackFilesKept))})
	var out []SlackFile
	for _, r := range rows {
		out = append(out, SlackFile{Conversation: r.Conversation, File: r.File, Person: r.Person, Channel: r.Channel, Sharer: r.Sharer})
	}
	return out, err
}

// Forget ends the tries of file for person's conversation.
func (x *SlackFiles) Forget(ctx context.Context, person, conversation, file string) error {
	return x.s.q.DeleteSlackFile(ctx, sqlcgen.DeleteSlackFileParams{Conversation: conversation, File: file, Person: person})
}

// DeleteIn forgets the files of person's conversation, which is deleted.
func (x *SlackFiles) DeleteIn(ctx context.Context, person, conversation string) error {
	return x.s.q.DeleteSlackFilesIn(ctx, sqlcgen.DeleteSlackFilesInParams{Conversation: conversation, Person: person})
}

// DeleteFor forgets every file of person.
func (x *SlackFiles) DeleteFor(ctx context.Context, person string) error {
	return x.s.q.DeleteSlackFilesOf(ctx, person)
}
