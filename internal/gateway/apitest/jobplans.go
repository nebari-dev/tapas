package apitest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/nebari-dev/javo/internal/capacity/nodes"
	ctrljobs "github.com/nebari-dev/javo/internal/controller/jobs"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/clusterview/kubeview"
	"github.com/nebari-dev/javo/internal/gateway/environments"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/namespaces"
	"github.com/nebari-dev/javo/internal/gateway/sizing"
)

// JobsAPI is a jobs API over the fixture's store and cluster, built as the
// gateway builds its own: what the job-connectors plan action checks and
// writes jobs through (broker.JobWriter).
func (f *Fixture) JobsAPI() *jobs.API {
	return &jobs.API{
		DB: f.Db, Namespaces: namespaces.New(f.placement, kubeview.Of(f.Client)),
		Rules:   sizing.Rules{Sizes: f.o.Sizes, Machines: nodes.Source{Reader: f.Client}, Roles: f.roles},
		Engines: f.o.Engines, Environments: &environments.API{Source: f.o.Environments},
	}
}

// As runs fn with the context of a POST the gateway's sign-in let through,
// as proposing and approving a plan are: one with the session cookie c,
// or with bearer, an API token, when it is not "". It fails the test when
// the request is not let through.
func (f *Fixture) As(c *http.Cookie, bearer string, fn func(ctx context.Context)) {
	f.T.Helper()
	now := f.o.Now
	if now == nil {
		now = time.Now
	}
	a := &authn.Authenticator{
		People: f.People, Roles: f.roles, Sessions: f.Store, Tokens: f.Tokens, Revalidator: f.Revalidator, Secure: f.secure,
		Clock: f.o.Now, GroupsMaxAge: f.groupsMaxAge,
		Apps: apps.AppTokenWanted(f.Db), Jobs: jobs.JobTokenWanted(f.Db),
		Agents: apps.AgentTokens(f.Db, ctrljobs.PeopleAccess{People: f.People, Roles: f.roles},
			apps.TrustPolicy{Config: !f.o.NoTrustedAgents, DB: f.Db}, now),
	}
	ran := false
	h := a.RequireUser(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ran = true
		fn(r.Context())
	}))
	r := httptest.NewRequest(http.MethodPost, "/api/plans", nil)
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	} else if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !ran {
		f.T.Fatalf("the request was not let through: %d %s", w.Code, w.Body)
	}
}
