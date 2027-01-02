package slackbot_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
)

// toDirect are the only reasons a mention leaves its channel's thread for its
// person's direct messages, as the channel reads them: the agent there handed
// it over, as it takes something of theirs; it makes changes with their
// account, which they approve; and, until the channel's own agent takes files,
// it came with one.
var toDirect = []string{"uses your own access", "changes are made with your account", "has files"}

// stayed fails t when a mention of f moved for any other reason.
func (f *fixture) stayed() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.posts {
		if _, why, ok := strings.Cut(p.Text, "Replying in DM>: "); ok && !slices.Contains(toDirect, strings.TrimSuffix(why, ".")) {
			f.t.Errorf("moved to direct messages: %q", p.Text)
		}
	}
}

// What the thread says when its mention has no answer.
const (
	saidCannotAnswer = "I could not answer this. Mention me here again in a few minutes. If it stays so, send me a direct message."
	saidHalfDone     = "I could not finish this, and part of it may be done. Mention me here again to go on with it."
	saidNotStarted   = "I could not start a computer for this channel. Mention me here again in a few minutes, and tell an admin if it stays so."
	saidNoThread     = "I could not read this thread, so I did not answer. The Slack app may need to be invited to this channel. Then mention me here again."
	saidLate         = "I got to this message over an hour after you wrote it, and by then I do not read a thread any more. Mention me here again."
	saidNotYet       = "I cannot answer you here yet. Sign in to PowerShift and check your Slack account under <https://tapas.example.org/settings/connections|Connected accounts>. Then mention me here again."
)

// Every way a mention can end, and where: in the thread it was sent in, but
// for the reasons of toDirect.
func TestOnlyThePersonsOwnAccessLeavesTheThread(t *testing.T) {
	t.Parallel()
	thread := map[string]any{"thread_ts": inThread}
	file := map[string]any{"subtype": "file_share", "files": []any{map[string]any{"id": "F0001", "name": "a.csv"}}}
	ask := mentioned("U0001", "<@U0BOT> what did we agree?", thread)
	var q chat.Asked
	if err := json.Unmarshal([]byte(`{"question":"Which day?","fields":[{"name":"d","label":"Day","kind":"choice","options":[{"label":"Monday"},{"label":"Friday"}]}]}`), &q); err != nil {
		t.Fatal(err)
	}
	open := func(a chat.Answer, err error) func(*fixture) {
		return func(f *fixture) { f.open, f.openAnswer, f.openErr = true, a, err }
	}
	worked := func(set func(*here)) func(*fixture) {
		return func(f *fixture) {
			f.open, f.openAnswer = true, chat.Answer{Here: true}
			set(&f.here)
		}
	}
	forget := func(f *fixture) {
		if err := f.db.ConnectorConnections().Delete(ctx, model.Actor{Person: f.alice}, f.conn.ID, f.alice, nil); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		event string
		set   func(*fixture)
		// dm is why it moved to direct messages, "" when it stayed, and then
		// says is what the thread has.
		dm, says string
	}{
		"private":                          {ask, open(chat.Answer{Private: true}, nil), toDirect[0], ""},
		"private, by the channel's agent":  {ask, worked(func(h *here) { h.answer = chat.Answer{Private: true} }), toDirect[0], ""},
		"a change":                         {ask, open(chat.Answer{Text: "x", Plans: []string{"p-1"}}, nil), toDirect[1], ""},
		"a change, by the channel's agent": {ask, worked(func(h *here) { h.answer = chat.Answer{Text: "x", Plans: []string{"p-1"}} }), toDirect[1], ""},
		// Goes away once the channel's own agent is given them.
		"files": {mentioned("U0001", "<@U0BOT> read it", file), open(chat.Answer{Text: "x"}, nil), toDirect[2], ""},

		"answered":                           {ask, open(chat.Answer{Text: "Monday."}, nil), "", "Monday."},
		"answered by the channel's agent":    {ask, worked(func(h *here) { h.answer = chat.Answer{Text: "Done there."} }), "", "Done there."},
		"a question":                         {ask, open(chat.Answer{Question: &q}, nil), "", "Which day?\n• *Monday*\n• *Friday*"},
		"a question, by the channel's agent": {ask, worked(func(h *here) { h.answer = chat.Answer{Text: "Nearly.", Question: &q} }), "", "Nearly.\n\nWhich day?\n• *Monday*\n• *Friday*"},
		"no words":                           {mentioned("U0001", "<@U0BOT>", nil), open(chat.Answer{Text: "I can help."}, nil), "", "I can help."},
		"no words, in a thread":              {mentioned("U0001", "<@U0BOT>", thread), open(chat.Answer{Text: "I read it."}, nil), "", "I read it."},
		"an empty answer":                    {ask, open(chat.Answer{}, nil), "", saidCannotAnswer},
		"a model error":                      {ask, open(chat.Answer{Text: "Ha"}, errors.New("10.0.0.1: overloaded")), "", saidCannotAnswer},
		"refused by the chat":                {ask, open(chat.Answer{}, problem.New(409, "Dana's limit is reached")), "", saidCannotAnswer},
		"half an answer": {ask, func(f *fixture) {
			open(chat.Answer{Text: "Ha"}, chat.ErrReplyBroken)(f)
			f.lateErr = chat.ErrReplyBroken
		}, "", saidCannotAnswer},
		"not started":                            {ask, worked(func(h *here) { h.noStart = errors.New("dial 10.0.0.1") }), "", saidNotStarted},
		"refused to start":                       {ask, worked(func(h *here) { h.noStart = problem.New(409, "No machine has room") }), "", saidNotStarted},
		"an error of the channel's agent":        {ask, worked(func(h *here) { h.err = errors.New("closed") }), "", saidHalfDone},
		"an empty answer of the channel's agent": {ask, worked(func(*here) {}), "", saidHalfDone},
		"an unreadable thread": {ask, func(f *fixture) {
			open(chat.Answer{Text: "x"}, nil)(f)
			f.api["/conversations.replies"] = `{"ok":false,"error":"not_in_channel"}`
		}, "", saidNoThread},
		"too late for the thread": {ask, func(f *fixture) { open(chat.Answer{Text: "x"}, nil)(f); f.now = f.now.Add(2 * time.Hour) }, "", saidLate},
		"a stranger":              {mentioned("U0009", "<@U0BOT> hi", nil), open(chat.Answer{Text: "x"}, nil), "", saidNotYet},
		"disconnected":            {ask, forget, "", saidNotYet},
		"connected twice":         {ask, func(f *fixture) { f.connect(f.bob, "U0001") }, "", saidNotYet},
		"sign-in expired":         {mentioned("U0001", "<@U0BOT> hi", nil), func(f *fixture) { f.now = time.Now().Add(40 * 24 * time.Hour) }, "", saidNotYet},
		"not allowed": {ask, func(f *fixture) {
			c := f.conn
			c.AllowedGroups = []string{"finance"}
			if _, err := f.db.Connectors().Update(ctx, model.Actor{Person: "admin"}, c, nil); err != nil {
				t.Fatal(err)
			}
		}, "", saidNotYet},
	} {
		for _, restarted := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "", true: ", after a restart"}[restarted], func(t *testing.T) {
				t.Parallel()
				f := inChannel(t)
				tc.set(f)
				if restarted {
					left(f, false, "{}", tc.event)
					f.h.Resume(ctx)
					f.h.Wait()
				} else {
					f.deliver(tc.event, nil)
				}
				f.ends(tc.dm, tc.says)
			})
		}
	}
	for name, tc := range map[string]struct {
		asked    bool
		progress string
		tries    int
		says     string
	}{
		"tried too often":                 {false, `{"public":true,"note":"ts-7"}`, 4, saidHalfDone},
		"asked by a version long ago":     {true, "{}", 0, saidHalfDone},
		"about to move, by a version ago": {true, `{"public":true,"why":"could not answer here"}`, 0, "Monday."},
	} {
		f := inChannel(t)
		f.open, f.openAnswer = true, chat.Answer{Text: "Monday."}
		left(f, tc.asked, tc.progress, ask)
		for range tc.tries {
			if _, err := f.db.SlackEvents().Claim(ctx, f.now, -time.Minute, 9); err != nil {
				t.Fatal(err)
			}
		}
		f.h.Resume(ctx)
		f.h.Wait()
		t.Log(name)
		f.ends("", tc.says)
	}
}

// ends checks where the mention f got ended: in direct messages for the
// reason dm, or with says, and nothing else, left in the thread.
func (f *fixture) ends(dm, says string) {
	f.t.Helper()
	moved := slices.ContainsFunc(f.asked, func(a string) bool { return strings.HasPrefix(a, "/conversations.open ") }) ||
		slices.ContainsFunc(f.posts, func(p post) bool { return p.Channel != "C0001" })
	left := f.left()
	if dm != "" {
		if _, ran := f.got(); !moved || len(ran) != 1 || len(left) != 1 || !strings.HasSuffix(left[0], "|Replying in DM>: "+dm+".") {
			f.t.Errorf("moved %v, left %q, want it moved for %q", moved, left, dm)
		}
		return
	}
	if _, ran := f.got(); moved || len(ran) != 0 || !slices.Equal(left, []string{says}) {
		f.t.Errorf("moved %v, ran %+v, left %q, want %q", moved, ran, left, says)
	}
	// What the chat says of the person is for them alone.
	if all := strings.Join(f.raw, "\n"); strings.Contains(all, "10.0.0.1") || strings.Contains(all, "Dana's") {
		f.t.Errorf("gave away %s", all)
	}
}

// What failed is tried once more, where that runs nothing twice: the agent in
// the open only reads, and is asked anew in a conversation of its own, both
// deleted after; what the channel's own agent did is not done again.
func TestWhatFailedIsTriedOnceMore(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.open, f.openErr = true, errors.New("overloaded")
	n := 0
	f.openWork = func(chat.Watch) {
		if n++; n == 2 {
			f.openErr, f.openAnswer = nil, chat.Answer{Text: "Monday."}
		}
	}
	f.deliver(mentioned("U0001", "<@U0BOT> when?", nil), nil)
	f.ends("", "Monday.")
	if len(f.openIDs) != 2 || f.openIDs[0] == f.openIDs[1] || !slices.Equal(slices.Sorted(slices.Values(f.forgotten)), slices.Sorted(slices.Values([]string{f.alice + " " + f.openIDs[0], f.alice + " " + f.openIDs[1]}))) {
		t.Errorf("asked in %q, deleted %q", f.openIDs, f.forgotten)
	}
	f = workingHere(t)
	f.here.err = errors.New("overloaded")
	f.deliver(mentioned("U0001", "<@U0BOT> build it", nil), nil)
	if len(f.here.asked) != 1 || len(f.openIDs) != 1 {
		t.Errorf("the channel's agent was asked %d times", len(f.here.asked))
	}
	f = workingHere(t)
	f.here.noStarts = []error{errors.New("no room yet")}
	f.deliver(mentioned("U0001", "<@U0BOT> build it", nil), nil)
	f.ends("", "The app is up.")
	if len(f.here.places) != 2 || len(f.here.asked) != 1 {
		t.Errorf("started %d times, asked %d", len(f.here.places), len(f.here.asked))
	}
}

// What ran out of time is not asked again: the person waited long enough.
func TestWhatTookTooLongIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	f := inChannel(t, func(c *slackbot.Config) { c.WorkTimeout = 300 * time.Millisecond })
	f.open, f.openErr = true, errors.New("closed")
	f.openWork = func(chat.Watch) { time.Sleep(400 * time.Millisecond) }
	f.deliver(mentioned("U0001", "<@U0BOT> when?", nil), nil)
	f.ends("", saidCannotAnswer)
	if len(f.openIDs) != 1 {
		t.Errorf("asked %d times", len(f.openIDs))
	}
}

// A second try is not begun anew by a gateway that takes it up: its answer is
// read where it was asked.
func TestASecondTryIsTakenUp(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.late = chat.Answer{Text: "Monday."}
	left(f, true, `{"public":true,"note":"ts-7","question":"q1","begun":true,"again":true}`, mentioned("U0001", "<@U0BOT> when?", nil))
	f.h.Resume(ctx)
	f.h.Wait()
	if len(f.openly) != 0 || !slices.Equal(f.rejoined, []string{"q1"}) || f.count("Monday.") != 1 || len(f.forgotten) != 2 {
		t.Errorf("asked %+v, read %q, deleted %q, posted %+v", f.openly, f.rejoined, f.forgotten, f.posts)
	}
	f = inChannel(t)
	f.lateErr = errors.New("overloaded")
	left(f, true, `{"public":true,"note":"ts-7","question":"q1","begun":true,"again":true}`, mentioned("U0001", "<@U0BOT> when?", nil))
	f.h.Resume(ctx)
	f.h.Wait()
	if len(f.openly) != 0 || f.count(saidCannotAnswer) != 1 {
		t.Errorf("a third try: asked %+v, posted %+v", f.openly, f.posts)
	}
}

// Why the channel's computer did not start is for its person alone, where
// that is in the platform's words.
func TestWhyNothingStartedIsToldToItsPersonAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		told bool
	}{"waited for in full": {problem.New(504, "No machine has room in time"), true}, "in our words": {problem.New(409, "No machine has room"), true}, "an error of ours": {errors.New("dial 10.0.0.1"), false}} {
		f := workingHere(t)
		f.here.noStart = tc.err
		f.deliver(mentioned("U0001", "<@U0BOT> build it", map[string]any{"thread_ts": inThread}), nil)
		var told []string
		for _, a := range f.asked {
			if body, ok := strings.CutPrefix(a, "/chat.postEphemeral "); ok {
				told = append(told, body)
			}
		}
		if tries := map[bool]int{true: 1, false: 2}[tc.told]; len(f.here.places) != tries {
			t.Errorf("%s: tried %d times, want %d", name, len(f.here.places), tries)
		}
		if len(told) > 1 || (len(told) == 1) != tc.told || tc.told && (!strings.Contains(told[0], `"user":"U0001"`) || !strings.Contains(told[0], `"thread_ts":"`+inThread+`"`) || !strings.Contains(told[0], "No machine has room")) {
			t.Errorf("%s: told %q", name, told)
		}
	}
}

// Where the channel takes no post of the app's, the person at least is told.
func TestWhatTheThreadTakesNotIsToldToItsPerson(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.open, f.openErr, f.refusePosts = true, errors.New("overloaded"), "I could not"
	f.deliver(mentioned("U0001", "<@U0BOT> when?", nil), nil)
	if !slices.ContainsFunc(f.asked, func(a string) bool {
		return strings.HasPrefix(a, "/chat.postEphemeral ") && strings.Contains(a, saidCannotAnswer)
	}) {
		t.Errorf("asked %q", f.asked)
	}
}

// With too many of theirs waiting, the thread says only that it cannot be taken
// now: how many wait, private ones too, is for them alone. A reply that did
// not mention the app ends without a word.
func TestTooManyWaitingIsSaidInTheThread(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.hold = make(chan struct{})
	noWait := map[string]string{"wait": "no"}
	for i := range 23 {
		ts := "1700000000.0002" + strconv.Itoa(10+i)
		f.deliver(dm("Ev00"+strconv.Itoa(10+i), "T0001", "U0001", ts, in(ts)), noWait)
	}
	waitFor(t, func() bool { return f.count("Up next") == 20 })
	f.deliver(mentioned("U0001", "<@U0BOT> and this?", nil), noWait)
	told := func() (n int) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, a := range f.asked {
			if strings.HasPrefix(a, "/chat.postEphemeral ") && strings.Contains(a, "You have 20 messages waiting") {
				n++
			}
		}
		return n
	}
	waitFor(t, func() bool { return told() == 1 })
	if f.count("I cannot take this now. Mention me here again in a few minutes.") != 1 || f.count("You have 20 messages waiting") != 0 {
		t.Errorf("posted %+v", f.posts)
	}
	posts, _ := f.got()
	f.deliver(spoken("Ev0002", "U0001", "hello?", map[string]any{"thread_ts": "1700000000.000100"}), noWait)
	time.Sleep(200 * time.Millisecond)
	if now, _ := f.got(); len(now) != len(posts) || told() != 1 {
		t.Errorf("a reply: posted %+v", now[len(posts):])
	}
	close(f.hold)
	f.h.Wait()
}
