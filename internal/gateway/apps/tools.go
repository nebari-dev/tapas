package apps

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/appmcp"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

type toolsInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		Path string `json:"path" maxLength:"200" doc:"The path of the app where it serves its tools over MCP (Streamable HTTP), such as /mcp; empty stops offering them. People who may open the app then use its tools from chat and coding agents, and the app learns who calls."`
	}
}

// ToolLister lists an app's tools as a person gets them on the MCP
// endpoint: appmcp.Source.
type ToolLister interface {
	Tools(ctx context.Context, app *model.App, caller connectors.Caller) ([]appmcp.AppTool, error)
}

type toolsListOutput struct {
	Body struct {
		Tools []appmcp.AppTool `json:"tools" doc:"The app's tools as the caller gets them on the MCP endpoint, in the app's order"`
	}
}

// toolsAllowed reports whether app may offer its tools: the platform allows
// it (connectors.apps.enabled) and app is not a preview, which runs a pull
// request's code under its parent's name.
func (s *Workspaces) toolsAllowed(app *model.App) bool {
	return s.cfg.Tools != nil && app.ParentID == ""
}

func (s *Workspaces) registerTools(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "setWorkspaceTools", Method: http.MethodPut, Path: "/api/workspaces/{name}/tools",
		Summary: "Offer an app's own tools to the people who may open it (no restart)",
		Description: "With a path, the app's MCP server at that path joins the platform's MCP endpoint for everyone who may open " +
			"the app, as connector tools do: writes ask for approval and every call is checked and recorded. Only the owner turns " +
			"it on or moves it; whoever may manage the app may turn it off with an empty path.",
		Tags:   []string{"workspaces"},
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *toolsInput) (*workspaceOutput, error) {
		app, err := s.authorizedEdit(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActManageApp)
		if err != nil {
			return nil, err
		}
		if app, err = s.setTools(ctx, app, in.Body.Path); err != nil {
			return nil, err
		}
		return s.output(ctx, app)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listWorkspaceTools", Method: http.MethodGet, Path: "/api/workspaces/{name}/tools",
		Summary: "The tools an app offers, as the caller gets them in chat",
		Description: "Asks the running app for its tools as the caller, with the checks and limits of the MCP endpoint. " +
			"409 when the app is not running; 404 when it offers none or the caller may not use them.",
		Tags:   []string{"workspaces"},
		Errors: []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests, http.StatusBadGateway},
	}, func(ctx context.Context, in *nameInput) (*toolsListOutput, error) {
		app, err := s.authorized(ctx, in, authz.ActManageApp)
		if err != nil {
			return nil, err
		}
		if !s.toolsAllowed(app) {
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppToolsOff))
		}
		u := authn.User(ctx)
		tools, err := s.cfg.Tools.Tools(ctx, app, connectors.Caller{Principal: u, Roles: s.rolesOf(u)})
		switch {
		case errors.Is(err, connectors.ErrNotForCaller):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppToolsOff))
		case errors.Is(err, connectors.ErrUnavailable):
			return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgTooManyToolCalls))
		case errors.Is(err, connectors.ErrNotConnected):
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAppToolsStopped, app.DisplayName))
		case err != nil:
			slog.Info("app_tools.list_failed", "app_id", app.ID, "err", err)
			return nil, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgAppToolsFailed))
		}
		out := &toolsListOutput{}
		out.Body.Tools = tools
		return out, nil
	})
}

// setTools sets where app serves its tools, path, "" for none. Turning them
// off takes whoever may manage app; turning them on or moving them takes
// mayOfferTools.
func (s *Workspaces) setTools(ctx context.Context, app *model.App, path string) (*model.App, error) {
	if path != "" {
		if err := s.mayOfferTools(ctx, app, path); err != nil {
			return nil, err
		}
	}
	if app.ToolsPath == path {
		return app, nil
	}
	return s.updateApp(ctx, app, func(a *model.App) { a.ToolsPath = path })
}

// mayOfferTools refuses offering app's tools at path unless path is one of
// the app's own (model.ValidToolsPath), the platform allows it, and the
// caller is the owner in person: in the browser or with a personal token,
// never with an app's or job's own token (a trusted coding agent's
// included), so a prompt-injected agent cannot hand its owner's app to
// everyone it is shared with as a tool.
func (s *Workspaces) mayOfferTools(ctx context.Context, app *model.App, path string) error {
	if !model.ValidToolsPath(path) {
		return problem.FieldError("path", reasons.MsgAppToolsPath)
	}
	if !s.toolsAllowed(app) {
		return problem.FieldError("path", reasons.MsgAppToolsNotAllowed)
	}
	if authn.ViaAppToken(ctx) || authn.User(ctx).ID != app.Owner {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAppToolsOwnerOnly))
	}
	return nil
}

// toolsAction is the app-tools action: an agent proposes where the app
// serves its tools (param "path"; empty stops offering them), and the
// owner's approval sets it through setTools, as the route does.
func (s *Workspaces) toolsAction() actions.Action {
	return appAction{s: s,
		info: actions.Info{ID: actions.AppTools, Summary: reasons.Msg(reasons.MsgActionAppTools, "an app", "a path"),
			Params: []actions.Param{{Name: "path", Doc: "the path of the app where it serves its tools over MCP, such as /mcp; empty stops offering them"}}},
		plan: func(_ context.Context, app *model.App, p actions.Proposal) (actions.Planned, error) {
			path := p.Params["path"]
			if path != "" && !model.ValidToolsPath(path) {
				return actions.Planned{}, problem.FieldError("path", reasons.MsgAppToolsPath)
			}
			if path != "" && !s.toolsAllowed(app) {
				return actions.Planned{}, problem.FieldError("path", reasons.MsgAppToolsNotAllowed)
			}
			if app.ToolsPath == path {
				return actions.Planned{}, notNeeded(app)
			}
			summary := reasons.Msg(reasons.MsgActionAppToolsOff, app.DisplayName)
			if path != "" {
				summary = reasons.Msg(reasons.MsgActionAppTools, app.DisplayName, path)
			}
			return actions.Planned{Summary: summary, Changes: []actions.Change{{Field: "tools", From: app.ToolsPath, To: path}}}, nil
		},
		apply: func(ctx context.Context, app *model.App, p actions.Proposal) error {
			_, err := s.setTools(ctx, app, p.Params["path"])
			return err
		},
	}
}
