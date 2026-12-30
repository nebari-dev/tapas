package gateway_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// piCommands is what a chat app's bridge lists: its own commands among
// them, which it never should, and a skill with a long description.
var piCommands = `{"items":[
	{"name":"fix-tests","description":"Fix failing tests\nsecond line","source":"prompt"},
	{"name":"frames","description":"List the Frames you may read","source":"prompt"},
	{"name":"frame","description":"Read a Frame into this conversation","source":"prompt"},
	{"name":"skill:review","description":"` + strings.Repeat("r", 400) + `","source":"skill"},
	{"name":"hello","source":"extension"},
	{"name":"javo-connectors-off","source":"extension"},
	{"name":"../etc","source":"prompt"},
	{"name":"odd","source":"builtin"}]}`

func listCommands(t *testing.T, f *apitest.Fixture) []map[string]string {
	t.Helper()
	w := f.Do("GET", "/api/chat/commands", "", f.LoginAlice())
	if w.Code != http.StatusOK {
		t.Fatalf("commands: %d %s", w.Code, w.Body)
	}
	var out struct{ Items []map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Items
}

func names(items []map[string]string) []string {
	var out []string
	for _, c := range items {
		out = append(out, c["name"])
	}
	return out
}

func TestChatCommandsListPisOwn(t *testing.T) {
	f, bridges := chatFixture(t)
	bridges[apitest.LocalAlice()].commands = piCommands

	items := listCommands(t, f)
	// Frames is off: neither Frames command is listed. Nor the chat app's
	// own commands, nor a name or source that is not one.
	if got, want := names(items), []string{"fix-tests", "skill:review", "hello"}; !slices.Equal(got, want) {
		t.Fatalf("commands %q, want %q", got, want)
	}
	if items[0]["description"] != "Fix failing tests" || items[0]["source"] != "prompt" {
		t.Errorf("fix-tests %v", items[0])
	}
	if d := items[1]["description"]; len([]rune(d)) != 300 || !strings.HasSuffix(d, "…") {
		t.Errorf("a long description is %d characters", len([]rune(d)))
	}
	if got := bridges["bob-1"].requests(); len(got) != 0 {
		t.Errorf("bob's pod was asked: %v", got)
	}
}

func TestChatRefusesCommandsItCannotRun(t *testing.T) {
	f, bridges := chatFixture(t)
	c := f.LoginAlice()
	path := "/api/chat/conversations/" + chatConv + "/messages"
	for body, words := range map[string]string{
		`{"text":"/javo-connectors-off slack"}`:                  "are the platform's own",
		`{"text":"/javo-command-record {}"}`:                     "are the platform's own",
		`{"text":"/tapas-skills-off []"}`:                        "are the platform's own",
		`{"text":"/name"}`:                                       "a title after /name",
		`{"text":"/name ` + strings.Repeat("t", 201) + `"}`:      "a title after /name",
		`{"text":"/frames"}`:                                     "Frames are not available",
		`{"text":"/frame Roadmap","files":["notes/roadmap.md"]}`: "Frames are not available",
	} {
		w := f.Do("POST", path, body, c)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), words) {
			t.Errorf("%.40s: %d %s", body, w.Code, w.Body)
		}
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 0 {
		t.Errorf("refused requests reached the pod: %v", got)
	}
}

// A command's note is passed on in the stream and the history, with only
// its note.
func TestChatPassesOnACommandsNote(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := bridges[apitest.LocalAlice()]
	alice.stream = strings.Join([]string{
		`data: {"type":"start","messageId":"m1"}`,
		`data: {"type":"data-command","data":{"note":"Compacted the conversation.","extra":1},"planted":true}`,
		`data: {"type":"data-command","data":{"html":"<b>"}}`,
		`data: {"type":"finish","finishReason":"stop"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"/compact"}`, f.LoginAlice())
	want := strings.Join([]string{
		`data: {"messageId":"m1","type":"start"}`,
		`data: {"data":{"note":"Compacted the conversation."},"type":"data-command"}`,
		`data: {"finishReason":"stop","type":"finish"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	if w.Code != http.StatusOK || w.Body.String() != want {
		t.Errorf("stream %d:\n%s\nwant:\n%s", w.Code, w.Body, want)
	}

	alice.history = `{"id":"` + chatConv + `","messages":[
		{"id":"c1","role":"user","parts":[{"type":"text","text":"/name Plan"}]},
		{"id":"c1-note","role":"assistant","parts":[{"type":"data-command","data":{"note":"Renamed.","x":2}},{"type":"data-command","data":{}}]}]}`
	w = f.Do("GET", "/api/chat/conversations/"+chatConv, "", f.LoginAlice())
	var h struct {
		Messages []struct{ Parts []map[string]any }
	}
	_ = json.Unmarshal(w.Body.Bytes(), &h)
	if len(h.Messages) != 2 || len(h.Messages[1].Parts) != 1 {
		t.Fatalf("history %s", w.Body)
	}
	if got, _ := json.Marshal(h.Messages[1].Parts[0]); string(got) != `{"data":{"note":"Renamed."},"type":"data-command"}` {
		t.Errorf("note part %s", got)
	}
}

// A reply that ended with no answer keeps the bridge's note saying so, in
// the stream and the history, with only its note.
func TestChatPassesOnANoAnswerNote(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := bridges[apitest.LocalAlice()]
	alice.stream = strings.Join([]string{
		`data: {"type":"start","messageId":"m1"}`,
		`data: {"type":"data-no-answer","data":{"note":"The model stopped.","extra":1},"planted":true}`,
		`data: {"type":"data-no-answer","data":{"html":"<b>"}}`,
		`data: {"type":"finish","finishReason":"length"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"Write the report."}`, f.LoginAlice())
	want := strings.Join([]string{
		`data: {"messageId":"m1","type":"start"}`,
		`data: {"data":{"note":"The model stopped."},"type":"data-no-answer"}`,
		`data: {"finishReason":"length","type":"finish"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	if w.Code != http.StatusOK || w.Body.String() != want {
		t.Errorf("stream %d:\n%s\nwant:\n%s", w.Code, w.Body, want)
	}

	alice.history = `{"id":"` + chatConv + `","messages":[
		{"id":"m0","role":"user","parts":[{"type":"text","text":"Write the report."}]},
		{"id":"m1","role":"assistant","parts":[{"type":"step-start"},{"type":"data-no-answer","data":{"note":"The model stopped.","x":2}},{"type":"data-no-answer","data":{}}]}]}`
	w = f.Do("GET", "/api/chat/conversations/"+chatConv, "", f.LoginAlice())
	var h struct {
		Messages []struct{ Parts []map[string]any }
	}
	_ = json.Unmarshal(w.Body.Bytes(), &h)
	if len(h.Messages) != 2 || len(h.Messages[1].Parts) != 2 {
		t.Fatalf("history %s", w.Body)
	}
	if got, _ := json.Marshal(h.Messages[1].Parts[1]); string(got) != `{"data":{"note":"The model stopped."},"type":"data-no-answer"}` {
		t.Errorf("note part %s", got)
	}
}
