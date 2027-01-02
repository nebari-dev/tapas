package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
)

// Answer is a reply read to its end.
type Answer struct {
	// Text is what the reply says after its last step, each text part a
	// paragraph, or, when it says nothing there, what it said last.
	Text string
	// Files are the paths in the home of the files the agent sent with it
	// (SendFilesTool), as it gave them.
	Files []string
	// Posts are what the agent asks to post in the Slack channel it was asked
	// in (PostTool), as it gave them: nothing is posted before the person says so.
	Posts []Post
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
	// Here is set when the agent of a public question said it takes work,
	// which the channel's own agent can do (Channel).
	Here bool
	// NotForMe is set when the agent of a message that did not mention it
	// (Question.Unnamed) said that it is not for it: nothing is answered.
	NotForMe bool
}

// PrivatelyTool is the tool of pi's that sets Answer.Private
// (chat-public.mjs).
const PrivatelyTool = "answer_privately"

// HereTool is the tool of pi's that sets Answer.Here (chat-public.mjs).
const HereTool = "work_here"

// NotForMeTool is the tool of pi's that sets Answer.NotForMe
// (chat-public.mjs).
const NotForMeTool = "not_for_me"

// SendFilesTool is the tool the agent gives the person files with, besides
// its answer (chat-tell.mjs).
const SendFilesTool = "send_files"

// PostTool is the tool the agent proposes a post in the Slack channel with
// (chat-tell.mjs).
const PostTool = "post_in_channel"

// Post is a message for a Slack channel: Markdown, with files of the home.
// Place is PlaceChannel for a new message there; else it goes in the thread
// the question was asked in.
type Post struct {
	Text  string
	Files []string
	Place string
}

// PlaceChannel is Post.Place of a new message in the channel.
const PlaceChannel = "channel"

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
	// Unnamed is set for a public one that did not mention the agent, which
	// may then say that it is not for it (Answer.NotForMe).
	Unnamed bool
}

// Watch hears of a reply while it is written. Each may be nil.
type Watch struct {
	// Plan hears of each plan the reply waits on, as soon as it is seen.
	Plan func(id string)
	// Step hears of what the agent does, as it starts it.
	Step func(Step)
	// Uses hears of each private thing that gave a call of the agent's something.
	Uses func(Use)
	// Stage hears of what the reply waits on now, as that changes; the same
	// may come more than once.
	Stage func(Stage)
}

func (w Watch) stage(s Stage) {
	if w.Stage != nil {
		w.Stage(s)
	}
}

// away says that the chat app is not there, when that is what err is.
func (w Watch) away(err error) {
	switch {
	case errors.Is(err, errStarting):
		w.stage(StageStarting)
	case errors.Is(err, ErrAway):
		w.stage(StageAway)
	}
}

// Stage is what a reply waits on, as the gateway and the chat app know it.
type Stage int

const (
	// StagePassing is the question on its way to the chat app.
	StagePassing Stage = iota + 1
	// StageStarting is the chat app's pod being started.
	StageStarting
	// StageAway is a chat app that does not answer and is not known to start.
	StageAway
	// StageReading is the model given the question, with nothing back yet:
	// the conversation has it.
	StageReading
	// StageThinking is the model writing.
	StageThinking
	// StageTool is a tool running, of which the agent did not say what for.
	StageTool
	// StageResult is the model given what its tools found, with nothing back
	// yet.
	StageResult
)

// Use is something private of the person's: the connector with the slug
// Connector, as the agent gave it and so not to be shown as it is, or, when
// that is "", Own.
type Use struct{ Connector, Own string }

// What Use.Own is: files of the person's home, or their apps and jobs.
const (
	UsesFiles = "file"
	UsesApps  = "app"
)

// Step is what is known of the agent's work now: what it said it is doing
// (Doing: a call's title, chatbridge.StepField), that it waits for the person to decide a change
// (Waiting), or else only that it works.
type Step struct {
	Doing   string
	Waiting bool
}

// ErrReplyBroken is a reply whose stream ended before its finish.
var ErrReplyBroken = errors.New("chat: the reply broke off")

// Ask sends q to the conversation id of the caller's own chat app, as
// sending a message in the browser does (the same checks, the same app,
// the caller's own), and reads the reply to its end. Images the
// conversation's model cannot be shown go by path alone (ImagesByPath).
// What the agent says it is doing goes to w and not into the answer.
// ctx bounds the whole reply.
func (a *API) Ask(ctx context.Context, id string, q Question, w Watch) (Answer, error) {
	answer, err := a.ask(ctx, id, q, w)
	failed := err != nil || answer.Text == "" && answer.Question == nil && !answer.Private && !answer.Here && !answer.NotForMe
	if !q.Public || !failed || ctx.Err() != nil || errors.Is(err, ErrReplyBroken) || errors.Is(err, ErrAway) || a.OwnSignInOnly == nil {
		return answer, err
	}
	// The chat app does not say that it had no model for it. It is asked only
	// now: one started before the model went still has it.
	only, oerr := a.OwnSignInOnly(ctx)
	if oerr != nil {
		a.Log.Warn("the person's model is not known", "error", oerr)
	}
	if only {
		return Answer{}, chatProblem(http.StatusConflict, reasons.MsgChatOwnSignInOnly)
	}
	return answer, err
}

func (a *API) ask(ctx context.Context, id string, q Question, w Watch) (Answer, error) {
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
	w.stage(StagePassing)
	var byPath bool
	t, resp, err := a.deliver(ctx, id, chatbridge.SendBody{Text: text, Images: q.Images, Unnamed: q.Public && q.Unnamed}, q.Public)
	if len(q.Images) > 0 && imagesRefused(err) {
		byPath = true
		t, resp, err = a.deliver(ctx, id, chatbridge.SendBody{Text: text}, false)
	}
	if err != nil {
		w.away(err)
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
	return a.stillOpen(ctx, answer, err)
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
	maxFiles = 20
	maxPosts = 5
)

// planID is a plan id a reply may name: the chat app is not trusted to
// send one that is safe in a link.
var planID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// connectorTool is a connector's tool as pi names it (chat-connectors.mjs).
var connectorTool = regexp.MustCompile(`^mcp__` + chatbridge.TapasServer + `__([a-z][a-z0-9]{1,30})__.+$`)

// AppTools are the platform's tools that read the person's apps and jobs
// (pi-setup.mjs, APP_TOOLS).
var AppTools = []string{
	"list_workspaces", "get_workspace", "get_diagnosis", "list_workspace_events", "get_workspace_logs", "list_shared", "list_jobs", "get_job",
}

// fileTools are pi's own tools that open what is there. What a command (bash)
// opens is not known.
var fileTools = []string{"read", "edit", "grep", "find", "ls"}

// useOf is what private thing a call of tool with input goes to; false when
// it is none, or not known. made has the files the agent wrote in this reply,
// which are not the person's, and gets one more when tool writes it.
func useOf(tool string, input json.RawMessage, made map[string]bool) (Use, bool) {
	if p := connectorTool.FindStringSubmatch(tool); p != nil {
		return Use{Connector: p[1]}, true
	}
	if own, ok := strings.CutPrefix(tool, "mcp__"+chatbridge.TapasServer+"__"); ok {
		return Use{Own: UsesApps}, slices.Contains(AppTools, own)
	}
	var in struct{ Path string }
	if json.Unmarshal(input, &in) != nil {
		return Use{}, false
	}
	p := whole(in.Path)
	if tool == "write" {
		made[p] = true
	}
	return Use{Own: UsesFiles}, slices.Contains(fileTools, tool) && !made[p] && theirs(p)
}

// whole is p, a path pi was given, from the root.
func whole(p string) string {
	if p = strings.TrimPrefix(p, "~/"); !path.IsAbs(p) {
		p = path.Join(podstorage.HomeDir, p)
	}
	return path.Clean(p)
}

// theirs reports whether p, a whole path, is the person's own in their home:
// not the home itself, nor of a program's folder, nor a file that came with a
// question.
func theirs(p string) bool {
	p, ok := strings.CutPrefix(p+"/", podstorage.HomeDir+"/")
	return ok && p != "" && !strings.HasPrefix(p, ".") && !strings.Contains(p, "/.") && !strings.HasPrefix(p, chatbridge.UploadsDir+"/")
}

// collect reads a reply's stream from r to its end.
func collect(r io.Reader, w Watch) (Answer, error) {
	var out Answer
	// texts are the reply's text parts since its last step, and before
	// those until the step before it.
	var texts, before []string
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
			texts = before
		}
		return strings.Join(texts, "\n\n")
	}
	step := func(s Step) {
		if w.Step != nil {
			w.Step(s)
		}
	}
	w.stage(StageReading)
	// used is set once a tool gave the model something.
	used := false
	running := map[string]bool{}
	uses, made := map[string]Use{}, map[string]bool{}
	questions := map[string]*Asked{}
	files := map[string][]string{}
	posts := map[string]Post{}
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
			Title       string          `json:"title"`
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
		case "start-step":
			if used {
				w.stage(StageResult)
			}
		case "text-start":
			flush()
			if len(running) == 0 {
				w.stage(StageThinking)
				step(Step{})
			}
		case "text-delta":
			size += add(&text, c.Delta, maxText-size)
		case "reasoning-start":
			if len(running) == 0 {
				w.stage(StageThinking)
				step(Step{})
			}
		case "tool-input-start", "tool-input-available":
			flush()
			if c.ToolName == NotForMeTool {
				// No step to show: the message is left.
				out.NotForMe = true
				break
			}
			switch {
			case c.Type == "tool-input-start" && len(running) == 0:
				w.stage(StageThinking)
			case c.Type == "tool-input-available" && c.Title == "":
				w.stage(StageTool)
			}
			if c.ToolName == HereTool {
				out.Here = true
			}
			if c.ToolName == PrivatelyTool {
				out.Private = true
			}
			switch c.ToolName {
			case AskTool:
				questions[c.ToolCallID] = asked(c.Input)
			case SendFilesTool:
				var in struct{ Paths []string }
				_ = json.Unmarshal(c.Input, &in)
				files[c.ToolCallID] = in.Paths
			case PostTool:
				var in Post
				_ = json.Unmarshal(c.Input, &in)
				posts[c.ToolCallID] = in
			default:
				if len(texts) > 0 {
					before, texts = texts, nil
				}
				running[c.ToolCallID] = true
			}
			if u, ok := useOf(c.ToolName, c.Input, made); ok {
				uses[c.ToolCallID] = u
			}
			step(Step{Doing: c.Title})
		case "tool-output-available", "tool-output-error":
			if q := questions[c.ToolCallID]; q != nil && c.Type == "tool-output-available" {
				out.Question = q
			}
			if c.Type == "tool-output-available" {
				out.Files = append(out.Files, files[c.ToolCallID]...)
				out.Files = out.Files[:min(len(out.Files), maxFiles)]
				if p, ok := posts[c.ToolCallID]; ok && len(out.Posts) < maxPosts {
					out.Posts = append(out.Posts, p)
				}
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
			used = true
			if u, ok := uses[c.ToolCallID]; ok && c.Type == "tool-output-available" && w.Uses != nil {
				w.Uses(u)
			}
			if running[c.ToolCallID] {
				delete(running, c.ToolCallID)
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
