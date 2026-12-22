package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/provider/openai"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// adminKey is the config's key (JAVO_AI_API_KEY): shared mode sends it,
// person mode never does.
const adminKey = "sk-admin-PLACEHOLDER-5555"

// packCall is one request the pack's model endpoint got.
type packCall struct {
	path   string
	header http.Header
	model  string
}

// fakePack is the pack's internal model endpoint: it records each request
// and answers a chat completion whose content is content.
func fakePack(t *testing.T, content string) (*httptest.Server, func() []packCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []packCall
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct{ Model string }
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		calls = append(calls, packCall{path: r.URL.Path, header: r.Header.Clone(), model: body.Model})
		mu.Unlock()
		c, _ := json.Marshal(content)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","model":"`+body.Model+`","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":`+string(c)+`}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []packCall {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

// fixedLister is the key manager: everyone may use these models.
type fixedLister []string

func (l fixedLister) Models(context.Context, string) ([]string, error) { return slices.Clone(l), nil }

// One gateway per mode, built as the gateway command builds it: the real
// AI settings and the real OpenAI adapter, talking to a fake pack.
//
// Person mode (journey 3c): explain, a platform feature, and a coding
// agent's call through the model proxy both reach the pack with the
// person's own token from the broker and the usage tags, never the config's
// key, and the proxy lists the person's models without hidden ids. Shared
// mode (journey 10): both go with the config's key and no usage tag, and
// the proxy lists the config's model, as before.
func TestModelCallsCarryThePersonsTokenOnlyInPersonMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		person bool
	}{
		{name: "shared mode (a default install)"},
		{name: "person mode", person: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pack, calls := fakePack(t, apitest.RestartAnswer)
			cfg := &config.AICfg{Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: pack.URL + "/v1"}
			o := apitest.Options{AIConfigKey: adminKey, AIBuild: openai.New}
			if tc.person {
				cfg.Identity = "person"
				cfg.Person = config.AIPersonCfg{Service: modelService, KeyManagerURL: "http://key-manager.invalid", HiddenModels: []string{modelHidden}}
				o.AgentTokens = &modelMinter{}
				o.AgentTokenServices = []agenttoken.Service{{Name: modelService, Audience: modelAudience, Scope: "openid", MinScope: token.ScopeRead}}
				o.PersonPack = fixedLister{"pack/default", "gpt-4o", modelHidden}
			}
			o.AIConfig = cfg
			coderTpl := gatewaytest.Template("pi-model", "pi")
			coderTpl.Spec.DisplayName, coderTpl.Spec.APIToken, coderTpl.Spec.MaxSharing = "pi-model", true, model.AccessPrivate
			coderTpl.Spec.AgentModel, coderTpl.Spec.Agent = true, "pi"
			coder := gatewaytest.Workspace("coder", apitest.LocalAlice(), "coder")
			coder.Template = coderTpl.Name
			f := apitest.New(t, o, apitest.CrashedApp(), gatewaytest.Template("streamlit", "streamlit"), coderTpl, coder)
			ctx := context.Background()
			f.LoginAlice() // alice, who owns the coding agent, is a person
			if tc.person {
				for person, offline := range map[string]string{apitest.PlanOwner: "off-plan", apitest.LocalAlice(): "off-alice"} {
					if err := f.AgentTokens.Keep(ctx, person, offline); err != nil {
						t.Fatal(err)
					}
					if err := f.Db.PersonModels().Put(ctx, store.PersonModelList{Person: person, Models: []string{"gpt-4o", "pack/default", modelHidden}, FetchedAt: time.Now()}); err != nil {
						t.Fatal(err)
					}
				}
			}
			wantTags := map[string]string{}
			// bearerOf is what a call made as person must carry.
			bearerOf := func(offline string) string {
				if tc.person {
					return "Bearer model-token-" + offline
				}
				return "Bearer " + adminKey
			}
			check := func(what string, c packCall, wantBearer string, tags map[string]string) {
				t.Helper()
				if c.header.Get("Authorization") != wantBearer {
					t.Errorf("%s: the pack got another bearer (the config's key: %v)", what, strings.Contains(c.header.Get("Authorization"), adminKey))
				}
				for _, name := range []string{"x-llm-usage-surface", "x-llm-usage-agent", "x-llm-usage-instance"} {
					if got := c.header.Get(name); got != tags[name] {
						t.Errorf("%s: %s = %q, want %q", what, name, got, tags[name])
					}
				}
			}

			// A platform feature.
			w := f.Do("POST", "/api/workspaces/sales/diagnosis/explain", `{}`, f.Session(apitest.PlanOwner))
			if r := apitest.Decode[apitest.ExplainJSON](t, w); w.Code != http.StatusOK || r.Explanation == nil {
				t.Fatalf("explain: %d %s", w.Code, w.Body)
			}
			got := calls()
			if len(got) != 1 || got[0].model != "pack/default" {
				t.Fatalf("the pack got %d calls %+v, want one for pack/default", len(got), got)
			}
			if tc.person {
				wantTags = map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": "explain"}
			}
			check("explain", got[0], bearerOf("off-plan"), wantTags)

			// A coding agent's call through the model proxy.
			app := f.GetWorkspace(apitest.LocalAlice(), "coder")
			bearer := f.AppToken(app, token.ScopeReadWrite)
			w = f.Bearer(http.MethodPost, agentproxy.Route+"/chat/completions", `{"model":"pack/default","messages":[{"role":"user","content":"hi"}]}`, bearer, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("proxy: %d %s", w.Code, w.Body)
			}
			got = calls()
			if len(got) != 2 {
				t.Fatalf("the pack got %d calls, want 2", len(got))
			}
			if tc.person {
				wantTags = map[string]string{"x-llm-usage-surface": "app", "x-llm-usage-agent": "pi", "x-llm-usage-instance": app.Namespace + "/" + app.ObjectName()}
			}
			check("proxy", got[1], bearerOf("off-alice"), wantTags)

			w = f.Bearer(http.MethodGet, agentproxy.Route+"/models", "", bearer, nil)
			var list struct{ Data []struct{ ID string } }
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
				t.Fatalf("models: %d %s", w.Code, w.Body)
			}
			var ids []string
			for _, m := range list.Data {
				ids = append(ids, m.ID)
			}
			want := []string{"pack/default"}
			if tc.person {
				want = []string{"gpt-4o", "pack/default"}
			}
			if !slices.Equal(ids, want) {
				t.Fatalf("models %v, want %v", ids, want)
			}
			if !tc.person {
				return
			}

			// With no stored list the platform default is the model in
			// force, and a model an admin saves in Admin > Models applies to
			// the next call.
			if err := f.Db.PersonModels().Delete(ctx, apitest.PlanOwner); err != nil {
				t.Fatal(err)
			}
			admin := f.Session(apitest.AdminID, "javo-admins")
			if w := f.Do("PUT", "/api/admin/ai", `{"baseURL":"`+cfg.BaseURL+`","model":"pack/other"}`, admin); w.Code != http.StatusOK {
				t.Fatalf("save the model: %d %s", w.Code, w.Body)
			}
			// The pack's answer is not a draft, so draft asks twice; both
			// calls count.
			f.Do("POST", "/api/ai/draft", `{"text":"a sales app","kind":"app"}`, f.Session(apitest.PlanOwner))
			got = calls()[2:]
			if len(got) == 0 {
				t.Fatal("draft did not call the pack")
			}
			for _, c := range got {
				if c.model != "pack/other" {
					t.Fatalf("after the admin's save the pack got model %q, want pack/other", c.model)
				}
				check("draft", c, bearerOf("off-plan"), map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": "draft"})
			}
		})
	}
}
