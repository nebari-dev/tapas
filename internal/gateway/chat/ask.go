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
}

// Question is what Ask sends: a message's text and the files of the
// caller's home that go with it, as a message sent in the browser has them.
// Files are listed after the text, and Images, some of Files, are shown to
// the model as well.
type Question struct {
	Text          string
	Files, Images []string
}

// ErrReplyBroken is a reply whose stream ended before its finish.
var ErrReplyBroken = errors.New("chat: the reply broke off")

// Ask sends q to the conversation id of the caller's own chat app, as
// sending a message in the browser does (the same checks, the same app,
// the caller's own), and reads the reply to its end. Images the
// conversation's model cannot be shown go by path alone (ImagesByPath).
// onPlan, when set, hears of each plan the reply waits on as soon as it is
// seen. ctx bounds the whole reply.
func (a *API) Ask(ctx context.Context, id string, q Question, onPlan func(id string)) (Answer, error) {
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
	var byPath bool
	t, resp, err := a.deliver(ctx, id, chatbridge.SendBody{Text: text, Images: q.Images})
	if len(q.Images) > 0 && imagesRefused(err) {
		byPath = true
		t, resp, err = a.deliver(ctx, id, chatbridge.SendBody{Text: text})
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
	answer, err := collect(resp.Body, onPlan)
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
func collect(r io.Reader, onPlan func(string)) (Answer, error) {
	var out Answer
	var text strings.Builder
	parts := 0
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		data, err := readEvent(br)
		if err != nil || data == "[DONE]" {
			out.Text = strings.TrimSpace(text.String())
			return out, ErrReplyBroken
		}
		var c struct {
			Type         string `json:"type"`
			Delta        string `json:"delta"`
			ErrorText    string `json:"errorText"`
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
			if parts > 0 {
				add(&text, "\n\n")
			}
			parts++
		case "text-delta":
			if parts == 0 {
				parts++
			}
			add(&text, c.Delta)
		case "tool-output-available", "tool-output-error":
			m := c.ToolMetadata.Tapas
			if m.Kind == chatbridge.MarkApproval && len(out.Plans) < maxPlans && planID.MatchString(m.PlanID) && !slices.Contains(out.Plans, m.PlanID) {
				out.Plans = append(out.Plans, m.PlanID)
				if onPlan != nil {
					onPlan(m.PlanID)
				}
			}
		case "error":
			out.Error = c.ErrorText
		case "finish":
			out.Text = strings.TrimSpace(text.String())
			if out.Error != "" {
				return out, errors.New("chat: the reply ended with an error")
			}
			return out, nil
		}
	}
}

// add writes s to b as far as maxText bytes, never splitting a character.
func add(b *strings.Builder, s string) {
	room := maxText - b.Len()
	if room <= 0 {
		return
	}
	if len(s) > room {
		s = s[:room]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	b.WriteString(s)
}
