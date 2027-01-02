// Package mcp serves the platform to agents (Claude Code, Cursor) over the
// Model Context Protocol, at /mcp with Streamable HTTP, under the person's
// own API token. Tools are generated from the API document: each read
// operation is a tool that calls the same API route as the token's owner,
// and each catalog action is a tool that only proposes the change, as is
// propose_plan, which takes any of them or a job-connectors plan. There is
// no tool that applies a catalog action; a person approves it in the
// browser.
//
// With a Broker (connectors on), connectors' tools are offered too, named
// <connector>__<tool>. They take the second path: a call goes to the
// broker, not to an API route, which checks it, forwards a read to the
// connector with the person's own token, and turns a write into a plan the
// person approves in the browser. A job's connectors token is the one
// exception: a write on the job's approved list is forwarded, not planned,
// since it runs under the job's one approved plan.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Route is where the server is mounted; MetadataRoute serves its RFC 9728
// protected resource metadata.
const (
	Route         = "/mcp"
	MetadataRoute = "/.well-known/oauth-protected-resource"
)

// Scopes an API token carries, as MCP sees them.
const (
	ScopeRead  = "workloads:read"
	ScopeWrite = "workloads:write"
)

// Config wires the server.
type Config struct {
	// API is the gateway. Tool calls are requests to its /api routes with the
	// caller's own Authorization header, so they pass the same token,
	// scope and owner checks as any API call.
	API http.Handler
	// Doc is the API document the read tools are generated from.
	Doc *huma.OpenAPI
	// Actions are the changes the propose tools offer.
	Actions []actions.Info
	// Verify checks a bearer token: the go-sdk auth middleware calls it.
	Verify auth.TokenVerifier
	// PublicURL is where agents reach the gateway, for approve links and
	// the resource metadata.
	PublicURL string
	// Version is reported to clients.
	Version string
	// Broker offers connectors' tools; nil offers none.
	Broker Broker
	// ReportGap offers ReportGapTool: Report a gap is on (gapReports.enabled).
	ReportGap bool
	// MaxProposalBytes is the most a propose_plan call of a create-app plan
	// may be, with the new app's files (files.UploadLimits.ProposalBytes);
	// every other request keeps the SDK's default. Zero is that default.
	MaxProposalBytes int64
}

// MaxSessionsPerPerson is how many MCP sessions one person may hold open at
// once; SessionIdle closes a session no request used for that long.
const (
	MaxSessionsPerPerson = 16
	SessionIdle          = 10 * time.Minute
)

// maxResult is the most bytes of an API answer a tool call keeps. The call
// is cancelled past it, so a route that keeps writing cannot fill the
// gateway's memory.
const maxResult = 1 << 20

// recovering answers a request whose handler panics with an error, as
// net/http does for a route: a handler runs in a goroutine of the MCP
// server's own, where a panic would end the whole gateway.
func recovering(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (res sdk.Result, err error) {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("panic in an MCP request", "method", method, "panic", p, "stack", string(debug.Stack()))
				res, err = nil, errors.New(reasons.Msg(reasons.MsgServerError))
				if method == "tools/call" {
					res, err = errorResult(reasons.Msg(reasons.MsgServerError)), nil
				}
			}
		}()
		return next(ctx, method, req)
	}
}

// NewHandler returns the /mcp handler, behind bearer-token auth and
// cross-origin protection. A cookie alone is never enough.
func NewHandler(cfg Config) http.Handler {
	server := sdk.NewServer(&sdk.Implementation{Name: model.ProductName, Version: cfg.Version}, nil)
	for _, t := range readTools(cfg) {
		server.AddTool(t.tool, t.handle)
	}
	for _, a := range cfg.Actions {
		t := proposeTool(cfg, a)
		server.AddTool(t.tool, t.handle)
	}
	if t := proposePlanTool(cfg); t.tool != nil {
		server.AddTool(t.tool, t.handle)
	}
	if cfg.ReportGap {
		t := reportGapTool(cfg)
		server.AddTool(t.tool, t.handle)
	}
	for _, t := range runTools(cfg) {
		server.AddTool(t.tool, t.handle)
	}
	// It keeps the run tools to a run's token, and with a broker adds the
	// connectors' tools.
	server.AddReceivingMiddleware(recovering, brokerMiddleware(cfg))
	opts := &sdk.StreamableHTTPOptions{SessionTimeout: SessionIdle}
	big := cfg.MaxProposalBytes > sdk.DefaultMaxRequestBodyBytes
	if big {
		opts.MaxRequestBodyBytes = cfg.MaxProposalBytes
	}
	var h http.Handler = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, opts)
	if big {
		h = proposalsOnly(h, cfg.MaxProposalBytes)
	}
	authed := auth.RequireBearerToken(cfg.Verify, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: strings.TrimRight(cfg.PublicURL, "/") + MetadataRoute,
		Scopes:              []string{ScopeRead},
		// Tokens without an expiry are allowed; the verifier checks revocation.
		AllowMissingExpiration: true,
		// An OAuth access token's exp is the issuer's clock; the verifier
		// allows the same minute. A personal token's expiry is checked
		// exactly by the token store, before this.
		ClockSkew: time.Minute,
	})(capSessions(h, server))
	return http.NewCrossOriginProtection().Handler(authed)
}

// capSessions refuses a request that would open a new session (one without
// an Mcp-Session-Id) while the person already holds MaxSessionsPerPerson,
// with 429. Sessions are counted from the server's own list, which the SDK
// trims after SessionIdle; requests still opening one count too, so parallel
// requests cannot slip past the cap.
// proposalsOnly lets a request through up to limit bytes only when it is a
// propose_plan call of a create-app plan, which may bring the new app's
// files; any other request keeps the SDK's default limit. The body is read
// here, so the SDK reads it from memory.
func proposalsOnly(next http.Handler, limit int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, reasons.Msg(reasons.MsgRequestTooLarge, reasons.Bytes(limit)), http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if int64(len(body)) > sdk.DefaultMaxRequestBodyBytes && !proposesAnApp(body) {
			http.Error(w, reasons.Msg(reasons.MsgRequestTooLarge, reasons.Bytes(sdk.DefaultMaxRequestBodyBytes)), http.StatusRequestEntityTooLarge)
			return
		}
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		next.ServeHTTP(w, r)
	})
}

// proposesAnApp is whether body is one JSON-RPC call of propose_plan with
// the action create-app.
func proposesAnApp(body []byte) bool {
	var call struct {
		Method string `json:"method"`
		Params struct {
			Name      string `json:"name"`
			Arguments struct {
				Action string `json:"action"`
			} `json:"arguments"`
		} `json:"params"`
	}
	return json.Unmarshal(body, &call) == nil && call.Method == "tools/call" && call.Params.Name == ProposePlanTool &&
		call.Params.Arguments.Action == actions.CreateApp
}

func capSessions(next http.Handler, server *sdk.Server) http.Handler {
	var mu sync.Mutex
	owner := map[string]string{} // session id: person
	opening := map[string]int{}  // person: requests still opening a session
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := auth.TokenInfoFromContext(r.Context())
		if r.Method != http.MethodPost || r.Header.Get(sessionHeader) != "" || info == nil {
			next.ServeHTTP(w, r)
			return
		}
		who := info.UserID
		mu.Lock()
		live := map[string]bool{}
		for ss := range server.Sessions() {
			live[ss.ID()] = true
		}
		held := opening[who]
		for id, p := range owner {
			switch {
			case !live[id]:
				delete(owner, id)
			case p == who:
				held++
			}
		}
		if held >= MaxSessionsPerPerson {
			mu.Unlock()
			w.Header().Set("Retry-After", strconv.Itoa(int(SessionIdle.Seconds())))
			http.Error(w, "too many open sessions", http.StatusTooManyRequests)
			return
		}
		opening[who]++
		mu.Unlock()
		next.ServeHTTP(w, r)
		mu.Lock()
		if opening[who]--; opening[who] == 0 {
			delete(opening, who)
		}
		if id := w.Header().Get(sessionHeader); id != "" {
			owner[id] = who
		}
		mu.Unlock()
	})
}

// sessionHeader carries the MCP session id (Streamable HTTP).
const sessionHeader = "Mcp-Session-Id"

// MetadataHandler serves the protected resource metadata (RFC 9728),
// naming the resource name, the product as the install brands it, and the
// authorization servers a client signs the person in at: none while OAuth
// sign-in is off, so a client knows to use a personal token.
func MetadataHandler(publicURL, name string, authServers []string) http.Handler {
	base := strings.TrimRight(publicURL, "/")
	return auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               base + Route,
		AuthorizationServers:   authServers,
		ScopesSupported:        []string{ScopeRead, ScopeWrite},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           name,
		ResourceDocumentation:  base + "/settings/tokens",
	})
}

// callContextKey is where SetCallContext keeps its function in a
// TokenInfo's Extra.
const callContextKey = "javo.callContext"

// SetCallContext records on info how each tool's API request extends its
// context: an OAuth access token's caller, whom the API cannot find from
// the token as it finds a personal token's. Only the bearer check calls it.
func SetCallContext(info *auth.TokenInfo, f func(context.Context) context.Context) {
	if info.Extra == nil {
		info.Extra = map[string]any{}
	}
	info.Extra[callContextKey] = f
}

// callContext is ctx extended as the bearer check recorded for req; ctx
// itself when it recorded nothing.
func callContext(ctx context.Context, req *sdk.CallToolRequest) context.Context {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return ctx
	}
	if f, ok := req.Extra.TokenInfo.Extra[callContextKey].(func(context.Context) context.Context); ok {
		return f(ctx)
	}
	return ctx
}

type tool struct {
	tool   *sdk.Tool
	handle sdk.ToolHandler
}

var upper = regexp.MustCompile(`[A-Z]`)

// snake turns an operation id into a tool name: listWorkspaces is list_workspaces.
func snake(id string) string {
	return upper.ReplaceAllStringFunc(id, func(s string) string { return "_" + string(unicode.ToLower(rune(s[0]))) })
}

// readTools are the GET operations a token may call.
func readTools(cfg Config) []tool {
	var out []tool
	paths := make([]string, 0, len(cfg.Doc.Paths))
	for p := range cfg.Doc.Paths {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, path := range paths {
		op := cfg.Doc.Paths[path].Get
		// A run's own routes are the run tools' (runTools), for a run's token alone.
		if op == nil || !answersJSON(op) || !tokenMay(cfg.Doc, op) || path == token.RunRoute || strings.HasPrefix(path, token.RunRoute+"/") {
			continue
		}
		out = append(out, readTool(cfg, path, op))
	}
	return out
}

// answersJSON is true when op's 200 answer is a JSON document. Others are
// streams (logs that follow a running container, raw files, exports) that a
// tool call would have to hold in memory whole.
func answersJSON(op *huma.Operation) bool {
	r := op.Responses["200"]
	if r == nil {
		return false
	}
	_, ok := r.Content["application/json"]
	return ok
}

// tokenMay is true when a personal token may call op.
func tokenMay(doc *huma.OpenAPI, op *huma.Operation) bool {
	sec := op.Security
	if sec == nil {
		sec = doc.Security
	}
	for _, req := range sec {
		for name := range req {
			if s := doc.Components.SecuritySchemes[name]; s != nil && s.Type == "http" && s.Scheme == "bearer" {
				return true
			}
		}
	}
	return false
}

func readTool(cfg Config, path string, op *huma.Operation) tool {
	props := map[string]any{}
	var required []string
	for _, p := range op.Parameters {
		if p.In != "path" && p.In != "query" {
			continue
		}
		s, _ := json.Marshal(p.Schema)
		var schema map[string]any
		_ = json.Unmarshal(s, &schema)
		if schema == nil {
			schema = map[string]any{"type": "string"}
		}
		if p.Description != "" {
			schema["description"] = p.Description
		}
		props[p.Name] = schema
		if p.In == "path" {
			required = append(required, p.Name)
		}
	}
	input := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		input["required"] = required
	}
	t := &sdk.Tool{
		Name: snake(op.OperationID), Description: op.Summary, InputSchema: input,
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}
	return tool{tool: t, handle: func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args map[string]any
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errorResult("The arguments are not a JSON object."), nil
			}
		}
		target := path
		q := url.Values{}
		for _, p := range op.Parameters {
			v, ok := args[p.Name]
			if !ok {
				continue
			}
			s := fmt.Sprint(v)
			switch p.In {
			case "path":
				target = strings.ReplaceAll(target, "{"+p.Name+"}", url.PathEscape(s))
			case "query":
				q.Set(p.Name, s)
			}
		}
		if strings.Contains(target, "{") {
			return errorResult("A required argument is missing."), nil
		}
		if len(q) > 0 {
			target += "?" + q.Encode()
		}
		return cfg.call(ctx, req, http.MethodGet, target, nil)
	}}
}

// proposes says, in a propose tool's description, what becomes of the
// change: which one is made at once is internal/consent's to decide.
const proposes = "Proposes the change only: it waits for you to approve it in the browser at the approveUrl returned. " +
	"Your own coding agent creates, updates, starts, restarts and resizes your apps, and stops one only you can open, at once instead: the answer's state is then applied."

// proposeTool is the tool for one catalog action: it stores a plan and
// returns the link a person approves it at, or that it was made.
func proposeTool(cfg Config, a actions.Info) tool {
	props := map[string]any{"name": map[string]any{"type": "string", "description": "the short name of your app"}}
	for _, p := range a.Params {
		props[p.Name] = map[string]any{"type": "string", "description": p.Doc}
	}
	t := &sdk.Tool{
		Name:        a.ID + "_workspace",
		Description: a.Summary + ". " + proposes,
		InputSchema: map[string]any{"type": "object", "properties": props, "required": []string{"name"}, "additionalProperties": false},
		Annotations: &sdk.ToolAnnotations{DestructiveHint: ptr(a.ID == actions.Delete)},
	}
	return tool{tool: t, handle: func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args map[string]string
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || args["name"] == "" {
			return errorResult("Give the app's short name as name."), nil
		}
		prop := actions.Proposal{Action: a.ID, Target: args["name"]}
		for _, p := range a.Params {
			if v := args[p.Name]; v != "" {
				if prop.Params == nil {
					prop.Params = map[string]string{}
				}
				prop.Params[p.Name] = v
			}
		}
		return cfg.proposeResult(ctx, req, prop)
	}}
}

// ProposePlanTool is the name of the tool that proposes any change the plans
// route takes from an agent: the same {action, target, params}. The chat's
// pi proposes with it, so the chat can show the plan as a card
// (pod/files/agents/pi-setup.mjs exposes it to the model).
const ProposePlanTool = "propose_plan"

// proposePlanTool is ProposePlanTool. It offers the actions of cfg.Actions,
// actions.JobConnectors (its parameters are what the agents'
// guide teaches), actions.ImportWorkflow, actions.CreateApp and actions.PublishDraft, which have
// no propose tool of their own. A connector's call is left to the
// connector's own tool. A nil tool when there is no action.
func proposePlanTool(cfg Config) tool {
	ids := make([]string, 0, len(cfg.Actions)+4)
	for _, a := range cfg.Actions {
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 {
		return tool{}
	}
	ids = append(ids, actions.JobConnectors, actions.ImportWorkflow, actions.CreateApp, actions.PublishDraft)
	t := &sdk.Tool{
		Name: ProposePlanTool,
		Description: "Propose a change to the person's apps or jobs, as POST /api/plans takes it: action, target and params. " +
			proposes + " " +
			"job-connectors makes or changes a job that calls connectors: params job and words. " +
			"job is a string, the text of one JSON object {\"job\": the jobs form, \"calls\": [connector__tool names], \"rules\": [{\"template\", \"params\"}]} " +
			"(the platform's guide for agents has examples), not the jobs form alone. " +
			"words is what the job does in one to three sentences for someone who does not code. " +
			"create-app makes a new app: target is its name, params template (a name from GET /api/templates) and, as POST /api/workspaces takes them, " +
			"file, size and command. For an app whose files are not in the person's home yet, such as a page you wrote, send the files in the plan: " +
			"params files is a JSON object, as a string, of each path in the app's folder to its text (filesBase64 the same for binary files, in base64), " +
			"and file names the one the app opens (default the only one the template opens). " +
			"The files may hold as much as a folder upload to the person's home may (the server's uploadBytes and uploadFiles). " +
			"The files go to a new folder deploys/<short name> of the person's home once the change is made, and not before. " +
			"publish-draft puts a draft of an app live: target is the app's short name, params author (the identity name of whose draft it is), " +
			"draft (its name) and head (its latest commit).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": ids, "description": "the change"},
				"target": map[string]any{"type": "string", "description": "the short name of the app or job it acts on"},
				"params": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "the change's parameters, each a string"},
			},
			"required":             []string{"action", "target"},
			"additionalProperties": false,
		},
		Annotations: &sdk.ToolAnnotations{DestructiveHint: ptr(true)},
	}
	return tool{tool: t, handle: func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args struct {
			Action string            `json:"action"`
			Target string            `json:"target"`
			Params map[string]string `json:"params"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return errorResult("Give action and target as strings, and params as an object of strings."), nil
		}
		if !slices.Contains(ids, args.Action) {
			return errorResult(reasons.Msg(reasons.MsgActionNotAllowed)), nil
		}
		if args.Target == "" {
			return errorResult("Give what the change acts on as target."), nil
		}
		return cfg.proposeResult(ctx, req, actions.Proposal{Action: args.Action, Target: args.Target, Params: args.Params})
	}}
}

// ReportGapTool reports a bug or asks for a feature for the person the agent
// works for. It proposes a report-gap plan (internal/gateway/gaps): the
// person reads the report on a card and approves it before it is sent.
const ReportGapTool = "report_gap"

// reportGapField is one of report_gap's string arguments, a field of the
// report: the kind that takes it ("" for both), whether that kind needs
// it, and what it is.
type reportGapField struct {
	name, kind string
	required   bool
	what       string
}

// reportGapFields are the report's fields. Each kind takes only its own:
// gaps.check refuses the other kind's, and a report without one its kind
// needs (TestReportGapToolNeedsWhatTheRouteNeeds holds the two together).
var reportGapFields = []reportGapField{
	{"title", "", true, "one line, at most 200 characters"},
	{"happened", "bug", true, "what happened"},
	{"expected", "bug", true, "what the person expected"},
	{"steps", "bug", false, "the steps that make it happen, one a line"},
	{"problem", "feature", true, "the problem it solves"},
	{"solution", "feature", false, "the solution proposed"},
	{"context", "feature", false, "anything else that helps"},
}

// doc is f's description in the tool's schema.
func (f reportGapField) doc() string {
	need := "Optional"
	if f.required {
		need = "Required"
	}
	switch f.kind {
	case "bug":
		return need + " for a bug; refused for a feature: " + f.what
	case "feature":
		return need + " for a feature; refused for a bug: " + f.what
	}
	return need + ": " + f.what
}

// reportGapMissing answers a report_gap call that leaves out what its kind
// needs, naming each argument and what it is, one a line; "" when nothing
// is missing, and for a kind that is none (the route says so). The route's
// own refusal is a form's ("Fill this in."), which says to a person what to
// do and to an agent nothing: one sent the same call 17 times.
func reportGapMissing(params map[string]string) string {
	kind := strings.TrimSpace(params["kind"])
	if kind != "bug" && kind != "feature" {
		return ""
	}
	var lines []string
	for _, f := range reportGapFields {
		if f.required && (f.kind == "" || f.kind == kind) && strings.TrimSpace(params[f.name]) == "" {
			lines = append(lines, "- "+f.name+": "+f.what)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Not drafted. A " + kind + " report also needs these arguments, each a string:\n" + strings.Join(lines, "\n") +
		"\nCall report_gap once more with what you sent and these added. " +
		"If the person has not told you one of them, ask the person for it: do not call again without it."
}

// reportGapDrafted starts report_gap's answer. The report is a draft until
// the person approves it, so the agent must not tell them it is filed.
const reportGapDrafted = "Drafted; waiting for your approval on the card. Nothing is sent until you approve it."

func reportGapTool(cfg Config) tool {
	props := map[string]any{
		"kind": map[string]any{"type": "string", "enum": []string{"bug", "feature"},
			"description": "bug (needs happened and expected; may have steps) or feature (needs problem; may have solution and context)"},
		"chats": map[string]any{"type": "array", "maxItems": 3, "description": "A JSON array, not a string: the person's conversations to attach, the current one usually",
			"items": map[string]any{"type": "object", "required": []string{"conversation", "title"}, "additionalProperties": false,
				"properties": map[string]any{
					"conversation": map[string]any{"type": "string", "description": "the conversation's id"},
					"title":        map[string]any{"type": "string", "description": "what to call it in the report"},
					"messages":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "ids of the messages to attach; none attaches them all"},
				}}},
	}
	for _, f := range reportGapFields {
		props[f.name] = map[string]any{"type": "string", "description": f.doc()}
	}
	t := &sdk.Tool{
		Name: ReportGapTool,
		Description: "Report a bug or ask for a feature for the person, to the team that builds this platform. " +
			"Every report needs kind and title. A bug needs happened and expected, and may have steps. " +
			"A feature needs problem, and may have solution and context. A field of the other kind is refused. " +
			"Draft it from what the person said. It stays a draft: they read it on a card and approve it before it is sent. " +
			"A refusal names each argument to add or fix: call once more with those, or ask the person when you do not know one.",
		InputSchema: map[string]any{"type": "object", "properties": props, "required": []string{"kind", "title"}, "additionalProperties": false},
	}
	return tool{tool: t, handle: func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args map[string]json.RawMessage
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return errorResult("Give the report's fields as an object."), nil
		}
		params := map[string]string{}
		for k, v := range args {
			if k == "chats" {
				params[k] = string(v)
				continue
			}
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return errorResult("Give " + k + " as a string."), nil
			}
			params[k] = s
		}
		if missing := reportGapMissing(params); missing != "" {
			return errorResult(missing), nil
		}
		res, err := cfg.proposeResult(ctx, req, actions.Proposal{Action: "report-gap", Target: "report", Params: params})
		if err != nil || res.IsError {
			return res, err
		}
		text := res.Content[0].(*sdk.TextContent)
		text.Text = reportGapDrafted + "\n" + text.Text
		return res, nil
	}}
}

// proposeResult stores prop as a plan and answers with it, as text and as
// structured content: {planId, state: "awaiting_approval", summary,
// changes, approveUrl}, or for a change made at once {planId, state:
// "applied", message, summary, changes}. A refusal is the route's own tool
// error.
func (cfg Config) proposeResult(ctx context.Context, req *sdk.CallToolRequest, prop actions.Proposal) (*sdk.CallToolResult, error) {
	plan, res, err := cfg.propose(ctx, req, prop)
	if err != nil || res != nil {
		return res, err
	}
	out := map[string]any{
		"planId": plan.ID, "state": "awaiting_approval", "summary": plan.Planned.Summary, "changes": plan.Planned.Changes,
		"approveUrl": cfg.approveURL(plan.ID),
	}
	if plan.State == plans.Applied {
		out["state"], out["message"] = plans.Applied, "Done: a change like this does not wait for approval. Tell the person what you did."
		delete(out, "approveUrl")
	}
	b, _ := json.Marshal(out)
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}, StructuredContent: out}, nil
}

// proposedPlan is the part of the plans route's answer the tools use.
type proposedPlan struct {
	ID      string          `json:"id"`
	State   string          `json:"state"`
	Planned actions.Planned `json:"planned"`
}

// propose stores prop as a plan through POST /api/plans as the caller of
// req, from the agent that names itself in req's session. A refusal is
// answered as the tool error res, with the route's own words.
func (cfg Config) propose(ctx context.Context, req *sdk.CallToolRequest, prop actions.Proposal) (plan proposedPlan, res *sdk.CallToolResult, err error) {
	// <, > and & stay as they are: escaped, a page an agent sends in its
	// params would take up to six times its size of the route's body limit.
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"source": "mcp:" + clientName(req.Session), "proposal": prop})
	res, err = cfg.call(ctx, req, http.MethodPost, "/api/plans", bytes.TrimSuffix(body.Bytes(), []byte("\n")))
	if err != nil || res.IsError {
		return proposedPlan{}, res, err
	}
	_ = json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &plan)
	return plan, nil, nil
}

// approveURL is the page plan id is approved at.
func (cfg Config) approveURL(id string) string {
	return strings.TrimRight(cfg.PublicURL, "/") + "/approvals/" + url.PathEscape(id)
}

func ptr[T any](v T) *T { return &v }

// clientName is the agent's own name from its initialize request, kept to
// letters, digits and a few marks.
func clientName(ss *sdk.ServerSession) string {
	name := "agent"
	if ss != nil {
		if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil && p.ClientInfo.Name != "" {
			name = p.ClientInfo.Name
		}
	}
	clean := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ._-", r) {
			return r
		}
		return -1
	}, name)
	if len(clean) > 64 {
		clean = clean[:64]
	}
	if clean == "" {
		clean = "agent"
	}
	return clean
}

// call makes an API request with the caller's own Authorization header and
// returns the answer as the tool result: the JSON body, or the problem's
// title as a tool error.
func (cfg Config) call(ctx context.Context, req *sdk.CallToolRequest, method, target string, body []byte) (*sdk.CallToolResult, error) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	ctx, cancel := context.WithCancel(callContext(ctx, req))
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, err
	}
	if req.Extra != nil {
		r.Header.Set("Authorization", req.Extra.Header.Get("Authorization"))
		// A run's own routes learn which run calls from the headers its
		// helper set on this MCP request (the helper drops a client's).
		if target == token.RunRoute || strings.HasPrefix(target, token.RunRoute+"/") || strings.HasPrefix(target, token.RunRoute+"?") {
			for _, h := range []string{agenthelper.RunHeader, agenthelper.AttemptHeader} {
				if v := req.Extra.Header.Get(h); v != "" {
					r.Header.Set(h, v)
				}
			}
		}
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := &cappedRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
	cfg.API.ServeHTTP(w, r)
	if w.over {
		return errorResult(reasons.Msg(reasons.MsgToolAnswerTooLarge, maxResult>>20)), nil
	}
	text := w.Body.String()
	if w.Code >= 400 {
		var p struct {
			Title  string `json:"title"`
			Errors []struct {
				Location string `json:"location"`
				Message  string `json:"message"`
			} `json:"errors"`
		}
		if json.Unmarshal(w.Body.Bytes(), &p) == nil && p.Title != "" {
			text = p.Title
			// Each field error on a line of its own, named as the agent
			// gave it, so one more call can fix them all.
			for _, e := range p.Errors {
				text += "\n- " + strings.TrimPrefix(e.Location, "body.") + ": " + e.Message
			}
		}
		return errorResult(text), nil
	}
	res := &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}
	var structured map[string]any
	if json.Unmarshal(w.Body.Bytes(), &structured) == nil {
		res.StructuredContent = structured
	}
	return res, nil
}

func errorResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// cappedRecorder keeps at most maxResult bytes of an answer. A write past
// that fails and cancels the request, so the route stops.
type cappedRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
	over   bool
}

var errAnswerTooLarge = errors.New("mcp: answer larger than the tool cap")

func (c *cappedRecorder) Write(b []byte) (int, error) {
	if c.over || c.Body.Len()+len(b) > maxResult {
		c.over = true
		c.cancel()
		return 0, errAnswerTooLarge
	}
	return c.ResponseRecorder.Write(b)
}

func (c *cappedRecorder) WriteString(s string) (int, error) { return c.Write([]byte(s)) }
