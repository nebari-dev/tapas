package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Answer is a reply read to its end.
type Answer struct {
	// Text is the reply's text, each text part a paragraph.
	Text string
	// Plans are the plans the reply's tool calls wait on, in the order
	// seen: changes the person approves in the browser.
	Plans []string
	// Error is what the reply's error said, when it ended with one.
	Error string
	// ImagesByPath is set when the conversation's model was not shown the
	// question's images (it takes text only, or they do not fit): they
	// went by path alone, as the rest of its files.
	ImagesByPath bool
	// Question is what the agent asks the person, the last when it asked
	// more than once; nil when it asked nothing.
	Question *Asked
	// Private is set when the agent of a public question (Question.Public)
	// handed it over: it takes the person's own access to answer.
	Private bool
	// Needs is what of the person's it takes, one of the tool's words
	// (chat-public.mjs, NEEDS), as the agent gave it: not to be shown as it is.
	Needs string
}

// PrivatelyTool is the tool of pi's that sets Answer.Private
// (chat-public.mjs).
const PrivatelyTool = "answer_privately"

// Question is what Ask sends: a message's text and the files of the
// caller's home that go with it, as a message sent in the browser has them.
// Files are listed after the text, and Images, some of Files, are shown to
// the model as well.
type Question struct {
	Text          string
	Files, Images []string
	// Public has it answered by an agent that has nothing of the caller's
	// (chatbridge.RouteSendPublic), so others may read the answer. It is
	// asked in a new conversation, and has no files.
	Public bool
}

// Watch hears of a reply while it is written. Each may be nil.
type Watch struct {
	// Plan hears of each plan the reply waits on, as soon as it is seen.
	Plan func(id string)
	// Step hears of what the agent does, as it starts it.
	Step func(Step)
}

// Step is what the agent does now: it says what it is about (Said), waits
// for the person to decide a change (Waiting), uses Tool, with the file or
// the command it is given once known, writes its answer (Answering), or
// else thinks, about Topic when the model names one.
type Step struct {
	Said          string
	Topic         string
	Waiting       bool
	Answering     bool
	Tool          string
	File, Command string
}

// maxSaid is the longest text, in characters, that counts as the agent
// saying what it does next when a tool call follows; a longer one is part
// of the answer.
const maxSaid = 200

// topicLine is a heading in the agent's reasoning, a line that is only
// **bold**, as the browser reads it (thinkingTopic in steps.ts).
var topicLine = regexp.MustCompile(`(?m)^[ \t]*\*\*([^*\n]+)\*\*[ \t]*$`)

// maxThought is the most of the end of the reasoning kept to find a topic
// in, in bytes.
const maxThought = 4 << 10

// ErrReplyBroken is a reply whose stream ended before its finish.
var ErrReplyBroken = errors.New("chat: the reply broke off")

// Ask sends q to the conversation id of the caller's own chat app, as
// sending a message in the browser does (the same checks, the same app,
// the caller's own), and reads the reply to its end. Images the
// conversation's model cannot be shown go by path alone (ImagesByPath).
// What the agent says of its next step goes to w and not into the answer.
// ctx bounds the whole reply.
func (a *API) Ask(ctx context.Context, id string, q Question, w Watch) (Answer, error) {
	text := withFiles(q.Text, q.Files)
	if !chatbridge.ValidID(id) || strings.TrimSpace(q.Text) == "" || utf8.RuneCountInString(text) > chatbridge.MaxMessage {
		return Answer{}, problem.FieldError("text", reasons.MsgChatMessageInvalid, chatbridge.MaxMessage)
	}
	if err := checkText(q.Text); err != nil {
		return Answer{}, err
	}
	if err := checkFiles(q.Files); err != nil {
		return Answer{}, err
	}
	if err := checkImages(q.Files, q.Images); err != nil {
		return Answer{}, err
	}
	if q.Public && len(q.Files) > 0 {
		return Answer{}, problem.FieldError("files", reasons.MsgChatMessageInvalid, chatbridge.MaxMessage)
	}
	var byPath bool
	t, resp, err := a.deliver(ctx, id, chatbridge.SendBody{Text: text, Images: q.Images}, q.Public)
	if len(q.Images) > 0 && imagesRefused(err) {
		byPath = true
		t, resp, err = a.deliver(ctx, id, chatbridge.SendBody{Text: text}, false)
	}
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		a.Log.Warn("chat app answered without a stream", "app", t.app.ID)
		return Answer{}, chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable)
	}
	if a.Activity != nil {
		defer a.Activity.Open(t.app.ID)()
	}
	answer, err := collect(resp.Body, w)
	answer.ImagesByPath = byPath
	return answer, err
}

// imagesRefused reports whether err is the chat app's refusal of a
// message's images (call), which it refuses before it runs anything.
func imagesRefused(err error) bool {
	var d *problem.Details
	if !errors.As(err, &d) {
		return false
	}
	switch reasons.MessageCode(d.Reason) {
	case reasons.MsgChatNoImages, reasons.MsgChatImageTooLarge, reasons.MsgChatImagesNoRoom:
		return true
	}
	return slices.ContainsFunc(d.Errors, func(e *huma.ErrorDetail) bool { return e.Location == "body.images" })
}

// What of a reply Ask keeps: the chat app is not trusted to end it, and
// whoever reads the answer shows only its start.
const (
	maxText  = 64 << 10
	maxPlans = 20
)

// planID is a plan id a reply may name: the chat app is not trusted to
// send one that is safe in a link.
var planID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// collect reads a reply's stream from r to its end.
func collect(r io.Reader, w Watch) (Answer, error) {
	var out Answer
	// texts are the reply's text parts; the last of them may turn out to be
	// what the agent said of its next step (said).
	var texts, said []string
	var text strings.Builder
	size := 0
	flush := func() {
		if s := strings.TrimSpace(text.String()); s != "" {
			texts = append(texts, s)
		}
		text.Reset()
	}
	written := func() string {
		flush()
		if len(texts) == 0 {
			texts = said
		}
		return strings.Join(texts, "\n\n")
	}
	step := func(s Step) {
		if w.Step != nil {
			w.Step(s)
		}
	}
	// thought is the end of the reasoning written now, and topic its last.
	var thought, topic string
	running := map[string]bool{}
	questions := map[string]*Asked{}
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		data, err := readEvent(br)
		if err != nil || data == "[DONE]" {
			out.Text = written()
			return out, ErrReplyBroken
		}
		var c struct {
			Type        string          `json:"type"`
			Delta       string          `json:"delta"`
			ErrorText   string          `json:"errorText"`
			ToolCallID  string          `json:"toolCallId"`
			ToolName    string          `json:"toolName"`
			Input       json.RawMessage `json:"input"`
			Preliminary bool            `json:"preliminary"`

			ToolMetadata struct {
				Tapas struct {
					Kind   string `json:"kind"`
					PlanID string `json:"planId"`
				} `json:"tapas"`
			} `json:"toolMetadata"`
		}
		if json.Unmarshal([]byte(data), &c) != nil {
			continue
		}
		switch c.Type {
		case "text-start":
			flush()
			if len(running) == 0 {
				step(Step{Answering: true})
			}
		case "text-delta":
			size += add(&text, c.Delta, maxText-size)
		case "reasoning-delta":
			thought += c.Delta
			thought = thought[max(0, len(thought)-maxThought):]
			// A heading is whole once its line has ended.
			end := strings.LastIndexByte(thought, '\n')
			if end < 0 || len(running) > 0 {
				break
			}
			if all := topicLine.FindAllStringSubmatch(thought[:end], -1); len(all) > 0 && all[len(all)-1][1] != topic {
				topic = all[len(all)-1][1]
				step(Step{Topic: strings.TrimSpace(topic)})
			}
		case "reasoning-start":
			thought, topic = "", ""
			if len(running) == 0 {
				step(Step{})
			}
		case "tool-input-start", "tool-input-available":
			flush()
			if c.ToolName == PrivatelyTool {
				out.Private = true
				var in struct{ Needs string }
				if json.Unmarshal(c.Input, &in) == nil && in.Needs != "" {
					out.Needs = in.Needs
				}
			}
			if c.ToolName == AskTool {
				questions[c.ToolCallID] = asked(c.Input)
				break
			}
			if n := len(texts); n > 0 && utf8.RuneCountInString(texts[n-1]) <= maxSaid {
				step(Step{Said: texts[n-1]})
				said, texts = append(said, texts[n-1]), texts[:n-1]
			}
			var in struct{ Path, Command string }
			_ = json.Unmarshal(c.Input, &in)
			running[c.ToolCallID] = true
			step(Step{Tool: c.ToolName, File: in.Path, Command: in.Command})
		case "tool-output-available", "tool-output-error":
			if q := questions[c.ToolCallID]; q != nil && c.Type == "tool-output-available" {
				out.Question = q
			}
			m := c.ToolMetadata.Tapas
			if m.Kind == chatbridge.MarkApproval && len(out.Plans) < maxPlans && planID.MatchString(m.PlanID) && !slices.Contains(out.Plans, m.PlanID) {
				out.Plans = append(out.Plans, m.PlanID)
				if w.Plan != nil {
					w.Plan(m.PlanID)
				}
			}
			if c.Preliminary {
				step(Step{Waiting: true})
				break
			}
			if delete(running, c.ToolCallID); len(running) == 0 {
				step(Step{})
			}
		case "error":
			out.Error = c.ErrorText
		case "finish":
			out.Text = written()
			if out.Error != "" {
				return out, errors.New("chat: the reply ended with an error")
			}
			return out, nil
		}
	}
}

// add writes s to b as far as room bytes, never splitting a character, and
// returns how many it wrote.
func add(b *strings.Builder, s string, room int) int {
	if len(s) > room {
		s = s[:max(room, 0)]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	b.WriteString(s)
	return len(s)
}
