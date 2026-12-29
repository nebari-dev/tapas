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
		"writing":    {[]chat.Step{{Said: "I will draw **three** layers."}, {Tool: "write", File: "/home/a/diagram.html"}}, []string{"I will draw three layers.", "Now: Writing diagram.html"}},
		"installing": {[]chat.Step{{Tool: "bash", Command: "cd /x && uv pip install graphviz"}}, []string{"Now: Installing what it needs"}},
		"a command":  {[]chat.Step{{Tool: "bash", Command: "sed -i s/secret/x/ a.py"}}, []string{"Now: Running a command"}},
		"connector":  {[]chat.Step{{Tool: "mcp__tapas__slack__slack_search"}}, []string{"Now: Using Slack"}},
		"platform":   {[]chat.Step{{Tool: "mcp__tapas__list_jobs"}}, []string{"Now: Using PowerShift"}},
		"waiting":    {[]chat.Step{{Tool: "bash"}, {Waiting: true}}, []string{"Now: Waiting for you to approve or deny the change"}},
		"thinking":   {[]chat.Step{{Tool: "bash"}, {}}, []string{"• Running a command", "Now: Thinking"}},
		// A quick step stays in view once it is over: the last three, a
		// repeated one once.
		"what it did": {[]chat.Step{{Tool: "ls"}, {}, {Tool: "bash"}, {}, {Tool: "mcp__tapas__slack__a"}, {Tool: "mcp__tapas__slack__a"}, {}, {Tool: "mcp__tapas__slack__b"}, {}, {Tool: "write"}, {Tool: "write", File: "a.html"}, {}},
			[]string{"• Running a command\n• Using Slack (2 times)\n• Writing a.html", "Now: Thinking"}},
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
			if !strings.HasSuffix(last.Notes[0], ": *Working on it* · 0 s") || !slices.Equal(last.Notes[1:], tc.want) {
				t.Errorf("the note says %q, want %q", last.Notes, tc.want)
			}
			if !slices.Equal(f.deleted, []string{"ts-1"}) {
				t.Errorf("took back %v", f.deleted)
			}
		})
	}
}

// The note says how long it has taken from the start, and is edited less
// often the more answers are being made, as Slack limits the whole app.
func TestTheNoteCountsAndKeepsToSlacksLimit(t *testing.T) {
	t.Parallel()
	for took, want := range map[time.Duration]string{5 * time.Second: "5 s", 65 * time.Second: "1 min 5 s", 2 * time.Minute: "2 min 0 s"} {
		if got := slackbot.Took(took); got != want {
			t.Errorf("%v is %q, want %q", took, got, want)
		}
	}
	for running := int64(1); running <= 32; running++ {
		every := time.Duration(slackbot.Every(running)) * 5 * time.Second
		if perMinute := float64(running) * float64(time.Minute) / float64(every); perMinute > 45 {
			t.Errorf("%d answers make %.0f edits a minute", running, perMinute)
		}
	}
	if slackbot.Every(1) != 1 || slackbot.Every(3) != 1 {
		t.Error("a few answers are not updated every time")
	}
}
