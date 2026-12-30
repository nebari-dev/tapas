package slackbot

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/nebari-dev/javo/internal/store"
)

// retryFor is how long after a message's files were begun with a file of an
// earlier message is still tried: the message does not wait for them all when
// Slack or the home does not answer.
const retryFor = time.Minute

// How long a file is tried again: one of the person's own direct messages
// with the app, and one shared in a channel. The latter is what they asked
// for by a message of their own in that thread, where they could see it: a
// later try finishes that request, in the same conversation of theirs, and
// gives nothing they had not asked for then. That they are still in the
// channel is not known (Slack tells the members only to an app with more
// scopes), so it is soon over; and each try fails for good once Slack no
// longer says that the file is shared in that very channel (attachOne).
const (
	ownKept     = 7 * 24 * time.Hour
	channelKept = 24 * time.Hour
)

// earlier are the files of earlier messages to m's conversation id that could
// not be saved then and may be now: as many as one message takes besides now,
// its own.
func (h *Handler) earlier(ctx context.Context, token string, m Message, id string, now []found) []found {
	kept, err := h.c.DB.SlackFiles().In(ctx, m.Person, id, h.c.Now())
	if err != nil {
		slog.Error("slack.file_record", "err", err)
		return nil
	}
	names := map[string]string{"": "", store.SlackFileOfApp: "an app"}
	var out []found
	for _, k := range kept {
		if len(now)+len(out) >= maxFiles {
			break
		}
		if slices.ContainsFunc(now, func(f found) bool { return f.file.ID == k.File }) {
			continue
		}
		by, ok := names[k.Sharer]
		if !ok {
			if by, err = h.api.name(ctx, token, k.Sharer); err != nil || by == "" {
				by = k.Sharer
			}
			names[k.Sharer] = by
		}
		out = append(out, found{file: slackFile{ID: k.File}, channel: k.Channel, by: by, sharer: k.Sharer, earlier: true})
	}
	return out
}

// remember has the files of a that may be saved another time tried again with
// the next message to m's conversation id, and those that never will be not.
func (h *Handler) remember(ctx context.Context, m Message, id string, a attached) {
	for _, f := range a.passing {
		if f.earlier {
			continue
		}
		kept, now := ownKept, h.c.Now()
		if f.channel != m.Channel {
			kept = channelKept
		}
		err := h.c.DB.SlackFiles().Keep(context.WithoutCancel(ctx), store.SlackFile{
			Conversation: id, File: f.file.ID, Person: m.Person, Channel: f.channel, Sharer: f.sharer,
		}, now, now.Add(kept))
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
