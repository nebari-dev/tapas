package slackbot

import (
	"context"
	"log/slog"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// statusEvery is how often the note of a running answer is brought up to
// date, by default: Slack takes about 50 edits a minute of the whole app.
const statusEvery = 8 * time.Second

// hourglass are the two emoji the note turns over between, so it moves.
var hourglass = [2]string{":hourglass_flowing_sand:", ":hourglass:"}

// status is what the note of a running answer says: how long it has taken,
// what the agent last said it is about, and what it is doing, in words for
// anyone and never a command.
type status struct {
	mu          sync.Mutex
	said, doing string
}

func (s *status) set(step chat.Step, words string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if step.Said != "" {
		s.said = short(step.Said)
		return
	}
	s.doing = words
}

// note is what the note shows at its nth change, after took.
func (s *status) note(n int, took time.Duration) message {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := hourglass[n%2] + " *Working on it*"
	if m := int(took.Minutes()); m > 0 {
		head += " · " + strconv.Itoa(m) + " min"
	}
	blocks := []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": head}}}
	for _, line := range []string{s.said, s.doing} {
		if line != "" {
			blocks = append(blocks, footnote(plain(line)))
		}
	}
	return message{text: working, blocks: blocks}
}

// follow keeps the note ts of m up to date with s until stop is called,
// which returns once no change of it is on its way.
func (h *Handler) follow(m Message, ts string, s *status) (stop func()) {
	keys, err := h.keys.load()
	if ts == "" || err != nil {
		return func() {}
	}
	end, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		start := time.Now()
		tick := time.NewTicker(h.c.StatusEvery)
		defer tick.Stop()
		for n := 1; ; n++ {
			select {
			case <-end:
				return
			case <-tick.C:
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			// Tried once: the next change says it all again.
			if err := h.api.once(ctx, keys.token, "chat.update", updateArgs(m.Channel, ts, s.note(n, time.Since(start))), nil); err != nil {
				slog.Warn("slack.status_failed", "channel", m.Channel, "err", err)
			}
			cancel()
		}
	}()
	return func() {
		close(end)
		<-ended
	}
}

// The commands whose purpose their first words tell.
var purposes = []struct {
	command *regexp.Regexp
	words   string
}{
	{regexp.MustCompile(`\b(pip3?|uv|npm|pnpm|yarn|pixi|conda|mamba|apt|apt-get)\b[^|;&]*\b(install|add|sync|i)\b`), "Installing what it needs"},
	{regexp.MustCompile(`\b(pytest|vitest|go test|npm test|cargo test)\b`), "Checking that it works"},
	{regexp.MustCompile(`(?i)\b(playwright|screenshot|chromium)\b`), "Looking at the result"},
}

// words says what step does, for someone who does not code; never the
// command itself.
func (h *Handler) words(ctx context.Context, step chat.Step) string {
	name := path.Base(step.File)
	switch {
	case step.Waiting:
		return "Waiting for you to approve or deny the change"
	case step.Tool == "":
		return "Thinking"
	case step.Tool == "read" && (name == "SKILL.md" || name == "AGENTS.md"):
		return "Reading up on how to do this"
	case step.Tool == "read" && step.File != "":
		return "Reading " + short(name)
	case step.Tool == "read":
		return "Reading a file"
	case step.Tool == "write" && step.File != "":
		return "Writing " + short(name)
	case step.Tool == "write":
		return "Writing a file"
	case step.Tool == "edit" && step.File != "":
		return "Changing " + short(name)
	case step.Tool == "edit":
		return "Changing a file"
	case step.Tool == "grep", step.Tool == "find", step.Tool == "ls":
		return "Looking through files"
	case step.Tool == "bash":
		for _, p := range purposes {
			if p.command.MatchString(step.Command) {
				return p.words
			}
		}
		return "Running a command"
	}
	rest, mcp := strings.CutPrefix(step.Tool, "mcp__")
	if !mcp {
		return "Using " + spaced(step.Tool)
	}
	server, tool, _ := strings.Cut(rest, "__")
	if server != "tapas" {
		return "Using " + spaced(server)
	}
	slug, _, connector := strings.Cut(tool, "__")
	if !connector {
		return "Using " + h.c.Product
	}
	if c, err := h.c.DB.Connectors().BySlug(ctx, slug); err == nil && c.Name != "" {
		return "Using " + short(c.Name)
	}
	return "Using " + spaced(slug)
}

// spaced is a tool's name as words.
func spaced(s string) string {
	return short(strings.NewReplacer("_", " ", "-", " ").Replace(s))
}

// short is s on one line without Markdown's marks, cut to fit a note.
func short(s string) string {
	s = strings.Join(strings.Fields(strings.NewReplacer("`", "", "**", "").Replace(s)), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:199]) + "…"
	}
	return s
}
