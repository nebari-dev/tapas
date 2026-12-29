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
	"unicode/utf8"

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

// maxAnswer is the most of an answer posted in Slack, in characters; a
// longer one is cut and links to the whole.
const maxAnswer = 3000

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
// proposes waits for the person in the browser, and the reply links to it.
// note is the note posted for m so far; turn posts one when there is none,
// and the caller takes it back.
func (h *Handler) turn(ctx context.Context, c store.Connector, m Message, note *string) {
	pctx, err := h.c.Persons.PersonContext(ctx, m.Person)
	switch {
	case errors.Is(err, authn.ErrSignInAgain):
		h.reply(ctx, m, escape("Sign in to "+h.c.Product+" again, then send your message again: ")+link(h.c.PublicURL, h.c.Product))
		return
	case errors.Is(err, store.ErrNotFound):
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return
	case err != nil:
		slog.Error("slack.person", "err", err)
		return
	}
	// The connection stands for the person only while they may use the
	// connector it was made with.
	p := authn.User(pctx)
	if !authz.Decide(p, authz.RolesOf(p, h.c.Roles), authz.ActUseConnector, authz.Object{
		Connector: &authz.ConnectorAsk{Enabled: c.Enabled, Groups: c.AllowedGroups},
	}).Allowed {
		h.reply(ctx, m, connectFirst(h.c.Product, h.c.PublicURL))
		return
	}
	if *note == "" {
		*note = h.reply(ctx, m, working)
	}
	id := conversationID(m.Person, m)
	chatLink := link(strings.TrimRight(h.c.PublicURL, "/")+"/chat/"+id, "Open this chat in "+h.c.Product)
	answer, err := h.c.Chat.Ask(pctx, id, m.Text, func(plan string) {
		h.reply(ctx, m, escape("A change waits for your approval in "+h.c.Product+": ")+approvalLink(h.c.PublicURL, plan))
	})
	// The last reply is posted also when the work ran out of time.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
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
	h.reply(rctx, m, h.answerText(answer, err != nil, chatLink))
}

// answerText is the reply that carries answer: its text, cut to maxAnswer,
// whether it did not finish, the plans it waits on, and the link to the
// chat.
func (h *Handler) answerText(a chat.Answer, unfinished bool, chatLink string) string {
	text := a.Text
	if text == "" {
		text = "(No text in the answer.)"
	}
	var b strings.Builder
	if utf8.RuneCountInString(text) > maxAnswer {
		b.WriteString(escape(string([]rune(text)[:maxAnswer]) + "…"))
		b.WriteString("\n\nThe answer is longer. ")
	} else {
		b.WriteString(escape(text))
		b.WriteString("\n\n")
	}
	if unfinished {
		b.WriteString("(The answer did not finish.)\n\n")
	}
	for _, plan := range a.Plans {
		b.WriteString(escape("Waiting for your approval: ") + approvalLink(h.c.PublicURL, plan) + "\n")
	}
	b.WriteString(chatLink)
	return b.String()
}

func approvalLink(publicURL, plan string) string {
	return link(strings.TrimRight(publicURL, "/")+"/approvals/"+plan, "Review the change")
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
