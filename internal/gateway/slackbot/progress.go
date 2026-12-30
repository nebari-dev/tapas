package slackbot

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// progress is how far the work on a message came, kept with its event
// (store.SlackEvents.Keep) so that a gateway that takes it up goes on in
// the same thread, with the same note and cards.
type progress struct {
	// Channel and Thread are where a mention is answered (toDirect).
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	// Public is set once a mention was asked in the open (public.go); it is
	// what the rest is about until Thread is set.
	Public bool `json:"public,omitempty"`
	// Why says why a mention is answered in private (reasons in public.go).
	Why string `json:"why,omitempty"`
	// Started is when the work on the answer began.
	Started time.Time `json:"started,omitzero"`
	// Note is the note posted for the message.
	Note string `json:"note,omitempty"`
	// Question is the digest of what the chat was asked; Begun is set once
	// the agent was seen to work on it.
	Question string `json:"question,omitempty"`
	Begun    bool   `json:"begun,omitempty"`
	// Cards are the cards of the changes the answer waits on.
	Cards []card `json:"cards,omitempty"`
}

// card is the card TS of the plan Plan; TS is "" when it could not be
// posted.
type card struct {
	Plan string `json:"plan"`
	TS   string `json:"ts,omitempty"`
}

func (p *progress) has(plan string) bool {
	return slices.ContainsFunc(p.Cards, func(c card) bool { return c.Plan == plan })
}

// progressOf reads kept progress; what cannot be read is none.
func progressOf(b []byte) *progress {
	p := &progress{}
	if len(b) > 0 {
		if err := json.Unmarshal(b, p); err != nil {
			slog.Error("slack.progress_unread", "err", err)
			return &progress{}
		}
	}
	return p
}

// keep records m's progress, also when the work on it is being stopped.
func (h *Handler) keep(ctx context.Context, m Message) {
	b, err := json.Marshal(m.at)
	if err == nil {
		err = h.c.DB.SlackEvents().Keep(context.WithoutCancel(ctx), m.event, m.holder, b)
	}
	if err != nil {
		slog.Error("slack.event_record", "err", err)
	}
}

// answer is the chat's answer to m, in the conversation id of the person
// whose context is pctx, to the question ask gives. It is sent once: when it went out
// before, or the connection breaks while the agent answers, the answer is
// read from the chat, where the agent goes on by itself.
func (h *Handler) answer(ctx, pctx context.Context, m Message, id string, ask func() chat.Question, w chat.Watch) (chat.Answer, error) {
	if m.asked {
		answer, err := h.c.Chat.Rejoin(pctx, id, m.at.Question, w)
		// A question that never arrived is asked now.
		if !errors.Is(err, chat.ErrNotAsked) || m.at.Begun || m.at.Question == "" {
			return answer, err
		}
	}
	q := ask()
	if err := ctx.Err(); err != nil {
		return chat.Answer{}, err
	}
	m.at.Question = q.Digest()
	h.keep(ctx, m)
	h.asked(ctx, m)
	answer, err := h.c.Chat.Ask(pctx, id, q, w)
	if !errors.Is(err, chat.ErrReplyBroken) || ctx.Err() != nil {
		return answer, err
	}
	slog.Warn("slack.answer_rejoined", "person", m.Person)
	again, err := h.c.Chat.Rejoin(pctx, id, m.at.Question, w)
	if again.Text == "" {
		again.Text = answer.Text
	}
	again.ImagesByPath = answer.ImagesByPath
	return again, err
}
