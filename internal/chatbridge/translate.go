package chatbridge

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Chunk is one record of an AI SDK UI message stream (protocol v1), the
// stream the browser's useChat reads: a JSON object with a "type".
type Chunk map[string]any

// Usage is the token counts of a reply, summed over its model calls. Pi
// reports a cost too, but behind the agent helper it does not know the
// price and always says 0, so no cost is sent.
type Usage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	Reasoning  int `json:"reasoningTokens"`
	CacheRead  int `json:"cacheReadTokens"`
	CacheWrite int `json:"cacheWriteTokens"`
	Total      int `json:"totalTokens"`
}

func (u *Usage) add(p *piUsage) {
	if p == nil {
		return
	}
	u.Input += p.Input
	u.Output += p.Output
	u.Reasoning += p.Reasoning
	u.CacheRead += p.CacheRead
	u.CacheWrite += p.CacheWrite
	u.Total += p.TotalTokens
}

// Metadata is a reply's message metadata: its token counts and the model
// that answered, as pi names it.
type Metadata struct {
	Usage Usage  `json:"usage"`
	Model string `json:"model,omitempty"`
	// Timing is how long the reply took to start, on the finish chunk of
	// a reply the bridge sent; never on a saved message.
	Timing *Timing `json:"timing,omitempty"`
}

// Timing is how long each step before a reply's first output took, in
// milliseconds, as the bridge measured them from taking the message. The
// gateway adds its own steps (app, chatApp) to the finish chunk's copy.
type Timing struct {
	// Started is set when this message started pi: Pi then includes pi
	// loading.
	Started bool `json:"started,omitempty"`
	// Pi is until pi answered its first command (get_messages).
	Pi int64 `json:"pi"`
	// Setup is setting the message's model and connectors, and looking up
	// its command.
	Setup int64 `json:"setup"`
	// Prompt is until pi took the prompt.
	Prompt int64 `json:"prompt"`
	// Model is from pi taking the prompt to its first text, reasoning or
	// tool call: the model's first token. -1 when the reply had none.
	Model int64 `json:"model"`
}

type piUsage struct {
	Input       int `json:"input"`
	Output      int `json:"output"`
	Reasoning   int `json:"reasoning"`
	CacheRead   int `json:"cacheRead"`
	CacheWrite  int `json:"cacheWrite"`
	TotalTokens int `json:"totalTokens"`
}

// piMessage is a message as pi sends it in message_start and message_end
// and in get_messages. Only the fields the bridge reads.
type piMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	// Model is the model that wrote an assistant message.
	Model        string   `json:"model"`
	StopReason   string   `json:"stopReason"`
	ErrorMessage string   `json:"errorMessage"`
	Usage        *piUsage `json:"usage"`
	ToolCallID   string   `json:"toolCallId"`
	ToolName     string   `json:"toolName"`
	IsError      bool     `json:"isError"`
	// Details is a tool result's details: for a Tapas tool, its mark
	// (toolMetadata).
	Details json.RawMessage `json:"details"`
	// Timestamp is when pi made the message, in milliseconds since the
	// epoch.
	Timestamp int64 `json:"timestamp"`
}

// piBlock is one content block of a message.
type piBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// blocks reads a message's content: a string is one text block.
func blocks(raw json.RawMessage) []piBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []piBlock{{Type: "text", Text: s}}
	}
	var bs []piBlock
	_ = json.Unmarshal(raw, &bs)
	return bs
}

// piEvent is one line of pi's output, of any type. Only the fields the
// bridge reads.
type piEvent struct {
	Type    string     `json:"type"`
	Message *piMessage `json:"message"`
	Update  *struct {
		Type         string `json:"type"`
		ContentIndex int    `json:"contentIndex"`
		Delta        string `json:"delta"`
		ID           string `json:"id"`
		ToolName     string `json:"toolName"`
		ToolCall     *struct {
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"toolCall"`
	} `json:"assistantMessageEvent"`
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
	Result     *struct {
		Content           json.RawMessage `json:"content"`
		Details           json.RawMessage `json:"details"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	} `json:"result"`
	// PartialResult is what a running tool says so far (tool_execution_update).
	PartialResult *struct {
		Content json.RawMessage `json:"content"`
		Details json.RawMessage `json:"details"`
	} `json:"partialResult"`
	IsError bool `json:"isError"`
	Aborted bool `json:"aborted"`
}

// toolOutput is what a tool call's output is in the stream and in history:
// the content pi gave the model. Pi's other result fields repeat it.
type toolOutput struct {
	Content json.RawMessage `json:"content"`
}

// errorText is the text of a failed tool call's content.
func errorText(content json.RawMessage) string {
	text := ""
	for _, b := range blocks(content) {
		if b.Type == "text" {
			text += b.Text
		}
	}
	if text == "" {
		return "The tool call failed."
	}
	return text
}

type openPart struct{ kind, id string }

// Translator turns pi's events for one reply (from the prompt to
// agent_settled) into UI message stream chunks. Pi's stream is not
// forwarded as it is: every delta repeats the usage block, and it carries
// the system prompt.
//
// A reply is one assistant message of the UI, whatever the number of model
// calls (pi's turns, the UI's steps). Parts are tracked by pi's
// contentIndex, not by order: a text or thinking block can end after a tool
// call of the same message has started.
type Translator struct {
	msgID string
	n     int
	inMsg bool
	parts map[int]openPart
	tools map[string]string
	// held are the marks of the Tapas calls held open for approval, by
	// pi's tool call id.
	held  map[string]map[string]any
	usage Usage
	model string
	stop  string
	// noAnswer is the note for the last model call when it wrote no
	// answer (noAnswerNote).
	noAnswer string
	started  bool
	done     bool
	// Timing, when set, goes on the finish chunk. It is read when the
	// finish is sent, so it may be filled in until then.
	Timing *Timing
}

// NewTranslator translates one reply, whose UI message has the id
// messageID. Part ids start with it, so they are unique in the conversation.
func NewTranslator(messageID string) *Translator {
	return &Translator{msgID: messageID, parts: map[int]openPart{}, tools: map[string]string{}, held: map[string]map[string]any{}}
}

// Done reports whether the reply has finished (agent_settled was seen).
func (t *Translator) Done() bool { return t.done }

func (t *Translator) partID(kind string, index int) string {
	return fmt.Sprintf("%s-%d-%s%d", t.msgID, t.n, kind, index)
}

// Event translates one line of pi's output. Lines that are not JSON, and
// events the browser has no use for, give no chunks.
func (t *Translator) Event(line []byte) []Chunk {
	if t.done {
		return nil
	}
	var e piEvent
	if json.Unmarshal(line, &e) != nil {
		return nil
	}
	var out []Chunk
	emit := func(c Chunk) {
		if !t.started {
			t.started = true
			out = append(out, Chunk{"type": "start", "messageId": t.msgID})
		}
		out = append(out, c)
	}
	switch e.Type {
	case "agent_start":
		if !t.started {
			t.started = true
			out = append(out, Chunk{"type": "start", "messageId": t.msgID})
		}
	case "turn_start":
		emit(Chunk{"type": "start-step"})
	case "turn_end":
		t.closeParts(emit)
		emit(Chunk{"type": "finish-step"})
	case "message_start":
		// User, tool result and system messages also come as message_start
		// and message_end. Only the assistant's become parts.
		if e.Message != nil && e.Message.Role == "assistant" {
			t.n++
			t.inMsg = true
			// Said as the reply starts, so the browser can show it before
			// the finish repeats it.
			if m := e.Message.Model; m != "" && m != t.model {
				t.model = m
				emit(Chunk{"type": "message-metadata", "messageMetadata": map[string]string{"model": m}})
			}
		}
	case "message_update":
		if t.inMsg && e.Update != nil {
			t.update(e, emit)
		}
	case "message_end":
		if e.Message == nil || e.Message.Role != "assistant" {
			break
		}
		t.closeParts(emit)
		t.inMsg = false
		t.usage.add(e.Message.Usage)
		if e.Message.Model != "" {
			t.model = e.Message.Model
		}
		t.stop = e.Message.StopReason
		t.noAnswer = noAnswerNote(e.Message.StopReason, e.Message.Content)
		if e.Message.StopReason == "error" {
			msg := e.Message.ErrorMessage
			if msg == "" {
				msg = "The model call failed."
			}
			emit(Chunk{"type": "error", "errorText": msg})
		}
	case "tool_execution_update":
		// A Tapas call held open for approval says so once the plan
		// exists: the browser gets it as a preliminary output, so it can
		// show the plan while pi waits for the call. Tapas says it again
		// while it waits; only the first is passed on.
		if e.PartialResult == nil || t.held[e.ToolCallID] != nil {
			break
		}
		id, ok := t.tools[e.ToolCallID]
		mark := heldMark(e.ToolName, e.PartialResult.Details, e.PartialResult.Content)
		if !ok || mark == nil {
			break
		}
		t.held[e.ToolCallID] = mark
		emit(Chunk{
			"type": "tool-output-available", "toolCallId": id, "output": toolOutput{Content: e.PartialResult.Content},
			"preliminary": true, "dynamic": true, "toolMetadata": map[string]any{"tapas": mark},
		})
	case "tool_execution_end":
		id, ok := t.tools[e.ToolCallID]
		if !ok {
			id = t.toolID(e.ToolCallID)
			t.tools[e.ToolCallID] = id
			emit(Chunk{"type": "tool-input-available", "toolCallId": id, "toolName": e.ToolName, "input": map[string]any{}, "dynamic": true})
		}
		var content, details, structured json.RawMessage
		if e.Result != nil {
			content, details, structured = e.Result.Content, e.Result.Details, e.Result.StructuredContent
		}
		if len(content) == 0 {
			content = json.RawMessage("[]")
		}
		var c Chunk
		if e.IsError {
			c = Chunk{"type": "tool-output-error", "toolCallId": id, "errorText": errorText(content), "dynamic": true}
		} else {
			c = Chunk{"type": "tool-output-available", "toolCallId": id, "output": toolOutput{Content: content}, "dynamic": true}
		}
		if mark := t.held[e.ToolCallID]; mark != nil {
			// The call was held: its result is the decision's, with no
			// mark of its own.
			c["toolMetadata"] = map[string]any{"tapas": mark}
		} else if meta := toolMetadata(e.ToolName, e.IsError, details, structured); meta != nil {
			c["toolMetadata"] = meta
		}
		emit(c)
	case "agent_settled":
		t.closeParts(emit)
		reason := finishReason(t.stop)
		if e.Aborted {
			reason = "interrupted"
		} else if t.noAnswer != "" {
			emit(noAnswerChunk(t.noAnswer))
		}
		emit(Chunk{"type": "finish", "finishReason": reason, "messageMetadata": Metadata{Usage: t.usage, Model: t.model, Timing: t.Timing}})
		t.done = true
	}
	return out
}

// NoAnswerPart is the type of the part, and of the stream chunk, that ends
// a reply whose last model call wrote no answer: {"type": NoAnswerPart,
// "data": {"note": ...}}, the note saying what happened and what to do.
const NoAnswerPart = "data-no-answer"

// The notes of a reply whose last model call wrote no answer, so the
// person is not left with a reply that just ends.
const (
	// noAnswerLength: the model hit its output limit, which pi sets lower
	// as the conversation fills the context window (to 1 token, at worst).
	noAnswerLength = "The model stopped before it finished answering: it ran out of room for its answer. " +
		"Send your message again. If this chat is long, type /compact first to shorten it."
	// noAnswerEmpty: the model ended its turn with no text, such as a
	// reasoning model that only thought.
	noAnswerEmpty = "The model ended its turn without writing an answer. " +
		"Send your message again. If this chat is long, type /compact first to shorten it."
	// noAnswerNoCall: the model said it would call a tool (finish_reason
	// tool_calls, which pi records as toolUse) but sent no call, so pi had
	// nothing to run and the reply ended while the work was unfinished.
	noAnswerNoCall = "The model stopped partway: it was about to use a tool but did not send the call. " +
		`Send "go on" to let it pick up where it stopped, or send your message again.`
)

// noAnswerNote is the note for a model call that ended for stop with the
// content it wrote, or "" when it answered: a call stopped on length, one
// that ended its turn with no text that is not blank, or one that ended on
// toolUse with no tool call in it. A call that made a tool call ends for
// that call, and a failed or stopped call says so in its own way.
func noAnswerNote(stop string, content json.RawMessage) string {
	var text, call bool
	for _, b := range blocks(content) {
		switch {
		case b.Type == "text" && strings.TrimSpace(b.Text) != "":
			text = true
		case b.Type == "toolCall":
			call = true
		}
	}
	switch stop {
	case "length":
		return noAnswerLength
	case "stop":
		if !text {
			return noAnswerEmpty
		}
	case "toolUse":
		if !call {
			return noAnswerNoCall
		}
	}
	return ""
}

func noAnswerChunk(note string) Chunk {
	return Chunk{"type": NoAnswerPart, "data": map[string]any{"note": note}}
}

// Fail ends a reply pi did not finish (it exited, or could not be reached):
// an error, then the finish the browser waits for.
func (t *Translator) Fail(text string) []Chunk {
	if t.done {
		return nil
	}
	var out []Chunk
	emit := func(c Chunk) { out = append(out, c) }
	if !t.started {
		t.started = true
		emit(Chunk{"type": "start", "messageId": t.msgID})
	}
	t.closeParts(emit)
	emit(Chunk{"type": "error", "errorText": text})
	emit(Chunk{"type": "finish", "finishReason": "error", "messageMetadata": Metadata{Usage: t.usage, Model: t.model, Timing: t.Timing}})
	t.done = true
	return out
}

func (t *Translator) toolID(piID string) string {
	return fmt.Sprintf("%s-%d-%s", t.msgID, t.n, piID)
}

func (t *Translator) update(e piEvent, emit func(Chunk)) {
	u := e.Update
	i := u.ContentIndex
	open := func(kind, chunkType string) openPart {
		p, ok := t.parts[i]
		if !ok {
			p = openPart{kind: kind, id: t.partID(kind, i)}
			t.parts[i] = p
			emit(Chunk{"type": chunkType, "id": p.id})
		}
		return p
	}
	switch u.Type {
	case "text_start":
		open("text", "text-start")
	case "text_delta":
		p := open("text", "text-start")
		if u.Delta != "" {
			emit(Chunk{"type": "text-delta", "id": p.id, "delta": u.Delta})
		}
	case "text_end":
		t.closePart(i, emit)
	case "thinking_start":
		open("reasoning", "reasoning-start")
	case "thinking_delta":
		p := open("reasoning", "reasoning-start")
		if u.Delta != "" {
			emit(Chunk{"type": "reasoning-delta", "id": p.id, "delta": u.Delta})
		}
	case "thinking_end":
		t.closePart(i, emit)
	case "toolcall_start":
		id := t.toolID(u.ID)
		t.tools[u.ID] = id
		t.parts[i] = openPart{kind: "tool", id: id}
		emit(Chunk{"type": "tool-input-start", "toolCallId": id, "toolName": u.ToolName, "dynamic": true})
	case "toolcall_delta":
		if p, ok := t.parts[i]; ok && p.kind == "tool" && u.Delta != "" {
			emit(Chunk{"type": "tool-input-delta", "toolCallId": p.id, "inputTextDelta": u.Delta})
		}
	case "toolcall_end":
		if u.ToolCall == nil {
			break
		}
		id, ok := t.tools[u.ToolCall.ID]
		if !ok {
			id = t.toolID(u.ToolCall.ID)
			t.tools[u.ToolCall.ID] = id
		}
		delete(t.parts, i)
		emit(Chunk{"type": "tool-input-available", "toolCallId": id, "toolName": u.ToolCall.Name, "input": arguments(u.ToolCall.Arguments), "dynamic": true})
	}
}

// arguments is a tool call's input: its arguments, or an empty object.
func arguments(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("{}")
	}
	return raw
}

func (t *Translator) closePart(i int, emit func(Chunk)) {
	p, ok := t.parts[i]
	if !ok {
		return
	}
	delete(t.parts, i)
	switch p.kind {
	case "text":
		emit(Chunk{"type": "text-end", "id": p.id})
	case "reasoning":
		emit(Chunk{"type": "reasoning-end", "id": p.id})
	}
}

// closeParts ends every text and reasoning part still open, in the order of
// their content index: a stopped reply's last message has no end events.
func (t *Translator) closeParts(emit func(Chunk)) {
	for len(t.parts) > 0 {
		first := -1
		for i := range t.parts {
			if first < 0 || i < first {
				first = i
			}
		}
		t.closePart(first, emit)
	}
}

// finishReason is the UI stream's name for pi's stop reason.
func finishReason(stop string) string {
	switch stop {
	case "stop":
		return "stop"
	case "length":
		return "length"
	case "toolUse":
		return "tool-calls"
	case "error":
		return "error"
	case "aborted":
		return "interrupted"
	}
	return "other"
}
