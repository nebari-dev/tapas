package slackbot

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
)

// startingHere is what the note says while the channel's agent starts.
const startingHere = "Starting a computer for this channel. The first time takes longer."

// errNotStarted is why here has no answer when the channel's agent did not
// start.
var errNotStarted = errors.New("slackbot: the channel's agent did not start")

// here is the answer to m, a mention, whose words and thread text gives, by
// the person's agent that works for its channel (chat.API.Channel): what
// that one reads, runs and makes is the channel's, and nothing of the
// person's. It returns the context its files are opened with. What it was
// asked is not asked again when it fails: part of it may be done.
func (h *Handler) here(ctx, pctx context.Context, m Message, text func() (string, error), doing *status, w chat.Watch) (context.Context, chat.Answer, error) {
	start := func() (context.Context, error) {
		return h.c.Chat.Channel(pctx, h.c.TeamID+"/"+m.from.channel, func() { doing.waitsOn(startingHere) })
	}
	cctx, err := start()
	var d *problem.Details
	refused := errors.As(err, &d) && (d.Status < http.StatusInternalServerError || d.Status == http.StatusGatewayTimeout)
	if err != nil && !refused && h.pause(ctx) {
		// Nothing was asked yet, and what did start is used. Not when it was
		// waited for, or may not start.
		cctx, err = start()
	}
	if err != nil {
		slog.Warn("slack.channel_not_started", "person", m.Person, "err", err)
		return pctx, chat.Answer{}, errors.Join(errNotStarted, err)
	}
	wctx, cancel := context.WithTimeout(cctx, h.c.WorkTimeout)
	defer cancel()
	// Only what its own agent was asked is read there.
	m.asked = m.asked && m.at.Question != ""
	answer, err := h.answer(wctx, wctx, m, conversationID(m.Person+"\x00channel", m.open().at1()), func() (chat.Question, error) {
		words, err := text()
		return chat.Question{Text: words}, err
	}, w)
	return cctx, answer, err
}
