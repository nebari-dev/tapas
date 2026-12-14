package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/admin"
	"github.com/nebari-dev/javo/internal/ai/aitest"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/ai/provider/openai"
	"github.com/nebari-dev/javo/internal/reasons"
)

// personToken stands in for a person's Keycloak token in these tests.
const personToken = "person-token-value"

// fakeCredentials answers each call with the person's credential, tagged
// with the calling feature's name, or with err; it records the features
// it was asked for.
type fakeCredentials struct {
	mu       sync.Mutex
	model    string
	models   []string
	err      error
	features []string
}

func (f *fakeCredentials) For(_ context.Context, feature string) (provider.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.features = append(f.features, feature)
	if f.err != nil {
		return provider.Credential{}, f.err
	}
	return provider.Credential{
		Bearer:  personToken,
		Headers: map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": feature},
		Model:   f.model,
		Models:  f.models,
	}, nil
}

func (f *fakeCredentials) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.features)
}

// personService is a service in person mode: the platform model is
// "test-model" (ai.model), the admin's agent model "agent-model".
func personService(p provider.Provider, creds Credentials) *Service {
	return &Service{Backend: Fixed(p, "test-model"), Budget: &allowAll{}, MaxInputRunes: 10000, Credentials: creds}
}

const suggestText = "a dashboard of sales by region"

// Every platform feature calls as the person: their bearer, the tag
// headers with the feature's own name as the agent, and their model when
// the one the call would use is not in their list (journey 3c).
func TestPersonModeFeaturesCallAsThePerson(t *testing.T) {
	ctx := context.Background()
	features := map[string]func(s *Service){
		"explain": func(s *Service) { _, _ = s.Explain(ctx, "bob-b", crash(), salesScope, Known{}, false) },
		"suggest": func(s *Service) { s.Suggest(ctx, "bob-b", "agent-model", suggestText, tpls, nil) },
		"draft":   func(s *Service) { s.Draft(ctx, "bob-b", "a sales app", tpls) },
		"title":   func(s *Service) { s.Title(ctx, "bob-b", "agent-model", "a sales app") },
		"palette": func(s *Service) { s.Command(ctx, "bob-b", "restart sales", nil, nil) },
		"admin":   func(s *Service) { s.AskAdmin(ctx, "bob-b", "how busy is the cluster", admin.ClusterReport{}) },
	}
	for _, tc := range []struct {
		name      string
		feature   string
		model     string
		models    []string
		wantModel string
	}{
		// The person's list lacks ai.model and the admin's agent model.
		{name: "explain, list lacks the platform model", feature: "explain", model: "bob-model", models: []string{"bob-model"}, wantModel: "bob-model"},
		{name: "suggest names the agent model not in the list", feature: "suggest", model: "bob-model", models: []string{"bob-model"}, wantModel: "bob-model"},
		{name: "draft, list lacks the platform model", feature: "draft", model: "bob-model", models: []string{"bob-model"}, wantModel: "bob-model"},
		{name: "title names the agent model not in the list", feature: "title", model: "bob-model", models: []string{"bob-model"}, wantModel: "bob-model"},
		{name: "palette, list lacks the platform model", feature: "palette", model: "bob-model", models: []string{"bob-model"}, wantModel: "bob-model"},
		{name: "admin, list lacks the platform model", feature: "admin", model: "bob-model", models: []string{"bob-model"}, wantModel: "bob-model"},
		// A named model in the list is kept.
		{name: "title names a model in the list", feature: "title", model: "bob-model", models: []string{"bob-model", "agent-model"}, wantModel: "agent-model"},
		{name: "suggest names a model in the list", feature: "suggest", model: "bob-model", models: []string{"agent-model", "bob-model"}, wantModel: "agent-model"},
		// No stored list: the person's default model (the platform default).
		{name: "title with no stored list", feature: "title", model: "test-model", wantModel: "test-model"},
		// A call that names no model uses the person's default, even when
		// their list has the platform model.
		{name: "explain names no model", feature: "explain", model: "bob-model", models: []string{"test-model", "bob-model"}, wantModel: "bob-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := aitest.New(aitest.Reply{Err: provider.ErrUnavailable})
			creds := &fakeCredentials{model: tc.model, models: tc.models}
			features[tc.feature](personService(p, creds))
			if got := creds.asked(); !slices.Equal(got, []string{tc.feature}) {
				t.Fatalf("credentials asked for %v, want [%s]", got, tc.feature)
			}
			if p.Calls() != 1 {
				t.Fatalf("%d provider calls", p.Calls())
			}
			req := p.Requests[0]
			if req.Bearer != personToken {
				t.Error("the call does not carry the person's bearer")
			}
			want := map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": tc.feature}
			if fmt.Sprint(req.Headers) != fmt.Sprint(want) {
				t.Errorf("headers %v, want %v", req.Headers, want)
			}
			if req.Model != tc.wantModel {
				t.Errorf("model %q, want %q", req.Model, tc.wantModel)
			}
		})
	}
}

// A credential source that cannot give the person's credential answers
// with its message and no call leaves Tapas (journey 3d).
func TestPersonModeCredentialErrorsSendNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "access off", err: fmt.Errorf("broker: %w", provider.ErrAccessOff), want: reasons.Msg(reasons.MsgAIAccessOff)},
		{name: "access blocked", err: fmt.Errorf("broker: %w", provider.ErrAccessBlocked), want: reasons.Msg(reasons.MsgAIAccessBlocked)},
		{name: "unavailable", err: fmt.Errorf("broker: %w", provider.ErrUnavailable), want: reasons.Msg(reasons.MsgAIUnavailable)},
		{name: "any other error", err: errors.New("database is down"), want: reasons.Msg(reasons.MsgAIUnavailable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := aitest.New(aitest.Reply{JSON: `{"displayName":"Sales","template":"streamlit","file":""}`})
			budget := &allowAll{}
			s := personService(p, &fakeCredentials{err: tc.err})
			s.Budget = budget
			r := s.Draft(context.Background(), "bob-b", "a sales app", tpls)
			if r.Message != tc.want {
				t.Errorf("message %q, want %q", r.Message, tc.want)
			}
			if p.Calls() != 0 || budget.reserved != 0 {
				t.Errorf("%d provider calls, %d tokens reserved", p.Calls(), budget.reserved)
			}
		})
	}
}

const wireDraft = `{"id":"c1","object":"chat.completion","created":1,"model":"bob-model","choices":[{"index":0,"finish_reason":"stop",
 "message":{"role":"assistant","content":"{\"displayName\":\"Sales\",\"template\":\"streamlit\",\"file\":\"\"}"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`

const limitBody = `{"error":{"message":"spend limit reached","type":"spend_limit_exceeded"}}`

// Over the wire to an OpenAI-compatible server: person mode sends the
// person's token, never the configured key, with the tag headers; a 429
// with x-llm-limit is the spend limit, any other 429 is a busy provider;
// shared mode sends the configured key and no tag header, as before.
func TestPlatformFeaturesToTheProvider(t *testing.T) {
	limit := http.Header{"X-Llm-Limit": {"exceeded"}}
	for _, tc := range []struct {
		name       string
		person     bool
		status     int
		header     http.Header
		body       string
		wantAuth   string
		wantModel  string
		wantMsg    string
		wantAnswer bool
	}{
		{name: "person mode", person: true, status: http.StatusOK, body: wireDraft,
			wantAuth: "Bearer " + personToken, wantModel: "bob-model", wantAnswer: true},
		{name: "person mode at the spend limit", person: true, status: http.StatusTooManyRequests, header: limit, body: limitBody,
			wantAuth: "Bearer " + personToken, wantModel: "bob-model", wantMsg: reasons.Msg(reasons.MsgAISpendLimit)},
		{name: "person mode, provider rate limit", person: true, status: http.StatusTooManyRequests,
			header: http.Header{"Retry-After": {"7"}}, body: `{"error":{"message":"slow down"}}`,
			wantAuth: "Bearer " + personToken, wantModel: "bob-model", wantMsg: reasons.Msg(reasons.MsgAIBusy, 7)},
		{name: "shared mode", status: http.StatusOK, body: wireDraft, wantAuth: "Bearer configured-key", wantModel: "test-model", wantAnswer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var seen []*http.Request
			var models []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b struct {
					Model string `json:"model"`
				}
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &b)
				mu.Lock()
				seen, models = append(seen, r), append(models, b.Model)
				mu.Unlock()
				for k, v := range tc.header {
					w.Header()[k] = v
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			p, err := openai.New(provider.Config{Provider: provider.OpenAI, BaseURL: srv.URL + "/v1", APIKey: "configured-key", Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			s := personService(p, nil)
			creds := &fakeCredentials{model: "bob-model", models: []string{"bob-model"}}
			if tc.person {
				s.Credentials = creds
			}
			r := s.Draft(context.Background(), "bob-b", "a sales app", tpls)
			if (r.Message == "") != tc.wantAnswer || (!tc.wantAnswer && r.Message != tc.wantMsg) {
				t.Fatalf("message %q, want %q", r.Message, tc.wantMsg)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 1 {
				t.Fatalf("%d requests", len(seen))
			}
			h := seen[0].Header
			if got := h.Values("Authorization"); len(got) != 1 || got[0] != tc.wantAuth {
				t.Errorf("Authorization is not %q", tc.wantAuth)
			}
			if models[0] != tc.wantModel {
				t.Errorf("model %q, want %q", models[0], tc.wantModel)
			}
			for k := range h {
				tag := strings.HasPrefix(strings.ToLower(k), "x-llm-usage-")
				if tag && !tc.person {
					t.Errorf("shared mode sent %s", k)
				}
			}
			if tc.person {
				if got := h.Get("x-llm-usage-surface"); got != "platform" {
					t.Errorf("surface %q", got)
				}
				if got := h.Get("x-llm-usage-agent"); got != "draft" {
					t.Errorf("agent %q", got)
				}
			}
		})
	}
}

// In person mode there is no shared key to test, so the start self-test
// makes no call and reports nothing.
func TestPersonModeHasNoStartSelfTest(t *testing.T) {
	for _, tc := range []struct {
		name      string
		creds     Credentials
		wantCalls int
	}{
		{name: "person mode", creds: &fakeCredentials{model: "bob-model"}, wantCalls: 0},
		{name: "shared mode", wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := aitest.New(aitest.Reply{JSON: `{"ok":true}`})
			s := personService(p, tc.creds)
			s.SelfTest(context.Background())
			if p.Calls() != tc.wantCalls {
				t.Errorf("%d self-test calls, want %d", p.Calls(), tc.wantCalls)
			}
			if _, ok := s.SelfTestResult(context.Background()); ok != (tc.wantCalls == 1) {
				t.Errorf("self-test result reported: %v", ok)
			}
		})
	}
}

func TestNoBudgetNeverRefuses(t *testing.T) {
	for _, tokens := range []int{0, 1, 16000, 1 << 40} {
		t.Run(fmt.Sprint(tokens), func(t *testing.T) {
			release, err := NoBudget{}.Reserve(context.Background(), "bob-b", tokens)
			if err != nil || release == nil {
				t.Fatalf("release %v, err %v", release != nil, err)
			}
			release(tokens * 2)
		})
	}
}

// auditLines captures the ai.call lines fn writes.
func auditLines(t *testing.T, fn func()) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	fn()
	var out []map[string]any
	for _, l := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var m map[string]any
		if json.Unmarshal(l, &m) == nil && m["msg"] == "ai.call" {
			out = append(out, m)
		}
	}
	return out
}

// The ok audit line of title and suggest names the model the call sent: in
// person mode the person's model when the named one is not in their list,
// in shared mode the named one as before.
func TestOkAuditNamesTheModelSent(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		creds     Credentials
		reply     string
		run       func(s *Service)
		wantModel string
	}{
		{name: "title, person mode, agent model not listed", creds: &fakeCredentials{model: "bob-model", models: []string{"bob-model"}},
			reply: `{"title":"Sales explorer"}`, run: func(s *Service) { s.Title(ctx, "bob-b", "agent-model", "a sales app") }, wantModel: "bob-model"},
		{name: "suggest, person mode, agent model not listed", creds: &fakeCredentials{model: "bob-model", models: []string{"bob-model"}},
			reply: `{"suggestions":["` + suggestText + ` and costs"]}`, run: func(s *Service) { s.Suggest(ctx, "bob-b", "agent-model", suggestText, tpls, nil) }, wantModel: "bob-model"},
		{name: "title, shared mode", reply: `{"title":"Sales explorer"}`,
			run: func(s *Service) { s.Title(ctx, "bob-b", "agent-model", "a sales app") }, wantModel: "agent-model"},
		{name: "suggest, shared mode", reply: `{"suggestions":["` + suggestText + ` and costs"]}`,
			run: func(s *Service) { s.Suggest(ctx, "bob-b", "agent-model", suggestText, tpls, nil) }, wantModel: "agent-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := aitest.New(aitest.Reply{JSON: tc.reply})
			lines := auditLines(t, func() { tc.run(personService(p, tc.creds)) })
			if len(lines) != 1 || lines[0]["outcome"] != "ok" {
				t.Fatalf("audit lines %v", lines)
			}
			if p.Requests[0].Model != tc.wantModel {
				t.Errorf("sent %q, want %q", p.Requests[0].Model, tc.wantModel)
			}
			if lines[0]["model"] != tc.wantModel {
				t.Errorf("audit model %v, want %q", lines[0]["model"], tc.wantModel)
			}
		})
	}
}

// switchCredentials answers the person's credential until err is set.
type switchCredentials struct {
	fakeCredentials
}

func (f *switchCredentials) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// A person whose access went off after an explanation was cached gets the
// refusal, not the cached answer (journey 3d); shared mode serves the cache.
func TestExplainCacheIsBehindThePersonsAccess(t *testing.T) {
	const valid = `{"summary":"The app crashed.","cause":"See the log.","confidence":"medium","fix":"Restart it.","evidence":["condition/Started"],"actions":[]}`
	for _, tc := range []struct {
		name    string
		person  bool
		second  error
		wantMsg string
	}{
		{name: "access off on the second ask", person: true, second: fmt.Errorf("broker: %w", provider.ErrAccessOff), wantMsg: reasons.Msg(reasons.MsgAIAccessOff)},
		{name: "blocked on the second ask", person: true, second: fmt.Errorf("broker: %w", provider.ErrAccessBlocked), wantMsg: reasons.Msg(reasons.MsgAIAccessBlocked)},
		{name: "person still allowed", person: true},
		{name: "shared mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			p := aitest.New(aitest.Reply{JSON: valid})
			creds := &switchCredentials{fakeCredentials{model: "bob-model", models: []string{"bob-model"}}}
			s := personService(p, nil)
			if tc.person {
				s.Credentials = creds
			}
			if r, _ := s.Explain(ctx, "bob-b", crash(), salesScope, Known{}, false); r.Explanation == nil {
				t.Fatalf("first explain: %s", r.Message)
			}
			if tc.second != nil {
				creds.fail(tc.second)
			}
			r, _ := s.Explain(ctx, "bob-b", crash(), salesScope, Known{}, false)
			if tc.wantMsg != "" && (r.Message != tc.wantMsg || r.Explanation != nil) {
				t.Errorf("second explain %+v, want %q", r, tc.wantMsg)
			}
			if tc.wantMsg == "" && r.Explanation == nil {
				t.Errorf("second explain not served from the cache: %s", r.Message)
			}
			if p.Calls() != 1 {
				t.Errorf("%d provider calls, want 1", p.Calls())
			}
		})
	}
}

// A person-mode credential with no bearer never goes out with the
// configured key: no request reaches the provider.
func TestPersonModeWithoutABearerSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		run     func(s *Service) string
		wantMsg string
	}{
		{name: "draft", run: func(s *Service) string {
			return s.Draft(context.Background(), "bob-b", "a sales app", tpls).Message
		}, wantMsg: reasons.Msg(reasons.MsgAIUnavailable)},
		{name: "explain", run: func(s *Service) string {
			r, _ := s.Explain(context.Background(), "bob-b", crash(), salesScope, Known{}, false)
			return r.Message
		}, wantMsg: reasons.Msg(reasons.MsgAIUnavailable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			arrived := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				arrived++
				mu.Unlock()
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer srv.Close()
			p, err := openai.New(provider.Config{Provider: provider.OpenAI, BaseURL: srv.URL + "/v1", APIKey: "configured-key", Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			s := personService(p, emptyBearer{})
			if got := tc.run(s); got != tc.wantMsg {
				t.Errorf("message %q, want %q", got, tc.wantMsg)
			}
			mu.Lock()
			defer mu.Unlock()
			if arrived != 0 {
				t.Errorf("%d requests reached the provider", arrived)
			}
		})
	}
}

// emptyBearer answers a credential with no bearer and no error.
type emptyBearer struct{}

func (emptyBearer) For(context.Context, string) (provider.Credential, error) {
	return provider.Credential{Model: "bob-model", Models: []string{"bob-model"}}, nil
}
