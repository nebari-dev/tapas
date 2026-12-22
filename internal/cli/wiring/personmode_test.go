package wiring

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/ai/aitest"
	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/buildinfo"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// personAI is an ai section in person mode as config validation passes it.
func personAI() config.AICfg {
	return config.AICfg{
		Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://llm-internal.pack.svc/v1", Identity: "person",
		Person: config.AIPersonCfg{Service: "models", KeyManagerURL: "http://key-manager.pack.svc:8080", HiddenModels: []string{"embed-1"}},
	}
}

// identities are the ai sections the person-mode components are built
// for, or not: shared mode (left out or named), AI off, and person mode.
func identities() []struct {
	name   string
	cfg    config.AICfg
	person bool
} {
	unset, shared, off := personAI(), personAI(), personAI()
	unset.Identity, shared.Identity, off.Enabled = "", "shared", false
	return []struct {
		name   string
		cfg    config.AICfg
		person bool
	}{
		{"identity left out (a default install)", unset, false},
		{"identity shared", shared, false},
		{"person mode with AI off", off, false},
		{"person mode", personAI(), true},
	}
}

type noMint struct{}

func (noMint) Mint(context.Context, string, string, string) (authprovider.Minted, error) {
	return authprovider.Minted{}, authprovider.ErrUnavailable
}
func (noMint) RevokeOffline(context.Context, string) error { return nil }

func testBroker(t *testing.T, db *store.Store) *agenttoken.Broker {
	t.Helper()
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := agenttoken.New(agenttoken.Config{
		Services: []agenttoken.Service{{Name: "models", Audience: "llm-api", Scope: "openid"}},
		Rows:     db.OfflineTokens(), Key: key, Minter: noMint{}, MaxAge: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Shared mode (and AI off) builds none of the person-mode components, and
// the coding agents' proxy records no model call spans, as before. Person
// mode builds the model list source over the key manager at
// ai.person.keyManagerURL, with the broker for ai.person.service (the same
// service the gateway's credential source reads from it), the refresh age
// personmodels.RefreshAge and the hidden ids; the proxy records each call.
func TestPersonModeComponentsFollowTheIdentity(t *testing.T) {
	ctx := context.Background()
	for _, tc := range identities() {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.New(t)
			broker := testBroker(t, db)
			src, err := PersonModels(tc.cfg, db, broker)
			if err != nil {
				t.Fatal(err)
			}
			jm := JobModels(tc.cfg, db)
			key, err := secrets.NewKey()
			if err != nil {
				t.Fatal(err)
			}
			var r provider.Registry
			r.Register("openai", func(provider.Config) (provider.Provider, error) { return aitest.New(), nil })
			live := aiSettings(tc.cfg, "", db, key, &r)
			p := AgentModel(ctx, tc.cfg, live, nil, nil, time.Second)
			if !tc.person {
				if src != nil || jm != nil {
					t.Fatalf("built in shared mode: source %v, job models set %v", src != nil, jm != nil)
				}
				if p != nil && p.Calls != nil {
					t.Fatal("the proxy records model calls in shared mode")
				}
				return
			}
			if src == nil || jm == nil || p == nil || p.Calls == nil {
				t.Fatalf("person mode: source %v, job models %v, proxy %v", src != nil, jm != nil, p != nil && p.Calls != nil)
			}
			pack, ok := src.Pack.(*packapi.Client)
			if !ok || pack.BaseURL != tc.cfg.Person.KeyManagerURL {
				t.Fatalf("key manager client %#v", src.Pack)
			}
			if src.Tokens != personmodels.Tokens(broker) || src.Rows == nil || src.Failures == nil {
				t.Fatalf("source tokens %v rows %v failures %v", src.Tokens, src.Rows != nil, src.Failures != nil)
			}
			if src.Service != tc.cfg.Person.Service || src.MaxAge != personmodels.RefreshAge || !slices.Equal(src.Hidden, tc.cfg.Person.HiddenModels) {
				t.Fatalf("source service %q max age %v hidden %v", src.Service, src.MaxAge, src.Hidden)
			}
		})
	}
}

// Person mode needs the broker: without one the start fails rather than
// build a source that cannot ask for a token.
func TestPersonModelsNeedsTheBroker(t *testing.T) {
	if _, err := PersonModels(personAI(), storetest.New(t), nil); err == nil {
		t.Fatal("person mode without a broker built a source")
	}
}

// spyProvider signals each model call, so a test sees the start self-test.
type spyProvider struct{ called chan struct{} }

func (s *spyProvider) ID() string { return "spy" }
func (s *spyProvider) Generate(context.Context, provider.Request) (provider.Response, error) {
	select {
	case s.called <- struct{}{}:
	default:
	}
	return provider.Response{JSON: []byte(`{"ok":true}`)}, nil
}

// Shared mode keeps the daily token budget and runs the provider self-test
// at start and after each change in Admin > Models, as before. Person mode
// has no budget (the pack's spend limit is the limit) and runs no self-test:
// there is no key, and nobody to call as (Q20).
func TestAIServiceBudgetAndSelfTestFollowTheIdentity(t *testing.T) {
	if buildinfo.Local {
		t.Skip("a binary built with the tag local has no AI service")
	}
	for _, tc := range identities() {
		if !tc.cfg.Enabled {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			spy := &spyProvider{called: make(chan struct{}, 1)}
			var r provider.Registry
			r.Register("openai", func(provider.Config) (provider.Provider, error) { return spy, nil })
			db := storetest.New(t)
			key, err := secrets.NewKey()
			if err != nil {
				t.Fatal(err)
			}
			live := aiSettings(tc.cfg, "a-key", db, key, &r)
			svc, err := AIService(ctx, tc.cfg, live, db, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.person {
				if _, ok := svc.Budget.(ai.NoBudget); !ok {
					t.Fatalf("person mode budget %T, want ai.NoBudget", svc.Budget)
				}
				if live.Changed != nil {
					t.Fatal("person mode runs a self-test after each change")
				}
				select {
				case <-spy.called:
					t.Fatal("person mode ran the start self-test")
				case <-time.After(300 * time.Millisecond):
				}
				return
			}
			if _, ok := svc.Budget.(*ai.DBBudget); !ok {
				t.Fatalf("shared mode budget %T, want *ai.DBBudget", svc.Budget)
			}
			if live.Changed == nil {
				t.Fatal("shared mode lost the self-test after a change")
			}
			select {
			case <-spy.called:
			case <-time.After(10 * time.Second):
				t.Fatal("shared mode did not run the start self-test")
			}
		})
	}
}

// In person mode a job may call a model as its owner only when its
// template sets agentModel; the agent tag is the template's agent. A job
// that is gone, or deleted, is not admitted. Shared mode admits no job.
func TestJobModelsFollowTheJobsTemplate(t *testing.T) {
	ctx := context.Background()
	modelTpl := apitest.JobTemplateObj()
	modelTpl.Name, modelTpl.Spec.DisplayName = "lab-model", "lab-model"
	modelTpl.Spec.AgentModel, modelTpl.Spec.Agent, modelTpl.Spec.APIToken = true, "pi", true
	plainTpl := apitest.JobTemplateObj()
	modelled := apitest.JobObj(apitest.LocalAlice(), "modelled")
	modelled.Spec.Template = modelTpl.Name
	gone := apitest.JobObj(apitest.LocalAlice(), "gone")
	gone.Spec.Template = modelTpl.Name
	plain := apitest.JobObj(apitest.LocalAlice(), "plain")
	goneTpl := apitest.JobTemplateObj()
	goneTpl.Name, goneTpl.Spec.DisplayName = "lab-gone", "lab-gone"
	goneTpl.Spec.AgentModel, goneTpl.Spec.Agent, goneTpl.Spec.APIToken = true, "pi", true
	orphan := apitest.JobObj(apitest.LocalAlice(), "orphan")
	orphan.Spec.Template = goneTpl.Name
	f := apitest.New(t, apitest.Options{Engines: apitest.TestEngines()}, modelTpl, plainTpl, goneTpl, modelled, gone, plain, orphan)
	id := func(name string) string {
		j, err := f.Db.Jobs().GetByOwnerName(ctx, apitest.LocalAlice(), name)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	goneID := id("gone")
	if err := f.Db.Jobs().MarkDeleted(ctx, model.Actor{Person: apitest.LocalAlice()}, goneID); err != nil {
		t.Fatal(err)
	}
	if err := f.Db.Templates().Delete(ctx, model.Actor{Person: apitest.LocalAlice()}, goneTpl.Name); err != nil {
		t.Fatal(err)
	}
	jm := JobModels(personAI(), f.Db)
	for _, tc := range []struct {
		name, job, agent string
		ok               bool
	}{
		{"its template sets agentModel", id("modelled"), "pi", true},
		{"its template does not", id("plain"), "", false},
		{"a deleted job", goneID, "", false},
		{"no such job", "no-such-job", "", false},
		{"its template is gone", id("orphan"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent, ok, err := jm(ctx, tc.job)
			if err != nil || ok != tc.ok || agent != tc.agent {
				t.Fatalf("JobModels = %q, %v, %v; want %q, %v", agent, ok, err, tc.agent, tc.ok)
			}
		})
	}
	shared := personAI()
	shared.Identity = "shared"
	if JobModels(shared, f.Db) != nil {
		t.Fatal("shared mode admits jobs")
	}

	// A store that cannot be read is an error (RequireUser answers 500),
	// never an admission. Last: it closes the store.
	modelledID := id("modelled")
	if err := f.Db.Close(); err != nil {
		t.Fatal(err)
	}
	if agent, ok, err := jm(ctx, modelledID); err == nil || ok || agent != "" {
		t.Fatalf("JobModels on a closed store = %q, %v, %v; want an error", agent, ok, err)
	}
}

// The key manager client for the limit routes is built in person mode
// only, at ai.person.keyManagerURL; shared mode, a default install and AI
// off get none, so the limit routes stay off.
func TestPackAPIFollowsTheIdentity(t *testing.T) {
	for _, tc := range identities() {
		t.Run(tc.name, func(t *testing.T) {
			got := PackAPI(tc.cfg)
			if !tc.person {
				if got != nil {
					t.Fatalf("PackAPI = %#v, want nil", got)
				}
				return
			}
			if got == nil || got.BaseURL != tc.cfg.Person.KeyManagerURL || got.HTTP != nil {
				t.Fatalf("PackAPI = %#v, want a client at %q", got, tc.cfg.Person.KeyManagerURL)
			}
		})
	}
}

// In person mode an agent pod gets its owner's stored list without hidden
// ids, the platform default first when it is listed, else the list's first;
// with no row the platform default alone; an all-hidden list gives no model.
// Shared mode and AI off build nothing.
func TestAgentPodModelsFollowTheOwnersList(t *testing.T) {
	ctx := context.Background()
	f := apitest.New(t, apitest.Options{})
	put := func(person string, models []string) {
		t.Helper()
		if err := f.Db.PersonModels().Put(ctx, store.PersonModelList{Person: person, Models: models, FetchedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	put("with-default", []string{"gpt-4o", "pack/default", "embed-1"})
	put("without-default", []string{"claude-x", "embed-1", "gpt-4o"})
	put("all-hidden", []string{"embed-1"})
	put("empty", []string{})
	platform := func(context.Context) (string, error) { return "pack/default", nil }
	pm := AgentPodModels(personAI(), f.Db, platform)
	for _, tc := range []struct {
		person string
		models []string
		model  string
	}{
		{"with-default", []string{"pack/default", "gpt-4o"}, "pack/default"},
		{"without-default", []string{"claude-x", "gpt-4o"}, "claude-x"},
		{"no-row", []string{"pack/default"}, "pack/default"},
		{"all-hidden", []string{}, ""},
		{"empty", []string{}, ""},
	} {
		t.Run(tc.person, func(t *testing.T) {
			models, model, err := pm(ctx, tc.person)
			if err != nil || model != tc.model || !slices.Equal(models, tc.models) {
				t.Fatalf("got %v, %q, %v; want %v, %q", models, model, err, tc.models, tc.model)
			}
		})
	}
	for _, tc := range identities() {
		if got := AgentPodModels(tc.cfg, f.Db, platform) != nil; got != tc.person {
			t.Errorf("%s: built %v, want %v", tc.name, got, tc.person)
		}
	}
}

// The pods' list follows the coding agent switch as the controller command
// builds it (aisettings.AgentModelOf as the platform default): with the
// agent off every owner is in mode login (no models, no model), a stored
// list or not; with it on the list applies.
func TestAgentPodModelsFollowTheAgentSwitch(t *testing.T) {
	ctx := context.Background()
	f := apitest.New(t, apitest.Options{})
	if err := f.Db.PersonModels().Put(ctx, store.PersonModelList{Person: "with-row", Models: []string{"gpt-4o", "pack/default"}, FetchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	off := false
	for _, tc := range []struct {
		name     string
		agentOff bool
		person   string
		models   []string
		model    string
	}{
		{"agent on, a row", false, "with-row", []string{"pack/default", "gpt-4o"}, "pack/default"},
		{"agent on, no row", false, "no-row", []string{"pack/default"}, "pack/default"},
		{"agent off, a row", true, "with-row", []string{}, ""},
		{"agent off, no row", true, "no-row", []string{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := personAI()
			if tc.agentOff {
				c.Agent.Enabled = &off
			}
			models, model, err := AgentPodModels(c, f.Db, aisettings.AgentModelOf(f.Db, c))(ctx, tc.person)
			if err != nil || model != tc.model || !slices.Equal(models, tc.models) {
				t.Fatalf("got %v, %q, %v; want %v, %q", models, model, err, tc.models, tc.model)
			}
		})
	}
}
