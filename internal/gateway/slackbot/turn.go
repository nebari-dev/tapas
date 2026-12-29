package slackbot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/store"
)

// Persons makes the context a person's request runs in;
// *authn.Authenticator is one.
type Persons interface {
	PersonContext(ctx context.Context, name string) (context.Context, error)
}

// Asker runs a message in the caller's own chat; *chat.API is one.
type Asker interface {
	Ask(ctx context.Context, id, text string, onPlan func(id string)) (chat.Answer, error)
}

// Notes posted before the answer, which replaces them: the work started, or
// waits for an earlier message's.
const (
	working = "Working on it."
	upNext  = "Up next: I am still on your earlier messages."
)

// replyTimeout bounds the last reply, posted also when the work ran out of
// time.
const replyTimeout = 30 * time.Second

// turn runs m, from the person m.Person whose connection to the Slack
// connector c says who they are, in their own chat as them, and posts the
// answer in m's thread. Nothing here decides a plan: a change the agent
// proposes waits for the person, on a card (decide.go) or in the browser.
// note is the note posted for m so far; turn posts one when there is none,
// and the caller takes it back.
func (h *Handler) turn(ctx context.Context, c store.Connector, m Message, note *string) {
	pctx, ok := h.as(ctx, c, m)
	if !ok {
		return
	}
	if *note == "" {
		*note = h.reply(ctx, m, working)
	}
	id := conversationID(m.Person, m)
	chatLink := link(strings.TrimRight(h.c.PublicURL, "/")+"/chat/"+id, "Open in "+h.c.Product)
	cards := map[string]string{}
	answer, err := h.c.Chat.Ask(pctx, id, h.withThread(ctx, m), func(plan string) { cards[plan] = h.propose(pctx, m, plan) })
	// The last reply is posted also when the work ran out of time.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
	// A change decided in the browser meanwhile has no buttons any more.
	for plan, ts := range cards {
		if ts != "" {
			h.settle(context.WithoutCancel(pctx), m, plan, ts)
		}
	}
	var d *problem.Details
	switch {
	case errors.As(err, &d):
		h.reply(rctx, m, escape(d.Error()+" ")+chatLink)
		return
	case err != nil && answer.Text == "":
		slog.Warn("slack.turn_failed", "person", m.Person, "err", err)
		h.reply(rctx, m, escape("The answer did not finish. ")+chatLink)
		return
	case err != nil:
		slog.Warn("slack.turn_failed", "person", m.Person, "err", err)
	}
	text := answer.Text
	if text == "" {
		text = "(No text in the answer.)"
	}
	var notes []string
	if err != nil {
		notes = append(notes, "The answer did not finish.")
	}
	h.post(rctx, m, answerMessage(text, notes, []string{chatLink}))
}

// as is the context of m's person, when they may act now; else they are
// told what to do first, and false. The connection to c stands for the
// person only while they may use c.
func (h *Handler) as(ctx context.Context, c store.Connector, m Message) (context.Context, bool) {
	pctx, err := h.c.Persons.PersonContext(ctx, m.Person)
	switch {
	case errors.Is(err, authn.ErrSignInAgain):
		h.reply(ctx, m, escape("Sign in to "+h.c.Product+" again, then send your message again: ")+link(h.c.PublicURL, h.c.Product))
		return nil, false
	case errors.Is(err, store.ErrNotFound):
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return nil, false
	case err != nil:
		slog.Error("slack.person", "err", err)
		return nil, false
	}
	p := authn.User(pctx)
	if !authz.Decide(p, authz.RolesOf(p, h.c.Roles), authz.ActUseConnector, authz.Object{
		Connector: &authz.ConnectorAsk{Enabled: c.Enabled, Groups: c.AllowedGroups},
	}).Allowed {
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return nil, false
	}
	return pctx, true
}

// conversationID is person's chat conversation of m's thread: the same for
// every message of the thread, and bound to the person, so no one else's
// message ever lands in it.
func conversationID(person string, m Message) string {
	sum := sha256.Sum256([]byte("slack\x00" + person + "\x00" + m.Channel + "\x00" + m.ThreadTS))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x80 // version 8: made by the caller (RFC 9562)
	b[8] = b[8]&0x3f | 0x80 // the RFC 9562 variant
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
}
