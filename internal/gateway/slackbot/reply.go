package slackbot

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Slack delivers every message of the channels the app is in
// (message.channels, message.groups). Whether one is for the app is looked
// up at most maxLookups at a time, each for lookupFor, waiting included, so
// that a busy channel leaves the database to the rest and Slack has its
// answer within its three seconds. That a lookup failed is logged once a
// lookupLogEvery.
const (
	maxLookups     = 4
	lookupFor      = 2 * time.Second
	lookupLogEvery = time.Minute
)

// noteAfter is Config.NoteAfter by default.
const noteAfter = 3 * time.Second

// replies bounds the lookups.
type replies struct {
	slots chan struct{}
	// logged is when a failed lookup was last logged, in Unix nanoseconds.
	logged atomic.Int64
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
// one of a sender who did not mention it in that thread. Else w is answered,
// and nothing of m is kept or logged. The thread of one in a channel is
// recorded as its sender's.
func (h *Handler) addressed(ctx context.Context, w http.ResponseWriter, m Message, user string) bool {
	if m.from.channel == "" {
		return true
	}
	t := h.at(m, user)
	if m.unnamed {
		known, err := h.lookUp(ctx, t)
		if err != nil {
			now := time.Now().UnixNano()
			if last := h.replies.logged.Load(); now-last > int64(lookupLogEvery) && h.replies.logged.CompareAndSwap(last, now) {
				slog.Error("slack.thread_lookup", "err", err)
			}
			// It may be for the app: Slack sends it again.
			problem.Write(w, http.StatusServiceUnavailable, reasons.Msg(reasons.MsgServerError))
			return false
		}
		if !known {
			w.WriteHeader(http.StatusOK)
			return false
		}
	}
	if err := h.c.DB.SlackThreads().Use(ctx, t, h.c.Now()); err != nil {
		slog.Error("slack.thread_record", "err", err)
		problem.Write(w, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
		return false
	}
	return true
}

func (h *Handler) lookUp(ctx context.Context, t store.SlackThread) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupFor)
	defer cancel()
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
// because they disconnected, and was told so in that thread. A mention is
// always answered.
func (h *Handler) toldBefore(ctx context.Context, m Message, user string) bool {
	if h.mayAsk(ctx, user) {
		return false
	}
	first, err := h.c.DB.SlackThreads().Tell(ctx, h.at(m, user), m.event)
	if err != nil {
		slog.Error("slack.thread_record", "err", err)
	}
	return m.unnamed && !first && ctx.Err() == nil
}

// mayAsk is false when the Slack user user is no person who may ask, by the
// checks each message is answered with; true when that cannot be told now.
func (h *Handler) mayAsk(ctx context.Context, user string) bool {
	c, person, err := h.sender(ctx, user)
	if err != nil {
		return !errors.Is(err, errUnmapped) && !errors.Is(err, errAmbiguous)
	}
	pctx, err := h.c.Persons.PersonContext(ctx, person)
	if err != nil {
		return !errors.Is(err, authn.ErrSignInAgain) && !errors.Is(err, store.ErrNotFound)
	}
	return h.mayUse(pctx, c)
}
