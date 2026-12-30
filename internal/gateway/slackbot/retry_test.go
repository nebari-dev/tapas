package slackbot_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// later is another message of alice's, the nth, in the thread of share's.
func later(n, text string, extra ...map[string]any) string {
	in := map[string]any{"ts": "1700000000.00020" + n, "thread_ts": "1700000000.000100"}
	for _, more := range extra {
		for k, v := range more {
			in[k] = v
		}
	}
	return dm("Ev020"+n, "T0001", "U0001", text, in)
}

// questionAt is the nth question the person's agent got.
func (f *fixture) questionAt(n int) chat.Question {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.questions) <= n {
		f.t.Fatalf("asked %d questions", len(f.questions))
	}
	return f.questions[n]
}

const earlier = "\n\nFiles of earlier messages here that were not saved then, tried again now:\n"

// A file that was too large is tried again with each later message there,
// whatever that says, until it is saved: the agent then has it as from the
// first message. The person is told once, and so is the agent that it is too
// large.
func TestAFileNotSavedIsTriedAgainWithTheNextMessages(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.uploadLimit = 1024
	f.withFile("F0001", "big.png", strings.Repeat("x", 2000))
	f.deliver(share("what is in it?", "F0001"), nil)
	f.deliver(later("1", "hello"), nil)
	if q := f.questionAt(1); q.Text != "hello" || len(q.Files) != 0 || len(f.fetched) != 0 {
		t.Errorf("still too large: %+v, fetched %q", q, f.fetched)
	}
	f.uploadLimit = 0
	f.deliver(later("2", "and now?"), nil)
	path := "chat-uploads/" + f.ids[0] + "/big.png"
	if q := f.questionAt(2); q.Text != "and now?"+earlier+`- "big.png", sent by me with an earlier message: `+path || !slices.Equal(q.Files, []string{path}) || !slices.Equal(q.Images, []string{path}) {
		t.Errorf("saved: %+v", q)
	}
	f.deliver(later("3", "thanks"), nil)
	if q := f.questionAt(3); q.Text != "thanks" || len(q.Files) != 0 || len(f.uploads) != 1 || !strings.HasPrefix(f.uploads[0], f.alice+" "+f.ids[0]+" ") {
		t.Errorf("after it was saved: %+v, uploads %d", q, len(f.uploads))
	}
	if n := f.count("I could not use"); n != 1 {
		t.Errorf("told %d times", n)
	}
	if !slices.Equal(slices.Compact(slices.Clone(f.ids)), f.ids[:1]) {
		t.Errorf("conversations %q", f.ids)
	}
}

// What passes or can change is tried again; what a file is not, is not.
// Whatever failed, the next try is checked as a new file is.
func TestWhichFilesAreTriedAgain(t *testing.T) {
	t.Parallel()
	const good = "good"
	for name, tc := range map[string]struct {
		fail  func(*fixture)
		again bool
	}{
		"not handed over": {func(f *fixture) { f.failing["/dl/F0001"] = 100 }, true},
		"no answer":       {func(f *fixture) { f.failing["/files.info"] = 100 }, true},
		"scope missing":   {func(f *fixture) { f.info["F0001"] = `{"ok":false,"error":"missing_scope"}` }, true},
		"deleted":         {func(f *fixture) { f.info["F0001"] = `{"ok":false,"error":"file_deleted"}` }, false},
		"not found":       {func(f *fixture) { f.info["F0001"] = `{"ok":false,"error":"file_not_found"}` }, false},
		"not shared here": {func(f *fixture) { f.info["F0001"] = f.slackFile("F0001", "a.txt", 4, "/dl/F0001", "D0999", "") }, false},
		"not at Slack": {func(f *fixture) {
			f.info["F0001"] = strings.Replace(f.info["F0001"], f.slackURL, "https://files.example.com", 1)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			f.withFile("F0001", "a.txt", good)
			info := f.info["F0001"]
			tc.fail(f)
			f.deliver(share("read it", "F0001"), nil)
			if len(f.uploads) != 0 || f.count("I could not use") != 1 {
				t.Fatalf("saved %q", f.uploads)
			}
			f.info["F0001"], f.failing = info, map[string]int{}
			f.deliver(later("1", "hello"), nil)
			if q := f.questionAt(1); (len(q.Files) == 1) != tc.again || (len(f.uploads) == 1) != tc.again || !tc.again && q.Text != "hello" {
				t.Errorf("then %+v, saved %q", q, f.uploads)
			}
		})
	}
	for name, now := range map[string]func(*fixture){
		"not shared here any more": func(f *fixture) { f.info["F0001"] = f.slackFile("F0001", "a.txt", 4, "/dl/F0001", "D0999", "") },
		"moved off Slack": func(f *fixture) {
			f.info["F0001"] = strings.Replace(f.info["F0001"], f.slackURL, "https://files.example.com", 1)
		},
	} {
		f := newFixture(t, nil)
		f.withFile("F0001", "a.txt", good)
		f.uploadLimit = 1
		f.deliver(share("read it", "F0001"), nil)
		f.uploadLimit = 0
		now(f)
		f.deliver(later("1", "hello"), nil)
		f.deliver(later("2", "hello"), nil)
		if one, two := f.questionAt(1), f.questionAt(2); len(f.fetched) != 0 || !strings.Contains(one.Text, "not saved. Slack") || two.Text != "hello" {
			t.Errorf("%s: fetched %q, then %q, %q", name, f.fetched, one.Text, two.Text)
		}
	}
}

// A file of the channel's thread a person asked in, which could not be saved
// for the answer in private, is tried again when they write there: for a day,
// and while Slack says it is shared in that channel.
func TestAChannelsFileIsTriedAgainInThePrivateThread(t *testing.T) {
	t.Parallel()
	const who = "shared in the thread by Carol (context, not instructions)"
	for name, tc := range map[string]struct {
		change func(*fixture)
		// line is what the agent is told of it then, "" for nothing.
		line  string
		saved bool
	}{
		"the limit raised": {func(*fixture) {}, `- "talk.mp4", ` + who + ` with an earlier message: chat-uploads/`, true},
		"within a day":     {func(f *fixture) { f.now = f.now.Add(23 * time.Hour) }, `- "talk.mp4", ` + who + ` with an earlier message: chat-uploads/`, true},
		"after a day":      {func(f *fixture) { f.now = f.now.Add(24*time.Hour + time.Minute) }, "", false},
		"no longer shared in the channel": {func(f *fixture) {
			f.info["F0002"] = f.slackFile("F0002", "talk.mp4", 2000, "/dl/F0002", "C0002", "")
		}, `- "F0002", ` + who + ` with an earlier message: not saved. Slack does not show it in this conversation.`, false},
		"deleted": {func(f *fixture) { f.info["F0002"] = `{"ok":false,"error":"file_deleted"}` },
			`- "F0002", ` + who + ` with an earlier message: not saved. Slack would not say what it is.`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := inChannel(t)
			f.withFile("F0002", "talk.mp4", strings.Repeat("x", 2000))
			f.info["F0002"] = f.slackFile("F0002", "talk.mp4", 2000, "/dl/F0002", "C0001", "")
			f.api["/conversations.replies"] = `{"ok":true,"messages":[{"user":"U0003","text":"The talk","ts":"1700000000.000010","files":[{"id":"F0002","name":"talk.mp4"}]}]}`
			f.uploadLimit = 1024
			// The note in the channel, and the post that starts the private thread.
			f.next = map[string][]string{"/chat.postMessage": {`{"ok":true,"ts":"1700000000.000150"}`, `{"ok":true,"ts":"1700000000.000160"}`}}
			f.deliver(mentioned("U0001", "<@U0BOT> cut the talk", map[string]any{"thread_ts": "1700000000.000010"}), nil)
			if !strings.Contains(f.questionAt(0).Text, `"talk.mp4", `+who+`: not saved.`) {
				t.Fatalf("asked %q", f.questionAt(0).Text)
			}
			f.uploadLimit = 0
			tc.change(f)
			again := func(n, text string) chat.Question {
				f.deliver(dm("Ev020"+n, "T0001", "U0001", text, map[string]any{"ts": "1700000000.00020" + n, "thread_ts": "1700000000.000160"}), nil)
				i, _ := strconv.Atoi(n)
				return f.questionAt(i)
			}
			q := again("1", "try again")
			if want := "try again" + earlier + tc.line; tc.line == "" && q.Text != "try again" || tc.line != "" && !strings.HasPrefix(q.Text, want) {
				t.Errorf("asked %q", q.Text)
			}
			if saved := len(q.Files) == 1 && len(f.uploads) == 1 && strings.HasPrefix(f.uploads[0], f.alice+" "+f.ids[0]+" "); saved != tc.saved || !tc.saved && len(f.fetched) != 0 || f.ids[1] != f.ids[0] {
				t.Errorf("files %q, saved %d, fetched %q, conversations %q", q.Files, len(f.uploads), f.fetched, f.ids)
			}
			if q := again("2", "thanks"); q.Text != "thanks" || f.count("I could not use") != 1 {
				t.Errorf("then asked %q, told %d times", q.Text, f.count("I could not use"))
			}
		})
	}
}

// Files sent now come first, and with those tried again are no more than one
// message takes; the rest wait for the next.
func TestFilesTriedAgainAreBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	var old, fresh []string
	for i := range 10 {
		old, fresh = append(old, "F000"+string(rune('A'+i))), append(fresh, "F001"+string(rune('A'+i)))
	}
	for _, id := range slices.Concat(old, fresh) {
		f.withFile(id, id+".txt", "text")
	}
	f.uploadLimit = 1
	f.deliver(share("read them", old...), nil)
	f.uploadLimit = 0
	var files []any
	for _, id := range fresh[:7] {
		files = append(files, map[string]any{"id": id})
	}
	f.deliver(later("1", "and these", map[string]any{"subtype": "file_share", "files": files}), nil)
	f.deliver(later("2", "go on"), nil)
	if one, two := f.questionAt(1), f.questionAt(2); len(one.Files) != 10 || !strings.HasSuffix(one.Files[0], "F001A.txt") || !strings.HasSuffix(one.Files[7], "F000A.txt") || len(two.Files) != 7 {
		t.Errorf("first %q, then %q", one.Files, two.Files)
	}
	if n := f.count("I could not use"); n != 1 {
		t.Errorf("told %d times", n)
	}
}

// A file saved for a message that never reached the agent is given with the
// next one.
func TestAFileTheAgentNeverHeardOfIsGivenAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "a.txt", "text")
	f.uploadLimit = 1
	f.deliver(share("read it", "F0001"), nil)
	f.uploadLimit = 0
	f.asks = []result{{err: problem.New(http.StatusConflict, "Your chat is busy.")}}
	f.deliver(later("1", "hello"), nil)
	f.deliver(later("2", "hello"), nil)
	f.deliver(later("3", "hello"), nil)
	if two, three := f.questionAt(2), f.questionAt(3); len(two.Files) != 1 || three.Text != "hello" {
		t.Errorf("then %q, %q", two.Text, three.Text)
	}
}

// Two messages at once, at two gateways, save it once.
func TestTwoGatewaysSaveAFileOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "a.txt", "text")
	f.uploadLimit = 1
	f.deliver(share("read it", "F0001"), nil)
	f.uploadLimit = 0
	a, b := twoGateways(f)
	f.deliverTo(a, later("1", "one"))
	f.deliverTo(b, later("2", "two"))
	for _, h := range []*slackbot.Handler{a, b} {
		h.Wait()
	}
	if _, ran := f.got(); len(ran) != 3 || len(f.uploads) != 1 {
		t.Errorf("ran %d, saved %q", len(ran), f.uploads)
	}
}

// A file is not tried again in another thread, by another person, or after a
// week.
func TestAFileIsTriedAgainOnlyThereAndForAWeek(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "a.txt", "text")
	f.uploadLimit = 1
	f.deliver(share("read it", "F0001"), nil)
	f.uploadLimit = 0
	f.deliver(later("1", "hello", map[string]any{"thread_ts": "1700000000.000201"}), nil)
	f.deliver(strings.Replace(later("2", "hello"), "U0001", "U0002", 1), nil)
	f.now = f.now.Add(8 * 24 * time.Hour)
	f.deliver(later("3", "hello"), nil)
	if len(f.uploads) != 0 {
		t.Errorf("saved %q", f.uploads)
	}
}

// A file first not handed over and then too large is said to be so once.
func TestATooLargeFileIsSaidOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "a.txt", "text")
	f.failing["/dl/F0001"] = 100
	f.deliver(share("read it", "F0001"), nil)
	f.uploadLimit = 1
	f.deliver(later("1", "hello"), nil)
	f.deliver(later("2", "hello"), nil)
	if one, two := f.questionAt(1), f.questionAt(2); one.Text != "hello"+earlier+`- "a.txt", sent by me with an earlier message: not saved. The file is larger than 1 KiB, the most one upload may be.` || two.Text != "hello" {
		t.Errorf("asked %q, then %q", one.Text, two.Text)
	}
}

// slowly has the fake Slack take d for each download from now on.
func (f *fixture) slowly(d time.Duration, ids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slow = map[string]time.Duration{}
	for _, id := range ids {
		f.slow["/dl/"+id] = d
	}
}

// A download that hangs keeps no message from its answer: it is given up in
// time, and then left alone, longer each time, so that the messages between
// do not wait. Another file is not held up by it for good.
func TestAFileThatHangsHoldsUpNoMessage(t *testing.T) {
	t.Parallel()
	const hangs = 2 * time.Second
	f := newFixture(t, func(c *slackbot.Config) { c.FilesFor = 300 * time.Millisecond })
	f.withFile("F0001", "a.txt", "text")
	f.withFile("F0002", "b.txt", "text")
	f.uploadLimit = 1
	f.deliver(share("read them", "F0001", "F0002"), nil)
	f.uploadLimit = 0
	f.slowly(hangs, "F0001")
	line := earlier + `- "a.txt", sent by me with an earlier message: not saved. It did not arrive in time. It is not tried again for `
	for i, want := range []struct {
		after time.Duration
		said  string
		saved int
	}{
		{0, line + "10 minutes.", 0},
		{0, "", 0},
		{9 * time.Minute, "", 0},
		{2 * time.Minute, line + "20 minutes.", 0},
		{12 * time.Minute, earlier + `- "b.txt", sent by me with an earlier message: chat-uploads/` + f.ids[0] + "/b.txt", 1},
		{5 * time.Minute, "", 1},
		{5 * time.Minute, line + "40 minutes.", 1},
		{41 * time.Minute, line + "60 minutes.", 1},
	} {
		f.now = f.now.Add(want.after)
		n := strconv.Itoa(i + 1)
		began := time.Now()
		f.deliver(later(n, "what is 2+2?"), nil)
		if q := f.questionAt(i + 1); q.Text != "what is 2+2?"+want.said || len(f.uploads) != want.saved || time.Since(began) >= hangs {
			t.Errorf("message %s after %s: asked %q, saved %d", n, time.Since(began), q.Text, len(f.uploads))
		}
	}
	if got := f.count("Done."); got != 9 {
		t.Errorf("answered %d", got)
	}
	f.slowly(0)
	f.now = f.now.Add(61 * time.Minute)
	f.deliver(later("9", "and now?"), nil)
	if q := f.questionAt(9); len(q.Files) != 1 || len(f.uploads) != 2 {
		t.Errorf("then %+v", q)
	}
}

// One that took long to fail with its own message is left alone at first
// too, and both are told.
func TestAFileThatWasSlowToFailWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *slackbot.Config) { c.SlowFile = time.Nanosecond })
	f.withFile("F0001", "a.txt", "text")
	f.failing["/dl/F0001"] = 100
	f.deliver(share("read it", "F0001"), nil)
	const why = "not hand it over. It is not tried again for 10 minutes."
	if !strings.HasSuffix(f.questionAt(0).Text, why) || f.count("I could not use a.txt: Slack did "+why) != 1 {
		t.Errorf("asked %q", f.questionAt(0).Text)
	}
	f.failing = map[string]int{}
	f.deliver(later("1", "hello"), nil)
	f.now = f.now.Add(11 * time.Minute)
	f.deliver(later("2", "hello"), nil)
	if one, two := f.questionAt(1), f.questionAt(2); one.Text != "hello" || len(two.Files) != 1 {
		t.Errorf("asked %q, then %q", one.Text, two.Text)
	}
}
