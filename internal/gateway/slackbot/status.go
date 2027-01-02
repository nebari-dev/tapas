package slackbot

import (
	"context"
	"log/slog"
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

// status is what the note of a running answer says: what the agent says it is doing
// (chat.Step) or what the answer waits on, the last things the agent said before
// that, and whether it waits for the person.
type status struct {
	mu sync.Mutex
	// doing is what the agent says it is doing, and on what the answer waits
	// on, in our words. One of them is "": the later of the two shows.
	doing, on string
	waiting   bool
	done      []string
	// chat links to the chat, shown once the conversation exists: until then
	// there is no chat to open.
	chat  string
	begun bool
}

// What an answer waits on before its question goes to the chat.
const (
	gettingFiles  = "Getting the files"
	readingThread = "Reading the thread"
	goingOn       = "Going on with the answer"
)

// stages are the words for what an answer waits on after that.
var stages = map[chat.Stage]string{
	chat.StagePassing:  "Passing the message to the agent",
	chat.StageStarting: "Starting the agent",
	chat.StageAway:     "Waiting for the agent, which is not answering",
	chat.StageReading:  "Reading the message",
	chat.StageThinking: "Thinking",
	chat.StageTool:     "Using a tool",
	chat.StageResult:   "Reading the result",
}

// first is what the answer to m waits on first.
func (m Message) first() string {
	switch {
	case m.asked:
		return goingOn
	case m.from.thread != "":
		return readingThread
	case len(m.files) > 0:
		return gettingFiles
	}
	return stages[chat.StagePassing]
}

// waitsOn has the note say on, in our words, as what the answer waits on.
func (s *status) waitsOn(on string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over()
	s.waiting = false
	s.on = brief(on, maxDoing)
}

// stage is chat.Watch.Stage.
func (s *status) stage(at chat.Stage) {
	s.waitsOn(stages[at])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.begun = s.begun || at >= chat.StageReading
}

// over counts what the agent was doing among what it did; s is locked.
func (s *status) over() {
	if s.doing != "" {
		s.done = append(s.done, s.doing)
		s.done = s.done[max(0, len(s.done)-maxDone):]
	}
	s.doing = ""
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
	s.over()
	if n := len(s.done); n > 0 && s.done[n-1] == doing {
		// It goes on with the same.
		s.done = s.done[:n-1]
	}
	s.doing, s.on = doing, ""
}

// noteHead is the note's first line at its nth change.
func noteHead(n int) string { return hourglass[n%2] + " *Working on it*" }

// note is what the note shows at its nth change.
func (s *status) note(n int) message {
	s.mu.Lock()
	defer s.mu.Unlock()
	blocks := []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": noteHead(n)}}}
	// A line each: Slack shows a line break in one as a space.
	for _, d := range s.done {
		blocks = append(blocks, footnote(plain("• "+d)))
	}
	switch {
	case s.waiting:
		blocks = append(blocks, footnote(plain("Now: Waiting for you to approve or deny the change")))
	case s.doing+s.on != "":
		blocks = append(blocks, footnote(plain("Now: "+s.doing+s.on)))
	}
	if s.begun && s.chat != "" {
		blocks = append(blocks, footnote(map[string]any{"type": "mrkdwn", "text": s.chat}))
	}
	return message{text: working, blocks: blocks}
}

// theNote is the note in a channel of a message being answered there.
type theNote struct {
	mu        sync.Mutex
	ts        string
	wake      func()
	stopWaits func()
}

// now has the note posted without more waiting.
func (n *theNote) now() { n.wake() }

// posted is the note's ts, "" until it is posted.
func (n *theNote) posted() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ts
}

// stop ends the changes of the note, and its posting: it returns once
// neither is on its way.
func (n *theNote) stop() { n.stopWaits() }

// noteOf keeps the note ts of m up to date with s until it is stopped. With
// ts "" and a wait it posts the note first, after that long or when told to
// (now).
func (h *Handler) noteOf(ctx context.Context, m Message, ts string, s *status, wait time.Duration) *theNote {
	if ts != "" || wait == 0 {
		return &theNote{ts: ts, wake: func() {}, stopWaits: h.follow(m, ts, s)}
	}
	woken, end, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	n := &theNote{wake: sync.OnceFunc(func() { close(woken) }), stopWaits: sync.OnceFunc(func() { close(end); <-ended })}
	go guarded("post a note", func() {
		defer close(ended)
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-end:
			return
		case <-woken:
		case <-t.C:
		}
		ts := h.post(ctx, m, s.note(0))
		n.mu.Lock()
		n.ts = ts
		n.mu.Unlock()
		stop := h.follow(m, ts, s)
		<-end
		stop()
	}, nil)
	return n
}

// follow keeps the note ts of m up to date with s until stop is called,
// which returns once no change of it is on its way.
func (h *Handler) follow(m Message, ts string, s *status) (stop func()) {
	keys, err := h.keys.load()
	if ts == "" || err != nil {
		return func() {}
	}
	end, ended := make(chan struct{}), make(chan struct{})
	go guarded("keep a note", func() {
		defer close(ended)
		h.notes.Add(1)
		defer h.notes.Add(-1)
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
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			// Tried once: the next change says it all again.
			if err := h.api.once(ctx, keys.token, "chat.update", updateArgs(m.Channel, ts, s.note(n)), nil); err != nil {
				slog.Warn("slack.status_failed", "channel", m.Channel, "err", err)
			}
			cancel()
		}
	}, nil)
	return sync.OnceFunc(func() {
		close(end)
		<-ended
	})
}
