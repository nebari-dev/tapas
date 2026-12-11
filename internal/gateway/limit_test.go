package gateway_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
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
)

// The person's limit status is cached in each replica for a few seconds
// (spec T14): a second read within the window makes no pack call, one after
// it does, and a spend-limit refusal the model proxy relays for that person
// (a 429 with x-llm-limit) drops their entry, so the next read asks the pack
// again (Q14). Another person's entry stays.
func TestLimitStatusIsCachedUntilTheProxyRelaysALimit(t *testing.T) {
	var reads atomic.Int32
	var mu sync.Mutex
	readsBy := map[string]int{}
	pack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/api/limits/me":
			reads.Add(1)
			mu.Lock()
			readsBy[r.Header.Get("Authorization")]++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"subject":"s","spent":"10","limit":"10","source":"person","group":"","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":true}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("x-llm-limit", "exceeded")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"over","type":"spend_limit_exceeded"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(pack.Close)

	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC).UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	cfg := &config.AICfg{
		Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: pack.URL + "/v1", Identity: "person",
		Person: config.AIPersonCfg{Service: modelService, KeyManagerURL: pack.URL},
	}
	coderTpl := gatewaytest.Template("pi-model", "pi")
	coderTpl.Spec.DisplayName, coderTpl.Spec.APIToken, coderTpl.Spec.MaxSharing = "pi-model", true, model.AccessPrivate
	coderTpl.Spec.AgentModel, coderTpl.Spec.Agent = true, "pi"
	coder := gatewaytest.Workspace("coder", apitest.LocalAlice(), "coder")
	coder.Template = coderTpl.Name
	f := apitest.New(t, apitest.Options{
		AIConfig: cfg, AIConfigKey: adminKey, AIBuild: openai.New, Now: now,
		AgentTokens:        &modelMinter{},
		AgentTokenServices: []agenttoken.Service{{Name: modelService, Audience: modelAudience, Scope: "openid", MinScope: token.ScopeRead}},
		PersonPack:         fixedLister{"pack/default"},
	}, coderTpl, coder)
	ctx := context.Background()
	for person, offline := range map[string]string{apitest.LocalAlice(): "off-alice", apitest.PlanOwner: "off-plan"} {
		if err := f.AgentTokens.Keep(ctx, person, offline); err != nil {
			t.Fatal(err)
		}
	}
	alice, other := f.LoginAlice(), f.Session(apitest.PlanOwner) // alice owns the coding agent
	read := func(c *http.Cookie) {
		t.Helper()
		if w := f.Do(http.MethodGet, "/api/ai/limit", "", c); w.Code != http.StatusOK {
			t.Fatalf("GET /api/ai/limit = %d %s", w.Code, w.Body)
		}
	}
	steps := []struct {
		name string
		do   func()
		want int32 // pack reads so far
	}{
		{name: "the first read asks the pack", do: func() { read(alice) }, want: 1},
		{name: "a second read within the window does not", do: func() { read(alice) }, want: 1},
		{name: "another person's first read does", do: func() { read(other) }, want: 2},
		{name: "a read just inside the window does not", do: func() { clock.Add(int64(4 * time.Second)); read(alice) }, want: 2},
		{name: "a read after the window does", do: func() { clock.Add(int64(2 * time.Second)); read(alice) }, want: 3},
		{name: "so does the other person's, after the window", do: func() { read(other) }, want: 4},
		{name: "the proxy relays a spend-limit refusal for alice", do: func() {
			app := f.GetWorkspace(apitest.LocalAlice(), "coder")
			w := f.Bearer(http.MethodPost, agentproxy.Route+"/chat/completions", `{"model":"pack/default","messages":[{"role":"user","content":"hi"}]}`, f.AppToken(app, token.ScopeReadWrite), nil)
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("proxy: %d %s, want the 429 relayed", w.Code, w.Body)
			}
		}, want: 4},
		{name: "alice's next read asks the pack again", do: func() { read(alice) }, want: 5},
		{name: "the other person's entry stays", do: func() { read(other) }, want: 5},
	}
	for _, s := range steps {
		s.do()
		if got := reads.Load(); got != s.want {
			t.Fatalf("%s: the pack got %d reads, want %d", s.name, got, s.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if readsBy["Bearer model-token-off-alice"] != 3 || readsBy["Bearer model-token-off-plan"] != 2 {
		t.Errorf("reads by bearer %v, want 3 with alice's own token and 2 with the other person's", readsBy)
	}
}
