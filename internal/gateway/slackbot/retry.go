package slackbot

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/nebari-dev/javo/internal/store"
)

// Config.FilesFor and Config.SlowFile by default. A large video takes
// minutes, and a message about something else must not wait for one that
// never comes: so a file that was slow to fail is left alone for a while
// (pause).
const (
	filesFor = 5 * time.Minute
	slowFile = 10 * time.Second
)

// pause is how long a file is not tried after its nth try that took too long:
// ten minutes, and twice as long each time, but an hour at most: Slack may be
// well again, and the file is not kept for long.
func pause(n int64) time.Duration { return min(10*time.Minute<<(n-1), time.Hour) }

// ownKept is how long a file of the person's own direct messages with the app
// is tried again. One shared in a channel never is: it may have been changed
// since, and the person gone from the channel, neither of which the app can
// tell for sure. A new mention there gets it.
const ownKept = 7 * 24 * time.Hour

// earlier are the files of earlier messages to m's conversation id that could
// not be saved then and may be now: as many as one message takes besides now,
// its own.
func (h *Handler) earlier(ctx context.Context, m Message, id string, now []found) []found {
	at := h.c.Now()
	kept, err := h.c.DB.SlackFiles().In(ctx, m.Person, id, at)
	if err != nil {
		slog.Error("slack.file_record", "err", err)
		return nil
	}
	var out []found
	for _, k := range kept {
		if k.Channel != m.Channel {
			// A channel's, kept by an earlier version.
			h.forget(ctx, m, id, []found{{file: slackFile{ID: k.File}}})
			continue
		}
		if len(now)+len(out) >= maxFiles {
			break
		}
		if k.Next.After(at) || slices.ContainsFunc(now, func(f found) bool { return f.file.ID == k.File }) {
			continue
		}
		out = append(out, found{file: slackFile{ID: k.File}, channel: k.Channel, earlier: true, slow: k.Slow, tooLarge: k.TooLarge})
	}
	return out
}

// remember has the files of a that may be saved another time tried again with
// the next messages to m's conversation id, and those that never will be not.
// Nothing is when this gateway stops: the message is then another's.
func (h *Handler) remember(ctx context.Context, m Message, id string, a attached) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	now := h.c.Now()
	for _, f := range a.passing {
		// The time of one kept already stays as it is.
		err := h.c.DB.SlackFiles().Keep(context.WithoutCancel(ctx), store.SlackFile{
			Conversation: id, File: f.file.ID, Person: m.Person, Channel: f.channel,
			Expires: now.Add(ownKept), Next: f.next, Slow: f.slow, TooLarge: f.tooLarge,
		}, now)
		if err != nil {
			slog.Error("slack.file_record", "err", err)
		}
	}
	h.forget(ctx, m, id, a.over)
}

// forget has files not tried again in m's conversation id.
func (h *Handler) forget(ctx context.Context, m Message, id string, files []found) {
	for _, f := range files {
		if err := h.c.DB.SlackFiles().Forget(context.WithoutCancel(ctx), m.Person, id, f.file.ID); err != nil {
			slog.Error("slack.file_record", "err", err)
		}
	}
}
