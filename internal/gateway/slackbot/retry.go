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

// stillIn reports whether m's person is surely still in channel, where a file
// of an earlier message was shared: m was sent there, or it is their direct
// messages with the app. Of any other channel Slack tells the members only to
// an app with the channels:read and groups:read scopes, which this one does
// not ask for (BotScopes).
func (h *Handler) stillIn(m Message, channel string) bool {
	return channel == m.Channel || channel == m.from.channel
}

// remember has the files of a that may be saved another time tried again with
// the next message to m's conversation id, and those that never will be not.
func (h *Handler) remember(ctx context.Context, m Message, id string, a attached) {
	for _, f := range a.passing {
		if f.earlier {
			continue
		}
		err := h.c.DB.SlackFiles().Keep(context.WithoutCancel(ctx), store.SlackFile{
			Conversation: id, File: f.file.ID, Person: m.Person, Channel: f.channel, Sharer: f.sharer,
		}, h.c.Now())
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
