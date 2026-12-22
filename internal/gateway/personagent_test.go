package gateway_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/provider/openai"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/buildinfo"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

const personAgentKey = "sk-own-PLACEHOLDER-key-4321"

// agentJSON is GET /api/ai/agent.
type agentJSON struct {
	Mode, Model, BaseURL, KeyLast4 string
	Models, ImageModels            []string
}

// personAgentFixture is a gateway with a chat app for alice and bob. In
// person mode (identity person) the key manager lists the models in pack;
// the platform default is pack/default; the coding agent switch is off when
// agentOff is set, as with ai.agent.enabled false.
func personAgentFixture(t *testing.T, person, agentOff bool) (*apitest.Fixture, map[string]*fakeBridge) {
	t.Helper()
	return personAgentFixtureWith(t, person, agentOff, &modelMinter{})
}

// personAgentFixtureWith is personAgentFixture with minter as the identity
// provider the broker mints from in person mode.
func personAgentFixtureWith(t *testing.T, person, agentOff bool, minter *modelMinter) (*apitest.Fixture, map[string]*fakeBridge) {
	t.Helper()
	cfg := &config.AICfg{Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://pack.invalid/v1"}
	o := apitest.Options{AIConfigKey: adminKey, AIConfig: cfg, AIBuild: openai.New}
	admin := apitest.AgentModel("pack/default")
	if agentOff {
		admin = apitest.AgentModel("")
	}
	// ai.agent.imageModels: in person mode, those of a person's models on it take images.
	o.Agent = apps.AgentConfig{Model: admin, More: []string{"shared/more"}, Images: []string{"gpt-4o", "vision/other"}, Template: "pi"}
	if person {
		cfg.Identity = "person"
		cfg.Person = config.AIPersonCfg{Service: modelService, KeyManagerURL: "http://key-manager.invalid", HiddenModels: []string{modelHidden}}
		o.AgentTokens = minter
		o.AgentTokenServices = []agenttoken.Service{{Name: modelService, Audience: modelAudience, Scope: "openid", MinScope: token.ScopeRead}}
		// The key manager is never reached: a stored row, or none, decides.
		// It answers an error, so a background refresh stores no row.
		o.PersonPack = &noLister{}
	}
	alice, bob := apitest.LocalAlice(), "bob-1"
	plainTpl := gatewaytest.Template("plain-tok", "streamlit")
	plainTpl.Spec.DisplayName, plainTpl.Spec.APIToken, plainTpl.Spec.MaxSharing = "plain-tok", true, model.AccessPrivate
	bridges := map[string]*fakeBridge{alice: newFakeBridge(t, alice), bob: newFakeBridge(t, bob)}
	o.AppAddr = func(_ context.Context, ref workload.Ref, port int32) (string, error) {
		b, ok := bridges[ref.Owner]
		if !ok || port != 7681 {
			return "", fmt.Errorf("no pod for %s:%d", ref.Owner, port)
		}
		return strings.TrimPrefix(b.srv.URL, "http://"), nil
	}
	pi := apitest.AgentTemplate()
	pi.Name, pi.Spec.DisplayName, pi.Spec.AgentDeploy, pi.Spec.AgentModel = "pi", "pi coding agent", true, true
	f := apitest.New(t, o, pi, gatewaytest.Template("streamlit", "streamlit"), plainTpl, plainApp(alice), chatTemplate(), chatApp(alice, "chat", "Running"), chatApp(bob, "chat", "Running"))
	f.WithSecretKeys()
	return f, bridges
}

// plainApp is alice's app with an API token and no model capability.
func plainApp(owner string) *model.App {
	app := gatewaytest.App(owner, "plain")
	app.Template, app.APIAccess = "plain-tok", model.APIAccessRead
	return app
}

func agentOf(t *testing.T, f *apitest.Fixture, c *http.Cookie) agentJSON {
	t.Helper()
	w := f.Do("GET", "/api/ai/agent", "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("agent status: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[agentJSON](t, w)
}

func keep(t *testing.T, f *apitest.Fixture, person string, models []string) {
	t.Helper()
	ctx := context.Background()
	if err := f.AgentTokens.Keep(ctx, person, "off-"+person); err != nil {
		t.Fatal(err)
	}
	if models != nil {
		if err := f.Db.PersonModels().Put(ctx, store.PersonModelList{Person: person, Models: models, FetchedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
}

// Person mode: GET /api/ai/agent and chat's model check use the caller's
// stored list, without hidden ids, the default first, mode platform; two
// people differ; with no row the platform default stands alone.
func TestPersonModeAgentStatusAndChatUseThePersonsList(t *testing.T) {
	f, _ := personAgentFixture(t, true, false)
	alice, bob := apitest.LocalAlice(), "bob-1"
	keep(t, f, alice, []string{"gpt-4o", "pack/default", modelHidden})
	keep(t, f, bob, []string{"claude-x"})
	ac, bc := f.LoginAlice(), f.Session(bob)
	for _, tc := range []struct {
		name       string
		cookie     *http.Cookie
		model      string
		models     []string
		allowed    string
		notAllowed []string
	}{
		{"alice: default first, hidden left out", ac, "pack/default", []string{"pack/default", "gpt-4o"}, "gpt-4o", []string{"claude-x", modelHidden, "shared/more"}},
		{"bob: another list, no platform default", bc, "claude-x", []string{"claude-x"}, "claude-x", []string{"gpt-4o", "pack/default"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := agentOf(t, f, tc.cookie)
			if s.Mode != "platform" || s.Model != tc.model || !slices.Equal(s.Models, tc.models) {
				t.Fatalf("status %+v, want platform %s %v", s, tc.model, tc.models)
			}
			path := "/api/chat/conversations/" + chatConv + "/messages"
			for _, m := range tc.notAllowed {
				if w := f.Do("POST", path, `{"text":"hi","model":"`+m+`"}`, tc.cookie); w.Code != http.StatusUnprocessableEntity {
					t.Errorf("model %s: %d %s", m, w.Code, w.Body)
				}
			}
			if w := f.Do("POST", path, `{"text":"hi","model":"`+tc.allowed+`"}`, tc.cookie); w.Code != http.StatusOK {
				t.Errorf("model %s: %d %s", tc.allowed, w.Code, w.Body)
			}
		})
	}

	// No row: the platform default alone.
	carol := f.Session("carol-2")
	if err := f.AgentTokens.Keep(context.Background(), "carol-2", "off-carol"); err != nil {
		t.Fatal(err)
	}
	if s := agentOf(t, f, carol); s.Mode != "platform" || s.Model != "pack/default" || !slices.Equal(s.Models, []string{"pack/default"}) {
		t.Fatalf("no row: %+v", s)
	}
}

// Person mode: GET /api/ai/agent names as image models those of the
// caller's models on ai.agent.imageModels, in the order of their list, so
// the chat shows them a message's images; a person with none of them has
// none.
func TestPersonModeAgentStatusNamesTheImageModels(t *testing.T) {
	f, _ := personAgentFixture(t, true, false)
	alice, bob := apitest.LocalAlice(), "bob-1"
	keep(t, f, alice, []string{"vision/other", "pack/default", "gpt-4o"})
	keep(t, f, bob, []string{"claude-x"})
	if s := agentOf(t, f, f.LoginAlice()); !slices.Equal(s.ImageModels, []string{"vision/other", "gpt-4o"}) {
		t.Errorf("alice's image models %v, want [vision/other gpt-4o]", s.ImageModels)
	}
	if s := agentOf(t, f, f.Session(bob)); len(s.ImageModels) != 0 {
		t.Errorf("bob's image models %v, want none", s.ImageModels)
	}
}

// Person mode never uses a stored own key for agents, even with the coding
// agent switch off: the status is never own, and no key address is given.
func TestPersonModeNeverAnswersOwnKey(t *testing.T) {
	for _, tc := range []struct {
		name     string
		person   bool
		agentOff bool
		stored   []string
		mode     string
		// platformDefault is a row whose mode comes from the AI service's
		// own model, which a binary built with the tag local does not have.
		platformDefault bool
	}{
		// The coding agent switch off is login in person mode too, as in
		// shared mode and as the pods have it (user, 2026-12-11).
		{"person, agent off, a row", true, true, []string{"gpt-4o"}, "login", false},
		{"person, agent off, no row", true, true, nil, "login", true},
		{"person, agent on, a row", true, false, []string{"gpt-4o"}, "platform", false},
		{"shared, agent off: the own key still works", false, true, nil, "own", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.platformDefault && buildinfo.Local {
				t.Skip("a local build has no AI service")
			}
			f, _ := personAgentFixture(t, tc.person, tc.agentOff)
			alice := f.LoginAlice()
			if tc.person {
				keep(t, f, apitest.LocalAlice(), tc.stored)
			}
			w := f.Do("PUT", "/api/ai/agent/settings", `{"baseURL":"https://llm.example.com/v1","model":"vendor/m1","apiKey":"`+personAgentKey+`"}`, alice)
			if w.Code != http.StatusOK {
				t.Fatalf("save: %d %s", w.Code, w.Body)
			}
			s := agentOf(t, f, alice)
			if s.Mode != tc.mode {
				t.Fatalf("mode %s, want %s: %+v", s.Mode, tc.mode, s)
			}
			if tc.mode != "own" && (s.BaseURL != "" || s.Model == "vendor/m1") {
				t.Fatalf("the own key's server or model shown: %+v", s)
			}
			if tc.mode == "own" && s.Model != "vendor/m1" {
				t.Fatalf("shared mode changed: %+v", s)
			}
		})
	}
}

// Shared mode (a default install) answers from the admin's models as before:
// a stored model list changes nothing.
func TestSharedModeAgentStatusIgnoresPersonLists(t *testing.T) {
	f, _ := personAgentFixture(t, false, false)
	if err := f.Db.PersonModels().Put(context.Background(), store.PersonModelList{Person: apitest.LocalAlice(), Models: []string{"gpt-4o"}, FetchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s := agentOf(t, f, f.LoginAlice())
	if s.Mode != "platform" || s.Model != "pack/default" || !slices.Equal(s.Models, []string{"pack/default", "shared/more"}) {
		t.Fatalf("shared: %+v", s)
	}
	path := "/api/chat/conversations/" + chatConv + "/messages"
	if w := f.Do("POST", path, `{"text":"hi","model":"gpt-4o"}`, f.LoginAlice()); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a person's model in shared mode: %d %s", w.Code, w.Body)
	}
}

// A person whose stored list is empty, or has only hidden ids, has no allowed
// model: the status is login with no models, never platform.
func TestPersonModeAgentStatusWithNoAllowedModel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stored []string
	}{
		{"an empty list", []string{}},
		{"only hidden ids", []string{modelHidden}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := personAgentFixture(t, true, false)
			keep(t, f, apitest.LocalAlice(), tc.stored)
			s := agentOf(t, f, f.LoginAlice())
			if s.Mode != "login" || s.Model != "" || len(s.Models) != 0 {
				t.Fatalf("status %+v, want login with no models", s)
			}
		})
	}
}

// An app's token without the model capability cannot ask whose models to
// list in person mode: the route refuses it with 403, as it refuses an app
// token's other personal choices, not a 500. A person's own token, and shared
// mode, are answered as before.
func TestPersonModeAgentStatusRefusesAnAppTokenWithoutModelCaps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		person bool
		status int
	}{
		{"person mode", true, http.StatusForbidden},
		{"shared mode", false, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := personAgentFixture(t, tc.person, false)
			f.LoginAlice()
			app := plainApp(apitest.LocalAlice())
			w := f.Bearer("GET", "/api/ai/agent", "", f.AppToken(app, token.ScopeRead), nil)
			if w.Code != tc.status {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.status)
			}
		})
	}
}

// GET /api/ai/agent in person mode asks the broker before the person's
// list, as the model proxy does, so a person who must sign in again or is
// blocked starts no list refresh: their stored list is fresh and would
// answer platform if it were read. Must sign in again is mode login (not a
// 401, which the UI reads as an ended session); blocked by an admin is 403
// and the provider not answering 503, with the model proxy's words.
func TestPersonModeAgentStatusAsksTheBrokerFirst(t *testing.T) {
	ctx := context.Background()
	alice := apitest.LocalAlice()
	admin := model.Actor{Person: alice}
	for _, tc := range []struct {
		name   string
		before func(t *testing.T, f *apitest.Fixture, m *modelMinter)
		code   int
		mode   string
		msg    reasons.MessageCode
	}{
		{name: "signed in", before: func(*testing.T, *apitest.Fixture, *modelMinter) {}, code: http.StatusOK, mode: "platform"},
		{name: "self-revoked: login", before: func(t *testing.T, f *apitest.Fixture, _ *modelMinter) {
			if err := f.AgentTokens.Revoke(ctx, admin, alice); err != nil {
				t.Fatal(err)
			}
		}, code: http.StatusOK, mode: "login"},
		{name: "blocked: 403", before: func(t *testing.T, f *apitest.Fixture, _ *modelMinter) {
			if err := f.AgentTokens.Block(ctx, admin, alice); err != nil {
				t.Fatal(err)
			}
		}, code: http.StatusForbidden, msg: reasons.MsgAIAccessBlocked},
		{name: "the provider cannot mint: 503", before: func(_ *testing.T, _ *apitest.Fixture, m *modelMinter) {
			m.fail(authprovider.ErrUnavailable)
		}, code: http.StatusServiceUnavailable, msg: reasons.MsgAIAccessUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &modelMinter{}
			f, _ := personAgentFixtureWith(t, true, false, m)
			keep(t, f, alice, []string{"gpt-4o"})
			tc.before(t, f, m)
			w := f.Do("GET", "/api/ai/agent", "", f.LoginAlice())
			if w.Code != tc.code {
				t.Fatalf("status %d %s, want %d", w.Code, w.Body, tc.code)
			}
			if tc.msg != "" {
				if !strings.Contains(w.Body.String(), reasons.Msg(tc.msg)) {
					t.Fatalf("body %s, want %q", w.Body, reasons.Msg(tc.msg))
				}
				return
			}
			s := apitest.Decode[agentJSON](t, w)
			if s.Mode != tc.mode {
				t.Fatalf("mode %+v, want %s", s, tc.mode)
			}
			if tc.mode == "login" && (s.Model != "" || len(s.Models) != 0) {
				t.Fatalf("a model for a person who must sign in again: %+v", s)
			}
		})
	}
}
