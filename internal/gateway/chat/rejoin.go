package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// ErrNotAsked is a question the conversation does not have: it never
// reached the chat app.
var ErrNotAsked = errors.New("chat: the conversation does not have the question")

// ErrAway comes with the problem of a chat app that is not there now and
// comes back by itself: it starts, is replaced, or did not answer. A
// message sent then may have reached it; Rejoin tells.
var ErrAway = errors.New("chat: the chat app is away")

// errStarting is ErrAway for a chat app whose pod is being started.
var errStarting = fmt.Errorf("%w: it starts", ErrAway)

// rejoinFor is how long Rejoin waits for a chat app that does not answer,
// asking it every rejoinEvery. A new version with new tools installs them
// before the app is back, which took 3 minutes in the runs measured.
const (
	rejoinFor   = 10 * time.Minute
	rejoinEvery = time.Second
)

// Digest tells q apart from the conversation's other messages (Rejoin).
func (q Question) Digest() string { return digest(withFiles(q.Text, q.Files)) }

func digest(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:])
}

// Rejoin reads the reply to a question asked before (Ask) whose reader went
// away: the reply goes on in the chat app without one. It follows the reply
// from its start while it is written, and reads it from the conversation
// once it ended. question is the question's Digest; "" is the
// conversation's last. ErrNotAsked when the conversation does not have it;
// ErrReplyBroken, with what there is, when the reply ended unfinished.
func (a *API) Rejoin(ctx context.Context, id, question string, w Watch) (Answer, error) {
	since := time.Now()
	for {
		answer, again, err := a.rejoin(ctx, id, question, w)
		switch {
		case !again:
			return a.stillOpen(ctx, answer, err)
		case err == nil:
			// The app answered: what it said is out of date by now.
			since = time.Now()
		case time.Since(since) > rejoinFor:
			return answer, err
		}
		select {
		case <-ctx.Done():
			return answer, ctx.Err()
		case <-time.After(rejoinEvery):
		}
	}
}

// rejoin is one try of Rejoin; again when another may do better.
func (a *API) rejoin(ctx context.Context, id, question string, w Watch) (answer Answer, again bool, err error) {
	h, t, err := a.conversation(ctx, id)
	if err != nil {
		w.away(err)
		var d *problem.Details
		if !errors.As(err, &d) {
			return Answer{}, false, err
		}
		if reasons.MessageCode(d.Reason) == reasons.MsgChatNotFound {
			return Answer{}, false, ErrNotAsked
		}
		return Answer{}, d.Status >= 500 || errors.Is(err, ErrAway), err
	}
	at := -1
	for i, m := range h.Messages {
		if m.Role == "user" && (question == "" || digest(textOf(m)) == question) {
			at = i
		}
	}
	if at < 0 {
		return Answer{}, false, ErrNotAsked
	}
	later := h.Messages[at+1:]
	if !h.Replying || slices.ContainsFunc(later, func(m chatbridge.Message) bool { return m.Role == "user" }) {
		answer, err := written(later, w)
		return answer, false, err
	}
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/conversations/"+id+"/stream", nil)
	if err != nil {
		return Answer{}, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		// It ended meanwhile.
		return Answer{}, true, nil
	}
	if a.Activity != nil {
		defer a.Activity.Open(t.app.ID)()
	}
	answer, err = collect(resp.Body, w)
	if errors.Is(err, ErrReplyBroken) {
		return answer, true, nil
	}
	return answer, false, err
}

// Used are the private things the conversation id gave its agent up to the end
// of the reply to question, the question's Digest: what an earlier reply found
// may be in a later one. all is false when there may be more: pi summed up a
// part of it, or its chat app does not say, or it does not have that reply.
func (a *API) Used(ctx context.Context, id, question string) (uses []Use, all bool, err error) {
	h, _, err := a.conversation(ctx, id)
	if err != nil {
		return nil, false, err
	}
	asked, end := false, len(h.Messages)
	for i, m := range h.Messages {
		if m.Role != "user" {
			continue
		}
		if asked {
			asked, end = false, i
		}
		if digest(textOf(m)) == question {
			asked, end = true, len(h.Messages)
		}
	}
	found := asked && !h.Replying || end < len(h.Messages)
	made := map[string]bool{}
	for _, m := range h.Messages[:end] {
		if m.Role == "user" {
			clear(made)
			continue
		}
		for _, p := range m.Parts {
			tool, _ := p["toolName"].(string)
			input, _ := json.Marshal(p["input"])
			if u, ok := useOf(tool, input, made); ok && p["state"] == "output-available" && !slices.Contains(uses, u) {
				uses = append(uses, u)
			}
		}
	}
	return uses, h.Whole && found, nil
}

// conversation is the conversation id as the caller's chat app has it.
func (a *API) conversation(ctx context.Context, id string) (chatbridge.History, target, error) {
	var h chatbridge.History
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return h, t, err
	}
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/conversations/"+id, nil)
	if err != nil {
		return h, t, err
	}
	return h, t, decode(resp, &h)
}

func textOf(m chatbridge.Message) string {
	var b strings.Builder
	for _, p := range m.Parts {
		if p["type"] == "text" {
			s, _ := p["text"].(string)
			b.WriteString(s)
		}
	}
	return b.String()
}

// written reads the reply that msgs start with, up to the person's next
// message, as collect reads one while it is written.
func written(msgs []chatbridge.Message, w Watch) (Answer, error) {
	var stream strings.Builder
	say := func(chunk map[string]any) {
		b, _ := json.Marshal(chunk)
		stream.WriteString("data: " + string(b) + "\n\n")
	}
	// whole is whether the reply came to its end: a tool call with no
	// result, or with nothing said after it, was cut off.
	whole, stopped := false, false
	for _, m := range msgs {
		if m.Role == "user" {
			break
		}
		// One the person stopped is as whole as it gets.
		stopped = m.Metadata != nil && m.Metadata.Stopped
		for _, p := range m.Parts {
			switch p["type"] {
			case "text":
				say(map[string]any{"type": "text-start"})
				say(map[string]any{"type": "text-delta", "delta": p["text"]})
				whole = true
			case "dynamic-tool":
				say(map[string]any{"type": "tool-input-available", "toolCallId": p["toolCallId"], "toolName": p["toolName"], "input": p["input"]})
				ended := p["state"] == "output-available" || p["state"] == "output-error"
				if ended {
					typ := "tool-" + p["state"].(string)
					say(map[string]any{"type": typ, "toolCallId": p["toolCallId"], "toolMetadata": p["toolMetadata"]})
				}
				// A question ends the reply, and so does leaving the message.
				whole = ended && (p["toolName"] == AskTool || p["toolName"] == NotForMeTool)
			case chatbridge.NotePart, chatbridge.NoAnswerPart:
				whole = true
			}
		}
	}
	if whole || stopped {
		say(map[string]any{"type": "finish"})
	}
	return collect(strings.NewReader(stream.String()), Watch{Plan: w.Plan, Uses: w.Uses})
}
