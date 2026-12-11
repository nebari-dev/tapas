package apps_test

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/provider/openai"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// limitService is the broker service person mode calls the pack with.
const limitService = "models"

// keyManagerCall is one request the fake key manager got.
type keyManagerCall struct{ method, path, auth string }

// keyManager is the pack's key manager answering GET /api/limits/me with
// status and body, recording each call.
func keyManager(t *testing.T, status int, body string) (*httptest.Server, func() []keyManagerCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []keyManagerCall
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		calls = append(calls, keyManagerCall{r.Method, r.URL.Path, r.Header.Get("Authorization")})
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []keyManagerCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]keyManagerCall(nil), calls...)
	}
}

// noModels is the key manager's model list: nothing.
type noModels struct{}

func (noModels) Models(context.Context, string) ([]string, error) { return nil, nil }

// GET /api/ai/limit (spec T14): enabled false and nothing else on a default
// install and in shared mode, where the pack is never called; in person
// mode the pack's figures for the caller, fetched with the caller's own
// token; a pack with limits off is enabled false.
func TestMyAILimit(t *testing.T) {
	const figures = `{"subject":"s-1","spent":"10.00","limit":"10","source":"group","group":"/org/team-a","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":true}`
	const noLimit = `{"subject":"s-1","spent":"1.25","limit":null,"source":"none","group":"","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":false}`
	tests := []struct {
		name       string
		ai         bool // AI on
		person     bool // ai.identity person
		signedOut  bool // the person has no stored sign-in
		packStatus int
		packBody   string
		wantCode   int
		want       map[string]any // the body, when 200
		wantTitle  string         // the problem title, otherwise
		wantCalls  int
	}{
		{name: "a default install (AI off)", wantCode: http.StatusOK, want: map[string]any{"enabled": false}},
		{name: "shared mode", ai: true, wantCode: http.StatusOK, want: map[string]any{"enabled": false}},
		{
			name: "person mode: over a group limit", ai: true, person: true, packStatus: http.StatusOK, packBody: figures,
			wantCode: http.StatusOK, wantCalls: 1,
			want: map[string]any{"enabled": true, "over": true, "spent": "10.00", "limit": "10", "source": "group", "resetsAt": "2027-01-01T00:00:00Z"},
		},
		{
			name: "person mode: no limit", ai: true, person: true, packStatus: http.StatusOK, packBody: noLimit,
			wantCode: http.StatusOK, wantCalls: 1,
			want: map[string]any{"enabled": true, "over": false, "spent": "1.25", "source": "none", "resetsAt": "2027-01-01T00:00:00Z"},
		},
		{
			name: "person mode: limits off in the pack", ai: true, person: true, packStatus: http.StatusNotFound, packBody: "404 page not found\n",
			wantCode: http.StatusOK, wantCalls: 1, want: map[string]any{"enabled": false},
		},
		{
			name: "person mode: the pack cannot read spend", ai: true, person: true, packStatus: http.StatusServiceUnavailable, packBody: "spend unavailable\n",
			wantCode: http.StatusServiceUnavailable, wantCalls: 1, wantTitle: reasons.Msg(reasons.MsgAILimitUnavailable),
		},
		{
			name: "person mode: AI access off", ai: true, person: true, signedOut: true, packStatus: http.StatusOK, packBody: figures,
			wantCode: http.StatusForbidden, wantTitle: reasons.Msg(reasons.MsgAIAccessOff),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pack, calls := keyManager(t, tc.packStatus, tc.packBody)
			o := apitest.Options{}
			if tc.ai {
				cfg := &config.AICfg{Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://llm.invalid/v1"}
				o.AIConfigKey, o.AIBuild = "sk-admin-PLACEHOLDER-1", openai.New
				if tc.person {
					cfg.Identity = "person"
					cfg.Person = config.AIPersonCfg{Service: limitService, KeyManagerURL: pack.URL}
					o.AgentTokens = apitest.ModelMinter{}
					o.AgentTokenServices = []agenttoken.Service{{Name: limitService, Audience: "llm-api", Scope: "openid", MinScope: token.ScopeRead}}
					o.PersonPack = noModels{}
				}
				o.AIConfig = cfg
			}
			f := apitest.New(t, o)
			if tc.person && !tc.signedOut {
				if err := f.AgentTokens.Keep(context.Background(), apitest.PlanOwner, "off-plan"); err != nil {
					t.Fatal(err)
				}
			}

			w := f.Do(http.MethodGet, "/api/ai/limit", "", f.Session(apitest.PlanOwner))
			if w.Code != tc.wantCode {
				t.Fatalf("GET /api/ai/limit = %d %s, want %d", w.Code, w.Body, tc.wantCode)
			}
			if tc.want != nil {
				var got map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				delete(got, "$schema")
				if !maps.Equal(got, tc.want) {
					t.Errorf("body %v, want %v", got, tc.want)
				}
			}
			if tc.wantTitle != "" {
				if got := apitest.Decode[apitest.Problem](t, w).Title; got != tc.wantTitle {
					t.Errorf("title %q, want %q", got, tc.wantTitle)
				}
			}
			got := calls()
			if len(got) != tc.wantCalls {
				t.Fatalf("the pack got %d calls %v, want %d", len(got), got, tc.wantCalls)
			}
			for _, c := range got {
				if c.method != http.MethodGet || c.path != "/api/limits/me" || c.auth != "Bearer model-token-off-plan" {
					t.Errorf("the pack got %s %s with another bearer (%t), want GET /api/limits/me with the caller's own token", c.method, c.path, c.auth != "Bearer model-token-off-plan")
				}
			}
		})
	}
}
