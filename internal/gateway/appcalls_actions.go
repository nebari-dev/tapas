//go:build !local

package gateway

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// appPlanLimit is how often one person may propose an app's call list, as
// for a job's (jobPlanLimit).
var appPlanLimit = ratelimit.Spec{Every: 10 * time.Second, Burst: 5}

// appActions are the catalog actions for apps that call connectors as the
// person using them: app-connectors, which b plans and applies over db.
// With connectors off (b nil) or app calls off (enabled false,
// connectors.appCalls.enabled) it is still in the catalog, hidden as always,
// and refuses every proposal and approval, saying so.
func appActions(b connectorBroker, roles config.Roles, db *store.Store, enabled bool, limit *ratelimit.Buckets) []actions.Action {
	o := broker.AppActionOptions{Enabled: enabled, Throttle: func(ctx context.Context) error {
		key := "app-plan:" + authn.User(ctx).ID
		if wait, ok := limit.Take(ratelimit.Bucket{Key: key, Spec: appPlanLimit}); !ok {
			return problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgAppPlanTooOften)).
				WithHeader("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		}
		return nil
	}}
	return []actions.Action{appRefusals{b.AppAction(requestCaller(roles, nil), &appcalls.Writer{DB: db}, o)}}
}

// appRefusals is the app action with the broker's refusals answered as API
// problems. Its audit naming passes through.
type appRefusals struct{ *broker.AppAction }

var _ apps.PlanAuditor = appRefusals{}

func (a appRefusals) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	pl, err := a.AppAction.Plan(ctx, p)
	return pl, problemOf(err)
}

func (a appRefusals) Apply(ctx context.Context, p actions.Proposal) error {
	return problemOf(a.AppAction.Apply(ctx, p))
}

// appCallsHandler is POST appcalls.Route over b: on only with connectors
// and app calls on and the tokens to open (Config.AppCallTokens).
func appCallsHandler(cfg Config, b connectorBroker) http.Handler {
	h := &appcalls.Handler{
		Enabled: cfg.AppCalls && b != nil && cfg.AppCallTokens != nil, Tokens: cfg.AppCallTokens, DB: cfg.Store,
		Sessions: cfg.Sessions, Revalidator: cfg.Revalidator, Roles: cfg.Roles,
		Origin: appCallOrigin(cfg), Plans: cfg.Plans,
		Limiter: ratelimit.NewBuckets(), PublicURL: cfg.MCP.PublicURL, Now: cfg.Now,
	}
	if b != nil {
		h.Broker, h.Planner = b, b.Action(requestCaller(cfg.Roles, nil))
	}
	return h
}

// registerAppCallConsents adds the consent routes to api: on only with
// connectors and app calls on.
func registerAppCallConsents(api huma.API, cfg Config, b connectorBroker) {
	a := &appcalls.ConsentAPI{
		Enabled: cfg.AppCalls && b != nil && cfg.AppCallTokens != nil, DB: cfg.Store, Roles: cfg.Roles,
		Origin: appCallOrigin(cfg), Now: cfg.Now,
	}
	if cfg.Connectors != nil {
		a.Connectors = cfg.Connectors
	}
	a.Register(api)
}

// appCallOrigin is where apps are served, for app calls; with no exposure
// it counts as the UI's host, which refuses them.
func appCallOrigin(cfg Config) authz.Origin {
	if cfg.Exposure == nil {
		return authz.Origin{Shared: true, OneHost: true}
	}
	return authz.OriginOf(cfg.Exposure, cfg.Sharing.AllowOneHost)
}
