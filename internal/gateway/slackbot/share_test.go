package slackbot_test

import (
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// sharing is a fixture whose agent sends the files at paths with its
// answer, with files in the person's home by path, on a Slack that takes
// files.
func sharing(t *testing.T, files map[string]string, paths ...string) *fixture {
	t.Helper()
	f := newFixture(t, nil)
	f.home = files
	f.answer = chat.Answer{Text: "Here it is: [b](out/b.svg)", Files: paths}
	f.api = map[string]string{
		"/files.getUploadURLExternal":   `{"ok":true,"upload_url":"` + f.slackURL + `/upload/1","file_id":"F0009"}`,
		"/files.completeUploadExternal": `{"ok":true,"files":[{"id":"F0009"}]}`,
		"/upload/1":                     "OK",
	}
	return f
}

// A file the agent sends is posted in the thread itself; the answer stays
// as the agent wrote it, and a file it only links to is not sent.
func TestAFileTheAgentSendsIsPostedInTheThread(t *testing.T) {
	t.Parallel()
	f := sharing(t, map[string]string{"out/a b.svg": "<svg/>", "out/b.svg": "b"}, "out/a b.svg")
	f.deliver(dm("Ev0001", "T0001", "U0001", "draw", nil), nil)
	if got := f.shown[1].Markdown; got != f.answer.Text {
		t.Errorf("the answer is %q", got)
	}
	asked := strings.Join(f.asked, "\n")
	for _, want := range []string{"/files.getUploadURLExternal filename=a+b.svg&length=6", "/upload/1 <svg/>",
		`"channel_id":"D0001"`, `"thread_ts":"1700000000.000100"`, `"id":"F0009"`} {
		if !strings.Contains(asked, want) {
			t.Errorf("no %q in\n%s", want, asked)
		}
	}
	if posts, _ := f.got(); len(posts) != 2 || strings.Count(asked, "getUploadURLExternal") != 1 {
		t.Errorf("posted %+v, asked %s", posts, asked)
	}
}

// A hidden file or one outside the home is never sent, whatever the agent
// asks.
func TestOnlyTheHomesOwnFilesAreSent(t *testing.T) {
	t.Parallel()
	files := map[string]string{".config/a.json": "{}", "app/.cache/a.json": "{}", "../x.svg": "x", "/etc/x": "x"}
	f := sharing(t, files, ".config/a.json", "app/.cache/a.json", "../x.svg", "/etc/x", "", "gone.svg")
	f.deliver(dm("Ev0001", "T0001", "U0001", "go", nil), nil)
	if len(f.asked) != 0 {
		t.Errorf("sent %q", f.asked)
	}
}

// Until the Slack app may send files, the person is told what is missing.
func TestAFileSlackDoesNotTakeIsSaid(t *testing.T) {
	t.Parallel()
	f := sharing(t, map[string]string{"a.svg": "<svg/>"}, "a.svg")
	f.api["/files.getUploadURLExternal"] = `{"ok":false,"error":"missing_scope"}`
	f.deliver(dm("Ev0001", "T0001", "U0001", "draw", nil), nil)
	posts, _ := f.got()
	if last := posts[len(posts)-1].Text; last != "I could not post a.svg here: an admin must give the Slack app the files:write permission. It is in your files in PowerShift." {
		t.Errorf("said %q", last)
	}
}

// The file goes nowhere but to Slack, whatever address it is given.
func TestAFileGoesOnlyToSlack(t *testing.T) {
	t.Parallel()
	f := sharing(t, map[string]string{"a.svg": "<svg/>"}, "a.svg")
	f.api["/files.getUploadURLExternal"] = `{"ok":true,"upload_url":"https://elsewhere.example/upload","file_id":"F0009"}`
	f.deliver(dm("Ev0001", "T0001", "U0001", "draw", nil), nil)
	posts, _ := f.got()
	if last := posts[len(posts)-1].Text; !strings.HasPrefix(last, "I could not post a.svg here") || strings.Contains(strings.Join(f.asked, "\n"), "completeUpload") {
		t.Errorf("said %q, asked %q", last, f.asked)
	}
}
