package chatbridge

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// The testdata files are pi 1.4.0's output in RPC mode, recorded in a pi
// app's pod with the model behind the agent helper (spike #26):
//
//   - reply-with-tool.jsonl: one prompt whose reply wrote a file and ran
//     commands (four tool calls in three model calls, the first with two),
//     then get_messages and get_state.
//   - stopped-reply.jsonl: a prompt stopped with abort, a second prompt,
//     and a third refused because the second was still streaming.
//   - reopen.jsonl: the stopped conversation reopened in a new process
//     (get_state, get_messages), then an unknown command and a line that
//     is not JSON.

// systemPromptText is in pi's system prompt and in no reply.
const systemPromptText = "You are an expert coding assistant"

func lines(t *testing.T, name string) [][]byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for l := range bytes.SplitSeq(b, []byte("\n")) {
		if len(l) > 0 {
			out = append(out, l)
		}
	}
	return out
}

// reply translates lines up to the first agent_settled and returns the
// chunks and the lines left.
func reply(t *testing.T, tr *Translator, in [][]byte) ([]Chunk, [][]byte) {
	t.Helper()
	var out []Chunk
	for i, l := range in {
		out = append(out, tr.Event(l)...)
		if tr.Done() {
			return out, in[i+1:]
		}
	}
	t.Fatal("no agent_settled in the lines")
	return nil, nil
}

// chunkFields are the fields each chunk type may and must have in the AI
// SDK's UI message stream (ai 7, uiMessageChunkSchema), for the types the
// bridge sends.
var chunkFields = map[string]struct{ required, optional []string }{
	"start":                 {nil, []string{"messageId", "messageMetadata"}},
	"start-step":            {},
	"finish-step":           {},
	"text-start":            {[]string{"id"}, nil},
	"text-delta":            {[]string{"id", "delta"}, nil},
	"text-end":              {[]string{"id"}, nil},
	"reasoning-start":       {[]string{"id"}, nil},
	"reasoning-delta":       {[]string{"id", "delta"}, nil},
	"reasoning-end":         {[]string{"id"}, nil},
	"tool-input-start":      {[]string{"toolCallId", "toolName"}, []string{"dynamic"}},
	"tool-input-delta":      {[]string{"toolCallId", "inputTextDelta"}, nil},
	"tool-input-available":  {[]string{"toolCallId", "toolName", "input"}, []string{"dynamic", "title"}},
	"tool-output-available": {[]string{"toolCallId", "output"}, []string{"dynamic", "toolMetadata", "preliminary"}},
	"tool-output-error":     {[]string{"toolCallId", "errorText"}, []string{"dynamic", "toolMetadata"}},
	"error":                 {[]string{"errorText"}, nil},
	"finish":                {nil, []string{"finishReason", "messageMetadata"}},
	"message-metadata":      {[]string{"messageMetadata"}, nil},
	NoAnswerPart:            {[]string{"data"}, nil},
}

// checkStream fails t unless chunks are one valid reply: start first and
// finish last, every chunk of a known type with the fields it needs, every
// part opened before it is written to and closed before the finish, every
// tool's input before its output (one, after any preliminary ones), and
// part ids never reused.
func checkStream(t *testing.T, chunks []Chunk) {
	t.Helper()
	if len(chunks) < 2 || chunks[0]["type"] != "start" || chunks[len(chunks)-1]["type"] != "finish" {
		t.Fatalf("the stream must open with start and end with finish: %v ... %v", chunks[0], chunks[len(chunks)-1])
	}
	open := map[string]string{}
	used := map[string]bool{}
	inputs := map[string]bool{}
	outputs := map[string]bool{}
	for i, c := range chunks {
		typ, _ := c["type"].(string)
		f, ok := chunkFields[typ]
		if !ok {
			t.Fatalf("chunk %d: unknown type %q", i, typ)
		}
		for _, k := range f.required {
			if _, ok := c[k]; !ok {
				t.Fatalf("chunk %d (%s) has no %s: %v", i, typ, k, c)
			}
		}
		for k := range c {
			if k != "type" && !slices.Contains(f.required, k) && !slices.Contains(f.optional, k) {
				t.Fatalf("chunk %d (%s) has field %s the stream does not define", i, typ, k)
			}
		}
		if (typ == "start" || typ == "finish") && i != 0 && i != len(chunks)-1 {
			t.Fatalf("chunk %d: %s in the middle of the stream", i, typ)
		}
		id, _ := c["id"].(string)
		tool, _ := c["toolCallId"].(string)
		switch typ {
		case "text-start", "reasoning-start":
			if used[id] {
				t.Fatalf("chunk %d: part id %s used twice", i, id)
			}
			used[id], open[id] = true, strings.TrimSuffix(typ, "-start")
		case "text-delta", "reasoning-delta", "text-end", "reasoning-end":
			kind := strings.TrimSuffix(strings.TrimSuffix(typ, "-delta"), "-end")
			if open[id] != kind {
				t.Fatalf("chunk %d: %s for part %s, which is not an open %s part", i, typ, id, kind)
			}
			if strings.HasSuffix(typ, "-end") {
				delete(open, id)
			}
		case "tool-input-start":
			if used[tool] {
				t.Fatalf("chunk %d: tool call id %s used twice", i, tool)
			}
			used[tool] = true
		case "tool-input-delta":
			if !used[tool] || inputs[tool] {
				t.Fatalf("chunk %d: input delta for tool call %s, not started or already complete", i, tool)
			}
		case "tool-input-available":
			used[tool], inputs[tool] = true, true
		case "tool-output-available", "tool-output-error":
			if !inputs[tool] || outputs[tool] {
				t.Fatalf("chunk %d: output for tool call %s without its input, or twice", i, tool)
			}
			// A preliminary output is followed by the call's own.
			if c["preliminary"] == true {
				continue
			}
			outputs[tool] = true
		}
	}
	if len(open) > 0 {
		t.Fatalf("parts never closed: %v", open)
	}
}

func encode(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func ofType(chunks []Chunk, typ string) []Chunk {
	var out []Chunk
	for _, c := range chunks {
		if c["type"] == typ {
			out = append(out, c)
		}
	}
	return out
}

func deltas(chunks []Chunk, typ string) string {
	var b strings.Builder
	for _, c := range ofType(chunks, typ) {
		b.WriteString(c["delta"].(string))
	}
	return b.String()
}

func TestReplyWithToolCalls(t *testing.T) {
	in := lines(t, "reply-with-tool.jsonl")
	chunks, _ := reply(t, NewTranslator("r1"), in)
	checkStream(t, chunks)

	if got := chunks[0]["messageId"]; got != "r1" {
		t.Errorf("start names message %v, want r1", got)
	}
	text := deltas(chunks, "text-delta")
	if !strings.Contains(text, "It printed `hello`") || !strings.HasPrefix(text, "I'll write the file") {
		t.Errorf("the reply's text is not all there: %q", text)
	}
	if !strings.Contains(deltas(chunks, "reasoning-delta"), "The user wants me to write a file hello.py") {
		t.Error("the reasoning is missing")
	}
	if got := len(ofType(chunks, "start-step")); got != 4 {
		t.Errorf("%d steps, want 4 (one per model call)", got)
	}
	if got := len(ofType(chunks, "finish-step")); got != 4 {
		t.Errorf("%d finished steps, want 4", got)
	}

	outs := ofType(chunks, "tool-output-available")
	if len(outs) != 4 {
		t.Fatalf("%d tool outputs, want 4", len(outs))
	}
	if got := encode(t, outs[len(outs)-1]["output"]); got != `{"content":[{"type":"text","text":"hello\n"}]}` {
		t.Errorf("the last tool call's output is %s", got)
	}
	for _, c := range append(ofType(chunks, "tool-input-start"), ofType(chunks, "tool-input-available")...) {
		if c["dynamic"] != true {
			t.Errorf("tool chunk without dynamic: %v", c)
		}
	}
	finish := chunks[len(chunks)-1]
	if finish["finishReason"] != "stop" {
		t.Errorf("finish reason %v, want stop", finish["finishReason"])
	}
	// The four model calls' totals from the recording.
	if got := finish["messageMetadata"].(Metadata).Usage; got.Total != 5931+6243+6389+6467 || got.Input == 0 || got.Output == 0 {
		t.Errorf("usage %+v", got)
	}
	if strings.Contains(encode(t, chunks), "cost") {
		t.Error("the stream carries a cost, which pi does not know behind the helper")
	}
}

func TestTwoToolCallsInOneMessage(t *testing.T) {
	chunks, _ := reply(t, NewTranslator("r1"), lines(t, "reply-with-tool.jsonl"))
	// The first model call asked for write and bash together; both inputs
	// are complete before either runs.
	var order []string
	for _, c := range chunks {
		switch c["type"] {
		case "tool-input-available", "tool-output-available":
			order = append(order, c["type"].(string)+" "+c["toolCallId"].(string))
		}
	}
	want := []string{
		"tool-input-available r1-1-write_0", "tool-input-available r1-1-bash_1",
		"tool-output-available r1-1-bash_1", "tool-output-available r1-1-write_0",
	}
	if !slices.Equal(order[:4], want) {
		t.Errorf("first message's tool calls:\n got %v\nwant %v", order[:4], want)
	}
}

func TestTextEndingAfterAToolCallStarts(t *testing.T) {
	chunks, _ := reply(t, NewTranslator("r1"), lines(t, "reply-with-tool.jsonl"))
	// Pi sends text_end and thinking_end after the tool call deltas of the
	// same message: the parts stay open, by content index, until then.
	at := func(typ, id string) int {
		return slices.IndexFunc(chunks, func(c Chunk) bool {
			return c["type"] == typ && (c["id"] == id || c["toolCallId"] == id)
		})
	}
	toolStart, textEnd := at("tool-input-start", "r1-1-write_0"), at("text-end", "r1-1-text1")
	if toolStart < 0 || textEnd < 0 || textEnd < toolStart {
		t.Fatalf("want the first text part to end after the first tool call starts: tool start at %d, text end at %d", toolStart, textEnd)
	}
	if d := at("text-delta", "r1-1-text1"); d > toolStart {
		t.Errorf("text delta after the tool call started, at %d", d)
	}
}

func TestFailedToolCall(t *testing.T) {
	in := lines(t, "reply-with-tool.jsonl")
	// The recording has no failed tool call: mark bash_1's result as an
	// error, as pi does for a command that failed.
	for i, l := range in {
		if bytes.Contains(l, []byte(`"type":"tool_execution_end","toolCallId":"bash_1"`)) {
			in[i] = bytes.Replace(l, []byte(`"isError":false`), []byte(`"isError":true`), 1)
		}
	}
	chunks, _ := reply(t, NewTranslator("r1"), in)
	checkStream(t, chunks)
	errs := ofType(chunks, "tool-output-error")
	if len(errs) != 1 || errs[0]["toolCallId"] != "r1-1-bash_1" || errs[0]["errorText"] != "(no output)" || errs[0]["dynamic"] != true {
		t.Fatalf("tool errors: %v", errs)
	}
	if got := len(ofType(chunks, "tool-output-available")); got != 3 {
		t.Errorf("%d tool outputs besides the error, want 3", got)
	}
}

func TestStoppedReply(t *testing.T) {
	chunks, rest := reply(t, NewTranslator("r1"), lines(t, "stopped-reply.jsonl"))
	checkStream(t, chunks)
	if got := chunks[len(chunks)-1]["finishReason"]; got != "interrupted" {
		t.Errorf("a stopped reply finishes with %v, want interrupted", got)
	}
	if text := deltas(chunks, "text-delta"); !strings.Contains(text, "Tapas") {
		t.Errorf("the text before the stop is missing: %q", text)
	}

	// The next prompt in the same process is a reply of its own.
	next, _ := reply(t, NewTranslator("r2"), rest)
	checkStream(t, next)
	if got := deltas(next, "text-delta"); got != "ready" {
		t.Errorf("second reply %q, want ready", got)
	}
	if got := next[len(next)-1]["finishReason"]; got != "stop" {
		t.Errorf("second reply finishes with %v", got)
	}
}

func TestStreamIsSmallAndHasNoSystemPrompt(t *testing.T) {
	for _, name := range []string{"reply-with-tool.jsonl", "stopped-reply.jsonl"} {
		in := lines(t, name)
		chunks, _ := reply(t, NewTranslator("r1"), in)
		out := encode(t, chunks)
		if strings.Contains(out, systemPromptText) {
			t.Errorf("%s: the stream carries the system prompt", name)
		}
		if raw := len(bytes.Join(in, nil)); len(out)*5 > raw {
			t.Errorf("%s: %d bytes of chunks for %d bytes of pi output; the usage blocks are not dropped", name, len(out), raw)
		}
	}
}

func TestFailEndsAnUnfinishedReply(t *testing.T) {
	in := lines(t, "reply-with-tool.jsonl")
	tr := NewTranslator("r1")
	var chunks []Chunk
	// Up to the middle of the first message's text.
	for _, l := range in[:200] {
		chunks = append(chunks, tr.Event(l)...)
	}
	chunks = append(chunks, tr.Fail("pi stopped")...)
	checkStream(t, chunks)
	if errs := ofType(chunks, "error"); len(errs) != 1 || errs[0]["errorText"] != "pi stopped" {
		t.Errorf("errors: %v", errs)
	}
	if tr.Fail("again") != nil || tr.Event(in[200]) != nil {
		t.Error("a finished reply gave more chunks")
	}
}

func TestModelErrorIsAnErrorChunk(t *testing.T) {
	tr := NewTranslator("r1")
	var chunks []Chunk
	for _, l := range []string{
		`{"type":"agent_start"}`,
		`{"type":"turn_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"402 Payment Required"}}`,
		`{"type":"turn_end","message":{"role":"assistant"}}`,
		`{"type":"agent_settled","aborted":false}`,
	} {
		chunks = append(chunks, tr.Event([]byte(l))...)
	}
	checkStream(t, chunks)
	if errs := ofType(chunks, "error"); len(errs) != 1 || errs[0]["errorText"] != "402 Payment Required" {
		t.Errorf("errors: %v", errs)
	}
	if got := chunks[len(chunks)-1]["finishReason"]; got != "error" {
		t.Errorf("finish reason %v", got)
	}
}

// getMessages is the messages of the get_messages answer in a recording.
func getMessages(t *testing.T, name string) []json.RawMessage {
	t.Helper()
	for _, l := range lines(t, name) {
		var r struct {
			Command string `json:"command"`
			Data    struct {
				Messages []json.RawMessage `json:"messages"`
			} `json:"data"`
		}
		if json.Unmarshal(l, &r) == nil && r.Command == "get_messages" {
			return r.Data.Messages
		}
	}
	t.Fatalf("%s has no get_messages answer", name)
	return nil
}

func TestHistoryOfAReopenedConversation(t *testing.T) {
	msgs := Messages(getMessages(t, "reopen.jsonl"))
	var roles []string
	for _, m := range msgs {
		roles = append(roles, m.Role)
	}
	if !slices.Equal(roles, []string{"user", "assistant", "user", "assistant"}) {
		t.Fatalf("roles %v: the system prompt must be left out", roles)
	}
	if strings.Contains(encode(t, msgs), systemPromptText) {
		t.Error("the history carries the system prompt")
	}
	if got := msgs[0].Parts; len(got) != 1 || got[0]["text"] != "Write a 600 word essay about tapas, the Spanish food. Do not use tools." {
		t.Errorf("first message %v", got)
	}
	last := msgs[3]
	var text string
	for _, p := range last.Parts {
		if p["type"] == "text" {
			text += p["text"].(string)
		}
	}
	if text != "ready" {
		t.Errorf("last reply %q", text)
	}
	if last.Metadata == nil || last.Metadata.Usage.Total == 0 {
		t.Errorf("last reply has no token counts: %+v", last.Metadata)
	}
	if last.Metadata.Model != "moonshotai/kimi-k3" {
		t.Errorf("last reply's model %q", last.Metadata.Model)
	}
}

func TestHistoryWithToolCalls(t *testing.T) {
	msgs := Messages(getMessages(t, "reply-with-tool.jsonl"))
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Fatalf("want the prompt and one reply, got %d messages", len(msgs))
	}
	var steps, tools, done int
	ids := map[string]bool{}
	for _, p := range msgs[1].Parts {
		switch p["type"] {
		case "step-start":
			steps++
		case "dynamic-tool":
			tools++
			id := p["toolCallId"].(string)
			if ids[id] {
				t.Errorf("tool call id %s twice", id)
			}
			ids[id] = true
			if p["state"] == "output-available" {
				done++
			}
		}
	}
	if steps != 4 || tools != 4 || done != 4 {
		t.Errorf("%d steps, %d tool calls, %d with output: want 4 of each", steps, tools, done)
	}
	// The same output as the stream's for the same call.
	streamed, _ := reply(t, NewTranslator("x"), lines(t, "reply-with-tool.jsonl"))
	outs := ofType(streamed, "tool-output-available")
	var last Part
	for _, p := range msgs[1].Parts {
		if p["type"] == "dynamic-tool" {
			last = p
		}
	}
	if encode(t, last["output"]) != encode(t, outs[len(outs)-1]["output"]) {
		t.Errorf("history output %s, stream output %s", encode(t, last["output"]), encode(t, outs[len(outs)-1]["output"]))
	}
}

func TestHistoryWithAFailedToolCall(t *testing.T) {
	msgs := Messages([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"run it"}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"bash_0","name":"bash","arguments":{"command":"false"}}],"stopReason":"toolUse"}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"bash_0","toolName":"bash","content":[{"type":"text","text":"exit status 1"}],"isError":true}`),
		json.RawMessage(`{"role":"custom","content":"an extension's note"}`),
	})
	if len(msgs) != 2 {
		t.Fatalf("%d messages, want 2: a role it does not know is left out", len(msgs))
	}
	if msgs[0].Parts[0]["text"] != "run it" {
		t.Errorf("a message whose content is a string: %v", msgs[0].Parts)
	}
	p := msgs[1].Parts[1]
	if p["state"] != "output-error" || p["errorText"] != "exit status 1" {
		t.Errorf("failed tool call %v", p)
	}
}

// tapasResult replaces bash_1's result in the recorded reply with a result
// of the Tapas MCP tool notion__create, as pi's MCP adapter gives it: the
// server's whole result in structuredContent, its name in details.
func tapasResult(t *testing.T, server, structured string, isError bool) [][]byte {
	t.Helper()
	in := lines(t, "reply-with-tool.jsonl")
	ev := `{"type":"tool_execution_end","toolCallId":"bash_1","toolName":"mcp__` + server + `__notion__create",` +
		`"result":{"content":[{"type":"text","text":"shown to the model"}],"details":{"server":"` + server + `","tool":"notion__create"},` +
		`"structuredContent":{"content":[{"type":"text","text":"shown to the model"}],"structuredContent":` + structured + `}},` +
		`"isError":` + map[bool]string{true: "true", false: "false"}[isError] + `}`
	for i, l := range in {
		if bytes.Contains(l, []byte(`"type":"tool_execution_end","toolCallId":"bash_1"`)) {
			in[i] = []byte(ev)
			return in
		}
	}
	t.Fatal("no result of bash_1 in the recording")
	return nil
}

const (
	heldPlan   = `{"planId":"p-1","state":"awaiting_approval","approveUrl":"https://tapas.example.org/approvals/p-1"}`
	policyDeny = `{"outcome":"denied_policy","message":"Not allowed by the platform's policy: No duplicates."}`
)

func outputOf(t *testing.T, chunks []Chunk, typ string) Chunk {
	t.Helper()
	for _, c := range ofType(chunks, typ) {
		if c["toolCallId"] == "r1-1-bash_1" {
			return c
		}
	}
	t.Fatalf("no %s for bash_1", typ)
	return nil
}

func TestAPlanWaitingForApprovalIsMarked(t *testing.T) {
	chunks, _ := reply(t, NewTranslator("r1"), tapasResult(t, TapasServer, heldPlan, false))
	checkStream(t, chunks)
	c := outputOf(t, chunks, "tool-output-available")
	want := `{"tapas":{"approveUrl":"https://tapas.example.org/approvals/p-1","kind":"approval","planId":"p-1"}}`
	if got := encode(t, c["toolMetadata"]); got != want {
		t.Fatalf("toolMetadata %s, want %s", got, want)
	}
	// The model's text is still the output.
	if !strings.Contains(encode(t, c["output"]), "shown to the model") {
		t.Errorf("output %v", c["output"])
	}
}

func TestAPolicyDenialIsMarked(t *testing.T) {
	chunks, _ := reply(t, NewTranslator("r1"), tapasResult(t, TapasServer, policyDeny, true))
	checkStream(t, chunks)
	c := outputOf(t, chunks, "tool-output-error")
	want := `{"tapas":{"kind":"denied","message":"Not allowed by the platform's policy: No duplicates."}}`
	if got := encode(t, c["toolMetadata"]); got != want {
		t.Fatalf("toolMetadata %s, want %s", got, want)
	}
}

func TestOnlyTapasMarksCount(t *testing.T) {
	cases := []struct {
		name, server, structured string
		isError                  bool
		typ                      string
	}{
		{"another server's plan", "elsewhere", heldPlan, false, "tool-output-available"},
		{"a plan that failed", TapasServer, heldPlan, true, "tool-output-error"},
		{"a denial that did not fail", TapasServer, policyDeny, false, "tool-output-available"},
		{"a connector's own result", TapasServer, `{"results":[{"id":"page"}]}`, false, "tool-output-available"},
		{"no structured content", TapasServer, `null`, false, "tool-output-available"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunks, _ := reply(t, NewTranslator("r1"), tapasResult(t, tc.server, tc.structured, tc.isError))
			if c := outputOf(t, chunks, tc.typ); c["toolMetadata"] != nil {
				t.Fatalf("marked: %v", c["toolMetadata"])
			}
		})
	}
	// Bash's results have no mark.
	chunks, _ := reply(t, NewTranslator("r1"), lines(t, "reply-with-tool.jsonl"))
	for _, c := range ofType(chunks, "tool-output-available") {
		if c["toolMetadata"] != nil {
			t.Errorf("bash result marked: %v", c)
		}
	}
}

// A Tapas call held open for approval tells of its plan while it runs (a
// progress notification, pi's tool_execution_update). The browser gets the
// plan once, as a preliminary output, and the call's own result keeps the
// mark: it is what the approved call answered, with none of its own.
func TestAHeldCallShowsItsPlanWhileItWaits(t *testing.T) {
	update := func(text string) []byte {
		b, _ := json.Marshal(map[string]any{
			"type": "tool_execution_update", "toolCallId": "bash_1", "toolName": "mcp__tapas__notion__create",
			"partialResult": map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "details": map[string]string{"server": "tapas", "tool": "notion__create"}},
		})
		return b
	}
	for _, tc := range []struct {
		name    string
		isError bool
		typ     string
	}{
		{"approved", false, "tool-output-available"},
		{"declined", true, "tool-output-error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var in [][]byte
			for _, l := range tapasResult(t, TapasServer, `{"id":"page"}`, tc.isError) {
				if bytes.Contains(l, []byte(`"type":"tool_execution_end","toolCallId":"bash_1"`)) {
					// Other progress first, then the plan, said again while it waits.
					in = append(in, update("Progress 1/3"), update(heldPlan), update(heldPlan))
				}
				in = append(in, l)
			}
			chunks, _ := reply(t, NewTranslator("r1"), in)
			checkStream(t, chunks)
			want := `{"tapas":{"approveUrl":"https://tapas.example.org/approvals/p-1","held":true,"kind":"approval","planId":"p-1"}}`
			var early, last Chunk
			n := 0
			for _, c := range chunks {
				if c["toolCallId"] != "r1-1-bash_1" || c["type"] != "tool-output-available" && c["type"] != "tool-output-error" {
					continue
				}
				if c["preliminary"] == true {
					early = c
					n++
					continue
				}
				if early == nil {
					t.Fatal("the result came before the plan")
				}
				last = c
			}
			if n != 1 || encode(t, early["toolMetadata"]) != want {
				t.Fatalf("%d preliminary outputs, toolMetadata %s", n, encode(t, early["toolMetadata"]))
			}
			if last == nil || last["type"] != tc.typ || encode(t, last["toolMetadata"]) != want {
				t.Fatalf("result %v", last)
			}
		})
	}
	// Another server's progress claims no plan.
	var in [][]byte
	for _, l := range tapasResult(t, "elsewhere", `{"id":"page"}`, false) {
		if bytes.Contains(l, []byte(`"type":"tool_execution_end","toolCallId":"bash_1"`)) {
			in = append(in, bytes.ReplaceAll(update(heldPlan), []byte("tapas"), []byte("elsewhere")))
		}
		in = append(in, l)
	}
	chunks, _ := reply(t, NewTranslator("r1"), in)
	for _, c := range ofType(chunks, "tool-output-available") {
		if c["preliminary"] != nil || c["toolMetadata"] != nil {
			t.Fatalf("marked: %v", c)
		}
	}
}

// A saved result of a call that was held has the plan in its details
// (chat-results.mjs), whatever the decision made of the call.
func TestHistoryKeepsTheMarkOfAHeldCall(t *testing.T) {
	msgs := Messages([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"make two pages"}`),
		json.RawMessage(`{"role":"assistant","content":[` +
			`{"type":"toolCall","id":"c1","name":"mcp__tapas__notion__create","arguments":{}},` +
			`{"type":"toolCall","id":"c2","name":"mcp__tapas__notion__create","arguments":{}}],"stopReason":"toolUse"}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"c1","toolName":"mcp__tapas__notion__create","content":[{"type":"text","text":"made"}],` +
			`"details":{"server":"tapas","tool":"notion__create","structuredContent":{"planId":"p-1","state":"held"}},"isError":false}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"c2","toolName":"mcp__tapas__notion__create","content":[{"type":"text","text":"declined"}],` +
			`"details":{"server":"tapas","tool":"notion__create","structuredContent":{"planId":"p-2","state":"held"}},"isError":true}`),
	})
	parts := msgs[1].Parts
	if got := encode(t, parts[1]["toolMetadata"]); got != `{"tapas":{"held":true,"kind":"approval","planId":"p-1"}}` || parts[1]["state"] != "output-available" {
		t.Errorf("approved %s, %v", got, parts[1]["state"])
	}
	if got := encode(t, parts[2]["toolMetadata"]); got != `{"tapas":{"held":true,"kind":"approval","planId":"p-2"}}` || parts[2]["state"] != "output-error" {
		t.Errorf("declined %s, %v", got, parts[2]["state"])
	}
}

func TestHistoryKeepsMarksFromDetails(t *testing.T) {
	msgs := Messages([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"make a page, then copy one"}`),
		json.RawMessage(`{"role":"assistant","content":[` +
			`{"type":"toolCall","id":"c1","name":"mcp__tapas__notion__create","arguments":{}},` +
			`{"type":"toolCall","id":"c2","name":"mcp__tapas__notion__duplicate","arguments":{}},` +
			`{"type":"toolCall","id":"c3","name":"mcp__tapas__notion__search","arguments":{}}],"stopReason":"toolUse"}`),
		// What chat-results.mjs saves: the mark in the details.
		json.RawMessage(`{"role":"toolResult","toolCallId":"c1","toolName":"mcp__tapas__notion__create","content":[{"type":"text","text":"held"}],` +
			`"details":{"server":"tapas","tool":"notion__create","structuredContent":` + heldPlan + `},"isError":false}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"c2","toolName":"mcp__tapas__notion__duplicate","content":[{"type":"text","text":"denied"}],` +
			`"details":{"server":"tapas","tool":"notion__duplicate","structuredContent":` + policyDeny + `},"isError":true}`),
		// Saved without the extension: no mark to read.
		json.RawMessage(`{"role":"toolResult","toolCallId":"c3","toolName":"mcp__tapas__notion__search","content":[{"type":"text","text":"hits"}],` +
			`"details":{"server":"tapas","tool":"notion__search"},"isError":false}`),
	})
	parts := msgs[1].Parts
	if got := encode(t, parts[1]["toolMetadata"]); got != `{"tapas":{"approveUrl":"https://tapas.example.org/approvals/p-1","kind":"approval","planId":"p-1"}}` {
		t.Errorf("held plan %s", got)
	}
	if got := encode(t, parts[2]["toolMetadata"]); got != `{"tapas":{"kind":"denied","message":"Not allowed by the platform's policy: No duplicates."}}` {
		t.Errorf("denial %s", got)
	}
	if parts[3]["toolMetadata"] != nil {
		t.Errorf("search marked: %v", parts[3])
	}
}

func TestPiLoadsTheExtensions(t *testing.T) {
	c := Command{Path: "pi", Sessions: "/s", Extensions: []string{"/opt/javo/agents/chat-results.mjs"}, PromptTemplates: []string{"/opt/javo/agents/chat-prompts"}, Skills: []string{"/opt/javo/skills"}}
	want := []string{"--mode", "rpc", "--session-dir", "/s", "--session-id", "c1", "--extension", "/opt/javo/agents/chat-results.mjs", "--prompt-template", "/opt/javo/agents/chat-prompts", "--skill", "/opt/javo/skills"}
	if got := c.args("c1"); !slices.Equal(got, want) {
		t.Fatalf("args %q, want %q", got, want)
	}
}

// A reply names the model that answers once, as it starts, and again with
// its finish.
func TestReplyNamesItsModel(t *testing.T) {
	chunks, _ := reply(t, NewTranslator("r1"), lines(t, "reply-with-tool.jsonl"))
	named := ofType(chunks, "message-metadata")
	if len(named) != 1 || encode(t, named[0]["messageMetadata"]) != `{"model":"moonshotai/kimi-k3"}` {
		t.Fatalf("message-metadata chunks %v", named)
	}
	if got := chunks[len(chunks)-1]["messageMetadata"].(Metadata).Model; got != "moonshotai/kimi-k3" {
		t.Errorf("the finish names model %q", got)
	}
}

// Three replies seen on a live install that ended with no answer, and
// nothing in the chat to say so, as pi 1.4.0 sends them: a model given room
// for 1 token of answer (it stopped on length with nothing written), a
// reasoning model that ended its turn having only thought, and one that
// thought, then ended with finish_reason tool_calls but sent no call
// (openteams-ai/powershift#21): pi has no call to run, so the run ends there.
var noAnswerReplies = map[string][]string{
	"length": {
		`{"type":"agent_start"}`,
		`{"type":"turn_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[],"model":"vendor/model","stopReason":"stop"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[],"model":"vendor/model","stopReason":"length","usage":{"input":123506,"output":1,"totalTokens":123507}}}`,
		`{"type":"turn_end","message":{"role":"assistant","content":[],"stopReason":"length"},"toolResults":[]}`,
		`{"type":"agent_end","messages":[]}`,
		`{"type":"agent_settled","aborted":false}`,
	},
	"thinking only": {
		`{"type":"agent_start"}`,
		`{"type":"turn_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[],"model":"vendor/model","stopReason":"stop"}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"thinking_start","contentIndex":0}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"The person wants the report. I should write it."}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"thinking_end","contentIndex":0}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"The person wants the report. I should write it."}],"model":"vendor/model","stopReason":"stop","usage":{"input":40000,"output":12,"totalTokens":40012}}}`,
		`{"type":"turn_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"The person wants the report. I should write it."}],"stopReason":"stop"},"toolResults":[]}`,
		`{"type":"agent_end","messages":[]}`,
		`{"type":"agent_settled","aborted":false}`,
	},
	"tool call never sent": {
		`{"type":"agent_start"}`,
		`{"type":"turn_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[],"model":"vendor/model","stopReason":"stop"}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"thinking_start","contentIndex":0}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"I'm going to check the gtm channel around December 10."}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"thinking_end","contentIndex":0}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"I'm going to check the gtm channel around December 10."}],"model":"vendor/model","stopReason":"toolUse","usage":{"input":52000,"output":40,"totalTokens":52040}}}`,
		`{"type":"turn_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"I'm going to check the gtm channel around December 10."}],"stopReason":"toolUse"},"toolResults":[]}`,
		`{"type":"agent_end","messages":[]}`,
		`{"type":"agent_settled","aborted":false}`,
	},
}

func translate(t *testing.T, in []string) []Chunk {
	t.Helper()
	tr := NewTranslator("r1")
	var chunks []Chunk
	for _, l := range in {
		chunks = append(chunks, tr.Event([]byte(l))...)
	}
	checkStream(t, chunks)
	return chunks
}

// noteOfReply is the note of the reply's no-answer part, or "".
func noteOfReply(t *testing.T, parts []map[string]any) string {
	t.Helper()
	var notes []string
	for _, p := range parts {
		if p["type"] != NoAnswerPart {
			continue
		}
		d, _ := p["data"].(map[string]any)
		n, _ := d["note"].(string)
		notes = append(notes, n)
	}
	if len(notes) > 1 {
		t.Fatalf("%d no-answer notes", len(notes))
	}
	if len(notes) == 0 {
		return ""
	}
	if notes[0] == "" {
		t.Fatal("a no-answer part with no note")
	}
	return notes[0]
}

func chunkParts(chunks []Chunk) []map[string]any {
	var out []map[string]any
	for _, c := range chunks {
		out = append(out, c)
	}
	return out
}

// A reply that ends with no answer says so before its finish, with what to
// do: one cut off on length or that only thought also says a long chat can
// be compacted; one whose tool call never came says to let it go on. Each
// says its own.
func TestAReplyWithNoAnswerSaysSo(t *testing.T) {
	notes := map[string]string{}
	for name, in := range noAnswerReplies {
		t.Run(name, func(t *testing.T) {
			chunks := translate(t, in)
			note := noteOfReply(t, chunkParts(chunks))
			if note == "" || !strings.Contains(note, "again") {
				t.Fatalf("note %q", note)
			}
			if want := name != "tool call never sent"; strings.Contains(note, "/compact") != want {
				t.Errorf("note %q: mentions /compact %v, want %v", note, !want, want)
			}
			if name == "tool call never sent" && !strings.Contains(note, "go on") {
				t.Errorf("note %q does not say to let it go on", note)
			}
			if chunks[len(chunks)-2]["type"] != NoAnswerPart {
				t.Errorf("the note is not just before the finish: %v", chunks[len(chunks)-2])
			}
			notes[name] = note
		})
	}
	seen := map[string]string{}
	for name, n := range notes {
		if other, ok := seen[n]; ok {
			t.Errorf("%s and %s both say %q", name, other, n)
		}
		seen[n] = name
	}
}

// A reply that answered, one the person stopped and one that failed say
// nothing more; nor does a reply whose answer came in a text block after
// its thinking.
func TestAReplyWithAnAnswerHasNoNote(t *testing.T) {
	answered := []string{
		`{"type":"agent_start"}`,
		`{"type":"turn_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"Here it is."}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"ok"},{"type":"text","text":"Here it is."}],"stopReason":"stop"}}`,
		`{"type":"turn_end"}`,
		`{"type":"agent_settled","aborted":false}`,
	}
	stopped := []string{
		`{"type":"agent_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hm"}],"stopReason":"aborted"}}`,
		`{"type":"agent_settled","aborted":true}`,
	}
	failed := []string{
		`{"type":"agent_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"402 Payment Required"}}`,
		`{"type":"agent_settled","aborted":false}`,
	}
	// A run that ends on a call pi made (a tool that ends the run) ended
	// for that call, not for want of one.
	onACall := []string{
		`{"type":"agent_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"read","arguments":{"path":"a"}}],"stopReason":"toolUse"}}`,
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"read"}`,
		`{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","result":{"content":[{"type":"text","text":"x"}]}}`,
		`{"type":"agent_settled","aborted":false}`,
	}
	for name, in := range map[string][]string{"answered": answered, "stopped": stopped, "failed": failed, "on a call": onACall} {
		if note := noteOfReply(t, chunkParts(translate(t, in))); note != "" {
			t.Errorf("%s: note %q", name, note)
		}
	}
}

// piMessages are the messages of a reply's lines, as get_messages gives
// them back: the person's prompt, then each message_end's message.
func piMessages(t *testing.T, prompt string, in []string) []json.RawMessage {
	t.Helper()
	out := []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":` + encode(t, prompt) + `}]}`)}
	for _, l := range in {
		var e struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "message_end" {
			out = append(out, e.Message)
		}
	}
	return out
}

// A saved conversation shows the same note on a reply that ended with no
// answer, when it is read back, and none on the others.
func TestHistoryKeepsTheNoAnswerNote(t *testing.T) {
	for name, in := range noAnswerReplies {
		t.Run(name, func(t *testing.T) {
			var pi []json.RawMessage
			pi = append(pi, piMessages(t, "Write the report.", in)...)
			// A later reply that answered: only the first has the note.
			pi = append(pi, json.RawMessage(`{"role":"user","content":"Again."}`),
				json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"Here it is."}],"stopReason":"stop"}`))
			msgs := Messages(pi)
			if len(msgs) != 4 {
				t.Fatalf("messages %v", msgs)
			}
			var live []map[string]any
			for _, c := range translate(t, in) {
				if c["type"] == NoAnswerPart {
					live = append(live, c)
				}
			}
			parts := func(m Message) []map[string]any {
				var out []map[string]any
				for _, p := range m.Parts {
					out = append(out, p)
				}
				return out
			}
			if got, want := noteOfReply(t, parts(msgs[1])), noteOfReply(t, live); got == "" || got != want {
				t.Errorf("read back %q, streamed %q", got, want)
			}
			if p := msgs[1].Parts[len(msgs[1].Parts)-1]; p["type"] != NoAnswerPart {
				t.Errorf("the note is not the reply's last part: %v", msgs[1].Parts)
			}
			if note := noteOfReply(t, parts(msgs[3])); note != "" {
				t.Errorf("the answered reply has a note: %q", note)
			}
		})
	}
	// The last model call decides: a reply that said something, called a
	// tool, then only thought, still has no answer.
	msgs := Messages([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"Write the report."}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"Reading the data."},{"type":"toolCall","id":"c1","name":"read","arguments":{}}],"stopReason":"toolUse"}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"c1","toolName":"read","content":[{"type":"text","text":"rows"}]}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"thinking","thinking":"Now write it."},{"type":"text","text":"  "}],"stopReason":"stop"}`),
	})
	var parts []map[string]any
	for _, p := range msgs[1].Parts {
		parts = append(parts, p)
	}
	if noteOfReply(t, parts) == "" {
		t.Errorf("no note: %v", msgs[1].Parts)
	}
}

// The words the agent gives with a step (chat-doing.mjs) are the step's
// title, and not among what the tool is said to be called with.
func TestAStepsWordsAreItsTitle(t *testing.T) {
	tr := NewTranslator("m1")
	var got []Chunk
	for _, line := range []string{
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":0,"id":"c1","toolName":"bash"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":0,"toolCall":{"id":"c1","name":"bash","arguments":{"step_text":"Listing the files","command":"ls"}}}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":1,"toolCall":{"id":"c2","name":"bash","arguments":{"command":"ls"}}}}`,
	} {
		got = append(got, tr.Event([]byte(line))...)
	}
	var calls []Chunk
	for _, c := range got {
		if c["type"] == "tool-input-available" {
			calls = append(calls, c)
		}
	}
	if len(calls) != 2 || calls[0]["title"] != "Listing the files" || string(calls[0]["input"].(json.RawMessage)) != `{"command":"ls"}` {
		t.Fatalf("calls %v", calls)
	}
	if _, ok := calls[1]["title"]; ok {
		t.Errorf("a call without words has a title: %v", calls[1])
	}
}
