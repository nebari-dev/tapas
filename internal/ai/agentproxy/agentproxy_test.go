package agentproxy_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/telemetry"
)

const adminKey = "sk-admin-PLACEHOLDER-0451"

// upstream is a fake OpenAI-compatible server; it keeps the last request.
type upstream struct {
	*httptest.Server
	mu     sync.Mutex
	calls  int
	auth   string
	body   map[string]any
	header http.Header
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.calls++
		u.auth = r.Header.Get("Authorization")
		u.header = r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&u.body)
		stream, _ := u.body["stream"].(bool)
		u.mu.Unlock()
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, line := range []string{
				`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
				`data: {"choices":[{"delta":{"content":"lo"}}]}`,
				`data: {"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":30,"total_tokens":150}}`,
				`data: [DONE]`,
			} {
				_, _ = io.WriteString(w, line+"\n\n")
				w.(http.Flusher).Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"Hello"}}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`)
	}))
	t.Cleanup(u.Close)
	return u
}

func proxyFor(u *upstream, caller bool) http.Handler {
	up := agentproxy.Upstream{BaseURL: u.URL + "/v1", APIKey: adminKey, Model: "admin/model", More: []string{"admin/other"}}
	p := &agentproxy.Proxy{
		Upstream:        func(context.Context) (agentproxy.Upstream, bool) { return up, true },
		MaxRequestBytes: 4096,
		Caller:          func(context.Context) (string, bool) { return "alice", caller },
	}
	mux := http.NewServeMux()
	p.Register(mux)
	return mux
}

func post(h http.Handler, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", agentproxy.Route+"/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer javo_callers-own-token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func captureLogs(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// A request goes to the admin's provider with the admin's key, never the
// caller's token, on the admin's model when it names another, and its usage
// is logged with the person and the model, never the prompt.
func TestForwardsWithTheAdminsKeyAndModel(t *testing.T) {
	logs := captureLogs(t)
	u := newUpstream(t)
	w := post(proxyFor(u, true), `{"model":"someone/else","messages":[{"role":"user","content":"SECRET-PROMPT-TEXT"}],"max_tokens":500}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Hello") {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	if u.auth != "Bearer "+adminKey {
		t.Fatalf("upstream got Authorization %q", u.auth)
	}
	if u.body["model"] != "admin/model" {
		t.Fatalf("upstream model %v, want the admin's", u.body["model"])
	}
	if !strings.Contains(logs.String(), "user=alice") || !strings.Contains(logs.String(), "tokens_in=100") || !strings.Contains(logs.String(), "tokens_out=20") {
		t.Fatalf("no audit line with the usage: %s", logs)
	}
	if strings.Contains(logs.String(), "SECRET-PROMPT-TEXT") || strings.Contains(logs.String(), adminKey) {
		t.Fatalf("a prompt or the key reached the log: %s", logs)
	}
	if strings.Contains(w.Body.String(), adminKey) {
		t.Fatal("the key is in the answer")
	}
	// A model on the admin's list is kept.
	post(proxyFor(u, true), `{"model":"admin/other","messages":[]}`)
	if u.body["model"] != "admin/other" {
		t.Fatalf("upstream model %v, want admin/other", u.body["model"])
	}
}

// A streamed answer comes through as server-sent events, and the usage the
// provider reports at the end is logged.
func TestStreamsAndLogsTheReportedUsage(t *testing.T) {
	logs := captureLogs(t)
	u := newUpstream(t)
	w := post(proxyFor(u, true), `{"model":"admin/model","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("answer: %d %v", w.Code, w.Header())
	}
	if !strings.Contains(w.Body.String(), `"content":"Hel"`) || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("stream: %s", w.Body)
	}
	opts, _ := u.body["stream_options"].(map[string]any)
	if opts["include_usage"] != true {
		t.Fatalf("stream_options %v: usage is not asked for", u.body["stream_options"])
	}
	if !strings.Contains(logs.String(), "tokens_in=120") || !strings.Contains(logs.String(), "tokens_out=30") {
		t.Fatalf("usage not logged: %s", logs)
	}
}

// A request above the cap, or from anyone but a coding agent's app, is
// refused before anything is sent.
func TestRefusesLargeRequestsAndOtherCallers(t *testing.T) {
	u := newUpstream(t)
	big := `{"model":"admin/model","messages":[{"role":"user","content":"` + strings.Repeat("a", 5000) + `"}]}`
	if w := post(proxyFor(u, true), big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large request: %d %s", w.Code, w.Body)
	}
	if w := post(proxyFor(u, false), `{"model":"admin/model","messages":[]}`); w.Code != http.StatusForbidden {
		t.Fatalf("other caller: %d %s", w.Code, w.Body)
	}
	if w := post(proxyFor(u, true), `not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d %s", w.Code, w.Body)
	}
	if u.calls != 0 {
		t.Fatalf("calls %d", u.calls)
	}
}

// The model list names only the admin's models.
func TestListsTheAdminsModels(t *testing.T) {
	u := newUpstream(t)
	r := httptest.NewRequest("GET", agentproxy.Route+"/models", nil)
	w := httptest.NewRecorder()
	proxyFor(u, true).ServeHTTP(w, r)
	var got struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Data) != 2 || got.Data[0].ID != "admin/model" {
		t.Fatalf("models: %d %s", w.Code, w.Body)
	}
	if u.calls != 0 {
		t.Fatal("the provider was asked")
	}
}

// The model list says each model's context window and longest answer as
// OpenRouter does (context_length, top_provider.max_completion_tokens),
// where the provider's listing knows them, so a coding agent can size its
// requests; a model it knows nothing of, or no listing, says neither.
func TestListsTheModelsTokenLimits(t *testing.T) {
	type entry struct {
		ID          string `json:"id"`
		Context     *int   `json:"context_length"`
		TopProvider *struct {
			MaxOutput *int `json:"max_completion_tokens"`
		} `json:"top_provider"`
	}
	list := func(limits func(context.Context) map[string]agentproxy.Limits) map[string]entry {
		t.Helper()
		u := newUpstream(t)
		p := &agentproxy.Proxy{
			Upstream: func(context.Context) (agentproxy.Upstream, bool) {
				return agentproxy.Upstream{BaseURL: u.URL + "/v1", Model: "admin/model", More: []string{"admin/other", "admin/third"}}, true
			},
			Caller: func(context.Context) (string, bool) { return "alice", true },
			Limits: limits,
		}
		mux := http.NewServeMux()
		p.Register(mux)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", agentproxy.Route+"/models", nil))
		var got struct{ Data []entry }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("models: %d %s", w.Code, w.Body)
		}
		out := map[string]entry{}
		for _, e := range got.Data {
			out[e.ID] = e
		}
		return out
	}
	got := list(func(context.Context) map[string]agentproxy.Limits {
		return map[string]agentproxy.Limits{
			"admin/model": {Context: 1000000, MaxOutput: 64000},
			"admin/other": {Context: 262144},
			"not/listed":  {Context: 8192},
		}
	})
	if m := got["admin/model"]; m.Context == nil || *m.Context != 1000000 || m.TopProvider == nil || m.TopProvider.MaxOutput == nil || *m.TopProvider.MaxOutput != 64000 {
		t.Errorf("admin/model: %+v", m)
	}
	if m := got["admin/other"]; m.Context == nil || *m.Context != 262144 || m.TopProvider != nil {
		t.Errorf("admin/other: %+v", m)
	}
	if m := got["admin/third"]; m.Context != nil || m.TopProvider != nil {
		t.Errorf("admin/third: %+v", m)
	}
	if _, ok := got["not/listed"]; ok || len(got) != 3 {
		t.Errorf("the list is the admin's models only: %v", got)
	}
	for id, m := range list(nil) {
		if m.Context != nil || m.TopProvider != nil {
			t.Errorf("no listing, but %s says %+v", id, m)
		}
	}
}

// The output a request asks for is capped whatever JSON form it takes, and
// a request that asks for none gets the cap.
func TestCapsTheOutputInEveryForm(t *testing.T) {
	cap := float64(agentproxy.DefaultMaxOutput)
	for _, c := range []struct {
		fields string
		want   map[string]float64
	}{
		{`"max_tokens":500`, map[string]float64{"max_tokens": 500}},
		{`"max_tokens":1e9`, map[string]float64{"max_tokens": cap}},
		{`"max_tokens":64000.0`, map[string]float64{"max_tokens": cap}},
		{`"max_tokens":"999999"`, map[string]float64{"max_tokens": cap}},
		{`"max_tokens":"700"`, map[string]float64{"max_tokens": 700}},
		{`"max_tokens":700.9`, map[string]float64{"max_tokens": 700}},
		{`"max_tokens":-1`, map[string]float64{"max_tokens": cap}},
		{`"max_tokens":"NaN"`, map[string]float64{"max_tokens": cap}},
		{`"max_tokens":null`, map[string]float64{"max_tokens": cap}},
		{`"max_tokens":{"a":1}`, map[string]float64{"max_tokens": cap}},
		{`"max_completion_tokens":5000000.0`, map[string]float64{"max_completion_tokens": cap}},
		{`"max_completion_tokens":800`, map[string]float64{"max_completion_tokens": 800}},
		{`"max_tokens":100,"max_completion_tokens":1e12`, map[string]float64{"max_tokens": 100, "max_completion_tokens": 100}},
		{`"temperature":0`, map[string]float64{"max_tokens": cap}},
	} {
		u := newUpstream(t)
		if w := post(proxyFor(u, true), `{"model":"admin/model","messages":[],`+c.fields+`}`); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.fields, w.Code, w.Body)
		}
		for _, f := range []string{"max_tokens", "max_completion_tokens"} {
			want, ok := c.want[f]
			got, has := u.body[f]
			if ok != has || (ok && got != want) {
				t.Errorf("%s: upstream %s = %v (sent %v), want %v (sent %v)", c.fields, f, got, has, want, ok)
			}
		}
	}
}

// Only chat completions fields reach the provider: routing, plugin and
// fan-out fields (n, models, plugins, provider, transforms) are dropped.
func TestForwardsOnlyChatCompletionsFields(t *testing.T) {
	u := newUpstream(t)
	allowed := map[string]string{
		"messages": `[{"role":"user","content":"hi"}]`, "model": `"admin/model"`, "stream": `false`,
		"temperature": `0.2`, "top_p": `0.9`, "max_tokens": `100`, "max_completion_tokens": `100`,
		"stop": `["x"]`, "tools": `[]`, "tool_choice": `"auto"`, "response_format": `{"type":"text"}`,
		"presence_penalty": `0`, "frequency_penalty": `0`, "seed": `1`, "user": `"u-1"`, "parallel_tool_calls": `true`,
	}
	dropped := map[string]string{
		"n": `64`, "models": `["expensive/x"]`, "plugins": `[{"id":"web"}]`, "provider": `{"order":["x"]}`,
		"transforms": `["middle-out"]`, "route": `"fallback"`, "logit_bias": `{"1":100}`, "prediction": `{}`,
	}
	var parts []string
	for _, m := range []map[string]string{allowed, dropped} {
		for k, v := range m {
			parts = append(parts, `"`+k+`":`+v)
		}
	}
	if w := post(proxyFor(u, true), "{"+strings.Join(parts, ",")+"}"); w.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	for k := range allowed {
		if _, ok := u.body[k]; !ok {
			t.Errorf("%s was not forwarded", k)
		}
	}
	for k := range u.body {
		if _, ok := allowed[k]; !ok {
			t.Errorf("%s reached the provider: %v", k, u.body[k])
		}
	}
}

// A body that is JSON but not an object is refused, not a crash.
func TestRefusesABodyThatIsNotAnObject(t *testing.T) {
	u := newUpstream(t)
	for _, body := range []string{`null`, `[]`, `"x"`, `1`, `true`} {
		if w := post(proxyFor(u, true), body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if u.calls != 0 {
		t.Fatalf("calls %d", u.calls)
	}
}

// The upstream is read for each request: an admin's change of provider, key
// or model applies to the next request, and with no agent model in force the
// endpoint says so.
func TestEachRequestUsesTheUpstreamInForce(t *testing.T) {
	a, b := newUpstream(t), newUpstream(t)
	var mu sync.Mutex
	cur, on := agentproxy.Upstream{BaseURL: a.URL + "/v1", APIKey: "sk-first-PLACEHOLDER", Model: "first/model"}, true
	p := &agentproxy.Proxy{
		Upstream: func(context.Context) (agentproxy.Upstream, bool) {
			mu.Lock()
			defer mu.Unlock()
			return cur, on
		},
		MaxRequestBytes: 4096,
		Caller:          func(context.Context) (string, bool) { return "alice", true },
	}
	mux := http.NewServeMux()
	p.Register(mux)
	body := `{"model":"first/model","messages":[{"role":"user","content":"hi"}]}`
	if w := post(mux, body); w.Code != http.StatusOK || a.calls != 1 || a.auth != "Bearer sk-first-PLACEHOLDER" {
		t.Fatalf("first: %d, calls %d, auth %q", w.Code, a.calls, a.auth)
	}
	mu.Lock()
	cur = agentproxy.Upstream{BaseURL: b.URL + "/v1", APIKey: "sk-second-PLACEHOLDER", Model: "second/model"}
	mu.Unlock()
	if w := post(mux, body); w.Code != http.StatusOK || b.calls != 1 || a.calls != 1 || b.auth != "Bearer sk-second-PLACEHOLDER" || b.body["model"] != "second/model" {
		t.Fatalf("second: %d, calls %d/%d, auth %q, model %v", w.Code, a.calls, b.calls, b.auth, b.body["model"])
	}
	mu.Lock()
	on = false
	mu.Unlock()
	if w := post(mux, body); w.Code != http.StatusServiceUnavailable || b.calls != 1 {
		t.Fatalf("off: %d, calls %d", w.Code, b.calls)
	}
	r := httptest.NewRequest("GET", agentproxy.Route+"/models", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("models while off: %d", w.Code)
	}
}

// personToken is the person's model token a fake credential source answers.
const personToken = "kc-person-PLACEHOLDER-7777"

// personCred is the credential of a person whose list holds an id with
// slashes and a colon, and gpt-4o; embed-1 is hidden from them.
func personCred() provider.Credential {
	return provider.Credential{
		Bearer: personToken,
		Headers: map[string]string{
			"x-llm-usage-surface": "app", "x-llm-usage-agent": "pi", "x-llm-usage-instance": "ns-alice/pi-1",
		},
		Model:  "gpt-4o",
		Models: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o"},
	}
}

// personProxy is a person-mode proxy in front of u: the credential func
// answers cred and err, the model list models and merr, and LimitSeen
// records whom it was called for.
type personProxy struct {
	http.Handler
	mu   sync.Mutex
	seen []string
}

func (pp *personProxy) limitsSeen() []string {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	return append([]string(nil), pp.seen...)
}

func newPersonProxy(baseURL string, cred provider.Credential, err error, models []string, merr error, calls *telemetry.ModelCalls) *personProxy {
	pp := &personProxy{}
	// The admin's key stays in Upstream, as aisettings may still hold one:
	// person mode must never send it.
	up := agentproxy.Upstream{BaseURL: baseURL, APIKey: adminKey, Model: "admin/model", More: []string{"admin/other"}}
	p := &agentproxy.Proxy{
		Upstream:        func(context.Context) (agentproxy.Upstream, bool) { return up, true },
		MaxRequestBytes: 4096,
		Caller:          func(context.Context) (string, bool) { return "alice", true },
		Credentials:     func(context.Context) (provider.Credential, error) { return cred, err },
		Models:          func(context.Context, string) ([]string, error) { return models, merr },
		LimitSeen: func(person string) {
			pp.mu.Lock()
			defer pp.mu.Unlock()
			pp.seen = append(pp.seen, person)
		},
		Calls: calls,
	}
	mux := http.NewServeMux()
	p.Register(mux)
	pp.Handler = mux
	return pp
}

// postAs sends body with headers a pod might add itself: its own tags and
// identity headers, cookies and baggage, none of which may go on.
func postAs(h http.Handler, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", agentproxy.Route+"/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer javo_callers-own-token")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Cookie", "s=session")
	r.Header.Set("baggage", "user=alice")
	r.Header.Set("x-llm-usage-surface", "platform")
	r.Header.Set("x-llm-usage-agent", "spoofed")
	r.Header.Set("x-llm-usage-instance", "someone-else")
	r.Header.Set("x-auth-client", "spoofed-client")
	r.Header.Set("x-auth-audience", "spoofed-audience")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// errorType is the OpenAI error shape's type and message of an answer.
func errorType(t *testing.T, w *httptest.ResponseRecorder) (kind, msg string) {
	t.Helper()
	var e struct {
		Error struct{ Type, Message string } `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("answer is not an OpenAI error: %s", w.Body)
	}
	return e.Error.Type, e.Error.Message
}

// In person mode (spec T7, T10, Q21; Review Focus 3) a call goes out with the
// person's token, the tags from their credential and only a model on their
// list, matched exactly: never the admin's key, never a header the pod sent.
// A model not on the list is refused 403, not swapped; an empty or nil list
// allows nothing.
func TestPersonModeSendsThePersonsTokenTagsAndOnlyTheirModels(t *testing.T) {
	empty := personCred()
	empty.Model, empty.Models = "", []string{}
	none := personCred()
	none.Model, none.Models = "", nil
	for _, tc := range []struct {
		name   string
		cred   provider.Credential
		body   string
		stream bool
		want   string // the model the provider gets; "" when refused 403
	}{
		{name: "an id with slashes and a colon goes on unchanged", cred: personCred(),
			body: `{"model":"openrouter/anthropic/claude-sonnet:beta","messages":[]}`, want: "openrouter/anthropic/claude-sonnet:beta"},
		{name: "streamed", cred: personCred(), stream: true,
			body: `{"model":"gpt-4o","stream":true,"messages":[]}`, want: "gpt-4o"},
		{name: "no model named is the person's default", cred: personCred(), body: `{"messages":[]}`, want: "gpt-4o"},
		{name: "a null model is the person's default", cred: personCred(), body: `{"model":null,"messages":[]}`, want: "gpt-4o"},
		{name: "case differs", cred: personCred(), body: `{"model":"Gpt-4o","messages":[]}`},
		{name: "a hidden id the key manager listed", cred: personCred(), body: `{"model":"embed-1","messages":[]}`},
		{name: "the admin's model", cred: personCred(), body: `{"model":"admin/model","messages":[]}`},
		{name: "a model that is not a string", cred: personCred(), body: `{"model":7,"messages":[]}`},
		{name: "an empty list allows nothing", cred: empty, body: `{"model":"gpt-4o","messages":[]}`},
		{name: "a nil list allows nothing", cred: none, body: `{"model":"gpt-4o","messages":[]}`},
		{name: "no default with an empty list", cred: empty, body: `{"messages":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			u := newUpstream(t)
			pp := newPersonProxy(u.URL+"/v1", tc.cred, nil, nil, nil, nil)
			w := postAs(pp, tc.body)
			if tc.want == "" {
				if w.Code != http.StatusForbidden {
					t.Fatalf("answer %d %s, want 403", w.Code, w.Body)
				}
				if kind, msg := errorType(t, w); kind != "permission_denied" || msg != reasons.Msg(reasons.MsgModelNotAllowed) {
					t.Fatalf("refusal %q %q", kind, msg)
				}
				if u.calls != 0 {
					t.Fatalf("the provider was called %d times", u.calls)
				}
				return
			}
			if w.Code != http.StatusOK {
				t.Fatalf("answer %d %s", w.Code, w.Body)
			}
			if u.body["model"] != tc.want {
				t.Fatalf("provider got model %v, want %q", u.body["model"], tc.want)
			}
			names := map[string]bool{}
			for k := range u.header {
				switch k := strings.ToLower(k); k {
				case "user-agent", "accept-encoding", "content-length":
				default:
					names[k] = true
				}
			}
			want := map[string]bool{"content-type": true, "authorization": true,
				"x-llm-usage-surface": true, "x-llm-usage-agent": true, "x-llm-usage-instance": true}
			if tc.stream {
				want["accept"] = true
			}
			if !maps.Equal(names, want) {
				t.Fatalf("provider headers %v, want %v", slices.Sorted(maps.Keys(names)), slices.Sorted(maps.Keys(want)))
			}
			if u.auth != "Bearer "+personToken {
				t.Fatal("the provider did not get the person's token")
			}
			for name, v := range tc.cred.Headers {
				if got := u.header.Get(name); got != v {
					t.Errorf("%s = %q, want %q", name, got, v)
				}
			}
			for _, secret := range []string{personToken, adminKey} {
				if strings.Contains(logs.String(), secret) || strings.Contains(w.Body.String(), secret) {
					t.Fatal("a token reached the log or the answer")
				}
			}
		})
	}
}

// A person whose access is off or blocked, or whose credential cannot be
// had, gets a clear refusal and no call leaves Tapas (spec T10, journey 3d).
// The error is never in the answer or the log.
func TestPersonModeRefusalsMakeNoCall(t *testing.T) {
	const secretErr = "broker said SECRET-ERROR-TEXT"
	noBearer := personCred()
	noBearer.Bearer = ""
	for _, tc := range []struct {
		name   string
		cred   provider.Credential
		err    error
		status int
		kind   string
		msg    string
	}{
		{name: "access off", err: fmt.Errorf("model credentials: %w: %s", provider.ErrAccessOff, secretErr),
			status: http.StatusUnauthorized, kind: "authentication_error", msg: reasons.Msg(reasons.MsgAIAccessOff)},
		{name: "blocked by an admin", err: fmt.Errorf("model credentials: %w: %s", provider.ErrAccessBlocked, secretErr),
			status: http.StatusForbidden, kind: "permission_denied", msg: reasons.Msg(reasons.MsgAIAccessBlocked)},
		{name: "unavailable", err: fmt.Errorf("model credentials: %w: %s", provider.ErrUnavailable, secretErr),
			status: http.StatusServiceUnavailable, kind: "server_error", msg: reasons.Msg(reasons.MsgAIAccessUnavailable)},
		{name: "any other error", err: errors.New(secretErr),
			status: http.StatusServiceUnavailable, kind: "server_error", msg: reasons.Msg(reasons.MsgAIAccessUnavailable)},
		{name: "an empty bearer is never sent", cred: noBearer,
			status: http.StatusServiceUnavailable, kind: "server_error", msg: reasons.Msg(reasons.MsgAIAccessUnavailable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			u := newUpstream(t)
			pp := newPersonProxy(u.URL+"/v1", tc.cred, tc.err, nil, nil, nil)
			w := postAs(pp, `{"model":"gpt-4o","messages":[]}`)
			if w.Code != tc.status {
				t.Fatalf("answer %d %s, want %d", w.Code, w.Body, tc.status)
			}
			kind, msg := errorType(t, w)
			if kind != tc.kind || (tc.msg != "" && msg != tc.msg) {
				t.Fatalf("refusal %q %q, want %q %q", kind, msg, tc.kind, tc.msg)
			}
			if u.calls != 0 {
				t.Fatalf("the provider was called %d times", u.calls)
			}
			if strings.Contains(w.Body.String(), "SECRET-ERROR-TEXT") || strings.Contains(logs.String(), "SECRET-ERROR-TEXT") {
				t.Fatal("the credential error reached the answer or the log")
			}
		})
	}
}

// limitUpstream answers every call 429 with the checker's refusal: the
// x-llm-limit header when limit is set, and a JSON error body.
const limitBody = `{"error":{"message":"spend limit reached","type":"spend_limit_exceeded"}}`

func newLimitUpstream(t *testing.T, limit bool) *upstream {
	return newLimitUpstreamAs(t, limit, "application/json")
}

// newLimitUpstreamAs is newLimitUpstream answering with Content-Type ct.
func newLimitUpstreamAs(t *testing.T, limit bool, ct string) *upstream {
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.calls++
		u.mu.Unlock()
		w.Header().Set("Content-Type", ct)
		if limit {
			w.Header().Set("x-llm-limit", "exceeded")
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, limitBody)
	}))
	t.Cleanup(u.Close)
	return u
}

// The checker's refusal reaches the agent as it came, streamed or not (Review
// Focus 4): status, body and x-llm-limit, logged once with outcome
// spend_limit, and LimitSeen is called once. A 429 without the header is a
// provider's rate limit: no header to relay and no LimitSeen. Shared mode
// passes no header but Content-Type back, as before.
func TestPersonModeRelaysTheSpendLimitRefusal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		person    bool
		limit     bool
		stream    bool
		ct        string // the refusal's Content-Type; "" is application/json
		header    string // the x-llm-limit the agent gets
		outcome   string
		limitSeen int
	}{
		{name: "the checker's refusal", person: true, limit: true, header: "exceeded", outcome: "outcome=spend_limit", limitSeen: 1},
		{name: "the checker's refusal of a stream", person: true, limit: true, stream: true, header: "exceeded", outcome: "outcome=spend_limit", limitSeen: 1},
		{name: "the checker's JSON refusal labelled as events", person: true, limit: true, stream: true, ct: "text/event-stream",
			header: "exceeded", outcome: "outcome=spend_limit", limitSeen: 1},
		{name: "a provider's rate limit", person: true, outcome: `outcome="status 429"`},
		{name: "shared mode keeps today's answer", limit: true, outcome: `outcome="status 429"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			u := newLimitUpstreamAs(t, tc.limit, cmp.Or(tc.ct, "application/json"))
			body := `{"model":"gpt-4o","messages":[]}`
			if tc.stream {
				body = `{"model":"gpt-4o","stream":true,"messages":[]}`
			}
			var h http.Handler
			var pp *personProxy
			if tc.person {
				pp = newPersonProxy(u.URL+"/v1", personCred(), nil, nil, nil, nil)
				h = pp
			} else {
				up := agentproxy.Upstream{BaseURL: u.URL + "/v1", APIKey: adminKey, Model: "gpt-4o"}
				seen := 0
				p := &agentproxy.Proxy{
					Upstream:        func(context.Context) (agentproxy.Upstream, bool) { return up, true },
					MaxRequestBytes: 4096,
					Caller:          func(context.Context) (string, bool) { return "alice", true },
					LimitSeen:       func(string) { seen++ },
				}
				mux := http.NewServeMux()
				p.Register(mux)
				h = mux
				t.Cleanup(func() {
					if seen != 0 {
						t.Errorf("shared mode called LimitSeen %d times", seen)
					}
				})
			}
			w := postAs(h, body)
			if w.Code != http.StatusTooManyRequests || w.Body.String() != limitBody {
				t.Fatalf("answer %d %q, want 429 %q", w.Code, w.Body, limitBody)
			}
			if got := w.Header().Get("x-llm-limit"); got != tc.header {
				t.Fatalf("x-llm-limit %q, want %q", got, tc.header)
			}
			if n := strings.Count(logs.String(), "msg=ai.call"); n != 1 {
				t.Fatalf("%d ai.call lines, want 1: %s", n, logs)
			}
			if !strings.Contains(logs.String(), tc.outcome) {
				t.Fatalf("log has no %s: %s", tc.outcome, logs)
			}
			if pp != nil {
				if got := pp.limitsSeen(); len(got) != tc.limitSeen || (tc.limitSeen > 0 && got[0] != "alice") {
					t.Fatalf("LimitSeen calls %v, want %d for alice", got, tc.limitSeen)
				}
			}
		})
	}
}

// GET /models in person mode answers the person's own list, in its order:
// empty when nothing is allowed, never the admin's, and 503 when it cannot
// be read. The provider is never asked.
func TestPersonModeListsThePersonsModels(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []string
		err    error
		status int
		want   []string
	}{
		{name: "the person's list", models: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o"}, status: http.StatusOK,
			want: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o"}},
		{name: "nothing allowed", models: []string{}, status: http.StatusOK, want: []string{}},
		{name: "a nil list is nothing allowed", status: http.StatusOK, want: []string{}},
		{name: "the list cannot be read", err: errors.New("store down"), status: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUpstream(t)
			pp := newPersonProxy(u.URL+"/v1", personCred(), nil, tc.models, tc.err, nil)
			w := httptest.NewRecorder()
			pp.ServeHTTP(w, httptest.NewRequest("GET", agentproxy.Route+"/models", nil))
			if w.Code != tc.status {
				t.Fatalf("answer %d %s, want %d", w.Code, w.Body, tc.status)
			}
			if u.calls != 0 {
				t.Fatal("the provider was asked")
			}
			if tc.status != http.StatusOK {
				if kind, msg := errorType(t, w); kind != "server_error" || msg != reasons.Msg(reasons.MsgModelListUnavailable) {
					t.Fatalf("refusal %q %q", kind, msg)
				}
				return
			}
			var got struct {
				Data []struct{ ID string } `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Data == nil {
				t.Fatalf("models: %s", w.Body)
			}
			ids := []string{}
			for _, d := range got.Data {
				ids = append(ids, d.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("models %v, want %v", ids, tc.want)
			}
		})
	}
}

// A person-mode call that goes out is one model.call span with the
// credential's surface and agent and the model that passed the list check,
// never the request's own text; a refused model starts no span.
func TestPersonModeRecordsOneSpanPerCallWithTheCheckedModel(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	old := otel.GetTracerProvider()
	sdk := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	otel.SetTracerProvider(sdk)
	t.Cleanup(func() { otel.SetTracerProvider(old); _ = sdk.Shutdown(context.Background()) })
	calls := telemetry.NewModelCalls()
	for _, tc := range []struct {
		name    string
		limit   bool
		body    string
		spans   int
		model   string
		outcome string
	}{
		{name: "an ok call", body: `{"messages":[]}`, spans: 1, model: "gpt-4o", outcome: "ok"},
		{name: "a refused model", body: `{"model":"Gpt-4o","messages":[]}`},
		{name: "the checker's refusal", limit: true, body: `{"model":"gpt-4o","messages":[]}`, spans: 1, model: "gpt-4o", outcome: "spend_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(rec.Ended())
			u := newUpstream(t)
			if tc.limit {
				u = newLimitUpstream(t, true)
			}
			postAs(newPersonProxy(u.URL+"/v1", personCred(), nil, nil, nil, calls), tc.body)
			var spans []sdktrace.ReadOnlySpan
			for _, s := range rec.Ended()[before:] {
				if s.Name() == "model.call" {
					spans = append(spans, s)
				}
			}
			if len(spans) != tc.spans {
				t.Fatalf("%d model.call spans, want %d", len(spans), tc.spans)
			}
			if tc.spans == 0 {
				return
			}
			got := map[string]string{}
			for _, kv := range spans[0].Attributes() {
				got[string(kv.Key)] = kv.Value.Emit()
			}
			want := map[string]string{"tapas.surface": "app", "tapas.agent": "pi", "tapas.model": tc.model, "tapas.outcome": tc.outcome}
			if tc.outcome != "ok" {
				want["error.type"] = tc.outcome
			}
			if !maps.Equal(got, want) {
				t.Fatalf("span attributes %v, want %v", got, want)
			}
		})
	}
}
