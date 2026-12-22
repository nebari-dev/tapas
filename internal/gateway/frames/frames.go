// Package frames serves the Frames the signed-in person may read to the
// browser, for Knowledge (nebari-dev/tapas#487). It reads through the
// built-in Frames connector, by the connector broker's page read, with the
// person's own Frames token: Frames' roles and grants decide what each
// person sees, and the connector policy and the audit row apply as they do
// to an agent's list_frames and get_frame calls.
package frames

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

const (
	listRoute  = "/api/frames"
	frameRoute = "/api/frames/{name}"
)

// The built-in connector's read tools, by their full names on the broker.
const (
	listTool = "frames" + connectors.ToolSeparator + "list_frames"
	getTool  = "frames" + connectors.ToolSeparator + "get_frame"
)

// frameName is a name Frames could have: lowercase letters, digits and
// dashes (Frames' create_frame), at most 100 characters.
var frameName = regexp.MustCompile(`^[a-z0-9-]{1,100}$`)

// listLine is one line of list_frames' answer: "- name@version: description".
var listLine = regexp.MustCompile(`^- ([a-z0-9-]+)@(\S+):\s?(.*)$`)

// inheritsLine starts the line of get_frame's header that names a Frame's
// parents, each "org/name@version", comma-separated.
const inheritsLine = "> Inherits from: "

// maxParentReads is the most Frames one parents=true answer reads get_frame
// for; past it, the rest have no parents and the answer is incomplete.
// parentReaders is how many it reads at once.
const (
	maxParentReads = 100
	parentReaders  = 4
)

// notFound starts get_frame's tool error for a Frame that does not exist
// or that the person may not read; Frames answers both the same.
const notFound = "frame not found"

// Outcome is how a read ended; the same words as the broker's.
type Outcome string

const (
	OutcomeOK           Outcome = "ok"
	OutcomeNotConnected Outcome = "not_connected"
	OutcomeDenied       Outcome = "denied"
	OutcomeUnavailable  Outcome = "unavailable"
	OutcomeFailed       Outcome = "failed"
)

// Read is what one read answered: the tool's first text, and whether it
// was a tool error.
type Read struct {
	Outcome   Outcome
	Text      string
	ToolError bool
}

// Reader reads the built-in Frames connector for a page: the broker in
// production.
type Reader interface {
	// Read calls the read tool name (slug__tool) with args as caller.
	Read(ctx context.Context, caller connectors.Caller, name string, args []byte) Read
}

// API is the Frames routes. A nil Reader means Frames is off: both routes
// answer state off.
type API struct {
	Reader Reader
	// CallerOf is who the browser request in ctx calls connectors as, with
	// the person's own Frames token.
	CallerOf func(context.Context) connectors.Caller
}

// State is how an answer stands.
type State string

const (
	// StateOK: the answer holds what Frames gave.
	StateOK State = "ok"
	// StateOff: Frames is not set up on this platform.
	StateOff State = "off"
	// StateNotConnected: Tapas holds no usable token for the person; they
	// sign in again.
	StateNotConnected State = "not_connected"
	// StateDenied: the connector policy does not let Knowledge read Frames.
	StateDenied State = "denied"
)

// FrameParent is a Frame another one inherits from.
type FrameParent struct {
	Ref     string `json:"ref" doc:"The parent as Frames names it: org/name"`
	Name    string `json:"name" doc:"The parent's name, the part of ref after the last slash"`
	Version string `json:"version" doc:"The parent's version the Frame pins"`
}

// FrameSummary is one Frame in the list.
type FrameSummary struct {
	Name        string        `json:"name" doc:"The Frame's name, which GET /api/frames/{name} reads"`
	Version     string        `json:"version" doc:"Its latest version"`
	Description string        `json:"description" doc:"Its one-line summary"`
	Parents     []FrameParent `json:"parents,omitempty" doc:"With parents=true, the Frames it inherits from, in order; left out when it inherits from none, and always without parents=true"`
}

// FramesList is the list's answer.
type FramesList struct {
	State   State          `json:"state" enum:"ok,off,not_connected,denied" doc:"ok: the answer holds what Frames gave. off: Frames is not set up here. not_connected: sign in to Tapas again. denied: the connector policy does not let Knowledge read Frames"`
	Message string         `json:"message,omitempty" doc:"Why, for any state but ok"`
	Frames  []FrameSummary `json:"frames" doc:"The Frames the person may read, in Frames' order; empty for any state but ok"`
	// Incomplete is true when some Frames' parents could not be read.
	Incomplete bool `json:"incomplete,omitempty" doc:"With parents=true: some Frames' parents could not be read, so the hierarchy may miss links"`
}

type listInput struct {
	Parents bool `query:"parents" doc:"Also read what each Frame inherits from: one get_frame call per Frame, at most 100"`
}

// Frame is one Frame's answer.
type Frame struct {
	State    State  `json:"state" enum:"ok,off,not_connected,denied" doc:"ok: the answer holds what Frames gave. off: Frames is not set up here. not_connected: sign in to Tapas again. denied: the connector policy does not let Knowledge read Frames"`
	Message  string `json:"message,omitempty" doc:"Why, for any state but ok"`
	Name     string `json:"name" doc:"The Frame's name"`
	Markdown string `json:"markdown" doc:"The Frame as Markdown, with what it inherits, as an agent reads it; empty for any state but ok"`
}

type frameInput struct {
	Name string `path:"name" doc:"The Frame's name: lowercase letters, digits and dashes"`
}

const sessionDoc = " Read with your own Frames token, through the built-in Frames connector, as an agent's call is: the " +
	"connector policy is asked and the read is audited. Any API token gets 403: an agent reads Frames through /mcp. " +
	"With Frames off, or no usable token for you, the answer is 200 with a state saying so. 502 when Frames fails."

// Register adds the Frames routes.
func (a *API) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listFrames", Method: http.MethodGet, Path: listRoute,
		Summary: "The Frames you may read (browser session only)",
		Description: "Your organization's Frames that Frames lets you read, with each one's version and summary. With " +
			"parents=true, also what each one inherits from, read from its get_frame answer: one more audited read per Frame, " +
			"at most 100, and incomplete true when some could not be read." + sessionDoc,
		Tags:     []string{"frames"},
		Security: authn.SessionOnly,
		Errors:   []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusBadGateway},
	}, func(ctx context.Context, in *listInput) (*struct{ Body FramesList }, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgFramesPageSessionOnly))
		}
		l, err := a.list(ctx)
		if err != nil {
			return nil, err
		}
		if in.Parents && l.State == StateOK {
			a.withParents(ctx, &l)
		}
		return &struct{ Body FramesList }{Body: l}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "getFrame", Method: http.MethodGet, Path: frameRoute,
		Summary: "One Frame as Markdown (browser session only)",
		Description: "The Frame with what it inherits, as get_frame composes it for an agent. 404 for a Frame that does not exist " +
			"or that you may not read; Frames answers both the same. 422 for a name no Frame can have." + sessionDoc,
		Tags:     []string{"frames"},
		Security: authn.SessionOnly,
		Errors:   []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusBadGateway},
	}, func(ctx context.Context, in *frameInput) (*struct{ Body Frame }, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgFramesPageSessionOnly))
		}
		if !frameName.MatchString(in.Name) {
			return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgFrameName))
		}
		f, err := a.frame(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		return &struct{ Body Frame }{Body: f}, nil
	})
}

// list reads list_frames for the person.
func (a *API) list(ctx context.Context) (FramesList, error) {
	if a.Reader == nil {
		return FramesList{State: StateOff, Message: reasons.Msg(reasons.MsgFramesPageOff), Frames: []FrameSummary{}}, nil
	}
	r := a.Reader.Read(ctx, a.CallerOf(ctx), listTool, []byte(`{}`))
	if state, msg, done := notRead(r); done {
		return FramesList{State: state, Message: msg, Frames: []FrameSummary{}}, nil
	}
	if r.Outcome != OutcomeOK || r.ToolError {
		slog.Warn("frames.page_list_failed", "outcome", r.Outcome, "toolError", r.ToolError)
		return FramesList{}, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgFramesPageFailed))
	}
	return FramesList{State: StateOK, Frames: summaries(r.Text)}, nil
}

// frame reads get_frame for the person.
func (a *API) frame(ctx context.Context, name string) (Frame, error) {
	if a.Reader == nil {
		return Frame{State: StateOff, Message: reasons.Msg(reasons.MsgFramesPageOff), Name: name}, nil
	}
	r := a.Reader.Read(ctx, a.CallerOf(ctx), getTool, []byte(`{"name":"`+name+`"}`))
	if state, msg, done := notRead(r); done {
		return Frame{State: state, Message: msg, Name: name}, nil
	}
	if r.Outcome == OutcomeOK && r.ToolError && strings.HasPrefix(r.Text, notFound) {
		return Frame{}, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgFrameNotFound, name))
	}
	if r.Outcome != OutcomeOK || r.ToolError {
		slog.Warn("frames.page_get_failed", "outcome", r.Outcome, "toolError", r.ToolError)
		return Frame{}, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgFramesPageFailed))
	}
	return Frame{State: StateOK, Name: name, Markdown: r.Text}, nil
}

// withParents fills in each Frame's parents from its get_frame answer, a
// few at a time. A Frame whose read fails, or past maxParentReads, keeps
// none, and l is marked incomplete.
func (a *API) withParents(ctx context.Context, l *FramesList) {
	caller := a.CallerOf(ctx)
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		slot = make(chan struct{}, parentReaders)
	)
	for i := range l.Frames {
		if i >= maxParentReads {
			l.Incomplete = true
			break
		}
		wg.Add(1)
		slot <- struct{}{}
		go func(f *FrameSummary) {
			defer func() { <-slot; wg.Done() }()
			r := a.Reader.Read(ctx, caller, getTool, []byte(`{"name":"`+f.Name+`"}`))
			if r.Outcome != OutcomeOK || r.ToolError {
				mu.Lock()
				l.Incomplete = true
				mu.Unlock()
				return
			}
			f.Parents = parents(r.Text)
		}(&l.Frames[i])
	}
	wg.Wait()
	if l.Incomplete {
		slog.Warn("frames.page_parents_incomplete", "frames", len(l.Frames))
	}
}

// parents are the Frames get_frame's answer md says it inherits from, from
// its header's "> Inherits from:" line; none when the header has no such
// line. The header ends at the first heading after the title.
func parents(md string) []FrameParent {
	out := []FrameParent{}
	for line := range strings.Lines(md) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "## ") {
			break
		}
		list, ok := strings.CutPrefix(line, inheritsLine)
		if !ok {
			continue
		}
		for part := range strings.SplitSeq(list, ",") {
			ref, version, found := strings.Cut(strings.TrimSpace(part), "@")
			if !found || ref == "" {
				continue
			}
			name := ref[strings.LastIndex(ref, "/")+1:]
			out = append(out, FrameParent{Ref: ref, Name: name, Version: version})
		}
	}
	return out
}

// notRead is the state of a read that did not reach Frames' answer, and
// done true; done is false for an answer or a failure.
func notRead(r Read) (State, string, bool) {
	switch r.Outcome {
	case OutcomeNotConnected:
		return StateNotConnected, reasons.Msg(reasons.MsgFramesPageSignIn), true
	case OutcomeDenied:
		return StateDenied, reasons.Msg(reasons.MsgFramesPageDenied), true
	case OutcomeUnavailable:
		return StateOff, reasons.Msg(reasons.MsgFramesPageOff), true
	}
	return "", "", false
}

// summaries are the Frames of list_frames' answer text, one per line that
// reads "- name@version: description". Other lines, such as the sentence
// Frames answers when there are none, are not Frames.
func summaries(text string) []FrameSummary {
	out := []FrameSummary{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		m := listLine.FindStringSubmatch(line)
		if m == nil {
			if strings.HasPrefix(line, "- ") {
				slog.Warn("frames.page_list_line_unread")
			}
			continue
		}
		out = append(out, FrameSummary{Name: m[1], Version: m[2], Description: strings.TrimSpace(m[3])})
	}
	return out
}
