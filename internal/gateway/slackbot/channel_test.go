package slackbot_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// here is what a fixture's chat does for a channel: places are the channels
// its agent was asked to work for, noStart why it cannot, asked and ids what
// it was asked and where, and answers or lates what it gives.
type here struct {
	places   []string
	noStart  error
	asked    []chat.Question
	ids      []string
	answer   chat.Answer
	err      error
	files    map[string]string
	rejoined []string
	// hold, when set, keeps it starting until it is closed.
	hold chan struct{}
}

type hereKey struct{}

func (c fakeChat) Channel(ctx context.Context, place string, starting func()) (context.Context, error) {
	starting()
	if c.f.here.hold != nil {
		<-c.f.here.hold
	}
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.here.places = append(c.f.here.places, place)
	return context.WithValue(ctx, hereKey{}, true), c.f.here.noStart
}

// working is a mention whose agent in the open says it has to work on it.
func workingHere(t *testing.T) *fixture {
	t.Helper()
	f := inChannel(t)
	f.open, f.openAnswer = true, chat.Answer{Here: true}
	f.here.answer = chat.Answer{Text: "The app is up."}
	return f
}

// left are the texts that stay in the channel.
func (f *fixture) left() []string {
	var out []string
	for i, p := range f.posts {
		if p.Channel == "C0001" && !slices.Contains(f.deleted, "ts-"+string(rune('1'+i))) {
			out = append(out, p.Text)
		}
	}
	return out
}

// What takes work but nothing of the person's is done by the channel's own
// agent, asked with the thread, and its answer and files are posted there.
// Nothing reaches the person's own chat.
func TestWorkForAChannelIsAnsweredThere(t *testing.T) {
	t.Parallel()
	f := workingHere(t)
	f.here.answer.Files = []string{"work/plot.png"}
	// It has no post of its own to ask for: one it asks for all the same is nobody's.
	f.here.answer.Posts = []chat.Post{{Text: "Launch day.", Place: "channel"}}
	f.here.files, f.home = map[string]string{"work/plot.png": "the channel's"}, map[string]string{"work/plot.png": "the person's"}
	f.api["/files.getUploadURLExternal"] = `{"ok":true,"upload_url":"` + f.slackURL + `/upload/1","file_id":"F0009"}`
	f.api["/files.completeUploadExternal"] = `{"ok":true,"files":[{"id":"F0009"}]}`
	f.api["/upload/1"] = "OK"
	f.deliver(mentioned("U0001", "<@U0BOT> plot it", map[string]any{"thread_ts": "1700000000.000010"}), nil)
	posts, ran := f.got()
	if len(ran) != 0 || !slices.Equal(f.here.places, []string{"T0001/C0001"}) || len(f.here.asked) != 1 ||
		f.here.asked[0].Public || !strings.Contains(f.here.asked[0].Text, "Carol: The export is broken") || f.here.ids[0] == f.openIDs[0] {
		t.Fatalf("ran %+v, here %+v", ran, f.here)
	}
	if len(posts) != 2 || posts[1].Channel != "C0001" || posts[1].Thread != "1700000000.000010" || f.shown[1].Markdown != "The app is up." {
		t.Fatalf("posted %+v", posts)
	}
	asked := strings.Join(f.asked, "\n")
	if !strings.Contains(asked, "/upload/1 the channel's") || !strings.Contains(asked, `"channel_id":"C0001"`) || !slices.Equal(f.deleted, []string{"ts-1"}) {
		t.Errorf("asked %s, deleted %v", asked, f.deleted)
	}
}

// While the channel's computer starts the note there says so.
func TestTheNoteSaysThatTheChannelsComputerStarts(t *testing.T) {
	t.Parallel()
	f := inChannel(t, func(c *slackbot.Config) { c.StatusEvery = 5 * time.Millisecond })
	f.open, f.openAnswer, f.here.answer, f.here.hold = true, chat.Answer{Here: true}, chat.Answer{Text: "Done."}, make(chan struct{})
	said := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.ContainsFunc(f.changed, func(b blocks) bool {
			return slices.ContainsFunc(b.Notes, func(n string) bool { return strings.HasPrefix(n, "Now: Starting a computer for this channel.") })
		})
	}
	go func() {
		defer close(f.here.hold)
		for end := time.Now().Add(10 * time.Second); !said() && time.Now().Before(end); time.Sleep(time.Millisecond) {
		}
	}()
	f.deliver(mentioned("U0001", "<@U0BOT> build it", nil), nil)
	if !said() {
		t.Errorf("the note said %+v", f.changed)
	}
}

// A question that takes no work starts nothing.
func TestAPlainQuestionStartsNoPod(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]chat.Answer{
		"answered": {Text: "It runs apps."}, "private": {Private: true, Needs: "calendar"}, "both": {Private: true, Here: true},
	} {
		f := workingHere(t)
		f.openAnswer = answer
		f.deliver(mentioned("U0001", "<@U0BOT> how does it work?", nil), nil)
		if len(f.here.places) != 0 {
			t.Errorf("%s: started for %q", name, f.here.places)
		}
	}
}

// What the channel's agent cannot answer there goes to the person's direct
// messages, from the start, and the channel is told why in the app's words.
func TestWhatTheChannelsAgentCannotDoIsAnsweredInPrivate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set func(*fixture)
		why string
		// direct is said to the person.
		direct string
	}{
		"cannot start":    {func(f *fixture) { f.here.noStart = problem.New(409, "No machine has room") }, "could not start here", "No machine has room"},
		"fails to start":  {func(f *fixture) { f.here.noStart = errors.New("dial 10.0.0.1") }, "could not start here", ""},
		"needs their own": {func(f *fixture) { f.here.answer = chat.Answer{Private: true, Needs: "files", Text: "Dana earns 10"} }, "needs file access", ""},
		"closed":          {func(f *fixture) { f.here.err = errors.New("closed") }, "could not answer here", ""},
		"a change":        {func(f *fixture) { f.here.answer.Plans = []string{"p-1"} }, "changes are made with your account", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := workingHere(t)
			tc.set(f)
			f.answer = chat.Answer{Text: "The private answer"}
			f.deliver(mentioned("U0001", "<@U0BOT> build it", nil), nil)
			if _, ran := f.got(); len(ran) != 1 || f.count("The private answer") != 1 {
				t.Fatalf("ran %+v, posted %+v", ran, f.posts)
			}
			if got, want := f.left(), []string{"Replying in DM: " + tc.why + "."}; !slices.Equal(got, want) {
				t.Errorf("left %q in the channel, want %q", got, want)
			}
			for _, p := range f.posts {
				if strings.Contains(p.Text, "10.0.0.1") {
					t.Errorf("said %q", p.Text)
				}
				if strings.HasPrefix(p.Text, "About ") && !strings.HasSuffix(p.Text, tc.direct) {
					t.Errorf("told the person %q", p.Text)
				}
			}
		})
	}
}

// A gateway that takes the work up goes on with the channel's agent, and
// asks neither agent twice.
func TestWorkForAChannelIsTakenUp(t *testing.T) {
	t.Parallel()
	f := workingHere(t)
	left(f, true, `{"public":true,"here":true,"note":"ts-old","question":"q1","begun":true}`, mentioned("U0001", "<@U0BOT> build it", nil))
	f.h.Resume(context.Background())
	f.h.Wait()
	posts, ran := f.got()
	if len(ran) != 0 || len(f.openly) != 0 || len(f.here.asked) != 0 || !slices.Equal(f.here.rejoined, []string{"q1"}) {
		t.Fatalf("ran %+v, openly %+v, here %+v", ran, f.openly, f.here)
	}
	if len(posts) != 1 || posts[0].Channel != "C0001" || f.shown[0].Markdown != "The app is up." || !slices.Equal(f.deleted, []string{"ts-old"}) {
		t.Errorf("posted %+v, deleted %v", posts, f.deleted)
	}
}

// Files are posted in a channel only from the channel's own agent: the one
// that answers in the open has none, so what it names is not opened.
func TestAPlainAnswerPostsNoFiles(t *testing.T) {
	t.Parallel()
	f := workingHere(t)
	f.home = map[string]string{"work/plot.png": "the person's"}
	f.openAnswer = chat.Answer{Text: "It runs apps.", Files: []string{"work/plot.png"}}
	f.deliver(mentioned("U0001", "<@U0BOT> how does it work?", nil), nil)
	if got := f.left(); len(got) != 1 {
		t.Fatalf("posted %q", got)
	}
	if asked := strings.Join(f.asked, "\n"); strings.Contains(asked, "/upload/") || strings.Contains(asked, "files.getUploadURLExternal") {
		t.Errorf("asked %s", asked)
	}
}
