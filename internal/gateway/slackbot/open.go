package slackbot

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/store"
)

// Why a mention is answered in private though nothing private was asked
// for; else the run says what was (store.OpenRun.Needs).
const (
	whyNoThread   = "could not read this thread"
	whyNotAnswer  = "could not answer here"
	whyNotKnown   = "Slack account not connected"
	whySignIn     = "sign-in expired"
	whyNotAllowed = "not allowed here"
)

// maxNeeds is the most the channel is told of what an answer needs, in
// characters: a connector names its tools itself.
const maxNeeds = 120

// stage is where a mention is answered: in the channel's thread, where
// others read it, until the work takes anything private, and from then on,
// for good, in the direct messages of the person who asked. What says so is
// the gateway's own record (store.OpenRuns), made before the agent is given
// anything private, never the agent. It is read for each thing posted, once
// what it says is settled: so nothing the agent wrote with something
// private in hand reaches the channel, whatever it does.
type stage struct {
	mu sync.Mutex
	// room is the mention in its channel, direct where it goes on once
	// moved is set; lost is set when no direct message could be opened.
	room, direct Message
	moved, lost  bool
	// said is set once the agent said anything that may be posted: only then
	// may what is posted have something of the person's in it.
	said bool
	// conversation is the chat's.
	conversation string
}

// heard has the stage know that an answer of the chat's came, whole or not,
// unless err says it was not asked.
func (s *stage) heard(err error) {
	if s == nil || errors.Is(err, chat.ErrNotAsked) || errors.Is(err, chat.ErrNotOpen) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.said = true
}

// inRoom reports whether others read what is posted where m is.
func (m Message) inRoom() bool { return roomPattern.MatchString(m.Channel) }

// open is m, a mention, in the channel's thread it was sent in, or that it
// starts: where everyone in the channel reads.
func (m Message) open() Message {
	m.Channel, m.ThreadTS, m.stage = m.from.channel, m.from.thread, nil
	if m.ThreadTS == "" {
		m.ThreadTS = m.from.ts
	}
	return m
}

// at1 is m with its own message as the thread: each mention is asked in a
// conversation of its own, whatever the thread it was sent in.
func (m Message) at1() Message {
	m.ThreadTS = m.from.ts
	return m
}

// mayOpen is the Slack connector and the person who sent a mention as the
// Slack user user, or why it cannot be answered in the channel.
func (h *Handler) mayOpen(ctx context.Context, user string) (c store.Connector, person, why string) {
	c, person, err := h.sender(ctx, user)
	switch {
	case errors.Is(err, errUnmapped), errors.Is(err, errAmbiguous):
		return c, person, whyNotKnown
	case err != nil:
		return c, person, whyNotAnswer
	}
	pctx, err := h.c.Persons.PersonContext(ctx, person)
	switch {
	case errors.Is(err, authn.ErrSignInAgain):
		return c, person, whySignIn
	case err != nil:
		return c, person, whyNotAnswer
	case !h.mayUse(pctx, c):
		return c, person, whyNotAllowed
	}
	return c, person, ""
}

// onStage is m, a mention by its user, answered in the channel's thread.
func (h *Handler) onStage(ctx context.Context, m Message) Message {
	m = m.open()
	id := conversationID(m.Person+"\x00public", m.at1())
	h.keep(ctx, m, func(p *progress) { p.Conversation = id })
	m.stage = &stage{room: m, conversation: id}
	return m
}

// here is m where what is said of it now is posted, moved first when it is
// to be; false when it cannot be posted anywhere.
func (h *Handler) here(ctx context.Context, m Message) (Message, bool) {
	s := m.stage
	if s == nil {
		return m, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.moved {
		run, err := h.c.DB.OpenRuns().Get(context.WithoutCancel(ctx), s.conversation)
		// Until the agent said anything, a run that is not on record yet, or
		// is the ended one that is to go on, is no reason.
		quietly := !s.said && !m.at.begun() && (errors.Is(err, store.ErrNotFound) || err == nil && !run.Private())
		switch {
		case quietly:
		case err != nil:
			slog.Error("slack.open_run", "err", err)
			h.move(ctx, s, whyNotAnswer)
		case !run.Open(h.c.Now()):
			why := whyNotAnswer
			if run.Needs != "" {
				why = "needs " + run.Needs
			}
			h.move(ctx, s, why)
		}
	}
	if s.moved {
		return s.direct, !s.lost
	}
	return s.room, true
}

// leave has m go on in private for why, unless it does already.
func (h *Handler) leave(ctx context.Context, m Message, why string) {
	s := m.stage
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.moved {
		h.move(ctx, s, why)
	}
}

// move has the answer of s go on in the person's direct messages, and the
// channel say why. s.mu is held.
func (h *Handler) move(ctx context.Context, s *stage, why string) {
	ctx = context.WithoutCancel(ctx)
	s.moved = true
	// Also what was not marked by what it asked for.
	if err := h.c.DB.OpenRuns().PrivateRun(ctx, s.conversation, "", h.c.Now()); err != nil {
		slog.Error("slack.open_run", "err", err)
	}
	m := s.room
	note := m.at.note()
	h.unpost(ctx, m, note)
	h.keep(ctx, m, func(p *progress) { p.Why, p.Note = why, "" })
	to, ok := h.direct(ctx, m, m.user)
	to.stage = nil
	if !ok {
		s.lost = true
		return
	}
	s.direct = to
	if err := h.c.DB.OpenRuns().Moved(ctx, s.conversation, to.Channel, to.ThreadTS); err != nil {
		slog.Error("slack.open_run", "err", err)
	}
	h.follows(ctx, to)
	if note != "" {
		ts := h.post(ctx, to, (&status{}).note(0, 0, true))
		h.keep(ctx, m, func(p *progress) { p.Note = ts })
	}
}

// inThread is m where it is now, without looking whether it is to move.
func (m Message) inThread() Message {
	s := m.stage
	if s == nil {
		return m
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.moved {
		return s.direct
	}
	return s.room
}

// chatOf is the chat conversation m is part of: that of a mention
// which was asked in its channel, wherever it is answered, and of the
// thread it moved to; else its thread's own.
func (h *Handler) chatOf(ctx context.Context, m Message) (string, error) {
	if m.at != nil && m.at.Conversation != "" {
		return m.at.Conversation, nil
	}
	id, err := h.c.DB.OpenRuns().At(ctx, m.Channel, m.ThreadTS)
	if id == "" {
		id = conversationID(m.Person, m)
	}
	return id, err
}

// closeOpen ends what m left in the channel, so that it goes on in the
// person's direct messages.
func (h *Handler) closeOpen(ctx context.Context, m Message) {
	if !m.at.inChannel() {
		return
	}
	h.unpost(ctx, m.open(), m.at.note())
	h.keep(ctx, m, func(p *progress) { p.Note = "" })
}

// quiet is an answer's text that names no one and no group so that Slack
// would notify them: a thread's text may have asked for it.
func quiet(s string) string {
	return strings.NewReplacer("<!", "< !", "<@", "< @", "@channel", "@\u2060channel", "@here", "@\u2060here", "@everyone", "@\u2060everyone").Replace(s)
}

// reason is why, as the channel is told it.
func reason(why string) string { return escape(quiet(brief(why, maxNeeds))) }
