package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Broker offers connectors' tools next to Tapas's own (Config.Broker).
type Broker interface {
	// Tools are the connector tools c may use.
	Tools(ctx context.Context, c connectors.Caller) []*sdk.Tool
	// Call runs a connector tool for c; false when name is not one.
	Call(ctx context.Context, c connectors.Caller, name string, args json.RawMessage) (*sdk.CallToolResult, bool)
}

// callerKey holds the caller in auth.TokenInfo.Extra.
const callerKey = "caller"

// SetCaller records on info who the verified token belongs to, for the
// broker. Only the bearer check calls it.
func SetCaller(info *auth.TokenInfo, c connectors.Caller) {
	if info.Extra == nil {
		info.Extra = map[string]any{}
	}
	info.Extra[callerKey] = c
}

// callerOf is the caller the bearer check recorded for req, with the MCP
// client's own name; false when there is none.
func callerOf(req sdk.Request) (connectors.Caller, bool) {
	extra := req.GetExtra()
	if extra == nil || extra.TokenInfo == nil {
		return connectors.Caller{}, false
	}
	c, ok := extra.TokenInfo.Extra[callerKey].(connectors.Caller)
	if ok {
		ss, _ := req.GetSession().(*sdk.ServerSession)
		c.Client = clientName(ss)
	}
	return c, ok
}

// proposer is how the caller of req proposes a connector call: through
// the plans route with req's own credentials, exactly as the propose tools
// do.
func (cfg Config) proposer(req *sdk.CallToolRequest) func(context.Context, actions.Proposal) (connectors.Proposed, error) {
	return func(ctx context.Context, p actions.Proposal) (connectors.Proposed, error) {
		plan, refused, err := cfg.propose(ctx, req, p)
		switch {
		case err != nil:
			return connectors.Proposed{}, err
		case refused != nil:
			return connectors.Proposed{}, &connectors.ProposalRefused{Text: refused.Content[0].(*sdk.TextContent).Text}
		}
		return connectors.Proposed{ID: plan.ID, ApproveURL: cfg.approveURL(plan.ID)}, nil
	}
}

// HoldHeader is the request header an MCP client sets, to HoldApproval, to
// have a connector write that needs approval keep its call open until the
// person decides, instead of answering with the plan. Only a client that
// shows its person the plan from the call's progress notifications should
// set it: the chat does (pod/files/agents/pi-setup.mjs).
const (
	HoldHeader   = "X-Javo-Hold"
	HoldApproval = "approval"
)

// notifier is how the broker tells the caller of call about the call while
// it is open: a progress notification, whose message is the text. nil when
// the caller did not ask to wait (HoldHeader) or gave no progress token.
func notifier(call *sdk.CallToolRequest) func(context.Context, string) error {
	extra := call.GetExtra()
	token := call.Params.GetProgressToken()
	if extra == nil || extra.Header.Get(HoldHeader) != HoldApproval || token == nil || call.Session == nil {
		return nil
	}
	n := 0.0
	return func(ctx context.Context, message string) error {
		n++
		return call.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{ProgressToken: token, Progress: n, Message: message})
	}
}

// brokerMiddleware adds cfg.Broker's tools to the last page of tools/list
// (for a job's caller they are the whole list), and
// sends tools/call of a name holding connectors.ToolSeparator to b, never
// to Tapas's own tools (whose names never hold it).
//
// It also keeps the run tools (runTools) to a job's run token: such a
// caller is offered its connector calls and the run tools, and nothing
// else; every other caller is never offered them, and a call of one is
// refused before it reaches the API. With no broker (connectors off) only
// that part works.
func brokerMiddleware(cfg Config) sdk.Middleware {
	b := cfg.Broker
	runs := map[string]*sdk.Tool{}
	for _, t := range runTools(cfg) {
		runs[t.tool.Name] = t.tool
	}
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			c, haveCaller := callerOf(req)
			isRun := haveCaller && (c.Job != nil || c.Token.Scope == token.ScopeConnectors)
			switch method {
			case "tools/list":
				// A job's connectors token may only make the connector calls
				// on its job's list, so it is offered those alone, on one
				// page, with the run tools, and never Tapas's own tools,
				// even when no job caller was set for it.
				if isRun {
					var tools []*sdk.Tool
					if b != nil {
						tools = append(tools, b.Tools(ctx, c)...)
					}
					for _, t := range runTools(cfg) {
						tools = append(tools, t.tool)
					}
					return &sdk.ListToolsResult{Tools: tools}, nil
				}
				res, err := next(ctx, method, req)
				list, ok := res.(*sdk.ListToolsResult)
				if err != nil || !ok {
					return res, err
				}
				list.Tools = slices.DeleteFunc(list.Tools, func(t *sdk.Tool) bool { return runs[t.Name] != nil })
				if list.NextCursor == "" && haveCaller && b != nil {
					list.Tools = append(list.Tools, b.Tools(ctx, c)...)
				}
				return list, nil
			case "tools/call":
				call, ok := req.(*sdk.CallToolRequest)
				if ok && call.Params != nil && runs[call.Params.Name] != nil && !isRun {
					return errorResult(reasons.Msg(reasons.MsgRunTokenOnly)), nil
				}
				if b == nil || !ok || call.Params == nil || !strings.Contains(call.Params.Name, connectors.ToolSeparator) {
					break
				}
				c, ok := callerOf(req)
				if !ok {
					return errorResult(reasons.Msg(reasons.MsgConnectorToolNotFound)), nil
				}
				c.Propose = cfg.proposer(call)
				c.Notify = notifier(call)
				if res, ok := b.Call(ctx, c, call.Params.Name, call.Params.Arguments); ok {
					return res, nil
				}
				return errorResult(reasons.Msg(reasons.MsgConnectorToolNotFound)), nil
			}
			return next(ctx, method, req)
		}
	}
}
