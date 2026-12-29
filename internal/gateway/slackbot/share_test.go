package slackbot_test

import (
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// sharing is a fixture whose agent answers text, with files in the
// person's home by path, on a Slack that takes files.
func sharing(t *testing.T, text string, files map[string]string) *fixture {
	t.Helper()
	f := newFixture(t, nil)
	f.home = files
	f.answer = chat.Answer{Text: text}
	f.api = map[string]string{
		"/files.getUploadURLExternal":   `{"ok":true,"upload_url":"` + f.slackURL + `/upload/1","file_id":"F0009"}`,
		"/files.completeUploadExternal": `{"ok":true,"files":[{"id":"F0009"}]}`,
		"/upload/1":                     "OK",
	}
	return f
}

// A file of the person's home that an answer links to is posted in the
// thread itself, and its link opens it from Slack too, however the agent
// wrote it.
func TestAFileInAnAnswerIsPostedInTheThread(t *testing.T) {
	t.Parallel()
	for name, link := range map[string]string{
		"the file view": "/files/view?path=out%2Fa%20b.svg", "a made up page": "/files/out/a%20b.svg", "a path": "out/a%20b.svg",
		"its place in the app": "/home/user/out/a%20b.svg", "the whole address": publicURL + "/files/view?path=out%2Fa+b.svg",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := sharing(t, "Here it is: [a b.svg]("+link+")", map[string]string{"out/a b.svg": "<svg/>"})
			f.deliver(dm("Ev0001", "T0001", "U0001", "draw", nil), nil)
			if got := f.shown[1].Markdown; got != "Here it is: [a b.svg]("+publicURL+"/files/view?path=out%2Fa+b.svg)" {
				t.Errorf("the answer is %q", got)
			}
			asked := strings.Join(f.asked, "\n")
			for _, want := range []string{"/files.getUploadURLExternal filename=a+b.svg&length=6", "/upload/1 <svg/>",
				`"channel_id":"D0001"`, `"thread_ts":"1700000000.000100"`, `"id":"F0009"`} {
				if !strings.Contains(asked, want) {
					t.Errorf("no %q in\n%s", want, asked)
				}
			}
			if posts, _ := f.got(); len(posts) != 2 {
				t.Errorf("posted %+v", posts)
			}
		})
	}
}

// Any other link stays, made whole when it is a page of the platform's;
// code is left as it is, and a hidden file or one outside the home is
// never sent.
func TestOnlyTheHomesOwnFilesAreSent(t *testing.T) {
	t.Parallel()
	text := "[app](/u/alice/plots/) [web](https://example.org/a.svg) [hidden](/files/view?path=.config%2Fa.json) [deep](app/.cache/a.json) [up](../x.svg) [gone](gone.svg)\n```\n[x](/u/a/)\n```"
	f := sharing(t, text, map[string]string{".config/a.json": "{}", "app/.cache/a.json": "{}", "x.svg": "x"})
	f.deliver(dm("Ev0001", "T0001", "U0001", "go", nil), nil)
	got := f.shown[1].Markdown
	if !strings.HasPrefix(got, "[app]("+publicURL+"/u/alice/plots/) [web](https://example.org/a.svg)") || !strings.Contains(got, "[x](/u/a/)") {
		t.Errorf("the answer is %q", got)
	}
	if len(f.asked) != 0 {
		t.Errorf("sent %q", f.asked)
	}
}

// Until the Slack app may send files, the answer keeps its link and says
// what is missing.
func TestAFileSlackDoesNotTakeIsSaid(t *testing.T) {
	t.Parallel()
	f := sharing(t, "[a.svg](a.svg)", map[string]string{"a.svg": "<svg/>"})
	f.api["/files.getUploadURLExternal"] = `{"ok":false,"error":"missing_scope"}`
	f.deliver(dm("Ev0001", "T0001", "U0001", "draw", nil), nil)
	posts, _ := f.got()
	if last := posts[len(posts)-1].Text; last != "I could not post a.svg here: an admin must give the Slack app the files:write permission. Its link opens it in PowerShift." {
		t.Errorf("said %q", last)
	}
}

// The file goes nowhere but to Slack, whatever address it is given.
func TestAFileGoesOnlyToSlack(t *testing.T) {
	t.Parallel()
	f := sharing(t, "[a.svg](a.svg)", map[string]string{"a.svg": "<svg/>"})
	f.api["/files.getUploadURLExternal"] = `{"ok":true,"upload_url":"https://elsewhere.example/upload","file_id":"F0009"}`
	f.deliver(dm("Ev0001", "T0001", "U0001", "draw", nil), nil)
	posts, _ := f.got()
	if last := posts[len(posts)-1].Text; !strings.HasPrefix(last, "I could not post a.svg here") || strings.Contains(strings.Join(f.asked, "\n"), "completeUpload") {
		t.Errorf("said %q, asked %q", last, f.asked)
	}
}
