package slackbot

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/store"
)

// Slack delivers every message of the channels the app is in
// (message.channels, message.groups). Whether one is for the app is looked
// up at most maxLookups at a time, so that a busy channel leaves the database
// to the rest. That a lookup failed is logged seldom.
const maxLookups = 4

// noteAfter is Config.NoteAfter by default.
const noteAfter = 3 * time.Second

// replies bounds the lookups.
type replies struct {
	slots chan struct{}
	// logged is when a failed lookup was last logged.
	logged seldom
}

// seldom lets what may happen with every event be logged once a minute at
// most: it is when that was last, in Unix nanoseconds.
type seldom struct{ last atomic.Int64 }

// due reports whether it may be logged at now, and has it as logged then.
func (s *seldom) due(now time.Time) bool {
	at, last := now.UnixNano(), s.last.Load()
	return (last == 0 || at-last > int64(time.Minute)) && s.last.CompareAndSwap(last, at)
}

// names is a message that names someone, a group or everyone, in Slack's
// markup; what a person types so has its < escaped.
var names = regexp.MustCompile(`<(@|!subteam\^|!here|!channel|!everyone)`)

// repliesUnnamed reports whether e, a message in a channel, is a reply in a
// thread that mentions no one: one that mentions the app comes as an
// app_mention too, and is taken as that, and one that mentions others is for
// them. One without words, such as a file alone, asks nothing. One an app
// posted for a person is not theirs: the app would answer itself.
func repliesUnnamed(e event) bool {
	return e.ThreadTS != "" && e.ThreadTS != e.TS && strings.TrimSpace(e.Text) != "" && !names.MatchString(e.Text) &&
		(len(e.BotProfile) == 0 || string(e.BotProfile) == "null") &&
		!slices.ContainsFunc(e.Files, func(f slackFile) bool { return f.BotID != "" || f.AppID != "" })
}

// at is the thread of m, a message in a channel by the Slack user user.
func (h *Handler) at(m Message, user string) store.SlackThread {
	there := m.open()
	return store.SlackThread{Team: h.c.TeamID, Channel: there.Channel, Thread: there.ThreadTS, Sender: user}
}

// addressed reports whether m is for the app: every message but an unnamed
// one of a sender who did not mention it in that thread, of which nothing is
// kept or logged. The thread of one in a channel is recorded as its sender's.
func (h *Handler) addressed(ctx context.Context, m Message, user string) (bool, error) {
	if m.from.channel == "" {
		return true, nil
	}
	t := h.at(m, user)
	if m.unnamed {
		known, err := h.lookUp(ctx, t)
		if err != nil && h.replies.logged.due(h.c.Now()) {
			slog.Error("slack.thread_lookup", "err", err)
		}
		if err != nil || !known {
			return false, err
		}
	}
	err := h.c.DB.SlackThreads().Use(ctx, t, h.c.Now())
	if err != nil {
		slog.Error("slack.thread_record", "err", err)
	}
	return err == nil, err
}

func (h *Handler) lookUp(ctx context.Context, t store.SlackThread) (bool, error) {
	select {
	case h.replies.slots <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-h.replies.slots }()
	return h.c.DB.SlackThreads().Known(ctx, t, h.c.Now())
}

// toldBefore reports whether nothing is said to m, a message in a channel by
// the Slack user user: an unnamed one of a person who may not ask, for one,
// because they disconnected, and was told so in that thread since they last
// could. A mention is always answered.
func (h *Handler) toldBefore(ctx context.Context, m Message, user string) bool {
	may, known := h.mayAsk(ctx, user)
	if !known {
		return false
	}
	if may {
		if err := h.c.DB.SlackThreads().Answered(ctx, h.at(m, user)); err != nil {
			slog.Error("slack.thread_record", "err", err)
		}
		return false
	}
	first, err := h.c.DB.SlackThreads().Tell(ctx, h.at(m, user), m.event)
	if err != nil {
		slog.Error("slack.thread_record", "err", err)
	}
	return m.unnamed && !first && ctx.Err() == nil
}

// mayAsk reports whether the Slack user user is a person who may ask, by the
// checks each message is answered with; known is false when that cannot be
// told now.
func (h *Handler) mayAsk(ctx context.Context, user string) (may, known bool) {
	c, person, err := h.sender(ctx, user)
	if err != nil {
		return false, errors.Is(err, errUnmapped) || errors.Is(err, errAmbiguous)
	}
	pctx, err := h.c.Persons.PersonContext(ctx, person)
	if err != nil {
		return false, errors.Is(err, authn.ErrSignInAgain) || errors.Is(err, store.ErrNotFound)
	}
	return h.mayUse(pctx, c), true
}
