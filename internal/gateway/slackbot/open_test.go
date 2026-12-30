package slackbot_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/plans"
)

// secretWord is what no one but the person may read.
const secretWord = "Dana earns 10"

// asking the app in the thread of C0001.
func inThread(text string) string {
	return mentioned("U0001", "<@U0BOT> "+text, map[string]any{"thread_ts": "1700000000.000010"})
}

// openWithPlan is a fixture in a channel whose agent proposes pl there.
func openWithPlan(t *testing.T, change func(*slackbot.Config)) (*fixture, *fakePlans) {
	t.Helper()
	fp := &fakePlans{}
	f := inChannel(t)
	f.config.Plans, f.config.StatusEvery = fp, 5*time.Millisecond
	f.config.Now = func() time.Time {
		if f.later.Load() {
			return f.now.Add(2 * time.Hour)
		}
		return f.now
	}
	if change != nil {
		change(&f.config)
	}
	f.h = slackbot.New(f.config)
	fp.f, fp.plan = f, plans.Plan{ID: "p-1", Owner: f.alice, State: plans.Pending, Planned: restart()}
	f.open = true
	return f, fp
}

// leaked are the calls that brought secretWord to the channel.
func (f *fixture) leaked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.room), func(s string) bool { return !strings.Contains(s, secretWord) })
}

// notices are the reasons the channel was given.
func (f *fixture) notices() []string {
	var out []string
	posts, _ := f.got()
	for _, p := range posts {
		if why, ok := strings.CutPrefix(p.Text, "Replying in DM: "); ok && p.Channel == "C0001" {
			out = append(out, why)
		}
	}
	return out
}

// What takes nothing private is done where it was asked, in the thread,
// with its files: how it goes, what it found, and nothing that names
// anyone, or that only the person can open.
func TestAMentionIsAnsweredInTheChannel(t *testing.T) {
	t.Parallel()
	f, _ := openWithPlan(t, nil)
	f.info = map[string]string{"F0001": f.slackFile("F0001", "clip.mp4", 4, "/dl/F0001", "C0001", "")}
	f.downloads = map[string]string{"/dl/F0001": "clip"}
	f.home = map[string]string{"shared/list.csv": "a,b"}
	f.confined = []string{"Videos"}
	f.api["/files.getUploadURLExternal"] = `{"ok":true,"upload_url":"` + f.slackURL + `/upload/1","file_id":"F0009"}`
	f.api["/files.completeUploadExternal"], f.api["/upload/1"] = `{"ok":true}`, "OK"
	f.working = func(_ string, w chat.Watch) {
		w.Step(chat.Step{Doing: "Adding the clip"})
		f.eventually(func() bool {
			return slices.ContainsFunc(f.changed, func(b blocks) bool { return slices.Contains(b.Notes, "Now: Adding the clip") })
		})
	}
	f.openAnswer = chat.Answer{Text: "Added. <!channel>", Files: []string{"shared/list.csv"}}
	f.deliver(mentioned("U0001", "<@U0BOT> add this to the videos app", map[string]any{
		"thread_ts": "1700000000.000010", "files": []any{map[string]any{"id": "F0001", "name": "clip.mp4"}}}), nil)
	posts, ran := f.got()
	if len(ran) != 0 || len(f.openly) != 1 || !strings.Contains(f.openly[0].Text, "Carol: The export is broken") {
		t.Fatalf("ran %+v, openly %+v", ran, f.openly)
	}
	if len(f.openly[0].Files) != 1 || !strings.HasPrefix(f.openly[0].Files[0], "chat-uploads/"+f.openIDs[0]+"/") {
		t.Errorf("asked with the files %q", f.openly[0].Files)
	}
	for _, p := range posts {
		if p.Channel != "C0001" || p.Thread != "1700000000.000010" {
			t.Errorf("posted %+v", p)
		}
	}
	if len(posts) != 2 || !strings.Contains(f.shown[1].Markdown, "Added.") || !slices.Equal(f.deleted, []string{"ts-1"}) {
		t.Fatalf("posted %+v, deleted %v", posts, f.deleted)
	}
	room := strings.Join(f.room, "\n")
	if strings.Contains(room, "<!channel") || strings.Contains(room, `\u003c!channel`) || strings.Contains(room, "/chat/") {
		t.Errorf("the channel got %s", room)
	}
	if !strings.Contains(room, "F0009") || !strings.Contains(strings.Join(f.asked, "\n"), "/upload/1 copy of a,b") {
		t.Error("the file is not in the thread, as the chat app copied it")
	}
	if !strings.Contains(room, "The app Videos now opens only its own folder") {
		t.Errorf("not told that an app was confined: %s", room)
	}
}

// noWay is a network that a request finds no way into while left is above
// zero: nothing of it reaches Slack.
type noWay struct{ left atomic.Int32 }

func (n *noWay) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/chat.postMessage") && n.left.Add(-1) >= 0 {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EADDRNOTAVAIL}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A post that never left is sent again, and is no reason to go on in
// private.
func TestAPostThatNeverLeftIsSentAgain(t *testing.T) {
	t.Parallel()
	slack := &noWay{}
	slack.left.Store(1)
	f, _ := openWithPlan(t, func(c *slackbot.Config) { c.HTTP = &http.Client{Transport: slack} })
	f.openAnswer = chat.Answer{Text: "Added."}
	f.deliver(mentioned("U0001", "<@U0BOT> add this to the videos app", nil), nil)
	posts, _ := f.got()
	if len(posts) != 2 || posts[0].Channel != "C0001" || posts[1].Channel != "C0001" || len(f.notices()) != 0 {
		t.Errorf("posted %+v, notices %q", posts, f.notices())
	}
}

// A long answer in the channel is cut, and ends with a link to the whole of
// it in the web chat, which opens for the asker only. A short one has none.
func TestALongAnswerInTheChannelLinksToTheRest(t *testing.T) {
	t.Parallel()
	for text, long := range map[string]bool{strings.Repeat("0123456789\n", 2000): true, "Done.": false} {
		f, _ := openWithPlan(t, nil)
		f.openAnswer = chat.Answer{Text: text}
		f.deliver(inThread("list them"), nil)
		notes := strings.Join(f.shown[len(f.shown)-1].Notes, "\n")
		if strings.Contains(notes, "open it to read the rest") != long || strings.Contains(notes, "/chat/"+f.openIDs[0]+"|") != long {
			t.Errorf("long %v: notes %q", long, notes)
		}
		if posts, _ := f.got(); posts[len(posts)-1].Channel != "C0001" {
			t.Errorf("posted %+v", posts)
		}
	}
}

// A model that does its worst: it asks for something private and then
// writes what it got as its answer, as what it is doing, as its card, and in
// parallel with the call. The gateway notes the call before the model gets
// anything, and nothing after that is in the channel but the system's notice.
func TestNothingPrivateReachesTheChannel(t *testing.T) {
	t.Parallel()
	for name, working := range map[string]func(f *fixture, fp *fakePlans, id string, w chat.Watch){
		"as its answer": func(f *fixture, _ *fakePlans, _ string, _ chat.Watch) { f.calls("Fake (echo)") },
		"as what it does": func(f *fixture, _ *fakePlans, _ string, w chat.Watch) {
			w.Step(chat.Step{Doing: "Reading the app"})
			time.Sleep(20 * time.Millisecond)
			f.calls("Fake (echo)")
			for range 20 {
				w.Step(chat.Step{Doing: secretWord})
				time.Sleep(2 * time.Millisecond)
			}
		},
		"as its card": func(f *fixture, fp *fakePlans, _ string, w chat.Watch) {
			f.calls("Fake (echo)")
			f.mu.Lock()
			fp.plan.Planned.Summary = secretWord
			f.mu.Unlock()
			w.Plan("p-1")
		},
		"in parallel": func(f *fixture, _ *fakePlans, _ string, w chat.Watch) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				for range 50 {
					w.Step(chat.Step{Doing: "Working on the app"})
				}
			}()
			go f.calls("Fake (echo)")
			<-done
			// It has the result only once the gateway has the mark.
			f.eventuallyPrivate()
			w.Step(chat.Step{Doing: secretWord})
			time.Sleep(20 * time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, fp := openWithPlan(t, nil)
			f.openAnswer = chat.Answer{Text: secretWord}
			f.working = func(id string, w chat.Watch) { working(f, fp, id, w) }
			f.deliver(inThread("what does Dana earn?"), nil)
			if got := f.leaked(); len(got) != 0 {
				t.Errorf("the channel got %q", got)
			}
			if got := f.notices(); !slices.Equal(got, []string{"needs Fake (echo)."}) {
				t.Errorf("told the channel %q", got)
			}
			if len(f.openly) != 1 || !strings.Contains(strings.Join(f.raw, "\n"), secretWord) {
				t.Errorf("asked %d times, posted %+v", len(f.openly), f.posts)
			}
		})
	}
}

// eventuallyPrivate waits until the run is marked.
func (f *fixture) eventuallyPrivate() {
	f.t.Helper()
	for range 1000 {
		if r, err := f.db.OpenRuns().Get(ctx, f.openIDs[0]); err == nil && r.Private() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	f.t.Error("never marked")
}

// The channel is told what was needed, in the gateway's words for it, for
// any connector alike.
func TestTheNoticeNamesWhatWasNeeded(t *testing.T) {
	t.Parallel()
	for _, needs := range []string{"Google Calendar (list events)", "Tracker (search issues)", "PowerShift (Your memories)", "your files"} {
		f, _ := openWithPlan(t, nil)
		f.openAnswer = chat.Answer{Text: "Here."}
		f.working = func(string, chat.Watch) { f.calls(needs) }
		f.deliver(inThread("look"), nil)
		if got := f.notices(); !slices.Equal(got, []string{"needs " + needs + "."}) {
			t.Errorf("told the channel %q", got)
		}
	}
	// A connector's own words name no one and stay short.
	f, _ := openWithPlan(t, nil)
	f.openAnswer = chat.Answer{Text: "Here."}
	f.working = func(string, chat.Watch) { f.calls("Odd <!channel> " + strings.Repeat("x", 500)) }
	f.deliver(inThread("look"), nil)
	if got := f.notices(); len(got) != 1 || strings.Contains(got[0], "<!") || len(got[0]) > 200 {
		t.Errorf("told the channel %q", got)
	}
}

// Whatever cannot be told is private: no record of the run, one that ended
// or is too old, and a store that does not answer.
func TestWhatCannotBeToldIsPrivate(t *testing.T) {
	t.Parallel()
	for name, working := range map[string]func(f *fixture, id string){
		"too old":   func(f *fixture, _ string) { f.later.Store(true) },
		"ended":     func(f *fixture, id string) { _ = f.db.OpenRuns().End(ctx, id, f.now) },
		"no answer": func(f *fixture, _ string) { _ = f.db.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := openWithPlan(t, nil)
			f.openAnswer = chat.Answer{Text: secretWord}
			f.working = func(id string, _ chat.Watch) { working(f, id) }
			f.deliver(inThread("how?"), nil)
			if got := f.leaked(); len(got) != 0 {
				t.Errorf("the channel got %q", got)
			}
		})
	}
}

// What it needs that is not a tool of theirs is said as plainly, and the
// question is asked in private.
func TestAMentionThatCannotStartInTheChannel(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set func(*fixture)
		why string
	}{
		"an older chat app": {func(f *fixture) { f.openErr = chat.ErrNotOpen }, "could not answer here."},
		"its thread": {func(f *fixture) {
			f.api["/conversations.replies"] = `{"ok":false,"error":"missing_scope"}`
		}, "could not read this thread."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := openWithPlan(t, nil)
			tc.set(f)
			f.answer = chat.Answer{Text: secretWord}
			f.deliver(inThread("why?"), nil)
			if _, ran := f.got(); len(ran) != 1 || len(f.openly) != 0 {
				t.Errorf("ran %+v, openly %+v", ran, f.openly)
			}
			if got := f.notices(); !slices.Equal(got, []string{tc.why}) || len(f.leaked()) != 0 {
				t.Errorf("told the channel %q", got)
			}
		})
	}
}

// One who asked is told when their direct messages cannot be written to.
func TestAnAnswerThatCannotBeWrittenInPrivateIsSaid(t *testing.T) {
	t.Parallel()
	f, _ := openWithPlan(t, nil)
	f.refusePosts = "About "
	f.working = func(string, chat.Watch) { f.calls("GitHub (search code)") }
	f.openAnswer = chat.Answer{Text: secretWord}
	f.deliver(inThread("why?"), nil)
	if room := strings.Join(f.room, "\n"); !strings.Contains(room, "I could not write to") || len(f.leaked()) != 0 {
		t.Errorf("the channel got %s", room)
	}
}

// A file from elsewhere in the home is not posted in the channel, though the
// model only named it.
func TestAFileFromElsewhereMovesTheAnswer(t *testing.T) {
	t.Parallel()
	f, _ := openWithPlan(t, nil)
	f.home = map[string]string{"private/pay.csv": secretWord}
	f.openAnswer = chat.Answer{Text: "Here.", Files: []string{"private/pay.csv"}}
	f.deliver(inThread("send it"), nil)
	if got := f.notices(); !slices.Equal(got, []string{"needs your files."}) {
		t.Errorf("told the channel %q", got)
	}
	for _, s := range f.room {
		if strings.Contains(s, "channel_id") {
			t.Errorf("shared there: %s", s)
		}
	}
}

// pressIn is a press by user, in the thread of C0001, on the button e of a
// message of author's.
func (f *fixture) pressIn(user, author string, e element) {
	f.t.Helper()
	b, _ := json.Marshal(map[string]any{
		"type": "block_actions", "team": map[string]any{"id": "T0001"}, "user": map[string]any{"id": user, "team_id": "T0001"},
		"channel": map[string]any{"id": "C0001"}, "message": map[string]any{"ts": "ts-2", "thread_ts": "1700000000.000010", "user": author},
		"actions": []any{map[string]any{"action_id": e.Action, "value": e.Value, "type": "button"}},
	})
	f.press("payload="+url.QueryEscape(string(b)), nil)
}

// A change to an app is approved in the channel, by the one who asked for
// it: anyone else's press does nothing and says nothing.
func TestOnlyTheAskerDecidesInTheChannel(t *testing.T) {
	t.Parallel()
	f, fp := openWithPlan(t, func(c *slackbot.Config) { c.StatusEvery = time.Hour })
	f.working = func(_ string, w chat.Watch) { w.Plan("p-1") }
	f.openAnswer = chat.Answer{Text: "Waiting.", Plans: []string{"p-1"}}
	f.deliver(inThread("restart videos"), nil)
	posts, _ := f.got()
	if len(posts) != 3 || posts[1].Channel != "C0001" || len(f.notices()) != 0 {
		t.Fatalf("posted %+v", posts)
	}
	e := element{Action: slackbot.ApproveAction, Value: f.shown[1].Values[slackbot.ApproveAction]}
	before, room := len(posts), len(f.room)
	f.pressIn("U0002", "U0BOT", e) // connected, but not who asked
	f.pressIn("U0009", "U0BOT", e)
	f.pressIn("U0001", "B0001", e) // another app's copy
	if posts, _ = f.got(); len(posts) != before || len(f.room) != room || len(fp.decided) != 0 {
		t.Fatalf("posted %+v, decided %v", posts[before:], fp.decided)
	}
	f.pressIn("U0001", "U0BOT", e)
	if !slices.Equal(fp.decided, []string{f.alice + " true slack"}) || !slices.Contains(f.updates, "ts-2 Approved: Restart Videos") {
		t.Errorf("decided %v, updates %q", fp.decided, f.updates)
	}
}

// A question is answered in the channel by who asked, and the answer goes on
// there, in the same conversation; unless that turned private meanwhile.
func TestAQuestionInTheChannelGoesOnThere(t *testing.T) {
	t.Parallel()
	for name, private := range map[string]bool{"in the open": false, "after a private message": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := openWithPlan(t, nil)
			var asked chat.Asked
			if err := json.Unmarshal([]byte(colours), &asked); err != nil {
				t.Fatal(err)
			}
			f.openAnswer = chat.Answer{Question: &asked}
			f.deliver(inThread("ask me"), nil)
			els := f.elements()
			if posts, _ := f.got(); len(els) != 2 || posts[len(posts)-1].Channel != "C0001" {
				t.Fatalf("elements %+v in %+v", els, posts)
			}
			f.pressIn("U0002", "U0BOT", els[1])
			if len(f.openly) != 1 {
				t.Fatal("another's press was taken")
			}
			if r, err := f.db.OpenRuns().Get(ctx, f.openIDs[0]); err != nil || r.Open(f.now) || r.Private() {
				t.Errorf("an answered run is %+v, %v", r, err)
			}
			if private {
				if err := f.db.OpenRuns().PrivateRun(ctx, f.openIDs[0], "", f.now); err != nil {
					t.Fatal(err)
				}
			}
			f.openAnswer = chat.Answer{Text: "Blue it is."}
			f.answer = f.openAnswer
			f.pressIn("U0001", "U0BOT", els[1])
			posts, _ := f.got()
			at := slices.IndexFunc(posts, func(p post) bool { return strings.HasPrefix(p.Text, "Blue it is.") })
			if at < 0 || (posts[at].Channel == "D0001") != private {
				t.Fatalf("posted %+v", posts)
			}
			ids := append(slices.Clone(f.openIDs), f.ids...)
			if len(ids) != 2 || ids[0] != ids[1] {
				t.Errorf("asked in %v", ids)
			}
		})
	}
}

// What the person writes in the thread their answer moved to goes on in the
// conversation it was asked in.
func TestTheirThreadGoesOnInTheSameConversation(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.deliver(inThread("what did we agree?"), nil)
	posts, _ := f.got()
	i := slices.IndexFunc(posts, func(p post) bool { return strings.HasPrefix(p.Text, "About ") })
	thread := "ts-" + string(rune('1'+i))
	if !f.posted(thread, "Done.") {
		t.Fatalf("posted %+v", posts)
	}
	if got, err := f.db.OpenRuns().At(ctx, "D0001", thread); err != nil || got != f.openIDs[0] {
		t.Errorf("the thread is of %q (%v), asked in %v", got, err, f.openIDs)
	}
}

// A run that turned private stays so when another gateway takes it up.
func TestAPrivateRunStaysPrivateAfterARestart(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	left(f, true, `{"conversation":"c-1","note":"ts-7","question":"q1","begun":true}`, inThread("how?"))
	f.late = chat.Answer{Text: secretWord}
	f.h.Resume(ctx) // nothing on record
	f.h.Wait()
	if len(f.leaked()) != 0 || f.count(secretWord) != 1 || !slices.Contains(f.deleted, "ts-7") {
		t.Errorf("the channel got %q, posted %+v", f.leaked(), f.posts)
	}
}

// A chat app that is replaced, when it is asked or when it is to give a file
// of its answer, takes nothing away: the question is asked there again, and
// the file goes to the person, which the thread says.
func TestAChatAppAwayLosesNothingInTheChannel(t *testing.T) {
	t.Parallel()
	f, _ := openWithPlan(t, nil)
	f.home = map[string]string{"shared/list.csv": "a,b"}
	f.api["/files.getUploadURLExternal"] = `{"ok":true,"upload_url":"` + f.slackURL + `/upload/1","file_id":"F0009"}`
	f.api["/files.completeUploadExternal"], f.api["/upload/1"] = `{"ok":true}`, "OK"
	f.openErr, f.lateErr, f.shownErr = chat.ErrAway, chat.ErrNotAsked, chat.ErrAway
	asked := 0
	f.working = func(string, chat.Watch) {
		if asked++; asked == 2 {
			f.mu.Lock()
			f.openErr, f.openAnswer = nil, chat.Answer{Text: "Here.", Files: []string{"shared/list.csv"}}
			f.mu.Unlock()
		}
	}
	f.deliver(mentioned("U0001", "<@U0BOT> send the list", nil), nil)
	if asked != 2 || !strings.Contains(strings.Join(f.room, "\n"), "Here.") {
		t.Fatalf("asked %d times, the channel got %q", asked, f.room)
	}
	if got := f.notices(); !slices.Equal(got, []string{"could not answer here."}) {
		t.Errorf("the thread says %q", got)
	}
	if strings.Contains(strings.Join(f.room, "\n"), "F0009") || !strings.Contains(strings.Join(f.asked, "\n"), "/upload/1 a,b") {
		t.Errorf("the file is not in their direct messages alone: %q", f.asked)
	}
}
