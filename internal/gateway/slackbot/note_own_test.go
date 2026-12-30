package slackbot_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// Slack returns the note in the thread, as it was posted before the read.
func TestTheAgentIsNotGivenTheAppsOwnNote(t *testing.T) {
	f := inChannel(t)
	f.open, f.openAnswer = true, chat.Answer{Text: "It runs apps."}
	gate := make(chan struct{})
	f.stuck = map[string]chan struct{}{"/conversations.replies": gate}
	f.deliver(mentioned("U0001", "<@U0BOT> why?", map[string]any{"thread_ts": "1700000000.000010"}), map[string]string{"wait": "no"})
	f.eventually(func() bool { return len(f.posts) > 0 })
	f.mu.Lock()
	msgs := []map[string]string{{"user": "U0003", "text": "The export is broken", "ts": "1700000000.000010"}, {"user": "U0001", "text": "why?", "ts": "1700000000.000100"}}
	for i, p := range f.posts {
		msgs = append(msgs, map[string]string{"user": "U0BOT", "text": p.Text, "ts": "ts-" + string(rune('1'+i))})
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "messages": msgs})
	f.api["/conversations.replies"] = string(b)
	f.mu.Unlock()
	close(gate)
	f.h.Wait()
	for _, q := range f.openly {
		if strings.Contains(q.Text, "Working on it") {
			t.Errorf("the agent was asked %q", q.Text)
		}
	}
}
