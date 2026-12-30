package slackbot

import (
	"context"
	"errors"
	"log/slog"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
)

// startingHere is what the note says while the channel's agent starts.
const startingHere = "Starting a computer for this channel. The first time takes a few minutes."

// errNotStarted is why here has no answer when the channel's agent did not
// start.
var errNotStarted = errors.New("slackbot: the channel's agent did not start")

// here is the answer to m, a mention, whose words and thread are text, by
// the person's agent that works for its channel (chat.API.Channel): what
// that one reads, runs and makes is the channel's, and nothing of the
// person's. It returns the context its files are opened with.
func (h *Handler) here(ctx, pctx context.Context, m Message, text string, doing *status, w chat.Watch) (context.Context, chat.Answer, error) {
	cctx, err := h.c.Chat.Channel(pctx, h.c.TeamID+"/"+m.from.channel, func() { doing.set(chat.Step{Doing: startingHere}) })
	if err != nil {
		// What is not in words of ours is only logged.
		var d *problem.Details
		if errors.As(err, &d) {
			m.at.Detail = "I could not start there: " + d.Error()
		}
		slog.Warn("slack.channel_not_started", "person", m.Person, "err", err)
		return pctx, chat.Answer{}, errors.Join(errNotStarted, err)
	}
	wctx, cancel := context.WithTimeout(cctx, h.c.WorkTimeout)
	defer cancel()
	// Only what its own agent was asked is read there.
	m.asked = m.asked && m.at.Question != ""
	answer, err := h.answer(wctx, wctx, m, conversationID(m.Person+"\x00channel", m.open().at1()), func() chat.Question {
		return chat.Question{Text: text}
	}, w)
	return cctx, answer, err
}
