package chatbridge

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// sendCommand sends text and returns the stream's chunks.
func sendCommand(t *testing.T, url, text string) []Chunk {
	t.Helper()
	body, _ := json.Marshal(SendBody{Text: text})
	resp := post(t, url+"/v1/conversations/"+convID+"/messages", string(body))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d", text, resp.StatusCode)
	}
	chunks, done := readStream(t, resp.Body)
	if !done {
		t.Fatalf("%s: the stream did not end with [DONE]", text)
	}
	return chunks
}

// noteOf is the note of a stream's command chunk, "" with none.
func noteOf(chunks []Chunk) string {
	for _, c := range chunks {
		if c["type"] == NotePart {
			d, _ := c["data"].(map[string]any)
			n, _ := d["note"].(string)
			return n
		}
	}
	return ""
}

// texts is each message of a history as role: text, a note as note: text.
func texts(h History) []string {
	var out []string
	for _, m := range h.Messages {
		for _, p := range m.Parts {
			switch p["type"] {
			case "text":
				out = append(out, m.Role+": "+p["text"].(string))
			case NotePart:
				d, _ := p["data"].(map[string]any)
				out = append(out, "note: "+d["note"].(string))
			}
		}
	}
	return out
}

// A skill's command says the skill's folder as a path in the home, so the
// chat can leave out a skill that is off; one outside the home says none.
func TestASkillCommandSaysItsFolder(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, home: "/home/user"}
	_, srv := newBridge(t, f, nil)
	var list SlashCommandList
	if code := get(t, srv.URL+"/v1/commands", &list); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	paths := map[string]string{}
	for _, c := range list.Items {
		paths[c.Name] = c.Path
	}
	if paths["skill:review"] != ".pi/agent/skills/review" || paths["skill:outside"] != "" || paths["hello"] != "" {
		t.Errorf("paths %q", paths)
	}
}

func TestCommandsListPisOwnOnly(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, connectors: true, skills: true}
	_, srv := newBridge(t, f, nil)

	var list SlashCommandList
	if code := get(t, srv.URL+"/v1/commands", &list); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	var names []string
	for _, c := range list.Items {
		names = append(names, c.Source+" "+c.Name)
	}
	// Not the bridge's own (javo-, tapas-), nor pi's built-in /mcp, which needs pi's terminal.
	want := []string{"prompt fix-tests", "extension hello", "skill skill:review", "skill skill:outside"}
	if !slices.Equal(names, want) {
		t.Fatalf("commands %q, want %q", names, want)
	}
	// With no conversation open, a pi was started to ask, and stopped: it
	// saved nothing.
	waitFor(t, func() bool {
		left, _ := os.ReadDir(f.sessions)
		return f.startCount() == 1 && len(left) == 0 && replyingNow(t, srv.URL) == 0
	})
	// Asked again soon, the list is the one kept.
	if code := get(t, srv.URL+"/v1/commands", &list); code != http.StatusOK || f.startCount() != 1 {
		t.Fatalf("status %d, pi started %d times", code, f.startCount())
	}
}

func TestCompactRunsAndIsKept(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, messages: getMessages(t, "reopen.jsonl"),
		compacted: map[string]any{"summary": "s", "tokensBefore": 150000, "estimatedTokensAfter": 32000}}
	_, srv := newBridge(t, f, nil)
	f.appendEntry(convID, map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": "hi"}})

	chunks := sendCommand(t, srv.URL, "/compact keep the plan")
	if got := noteOf(chunks); got != "Compacted the conversation from about 150,000 tokens to about 32,000." {
		t.Errorf("note %q", got)
	}
	if got := chunks[len(chunks)-1]; got["type"] != "finish" || got["finishReason"] != "stop" {
		t.Errorf("last chunk %v", got)
	}
	if !slices.Equal(f.compacts, []string{"keep the plan"}) {
		t.Errorf("compacted with %q", f.compacts)
	}

	var h History
	get(t, srv.URL+"/v1/conversations/"+convID, &h)
	got := texts(h)
	want := []string{"user: /compact keep the plan", "note: Compacted the conversation from about 150,000 tokens to about 32,000."}
	if len(got) < 2 || !slices.Equal(got[len(got)-2:], want) {
		t.Errorf("history ends %q, want %q", got, want)
	}
}

func TestACompactionThatFailsSaysWhy(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, compactError: "Summarization failed: 500"}
	_, srv := newBridge(t, f, nil)

	chunks := sendCommand(t, srv.URL, "/compact")
	if len(chunks) < 2 || chunks[len(chunks)-2]["errorText"] != "The chat did not compact the conversation: Summarization failed: 500" {
		t.Errorf("chunks %v", chunks)
	}
	if !slices.Equal(f.compacts, []string{""}) {
		t.Errorf("compacted with %q", f.compacts)
	}
}

// Nothing to compact is an answer, not a failure: there is nothing to try again.
func TestNothingToCompactIsANote(t *testing.T) {
	for piSays, want := range map[string]string{
		"Nothing to compact (session too small)": "This chat is still short, so there is nothing to compact yet.",
		"Already compacted":                      "This chat is already compacted.",
	} {
		f := &fakePi{t: t, sessions: t.TempDir(), commands: true, compactError: piSays}
		_, srv := newBridge(t, f, nil)

		chunks := sendCommand(t, srv.URL, "/compact")
		if got := noteOf(chunks); got != want {
			t.Errorf("%s: note %q, want %q", piSays, got, want)
		}
		if got := chunks[len(chunks)-1]; got["type"] != "finish" || got["finishReason"] != "stop" {
			t.Errorf("%s: last chunk %v", piSays, got)
		}
	}
}

func TestNameRenamesTheConversation(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true}
	_, srv := newBridge(t, f, nil)
	f.appendEntry(convID, map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": "hi"}})

	if got := noteOf(sendCommand(t, srv.URL, "/name Launch plan")); got != "Renamed this conversation “Launch plan”." {
		t.Errorf("note %q", got)
	}
	if !slices.Equal(f.names, []string{"Launch plan"}) {
		t.Errorf("named %q", f.names)
	}
	var list ConversationList
	get(t, srv.URL+"/v1/conversations", &list)
	if len(list.Items) != 1 || list.Items[0].Title != "Launch plan" {
		t.Errorf("list %v", list.Items)
	}
}

func TestBadCommandsAreRefused(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, connectors: true}
	_, srv := newBridge(t, f, nil)
	for _, text := range []string{"/name", "/name   ", "/javo-connectors-off slack", "/javo-command-record {}"} {
		body, _ := json.Marshal(SendBody{Text: text})
		resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", string(body))
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, resp) != CodeBadRequest {
			t.Errorf("%q: status %d", text, resp.StatusCode)
		}
	}
	if f.startCount() != 0 || len(f.offs) != 0 {
		t.Errorf("pi started %d times, connectors set %q", f.startCount(), f.offs)
	}
}

func TestAnExtensionCommandSaysItRan(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, messages: getMessages(t, "reopen.jsonl")}
	_, srv := newBridge(t, f, nil)
	f.appendEntry(convID, map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": "hi"}})

	if got := noteOf(sendCommand(t, srv.URL, "/hello")); got != "Ran /hello." {
		t.Errorf("note %q", got)
	}
	if f.hellos != 1 {
		t.Errorf("/hello ran %d times", f.hellos)
	}
	var h History
	get(t, srv.URL+"/v1/conversations/"+convID, &h)
	if got := texts(h); !slices.Equal(got[len(got)-2:], []string{"user: /hello", "note: Ran /hello."}) {
		t.Errorf("history %q", got)
	}
}

// A command pi runs outside its terminal shows what it said, never only
// "Ran /mcp.": the reason a sign-in failed, and, for one that waits for an
// answer typed in pi's terminal, the address it gave and one sentence on
// where to run it instead. What it said is kept in the conversation.
func TestACommandShowsWhatItSaid(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, messages: getMessages(t, "reopen.jsonl"), answered: make(chan struct{}, 1)}
	_, srv := newBridge(t, f, nil)
	f.appendEntry(convID, map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": "hi"}})

	if got := noteOf(sendCommand(t, srv.URL, "/mcp login plain")); got != `MCP server "plain" publishes no authorization server.` {
		t.Errorf("a sign-in that cannot work: note %q", got)
	}
	got := noteOf(sendCommand(t, srv.URL, "/mcp login docs"))
	for _, want := range []string{"https://auth.example.com/authorize", "Sign-in cancelled.", "/mcp login docs waits for an answer typed in pi's own terminal, which the chat cannot give"} {
		if !strings.Contains(got, want) {
			t.Errorf("a sign-in that asks a question: note %q, want it to say %q", got, want)
		}
	}
	var h History
	get(t, srv.URL+"/v1/conversations/"+convID, &h)
	if all := strings.Join(texts(h), "\n"); !strings.Contains(all, "note: "+got) {
		t.Errorf("history %q", all)
	}
}

// pi's commands that only its terminal has (/login, /settings, /resume...)
// are not sent to the model as words: the chat says in one sentence that
// they work only in pi's terminal, and pi is not asked.
func TestATerminalOnlyCommandSaysWhereItRuns(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true}
	_, srv := newBridge(t, f, nil)
	for _, text := range []string{"/login", "/settings", "/resume", "/tree"} {
		name := strings.TrimPrefix(text, "/")
		if got := noteOf(sendCommand(t, srv.URL, text)); !strings.Contains(got, "/"+name+" works only in pi's own terminal") {
			t.Errorf("%s: note %q", text, got)
		}
	}
	if len(f.images) != 0 {
		t.Errorf("pi got %d prompts", len(f.images))
	}
}

func TestAPromptTemplateIsShownAsTyped(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), commands: true, live: true, reply: recordedReply(t, "stopped-reply.jsonl")}
	_, srv := newBridge(t, f, nil)

	sendCommand(t, srv.URL, "/fix-tests in ui")
	var h History
	// The record is kept while the reply streams.
	waitFor(t, func() bool {
		get(t, srv.URL+"/v1/conversations/"+convID, &h)
		got := texts(h)
		return len(got) > 0 && got[0] == "user: /fix-tests in ui"
	})
}

func TestRecordsArePlacedWhereTheyRan(t *testing.T) {
	msgs := []Message{
		{ID: "m0", Role: "user", Parts: []Part{{"type": "text", "text": "Run the tests."}}, At: 100},
		{ID: "m1", Role: "assistant", Parts: []Part{{"type": "text", "text": "Done."}}, At: 110},
		{ID: "m2", Role: "user", Parts: []Part{{"type": "text", "text": "Thanks"}}, At: 300},
		{ID: "m3", Role: "assistant", Parts: []Part{{"type": "text", "text": "Sure."}}, At: 310},
	}
	recs := []Record{
		{Text: "/fix-tests", Typed: true, At: 99},
		{Text: "/name Tests", Note: "Renamed.", At: 200},
		{Text: "/compact", Note: "Compacted.", At: 400},
		// A prompt whose message pi never saved: no message stands for it.
		{Text: "/fix-tests again", Typed: true, At: 500},
	}
	var got []string
	for _, m := range withRecords(msgs, recs) {
		got = append(got, m.ID+" "+texts(History{Messages: []Message{m}})[0])
	}
	want := []string{
		"m0 user: /fix-tests", "m1 assistant: Done.",
		"c200 user: /name Tests", "c200-note note: Renamed.",
		"m2 user: Thanks", "m3 assistant: Sure.",
		"c400 user: /compact", "c400-note note: Compacted.",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("messages\n%q\nwant\n%q", got, want)
	}
}

func TestSlashCommandsAreReadFromTheText(t *testing.T) {
	for _, c := range []struct {
		text, name, args string
		ok               bool
	}{
		{"/compact", "compact", "", true},
		{"/compact  focus on code ", "compact", "focus on code", true},
		{"/frame Roadmap\n\nFiles:\n- a.txt", "frame", "Roadmap\n\nFiles:\n- a.txt", true},
		{"/name\nPlan", "name", "Plan", true},
		{"/", "", "", false},
		{"hello /name", "", "", false},
	} {
		name, args, ok := slashCommand(c.text)
		if name != c.name || args != c.args || ok != c.ok {
			t.Errorf("%q: %q %q %v", c.text, name, args, ok)
		}
	}
	if title, isName, ok := Title("/name  A plan\nmore"); title != "A plan" || !isName || !ok {
		t.Errorf("title %q %v %v", title, isName, ok)
	}
}
