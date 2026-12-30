package slackbot

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// progress is how far the work on a message came, kept with its event
// (store.SlackEvents.Keep) so that a gateway that takes it up goes on in
// the same thread, with the same note and cards.
type progress struct {
	// mu guards the rest: the note's updates read and write it too.
	mu sync.Mutex
	// Channel and Thread are where a mention is answered (toDirect).
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	// Conversation is the chat's of a mention that was taken up to be
	// answered in its channel (open.go): there until Thread is set, and in
	// the same conversation after.
	Conversation string `json:"conversation,omitempty"`
	// Public is set for a mention an earlier version took up so, whose
	// conversation was another one once Thread was set.
	Public bool `json:"public,omitempty"`
	// Answered is set once the whole answer came.
	Answered bool `json:"answered,omitempty"`
	// Why says why a mention is answered in private.
	Why string `json:"why,omitempty"`
	// Started is when the work on the answer began.
	Started time.Time `json:"started,omitzero"`
	// Note is the note posted for the message.
	Note string `json:"note,omitempty"`
	// Question is the digest of what the chat was asked; Begun is set once
	// the agent was seen to work on it.
	Question string `json:"question,omitempty"`
	Begun    bool   `json:"begun,omitempty"`
	// GoneOn is how often the agent, cut off, was told to go on; Question is
	// then what told it.
	GoneOn int `json:"goneOn,omitempty"`
	// Cards are the cards of the changes the answer waits on.
	Cards []card `json:"cards,omitempty"`
}

// card is the card TS, in Channel ("" for the direct messages), of the plan
// Plan; TS is "" when it could not be posted.
type card struct {
	Plan    string `json:"plan"`
	TS      string `json:"ts,omitempty"`
	Channel string `json:"channel,omitempty"`
}

// inChannel reports whether what a mention left so far is in its channel.
func (p *progress) inChannel() bool {
	return p.Thread == "" && (p.Conversation != "" || p.Public)
}

// note is the note posted for the message, "" for none.
func (p *progress) note() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Note
}

// begun reports whether the agent was seen to work on the message.
func (p *progress) begun() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Begun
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

// keep makes change to m's progress and records it, also when the work on it
// is being stopped.
func (h *Handler) keep(ctx context.Context, m Message, change func(*progress)) {
	m.at.mu.Lock()
	change(m.at)
	b, err := json.Marshal(m.at)
	m.at.mu.Unlock()
	if err == nil {
		err = h.c.DB.SlackEvents().Keep(context.WithoutCancel(ctx), m.event, m.holder, b)
	}
	if err != nil {
		slog.Error("slack.event_record", "err", err)
	}
}

// maxGoneOn is how often the agent is told to go on with one answer.
const maxGoneOn = 3

// goOn is what the agent is told when its chat app went away under its
// answer, by a restart or a crash.
const goOn = "You were restarted in the middle of answering my last message. Go on from where you stopped and give me the whole answer, without a word about the restart. Before you change anything, check that you had not done it already."

// answer is the chat's answer to m, in the conversation id of the person
// whose context is pctx, to the question ask gives. However the chat app or
// this gateway goes away meanwhile, the question is sent once: whether it
// arrived, and its answer, are read from the chat, where the agent goes on
// by itself. An agent that was cut off is told to go on (goOn).
func (h *Handler) answer(ctx, pctx context.Context, m Message, id string, ask func() chat.Question, w chat.Watch) (chat.Answer, error) {
	ask = sync.OnceValue(ask)
	// before is what the agent gave until it was last told to go on.
	var before chat.Answer
	with := func(a chat.Answer) chat.Answer {
		if a.Text == "" {
			a.Text = before.Text
		}
		a.Files = append(slices.Clone(before.Files), a.Files...)
		a.ImagesByPath = a.ImagesByPath || before.ImagesByPath
		return a
	}
	sent := 0
	for {
		var answer chat.Answer
		var err error
		if m.asked {
			answer, err = h.c.Chat.Rejoin(pctx, id, m.at.Question, w)
			m.stage.heard(err)
			// A question that never arrived is asked now.
			m.asked = !errors.Is(err, chat.ErrNotAsked) || m.at.Begun || m.at.Question == "" || sent > maxGoneOn
		}
		if !m.asked {
			q := chat.Question{Text: goOn}
			if m.at.GoneOn == 0 {
				q = ask()
			}
			if err := ctx.Err(); err != nil {
				return chat.Answer{}, err
			}
			// Others may read it only while all of it is posted in the channel.
			here, _ := h.here(ctx, m)
			q.Open = here.inRoom()
			h.keep(ctx, m, func(p *progress) { p.Question = q.Digest() })
			h.asked(ctx, m)
			sent++
			answer, err = h.c.Chat.Ask(pctx, id, q, w)
			m.stage.heard(err)
			if errors.Is(err, chat.ErrNotOpen) {
				h.leave(ctx, m, whyNotAnswer)
				continue
			}
			if ctx.Err() == nil && (errors.Is(err, chat.ErrReplyBroken) || errors.Is(err, chat.ErrAway)) {
				slog.Warn("slack.answer_rejoined", "person", m.Person, "err", err)
				if answer.Text != "" {
					before.Text = answer.Text
				}
				before.ImagesByPath = before.ImagesByPath || answer.ImagesByPath
				m.asked = true
				continue
			}
		}
		if !errors.Is(err, chat.ErrReplyBroken) || ctx.Err() != nil || m.at.GoneOn == maxGoneOn {
			return with(answer), err
		}
		slog.Warn("slack.answer_gone_on", "person", m.Person)
		before = with(answer)
		h.keep(ctx, m, func(p *progress) {
			p.GoneOn++
			p.Begun = false
		})
		m.asked = false
	}
}
