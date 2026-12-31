package store

import (
	"context"
	"slices"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SlackFilesMost is how many SlackFiles are kept for one conversation.
const SlackFilesMost = 10

// SlackFiles is the slack_files table: the files of Slack messages that could
// not be saved for a conversation yet.
type SlackFiles struct{ s *Store }

// SlackFiles returns the slack_files table.
func (s *Store) SlackFiles() *SlackFiles { return &SlackFiles{s} }

// SlackFile is the Slack file File, found in the Slack channel Channel, that
// Person's chat Conversation is to have.
type SlackFile struct {
	Conversation, File, Person, Channel string
	// Expires is until when it is tried, and Next from when.
	Expires, Next time.Time
	// Slow is how many tries took too long.
	Slow int64
	// TooLarge is set once the agent was told that it is.
	TooLarge bool
}

// Keep has f tried again until f.Expires, unless its conversation has
// SlackFilesMost others. Of one kept already only Next, Slow and TooLarge
// change.
func (x *SlackFiles) Keep(ctx context.Context, f SlackFile, now time.Time) error {
	// Only the conversation's one message at work adds to it.
	kept, err := x.In(ctx, f.Person, f.Conversation, now)
	if err != nil || len(kept) >= SlackFilesMost && !slices.ContainsFunc(kept, func(k SlackFile) bool { return k.File == f.File }) {
		return err
	}
	// Its column sharer is of an earlier version.
	return x.s.q.PutSlackFile(ctx, sqlcgen.PutSlackFileParams{
		Conversation: f.Conversation, File: f.File, Person: f.Person, Channel: f.Channel,
		ExpiresAt: dbtime.From(f.Expires), NextAt: dbtime.From(f.Next), Slow: f.Slow, TooLarge: f.TooLarge,
	})
}

// In are the files of person's conversation kept at now, those whose time
// ends first before the others. Any whose time is over are deleted.
func (x *SlackFiles) In(ctx context.Context, person, conversation string, now time.Time) ([]SlackFile, error) {
	if err := x.s.q.SweepSlackFiles(ctx, dbtime.From(now)); err != nil {
		return nil, err
	}
	rows, err := x.s.q.ListSlackFiles(ctx, sqlcgen.ListSlackFilesParams{Conversation: conversation, Person: person, ExpiresAt: dbtime.From(now)})
	var out []SlackFile
	for _, r := range rows {
		out = append(out, SlackFile{
			Conversation: r.Conversation, File: r.File, Person: r.Person, Channel: r.Channel,
			Expires: r.ExpiresAt.Time(), Next: r.NextAt.Time(), Slow: r.Slow, TooLarge: r.TooLarge,
		})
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

// ForgetChannels forgets every file that was not shared in a direct message:
// a gateway of an earlier version kept those of channels too.
func (x *SlackFiles) ForgetChannels(ctx context.Context) error {
	return x.s.q.DeleteSlackFilesOfChannels(ctx)
}
