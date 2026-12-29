package slackbot_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// While the agent works, the note says what it is doing, in plain words and
// never the command, and is gone once the answer is posted.
func TestTheNoteSaysWhatIsHappening(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		steps []chat.Step
		want  []string
	}{
		"writing":    {[]chat.Step{{Said: "I will draw **three** layers."}, {Tool: "write", File: "/home/a/diagram.html"}}, []string{"I will draw three layers.", "Writing diagram.html"}},
		"installing": {[]chat.Step{{Tool: "bash", Command: "cd /x && uv pip install graphviz"}}, []string{"Installing what it needs"}},
		"a command":  {[]chat.Step{{Tool: "bash", Command: "sed -i s/secret/x/ a.py"}}, []string{"Running a command"}},
		"connector":  {[]chat.Step{{Tool: "mcp__tapas__slack__slack_search"}}, []string{"Using Slack"}},
		"platform":   {[]chat.Step{{Tool: "mcp__tapas__list_jobs"}}, []string{"Using PowerShift"}},
		"waiting":    {[]chat.Step{{Tool: "bash"}, {Waiting: true}}, []string{"Waiting for you to approve or deny the change"}},
		"thinking":   {[]chat.Step{{Tool: "bash"}, {}}, []string{"Thinking"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, func(c *slackbot.Config) { c.StatusEvery = 5 * time.Millisecond })
			f.steps, f.hold = tc.steps, make(chan struct{})
			f.deliver(dm("Ev0001", "T0001", "U0001", "draw it", nil), map[string]string{"wait": "no"})
			f.eventually(func() bool { return len(f.changed) > 2 })
			close(f.hold)
			f.h.Wait()
			f.mu.Lock()
			defer f.mu.Unlock()
			last := f.changed[len(f.changed)-1]
			if !strings.HasSuffix(last.Notes[0], ": *Working on it*") || !slices.Equal(last.Notes[1:], tc.want) {
				t.Errorf("the note says %q, want %q", last.Notes, tc.want)
			}
			if !slices.Equal(f.deleted, []string{"ts-1"}) {
				t.Errorf("took back %v", f.deleted)
			}
		})
	}
}
