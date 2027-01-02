// Package chat serves the /api/chat routes: chat with pi, for the signed-in
// person only, through their own chat app (a template of kind "chat"),
// whose pod runs the chat bridge (internal/chatbridge).
//
// The gateway finds the caller's chat app among their own apps and never
// takes an app or an owner from the request, so no one reaches another
// person's chat. An app's or job's own API token is refused: chat is the
// person's.
//
// The chat pod runs code as its owner (pi's tool calls), so its answers are
// not trusted to be well formed: the gateway sets its own content types,
// re-encodes each JSON answer from its known fields, and passes the reply
// stream on one event at a time, each a JSON object of a known chunk type.
package chat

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
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/controller/workspace"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/namespaces"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/gateway/streams"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// Route is where the chat API lives.
const Route = "/api/chat"

// Kind is the template kind of a chat app.
const Kind = "chat"

// API serves the chat routes.
type API struct {
	DB *store.Store
	// Off is chat turned off (chat.enabled false): the status says so and
	// every other route answers 404.
	Off bool
	// StartOnHome is chat.startOnHome: the status tells the UI to start a
	// stopped chat app when Home opens.
	StartOnHome bool
	// Roles binds groups to roles, for whether a person may use a chat
	// template.
	Roles config.Roles
	// Addr is the host:port where an app's server listens (the executor's).
	// Nil answers every chat request with 503.
	Addr func(ctx context.Context, ref workload.Ref, port int32) (string, error)
	// Streams caps the replies one person streams at once, with the logs
	// they follow. Nil is no cap.
	Streams *streams.Limit
	// Activity records chat as use of the chat app, for "Stop when idle".
	// Nil records nothing.
	Activity *activity.Tracker
	// Models is the models a message may name: the admin's allowed agent
	// models now (apps.AgentConfig.Models). Nil, or an empty answer, allows
	// none: a message then names no model.
	Models func(ctx context.Context) []string
	// Homes saves uploads into the person's home and deletes a deleted
	// conversation's. Nil answers an upload with 503.
	Homes Homes
	// Usage reads how full a home is, so an upload to a home held to its
	// size is refused before it is written when there is no room. Nil skips
	// the check: the write still fails on a full home.
	Usage storage.HomeUsages
	// Namespaces says which namespace a person's home is in.
	Namespaces *namespaces.Finder
	// UploadLimit is the most one uploaded file may be (chat.uploadBytes);
	// zero is DefaultUploadLimit.
	UploadLimit int64
	// UploadReadTimeout is how long an upload may take to send its body
	// (api.limits.uploadReadTimeout), in place of bodyReadTimeout.
	UploadReadTimeout time.Duration
	// RequestCap is the most one request to the model may be
	// (ai.agent.maxRequestBytes): a message's images that would not fit with
	// the conversation are refused. Zero does not check.
	RequestCap int64
	// Frames is whether agents reach the organization's Frames: a chat app
	// whose template sets agentFrames then has /frames and /frame.
	Frames bool
	// StartChannel makes or starts the caller's app that works for the Slack
	// channel place (apps.Workspaces.StartChannel); the app is nil while its
	// volume is being made. Nil answers no channel.
	StartChannel func(ctx context.Context, place string) (model.Channel, *model.App, error)
	// OwnSignInOnly reports whether the caller's agents have no model but one
	// they signed in to themselves (apps.Workspaces.OwnSignInOnly), which
	// answers no public question. Nil does not know.
	OwnSignInOnly func(ctx context.Context) (bool, error)
	// Client calls the chat app. Nil is a client of its own.
	Client *http.Client
	Log    *slog.Logger

	// watching holds the chat apps (by id) asked at each flush whether a
	// reply nobody follows is still running.
	watching sync.Map
}

// ChatStatus is whether the person may chat, and the state of their chat
// app. The UI opens Home on the chat when Enabled, and creates or starts
// the app on the first message. With StartOnHome, Home starts a stopped
// app in the background, and the composer makes it ready on focus.
type ChatStatus struct {
	Enabled bool `json:"enabled" doc:"Chat is on and the person may use a chat template"`
	// Template is the chat template to create the person's chat app from;
	// empty when Enabled is false.
	Template string `json:"template,omitempty"`
	// StartOnHome is set when Home starts a stopped chat app in the
	// background (chat.startOnHome); false when Enabled is false.
	StartOnHome bool `json:"startOnHome,omitempty" doc:"Home starts your stopped chat app in the background"`
	// App is the person's chat app, the running one first; absent when they
	// have none.
	App *ChatAppState `json:"app,omitempty"`
}

// ChatAppState is the person's chat app.
type ChatAppState struct {
	Name  string `json:"name" doc:"The app's short name, as in /api/workspaces/{name}"`
	Phase string `json:"phase"`
}

type statusOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         ChatStatus
}

// ChatConversation is a saved conversation.
type ChatConversation struct {
	ID        string    `json:"id" doc:"The conversation's id, a UUID"`
	Title     string    `json:"title" doc:"The conversation's name, or the start of its first message"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ChatUsage is the token counts of a reply.
type ChatUsage struct {
	InputTokens      int `json:"inputTokens"`
	OutputTokens     int `json:"outputTokens"`
	ReasoningTokens  int `json:"reasoningTokens"`
	CacheReadTokens  int `json:"cacheReadTokens"`
	CacheWriteTokens int `json:"cacheWriteTokens"`
	TotalTokens      int `json:"totalTokens"`
}

// ChatMessageMetadata is a reply's metadata.
type ChatMessageMetadata struct {
	Usage ChatUsage `json:"usage"`
	Model string    `json:"model,omitempty" doc:"The model that answered, as pi names it"`
}

// ChatMessage is a message as the AI SDK's useChat keeps it (a UIMessage).
type ChatMessage struct {
	ID       string               `json:"id"`
	Role     string               `json:"role" enum:"user,assistant"`
	Parts    []map[string]any     `json:"parts" doc:"The AI SDK's message parts: text, reasoning, step-start and dynamic-tool"`
	Metadata *ChatMessageMetadata `json:"metadata,omitempty"`
}

// ChatHistory is a conversation's messages.
type ChatHistory struct {
	ID       string        `json:"id"`
	Messages []ChatMessage `json:"messages"`
	// Replying is a reply streaming now: the messages end with the one it
	// answers, and GET .../stream follows the reply from its start.
	Replying bool `json:"replying,omitempty" doc:"A reply is streaming now. The messages end with the one it answers; GET .../stream follows the reply from its start."`
}

// partTypes are the message parts passed on; others are left out.
// chatbridge.NotePart says what a command with no reply did, and
// chatbridge.NoAnswerPart that a reply ended with no answer; each is passed
// on as its note alone (note).
var partTypes = []string{"text", "reasoning", "step-start", "dynamic-tool", chatbridge.NotePart, chatbridge.NoAnswerPart}

// notes are the part and chunk types that carry only a note.
var notes = []string{chatbridge.NotePart, chatbridge.NoAnswerPart}

// chunkTypes are the stream chunks passed on; others are left out.
var chunkTypes = []string{
	"start", "finish", "abort", "error", "message-metadata", "start-step", "finish-step",
	"text-start", "text-delta", "text-end", "reasoning-start", "reasoning-delta", "reasoning-end",
	"tool-input-start", "tool-input-delta", "tool-input-available", "tool-input-error",
	"tool-output-available", "tool-output-error", chatbridge.NotePart, chatbridge.NoAnswerPart,
}

// ChatCommand is a slash command the chat has, besides those the composer
// runs itself.
type ChatCommand struct {
	Name        string `json:"name" doc:"What follows the slash; a skill's starts with skill:"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source" enum:"prompt,skill,extension" doc:"A prompt template, a skill, or an extension's command"`
}

type commandsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Items []ChatCommand `json:"items"`
	}
}

// commandName is a slash command's name as the list passes it on.
var commandName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]{0,99}$`)

// maxDescription is the most characters of a command's description the
// list passes on: its first line.
const maxDescription = 300

// framesCommands are the chat's own prompt templates for Frames
// (pod/files/agents/chat-prompts), listed and taken only where its chat app
// reaches Frames.
var framesCommands = []string{"frames", "frame"}

// note is a note part or chunk (one of notes), re-encoded with its type
// and its one known field: nil when it has none.
func note(m map[string]any) map[string]any {
	d, _ := m["data"].(map[string]any)
	n, ok := d["note"].(string)
	if !ok || n == "" {
		return nil
	}
	return map[string]any{"type": m["type"], "data": map[string]any{"note": n}}
}

type idInput struct {
	ID string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$" doc:"The conversation's id: a UUID in lower case. A new id starts a new conversation."`
}

type sendInput struct {
	ID   string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$" doc:"The conversation's id: a UUID in lower case. A new id starts a new conversation."`
	Body struct {
		Text          string   `json:"text" minLength:"1" maxLength:"100000" doc:"The message. Only the new message is sent: pi keeps the conversation."`
		Files         []string `json:"files,omitempty" maxItems:"20" doc:"Files of your home folder that go with the message, by their path in it: an upload's path, the text read from an upload (its text), or any file you have there. Pi gets them listed after the text and opens them itself."`
		Images        []string `json:"images,omitempty" maxItems:"4" doc:"Those of files the model sees as images with the text: PNG, JPEG, GIF or WebP files of at most 5 MiB, on a model that takes images (imageModels in GET /api/ai/agent)."`
		Model         string   `json:"model,omitempty" maxLength:"200" doc:"The model that answers: one of models in GET /api/ai/agent. The conversation stays on it until a message names another. Left out, the conversation's model does not change."`
		ConnectorsOff []string `json:"connectorsOff,omitempty" maxItems:"100" doc:"The connectors, by slug, pi does not use while it answers this message. Every message says its own: left out, pi may use every connector you connected."`
	}
}

type listOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Items []ChatConversation `json:"items"`
	}
}

type historyOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         ChatHistory
}

// maxAnswer bounds a JSON answer read from the chat app.
const maxAnswer = 32 << 20

// maxEvent bounds one event of a reply's stream.
const maxEvent = 16 << 20

// maxHeader bounds the headers of an answer of the chat app.
const maxHeader = 64 << 10

// callWait bounds a call that is not a reply's stream. Loading a
// conversation can start pi for it, which takes a few seconds.
const callWait = time.Minute

// Register adds the chat routes.
func (a *API) Register(api huma.API) {
	if a.Client == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxResponseHeaderBytes = maxHeader
		a.Client = &http.Client{Transport: tr}
	}
	if a.Log == nil {
		a.Log = slog.Default()
	}
	tags := []string{"chat"}
	huma.Register(api, huma.Operation{
		OperationID: "getChatStatus", Method: http.MethodGet, Path: Route + "/status",
		Summary: "Whether you may chat with pi, and your chat app", Tags: tags,
		Description: "Enabled is false when an admin turned chat off or you may use no chat template. " +
			"The app is absent until it is created.",
		Errors: []int{http.StatusForbidden},
	}, a.status)
	huma.Register(api, huma.Operation{
		OperationID: "listChatConversations", Method: http.MethodGet, Path: Route + "/conversations",
		Summary: "Your saved conversations with pi, the most recent first", Tags: tags,
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusBadGateway},
	}, a.list)
	huma.Register(api, huma.Operation{
		OperationID: "getChatConversation", Method: http.MethodGet, Path: Route + "/conversations/{id}",
		Summary: "A conversation's messages, read back from pi", Tags: tags,
		Description: "Messages as the AI SDK's useChat keeps them (UIMessage). Pi's system prompt and any message " +
			"that is not the person's or the assistant's are left out.",
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests, http.StatusBadGateway},
	}, a.get)
	send := huma.Operation{
		OperationID: "sendChatMessage", Method: http.MethodPost, Path: Route + "/conversations/{id}/messages",
		Summary: "Send a message and stream pi's reply", Tags: tags,
		Description: "The reply is the AI SDK's UI message stream (server-sent events, protocol v1), which useChat reads. " +
			"A message to a new id starts a conversation. A message while a reply streams is refused (409). " +
			"With model, that model answers, and the conversation's later messages too; a model the admin does not " +
			"allow is refused (422), and one the chat app has not learned of yet is refused (409) until the app restarts. " +
			"With connectorsOff, pi is not told of those connectors' tools while it answers, and a call to one is blocked; " +
			"a chat app that cannot do this yet refuses the message (409) until it restarts. " +
			"With files, pi gets those files of your home folder listed after the text, which any chat app reads.",
		MaxBodyBytes: 6*chatbridge.MaxMessage + 1024,
		Errors:       []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusBadGateway},
		Responses: map[string]*huma.Response{"200": {
			Description: "Server-sent events, each one chunk of the UI message stream, ending with data: [DONE]",
			Content:     map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: "string"}}},
		}},
	}
	if a.Streams != nil {
		send = a.Streams.Op(api, send)
	}
	huma.Register(api, send, a.send)
	resume := huma.Operation{
		OperationID: "resumeChatReply", Method: http.MethodGet, Path: Route + "/conversations/{id}/stream",
		Summary: "Follow the reply that is streaming, from its start", Tags: tags,
		Description: "After a reload or a dropped connection: the reply streaming now, from its start, as the same " +
			"UI message stream as sending a message gives. 204 when nothing is streaming, or your chat app is not running.",
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusBadGateway},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "Server-sent events, each one chunk of the UI message stream, ending with data: [DONE]",
				Content:     map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: "string"}}},
			},
			"204": {Description: "Nothing is streaming"},
		},
	}
	if a.Streams != nil {
		resume = a.Streams.Op(api, resume)
	}
	huma.Register(api, resume, a.resume)
	huma.Register(api, huma.Operation{
		OperationID: "stopChatReply", Method: http.MethodPost, Path: Route + "/conversations/{id}/stop",
		Summary: "Stop the reply that is streaming", Tags: tags, DefaultStatus: http.StatusNoContent,
		Description: "Pi stops, and the reply's stream ends with its finish. Nothing streaming is not an error.",
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusBadGateway},
	}, a.stop)
	huma.Register(api, huma.Operation{
		OperationID: "deleteChatConversation", Method: http.MethodDelete, Path: Route + "/conversations/{id}",
		Summary: "Delete a conversation", Tags: tags, DefaultStatus: http.StatusNoContent,
		Description: "Pi stops for it and its saved session is removed from your chat app; it cannot be brought back. " +
			"A conversation pi is replying in is refused (409): stop the reply first. Your chat app must run. " +
			"Its uploads (chat-uploads/{id}/ in your home folder) are deleted too.",
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusBadGateway},
	}, a.remove)
	huma.Register(api, huma.Operation{
		OperationID: "listChatCommands", Method: http.MethodGet, Path: Route + "/commands",
		Summary: "The slash commands pi has in your chat", Tags: tags,
		Description: "Pi's prompt templates, skills and extension commands in your chat app, which a message starting " +
			"with / and the name runs. /frames and /frame are listed only where your chat reaches Frames. " +
			"The commands the chat runs itself (/new, /clear, /compact, /model, /name, /remember) are not listed. " +
			"Your chat app must run.",
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests, http.StatusBadGateway},
	}, a.commands)
	a.registerUploads(api, tags)
}

// chatProblem is a chat problem whose reason is its message code
// (ChatNotRunning, ChatBusy and so on), so a client can tell apart answers
// that share a status without reading the title.
func chatProblem(status int, code reasons.MessageCode) *problem.Details {
	p := problem.New(status, reasons.Msg(code))
	p.Reason = string(code)
	return p
}

// target is the caller's chat app and where its bridge listens.
type target struct {
	app  model.App
	tpl  *model.Template
	base string
}

// frames reports whether t's chat reaches Frames.
func (a *API) frames(t target) bool {
	return a.Frames && t.tpl != nil && t.tpl.Spec.AgentFrames
}

// findApp finds the caller's chat app: their own app of a chat template,
// the running one first. It never looks at anyone else's apps. Nil when
// they have none.
func (a *API) findApp(ctx context.Context) (*model.App, *model.Template, error) {
	owner := authn.User(ctx).ID
	apps, err := a.DB.Apps().List(ctx, owner, false)
	if err != nil {
		return nil, nil, problem.Internal("listing apps", err)
	}
	kinds := map[string]*model.Template{}
	var found *model.App
	var tpl *model.Template
	for i := range apps {
		app := &apps[i]
		if app.Owner != owner {
			continue
		}
		t, seen := kinds[app.Template]
		if !seen {
			got, err := a.DB.Templates().Get(ctx, app.Template)
			if err == nil {
				t = &got
			}
			kinds[app.Template] = t
		}
		if t == nil || t.Spec.Kind != Kind {
			continue
		}
		if found == nil || (app.Status.Phase == "Running" && found.Status.Phase != "Running") {
			found, tpl = app, t
		}
	}
	return found, tpl, nil
}

// refuse is the refusal of a chat request that is not the person's own, or
// comes while chat is off; nil otherwise.
func (a *API) refuse(ctx context.Context) error {
	if authn.ViaAppToken(ctx) {
		return chatProblem(http.StatusForbidden, reasons.MsgChatNotForAppTokens)
	}
	if a.Off {
		return chatProblem(http.StatusNotFound, reasons.MsgChatOff)
	}
	return nil
}

// chatApp is the caller's running chat app and where its bridge listens.
func (a *API) chatApp(ctx context.Context) (target, error) {
	if err := a.refuse(ctx); err != nil {
		return target{}, err
	}
	if a.Addr == nil {
		return target{}, problem.Unavailable()
	}
	channel, there := ctx.Value(channelKey{}).(inChannel)
	find := a.findApp
	if there {
		find = a.channelApp
	}
	found, tpl, err := find(ctx)
	if err != nil {
		return target{}, err
	}
	switch {
	case found == nil:
		return target{}, chatProblem(http.StatusNotFound, reasons.MsgChatNoApp)
	case found.Status.Phase != "Running" && found.Paused:
		return target{}, chatProblem(http.StatusConflict, reasons.MsgChatNotRunning)
	case found.Status.Phase == "Starting":
		return target{}, errors.Join(chatProblem(http.StatusConflict, reasons.MsgChatNotRunning), errStarting)
	case found.Status.Phase != "Running":
		return target{}, errors.Join(chatProblem(http.StatusConflict, reasons.MsgChatNotRunning), ErrAway)
	}
	addr, err := a.Addr(ctx, workspace.RefOf(found), workspace.AppPortOf(found, tpl))
	if err != nil {
		a.Log.Warn("chat app address", "app", found.ID, "error", err)
		return target{}, chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable)
	}
	if there && !a.worksFor(ctx, "http://"+addr, channel.id) {
		return target{}, errors.Join(chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable), ErrAway)
	}
	if a.Activity != nil {
		a.Activity.Touch(found.ID)
	}
	return target{app: *found, tpl: tpl, base: "http://" + addr}, nil
}

func (a *API) status(ctx context.Context, _ *struct{}) (*statusOutput, error) {
	out := &statusOutput{CacheControl: "no-store"}
	if authn.ViaAppToken(ctx) {
		return nil, chatProblem(http.StatusForbidden, reasons.MsgChatNotForAppTokens)
	}
	if a.Off {
		return out, nil
	}
	tpls, err := a.DB.Templates().List(ctx)
	if err != nil {
		return nil, problem.Internal("listing templates", err)
	}
	u := authn.User(ctx)
	roles := authz.RolesOf(u, a.Roles)
	for i := range tpls {
		t := &tpls[i]
		if t.Spec.Kind == Kind && authz.Decide(u, roles, authz.ActUseTemplate, authz.Object{Template: t}).Allowed {
			out.Body.Enabled, out.Body.Template, out.Body.StartOnHome = true, t.Name, a.StartOnHome
			break
		}
	}
	if !out.Body.Enabled {
		return out, nil
	}
	app, _, err := a.findApp(ctx)
	if err != nil {
		return nil, err
	}
	if app != nil {
		out.Body.App = &ChatAppState{Name: app.Name, Phase: app.Status.Phase}
	}
	return out, nil
}

// do sends req to a chat app and goes nowhere the answer sends it: what
// listens in the pod may be a program an agent wrote, and the gateway reaches
// every person's agent. A redirect is an answer like any other, and no good one.
func (a *API) do(req *http.Request) (*http.Response, error) {
	c := *a.Client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c.Do(req)
}

// call is request, whose answer counts against what a channel's app may send.
func (a *API) call(ctx context.Context, t target, method, path string, body any) (*http.Response, error) {
	in, ok := ctx.Value(channelKey{}).(inChannel)
	if ok && in.left.Load() < 0 {
		a.Log.Warn("a channel's app sent too much", "app", t.app.ID)
		return nil, chatProblem(http.StatusConflict, reasons.MsgChatUnavailable)
	}
	resp, err := a.request(ctx, t, method, path, body)
	if ok && err == nil {
		resp.Body = bounded{resp.Body, in}
	}
	return resp, err
}

// request sends a request to the chat app's bridge. An answer that is not
// 2xx is returned as the problem it stands for.
func (a *API) request(ctx context.Context, t target, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.base+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.do(req)
	if err != nil {
		if ctx.Err() == nil {
			a.Log.Warn("chat app did not answer", "app", t.app.ID, "error", err)
		}
		return nil, errors.Join(chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable), ErrAway)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	// A chat app started before an update of Tapas runs the bridge it was
	// started with, which has no route a newer gateway may call (deleting a
	// conversation): a restart brings the new one. What the bridge itself does
	// not find has a code.
	var e chatbridge.Error
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotFound && e.Code == "" {
		return nil, chatProblem(http.StatusConflict, reasons.MsgChatAppOutdated)
	}
	switch e.Code {
	case chatbridge.CodeNotFound:
		return nil, chatProblem(http.StatusNotFound, reasons.MsgChatNotFound)
	case chatbridge.CodeBusy:
		return nil, chatProblem(http.StatusConflict, reasons.MsgChatBusy)
	case chatbridge.CodeTooMany:
		return nil, chatProblem(http.StatusTooManyRequests, reasons.MsgChatTooMany)
	case chatbridge.CodeNoModel:
		return nil, chatProblem(http.StatusConflict, reasons.MsgChatModelUnavailable)
	case chatbridge.CodeNoConnectors:
		return nil, chatProblem(http.StatusConflict, reasons.MsgChatAppOutdated)
	case chatbridge.CodeBadRequest:
		return nil, problem.FieldError("text", reasons.MsgChatMessageInvalid, chatbridge.MaxMessage)
	case chatbridge.CodeNoImages:
		return nil, chatProblem(http.StatusConflict, reasons.MsgChatNoImages)
	case chatbridge.CodeImageInvalid:
		return nil, problem.FieldError("images", reasons.MsgChatImageInvalid)
	case chatbridge.CodeImageTooLarge:
		return nil, chatProblem(http.StatusRequestEntityTooLarge, reasons.MsgChatImageTooLarge)
	case chatbridge.CodeImagesNoRoom:
		return nil, chatProblem(http.StatusRequestEntityTooLarge, reasons.MsgChatImagesNoRoom)
	}
	a.Log.Warn("chat app refused", "app", t.app.ID, "status", resp.StatusCode, "code", e.Code)
	return nil, chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable)
}

// decode reads a JSON answer of the chat app into v.
func decode(resp *http.Response, v any) error {
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(v); err != nil {
		return chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable)
	}
	return nil
}

func (a *API) list(ctx context.Context, _ *struct{}) (*listOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/conversations", nil)
	if err != nil {
		return nil, err
	}
	var in chatbridge.ConversationList
	if err := decode(resp, &in); err != nil {
		return nil, err
	}
	out := &listOutput{CacheControl: "no-store"}
	out.Body.Items = []ChatConversation{}
	for _, c := range in.Items {
		if chatbridge.ValidID(c.ID) {
			out.Body.Items = append(out.Body.Items, ChatConversation{ID: c.ID, Title: c.Title, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt})
		}
	}
	return out, nil
}

func (a *API) get(ctx context.Context, in *idInput) (*historyOutput, error) {
	h, err := a.History(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	return &historyOutput{CacheControl: "no-store", Body: h}, nil
}

// conversationID is a conversation's id: a UUID in lower case.
var conversationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// History is the caller's own conversation id, read back from their chat
// app as GET /api/chat/conversations/{id} answers it. An id that is not a
// conversation's is 422; its errors are that route's, as problems.
func (a *API) History(ctx context.Context, id string) (ChatHistory, error) {
	if !conversationID.MatchString(id) {
		return ChatHistory{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgInvalidRequest))
	}
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return ChatHistory{}, err
	}
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/conversations/"+id, nil)
	if err != nil {
		return ChatHistory{}, err
	}
	var h chatbridge.History
	if err := decode(resp, &h); err != nil {
		return ChatHistory{}, err
	}
	out := ChatHistory{ID: id, Messages: []ChatMessage{}, Replying: h.Replying}
	for _, m := range h.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		cm := ChatMessage{ID: m.ID, Role: m.Role, Parts: []map[string]any{}}
		for _, p := range m.Parts {
			typ, _ := p["type"].(string)
			switch {
			case slices.Contains(notes, typ):
				if n := note(p); n != nil {
					cm.Parts = append(cm.Parts, n)
				}
			case slices.Contains(partTypes, typ):
				cm.Parts = append(cm.Parts, p)
			}
		}
		if m.Role == "user" {
			// The files the person sent, listed after the text pi read.
			cm.Parts = fileParts(cm.Parts)
		}
		if m.Metadata != nil {
			u := m.Metadata.Usage
			cm.Metadata = &ChatMessageMetadata{Model: m.Metadata.Model, Usage: ChatUsage{
				InputTokens: u.Input, OutputTokens: u.Output, ReasoningTokens: u.Reasoning,
				CacheReadTokens: u.CacheRead, CacheWriteTokens: u.CacheWrite, TotalTokens: u.Total,
			}}
		}
		out.Messages = append(out.Messages, cm)
	}
	return out, nil
}

func (a *API) commands(ctx context.Context, _ *struct{}) (*commandsOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/commands", nil)
	if err != nil {
		return nil, err
	}
	var in chatbridge.SlashCommandList
	if err := decode(resp, &in); err != nil {
		return nil, err
	}
	out := &commandsOutput{CacheControl: "no-store"}
	out.Body.Items = []ChatCommand{}
	for _, c := range in.Items {
		switch {
		case !commandName.MatchString(c.Name), strings.HasPrefix(c.Name, chatbridge.ReservedPrefix),
			!slices.Contains([]string{"prompt", "skill", "extension"}, c.Source),
			slices.Contains(framesCommands, c.Name) && !a.frames(t):
			continue
		}
		d, _, _ := strings.Cut(strings.TrimSpace(c.Description), "\n")
		if r := []rune(d); len(r) > maxDescription {
			d = strings.TrimSpace(string(r[:maxDescription-1])) + "…"
		}
		out.Body.Items = append(out.Body.Items, ChatCommand{Name: c.Name, Description: d, Source: c.Source})
	}
	return out, nil
}

// Stop stops the reply the caller's own chat app writes in the conversation
// id; that none is written is not an error.
func (a *API) Stop(ctx context.Context, id string) error {
	_, err := a.stop(ctx, &idInput{ID: id})
	return err
}

func (a *API) stop(ctx context.Context, in *idInput) (*struct{}, error) {
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := a.call(ctx, t, http.MethodPost, "/v1/conversations/"+in.ID+"/stop", nil)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	return nil, nil
}

// Forget deletes the caller's conversation id, one with no uploads, whose
// reply it stops first. It tries again while the chat app is away or the
// conversation busy, until ctx ends.
func (a *API) Forget(ctx context.Context, id string) error {
	for {
		err := a.forget(ctx, id)
		var d *problem.Details
		later := errors.As(err, &d) && (d.Status >= 500 || reasons.MessageCode(d.Reason) == reasons.MsgChatBusy)
		if err == nil || !later && !errors.Is(err, ErrAway) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(rejoinEvery):
		}
	}
}

func (a *API) forget(ctx context.Context, id string) error {
	if _, err := a.stop(ctx, &idInput{ID: id}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return err
	}
	resp, err := a.call(ctx, t, http.MethodDelete, "/v1/conversations/"+id, nil)
	var d *problem.Details
	if errors.As(err, &d) && reasons.MessageCode(d.Reason) == reasons.MsgChatNotFound {
		return nil
	}
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (a *API) remove(ctx context.Context, in *idInput) (*struct{}, error) {
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	t, err := a.chatApp(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := a.call(ctx, t, http.MethodDelete, "/v1/conversations/"+in.ID, nil)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	// Its uploads go with it. A person who may have no home has none.
	if ns, err := a.home(ctx); err == nil {
		a.removeUploads(authn.User(ctx).ID, ns, in.ID)
	}
	if err := a.DB.SlackFiles().DeleteIn(ctx, authn.User(ctx).ID, in.ID); err != nil {
		// They are over within a week, and deleted at someone's next message.
		a.Log.Warn("forget a conversation's Slack files", "conversation", in.ID, "err", err)
	}
	return nil, nil
}

func (a *API) send(ctx context.Context, in *sendInput) (*huma.StreamResponse, error) {
	if strings.TrimSpace(in.Body.Text) == "" {
		return nil, problem.FieldError("text", reasons.MsgChatMessageInvalid, chatbridge.MaxMessage)
	}
	// Only a model the admin allows now is passed on: the chat app would
	// take any name its pi was once given.
	if m := in.Body.Model; m != "" && (a.Models == nil || !slices.Contains(a.Models(ctx), m)) {
		return nil, problem.FieldError("model", reasons.MsgChatModelNotAllowed)
	}
	for i, slug := range in.Body.ConnectorsOff {
		if !connectors.ValidSlug(slug) {
			return nil, problem.FieldError(fmt.Sprintf("connectorsOff[%d]", i), reasons.MsgConnectorSlugInvalid)
		}
	}
	if err := checkText(in.Body.Text); err != nil {
		return nil, err
	}
	if err := checkFiles(in.Body.Files); err != nil {
		return nil, err
	}
	if err := checkImages(in.Body.Files, in.Body.Images); err != nil {
		return nil, err
	}
	text := withFiles(in.Body.Text, in.Body.Files)
	if utf8.RuneCountInString(text) > chatbridge.MaxMessage {
		return nil, problem.FieldError("text", reasons.MsgChatMessageInvalid, chatbridge.MaxMessage)
	}
	t, resp, err := a.deliver(ctx, in.ID,
		chatbridge.SendBody{Text: text, Model: in.Body.Model, ConnectorsOff: in.Body.ConnectorsOff, Images: in.Body.Images}, false)
	if err != nil {
		return nil, err
	}
	return a.relayed(t, resp)
}

// checkText refuses a message whose text is a command the chat keeps for
// itself or a /name with a title that does not fit.
func checkText(text string) error {
	if chatbridge.Reserved(text) {
		return problem.FieldError("text", reasons.MsgChatCommandReserved)
	}
	if _, isName, ok := chatbridge.Title(text); isName && !ok {
		return problem.FieldError("text", reasons.MsgChatTitleInvalid, chatbridge.MaxTitle)
	}
	return nil
}

// deliver sends body, a checked message, to the conversation id of the
// caller's own running chat app, and returns the app and the answer, whose
// body the caller closes. A Frames command is refused where the app does
// not reach Frames. public sends it to an agent with no access of the
// caller's.
func (a *API) deliver(ctx context.Context, id string, body chatbridge.SendBody, public bool) (target, *http.Response, error) {
	t, err := a.chatApp(ctx)
	if err != nil {
		return target{}, nil, err
	}
	if slices.Contains(framesCommands, chatbridge.CommandName(body.Text)) && !a.frames(t) {
		return target{}, nil, problem.FieldError("text", reasons.MsgChatFramesOff)
	}
	body.RequestCap = a.RequestCap
	to := "/v1/conversations/"
	if public {
		to = "/v1/public/"
	}
	resp, err := a.call(ctx, t, http.MethodPost, to+id+"/messages", body)
	return t, resp, err
}

// nothing answers 204: no reply to follow.
var nothing = &huma.StreamResponse{Body: func(hc huma.Context) { hc.SetStatus(http.StatusNoContent) }}

func (a *API) resume(ctx context.Context, in *idInput) (*huma.StreamResponse, error) {
	t, err := a.chatApp(ctx)
	if err != nil {
		// No chat app, or one that is not running, has no reply streaming.
		var se huma.StatusError
		if errors.As(err, &se) && (se.GetStatus() == http.StatusNotFound || se.GetStatus() == http.StatusConflict) && a.refuse(ctx) == nil {
			return nothing, nil
		}
		return nil, err
	}
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/conversations/"+in.ID+"/stream", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNoContent {
		resp.Body.Close()
		return nothing, nil
	}
	return a.relayed(t, resp)
}

// relayed passes the bridge's stream resp on to the browser, the chat app
// counted in use for as long as it lasts. A reply goes on in the chat app
// when the browser leaves; it is then counted in use until it ends (watch).
func (a *API) relayed(t target, resp *http.Response) (*huma.StreamResponse, error) {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		a.Log.Warn("chat app answered without a stream", "app", t.app.ID)
		return nil, chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable)
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		defer resp.Body.Close()
		if a.Activity != nil {
			defer a.Activity.Open(t.app.ID)()
		}
		hc.SetHeader("Content-Type", "text/event-stream")
		hc.SetHeader("Cache-Control", "no-cache")
		hc.SetHeader("X-Accel-Buffering", "no")
		hc.SetHeader(chatbridge.StreamHeader, chatbridge.StreamVersion)
		hc.SetStatus(http.StatusOK)
		if !relay(hc.BodyWriter(), resp.Body) {
			a.watch(t)
		}
	}}, nil
}

// watchMisses is how many probes in a row may fail before a watch ends:
// a chat app that stopped or went away has no reply running.
const watchMisses = 3

// watch counts the chat app in use at each flush while the chat app says
// a reply is running (chatbridge.RouteReplying), then stops asking. One
// watch per app at a time.
func (a *API) watch(t target) {
	if a.Activity == nil {
		return
	}
	if _, already := a.watching.LoadOrStore(t.app.ID, true); already {
		return
	}
	var (
		mu     sync.Mutex
		closed func()
		misses int
	)
	end := func() {
		mu.Lock()
		c := closed
		closed = nil
		mu.Unlock()
		if c != nil {
			a.watching.Delete(t.app.ID)
			c()
		}
	}
	probe := func(ctx context.Context) (time.Time, error) {
		n, err := a.replying(ctx, t)
		mu.Lock()
		if err != nil {
			misses++
		} else {
			misses = 0
		}
		gone := misses >= watchMisses
		mu.Unlock()
		switch {
		case err != nil && !gone:
			// Counted in use at the flush, as for any probe that fails.
			return time.Time{}, err
		case err != nil || n == 0:
			end()
			return time.Time{}, nil
		}
		return time.Now(), nil
	}
	c := a.Activity.Watch(t.app.ID, probe)
	mu.Lock()
	closed = c
	mu.Unlock()
}

// replying asks the chat app how many replies are running.
func (a *API) replying(ctx context.Context, t target) (int, error) {
	resp, err := a.call(ctx, t, http.MethodGet, "/v1/replying", nil)
	if err != nil {
		return 0, err
	}
	var r chatbridge.Replying
	if err := decode(resp, &r); err != nil {
		return 0, err
	}
	return r.Replying, nil
}

// keepalive is how often a comment is sent while the chat app sends
// nothing, as when pi thinks or runs a long tool. Proxies in front of the
// gateway (a load balancer, an ingress) close a connection that is quiet
// for a minute or so, and the browser then shows the reply as dropped.
// The AI SDK's stream reader skips comments.
var keepalive = 15 * time.Second

// relay passes a reply's stream from the chat app on to w, one known chunk
// at a time, with a comment whenever it has been quiet for keepalive. A
// stream that breaks off is ended with an error and a finish, so the
// browser does not wait. It reports whether the browser got the reply to
// its end: false when it left first, or the stream broke off. The caller
// closes from once relay returns, which ends the read below.
func relay(w io.Writer, from io.Reader) bool {
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	emit := func(v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		flush()
		return true
	}

	type event struct {
		data string
		err  error
	}
	events := make(chan event)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		r := bufio.NewReaderSize(from, 64<<10)
		for {
			data, err := readEvent(r)
			select {
			case events <- event{data, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	quiet := time.NewTicker(keepalive)
	defer quiet.Stop()
	finished := false
	for {
		var e event
		select {
		case e = <-events:
		case <-quiet.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return false
			}
			flush()
			continue
		}
		if e.err != nil {
			break
		}
		if e.data == "[DONE]" {
			if !finished {
				break
			}
			_, err := io.WriteString(w, "data: [DONE]\n\n")
			flush()
			return err == nil
		}
		var c map[string]any
		if json.Unmarshal([]byte(e.data), &c) != nil {
			continue
		}
		typ, _ := c["type"].(string)
		if !slices.Contains(chunkTypes, typ) {
			continue
		}
		if slices.Contains(notes, typ) {
			if c = note(c); c == nil {
				continue
			}
		}
		if finished {
			// Nothing comes after the finish but [DONE].
			continue
		}
		if !emit(c) {
			return false
		}
		quiet.Reset(keepalive)
		if typ == "finish" {
			finished = true
		}
	}
	if !finished {
		emit(map[string]any{"type": "error", "errorText": reasons.Msg(reasons.MsgChatUnavailable)})
		emit(map[string]any{"type": "finish", "finishReason": "error"})
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	flush()
	return false
}

var errEventTooLarge = errors.New("event too large")

// readEvent reads one server-sent event and returns its data, the data
// lines joined by line feeds. Comments and other fields are skipped. An
// event over maxEvent bytes is refused before more of it is read: the chat
// app is not trusted to end its lines.
func readEvent(r *bufio.Reader) (string, error) {
	var data []string
	size := 0
	for {
		var raw []byte
		for {
			chunk, err := r.ReadSlice('\n')
			size += len(chunk)
			if size > maxEvent {
				return "", errEventTooLarge
			}
			raw = append(raw, chunk...)
			if err == nil {
				break
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			return "", err
		}
		line := strings.TrimRight(string(raw), "\r\n")
		if line == "" {
			if data == nil {
				continue
			}
			return strings.Join(data, "\n"), nil
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
		}
	}
}
