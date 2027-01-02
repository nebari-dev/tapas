package authn

import (
	"context"
	"errors"
	"github.com/nebari-dev/javo/internal/auth/token"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// ErrNoAgent is AgentRequest's answer for a request that did not come with
// the token of a coding agent's app (Q38, Q45): a browser session, a
// personal API token, a job's token, a shared app's token or a non-agent
// app's token, or a request RequireUser did not authenticate.
var ErrNoAgent = errors.New("the request did not come with a coding agent's app token")

// AgentRequest is the one constructor of agenttoken.Request: a coding
// agent asking the broker for a token for service. Person is the person the
// request was authenticated as and Agent the app whose token it came with;
// TokenScope is that token's scope (Q67). It reads only the request context
// RequireUser filled under /api/, so the caller sets none of them.
// AgentRequestFromToken builds the same request outside /api/.
//
// It builds a request only when the request came with an app's token whose
// AgentCaps, read again on every request by Authenticator.Agents and
// narrowed by capsOf, have at least one of Deploy, Model, Trusted or
// Frames (Q57, Frames spec): the app is private and its template an agent
// template its owner may still use. Anything else is ErrNoAgent and the
// zero Request.
func AgentRequest(ctx context.Context, service string) (agenttoken.Request, error) {
	tok, ok := APIToken(ctx)
	if !ok {
		return agenttoken.Request{}, ErrNoAgent
	}
	caps, _ := ctx.Value(agentKey{}).(AgentCaps)
	return agentRequest(User(ctx).ID, tok, caps, service)
}

// AgentRequestFromToken is AgentRequest for a request that came with text,
// an agent's bearer token, outside the API's middleware: Tapas's MCP
// endpoint. The token is checked again (LiveCaller), so the person and the
// app are always the token's own and nothing else can name them.
func (a *Authenticator) AgentRequestFromToken(ctx context.Context, text, service string) (agenttoken.Request, error) {
	tok, p, caps, err := a.LiveCaller(ctx, text)
	if err != nil {
		return agenttoken.Request{}, ErrNoAgent
	}
	return agentRequest(p.ID, tok, caps, service)
}

// agentRequest is the request of person's coding agent with tok and caps,
// or ErrNoAgent when tok is not an agent app's.
func agentRequest(person string, tok token.Token, caps AgentCaps, service string) (agenttoken.Request, error) {
	if tok.App == nil || !caps.Deploy && !caps.Model && !caps.Trusted && !caps.Frames {
		return agenttoken.Request{}, ErrNoAgent
	}
	return agenttoken.Request{
		Person:     person,
		Agent:      agenttoken.Agent{Kind: agenttoken.AgentApp, ID: tok.App.Namespace + "/" + tok.App.Name},
		Service:    service,
		TokenScope: tok.Scope,
	}, nil
}

// ErrNoModelCaller is ModelRequest's answer for a request that may not call
// a model as a person: an app token without the Model cap (a shared app's
// token among them), a job's token whose template does not set agentModel
// or while Authenticator.JobModels is nil, or no person.
var ErrNoModelCaller = errors.New("the request may not call a model as a person")

// ModelTags are the tags of one model call (the x-llm-usage-surface,
// x-llm-usage-agent and x-llm-usage-instance headers): where it ran, which
// agent, and which app or job. An empty value means its header is left out.
// They are built only here, from the verified credential and Tapas's own
// constants.
type ModelTags struct{ Surface, Agent, Instance string }

// The surfaces a model call is tagged with.
const (
	surfaceChat     = "chat"
	surfaceApp      = "app"
	surfaceJob      = "job"
	surfacePlatform = "platform"
)

// maxTagLen is the longest tag value the usage collector keeps.
const maxTagLen = 128

// TagValue is the tag rule for a value Tapas builds outside ModelRequest
// (a platform feature's name): v when the usage collector would keep it,
// else "".
func TagValue(v string) string { return tagValue(v) }

// tagValue is v when the usage collector would keep it as a tag, at most
// maxTagLen characters of [A-Za-z0-9._:/-], and "" otherwise, so the header
// is left out rather than sent and dropped.
func tagValue(v string) string {
	if len(v) > maxTagLen {
		return ""
	}
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '.', c == '_', c == ':', c == '/', c == '-':
		default:
			return ""
		}
	}
	return v
}

// ModelRequest is the request for a token for service with which the
// caller calls a model as a person, and the tags for that call. It reads
// only the request context RequireUser filled under /api/:
//   - a browser session: kind session, scope read-write, surface platform;
//   - a personal API token: kind token with the token's id and scope,
//     surface platform;
//   - an app token whose AgentCaps have Model: kind app with the app's
//     "namespace/object name" and the token's scope; surface chat when the
//     template's kind is chat, else app; the template's agent; the app's
//     "namespace/object name" as the instance;
//   - a regular app's token with model access (ViaAppModelToken), built
//     the same: its calls are its owner's, whoever uses the app;
//   - a job token whose template sets agentModel (Authenticator.JobModels):
//     kind job with the job's row id and the token's scope; surface job, the
//     template's agent, the job's row id as the instance.
//
// For surface platform the agent tag is left empty: the calling feature
// names itself. A tag value the usage collector would drop (tagValue) is
// left empty. Anything else is ErrNoModelCaller and the zero values. The
// scope rule is RequireUser's: a token below read-write never reaches a
// POST.
func ModelRequest(ctx context.Context, service string) (agenttoken.Request, ModelTags, error) {
	person := User(ctx).ID
	if person == "" {
		return agenttoken.Request{}, ModelTags{}, ErrNoModelCaller
	}
	tok, ok := APIToken(ctx)
	if !ok {
		return SignInModelRequest(person, service), ModelTags{Surface: surfacePlatform}, nil
	}
	switch {
	case tok.App != nil:
		caps := AgentCapsOf(ctx)
		if !caps.Model && !ViaAppModelToken(ctx) {
			return agenttoken.Request{}, ModelTags{}, ErrNoModelCaller
		}
		id, scope := AppOf(ctx), tok.Scope
		if !caps.Model {
			// The owner's switch lets the app call the model, whatever else
			// its token may do; the broker knows only the personal scopes.
			scope = token.ScopeReadWrite
		}
		surface := surfaceApp
		if caps.Chat {
			surface = surfaceChat
		}
		return agenttoken.Request{
				Person:     person,
				Agent:      agenttoken.Agent{Kind: agenttoken.AgentApp, ID: id},
				Service:    service,
				TokenScope: scope,
			},
			ModelTags{Surface: surface, Agent: tagValue(caps.Agent), Instance: tagValue(id)}, nil
	case tok.Job != "":
		agent, ok := ctx.Value(jobModelKey{}).(string)
		if !ok {
			return agenttoken.Request{}, ModelTags{}, ErrNoModelCaller
		}
		scope := tok.Scope
		if ViaRunModelToken(ctx) {
			// A run token has no place in the scope order; its owner
			// accepted model use at install, which the read-write scope
			// of a job's own token stands for here.
			scope = token.ScopeReadWrite
		}
		return agenttoken.Request{
				Person:     person,
				Agent:      agenttoken.Agent{Kind: agenttoken.AgentJob, ID: tok.Job},
				Service:    service,
				TokenScope: scope,
			},
			ModelTags{Surface: surfaceJob, Agent: tagValue(agent), Instance: tagValue(tok.Job)}, nil
	}
	return agenttoken.Request{
		Person:     person,
		Agent:      agenttoken.Agent{Kind: agenttoken.AgentToken, ID: tok.ID},
		Service:    service,
		TokenScope: tok.Scope,
	}, ModelTags{Surface: surfacePlatform}, nil
}

// SignInModelRequest is the request of person, who just signed in, for a
// token for service, for the model-list refresh after their offline token
// is stored: kind session, scope read-write. It reads no request context.
func SignInModelRequest(person, service string) agenttoken.Request {
	return agenttoken.Request{
		Person:     person,
		Agent:      agenttoken.Agent{Kind: agenttoken.AgentSession},
		Service:    service,
		TokenScope: token.ScopeReadWrite,
	}
}

// ErrNoSession is a request that did not come from a person's browser
// session.
var ErrNoSession = errors.New("the request did not come from a browser session")

// ApprovalRequest is the request for a service token of the person whose
// browser session ctx comes from, as they apply a change they approved
// there (a connector plan, such as a Frames change). It is read-write: the
// person approved the exact call themselves. A request that came with a
// token, an app's or a personal one, is ErrNoSession.
func ApprovalRequest(ctx context.Context, service string) (agenttoken.Request, error) {
	if _, ok := APIToken(ctx); ok {
		return agenttoken.Request{}, ErrNoSession
	}
	person := User(ctx).ID
	if person == "" {
		return agenttoken.Request{}, ErrNoSession
	}
	return agenttoken.Request{
		Person:     person,
		Agent:      agenttoken.Agent{Kind: agenttoken.AgentApproval},
		Service:    service,
		TokenScope: token.ScopeReadWrite,
	}, nil
}

// PageRequest is the request of the person whose browser session ctx comes
// from, as a page of Tapas's own reads a service for them, such as
// Knowledge reading Frames: Person is User(ctx).ID, Agent is
// {agenttoken.AgentSession, ""}, TokenScope is read, since a page only
// reads. A request that came with any API token, or with no person, is
// ErrNoSession and the zero Request.
func PageRequest(ctx context.Context, service string) (agenttoken.Request, error) {
	if _, ok := APIToken(ctx); ok {
		return agenttoken.Request{}, ErrNoSession
	}
	person := User(ctx).ID
	if person == "" {
		return agenttoken.Request{}, ErrNoSession
	}
	return agenttoken.Request{
		Person:     person,
		Agent:      agenttoken.Agent{Kind: agenttoken.AgentSession},
		Service:    service,
		TokenScope: token.ScopeRead,
	}, nil
}

// AuditRequest is the request of the person whose browser session ctx comes
// from, as Tapas reads the platform's audit log for them: Person is
// User(ctx).ID, Agent is {agenttoken.AgentSession, ""}, TokenScope is
// read-write, the default minTokenScope of a service. A request that came
// with any API token, or with no person, is ErrNoSession and the zero
// Request. It does not check the service; the broker does.
func AuditRequest(ctx context.Context, service string) (agenttoken.Request, error) {
	if _, ok := APIToken(ctx); ok {
		return agenttoken.Request{}, ErrNoSession
	}
	person := User(ctx).ID
	if person == "" {
		return agenttoken.Request{}, ErrNoSession
	}
	return agenttoken.Request{
		Person:     person,
		Agent:      agenttoken.Agent{Kind: agenttoken.AgentSession},
		Service:    service,
		TokenScope: token.ScopeReadWrite,
	}, nil
}

// agentAccessRoute is where a person reads and turns off their own agent
// access; adminPeopleRoute and agentAccessVerb make an admin's route for a
// named person.
const (
	agentAccessRoute = "/api/auth/agent-access"
	adminPeopleRoute = "/api/admin/people/"
	agentAccessVerb  = "agent-access"
)

// AgentAccess is the body of both reads: a person's own, and an admin's of
// a named person (Q59). It never carries a token.
type AgentAccess struct {
	Enabled bool       `json:"enabled" doc:"The platform collects a token at sign-in so agents can act for people"`
	Active  bool       `json:"active" doc:"The person's agents can act for them now"`
	Blocked bool       `json:"blocked" doc:"An admin turned this off for the person"`
	Since   *time.Time `json:"since,omitempty" doc:"When the person last signed in with this on"`
	AllAI   bool       `json:"allAI" doc:"In person mode the switch covers every AI call made as the person: agents, chat and the platform's AI features"`
}

// AgentAccessBroker is the part of the agent token broker the agent-access
// routes use; *agenttoken.Broker satisfies it.
type AgentAccessBroker interface {
	Enabled() bool
	Status(ctx context.Context, person string) (agenttoken.Status, error)
	Revoke(ctx context.Context, actor model.Actor, person string) error
	Block(ctx context.Context, actor model.Actor, person string) error
	Unblock(ctx context.Context, actor model.Actor, person string) error
}

// AgentAccessAPI serves a person's agent access (/api/auth/agent-access)
// and an admin's look-up, revoke and allow of a named person
// (/api/admin/people/{name}/agent-access). Broker is nil while
// agentTokens.enabled is off: the routes are still served, both reads
// answer enabled false and read nothing else, and the deletes do nothing.
// All five are for a browser session only (IsAgentAccess).
type AgentAccessAPI struct {
	Broker AgentAccessBroker
	People People
	// Roles says who is a platform admin, for the admin routes.
	Roles config.Roles
	// AllAI is true in person mode (ai.identity: person): the switch covers
	// every AI call made as the person, not only coding agents. It changes
	// the reads' allAI and the operations' texts; shared mode keeps today's.
	AllAI bool
}

// agentAccessTexts are the summary and description of each of the five
// operations.
type agentAccessTexts struct{ summary, description string }

// texts are the operations' texts by operation id: today's in shared mode,
// and in person mode the ones that say the switch covers all AI.
func (a *AgentAccessAPI) texts() map[string]agentAccessTexts {
	if a.AllAI {
		return map[string]agentAccessTexts{
			"getAgentAccess": {"Whether AI can act for you",
				"Never a token. With agent access off on the platform, only enabled false. allAI is true: the switch covers every AI call made as you, " +
					"including coding agents, chat, apps, scheduled jobs and the platform's AI features. Needs a browser session."},
			"revokeAgentAccess": {"Turn off all AI acting for you, until you next sign in",
				"All AI made as you, including coding agents, chat, apps, scheduled jobs and the platform's AI features, stops at once. Your next sign-in, which can happen on its own, turns it on again. " +
					"Answers 204 whether or not it was on. Needs a browser session."},
			"adminGetAgentAccess": {"Whether AI can act for a person (platform admins)",
				"Never a token. With agent access off on the platform, only enabled false. allAI is true: the switch covers every AI call made as the person, " +
					"including coding agents, chat, apps, scheduled jobs and the platform's AI features. Needs a browser session."},
			"adminRevokeAgentAccess": {"Stop all AI acting for a person until allowed again (platform admins)",
				"All AI made as the person, including coding agents, chat, apps, scheduled jobs and the platform's AI features, stops at once, and no sign-in turns it on again until an admin allows it. " +
					"Answers 204 whether or not it was on. Each revoke is on the audit log. Needs a browser session."},
			"adminAllowAgentAccess": {"Allow AI to act for a person again (platform admins)",
				"Clears an admin's revoke: the person's next sign-in turns AI access on again. " +
					"Answers 204 whether or not there was one. Clearing one is on the audit log. Needs a browser session."},
		}
	}
	return map[string]agentAccessTexts{
		"getAgentAccess": {"Whether coding agents can act for you",
			"Never a token. With agent access off on the platform, only enabled false. Needs a browser session."},
		"revokeAgentAccess": {"Turn off coding agents acting for you, until you next sign in",
			"Your agents stop at once. Your next sign-in, which can happen on its own, turns it on again. " +
				"Answers 204 whether or not it was on. Needs a browser session."},
		"adminGetAgentAccess": {"Whether coding agents can act for a person (platform admins)",
			"Never a token. With agent access off on the platform, only enabled false. Needs a browser session."},
		"adminRevokeAgentAccess": {"Stop coding agents acting for a person until allowed again (platform admins)",
			"The person's agents stop at once, and no sign-in turns it on again until an admin allows it. " +
				"Answers 204 whether or not it was on. Each revoke is on the audit log. Needs a browser session."},
		"adminAllowAgentAccess": {"Allow coding agents to act for a person again (platform admins)",
			"Clears an admin's revoke: the person's next sign-in turns agent access on again. " +
				"Answers 204 whether or not there was one. Clearing one is on the audit log. Needs a browser session."},
	}
}

// IsAgentAccess is true for the agent-access routes, which only a signed-in
// person in the browser may use: no token, so no agent, can read whether
// agents act for a person, or turn that off or on again. The path is
// cleaned first, as IsPlanDecision does. OpenAPI path templates ({name})
// match too, and so does a name whose escaped slash was decoded.
func IsAgentAccess(p string) bool {
	p = path.Clean("/" + p)
	if p == agentAccessRoute || strings.HasPrefix(p, agentAccessRoute+"/") {
		return true
	}
	rest, ok := strings.CutPrefix(p, adminPeopleRoute)
	if !ok {
		return false
	}
	rest = strings.TrimSuffix(rest, "/block")
	name, ok := strings.CutSuffix(rest, "/"+agentAccessVerb)
	return ok && name != ""
}

// agentAccessSessionRequired refuses a request made with an API token,
// checked again here after RequireUser.
func agentAccessSessionRequired(ctx context.Context) error {
	if viaToken(ctx) {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentAccessSessionOnly))
	}
	return nil
}

// on reports whether the switch is on.
func (a *AgentAccessAPI) on() bool { return a.Broker != nil && a.Broker.Enabled() }

type agentAccessOutput struct{ Body AgentAccess }

type personInput struct {
	Name string `path:"name" maxLength:"253" doc:"The person's identity name"`
}

// status is person's agent access as the reads answer it.
func (a *AgentAccessAPI) status(ctx context.Context, person string) (*agentAccessOutput, error) {
	s, err := a.Broker.Status(ctx, person)
	if err != nil {
		return nil, problem.Internal("read agent access", err)
	}
	out := &agentAccessOutput{Body: AgentAccess{Enabled: true, Active: s.Active, Blocked: s.Blocked, AllAI: a.AllAI}}
	if s.Active && !s.Since.IsZero() {
		since := s.Since
		out.Body.Since = &since
	}
	return out, nil
}

// person is the named person's name, or 404.
func (a *AgentAccessAPI) person(ctx context.Context, name string) (string, error) {
	p, err := a.People.ByName(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "", problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgNotFound))
	case err != nil:
		return "", problem.Internal("look up the person", err)
	}
	return p.Name, nil
}

// Register adds the five agent-access routes to api.
func (a *AgentAccessAPI) Register(api huma.API) {
	tags := []string{"auth"}
	txt := a.texts()
	huma.Register(api, huma.Operation{
		OperationID: "getAgentAccess", Method: http.MethodGet, Path: agentAccessRoute,
		Summary: txt["getAgentAccess"].summary, Tags: tags, Security: SessionOnly,
		Description: txt["getAgentAccess"].description,
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*agentAccessOutput, error) {
		if err := agentAccessSessionRequired(ctx); err != nil {
			return nil, err
		}
		if !a.on() {
			return &agentAccessOutput{}, nil
		}
		return a.status(ctx, User(ctx).ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "revokeAgentAccess", Method: http.MethodDelete, Path: agentAccessRoute,
		Summary: txt["revokeAgentAccess"].summary, Tags: tags, Security: SessionOnly,
		Description:   txt["revokeAgentAccess"].description,
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusUnauthorized, http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := agentAccessSessionRequired(ctx); err != nil {
			return nil, err
		}
		if !a.on() {
			return nil, nil
		}
		if err := a.Broker.Revoke(ctx, Actor(ctx), User(ctx).ID); err != nil {
			return nil, problem.Internal("revoke agent access", err)
		}
		return nil, nil
	})

	adminPath := adminPeopleRoute + "{name}/" + agentAccessVerb
	RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminGetAgentAccess", Method: http.MethodGet, Path: adminPath,
		Summary: txt["adminGetAgentAccess"].summary, Security: SessionOnly,
		Description: txt["adminGetAgentAccess"].description,
		Errors:      []int{http.StatusNotFound},
	}, func(ctx context.Context, in *personInput) (*agentAccessOutput, error) {
		if err := agentAccessSessionRequired(ctx); err != nil {
			return nil, err
		}
		if !a.on() {
			return &agentAccessOutput{}, nil
		}
		person, err := a.person(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		return a.status(ctx, person)
	})

	RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminRevokeAgentAccess", Method: http.MethodDelete, Path: adminPath,
		Summary: txt["adminRevokeAgentAccess"].summary, Security: SessionOnly,
		Description:   txt["adminRevokeAgentAccess"].description,
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound},
	}, func(ctx context.Context, in *personInput) (*struct{}, error) {
		if err := agentAccessSessionRequired(ctx); err != nil {
			return nil, err
		}
		if !a.on() {
			return nil, nil
		}
		person, err := a.person(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if err := a.Broker.Block(ctx, Actor(ctx), person); err != nil {
			return nil, problem.Internal("block agent access", err)
		}
		return nil, nil
	})

	RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminAllowAgentAccess", Method: http.MethodDelete, Path: adminPath + "/block",
		Summary: txt["adminAllowAgentAccess"].summary, Security: SessionOnly,
		Description:   txt["adminAllowAgentAccess"].description,
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound},
	}, func(ctx context.Context, in *personInput) (*struct{}, error) {
		if err := agentAccessSessionRequired(ctx); err != nil {
			return nil, err
		}
		if !a.on() {
			return nil, nil
		}
		person, err := a.person(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if err := a.Broker.Unblock(ctx, Actor(ctx), person); err != nil {
			return nil, problem.Internal("allow agent access", err)
		}
		return nil, nil
	})
}
