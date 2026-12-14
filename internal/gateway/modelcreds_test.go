package gateway_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/ai/provider/openai"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
)

// modelCredsPath is a test route under RequireUser on which a test runs the
// credential source with the request's context.
const modelCredsPath = "/api/test/model-creds"

// modelService is the agentTokens service for the pack's model endpoint in
// these tests, and modelPlatform the platform default model.
const (
	modelService  = "models"
	modelAudience = "llm-api"
	modelPlatform = "platform-model"
	modelHidden   = "embed-1"
	modelMaxAge   = 7 * 24 * time.Hour
)

// modelMinter is the identity provider as the broker sees it: Mint gives
// "model-token-<offline>" for the audience asked, or err.
type modelMinter struct {
	mu  sync.Mutex
	err error
}

func (m *modelMinter) Mint(_ context.Context, offline, audience, _ string) (authprovider.Minted, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return authprovider.Minted{}, m.err
	}
	return authprovider.Minted{Token: "model-token-" + offline, Expires: time.Now().Add(time.Hour), Audience: []string{audience}}, nil
}

func (*modelMinter) RevokeOffline(context.Context, string) error { return nil }

func (m *modelMinter) fail(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

// noLister is the key manager when a test must not reach it: it answers an
// error and counts the calls.
type noLister struct {
	mu    sync.Mutex
	calls int
}

func (l *noLister) Models(context.Context, string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	return nil, errors.New("key manager not reachable in this test")
}

// clock is the broker's clock: real time moved by skew.
type clock struct {
	mu   sync.Mutex
	skew time.Duration
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.skew)
}

func (c *clock) set(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skew = d
}

// modelCredsFixture is a gateway in person mode's shape with a real agent
// token broker (over the real store and a fake minter) and a real model
// list source, and the credential source under test. alice has the apps
// coder (a coding agent with agentModel and agent pi), chatter (kind chat,
// agentModel, agent pi) and plain (no agent cap), and the job modelled
// (template sets agentModel and agent pi). She kept the offline token
// "off-alice".
type modelCredsFixture struct {
	*apitest.Fixture
	alice  *http.Cookie
	broker *agenttoken.Broker
	minter *modelMinter
	clock  *clock
	pack   *noLister
	source *personmodels.Source
	creds  gateway.ModelCredentials
	apps   map[string]*model.App
	job    model.Job
	// run is what the test route does with the request's context.
	run func(ctx context.Context)
}

func newModelCredsFixture(t *testing.T) *modelCredsFixture {
	t.Helper()
	return newModelCredsFixtureWith(t, nil)
}

// newModelCredsFixtureWith is newModelCredsFixture with p as the gateway's
// model proxy, when it is not nil.
func newModelCredsFixtureWith(t *testing.T, p *agentproxy.Proxy) *modelCredsFixture {
	t.Helper()
	appTpl := func(name, kind string, edit func(*model.TemplateSpec)) *model.Template {
		x := gatewaytest.Template(name, kind)
		x.Spec.DisplayName, x.Spec.APIToken, x.Spec.MaxSharing = name, true, model.AccessPrivate
		edit(&x.Spec)
		return x
	}
	app := func(short, template string) *model.App {
		a := gatewaytest.Workspace(short, apitest.LocalAlice(), short)
		a.Template = template
		return a
	}
	jobTpl := apitest.JobTemplateObj()
	jobTpl.Name, jobTpl.Spec.DisplayName, jobTpl.Spec.APIToken = "lab-model", "lab-model", true
	jobTpl.Spec.AgentModel, jobTpl.Spec.Agent = true, "pi"
	job := apitest.JobObj(apitest.LocalAlice(), "modelled")
	job.Spec.Template = jobTpl.Name
	apps := map[string]*model.App{
		"coder":   app("coder", "pi-model"),
		"chatter": app("chatter", "chat-model"),
		"plain":   app("plain", "agent"),
	}
	objs := []any{
		apitest.AgentTemplate(), jobTpl, job,
		appTpl("pi-model", "pi", func(s *model.TemplateSpec) { s.AgentModel, s.Agent = true, "pi" }),
		appTpl("chat-model", "chat", func(s *model.TemplateSpec) { s.AgentModel, s.Agent = true, "pi" }),
	}
	for _, a := range apps {
		objs = append(objs, a)
	}
	var db *store.Store
	o := apitest.Options{Engines: apitest.TestEngines(), GroupsMaxAge: modelMaxAge,
		JobModels: func(ctx context.Context, id string) (string, bool, error) {
			j, err := db.Jobs().Get(ctx, id)
			if err != nil {
				return "", false, err
			}
			tpl, err := db.Templates().Get(ctx, j.Spec.Template)
			if err != nil {
				return "", false, err
			}
			return tpl.Spec.Agent, tpl.Spec.AgentModel, nil
		}}
	if p != nil {
		o.AgentModel = p
	}
	f := &modelCredsFixture{Fixture: apitest.New(t, o, objs...), minter: &modelMinter{}, clock: &clock{}, pack: &noLister{}, apps: apps}
	db = f.Db
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	f.broker, err = agenttoken.New(agenttoken.Config{
		Services: []agenttoken.Service{{Name: modelService, Audience: modelAudience, Scope: "openid", MinScope: token.ScopeRead}},
		Rows:     db.OfflineTokens(), Key: key, Minter: f.minter, MaxAge: modelMaxAge, Now: f.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.source = &personmodels.Source{Rows: db.PersonModels(), Pack: f.pack, Tokens: f.broker, Service: modelService, Hidden: []string{modelHidden}}
	f.creds = gateway.ModelCredentials{Tokens: f.broker, Service: modelService, Source: f.source, Default: modelPlatform}
	f.Srv.API.Adapter().Handle(&huma.Operation{Method: http.MethodGet, Path: modelCredsPath}, func(hctx huma.Context) {
		f.run(hctx.Context())
		hctx.SetStatus(http.StatusNoContent)
	})
	f.alice = f.LoginAlice()
	for _, a := range apps {
		*a = *f.GetWorkspace(a.Owner, a.Name)
	}
	if f.job, err = db.Jobs().GetByOwnerName(context.Background(), apitest.LocalAlice(), "modelled"); err != nil {
		t.Fatal(err)
	}
	f.keep()
	f.putModels([]string{"gpt-4o", modelPlatform, modelHidden})
	return f
}

// keep stores alice's offline token, as a sign-in does.
func (f *modelCredsFixture) keep() {
	f.T.Helper()
	if err := f.broker.Keep(context.Background(), apitest.LocalAlice(), "off-alice"); err != nil {
		f.T.Fatal(err)
	}
}

// putModels stores alice's model list, fetched now.
func (f *modelCredsFixture) putModels(list []string) {
	f.T.Helper()
	if err := f.Db.PersonModels().Put(context.Background(), store.PersonModelList{Person: apitest.LocalAlice(), Models: list, FetchedAt: time.Now()}); err != nil {
		f.T.Fatal(err)
	}
}

// caller is a way alice calls: her browser session, a personal token, an
// app's token or a job's token.
type caller func(f *modelCredsFixture) (bearer string, cookie *http.Cookie)

func bySession(f *modelCredsFixture) (string, *http.Cookie) { return "", f.alice }

func byPersonal(f *modelCredsFixture) (string, *http.Cookie) {
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()},
		token.Token{Name: "laptop", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite})
	if err != nil {
		f.T.Fatal(err)
	}
	return text, nil
}

func byApp(name string) caller {
	return func(f *modelCredsFixture) (string, *http.Cookie) {
		return f.AppToken(f.apps[name], token.ScopeReadWrite), nil
	}
}

func byJob(f *modelCredsFixture) (string, *http.Cookie) {
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: "job modelled", Owner: f.job.Owner, Scope: token.ScopeReadWrite, Job: f.job.ID,
	})
	if err != nil {
		f.T.Fatal(err)
	}
	return text, nil
}

// do sends one request as c and runs fn with its context.
func (f *modelCredsFixture) do(c caller, fn func(ctx context.Context)) {
	f.T.Helper()
	bearer, cookie := c(f)
	ran := false
	f.run = func(ctx context.Context) { ran = true; fn(ctx) }
	r := httptest.NewRequest(http.MethodGet, modelCredsPath, nil)
	r.Header.Set(authn.RequestHeader, "1")
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	if !ran {
		f.T.Fatalf("the test route did not run: %d %s", w.Code, w.Body)
	}
}

// For and ForAgent (spec T9, the test row "Tapas to Keycloak"): each caller
// kind gets alice's token for the model service, the tags of its kind as
// headers (each left out when empty), and her default model from her list
// without hidden ids. A platform feature names itself in the agent tag.
func TestModelCredentialsPerCaller(t *testing.T) {
	f := newModelCredsFixture(t)
	const bearer = "model-token-off-alice"
	coder := func() string { return f.apps["coder"].Namespace + "/" + f.apps["coder"].ObjectName() }
	chatter := func() string { return f.apps["chatter"].Namespace + "/" + f.apps["chatter"].ObjectName() }
	for _, tc := range []struct {
		name    string
		caller  caller
		feature string // "": ForAgent
		headers func() map[string]string
	}{
		{name: "a browser session, explain", caller: bySession, feature: "explain",
			headers: func() map[string]string {
				return map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": "explain"}
			}},
		{name: "a personal token, draft", caller: byPersonal, feature: "draft",
			headers: func() map[string]string {
				return map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": "draft"}
			}},
		{name: "a feature name the usage collector would drop is left out", caller: bySession, feature: "not a tag!",
			headers: func() map[string]string { return map[string]string{"x-llm-usage-surface": "platform"} }},
		{name: "a browser session, agent", caller: bySession,
			headers: func() map[string]string { return map[string]string{"x-llm-usage-surface": "platform"} }},
		{name: "a coding agent's app", caller: byApp("coder"),
			headers: func() map[string]string {
				return map[string]string{"x-llm-usage-surface": "app", "x-llm-usage-agent": "pi", "x-llm-usage-instance": coder()}
			}},
		{name: "a chat app", caller: byApp("chatter"),
			headers: func() map[string]string {
				return map[string]string{"x-llm-usage-surface": "chat", "x-llm-usage-agent": "pi", "x-llm-usage-instance": chatter()}
			}},
		{name: "a coding agent's app calling a platform feature keeps its tags", caller: byApp("coder"), feature: "explain",
			headers: func() map[string]string {
				return map[string]string{"x-llm-usage-surface": "app", "x-llm-usage-agent": "pi", "x-llm-usage-instance": coder()}
			}},
		{name: "a job with agentModel", caller: byJob,
			headers: func() map[string]string {
				return map[string]string{"x-llm-usage-surface": "job", "x-llm-usage-agent": "pi", "x-llm-usage-instance": f.job.ID}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got provider.Credential
			var err error
			f.do(tc.caller, func(ctx context.Context) {
				if tc.feature == "" {
					got, err = f.creds.ForAgent(ctx)
				} else {
					got, err = f.creds.For(ctx, tc.feature)
				}
			})
			if err != nil {
				t.Fatalf("credential: %v", err)
			}
			if got.Bearer != bearer {
				t.Errorf("bearer is not alice's model token")
			}
			if want := tc.headers(); !maps.Equal(got.Headers, want) {
				t.Errorf("headers %v, want %v", got.Headers, want)
			}
			wantModel, _ := personmodels.Default(modelPlatform, []string{"gpt-4o", modelPlatform})
			if got.Model != wantModel || got.Model != modelPlatform {
				t.Errorf("model %q, want %q", got.Model, wantModel)
			}
			if !slices.Equal(got.Models, []string{"gpt-4o", modelPlatform}) {
				t.Errorf("models %v, want her list without the hidden id", got.Models)
			}
		})
	}
}

// The sign-in split (spec T18, Q66, journey 3d): a self-revoked person and
// one whose sign-in aged out both get an error wrapping ErrSignInAgain and
// ErrAccessOff; a blocked person one wrapping ErrSignInAgain and
// ErrAccessBlocked, never ErrAccessOff; a provider that cannot mint is
// ErrUnavailable from both packages. After a new sign-in (and an unblock)
// both For and ForAgent work again. No credential source answer names the
// token, and no log line carries it.
func TestModelCredentialsAccessStates(t *testing.T) {
	logs := captureModelLogs(t)
	f := newModelCredsFixture(t)
	ctx := context.Background()
	admin := model.Actor{Person: apitest.LocalAlice()}
	for _, tc := range []struct {
		name   string
		before func()
		after  func()
		want   []error // nil: works
		not    []error
	}{
		{name: "signed in", want: nil},
		{name: "self-revoked",
			before: func() {
				if err := f.broker.Revoke(ctx, admin, apitest.LocalAlice()); err != nil {
					t.Fatal(err)
				}
			},
			after: f.keep,
			want:  []error{agenttoken.ErrSignInAgain, provider.ErrAccessOff}, not: []error{provider.ErrAccessBlocked}},
		{name: "sign-in aged out",
			before: func() { f.clock.set(modelMaxAge + time.Hour) },
			after:  func() { f.clock.set(0); f.keep() },
			want:   []error{agenttoken.ErrSignInAgain, provider.ErrAccessOff}, not: []error{provider.ErrAccessBlocked}},
		{name: "blocked",
			before: func() {
				if err := f.broker.Block(ctx, admin, apitest.LocalAlice()); err != nil {
					t.Fatal(err)
				}
			},
			after: func() {
				if err := f.broker.Unblock(ctx, admin, apitest.LocalAlice()); err != nil {
					t.Fatal(err)
				}
				f.keep()
			},
			want: []error{agenttoken.ErrSignInAgain, provider.ErrAccessBlocked}, not: []error{provider.ErrAccessOff}},
		{name: "the provider cannot mint",
			before: func() { f.minter.fail(authprovider.ErrUnavailable); f.keep() }, // a new gen: nothing cached
			after:  func() { f.minter.fail(nil) },
			want:   []error{agenttoken.ErrUnavailable, provider.ErrUnavailable},
			not:    []error{provider.ErrAccessOff, provider.ErrAccessBlocked}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.before != nil {
				tc.before()
			}
			for _, kind := range []struct {
				name string
				get  func(ctx context.Context) (provider.Credential, error)
			}{
				{name: "For", get: func(ctx context.Context) (provider.Credential, error) { return f.creds.For(ctx, "explain") }},
				{name: "ForAgent", get: f.creds.ForAgent},
			} {
				var got provider.Credential
				var err error
				f.do(byApp("coder"), func(ctx context.Context) { got, err = kind.get(ctx) })
				if tc.want == nil {
					if err != nil || got.Bearer == "" {
						t.Errorf("%s: %v, bearer set %v; want a credential", kind.name, err, got.Bearer != "")
					}
					continue
				}
				if err != nil && (strings.Contains(err.Error(), "model-token-") || strings.Contains(err.Error(), "off-alice")) {
					t.Errorf("%s: the error text carries a token", kind.name)
				}
				for _, w := range tc.want {
					if !errors.Is(err, w) {
						t.Errorf("%s: %v does not wrap %v", kind.name, err, w)
					}
				}
				for _, n := range tc.not {
					if errors.Is(err, n) {
						t.Errorf("%s: %v wraps %v", kind.name, err, n)
					}
				}
				if got.Bearer != "" || got.Headers != nil {
					t.Errorf("%s: a refusal carries a credential", kind.name)
				}
			}
			if tc.after != nil {
				tc.after()
				// After a new sign-in both work again.
				for _, kind := range []string{"For", "ForAgent"} {
					var err error
					f.do(byApp("coder"), func(ctx context.Context) {
						if kind == "For" {
							_, err = f.creds.For(ctx, "explain")
						} else {
							_, err = f.creds.ForAgent(ctx)
						}
					})
					if err != nil {
						t.Errorf("%s after a new sign-in: %v", kind, err)
					}
				}
			}
		})
	}
	if strings.Contains(logs.String(), "model-token-") || strings.Contains(logs.String(), "off-alice") {
		t.Error("a log line carries a token")
	}
	if !strings.Contains(logs.String(), "agent_token.issued") {
		t.Error("no broker log was captured: the check above proves nothing")
	}
}

// lockedLogs is a buffer slog writes to from any goroutine.
type lockedLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLogs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// captureModelLogs sends every log line, Debug included, to a buffer for
// the test's length. The test must not run in parallel.
func captureModelLogs(t *testing.T) *lockedLogs {
	t.Helper()
	l := &lockedLogs{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return l
}

// The model a call goes with (spec T11, Q21, Q61): the platform default
// when the list has it, else the list's first id, never a hidden one; with
// no stored list, the platform default alone unless it is hidden; a stored list
// with no visible id is no allowed model: ForAgent answers no model and an
// empty list (so the proxy refuses every model), and For refuses the call,
// so a platform feature never sends the hidden or unlisted platform default.
// Models (for Proxy.Models) answers the visible list, the one platform
// default when no list is stored, and an empty list when none is visible.
func TestModelCredentialsModelChoice(t *testing.T) {
	f := newModelCredsFixture(t)
	for _, tc := range []struct {
		name       string
		platform   string   // "": modelPlatform
		stored     []string // nil: no row
		wantModel  string
		wantModels []string // the credential's
		wantList   []string // Models'
		forRefused bool
	}{
		{name: "the list has the platform default", stored: []string{"gpt-4o", modelPlatform},
			wantModel: modelPlatform, wantModels: []string{"gpt-4o", modelPlatform}, wantList: []string{"gpt-4o", modelPlatform}},
		{name: "the list lacks the platform default",
			stored:    []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o"},
			wantModel: "openrouter/anthropic/claude-sonnet:beta", wantModels: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o"},
			wantList: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o"}},
		{name: "a hidden id first is never the default", stored: []string{modelHidden, "gpt-4o"},
			wantModel: "gpt-4o", wantModels: []string{"gpt-4o"}, wantList: []string{"gpt-4o"}},
		{name: "ids differ only in case", stored: []string{"Platform-Model", "gpt-4o"},
			wantModel: "Platform-Model", wantModels: []string{"Platform-Model", "gpt-4o"}, wantList: []string{"Platform-Model", "gpt-4o"}},
		{name: "no stored list", stored: nil,
			wantModel: modelPlatform, wantModels: []string{modelPlatform}, wantList: []string{modelPlatform}},
		{name: "no stored list, default hidden", platform: modelHidden, stored: nil,
			wantModel: "", wantModels: []string{}, wantList: []string{}, forRefused: true},
		{name: "only hidden ids", stored: []string{modelHidden},
			wantModel: "", wantModels: []string{}, wantList: []string{}, forRefused: true},
		{name: "an empty list", stored: []string{},
			wantModel: "", wantModels: []string{}, wantList: []string{}, forRefused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.stored == nil {
				if err := f.Db.PersonModels().Delete(context.Background(), apitest.LocalAlice()); err != nil {
					t.Fatal(err)
				}
			} else {
				f.putModels(tc.stored)
			}
			creds := f.creds
			if tc.platform != "" {
				creds.Default = tc.platform
			}
			var agent, feature provider.Credential
			var agentErr, featureErr, listErr error
			var list []string
			f.do(byApp("coder"), func(ctx context.Context) {
				agent, agentErr = creds.ForAgent(ctx)
				feature, featureErr = creds.For(ctx, "explain")
				list, listErr = creds.Models(ctx, apitest.LocalAlice())
			})
			if agentErr != nil {
				t.Fatalf("ForAgent: %v", agentErr)
			}
			if agent.Model != tc.wantModel || !slices.Equal(agent.Models, tc.wantModels) || (agent.Models == nil) != (tc.wantModels == nil) {
				t.Errorf("ForAgent model %q models %#v, want %q %#v", agent.Model, agent.Models, tc.wantModel, tc.wantModels)
			}
			if tc.forRefused {
				if featureErr == nil || feature.Bearer != "" {
					t.Errorf("For: %v, bearer set %v; want a refusal", featureErr, feature.Bearer != "")
				}
				if errors.Is(featureErr, provider.ErrAccessOff) || errors.Is(featureErr, provider.ErrAccessBlocked) {
					t.Errorf("For: %v reads as an access refusal", featureErr)
				}
			} else if featureErr != nil || feature.Model != tc.wantModel {
				t.Errorf("For: %v model %q, want %q", featureErr, feature.Model, tc.wantModel)
			}
			if listErr != nil || !slices.Equal(list, tc.wantList) || list == nil {
				t.Errorf("Models: %v %#v, want %#v", listErr, list, tc.wantList)
			}
		})
	}
}

// Models answers only for the request's own person, and a caller that may
// not call a model as a person (an app with no agentModel) gets no
// credential and no list, with ErrNoModelCaller.
func TestModelCredentialsRefuseOtherCallers(t *testing.T) {
	f := newModelCredsFixture(t)
	for _, tc := range []struct {
		name   string
		caller caller
		person string
		want   error
	}{
		{name: "an app with no agent cap", caller: byApp("plain"), person: apitest.LocalAlice(), want: authn.ErrNoModelCaller},
		{name: "another person's list", caller: bySession, person: apitest.PersonID("bob"), want: gateway.ErrNotRequestsPerson},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cred provider.Credential
			var credErr, listErr error
			var list []string
			f.do(tc.caller, func(ctx context.Context) {
				if tc.person == apitest.LocalAlice() {
					cred, credErr = f.creds.ForAgent(ctx)
				}
				list, listErr = f.creds.Models(ctx, tc.person)
			})
			if cred.Bearer != "" {
				t.Error("a credential for a caller that may not have one")
			}
			if list != nil || listErr == nil {
				t.Errorf("Models: %v %v, want a refusal", list, listErr)
			}
			if !errors.Is(listErr, tc.want) {
				t.Errorf("Models: %v, want %v", listErr, tc.want)
			}
			if tc.person == apitest.LocalAlice() && !errors.Is(credErr, tc.want) {
				t.Errorf("ForAgent: %v, want %v", credErr, tc.want)
			}
		})
	}
}

// statusDown refuses every token as the broker does for a person with no
// usable sign-in, and cannot read anyone's agent access.
type statusDown struct{}

func (statusDown) Token(context.Context, agenttoken.Request) (agenttoken.Issued, error) {
	return agenttoken.Issued{}, agenttoken.ErrSignInAgain
}

func (statusDown) Status(context.Context, string) (agenttoken.Status, error) {
	return agenttoken.Status{}, errors.New("database down")
}

// When the broker refuses and the person's agent access cannot be read,
// whether an admin blocked them is unknown: the answer is unavailable, and
// neither access text nor ErrSignInAgain is wrapped, so no blocked person
// is told to sign in again.
func TestModelCredentialsUnknownAccessIsUnavailable(t *testing.T) {
	f := newModelCredsFixture(t)
	creds := gateway.ModelCredentials{Tokens: statusDown{}, Service: modelService, Source: f.source, Default: modelPlatform}
	for _, tc := range []struct {
		name string
		get  func(ctx context.Context) (provider.Credential, error)
	}{
		{name: "For", get: func(ctx context.Context) (provider.Credential, error) { return creds.For(ctx, "explain") }},
		{name: "ForAgent", get: creds.ForAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			f.do(byApp("coder"), func(ctx context.Context) { _, err = tc.get(ctx) })
			if !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("%v does not wrap ErrUnavailable", err)
			}
			for _, n := range []error{agenttoken.ErrSignInAgain, provider.ErrAccessOff, provider.ErrAccessBlocked} {
				if errors.Is(err, n) {
					t.Errorf("%v wraps %v", err, n)
				}
			}
		})
	}
}

// emptyTokens issues an empty token with no error, which a broker must
// never do.
type emptyTokens struct{}

func (emptyTokens) Token(context.Context, agenttoken.Request) (agenttoken.Issued, error) {
	return agenttoken.Issued{}, nil
}

func (emptyTokens) Status(context.Context, string) (agenttoken.Status, error) {
	return agenttoken.Status{Active: true}, nil
}

// An empty token fails closed (Slice 21 ruling): no credential, an error
// wrapping ErrUnavailable, so it is never sent with a configured key.
func TestModelCredentialsEmptyTokenFailsClosed(t *testing.T) {
	f := newModelCredsFixture(t)
	creds := gateway.ModelCredentials{Tokens: emptyTokens{}, Service: modelService, Source: f.source, Default: modelPlatform}
	for _, tc := range []struct {
		name string
		get  func(ctx context.Context) (provider.Credential, error)
	}{
		{name: "For", get: func(ctx context.Context) (provider.Credential, error) { return creds.For(ctx, "explain") }},
		{name: "ForAgent", get: creds.ForAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got provider.Credential
			var err error
			f.do(byApp("coder"), func(ctx context.Context) { got, err = tc.get(ctx) })
			if !errors.Is(err, provider.ErrUnavailable) || got.Headers != nil || got.Model != "" {
				t.Errorf("credential %+v, %v; want none and ErrUnavailable", got, err)
			}
		})
	}
}

// A job's token reaches the model proxy only in person mode (the proxy has
// Credentials) and only for a job whose template sets agentModel (spec T2,
// Q44, journey 4): its call goes out with alice's token, tagged job. In
// shared mode (no Credentials) the proxy refuses it, as before, while a
// coding agent's app still gets through.
func TestJobTokensReachTheModelProxyOnlyInPersonMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		person bool
		caller caller
		status int
	}{
		{name: "a job with agentModel, person mode", person: true, caller: byJob, status: http.StatusOK},
		{name: "a job with agentModel, shared mode", caller: byJob, status: http.StatusForbidden},
		{name: "a coding agent's app, shared mode", caller: byApp("coder"), status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu   sync.Mutex
				seen []http.Header
			)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Clone())
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[]}`))
			}))
			t.Cleanup(up.Close)
			p := &agentproxy.Proxy{
				Upstream:        apitest.FixedUpstream(agentproxy.Upstream{BaseURL: up.URL, APIKey: "sk-admin", Model: modelPlatform}),
				MaxRequestBytes: 1 << 20,
			}
			f := newModelCredsFixtureWith(t, p)
			if tc.person {
				p.Credentials, p.Models = f.creds.ForAgent, f.creds.Models
			}
			bearer, _ := tc.caller(f)
			w := f.Bearer(http.MethodPost, agentproxy.Route+"/chat/completions", `{"model":"gpt-4o","messages":[]}`, bearer, nil)
			if w.Code != tc.status {
				t.Fatalf("answer %d %s, want %d", w.Code, w.Body, tc.status)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.status != http.StatusOK {
				if len(seen) != 0 {
					t.Fatalf("the provider was called %d times", len(seen))
				}
				return
			}
			if len(seen) != 1 {
				t.Fatalf("the provider was called %d times, want once", len(seen))
			}
			if !tc.person {
				return
			}
			got := seen[0]
			if got.Get("Authorization") != "Bearer model-token-off-alice" {
				t.Error("the call did not carry alice's model token")
			}
			want := map[string]string{"x-llm-usage-surface": "job", "x-llm-usage-agent": "pi", "x-llm-usage-instance": f.job.ID}
			for name, v := range want {
				if got.Get(name) != v {
					t.Errorf("%s = %q, want %q", name, got.Get(name), v)
				}
			}
		})
	}
}

// When the broker refuses and the person's agent access cannot be read,
// the call answers unavailable (above) and the cause is logged once at
// Warn, naming the person and the store's error, never a token, so an
// operator can see why people get "cannot be checked right now".
func TestModelCredentialsLogTheUnknownAccessCause(t *testing.T) {
	f := newModelCredsFixture(t)
	creds := gateway.ModelCredentials{Tokens: statusDown{}, Service: modelService, Source: f.source, Default: modelPlatform}
	for _, tc := range []struct {
		name string
		get  func(ctx context.Context) error
	}{
		{name: "For", get: func(ctx context.Context) error { _, err := creds.For(ctx, "explain"); return err }},
		{name: "ForAgent", get: func(ctx context.Context) error { _, err := creds.ForAgent(ctx); return err }},
		{name: "Models", get: func(ctx context.Context) error {
			_, err := creds.Models(ctx, apitest.LocalAlice())
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureModelLogs(t)
			f.do(byApp("coder"), func(ctx context.Context) {
				if err := tc.get(ctx); !errors.Is(err, provider.ErrUnavailable) {
					t.Errorf("%v does not wrap ErrUnavailable", err)
				}
			})
			var lines []string
			for _, l := range strings.Split(logs.String(), "\n") {
				if strings.Contains(l, "ai.access_check_failed") {
					lines = append(lines, l)
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "level=WARN") || !strings.Contains(lines[0], "database down") || !strings.Contains(lines[0], apitest.LocalAlice()) {
				t.Fatalf("log lines %q, want one Warn naming alice and the cause", lines)
			}
			if strings.Contains(logs.String(), "model-token-") || strings.Contains(logs.String(), "off-alice") {
				t.Fatal("a token was logged")
			}
		})
	}
}

// Models (GET /models in person mode) asks the broker before it reads the
// person's list, as For and ForAgent do: a person whose access is off or
// blocked gets that answer, not their list, and a broker that cannot mint
// is unavailable. A signed-in person gets their list.
func TestModelCredentialsModelsAskTheBrokerFirst(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		before func(f *modelCredsFixture)
		want   error // nil: the list
	}{
		{name: "signed in", before: func(*modelCredsFixture) {}},
		{name: "self-revoked", before: func(f *modelCredsFixture) {
			if err := f.broker.Revoke(ctx, model.Actor{Person: apitest.LocalAlice()}, apitest.LocalAlice()); err != nil {
				t.Fatal(err)
			}
		}, want: provider.ErrAccessOff},
		{name: "blocked", before: func(f *modelCredsFixture) {
			if err := f.broker.Block(ctx, model.Actor{Person: apitest.LocalAlice()}, apitest.LocalAlice()); err != nil {
				t.Fatal(err)
			}
		}, want: provider.ErrAccessBlocked},
		{name: "the provider cannot mint", before: func(f *modelCredsFixture) { f.minter.fail(authprovider.ErrUnavailable) }, want: provider.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newModelCredsFixture(t)
			tc.before(f)
			var (
				list []string
				err  error
			)
			f.do(byApp("coder"), func(ctx context.Context) { list, err = f.creds.Models(ctx, apitest.LocalAlice()) })
			if tc.want == nil {
				if err != nil || !slices.Equal(list, []string{"gpt-4o", modelPlatform}) {
					t.Fatalf("Models = %v, %v", list, err)
				}
				return
			}
			if !errors.Is(err, tc.want) || list != nil {
				t.Fatalf("Models = %v, %v; want no list and %v", list, err, tc.want)
			}
		})
	}
}

// keeperStub is the agent token broker as the sign-in keeper sees it: Keep
// answers err.
type keeperStub struct{ err error }

func (keeperStub) Wanted(context.Context, string) (bool, error) { return true, nil }
func (k keeperStub) Keep(context.Context, string, string) error { return k.err }

// heldRefresh is a model list refresh that waits for release before it
// answers err, and records what it was asked and its context then.
type heldRefresh struct {
	err     error
	release chan struct{}

	mu       sync.Mutex
	requests []agenttoken.Request
	ctxErr   error // the refresh context's error once released
	deadline bool
}

func (h *heldRefresh) Refresh(ctx context.Context, r agenttoken.Request) ([]string, error) {
	<-h.release
	_, deadline := ctx.Deadline()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests = append(h.requests, r)
	h.ctxErr, h.deadline = ctx.Err(), deadline
	return nil, h.err
}

// Task 41: a sign-in that keeps a person's offline token starts one
// refresh of their model list, as kind session, for the model service. The
// sign-in answers while the refresh is still running, on a context of its
// own (not cancelled with the sign-in's, and with a timeout), and the
// refresh's outcome never changes the sign-in's. A keep that fails starts
// none.
func TestSignInRefreshesThePersonsModels(t *testing.T) {
	storeErr := errors.New("store: disk full")
	for _, tc := range []struct {
		name        string
		keepErr     error
		refreshErr  error
		wantRefresh bool
	}{
		{name: "kept: one refresh", wantRefresh: true},
		{name: "kept, the refresh fails: the sign-in is unchanged", refreshErr: errors.New("key manager down"), wantRefresh: true},
		{name: "kept, the person must sign in again: the sign-in is unchanged", refreshErr: agenttoken.ErrSignInAgain, wantRefresh: true},
		{name: "blocked by an admin: none", keepErr: agenttoken.ErrBlocked},
		{name: "the switch off: none", keepErr: agenttoken.ErrOff},
		{name: "the store failed: none", keepErr: storeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &heldRefresh{err: tc.refreshErr, release: make(chan struct{})}
			k := &gateway.RefreshingKeeper{OfflineKeeper: keeperStub{err: tc.keepErr}, Source: h, Service: modelService}
			ctx, cancel := context.WithCancel(context.Background())
			kept := make(chan error, 1)
			go func() { kept <- k.Keep(ctx, "ada", "off-ada") }()
			var err error
			select {
			case err = <-kept:
			case <-time.After(30 * time.Second):
				close(h.release)
				t.Fatal("the sign-in waited for the model list refresh")
			}
			// The sign-in's request ends before the refresh runs.
			cancel()
			close(h.release)
			k.Wait()
			if !errors.Is(err, tc.keepErr) || (tc.keepErr == nil) != (err == nil) {
				t.Fatalf("Keep = %v, want %v", err, tc.keepErr)
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if !tc.wantRefresh {
				if len(h.requests) != 0 {
					t.Fatalf("refreshes %+v, want none", h.requests)
				}
				return
			}
			want := []agenttoken.Request{authn.SignInModelRequest("ada", modelService)}
			if !slices.Equal(h.requests, want) {
				t.Fatalf("refreshes %+v, want %+v", h.requests, want)
			}
			if h.requests[0].Agent.Kind != agenttoken.AgentSession {
				t.Fatalf("refresh kind %q, want session", h.requests[0].Agent.Kind)
			}
			if h.ctxErr != nil || !h.deadline {
				t.Fatalf("refresh context: err %v, deadline %v; want detached with a timeout", h.ctxErr, h.deadline)
			}
		})
	}
}

// recordingLister is the key manager: it lists models for every bearer
// and records the bearers it was asked with.
type recordingLister struct {
	models []string

	mu      sync.Mutex
	bearers []string
}

func (l *recordingLister) Models(_ context.Context, bearer string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bearers = append(l.bearers, bearer)
	return slices.Clone(l.models), nil
}

// Task 41, through the gateway's real sign-in host: in person mode a
// sign-in that keeps bob's offline token refreshes his stored model list
// from the key manager with his token for the model service. In shared mode
// (identity unset or shared) a sign-in keeps the token as before and starts
// no refresh.
func TestSignInRefreshesModelsOnlyInPersonMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		identity string
	}{
		{name: "identity unset"},
		{name: "shared", identity: "shared"},
		{name: "person", identity: "person"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			person := tc.identity == "person"
			cfg := &config.AICfg{Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://pack.invalid/v1", Identity: tc.identity}
			pack := &recordingLister{models: []string{"gpt-4o", "claude-x"}}
			catcher := &mountCatcher{}
			o := apitest.Options{
				Extra:       []authprovider.Provider{catcher},
				People:      []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})},
				AIConfigKey: adminKey, AIConfig: cfg, AIBuild: openai.New,
				AgentTokens:        &modelMinter{},
				AgentTokenServices: []agenttoken.Service{{Name: modelService, Audience: modelAudience, Scope: "openid", MinScope: token.ScopeRead}},
			}
			if person {
				cfg.Person = config.AIPersonCfg{Service: modelService, KeyManagerURL: "http://key-manager.invalid"}
				o.PersonPack = pack
			}
			f := apitest.New(t, o)
			ctx := context.Background()
			bob, err := f.People.BySubject(ctx, apitest.TestIssuer, "sub-bob")
			if err != nil {
				t.Fatal(err)
			}
			if err := catcher.host.KeepOfflineToken(ctx, identity.Claims{Issuer: apitest.TestIssuer, Subject: "sub-bob"}, "off-bob"); err != nil {
				t.Fatalf("KeepOfflineToken = %v", err)
			}
			if got := f.Srv.WaitSignInRefreshes(); got != person {
				t.Fatalf("sign-ins refresh model lists: %v, want %v", got, person)
			}
			if s, err := f.AgentTokens.Status(ctx, bob.Name); err != nil || !s.Active {
				t.Fatalf("Status = %+v, %v; want the token kept", s, err)
			}
			row, err := f.Db.PersonModels().Get(ctx, bob.Name)
			pack.mu.Lock()
			defer pack.mu.Unlock()
			if !person {
				if len(pack.bearers) != 0 || !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("shared mode: key manager asked %d times, row %+v, %v; want none", len(pack.bearers), row, err)
				}
				return
			}
			if want := []string{"model-token-off-bob"}; !slices.Equal(pack.bearers, want) {
				t.Fatalf("key manager bearers %v, want %v", pack.bearers, want)
			}
			if err != nil || !slices.Equal(row.Models, pack.models) {
				t.Fatalf("stored list %+v, %v; want %v", row, err, pack.models)
			}
		})
	}
}
