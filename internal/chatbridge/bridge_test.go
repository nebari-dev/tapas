package chatbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const convID = "11111111-2222-4333-8444-555555555555"

// fakePi plays pi in RPC mode from the recordings: a prompt replays a
// recorded reply, abort ends it as pi did, get_messages answers with a
// recorded history. On its first prompt it saves a session file, as pi
// does.
type fakePi struct {
	t        *testing.T
	sessions string
	// reply is the events a prompt replays, up to agent_settled.
	reply [][]byte
	// holdAt, when not zero, pauses the reply after that many events until
	// abort; aborted is what pi sends then (the stopped message's end and
	// agent_settled).
	holdAt  int
	aborted [][]byte
	// exitAt, when not zero, exits after that many events.
	exitAt   int
	messages []json.RawMessage
	// dialog, when set, is sent before the reply: an extension's dialog.
	dialog string
	// exitHold, when set, keeps pi from exiting after its input closes
	// until it is closed: a pi slow to stop.
	exitHold chan struct{}
	// models are the javo provider's models, the first the one pi starts
	// on; with none, get_state names no model and set_model finds none.
	models []string
	// connectors is whether pi has the extension's ConnectorsCommand.
	connectors bool
	// vision are the models that take images (input ["text","image"]).
	vision []string
	// home is the home folder the bridge reads images from.
	home string
	// commands is whether pi has slash commands of its own beyond
	// fix-tests: the extensions' (chat-commands.mjs's RecordCommand, an
	// extension's /hello), a skill, and pi's built-in /mcp.
	commands bool
	// live, when set, adds each prompt that starts a reply to messages, as
	// pi saves it: a prompt template expanded, stamped now.
	live bool
	// compacted is pi's compact answer's data; nil fails it with compactError.
	compacted    map[string]any
	compactError string

	mu      sync.Mutex
	offs    []string // what ConnectorsCommand was given, in order
	model   string   // the model in use, "" for models[0]
	sets    []string // the models set_model was asked for
	starts  []string
	answers []string // extension_ui_response lines
	// answered gets one value for each extension_ui_response, when the
	// fake waits on it (buffered by the test that does).
	answered chan struct{}
	// images are the images of each prompt that started a reply.
	images [][]promptImage
	// compacts are the instructions each compact had; names the names
	// set_session_name set; hellos counts /hello.
	compacts []string
	names    []string
	hellos   int
}

func (f *fakePi) start(_ context.Context, id string) (Process, error) {
	f.mu.Lock()
	f.starts = append(f.starts, id)
	f.mu.Unlock()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &fakeProcess{in: inW, out: outR, done: make(chan struct{})}
	go f.serve(id, inR, outW, p)
	return p, nil
}

func (f *fakePi) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts)
}

type fakeProcess struct {
	in   *io.PipeWriter
	out  *io.PipeReader
	done chan struct{}
	once sync.Once
}

func (p *fakeProcess) Stdin() io.WriteCloser { return p.in }
func (p *fakeProcess) Stdout() io.Reader     { return p.out }
func (p *fakeProcess) Wait() error           { <-p.done; return nil }
func (p *fakeProcess) Kill()                 { p.once.Do(func() { close(p.done) }); p.out.Close() }

func (f *fakePi) serve(id string, in *io.PipeReader, out *io.PipeWriter, p *fakeProcess) {
	var wmu sync.Mutex
	write := func(line []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = out.Write(append(line, '\n'))
	}
	respond := func(id, cmd string, ok bool, data any, errText string) {
		r := map[string]any{"type": "response", "id": id, "command": cmd, "success": ok}
		if data != nil {
			r["data"] = data
		}
		if errText != "" {
			r["error"] = errText
		}
		b, _ := json.Marshal(r)
		write(b)
	}
	defer func() {
		p.once.Do(func() { close(p.done) })
		out.Close()
	}()
	var streaming bool
	var smu sync.Mutex
	abort := make(chan struct{}, 1)
	settled := make(chan struct{}, 1)
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, maxLine)
	for sc.Scan() {
		var cmd struct {
			ID       string        `json:"id"`
			Type     string        `json:"type"`
			Message  string        `json:"message"`
			Provider string        `json:"provider"`
			ModelID  string        `json:"modelId"`
			Images   []promptImage `json:"images"`
			Name     string        `json:"name"`
			Custom   string        `json:"customInstructions"`
		}
		if json.Unmarshal(sc.Bytes(), &cmd) != nil {
			respond("", "parse", false, nil, "Failed to parse command")
			continue
		}
		switch cmd.Type {
		case "get_commands":
			cmds := []map[string]string{{"name": "fix-tests", "source": "prompt"}}
			if f.connectors {
				cmds = append(cmds, map[string]string{"name": ConnectorsCommand, "source": "extension"})
			}
			list := []any{}
			for _, c := range cmds {
				list = append(list, c)
			}
			if f.commands {
				list = append(list,
					map[string]string{"name": RecordCommand, "source": "extension"},
					map[string]string{"name": "hello", "description": "Say hello", "source": "extension"},
					map[string]string{"name": "skill:review", "description": "Review code", "source": "skill"},
					map[string]any{"name": "mcp", "source": "extension", "sourceInfo": map[string]string{"source": "builtin"}},
				)
			}
			respond(cmd.ID, "get_commands", true, map[string]any{"commands": list}, "")
		case "compact":
			f.mu.Lock()
			f.compacts = append(f.compacts, cmd.Custom)
			f.mu.Unlock()
			if f.compacted == nil {
				respond(cmd.ID, "compact", false, nil, f.compactError)
				continue
			}
			respond(cmd.ID, "compact", true, f.compacted, "")
		case "set_session_name":
			f.mu.Lock()
			f.names = append(f.names, cmd.Name)
			f.mu.Unlock()
			f.appendEntry(id, map[string]any{"type": "session_info", "name": cmd.Name})
			respond(cmd.ID, "set_session_name", true, nil, "")
		case "prompt":
			if args, ok := strings.CutPrefix(cmd.Message, "/"+ConnectorsCommand); ok && f.connectors {
				f.mu.Lock()
				f.offs = append(f.offs, strings.TrimSpace(args))
				f.mu.Unlock()
				respond(cmd.ID, "prompt", true, map[string]string{"disposition": "handled"}, "")
				continue
			}
			if args, ok := strings.CutPrefix(cmd.Message, "/"+RecordCommand+" "); ok && f.commands {
				var data any
				if json.Unmarshal([]byte(args), &data) == nil {
					f.appendEntry(id, map[string]any{"type": "custom", "customType": RecordEntry, "data": data})
				}
				respond(cmd.ID, "prompt", true, map[string]string{"disposition": "handled"}, "")
				continue
			}
			if server, ok := strings.CutPrefix(cmd.Message, "/mcp login "); ok && f.commands {
				// As pi 1.4.0's built-in /mcp does outside its terminal
				// (dist/extensions/mcp/index.js, loginCommand): a server with
				// no sign-in says so; one with OAuth shows its page, asks for
				// the redirected address and waits for the answer.
				id := cmd.ID
				if server == "plain" {
					write([]byte(`{"type":"extension_ui_request","id":"n1","method":"notify","message":"MCP server \"plain\" publishes no authorization server.","notifyType":"error"}`))
					respond(id, "prompt", true, map[string]string{"disposition": "handled"}, "")
					continue
				}
				write([]byte(`{"type":"extension_ui_request","id":"n2","method":"notify","message":"Sign in to MCP server \"` + server + `\" in your browser:\nhttps://auth.example.com/authorize","notifyType":"info"}`))
				write([]byte(`{"type":"extension_ui_request","id":"d1","method":"input","title":"Waiting for sign-in"}`))
				go func() {
					<-f.answered
					write([]byte(`{"type":"extension_ui_request","id":"n3","method":"notify","message":"Sign-in cancelled.","notifyType":"info"}`))
					respond(id, "prompt", true, map[string]string{"disposition": "handled"}, "")
				}()
				continue
			}
			if cmd.Message == "/hello" && f.commands {
				f.mu.Lock()
				f.hellos++
				f.mu.Unlock()
				respond(cmd.ID, "prompt", true, map[string]string{"disposition": "handled"}, "")
				continue
			}
			smu.Lock()
			busy := streaming
			streaming = !busy
			smu.Unlock()
			if busy {
				respond(cmd.ID, "prompt", false, nil, "Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message.")
				continue
			}
			f.save(id, cmd.Message)
			f.mu.Lock()
			f.images = append(f.images, cmd.Images)
			if f.live {
				text := cmd.Message
				if args, ok := strings.CutPrefix(text, "/fix-tests"); ok {
					text = "Run the tests and fix what fails." + args
				}
				m, _ := json.Marshal(map[string]any{"role": "user", "content": text, "timestamp": time.Now().UnixMilli()})
				f.messages = append(f.messages, m)
			}
			f.mu.Unlock()
			respond(cmd.ID, "prompt", true, map[string]string{"disposition": "started"}, "")
			go func() {
				defer func() {
					smu.Lock()
					streaming = false
					smu.Unlock()
					settled <- struct{}{}
				}()
				if f.dialog != "" {
					write([]byte(f.dialog))
				}
				for i, ev := range f.reply {
					if f.exitAt > 0 && i == f.exitAt {
						in.CloseWithError(io.EOF)
						return
					}
					if f.holdAt > 0 && i == f.holdAt {
						<-abort
						for _, a := range f.aborted {
							write(a)
						}
						return
					}
					write(ev)
				}
			}()
		case "abort":
			abort <- struct{}{}
			<-settled
			respond(cmd.ID, "abort", true, nil, "")
		case "get_messages":
			f.mu.Lock()
			msgs := slices.Clone(f.messages)
			f.mu.Unlock()
			respond(cmd.ID, "get_messages", true, map[string]any{"messages": msgs}, "")
		case "get_state":
			f.mu.Lock()
			state := map[string]any{"isStreaming": false}
			if len(f.models) > 0 {
				cur := f.model
				if cur == "" {
					cur = f.models[0]
				}
				input := []string{"text"}
				if slices.Contains(f.vision, cur) {
					input = append(input, "image")
				}
				state["model"] = map[string]any{"provider": PiProvider, "id": cur, "input": input}
			}
			f.mu.Unlock()
			respond(cmd.ID, "get_state", true, state, "")
		case "set_model":
			f.mu.Lock()
			f.sets = append(f.sets, cmd.Provider+"/"+cmd.ModelID)
			known := cmd.Provider == PiProvider && slices.Contains(f.models, cmd.ModelID)
			if known {
				f.model = cmd.ModelID
			}
			f.mu.Unlock()
			if !known {
				respond(cmd.ID, "set_model", false, nil, "Model not found: "+cmd.Provider+"/"+cmd.ModelID)
				continue
			}
			respond(cmd.ID, "set_model", true, map[string]string{"provider": cmd.Provider, "id": cmd.ModelID}, "")
		case "extension_ui_response":
			f.mu.Lock()
			f.answers = append(f.answers, sc.Text())
			f.mu.Unlock()
			select {
			case f.answered <- struct{}{}:
			default:
			}
		default:
			respond(cmd.ID, cmd.Type, false, nil, "Unknown command: "+cmd.Type)
		}
	}
	if f.exitHold != nil {
		<-f.exitHold
	}
}

// save writes a session file for id with its first message, as pi does on
// a conversation's first prompt.
func (f *fakePi) save(id, message string) {
	if _, ok := sessionFile(f.sessions, id); ok {
		return
	}
	header := `{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-11-28T15:57:47.856Z","cwd":"/home/user"}`
	msg, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "message": map[string]any{"role": "user", "content": message}})
	name := filepath.Join(f.sessions, "2026-11-28T15-57-47-856Z_"+id+".jsonl")
	if err := os.WriteFile(name, []byte(header+"\n"+string(msg)+"\n"), 0o600); err != nil {
		f.t.Error(err)
	}
}

// appendEntry appends an entry to id's session file, as pi does once it
// saved the session; before, it starts the file.
func (f *fakePi) appendEntry(id string, entry map[string]any) {
	name, ok := sessionFile(f.sessions, id)
	if !ok {
		name = filepath.Join(f.sessions, "2026-11-28T15-57-47-856Z_"+id+".jsonl")
		header := `{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-11-28T15:57:47.856Z","cwd":"/home/user"}` + "\n"
		if err := os.WriteFile(name, []byte(header), 0o600); err != nil {
			f.t.Error(err)
		}
	}
	line, _ := json.Marshal(entry)
	file, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		f.t.Error(err)
		return
	}
	defer file.Close()
	_, _ = file.Write(append(line, '\n'))
}

// recordedReply is the events of the first reply in a recording, from
// agent_start to agent_settled.
func recordedReply(t *testing.T, name string) [][]byte {
	t.Helper()
	var out [][]byte
	for _, l := range lines(t, name) {
		var e struct{ Type string }
		_ = json.Unmarshal(l, &e)
		if e.Type == "response" {
			continue
		}
		out = append(out, l)
		if e.Type == "agent_settled" {
			return out
		}
	}
	t.Fatal("no agent_settled")
	return nil
}

func newBridge(t *testing.T, f *fakePi, log io.Writer) (*Bridge, *httptest.Server) {
	t.Helper()
	if log == nil {
		log = io.Discard
	}
	b := New(Config{Start: f.start, Sessions: f.sessions, Home: f.home, Wait: 5 * time.Second, Log: slog.New(slog.NewTextHandler(log, nil))})
	srv := httptest.NewServer(b.Handler())
	t.Cleanup(func() { srv.Close(); b.Close() })
	return b, srv
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// readStream reads a UI message stream: its chunks, and whether it ended
// with [DONE].
func readStream(t *testing.T, r io.Reader) ([]Chunk, bool) {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var chunks []Chunk
	done := false
	for ev := range strings.SplitSeq(string(b), "\n\n") {
		if ev == "" {
			continue
		}
		data, ok := strings.CutPrefix(ev, "data: ")
		if !ok || strings.Contains(data, "\n") {
			t.Fatalf("not one server-sent event of data: %q", ev)
		}
		if data == "[DONE]" {
			done = true
			continue
		}
		if done {
			t.Fatal("data after [DONE]")
		}
		var c Chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			t.Fatalf("event is not JSON: %v", err)
		}
		chunks = append(chunks, c)
	}
	return chunks, done
}

// normalize re-reads chunks the way checkStream expects Go values: numbers
// and objects as JSON decoding gives them.
func checkDecodedStream(t *testing.T, chunks []Chunk) {
	t.Helper()
	for _, c := range chunks {
		if m, ok := c["messageMetadata"].(map[string]any); ok {
			b, _ := json.Marshal(m)
			var md Metadata
			_ = json.Unmarshal(b, &md)
			c["messageMetadata"] = md
		}
	}
	checkStream(t, chunks)
}

func TestSendStreamsAReply(t *testing.T) {
	var logs bytes.Buffer
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "reply-with-tool.jsonl")}
	_, srv := newBridge(t, f, &logs)

	const prompt = "Write a file hello.py and run it (marker-7f3a)"
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":`+fmt.Sprintf("%q", prompt)+`}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("content type %q", got)
	}
	if got := resp.Header.Get("X-Vercel-Ai-Ui-Message-Stream"); got != "v1" {
		t.Errorf("stream header %q, want v1", got)
	}
	chunks, done := readStream(t, resp.Body)
	if !done {
		t.Error("the stream did not end with [DONE]")
	}
	checkDecodedStream(t, chunks)
	if !strings.Contains(deltas(chunks, "text-delta"), "It printed `hello`") {
		t.Error("the reply's text is missing")
	}
	if got := f.starts; len(got) != 1 || got[0] != convID {
		t.Errorf("pi started for %v", got)
	}
	if strings.Contains(logs.String(), "marker-7f3a") || strings.Contains(logs.String(), "hello.py") {
		t.Errorf("the log has the prompt or the reply:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), convID) {
		t.Errorf("the log does not name the conversation:\n%s", logs.String())
	}
}

func TestStopEndsTheReply(t *testing.T) {
	events := recordedReply(t, "stopped-reply.jsonl")
	// Hold the reply in the middle of its text, until abort; then pi sends
	// the stopped message's end and agent_settled.
	hold := 100
	var aborted [][]byte
	for _, e := range events[hold:] {
		if bytes.Contains(e, []byte(`"type":"message_end"`)) || bytes.Contains(e, []byte(`"type":"turn_end"`)) ||
			bytes.Contains(e, []byte(`"type":"agent_settled"`)) {
			aborted = append(aborted, e)
		}
	}
	f := &fakePi{t: t, sessions: t.TempDir(), reply: events, holdAt: hold, aborted: aborted}
	_, srv := newBridge(t, f, nil)

	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"Write a 600 word essay"}`)
	defer resp.Body.Close()
	type result struct {
		chunks []Chunk
		done   bool
	}
	got := make(chan result, 1)
	go func() {
		c, d := readStream(t, resp.Body)
		got <- result{c, d}
	}()

	// A second message while the first streams is refused.
	waitFor(t, func() bool { return f.startCount() == 1 })
	again := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"second"}`)
	if again.StatusCode != http.StatusConflict || errorCode(t, again) != CodeBusy {
		t.Errorf("a second message while streaming: status %d", again.StatusCode)
	}

	stop := post(t, srv.URL+"/v1/conversations/"+convID+"/stop", "")
	stop.Body.Close()
	if stop.StatusCode != http.StatusNoContent {
		t.Fatalf("stop: status %d", stop.StatusCode)
	}
	select {
	case r := <-got:
		if !r.done {
			t.Error("the stopped stream did not end with [DONE]")
		}
		checkDecodedStream(t, r.chunks)
		if reason := r.chunks[len(r.chunks)-1]["finishReason"]; reason != "interrupted" {
			t.Errorf("finish reason %v, want interrupted", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end after stop")
	}

	// The conversation takes a message again.
	f.holdAt = 0
	next := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"Reply with the single word: ready"}`)
	defer next.Body.Close()
	if next.StatusCode != http.StatusOK {
		t.Fatalf("message after stop: status %d", next.StatusCode)
	}
	if _, done := readStream(t, next.Body); !done {
		t.Error("the next reply did not finish")
	}
}

func TestStopWithNothingReplying(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir()}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/stop", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || f.startCount() != 0 {
		t.Errorf("status %d, %d pi started", resp.StatusCode, f.startCount())
	}
}

func errorCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	var e Error
	if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
		t.Fatalf("error body: %v", err)
	}
	return e.Code
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func get(t *testing.T, url string, v any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if v != nil && resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func TestConversationsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	f := &fakePi{t: t, sessions: dir, reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl")}
	b, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"Write a 600 word essay about tapas, the Spanish food.\nDo not use tools."}`)
	_, _ = readStream(t, resp.Body)
	resp.Body.Close()
	srv.Close()
	b.Close()

	// A new bridge over the same folder lists the conversation and loads
	// it from pi, started anew for it.
	_, srv2 := newBridge(t, f, nil)
	var list ConversationList
	if code := get(t, srv2.URL+"/v1/conversations", &list); code != http.StatusOK {
		t.Fatalf("list: status %d", code)
	}
	if len(list.Items) != 1 || list.Items[0].ID != convID || list.Items[0].Title != "Write a 600 word essay about tapas, the Spanish food." {
		t.Fatalf("list %+v", list.Items)
	}
	if list.Items[0].CreatedAt.IsZero() || list.Items[0].UpdatedAt.IsZero() {
		t.Errorf("times %+v", list.Items[0])
	}
	var h History
	if code := get(t, srv2.URL+"/v1/conversations/"+convID, &h); code != http.StatusOK {
		t.Fatalf("get: status %d", code)
	}
	if h.ID != convID || len(h.Messages) != 4 || h.Messages[0].Role != "user" {
		t.Fatalf("history %d messages", len(h.Messages))
	}
	b2, _ := json.Marshal(h)
	if strings.Contains(string(b2), systemPromptText) {
		t.Error("the history carries the system prompt")
	}
	if got := f.startCount(); got != 2 {
		t.Errorf("pi started %d times, want 2 (once per bridge)", got)
	}
}

func TestUnknownConversation(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir()}
	_, srv := newBridge(t, f, nil)
	for _, id := range []string{convID, "not-a-uuid", "..%2Fetc"} {
		if code := get(t, srv.URL+"/v1/conversations/"+id, nil); code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", id, code)
		}
	}
	resp := post(t, srv.URL+"/v1/conversations/NOT-A-UUID/messages", `{"text":"hi"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("message to a bad id: status %d", resp.StatusCode)
	}
	if f.startCount() != 0 {
		t.Error("pi started for a conversation that does not exist")
	}
	var list ConversationList
	if code := get(t, srv.URL+"/v1/conversations", &list); code != http.StatusOK || len(list.Items) != 0 {
		t.Errorf("empty list: status %d, %v", code, list.Items)
	}
}

func TestBadMessages(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir()}
	_, srv := newBridge(t, f, nil)
	for _, body := range []string{``, `not json`, `{"text":""}`, `{"text":"  "}`, `{"text":"` + strings.Repeat("a", MaxMessage+1) + `"}`} {
		resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", body)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, resp) != CodeBadRequest {
			t.Errorf("body %.20q: status %d", body, resp.StatusCode)
		}
	}
	if f.startCount() != 0 {
		t.Error("pi started for a message that was refused")
	}
}

func TestRefusesTheAppProxy(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir()}
	_, srv := newBridge(t, f, nil)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/conversations", nil)
	req.Header.Set(ViaAppProxyHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != CodeRefused {
		t.Errorf("status %d through the app proxy, want 403", resp.StatusCode)
	}
}

// A web page on the person's machine cannot reach pi through the bridge:
// a request with an Origin or Sec-Fetch-Site header, a request on loopback
// under another name (DNS rebinding), or a message that is not JSON, is
// refused before pi starts.
func TestRefusesAWebPage(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir()}
	_, srv := newBridge(t, f, nil)
	url := srv.URL + "/v1/conversations/" + convID + "/messages"
	for name, c := range map[string]struct {
		header, value, ct, host string
		want                    int
	}{
		"origin":         {"Origin", "https://evil.example", "application/json", "", http.StatusForbidden},
		"sec-fetch-site": {"Sec-Fetch-Site", "cross-site", "application/json", "", http.StatusForbidden},
		"rebound name":   {"", "", "application/json", "evil.example:7681", http.StatusForbidden},
		"rebound bare":   {"", "", "application/json", "evil.example", http.StatusForbidden},
		"plain text":     {"", "", "text/plain", "", http.StatusUnsupportedMediaType},
	} {
		req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"text":"hi"}`))
		req.Header.Set("Content-Type", c.ct)
		if c.header != "" {
			req.Header.Set(c.header, c.value)
		}
		if c.host != "" {
			req.Host = c.host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, c.want)
		}
	}
	if f.startCount() != 0 {
		t.Error("pi started for a request from a web page")
	}
	// The gateway's own names for a bridge on loopback are taken.
	for _, host := range []string{"localhost", "LOCALHOST:7681", "127.0.0.1:7681", "[::1]:7681"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/conversations", nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Host %s: status %d, want 200", host, resp.StatusCode)
		}
	}
}

func TestDialogsAreCanceled(t *testing.T) {
	f := &fakePi{
		t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"),
		dialog: `{"type":"extension_ui_request","id":"uuid-2","method":"confirm","title":"Clear session?"}`,
	}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"hi"}`)
	chunks, done := readStream(t, resp.Body)
	resp.Body.Close()
	if !done {
		t.Fatal("no [DONE]")
	}
	checkDecodedStream(t, chunks)
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.answers) == 1 })
	var a map[string]any
	_ = json.Unmarshal([]byte(f.answers[0]), &a)
	if a["type"] != "extension_ui_response" || a["id"] != "uuid-2" || a["cancelled"] != true {
		t.Errorf("answer %v", a)
	}
}

func TestPiExitingMidReply(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "reply-with-tool.jsonl"), exitAt: 150}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"hi"}`)
	chunks, done := readStream(t, resp.Body)
	resp.Body.Close()
	if !done {
		t.Fatal("no [DONE]")
	}
	checkDecodedStream(t, chunks)
	if errs := ofType(chunks, "error"); len(errs) != 1 {
		t.Errorf("errors %v", errs)
	}
	// The next message starts pi again.
	f.exitAt = 0
	resp = post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"again"}`)
	_, done = readStream(t, resp.Body)
	resp.Body.Close()
	if !done || f.startCount() != 2 {
		t.Errorf("after pi exited: done %v, %d starts", done, f.startCount())
	}
}

func TestIdleAndExtraPiAreStopped(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	f := &fakePi{t: t, sessions: dir, reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl")}
	b := New(Config{Start: f.start, Sessions: dir, Max: 2, Idle: time.Minute, Wait: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }})
	defer b.Close()
	ids := []string{
		"aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002", "aaaaaaaa-0000-4000-8000-000000000003",
	}
	for i, id := range ids {
		now = now.Add(time.Second)
		c, err := b.acquire(context.Background(), id, true)
		if err != nil {
			t.Fatalf("conversation %d: %v", i, err)
		}
		b.release(c)
	}
	b.mu.Lock()
	_, first := b.convs[ids[0]]
	n := len(b.convs)
	b.mu.Unlock()
	if n != 2 || first {
		t.Errorf("%d pi running, the oldest still among them: %v; want the 2 newest", n, first)
	}
	now = now.Add(2 * time.Minute)
	b.Reap()
	b.mu.Lock()
	n = len(b.convs)
	b.mu.Unlock()
	if n != 0 {
		t.Errorf("%d pi running after the idle time", n)
	}
}

// A pi a request holds is not stopped to make room, nor for being idle: the
// request would be left with a pi that is gone.
func TestAHeldPiIsNotStopped(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	f := &fakePi{t: t, sessions: dir}
	b := New(Config{Start: f.start, Sessions: dir, Max: 1, Idle: time.Minute, Wait: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }})
	defer b.Close()
	held, err := b.acquire(context.Background(), "aaaaaaaa-0000-4000-8000-000000000001", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.acquire(context.Background(), "aaaaaaaa-0000-4000-8000-000000000002", true); !errors.Is(err, errTooMany) {
		t.Fatalf("a second conversation while the first is held: %v, want too many", err)
	}
	now = now.Add(2 * time.Minute)
	b.Reap()
	if !held.pi.running() {
		t.Fatal("the held pi was stopped")
	}
	b.release(held)
	if _, err := b.acquire(context.Background(), "aaaaaaaa-0000-4000-8000-000000000002", true); err != nil {
		t.Fatalf("after release: %v", err)
	}
}

// A conversation whose pi is still stopping gets a new pi only once the old
// one has exited: two pi never write one session file.
func TestANewPiWaitsForTheOldToExit(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	f := &fakePi{t: t, sessions: dir, exitHold: make(chan struct{})}
	b := New(Config{Start: f.start, Sessions: dir, Idle: time.Minute, Wait: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }})
	defer b.Close()
	c, err := b.acquire(context.Background(), convID, true)
	if err != nil {
		t.Fatal(err)
	}
	b.release(c)
	now = now.Add(2 * time.Minute)
	b.Reap()

	got := make(chan error, 1)
	go func() {
		c, err := b.acquire(context.Background(), convID, true)
		if err == nil {
			b.release(c)
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("acquired while the old pi was still stopping: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if n := f.startCount(); n != 1 {
		t.Fatalf("%d pi started while the old one was stopping", n)
	}
	close(f.exitHold)
	if err := <-got; err != nil {
		t.Fatal(err)
	}
	if n := f.startCount(); n != 2 {
		t.Fatalf("%d starts, want 2", n)
	}
}

// heldPi is a pi whose reply pauses in the middle of its text until abort,
// as in TestStopEndsTheReply.
func heldPi(t *testing.T) *fakePi {
	events := recordedReply(t, "stopped-reply.jsonl")
	hold := 100
	var aborted [][]byte
	for _, e := range events[hold:] {
		if bytes.Contains(e, []byte(`"type":"message_end"`)) || bytes.Contains(e, []byte(`"type":"turn_end"`)) ||
			bytes.Contains(e, []byte(`"type":"agent_settled"`)) {
			aborted = append(aborted, e)
		}
	}
	return &fakePi{t: t, sessions: t.TempDir(), reply: events, holdAt: hold, aborted: aborted, messages: getMessages(t, "reopen.jsonl")}
}

// A reply goes on when the request that sent the message leaves, and a new
// request (a reload) follows it from its start to its end. While it runs,
// the history ends with the message it answers.
func TestAReplyIsFollowedFromANewRequest(t *testing.T) {
	f := heldPi(t)
	_, srv := newBridge(t, f, nil)
	base := srv.URL + "/v1/conversations/" + convID

	if resp, err := http.Get(base + "/stream"); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("stream with nothing replying: %v %v", resp.StatusCode, err)
	}

	// The browser sends, reads the start of the reply, and leaves.
	ctx, leave := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/messages", strings.NewReader(`{"text":"Tell me about tapas"}`))
	req.Header.Set("Content-Type", "application/json")
	first, err := http.DefaultClient.Do(req)
	if err != nil || first.StatusCode != http.StatusOK {
		t.Fatalf("send: %v", err)
	}
	if _, err := first.Body.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	leave()
	first.Body.Close()

	if n := replyingNow(t, srv.URL); n != 1 {
		t.Errorf("replying after the browser left: %d, want 1", n)
	}
	var h History
	if code := get(t, base, &h); code != http.StatusOK {
		t.Fatalf("history while replying: status %d", code)
	}
	if last := h.Messages[len(h.Messages)-1]; !h.Replying || last.Role != "user" || textOf(last) != "Tell me about tapas" {
		t.Fatalf("history while replying: replying %v, last %+v", h.Replying, last)
	}

	again, err := http.Get(base + "/stream")
	if err != nil || again.StatusCode != http.StatusOK {
		t.Fatalf("follow: %v", err)
	}
	defer again.Body.Close()
	type result struct {
		chunks []Chunk
		done   bool
	}
	got := make(chan result, 1)
	go func() {
		c, d := readStream(t, again.Body)
		got <- result{c, d}
	}()
	stop := post(t, base+"/stop", "")
	stop.Body.Close()
	select {
	case r := <-got:
		if !r.done || r.chunks[0]["type"] != "start" {
			t.Fatalf("the followed reply: done %v, first %v", r.done, r.chunks[0])
		}
		checkDecodedStream(t, r.chunks)
		if reason := r.chunks[len(r.chunks)-1]["finishReason"]; reason != "interrupted" {
			t.Errorf("finish reason %v, want interrupted", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the followed reply did not end")
	}

	if resp, _ := http.Get(base + "/stream"); resp.StatusCode != http.StatusNoContent {
		t.Errorf("stream after the reply ended: status %d", resp.StatusCode)
	}
	var after History
	if code := get(t, base, &after); code != http.StatusOK || after.Replying {
		t.Errorf("history after the reply: status %d, replying %v", code, after.Replying)
	}
	if n := replyingNow(t, srv.URL); n != 0 {
		t.Errorf("replying after the reply ended: %d, want 0", n)
	}
}

// replyingNow is RouteReplying's count.
func replyingNow(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url + "/v1/replying")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var r Replying
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&r) != nil {
		t.Fatalf("replying: status %d", resp.StatusCode)
	}
	return r.Replying
}

// The reply's message is added to the history when pi has not saved it yet.
func TestUpToAddsAMessagePiHasNotSaved(t *testing.T) {
	msgs := []Message{
		{ID: "m0", Role: "user", Parts: []Part{{"type": "text", "text": "first"}}},
		{ID: "m1", Role: "assistant", Parts: []Part{{"type": "text", "text": "one"}}},
		{ID: "m2", Role: "user", Parts: []Part{{"type": "text", "text": "second"}}},
		{ID: "m3", Role: "assistant", Parts: []Part{{"type": "text", "text": "so far"}}},
	}
	for _, base := range []int{-1, 2} {
		if got := upTo(msgs, "second", base); len(got) != 3 || got[2].ID != "m2" {
			t.Errorf("saved, base %d: %+v", base, got)
		}
		if got := upTo(msgs[:2], "second", base); len(got) != 3 || got[2].Role != "user" || textOf(got[2]) != "second" {
			t.Errorf("not saved yet, base %d: %+v", base, got)
		}
	}
}

// The same message sent twice: while pi has not saved the second, the
// history keeps the first and its answer, and adds the second after them.
func TestUpToTellsApartTheSameMessageSentTwice(t *testing.T) {
	msgs := []Message{
		{ID: "m0", Role: "user", Parts: []Part{{"type": "text", "text": "continue"}}},
		{ID: "m1", Role: "assistant", Parts: []Part{{"type": "text", "text": "first answer"}}},
	}
	got := upTo(msgs, "continue", 2)
	if len(got) != 3 || got[1].ID != "m1" || got[2].ID != "prompt" {
		t.Errorf("not saved yet: %+v", got)
	}
	saved := append(append([]Message(nil), msgs...), Message{ID: "m2", Role: "user", Parts: []Part{{"type": "text", "text": "continue"}}})
	if got := upTo(saved, "continue", 2); len(got) != 3 || got[2].ID != "m2" {
		t.Errorf("saved: %+v", got)
	}
	if len(msgs) != 2 {
		t.Error("upTo changed the messages it was given")
	}
}

// A reply that answers a message the conversation already has, word for
// word, is placed after the whole conversation, not after the first one.
func TestHistoryWhileReplyingToARepeatedMessage(t *testing.T) {
	f := heldPi(t)
	_, srv := newBridge(t, f, nil)
	base := srv.URL + "/v1/conversations/" + convID
	before := Messages(f.messages)
	var repeated string
	for _, m := range before {
		if m.Role == "user" {
			repeated = textOf(m)
			break
		}
	}
	if repeated == "" || len(before) < 3 {
		t.Fatalf("the recording needs a question and more: %d messages", len(before))
	}
	// pi saves the session on the first prompt; this one is not new.
	f.save(convID, repeated)

	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/messages", strings.NewReader(`{"text":`+strconv.Quote(repeated)+`}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("send: %v", err)
	}
	defer resp.Body.Close()
	if _, err := resp.Body.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}

	var h History
	if code := get(t, base, &h); code != http.StatusOK || !h.Replying {
		t.Fatalf("history while replying: status %d, replying %v", code, h.Replying)
	}
	if len(h.Messages) != len(before)+1 || textOf(h.Messages[len(h.Messages)-1]) != repeated {
		t.Errorf("history while replying has %d messages, want the %d before and the one it answers", len(h.Messages), len(before))
	}
	stop := post(t, base+"/stop", "")
	stop.Body.Close()
}

func del(t *testing.T, url string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// Deleting a conversation stops its pi and removes its session file: it is
// no longer listed, and asking for it again finds nothing.
func TestDeleteRemovesTheConversation(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl")}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"Write a 600 word essay"}`)
	_, _ = readStream(t, resp.Body)
	resp.Body.Close()
	if _, ok := sessionFile(f.sessions, convID); !ok {
		t.Fatal("pi saved no session")
	}

	gone := del(t, srv.URL+"/v1/conversations/"+convID)
	gone.Body.Close()
	if gone.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status %d", gone.StatusCode)
	}
	if _, ok := sessionFile(f.sessions, convID); ok {
		t.Error("the session file is still there")
	}
	var list ConversationList
	if code := get(t, srv.URL+"/v1/conversations", &list); code != http.StatusOK || len(list.Items) != 0 {
		t.Errorf("list: status %d, %+v", code, list.Items)
	}
	if code := get(t, srv.URL+"/v1/conversations/"+convID, nil); code != http.StatusNotFound {
		t.Errorf("get after delete: status %d", code)
	}
	again := del(t, srv.URL+"/v1/conversations/"+convID)
	if again.StatusCode != http.StatusNotFound || errorCode(t, again) != CodeNotFound {
		t.Errorf("second delete: status %d", again.StatusCode)
	}
	bad := del(t, srv.URL+"/v1/conversations/not-an-id")
	bad.Body.Close()
	if bad.StatusCode != http.StatusNotFound {
		t.Errorf("bad id: status %d", bad.StatusCode)
	}
}

// A conversation pi is replying in is not deleted: the reply is stopped first.
func TestDeleteRefusesWhileReplying(t *testing.T) {
	f := heldPi(t)
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"Write a 600 word essay"}`)
	defer resp.Body.Close()
	waitFor(t, func() bool { return replyingNow(t, srv.URL) == 1 })
	busy := del(t, srv.URL+"/v1/conversations/"+convID)
	if busy.StatusCode != http.StatusConflict || errorCode(t, busy) != CodeBusy {
		t.Fatalf("delete while replying: status %d", busy.StatusCode)
	}
	stop := post(t, srv.URL+"/v1/conversations/"+convID+"/stop", "")
	stop.Body.Close()
	_, _ = readStream(t, resp.Body)
	waitFor(t, func() bool { return replyingNow(t, srv.URL) == 0 })
	if _, ok := sessionFile(f.sessions, convID); !ok {
		t.Fatal("pi saved no session")
	}
	gone := del(t, srv.URL+"/v1/conversations/"+convID)
	gone.Body.Close()
	if gone.StatusCode != http.StatusNoContent {
		t.Fatalf("delete after stop: status %d", gone.StatusCode)
	}
}

// send posts a message and reads its reply to the end.
func send(t *testing.T, url, body string) int {
	t.Helper()
	resp := post(t, url+"/v1/conversations/"+convID+"/messages", body)
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		readStream(t, resp.Body)
	}
	return resp.StatusCode
}

// A message's model is set in pi before the prompt, and only when pi is not
// on it already: each switch is saved in the session.
func TestAMessagesModelIsSetBeforeThePrompt(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl"),
		models: []string{"admin/default", "fast/model"}}
	_, srv := newBridge(t, f, nil)
	sets := func() []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(f.sets)
	}
	for _, step := range []struct {
		body string
		want []string
	}{
		// The model pi starts on needs no switch, and no model asks for none.
		{`{"text":"one","model":"admin/default"}`, nil},
		{`{"text":"two"}`, nil},
		{`{"text":"three","model":"fast/model"}`, []string{"javo/fast/model"}},
		// The conversation stays on it.
		{`{"text":"four","model":"fast/model"}`, []string{"javo/fast/model"}},
		{`{"text":"five"}`, []string{"javo/fast/model"}},
		{`{"text":"six","model":"admin/default"}`, []string{"javo/fast/model", "javo/admin/default"}},
	} {
		if got := send(t, srv.URL, step.body); got != http.StatusOK {
			t.Fatalf("%s: status %d", step.body, got)
		}
		if got := sets(); !slices.Equal(got, step.want) {
			t.Fatalf("after %s pi was asked for %v, want %v", step.body, got, step.want)
		}
	}
}

// A model pi does not have is refused, and the conversation is free for the
// next message.
func TestAModelPiDoesNotHaveIsRefused(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl"),
		models: []string{"admin/default"}}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"hi","model":"new/model"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != CodeNoModel {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if n := replyingNow(t, srv.URL); n != 0 {
		t.Errorf("%d replies running after a refusal", n)
	}
	if got := send(t, srv.URL, `{"text":"hi"}`); got != http.StatusOK {
		t.Errorf("the next message: status %d", got)
	}
}

// A message's off connectors are given to pi before the prompt, sorted, and
// only when they changed. A message with none turns them back on.
func TestAMessagesConnectorsAreTurnedOffBeforeThePrompt(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl"), connectors: true}
	_, srv := newBridge(t, f, nil)
	offs := func() []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(f.offs)
	}
	for _, step := range []struct {
		body string
		want []string
	}{
		// A pi just started has none off: nothing to say.
		{`{"text":"one"}`, nil},
		{`{"text":"two","connectorsOff":[]}`, nil},
		{`{"text":"three","connectorsOff":["slack","github","slack"]}`, []string{"github slack"}},
		{`{"text":"four","connectorsOff":["github","slack"]}`, []string{"github slack"}},
		{`{"text":"five","connectorsOff":["slack"]}`, []string{"github slack", "slack"}},
		{`{"text":"six"}`, []string{"github slack", "slack", ""}},
	} {
		if got := send(t, srv.URL, step.body); got != http.StatusOK {
			t.Fatalf("%s: status %d", step.body, got)
		}
		if got := offs(); !slices.Equal(got, step.want) {
			t.Fatalf("after %s pi was given %q, want %q", step.body, got, step.want)
		}
	}
}

// A pi without the extension is never sent the command, which it would
// take as a message: the message is refused, and one that turns nothing off
// still goes.
func TestConnectorsOffNeedsTheExtension(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl")}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"hi","connectorsOff":["slack"]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != CodeNoConnectors {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, saved := sessionFile(f.sessions, convID); saved {
		t.Error("the command reached pi as a message")
	}
	if n := replyingNow(t, srv.URL); n != 0 {
		t.Errorf("%d replies running after a refusal", n)
	}
	if got := send(t, srv.URL, `{"text":"hi"}`); got != http.StatusOK {
		t.Errorf("the next message: status %d", got)
	}
}

func TestBadConnectorsOffIsRefused(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir(), connectors: true}
	_, srv := newBridge(t, f, nil)
	many := `"aa"` + strings.Repeat(`,"aa"`, MaxConnectorsOff)
	for _, body := range []string{`{"text":"hi","connectorsOff":["Slack"]}`, `{"text":"hi","connectorsOff":["a b"]}`, `{"text":"hi","connectorsOff":[""]}`, `{"text":"hi","connectorsOff":[` + many + `]}`} {
		resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%.60s: status %d", body, resp.StatusCode)
		}
	}
	if f.startCount() != 0 {
		t.Error("pi was started for a refused message")
	}
}

// A public conversation is answered by the pi that has nothing of the
// person's, never by the other one; it takes one message, in a
// conversation that has not begun.
func TestAPublicConversationHasItsOwnPi(t *testing.T) {
	own := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "reply-with-tool.jsonl")}
	public := PublicSessions(own.sessions)
	if err := os.Mkdir(public, 0o700); err != nil {
		t.Fatal(err)
	}
	bare := &fakePi{t: t, sessions: public, reply: recordedReply(t, "reply-with-tool.jsonl")}
	unnamed := &fakePi{t: t, sessions: public, reply: recordedReply(t, "reply-with-tool.jsonl")}
	b := New(Config{Start: own.start, StartPublic: bare.start, StartUnnamed: unnamed.start, Sessions: own.sessions, Wait: 5 * time.Second, Log: slog.New(slog.DiscardHandler)})
	srv := httptest.NewServer(b.Handler())
	t.Cleanup(func() { srv.Close(); b.Close() })
	send := func(route, id, body string) int {
		resp := post(t, srv.URL+"/v1/"+route+"/"+id+"/messages", body)
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if got := send("public", convID, `{"text":"hi"}`); got != http.StatusOK || bare.startCount() != 1 || own.startCount() != 0 {
		t.Fatalf("status %d, bare %d, own %d", got, bare.startCount(), own.startCount())
	}
	if got := send("public", convID, `{"text":"again"}`); got != http.StatusConflict {
		t.Errorf("a second message: %d", got)
	}
	const other = "aaaaaaaa-0000-4000-8000-000000000001"
	if got := send("conversations", other, `{"text":"hi"}`); got != http.StatusOK || own.startCount() != 1 {
		t.Fatalf("status %d, own %d", got, own.startCount())
	}
	if got := send("public", other, `{"text":"hi"}`); got != http.StatusConflict {
		t.Errorf("in a conversation of the person's: %d", got)
	}
	for _, body := range []string{`{"text":"/compact"}`, `{"text":"hi","images":["a.png"]}`, `{"text":"hi","model":"m"}`} {
		if got := send("public", "aaaaaaaa-0000-4000-8000-000000000002", body); got != http.StatusBadRequest {
			t.Errorf("%s: %d", body, got)
		}
	}
	if bare.startCount() != 1 || own.startCount() != 1 {
		t.Errorf("bare %d, own %d", bare.startCount(), own.startCount())
	}
	// One that did not mention the app has a pi that may leave it.
	if got := send("public", "aaaaaaaa-0000-4000-8000-000000000003", `{"text":"hi","unnamed":true}`); got != http.StatusOK || unnamed.startCount() != 1 || bare.startCount() != 1 {
		t.Errorf("status %d, unnamed %d, bare %d", got, unnamed.startCount(), bare.startCount())
	}
}

// A public conversation holds others' words: it is not among the person's,
// is read by the pi that has nothing of theirs, and is deleted some days
// after its last use when nobody did before, also by a bridge started since.
func TestAPublicConversationDoesNotStay(t *testing.T) {
	own := &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "reply-with-tool.jsonl")}
	public := PublicSessions(own.sessions)
	if err := os.Mkdir(public, 0o700); err != nil {
		t.Fatal(err)
	}
	bare := &fakePi{t: t, sessions: public, reply: recordedReply(t, "reply-with-tool.jsonl")}
	const hers, old = "aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002"
	now := time.Now()
	bridge := func() (*Bridge, *httptest.Server) {
		b := New(Config{Start: own.start, StartPublic: bare.start, Sessions: own.sessions, Wait: 5 * time.Second, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
		srv := httptest.NewServer(b.Handler())
		t.Cleanup(func() { srv.Close(); b.Close() })
		return b, srv
	}
	do := func(method, url string) (int, string) {
		req, _ := http.NewRequest(method, url, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	b, srv := bridge()
	for _, to := range []string{"public/" + convID, "public/" + old, "conversations/" + hers} {
		resp := post(t, srv.URL+"/v1/"+to+"/messages", `{"text":"hi"}`)
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if _, list := do("GET", srv.URL+"/v1/conversations"); strings.Contains(list, convID) || !strings.Contains(list, hers) {
		t.Errorf("listed %s", list)
	}
	srv.Close()
	b.Close()
	b, srv = bridge()
	if code, _ := do("GET", srv.URL+"/v1/conversations/"+convID); code != http.StatusOK || own.startCount() != 1 || bare.startCount() != 3 {
		t.Errorf("read later: %d, own %d, bare %d", code, own.startCount(), bare.startCount())
	}
	if code, _ := do("DELETE", srv.URL+"/v1/conversations/"+convID); code != http.StatusNoContent {
		t.Errorf("deleted: %d", code)
	}
	files := func() int { m, _ := filepath.Glob(filepath.Join(public, "*")); return len(m) }
	b.Reap()
	if files() != 1 {
		t.Errorf("%d left", files())
	}
	now = now.Add(PublicKept + time.Hour)
	b.Reap()
	if _, saved := sessionFile(own.sessions, hers); files() != 0 || !saved {
		t.Errorf("%d left after %s, her own there: %v", files(), PublicKept, saved)
	}
}

// Without its own pi there are no public conversations.
func TestNoPublicConversationWithoutItsPi(t *testing.T) {
	f := &fakePi{t: t, sessions: t.TempDir()}
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/public/"+convID+"/messages", `{"text":"hi"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || f.startCount() != 0 {
		t.Fatalf("status %d, started %d", resp.StatusCode, f.startCount())
	}
}

// What a public pi is started with leaves it no tool, file or setting of
// the person's.
func TestAPublicPiIsStartedBare(t *testing.T) {
	t.Setenv("TAPAS_UNNAMED", "1")
	dir := t.TempDir()
	script := filepath.Join(dir, "pi")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$PI_CODING_AGENT_DIR\"; echo \"unnamed=$TAPAS_UNNAMED\"; for a; do echo \"$a\"; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := Command{Path: script, Dir: dir, Sessions: "/s", Extensions: []string{"/own.mjs"}, PromptTemplates: []string{"/prompts"}, Skills: []string{"/skills"}, PublicExtension: "/public.mjs", PublicAgentDir: "/agent/public"}
	p, err := c.Public(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(p.Stdout())
	_ = p.Wait()
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	if got[0] != "/agent/public" || got[1] != "unnamed=" {
		t.Errorf("agent folder %q, %q", got[0], got[1])
	}
	p, err = c.Unnamed(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	out, _ = io.ReadAll(p.Stdout())
	_ = p.Wait()
	if again := strings.Split(strings.TrimSpace(string(out)), "\n"); again[1] != "unnamed=1" || !slices.Equal(again[2:], got[2:]) || again[0] != got[0] {
		t.Errorf("for an unnamed message: %q, want %q", again, got)
	}
	for _, want := range []string{"--no-builtin-tools", "--no-mcp", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve", "--system-prompt", "--append-system-prompt", "/public.mjs"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %s in %q", want, got)
		}
	}
	if i := slices.Index(got, "--session-dir"); got[i+1] != "/s/public" {
		t.Errorf("kept in %q", got[i+1])
	}
	if slices.Contains(got, "/own.mjs") || slices.Contains(got, "/prompts") || slices.Contains(got, "/skills") {
		t.Errorf("started with the person's: %q", got)
	}
}

// A conversation pi summed up a part of is not said to be whole.
func TestHistorySaysWhetherItIsWhole(t *testing.T) {
	for name, want := range map[string]bool{"": true, "compactionSummary": false, "branchSummary": false} {
		f := heldPi(t)
		if name != "" {
			f.messages = append([]json.RawMessage{json.RawMessage(`{"role":"` + name + `","summary":"They spoke of pay.","timestamp":1}`)}, f.messages...)
		}
		f.save(convID, "hi")
		_, srv := newBridge(t, f, nil)
		resp, err := http.Get(srv.URL + "/v1/conversations/" + convID)
		if err != nil {
			t.Fatal(err)
		}
		var h History
		err = json.NewDecoder(resp.Body).Decode(&h)
		resp.Body.Close()
		if err != nil || len(h.Messages) == 0 || h.Whole != want {
			t.Errorf("%q: %d messages, whole %v, %v", name, len(h.Messages), h.Whole, err)
		}
	}
}

// The sweep deletes the files pi names in the bridge's own folder, and no
// others: people keep files of their own in their home, and links to them.
func TestTheSweepDeletesOnlyPublicConversations(t *testing.T) {
	const old = "2026-11-28T15-57-47-856Z_aaaaaaaa-0000-4000-8000-000000000001.jsonl"
	others := []string{"thesis.txt", "notes_2026.jsonl", "x_aaaaaaaa-0000-4000-8000-000000000001.jsonl", old + ".bak", "copy " + old, "2026-11-28T15-57-47-856Z_thesis.jsonl"}
	fill := func(dir string) {
		t.Helper()
		for _, n := range append([]string{old}, others...) {
			p := filepath.Join(dir, n)
			if err := errors.Join(os.WriteFile(p, []byte("x"), 0o600), os.Chtimes(p, time.Unix(1, 0), time.Unix(1, 0))); err != nil {
				t.Fatal(err)
			}
		}
	}
	left := func(dir string) int { e, _ := os.ReadDir(dir); return len(e) }
	free := func(string) bool { return false }
	dir := t.TempDir()
	if err := os.Mkdir(PublicSessions(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	fill(PublicSessions(dir))
	if err := sweepPublic(dir, time.Now(), free); err != nil || left(PublicSessions(dir)) != len(others) {
		t.Errorf("%d left of the %d others, %v", left(PublicSessions(dir)), len(others), err)
	}
	dir, home := t.TempDir(), t.TempDir()
	fill(home)
	if err := os.Symlink(home, PublicSessions(dir)); err != nil {
		t.Fatal(err)
	}
	if err := sweepPublic(dir, time.Now(), free); err == nil || left(home) != len(others)+1 {
		t.Errorf("through a link: %d left, %v", left(home), err)
	}
}
