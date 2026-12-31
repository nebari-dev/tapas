package chatbridge

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Message is a message of a conversation as the browser's useChat keeps it
// (an AI SDK UIMessage): the person's, or the assistant's whole reply.
type Message struct {
	ID       string    `json:"id"`
	Role     string    `json:"role"`
	Parts    []Part    `json:"parts"`
	Metadata *Metadata `json:"metadata,omitempty"`
	// At is when pi stamped the message, in milliseconds since the epoch;
	// zero when it did not say. Records of commands are placed by it.
	At int64 `json:"-"`
}

// Part is one part of a Message: text, reasoning, a step's start or a tool
// call (type "dynamic-tool").
type Part map[string]any

// whole reports whether pi's get_messages answer has the conversation from its
// start: only what is said in one, and no summary in place of a part of it.
func whole(pi []json.RawMessage) bool {
	return !slices.ContainsFunc(pi, func(raw json.RawMessage) bool {
		var m piMessage
		return json.Unmarshal(raw, &m) != nil || !slices.Contains([]string{"system", "user", "assistant", "toolResult"}, m.Role)
	})
}

// Messages turns pi's get_messages answer into the conversation the
// browser shows. The system prompt is left out, and so is any message that
// is not the person's, the assistant's or a tool's result. A reply's model
// calls and tool results become one assistant message, as in the stream.
func Messages(pi []json.RawMessage) []Message {
	var out []Message
	var reply *Message
	tools := map[string]int{} // pi's tool call id to its part in reply
	n := 0                    // assistant messages in reply
	// noAnswer is the note for reply's last model call, as the stream
	// ended it (Translator).
	noAnswer := ""
	end := func() {
		if reply != nil && noAnswer != "" {
			reply.Parts = append(reply.Parts, Part(noAnswerChunk(noAnswer)))
		}
		reply, noAnswer = nil, ""
	}
	for i, raw := range pi {
		var m piMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		switch m.Role {
		case "user":
			end()
			var parts []Part
			for _, b := range blocks(m.Content) {
				if b.Type == "text" {
					// Without the notes pi added for the prompt's images.
					parts = append(parts, Part{"type": "text", "text": withoutImageHints(b.Text)})
				}
			}
			if parts == nil {
				parts = []Part{}
			}
			out = append(out, Message{ID: fmt.Sprintf("m%d", i), Role: "user", Parts: parts, At: m.Timestamp})
		case "assistant":
			if reply == nil {
				out = append(out, Message{ID: fmt.Sprintf("m%d", i), Role: "assistant", Parts: []Part{}, Metadata: &Metadata{}, At: m.Timestamp})
				reply = &out[len(out)-1]
				clear(tools)
				n = 0
			}
			n++
			noAnswer = noAnswerNote(m.StopReason, m.Content)
			reply.Metadata.Usage.add(m.Usage)
			reply.Metadata.Stopped = m.StopReason == "aborted"
			if m.Model != "" {
				reply.Metadata.Model = m.Model
			}
			reply.Parts = append(reply.Parts, Part{"type": "step-start"})
			for _, b := range blocks(m.Content) {
				switch b.Type {
				case "text":
					reply.Parts = append(reply.Parts, Part{"type": "text", "text": b.Text, "state": "done"})
				case "thinking":
					reply.Parts = append(reply.Parts, Part{"type": "reasoning", "text": b.Thinking, "state": "done"})
				case "toolCall":
					tools[b.ID] = len(reply.Parts)
					reply.Parts = append(reply.Parts, Part{
						"type": "dynamic-tool", "toolCallId": fmt.Sprintf("%s-%d-%s", reply.ID, n, b.ID), "toolName": b.Name,
						"state": "input-available", "input": arguments(b.Arguments),
					})
				}
			}
		case "toolResult":
			if reply == nil {
				continue
			}
			at, ok := tools[m.ToolCallID]
			if !ok {
				continue
			}
			p := reply.Parts[at]
			content := m.Content
			if len(content) == 0 {
				content = json.RawMessage("[]")
			}
			if m.IsError {
				p["state"], p["errorText"] = "output-error", errorText(content)
			} else {
				p["state"], p["output"] = "output-available", toolOutput{Content: content}
			}
			// A Tapas tool's saved result keeps its mark only in its details
			// (chat-results.mjs).
			if meta := toolMetadata(m.ToolName, m.IsError, m.Details, nil); meta != nil {
				p["toolMetadata"] = meta
			}
		}
	}
	end()
	if out == nil {
		out = []Message{}
	}
	return out
}
