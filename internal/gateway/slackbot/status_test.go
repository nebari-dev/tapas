package slackbot_test

import (
	"fmt"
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
		"no words":    {[]chat.Step{{}}, []string{"Now: Passing the message to the agent"}},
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

// says is what the last change of the note, or else the first post, says is
// going on, and whether it links to the chat. f is locked.
func (f *fixture) says() (line string, linked bool) {
	b := f.shown[0]
	if n := len(f.changed); n > 0 {
		b = f.changed[n-1]
	}
	for _, n := range b.Notes {
		if s, ok := strings.CutPrefix(n, "Now: "); ok {
			line = s
		}
		linked = linked || strings.Contains(n, "/chat/")
	}
	return line, linked
}

// The first note comes at once and says what is going on, whatever takes
// long: Slack to hand over a file or a thread, or the model.
func TestTheFirstNoteWaitsForNothing(t *testing.T) {
	t.Parallel()
	inThread := map[string]any{"thread_ts": "1700000000.000010"}
	withFile := map[string]any{"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "plan.pdf"}}}
	for name, tc := range map[string]struct {
		body, stuck, want string
	}{
		"the model": {dm("Ev0001", "T0001", "U0001", "hi", nil), "", "Passing the message to the agent"},
		"a file":    {dm("Ev0001", "T0001", "U0001", "hi", withFile), "/files.info", "Getting the files"},
		"a thread":  {mentioned("U0001", "<@U0BOT> why?", inThread), "/conversations.replies", "Reading the thread"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := inChannel(t)
			never := make(chan struct{})
			f.open, f.hold, f.stuck = true, never, map[string]chan struct{}{tc.stuck: never}
			sent := time.Now()
			f.deliver(tc.body, map[string]string{"wait": "no"})
			f.eventually(func() bool { return len(f.posts) > 0 })
			if took := time.Since(sent); took > time.Second {
				t.Errorf("the first note took %v", took)
			}
			f.mu.Lock()
			if got, linked := f.says(); got != tc.want || linked {
				t.Errorf("the first note says %q (linked %v), want %q", got, linked, tc.want)
			}
			f.mu.Unlock()
			close(never)
			f.h.Wait()
		})
	}
}

// Until the agent takes its first step, the note says what the answer waits
// on, each as it comes, for as long as that takes. It links to the chat
// once there is one to open.
func TestTheNoteSaysWhatTheAnswerWaitsOn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stages []chat.Stage
		steps  []chat.Step
		want   []string
		linked bool
	}{
		"starts":      {[]chat.Stage{chat.StagePassing, chat.StageStarting}, nil, []string{"Now: Starting the agent"}, false},
		"away":        {[]chat.Stage{chat.StageAway}, nil, []string{"Now: Waiting for the agent, which is not answering"}, false},
		"model quiet": {[]chat.Stage{chat.StageStarting, chat.StageReading}, nil, []string{"Now: Reading the message"}, true},
		"thinks":      {[]chat.Stage{chat.StageReading, chat.StageThinking}, nil, []string{"Now: Thinking"}, true},
		"no words":    {[]chat.Stage{chat.StageThinking, chat.StageTool}, []chat.Step{{}}, []string{"Now: Using a tool"}, true},
		"steps":       {[]chat.Stage{chat.StageThinking}, []chat.Step{{Doing: "Finding Bob's calendar"}}, []string{"Now: Finding Bob's calendar"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, func(c *slackbot.Config) { c.StatusEvery = 5 * time.Millisecond })
			f.stages, f.steps, f.hold = tc.stages, tc.steps, make(chan struct{})
			f.deliver(dm("Ev0001", "T0001", "U0001", "draw it", nil), map[string]string{"wait": "no"})
			f.eventually(func() bool {
				want := slices.Clone(tc.want)
				if tc.linked && len(f.ids) > 0 {
					want = append(want, "<"+publicURL+"/chat/"+f.ids[0]+"|Open in PowerShift>")
				}
				n := len(f.changed)
				return n > 0 && len(f.changed[n-1].Notes) > 0 && slices.Equal(f.changed[n-1].Notes[1:], want)
			})
			// It still says so while the model says nothing.
			f.mu.Lock()
			before, n := f.changed[len(f.changed)-1].Notes[1:], len(f.changed)
			f.mu.Unlock()
			f.eventually(func() bool { return len(f.changed) > n+3 })
			f.mu.Lock()
			if after := f.changed[len(f.changed)-1].Notes[1:]; !slices.Equal(after, before) {
				t.Errorf("the note went from %q to %q", before, after)
			}
			f.mu.Unlock()
			close(f.hold)
			f.h.Wait()
		})
	}
}

// While Slack hands over a file the note names it, as text.
func TestTheNoteNamesTheFileBeingSaved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *slackbot.Config) { c.StatusEvery = 5 * time.Millisecond })
	never := make(chan struct{})
	f.stages, f.hold = []chat.Stage{chat.StagePassing}, make(chan struct{})
	f.info = map[string]string{"F0001": `{"ok":true,"file":{"id":"F0001","name":"<!here> *plan*.pdf","mimetype":"application/pdf","size":4,
		"url_private_download":"` + f.slackURL + `/files/plan","shares":{"private":{"D0001":[{}]}}}}`}
	f.downloads, f.stuck = map[string]string{"/files/plan": "%PDF"}, map[string]chan struct{}{"/files/plan": never}
	f.deliver(dm("Ev0001", "T0001", "U0001", "read it", map[string]any{
		"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "plan.pdf"}},
	}), map[string]string{"wait": "no"})
	f.eventually(func() bool { got, _ := f.says(); return got == "Saving <!here> *plan*.pdf" })
	close(never)
	// The file is saved: the next change says what comes after it.
	f.eventually(func() bool { got, _ := f.says(); return got == "Passing the message to the agent" })
	close(f.hold)
	f.h.Wait()
}

// A mention that waits for the person's other answers says so where it was
// asked.
func TestAMentionThatWaitsSaysSo(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.hold, f.open, f.openAnswer = make(chan struct{}), true, chat.Answer{Text: "It runs apps."}
	noWait := map[string]string{"wait": "no"}
	for i := range 3 {
		ts := fmt.Sprintf("1700000000.00020%d", i)
		f.deliver(dm(fmt.Sprintf("Ev001%d", i), "T0001", "U0001", ts, in(ts)), noWait)
		f.eventually(func() bool { return len(f.ran) == i+1 })
	}
	f.deliver(mentioned("U0001", "<@U0BOT> how does it work?", nil), noWait)
	waitFor(t, func() bool { return f.count("Up next") == 1 })
	close(f.hold)
	f.h.Wait()
	if got := f.left(); len(got) != 1 || got[0] != "It runs apps." {
		t.Errorf("left %q in the channel", got)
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

// The note never shows a clock: only its emoji turns and what the agent says
// it is doing changes.
func TestTheNoteShowsNoTime(t *testing.T) {
	t.Parallel()
	for n, want := range []string{":hourglass_flowing_sand: *Working on it*", ":hourglass: *Working on it*"} {
		if got := slackbot.NoteHead(n); got != want {
			t.Errorf("at change %d: %q, want %q", n, got, want)
		}
	}
}
