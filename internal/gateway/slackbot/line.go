package slackbot

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// How many messages are answered at once and how many may wait.
const (
	// maxTurns is for everyone together, on one gateway.
	maxTurns = 32
	// maxPersonTurns is for one person, on all gateways: one fewer than the
	// conversations their chat app runs at once (chatbridge.Config.Max), so
	// the browser's chat still answers while Slack's messages run.
	maxPersonTurns = 3
	// maxWaiting is how many messages of one person wait on one gateway.
	maxWaiting = 20
	// turnEvery is how often a waiting message looks whether its turn came:
	// the one before it may end on another gateway.
	turnEvery = 500 * time.Millisecond
)

// line is the messages this gateway answers. Whose turn it is the store
// says (store.SlackEvents.Begin), so that every gateway keeps the same
// order: messages of different conversations run side by side, those of one
// conversation one after the other, in the order they came.
type line struct {
	mu      sync.Mutex
	running int
	waiting map[string]int
	// ended is closed when a message ends here, so those waiting look at once.
	ended chan struct{}
}

// place is a message's place in the line; whether it began is its own
// goroutine's to say.
type place struct {
	person string
	began  bool
}

// join puts a message of person's in the line; false when too many of
// theirs wait: it may still begin at once, but not wait. The caller then
// calls leave.
func (l *line) join(person string) (p *place, mayWait bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting == nil {
		l.waiting, l.ended = map[string]int{}, make(chan struct{})
	}
	l.waiting[person]++
	return &place{person: person}, l.waiting[person] <= maxWaiting
}

// begin has p begin when this gateway runs fewer than maxTurns and turn
// says it is its turn.
func (l *line) begin(p *place, turn func() bool) bool {
	l.mu.Lock()
	if l.running >= maxTurns {
		l.mu.Unlock()
		return false
	}
	l.running++
	l.mu.Unlock()
	p.began = turn()
	l.mu.Lock()
	defer l.mu.Unlock()
	if p.began {
		l.unwait(p)
	} else {
		l.running--
	}
	return p.began
}

// leave ends p's turn, or its wait.
func (l *line) leave(p *place) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !p.began {
		l.unwait(p)
		return
	}
	l.running--
	close(l.ended)
	l.ended = make(chan struct{})
}

func (l *line) unwait(p *place) {
	if l.waiting[p.person]--; l.waiting[p.person] == 0 {
		delete(l.waiting, p.person)
	}
}

// next is closed when a message ends on this gateway.
func (l *line) next() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ended
}

// begin reports whether it is m's turn, which it then keeps.
func (h *Handler) begin(ctx context.Context, m Message, p *place) bool {
	return p.began || h.line.begin(p, func() bool {
		ok, err := h.c.DB.SlackEvents().Begin(ctx, m.event, m.holder, p.person, maxPersonTurns)
		if err != nil && ctx.Err() == nil {
			slog.Error("slack.event_record", "err", err)
		}
		return ok
	})
}

// await waits for m's turn; false when ctx ended before.
func (h *Handler) await(ctx context.Context, m Message, p *place) bool {
	t := time.NewTicker(turnEvery)
	defer t.Stop()
	for {
		ended := h.line.next()
		if h.begin(ctx, m, p) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ended:
		case <-t.C:
		}
	}
}
