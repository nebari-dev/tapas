package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/aitest"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

const (
	helmKey = "sk-helm-PLACEHOLDER-0000"
	uiKey   = "sk-ui-PLACEHOLDER-4321"
	draft   = `{"displayName":"Sales","template":"streamlit","file":""}`
)

// providers records the config of every provider the gateway builds; each
// answers drafts.
type providers struct {
	mu   sync.Mutex
	cfgs []provider.Config
	made []*aitest.Scripted
}

func (p *providers) build(c provider.Config) (provider.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c.Provider == "anthropic" && c.APIKey == "" {
		return nil, errors.New("anthropic: no API key")
	}
	s := aitest.New(aitest.Reply{JSON: draft}, aitest.Reply{JSON: draft}, aitest.Reply{JSON: draft})
	p.cfgs, p.made = append(p.cfgs, c), append(p.made, s)
	return s, nil
}

func (p *providers) last() (provider.Config, *aitest.Scripted) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfgs[len(p.cfgs)-1], p.made[len(p.made)-1]
}

func helm(prov string) *config.AICfg {
	return &config.AICfg{Enabled: true, Provider: prov, Model: "helm/model", BaseURL: "https://helm.example.com/v1"}
}

func aiFixture(t *testing.T, c *config.AICfg) (*apitest.Fixture, *providers) {
	t.Helper()
	p := &providers{}
	f := apitest.New(t, apitest.Options{AIConfig: c, AIConfigKey: helmKey, AIBuild: p.build},
		gatewaytest.Template("streamlit", "streamlit"))
	return f, p
}

type aiView struct {
	Enabled, Overridden, KeyStored bool
	Provider, BaseURL, Model       string
	KeyLast4, KeyFrom              string
	Config                         struct {
		Provider, BaseURL, Model string
		Key                      bool
	}
	Agent struct {
		Models, ImageModels []string
		Overridden          bool
		Config              struct{ Models, ImageModels []string }
	}
}

// Only platform admins read or change the AI settings: a member is refused
// and nothing changes.
func TestAISettingsArePlatformAdminsOnly(t *testing.T) {
	t.Parallel()
	f, _ := aiFixture(t, helm("openai"))
	member := f.Session(apitest.AliceID)
	body := `{"baseURL":"https://llm.example.com/v1","model":"m","apiKey":"` + uiKey + `"}`
	for _, r := range []struct{ method, body string }{{"GET", ""}, {"PUT", body}, {"DELETE", ""}} {
		if w := f.Do(r.method, "/api/admin/ai", r.body, member); w.Code != http.StatusForbidden {
			t.Errorf("%s by a member: %d %s", r.method, w.Code, w.Body)
		}
	}
	if _, err := f.Db.AISettings().Get(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a member's save was stored: %v", err)
	}
}

// The key goes in and never comes out: the answers, the settings page and
// the audit log show its last four characters at most, and the audit log
// says who changed which fields.
func TestAISettingsKeyIsNeverReturned(t *testing.T) {
	t.Parallel()
	f, _ := aiFixture(t, helm("openai"))
	admin := f.Session(apitest.AdminID, "javo-admins")
	w := f.Do("PUT", "/api/admin/ai", `{"baseURL":"https://llm.example.com/v1","model":"ui/model","apiKey":"`+uiKey+`"}`, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[aiView](t, w)
	if !v.Overridden || !v.KeyStored || v.KeyLast4 != "4321" || v.KeyFrom != "settings" || v.Model != "ui/model" {
		t.Fatalf("saved view %+v", v)
	}
	for what, w := range map[string]string{
		"save":  w.Body.String(),
		"get":   f.Do("GET", "/api/admin/ai", "", admin).Body.String(),
		"audit": f.Do("GET", "/api/admin/audit", "", admin).Body.String(),
	} {
		if strings.Contains(w, uiKey) || strings.Contains(w, "PLACEHOLDER") || strings.Contains(w, helmKey) {
			t.Errorf("%s shows the key: %s", what, w)
		}
	}
	events, err := f.Db.Audit().List(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var d struct{ Fields []string }
	if len(events) == 0 || json.Unmarshal(events[0].Detail, &d) != nil {
		t.Fatalf("events %+v", events)
	}
	if e := events[0]; e.Action != "ai.settings.update" || e.Actor != apitest.AdminID || e.ObjectName != "ai" || strings.Join(d.Fields, ",") != "baseURL,model,apiKey" {
		t.Fatalf("audit %+v fields %v", e, d.Fields)
	}
}

// Without settings the config applies with its key; settings saved apply to
// the next AI call without a restart, the key kept while other fields
// change; a reset goes back to the config.
func TestAISettingsSwitchTheModelAtRuntime(t *testing.T) {
	t.Parallel()
	f, p := aiFixture(t, helm("openai"))
	admin, member := f.Session(apitest.AdminID, "javo-admins"), f.Session(apitest.PlanOwner)
	ask := func(want string) provider.Config {
		t.Helper()
		d := apitest.Decode[apitest.DraftJSON](t, f.Do("POST", "/api/ai/draft", `{"text":"a sales app","kind":"app"}`, member))
		c, s := p.last()
		if d.Draft.DisplayName != "Sales" || s.Calls() == 0 || s.Requests[s.Calls()-1].Model != want {
			t.Fatalf("draft %+v; model asked %v, want %s", d, s.Requests, want)
		}
		return c
	}
	status := func() string {
		return apitest.Decode[struct{ Model string }](t, f.Do("GET", "/api/ai/status", "", member)).Model
	}
	if c := ask("helm/model"); c.APIKey != helmKey || c.BaseURL != "https://helm.example.com/v1" {
		t.Fatalf("config build %+v", c)
	}
	if v := apitest.Decode[aiView](t, f.Do("GET", "/api/admin/ai", "", admin)); v.Overridden || v.KeyFrom != "config" || !v.Config.Key || v.Config.Model != "helm/model" || !v.Enabled {
		t.Fatalf("view before %+v", v)
	}

	save := func(body string) {
		t.Helper()
		if w := f.Do("PUT", "/api/admin/ai", body, admin); w.Code != http.StatusOK {
			t.Fatalf("save %s: %d %s", body, w.Code, w.Body)
		}
	}
	save(`{"baseURL":"https://llm.example.com","model":"ui/model","apiKey":"` + uiKey + `"}`)
	if c := ask("ui/model"); c.Provider != "openai" || c.APIKey != uiKey || c.BaseURL != "https://llm.example.com" {
		t.Fatalf("settings build %+v", c)
	}
	if m := status(); m != "ui/model" {
		t.Fatalf("status model %q", m)
	}
	save(`{"baseURL":"https://llm.example.com","model":"ui/other"}`)
	if c := ask("ui/other"); c.APIKey != uiKey {
		t.Fatalf("key not kept: %+v", c)
	}
	if w := f.Do("DELETE", "/api/admin/ai", "", admin); w.Code != http.StatusNoContent {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if c := ask("helm/model"); c.APIKey != helmKey || c.Provider != "openai" {
		t.Fatalf("after reset %+v", c)
	}
}

// The coding agents' status follows the settings in force: an anthropic
// config gives them no platform model, settings for an OpenAI-compatible
// server do.
func TestAgentStatusFollowsTheSettings(t *testing.T) {
	t.Parallel()
	f, _ := aiFixture(t, helm("anthropic"))
	admin, member := f.Session(apitest.AdminID, "javo-admins"), f.Session(apitest.PlanOwner)
	type agent struct{ Mode, Model string }
	if a := apitest.Decode[agent](t, f.Do("GET", "/api/ai/agent", "", member)); a.Mode != "login" {
		t.Fatalf("before: %+v", a)
	}
	if w := f.Do("PUT", "/api/admin/ai", `{"baseURL":"https://router.example.com/api/v1","model":"ui/agent","apiKey":"`+uiKey+`"}`, admin); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if a := apitest.Decode[agent](t, f.Do("GET", "/api/ai/agent", "", member)); a.Mode != "platform" || a.Model != "ui/agent" {
		t.Fatalf("after: %+v", a)
	}
}

// The page shows the coding agents' models in force and which take images,
// as the platform config sets them.
func TestAISettingsShowTheAgentModels(t *testing.T) {
	t.Parallel()
	c := helm("openai")
	c.Agent.Models, c.Agent.ImageModels = []string{"helm/fast"}, []string{"helm/model"}
	f, _ := aiFixture(t, c)
	v := apitest.Decode[aiView](t, f.Do("GET", "/api/admin/ai", "", f.Session(apitest.AdminID, "javo-admins")))
	if !slices.Equal(v.Agent.Models, []string{"helm/model", "helm/fast"}) || !slices.Equal(v.Agent.ImageModels, []string{"helm/model"}) {
		t.Fatalf("agent models %+v", v.Agent)
	}
}

func TestAISettingsRefuseBadInput(t *testing.T) {
	t.Parallel()
	f, _ := aiFixture(t, helm("openai"))
	admin := f.Session(apitest.AdminID, "javo-admins")
	for body, want := range map[string]reasons.MessageCode{
		`{"baseURL":"http://llm.example.com/v1","model":"m"}`:  reasons.MsgAISettingsBaseURL,
		`{"baseURL":"https://169.254.169.254/v1","model":"m"}`: reasons.MsgAISettingsBaseURLHost,
		`{"baseURL":"https://llm.example.com/v1","model":" "}`: reasons.MsgAISettingsModel,
	} {
		w := f.Do("PUT", "/api/admin/ai", body, admin)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), reasons.Msg(want)) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	long := `{"model":"m","apiKey":"` + strings.Repeat("k", 4097) + `"}`
	if w := f.Do("PUT", "/api/admin/ai", long, admin); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("a key over the bound: %d", w.Code)
	}
	if _, err := f.Db.AISettings().Get(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused save was stored: %v", err)
	}
}

// With ai.enabled false there is nothing to set.
func TestAISettingsWithAIOff(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	admin := f.Session(apitest.AdminID, "javo-admins")
	if v := apitest.Decode[aiView](t, f.Do("GET", "/api/admin/ai", "", admin)); v.Enabled {
		t.Fatalf("view %+v", v)
	}
	if w := f.Do("PUT", "/api/admin/ai", `{"model":"m"}`, admin); w.Code != http.StatusConflict {
		t.Fatalf("save with AI off: %d %s", w.Code, w.Body)
	}
}

// The settings page says which identity model calls use: shared (the
// default, as before) or person.
func TestAISettingsViewNamesTheIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ identity, want string }{
		{"", "shared"},
		{"shared", "shared"},
		{"person", "person"},
	} {
		c := helm("openai")
		c.Identity = tc.identity
		f, _ := aiFixture(t, c)
		admin := f.Session(apitest.AdminID, "javo-admins")
		v := apitest.Decode[struct{ Identity, KeyFrom string }](t, f.Do("GET", "/api/admin/ai", "", admin))
		if v.Identity != tc.want {
			t.Errorf("identity %q: view says %q, want %q", tc.identity, v.Identity, tc.want)
		}
		if tc.want == "person" && v.KeyFrom != "none" {
			t.Errorf("person mode key from %q", v.KeyFrom)
		}
	}
}

// In person mode an admin may change the model only: a new address, a key,
// or removing the key is 422 naming the field and stores nothing; the model
// is saved and applies to the next call, with no key. The body has no
// provider field in either mode, so a provider is refused by the schema, as
// any unknown field is.
func TestAISettingsInPersonModeChangeOnlyTheModel(t *testing.T) {
	t.Parallel()
	const cfgURL = "https://helm.example.com/v1"
	for _, tc := range []struct {
		name, body string
		refused    bool
		field      string // the location the 422 names; "" checks none
	}{
		{"another address", `{"baseURL":"https://llm.example.com/v1","model":"m"}`, true, "body.baseURL"},
		{"the model with no address", `{"model":"pack/other"}`, false, ""},
		{"a key", `{"baseURL":"` + cfgURL + `","model":"m","apiKey":"` + uiKey + `"}`, true, "body.apiKey"},
		{"removing the key", `{"baseURL":"` + cfgURL + `","model":"m","removeKey":true}`, true, "body.apiKey"},
		{"a provider", `{"baseURL":"` + cfgURL + `","model":"m","provider":"anthropic"}`, true, ""},
		{"the model", `{"baseURL":"` + cfgURL + `","model":"pack/other"}`, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := helm("openai")
			c.Identity = "person"
			f, p := aiFixture(t, c)
			admin := f.Session(apitest.AdminID, "javo-admins")
			w := f.Do("PUT", "/api/admin/ai", tc.body, admin)
			if tc.refused {
				var pr struct {
					Errors []struct{ Location, Message string }
				}
				if err := json.Unmarshal(w.Body.Bytes(), &pr); err != nil || w.Code != http.StatusUnprocessableEntity || (tc.field != "" && (len(pr.Errors) == 0 || pr.Errors[0].Location != tc.field)) {
					t.Fatalf("%d %s, want 422 naming %s", w.Code, w.Body, tc.field)
				}
				if _, err := f.Db.AISettings().Get(context.Background()); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("a refused save was stored: %v", err)
				}
				return
			}
			if w.Code != http.StatusOK {
				t.Fatalf("save: %d %s", w.Code, w.Body)
			}
			v := apitest.Decode[struct{ Identity, Model, BaseURL, KeyFrom string }](t, w)
			if v.Identity != "person" || v.Model != "pack/other" || v.BaseURL != cfgURL || v.KeyFrom != "none" {
				t.Fatalf("view after save %+v", v)
			}
			member := f.Session(apitest.PlanOwner)
			f.Do("POST", "/api/ai/draft", `{"text":"a sales app","kind":"app"}`, member)
			if cfg, _ := p.last(); cfg.Model != "pack/other" || cfg.APIKey != "" || cfg.BaseURL != cfgURL {
				t.Fatalf("provider built for model %q base %q, key set %v", cfg.Model, cfg.BaseURL, cfg.APIKey != "")
			}
		})
	}
}
