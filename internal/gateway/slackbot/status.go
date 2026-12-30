package slackbot

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// statusEvery is how often the note of a running answer is brought up to
// date, by default.
const statusEvery = 5 * time.Second

// maxEdits is how many edits a minute all notes together make at
// statusEvery: Slack takes about 50 of the whole app.
const maxEdits = 45

// everyTick is at which ticks a note is edited while running notes are:
// every one, every second one and so on, to keep to maxEdits.
func everyTick(running int64) int64 {
	perMinute := running * int64(time.Minute/statusEvery)
	return max(1, (perMinute+maxEdits-1)/maxEdits)
}

// hourglass are the two emoji the note turns over between, so it moves.
var hourglass = [2]string{":hourglass_flowing_sand:", ":hourglass:"}

// maxDone is how many of the things the agent did before a note shows.
const maxDone = 3

// status is what the note of a running answer says: how long it has taken
// and what the agent says it is doing (chat.Step), the last things
// it said before that, and whether it waits for the person.
type status struct {
	mu      sync.Mutex
	doing   string
	waiting bool
	done    []string
	// chat links to the chat, shown once the agent has begun: until then
	// there may be no chat to open.
	chat  string
	begun bool
}

// maxDoing is the most shown of what the agent says it is doing, in
// characters.
const maxDoing = 200

func (s *status) set(step chat.Step) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.begun, s.waiting = true, step.Waiting
	doing := brief(step.Doing, maxDoing)
	if doing == "" || doing == s.doing {
		return
	}
	if s.doing != "" {
		s.done = append(s.done, s.doing)
		s.done = s.done[max(0, len(s.done)-maxDone):]
	}
	s.doing = doing
}

// noteHead is the note's first line at its nth change: how long the answer
// has taken.
func noteHead(n int, took time.Duration) string {
	head, sep := hourglass[n%2]+" *Working on it*", " · "
	m, sec := int(took/time.Minute), int(took%time.Minute/time.Second)
	if m > 0 {
		head, sep = head+sep+strconv.Itoa(m)+" min", " "
	}
	if sec > 0 {
		head += sep + strconv.Itoa(sec) + " s"
	}
	return head
}

// note is what the note shows at its nth change, after took; links is
// whether it links to the chat, which only its person can open.
func (s *status) note(n int, took time.Duration, links bool) message {
	s.mu.Lock()
	defer s.mu.Unlock()
	blocks := []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": noteHead(n, took)}}}
	// A line each: Slack shows a line break in one as a space.
	for _, d := range s.done {
		blocks = append(blocks, footnote(plain("• "+d)))
	}
	switch {
	case s.waiting:
		blocks = append(blocks, footnote(plain("Now: Waiting for you to approve or deny the change")))
	case s.doing != "":
		blocks = append(blocks, footnote(plain("Now: "+s.doing)))
	}
	if links && s.begun && s.chat != "" {
		blocks = append(blocks, footnote(map[string]any{"type": "mrkdwn", "text": s.chat}))
	}
	return message{text: working, blocks: blocks}
}

// follow keeps the note of m up to date with s until stop is called, which
// returns once no change of it is on its way. It has m move as soon as it
// is to (here).
func (h *Handler) follow(m Message, s *status) (stop func()) {
	keys, err := h.keys.load()
	if m.at.note() == "" || err != nil {
		return func() {}
	}
	end, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		h.notes.Add(1)
		defer h.notes.Add(-1)
		start := time.Now()
		tick := time.NewTicker(h.c.StatusEvery)
		defer tick.Stop()
		n := 0
		for ticks := int64(1); ; ticks++ {
			select {
			case <-end:
				return
			case <-tick.C:
			}
			if ticks%everyTick(h.notes.Load()) != 0 {
				continue
			}
			n++
			// What it says is settled before it is looked up where (stage).
			linked, bare := s.note(n, time.Since(start), true), s.note(n, time.Since(start), false)
			at, ok := h.here(context.Background(), m)
			ts := m.at.note()
			if !ok || ts == "" {
				continue
			}
			if at.inRoom() {
				linked = bare
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			// Tried once: the next change says it all again.
			if err := h.api.once(ctx, keys.token, "chat.update", updateArgs(at.Channel, ts, linked), nil); err != nil {
				slog.Warn("slack.status_failed", "channel", at.Channel, "err", err)
			}
			cancel()
		}
	}()
	return func() {
		close(end)
		<-ended
	}
}
