//go:build !local

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/executor"
	"github.com/nebari-dev/javo/internal/executor/kube"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/branding"
	"github.com/nebari-dev/javo/internal/gateway/calendar"
	"github.com/nebari-dev/javo/internal/gateway/frames"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/mcp"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// liveCaller is authn.Authenticator.LiveCaller.
type liveCaller func(context.Context, string) (token.Token, authz.Principal, authn.AgentCaps, error)

// The bounds of the headers a job's helper sends with each call on /mcp
// (agenthelper.RunHeader, agenthelper.AttemptHeader): the run's row id and
// the attempt, the run's pod name. A value longer than its bound is taken
// as missing. The run's row id is a UUID (36 characters, store.newID), so
// 64 leaves room; a pod's name is a DNS subdomain of at most 253
// characters.
const (
	maxRunHeader     = 64
	maxAttemptHeader = 253
)

// tokenVerifier checks an MCP bearer token as the API does (live reports
// whether it works now). Its scope becomes the MCP scopes: write when it may
// propose changes; the API call each tool makes checks the owner and scope
// again. Who the token belongs to is recorded for the connectors' broker,
// with, for a job's connectors token, the run its helper named. A job's
// connectors token paused by its owner's sign-in age is answered 401 like
// any paused token, and OwnerSignInNeeded is recorded in refusals against
// the run it named, once that is found to be a run of the job; now is the
// time recorded. With connectors off (connectorsOn false) no broker keeps a
// connectors token to its job's list, so it is refused like an invalid
// token before any MCP method runs, and never sees Tapas's own tools.
func tokenVerifier(live liveCaller, roles config.Roles, mint func(ctx context.Context, raw, service string) (string, error), refusals broker.Jobs, now func() time.Time, connectorsOn bool) auth.TokenVerifier {
	return func(ctx context.Context, raw string, req *http.Request) (*auth.TokenInfo, error) {
		tok, p, caps, err := live(ctx, raw)
		if errors.Is(err, authn.ErrSignInAgain) {
			refuseSignIn(ctx, refusals, now, tok, headerOf(req))
		}
		if errors.Is(err, token.ErrInvalid) {
			return nil, fmt.Errorf("%w: %v", auth.ErrInvalidToken, err)
		}
		if err != nil {
			return nil, err
		}
		if tok.Scope == token.ScopeConnectors && !connectorsOn {
			return nil, fmt.Errorf("%w: %s", auth.ErrInvalidToken, reasons.Msg(reasons.MsgConnectorsOff))
		}
		info := &auth.TokenInfo{UserID: tok.Owner, Scopes: []string{mcp.ScopeRead}}
		if tok.Scope.Allows(http.MethodPost, token.PlansRoute) {
			info.Scopes = append(info.Scopes, mcp.ScopeWrite)
		}
		if tok.ExpiresAt != nil {
			info.Expiration = *tok.ExpiresAt
		}
		c := connectorCaller(p, roles, tok, caps, headerOf(req))
		if mint != nil {
			c.ServiceToken = func(ctx context.Context, service string) (string, error) { return mint(ctx, raw, service) }
		}
		mcp.SetCaller(info, c)
		return info, nil
	}
}

// headerOf is r's header; nil for no request.
func headerOf(r *http.Request) http.Header {
	if r == nil {
		return nil
	}
	return r.Header
}

// runOf is the run's row id and the attempt a job's helper sent in h; each
// is "" when missing or longer than its bound.
func runOf(h http.Header) (run, attempt string) {
	run, attempt = h.Get(agenthelper.RunHeader), h.Get(agenthelper.AttemptHeader)
	if len(run) > maxRunHeader {
		run = ""
	}
	if len(attempt) > maxAttemptHeader {
		attempt = ""
	}
	return run, attempt
}

// refuseSignIn records OwnerSignInNeeded against the run tok, a job's
// connectors token paused by its owner's sign-in age, named in h. Only a
// run of tok's job is recorded: a call that names no run, or a run that is
// not the job's, writes nothing (the store keeps a refusal of any run id it
// is given). A row that cannot be written is logged; the call is refused
// either way. Any other token is not a job's run and writes nothing.
func refuseSignIn(ctx context.Context, refusals broker.Jobs, now func() time.Time, tok token.Token, h http.Header) {
	if refusals == nil || tok.Scope != token.ScopeConnectors || tok.Job == "" {
		return
	}
	run, attempt := runOf(h)
	if run == "" || attempt == "" {
		return
	}
	g, err := refusals.Grant(ctx, tok.Job, run)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return
	case err != nil:
		slog.Error("read a paused job token's run", "job", tok.Job, "run", run, "err", err)
		return
	case g.Job.ID != tok.Job || g.Run.ID != run:
		return
	}
	if now == nil {
		now = time.Now
	}
	r := model.RunRefusal{
		JobID: tok.Job, RunID: run, Attempt: attempt, At: now(),
		Reason: string(reasons.OwnerSignInNeeded), Message: reasons.Msg(reasons.MsgTokenSignInAgain),
	}
	if err := refusals.Refuse(ctx, r); err != nil {
		slog.Error("record a paused job token's refusal", "job", r.JobID, "run", r.RunID, "err", err)
	}
}

// connectorCaller is who calls a connector: p with tok, whose app may act
// as a coding agent with caps. For a job's connectors token it is the job
// the token was made for (never one a header names), with the run and
// attempt its helper sent in h (nil: none, which the broker refuses).
func connectorCaller(p authz.Principal, roles config.Roles, tok token.Token, caps authn.AgentCaps, h http.Header) connectors.Caller {
	c := connectors.Caller{Principal: p, Roles: authz.RolesOf(p, roles), Token: tok, AgentApp: caps != (authn.AgentCaps{}), Trusted: caps.Trusted, Frames: caps.Frames}
	if c.AgentApp {
		c.Agent = tok.App.Short
	}
	if tok.Scope == token.ScopeConnectors && tok.Job != "" {
		run, attempt := runOf(h)
		c.Job = &connectors.JobCaller{ID: tok.Job, Run: run, Attempt: attempt}
	}
	return c
}

// requestCaller is who an API request calls a connector as: its token's
// owner with the token, or the person in their browser session. With agent
// tokens on (tokens), its service tokens come from the request itself: the
// agent's (authn.AgentRequest) or the browser session's
// (authn.ApprovalRequest).
func requestCaller(roles config.Roles, tokens serviceTokens) func(context.Context) connectors.Caller {
	return func(ctx context.Context) connectors.Caller {
		tok, _ := authn.APIToken(ctx)
		c := connectorCaller(authn.User(ctx), roles, tok, authn.AgentCapsOf(ctx), nil)
		if tokens != nil {
			reqCtx := ctx
			c.ServiceToken = func(ctx context.Context, service string) (string, error) {
				req, err := authn.AgentRequest(reqCtx, service)
				if tok.ID == "" {
					req, err = authn.ApprovalRequest(reqCtx, service)
				}
				if err != nil {
					return "", err
				}
				iss, err := tokens.Token(ctx, req)
				return iss.Token, err
			}
		}
		return c
	}
}

// mcpMint mints, for the agent whose bearer token raw is, its person's
// token for service; nil while agent tokens are off.
func mcpMint(a *authn.Authenticator, cfg Config) func(ctx context.Context, raw, service string) (string, error) {
	tokens := agentTokensOf(cfg)
	if tokens == nil {
		return nil
	}
	return func(ctx context.Context, raw, service string) (string, error) {
		req, err := a.AgentRequestFromToken(ctx, raw, service)
		if err != nil {
			return "", err
		}
		iss, err := tokens.Token(ctx, req)
		return iss.Token, err
	}
}

// connectorBroker is the broker of connectors' tools; nil while connectors
// are off. A binary built with the tag local has none (mcp_local.go).
type connectorBroker = *broker.Broker

// newConnectorBroker is the one broker the MCP endpoint and the plans'
// connector-call action share.
func newConnectorBroker(cfg Config, apps appTools) connectorBroker {
	if cfg.Connectors == nil {
		return nil
	}
	var conns broker.Connectors = cfg.Connectors
	tokens := cfg.ConnectorTokens
	var fwd client.Forwarder = &client.Client{HTTP: connectorHTTP(cfg)}
	// Frames' writes go through the broker as the built-in Frames
	// connector, so they become plans and the connector policy checks them.
	if fc, ok := framesConnector(cfg.Frames); ok && framesOn(cfg) {
		conns = withFrames{base: cfg.Connectors, frames: fc}
		tokens = framesTokens{base: cfg.ConnectorTokens, service: cfg.Frames.Service}
		fwd = framesForwarder{base: fwd, frames: framesClient(fc, cfg.Frames.Timeout.Duration), url: fc.URL}
	}
	// Each app whose owner offers its tools is one more connector, for the
	// people who may open it (internal/appmcp).
	if apps != nil {
		conns, tokens, fwd = apps.Wrap(conns, tokens, fwd)
	}
	return broker.New(broker.Config{
		Connectors: conns, Forwarder: fwd, Tokens: tokens, Audit: cfg.Store.Audit(), Policy: cfg.ConnectorPolicy,
		PublicURL: cfg.MCP.PublicURL, Now: cfg.Now, Plans: cfg.Plans,
		Jobs: jobs.JobGrants(cfg.Store), JobPolicy: cfg.JobPolicy, Trace: cfg.CallTrace,
	})
}

// connectorActions are the catalog actions b adds: connector-call.
func connectorActions(b connectorBroker, roles config.Roles, tokens serviceTokens) []actions.Action {
	if b == nil {
		return nil
	}
	return []actions.Action{refusalsAsProblems{b.Action(requestCaller(roles, tokens))}}
}

// refusalsAsProblems answers the broker's refusals as API problems: the
// broker says why a call was not made, and the status is chosen here. The
// action's other methods (its audit naming) pass through.
type refusalsAsProblems struct{ *broker.CallAction }

var _ apps.PlanAuditor = refusalsAsProblems{}

func (a refusalsAsProblems) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	pl, err := a.CallAction.Plan(ctx, p)
	return pl, problemOf(err)
}

func (a refusalsAsProblems) Apply(ctx context.Context, p actions.Proposal) error {
	return problemOf(a.CallAction.Apply(ctx, p))
}

// jobPlanLimit is how often one person may propose a job that calls
// connectors: five at once, then one more every 10 s (Q43, Q56). Planning
// one lists every connector it names and evaluates its rules.
var jobPlanLimit = ratelimit.Spec{Every: 10 * time.Second, Burst: 5}

// jobActions are the catalog actions for jobs that call connectors:
// job-connectors, which b plans and applies through jobs. With connectors
// off (b nil), or job plans off (enabled false, connectors.jobs.enabled,
// Q88), it is still in the catalog, hidden as always, and refuses every
// proposal and approval, saying so. supported is false when jobs do not
// run on Kubernetes. limit holds each person to jobPlanLimit, spent only
// by a proposal from a caller who may propose (JobActionOptions.Throttle).
func jobActions(b connectorBroker, roles config.Roles, jobs broker.JobWriter, supported, enabled bool, limit *ratelimit.Buckets) []actions.Action {
	o := broker.JobActionOptions{Supported: supported, Enabled: enabled, Throttle: jobPlanThrottle(limit)}
	return []actions.Action{jobRefusals{b.JobAction(requestCaller(roles, nil), jobs, o)}}
}

// jobPlanThrottle takes one of jobPlanLimit from the bucket of the person
// in ctx, whichever of their tokens proposes; when it is empty it answers
// 429 with Retry-After.
func jobPlanThrottle(limit *ratelimit.Buckets) func(context.Context) error {
	return func(ctx context.Context) error {
		key := "job-plan:" + authn.User(ctx).ID
		if wait, ok := limit.Take(ratelimit.Bucket{Key: key, Spec: jobPlanLimit}); !ok {
			return problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgJobPlanTooOften)).
				WithHeader("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		}
		return nil
	}
}

// runsOnKubernetes reports whether runs is the executor that runs jobs'
// runs on Kubernetes, the only one a job's connector calls work on (Q23).
func runsOnKubernetes(runs executor.Executor) bool {
	_, ok := runs.(kube.Runs)
	return ok
}

// jobRefusals is the job action with the broker's refusals answered as API
// problems, as refusalsAsProblems does for connector calls. Its audit
// naming passes through.
type jobRefusals struct {
	*broker.JobAction
}

var _ apps.PlanAuditor = jobRefusals{}

func (a jobRefusals) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	pl, err := a.JobAction.Plan(ctx, p)
	return pl, problemOf(err)
}

func (a jobRefusals) Apply(ctx context.Context, p actions.Proposal) error {
	return problemOf(a.JobAction.Apply(ctx, p))
}

// refusedStatus is the status each kind of broker refusal answers.
var refusedStatus = map[broker.Refused]int{
	broker.RefusedUnavailable:  http.StatusBadGateway,
	broker.RefusedForbidden:    http.StatusForbidden,
	broker.RefusedNotFound:     http.StatusNotFound,
	broker.RefusedChanged:      http.StatusConflict,
	broker.RefusedNotConnected: http.StatusConflict,
	broker.RefusedRejected:     http.StatusUnprocessableEntity,
	broker.RefusedUnsupported:  http.StatusConflict,
}

// problemOf is err as an API problem when it is a broker refusal, and err
// unchanged otherwise.
func problemOf(err error) error {
	var r *broker.Refusal
	if !errors.As(err, &r) {
		return err
	}
	status, ok := refusedStatus[r.Kind]
	if !ok {
		status = http.StatusBadGateway
	}
	p := problem.New(status, r.Message)
	if r.Said != "" {
		// In the answer only: a problem's Error() is its title.
		p.Detail = reasons.Msg(reasons.MsgConnectorSaid, r.Message, r.Said)
	}
	return p
}

// mountMCP serves the agent endpoint at /mcp on mux, over the API mux
// serves, and the metadata that says where it is. With connectors on (cb),
// their tools are offered next to Tapas's own. A binary built with the tag
// local carries none of this (mcp_local.go).
func mountMCP(mux *http.ServeMux, doc *huma.OpenAPI, acts []actions.Info, a *authn.Authenticator, cfg Config, cb connectorBroker) {
	var b mcp.Broker
	if cb != nil {
		b = cb
	}
	verify := tokenVerifier(a.LiveCaller, cfg.Roles, mcpMint(a, cfg), jobs.JobGrants(cfg.Store), cfg.Now, cb != nil)
	var authServers []string
	if cfg.MCP.OAuth.Enabled {
		if av, ok := accessVerifierOf(a); ok {
			verify = withOAuth(verify, oauthVerifier(av, cfg.MCP.OAuth.Audience, a, cfg.Roles))
			authServers = []string{cfg.OIDCIssuer}
		} else {
			slog.Error("mcp.oauth is on but auth.oidc's provider checks no access tokens: /mcp takes personal tokens only")
		}
	}
	mux.Handle(mcp.Route, mcp.NewHandler(mcp.Config{
		API: mux, Doc: doc, Actions: acts, Broker: b, Verify: verify,
		PublicURL: cfg.MCP.PublicURL, Version: "v1alpha1", ReportGap: cfg.GapReports.IsEnabled(),
		MaxProposalBytes: uploadLimits(cfg).ProposalBytes(),
	}))
	brand := branding.Default()
	if cfg.Branding != nil {
		brand = cfg.Branding
	}
	mux.Handle("GET "+mcp.MetadataRoute, mcp.MetadataHandler(cfg.MCP.PublicURL, brand.Name(), authServers))
}

// accessVerifierOf is auth.oidc's provider as the checker of its access
// tokens; false when it is not registered.
func accessVerifierOf(a *authn.Authenticator) (authprovider.AccessVerifier, bool) {
	if a.Providers == nil {
		return nil, false
	}
	p, ok := a.Providers.Get("oidc")
	if !ok {
		return nil, false
	}
	av, ok := p.(authprovider.AccessVerifier)
	return av, ok
}

// withOAuth checks a bearer token that is a personal API token (it starts
// with token.Prefix) with personal, and any other with oauth.
func withOAuth(personal, oauth auth.TokenVerifier) auth.TokenVerifier {
	return func(ctx context.Context, raw string, req *http.Request) (*auth.TokenInfo, error) {
		if strings.HasPrefix(raw, token.Prefix) {
			return personal(ctx, raw, req)
		}
		return oauth(ctx, raw, req)
	}
}

// errIssuerUnreachable answers a token that could not be checked: a 500,
// not a 401, so the client does not sign the person in again for nothing.
var errIssuerUnreachable = errors.New("the identity provider cannot be reached to check the token; try again shortly")

// oauthVerifier checks an OAuth access token from auth.oidc's provider av
// on /mcp: it must be for audience (mcp.oauth.audience), and its person is
// who a, OAuthPrincipal, says. Its scope workloads:write lets the client
// propose changes (token scope propose) and implies workloads:read; a
// token with neither gets no MCP scope, which the endpoint refuses with
// 403. Each tool's API request runs as that person (authn.WithOAuthCaller)
// with the token record authn.OAuthToken, so its audit rows read
// token:oauth:<client>. Neither the token nor a check's detail is in the
// answer; the detail is logged without the token.
func oauthVerifier(av authprovider.AccessVerifier, audience string, a *authn.Authenticator, roles config.Roles) auth.TokenVerifier {
	return func(ctx context.Context, raw string, req *http.Request) (*auth.TokenInfo, error) {
		at, err := av.VerifyAccessToken(ctx, raw, audience)
		switch {
		case errors.Is(err, authprovider.ErrAccessTokenInvalid):
			slog.Info("mcp.oauth_token_refused", "err", err)
			return nil, fmt.Errorf("%w: %s", auth.ErrInvalidToken, reasons.Msg(reasons.MsgTokenInvalid))
		case err != nil:
			slog.Warn("mcp.oauth_token_unchecked", "err", err)
			return nil, errIssuerUnreachable
		}
		p, err := a.OAuthPrincipal(ctx, at)
		switch {
		case errors.Is(err, authn.ErrSignInAgain):
			return nil, fmt.Errorf("%w: %s", auth.ErrInvalidToken, reasons.Msg(reasons.MsgTokenSignInAgain))
		case err != nil:
			slog.Error("mcp.oauth_person", "err", err)
			return nil, errors.New(reasons.Msg(reasons.MsgServerError))
		}
		write := slices.Contains(at.Scopes, mcp.ScopeWrite)
		info := &auth.TokenInfo{UserID: p.ID, Expiration: at.Expiry}
		if write || slices.Contains(at.Scopes, mcp.ScopeRead) {
			info.Scopes = append(info.Scopes, mcp.ScopeRead)
		}
		if write {
			info.Scopes = append(info.Scopes, mcp.ScopeWrite)
		}
		tok := authn.OAuthToken(p.ID, at.Client, write)
		mcp.SetCaller(info, connectorCaller(p, roles, tok, authn.AgentCaps{}, headerOf(req)))
		mcp.SetCallContext(info, func(ctx context.Context) context.Context { return authn.WithOAuthCaller(ctx, p, tok) })
		return info, nil
	}
}

// calendarReader reads the person's calendar for Home through b; nil while
// connectors are off.
func calendarReader(b connectorBroker) calendar.Reader {
	if b == nil {
		return nil
	}
	return brokerPages{b}
}

// framesReader reads Frames for Knowledge through b, while on (framesOn);
// nil otherwise.
func framesReader(b connectorBroker, on bool) frames.Reader {
	if b == nil || !on {
		return nil
	}
	return framesPages{b}
}

// framesPages is the broker as Knowledge's Frames routes read it.
type framesPages struct{ b *broker.Broker }

func (p framesPages) Read(ctx context.Context, caller connectors.Caller, name string, args []byte) frames.Read {
	caller.Client = broker.PageClient
	r := p.b.Read(ctx, caller, name, args)
	out := frames.Read{Outcome: frames.Outcome(r.Outcome), ToolError: r.Result != nil && r.Result.IsError}
	if r.Result != nil {
		for _, ct := range r.Result.Content {
			if t, ok := ct.(*sdk.TextContent); ok {
				out.Text = t.Text
				break
			}
		}
	}
	return out
}

// brokerPages is the broker as the calendar route reads it.
type brokerPages struct{ b *broker.Broker }

func (p brokerPages) Connectors(ctx context.Context, caller connectors.Caller, catalogID string) ([]connectors.Connector, error) {
	return p.b.CatalogConnectors(ctx, caller, catalogID)
}

func (p brokerPages) Read(ctx context.Context, caller connectors.Caller, name string, args []byte) calendar.Read {
	caller.Client = broker.PageClient
	r := p.b.Read(ctx, caller, name, args)
	out := calendar.Read{Outcome: calendar.Outcome(r.Outcome), ToolError: r.Result != nil && r.Result.IsError}
	if res := r.Result; res != nil && res.StructuredContent != nil {
		out.Listing, _ = json.Marshal(res.StructuredContent)
	} else if res != nil {
		for _, ct := range res.Content {
			if t, ok := ct.(*sdk.TextContent); ok {
				out.Listing = []byte(t.Text)
				break
			}
		}
	}
	for _, w := range r.Withheld {
		out.Withheld = append(out.Withheld, calendar.CalendarSpan{Start: w.Start, End: w.End})
	}
	for _, w := range r.Unasked {
		out.Unasked = append(out.Unasked, calendar.CalendarSpan{Start: w.Start, End: w.End})
	}
	return out
}
