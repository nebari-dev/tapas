package slackbot_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// While the agent works, the note says what it is doing, in the agent's own
// words, with a link to the chat it does it in, and is gone once
// the answer is posted.
func TestTheNoteSaysWhatIsHappening(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		steps []chat.Step
		want  []string
	}{
		"doing":       {[]chat.Step{{Doing: "Finding Bob's calendar"}, {}}, []string{"Now: Finding Bob's calendar"}},
		"no words":    {[]chat.Step{{}}, nil},
		"said twice":  {[]chat.Step{{Doing: "One"}, {Doing: "One"}}, []string{"Now: One"}},
		"what it did": {[]chat.Step{{Doing: "One"}, {Doing: "Two"}, {Doing: "Three"}, {Doing: "Four"}, {Doing: "Five"}}, []string{"• Two", "• Three", "• Four", "Now: Five"}},
		"waiting":     {[]chat.Step{{Doing: "One"}, {Waiting: true}}, []string{"Now: Waiting for you to approve or deny the change"}},
		"decided":     {[]chat.Step{{Doing: "One"}, {Waiting: true}, {}}, []string{"Now: One"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, func(c *slackbot.Config) { c.StatusEvery = 5 * time.Millisecond })
			f.steps, f.hold = tc.steps, make(chan struct{})
			f.deliver(dm("Ev0001", "T0001", "U0001", "draw it", nil), map[string]string{"wait": "no"})
			// The first changes may come before the steps do.
			var want []string
			f.eventually(func() bool {
				n := len(f.changed)
				if len(f.ids) > 0 {
					want = append(slices.Clone(tc.want), "<"+publicURL+"/chat/"+f.ids[0]+"|Open in PowerShift>")
				}
				return n > 2 && len(f.changed[n-1].Notes) > 0 && slices.Equal(f.changed[n-1].Notes[1:], want)
			})
			close(f.hold)
			f.h.Wait()
			f.mu.Lock()
			defer f.mu.Unlock()
			last := f.changed[len(f.changed)-1]
			if !strings.HasSuffix(last.Notes[0], ": *Working on it*") || !slices.Equal(last.Notes[1:], want) {
				t.Errorf("the note says %q, want %q", last.Notes, want)
			}
			if !slices.Equal(f.deleted, []string{"ts-1"}) {
				t.Errorf("took back %v", f.deleted)
			}
		})
	}
}

// The note is edited less often the more answers are being made, as Slack
// limits the whole app.
func TestTheNotesKeepToSlacksLimit(t *testing.T) {
	t.Parallel()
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

// The note says how long the answer has taken, in seconds at first, so it
// changes each time it is brought up to date.
func TestTheNoteCountsTheSeconds(t *testing.T) {
	t.Parallel()
	for took, want := range map[time.Duration]string{
		0: "*Working on it*", 5 * time.Second: "*Working on it* · 5 s", 59 * time.Second: "*Working on it* · 59 s",
		60 * time.Second: "*Working on it* · 1 min", 125 * time.Second: "*Working on it* · 2 min 5 s",
	} {
		if got := slackbot.NoteHead(took); !strings.HasSuffix(got, ": "+want) {
			t.Errorf("after %v: %q, want %q", took, got, want)
		}
	}
}
