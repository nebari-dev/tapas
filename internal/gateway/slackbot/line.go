package slackbot

import (
	"slices"
	"sync"
)

// How many messages are answered at once and how many may wait.
const (
	// maxTurns is for everyone together.
	maxTurns = 32
	// maxPersonTurns is for one person: one fewer than the conversations
	// their chat app runs at once (chatbridge.Config.Max), so the browser's
	// chat still answers while Slack's messages run.
	maxPersonTurns = 3
	// maxWaiting is how many messages of one person wait.
	maxWaiting = 20
)

// line orders the messages being answered. Messages of different
// conversations run side by side; those of one conversation run one after
// the other, in the order they joined.
type line struct {
	mu      sync.Mutex
	running []*place
	waiting []*place
}

// place is a message's place in the line; start is closed when its turn
// comes.
type place struct {
	person, conversation string
	start                chan struct{}
}

// join puts a message of person's for conversation in the line; false when
// too many of theirs wait. The caller waits for start, then calls leave.
func (l *line) join(person, conversation string) (*place, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := &place{person: person, conversation: conversation, start: make(chan struct{})}
	if !l.free(p) && count(l.waiting, person) >= maxWaiting {
		return nil, false
	}
	l.waiting = append(l.waiting, p)
	l.advance()
	return p, true
}

// move makes p part of conversation, where it goes on.
func (l *line) move(p *place, conversation string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p.conversation = conversation
}

// queued reports whether a message of conversation waits.
func (l *line) queued(conversation string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.ContainsFunc(l.waiting, func(p *place) bool { return p.conversation == conversation })
}

// leave ends p's turn, or its wait, and starts those it held up.
func (l *line) leave(p *place) {
	l.mu.Lock()
	defer l.mu.Unlock()
	is := func(o *place) bool { return o == p }
	l.running, l.waiting = slices.DeleteFunc(l.running, is), slices.DeleteFunc(l.waiting, is)
	l.advance()
}

// advance starts every waiting message that may run, the oldest first.
func (l *line) advance() {
	l.waiting = slices.DeleteFunc(l.waiting, func(p *place) bool {
		if !l.free(p) {
			return false
		}
		l.running = append(l.running, p)
		close(p.start)
		return true
	})
}

// free reports whether p may run now.
func (l *line) free(p *place) bool {
	return len(l.running) < maxTurns && count(l.running, p.person) < maxPersonTurns &&
		!slices.ContainsFunc(l.running, func(o *place) bool { return o.conversation == p.conversation })
}

func count(ps []*place, person string) int {
	n := 0
	for _, p := range ps {
		if p.person == person {
			n++
		}
	}
	return n
}
