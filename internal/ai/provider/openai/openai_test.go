package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/openai/openai-go/v3"

	"github.com/nebari-dev/javo/internal/ai/provider"
)

var schema = json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"],"additionalProperties":false}`)

func request() provider.Request {
	return provider.Request{
		Model: "qwen3", System: "You explain app failures.", Task: "Explain.",
		Untrusted: `<untrusted ref="log/app/prev/41">x</untrusted>`, Schema: schema, SchemaName: "explanation", MaxOutputTokens: 2000,
	}
}

const chatOK = `{"id":"c1","object":"chat.completion","created":1,"model":"qwen3","choices":[{"index":0,"finish_reason":"stop",
 "message":{"role":"assistant","content":"{\"summary\":\"plotly is missing\"}"}}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`

const toolOK = `{"id":"c2","object":"chat.completion","created":1,"model":"qwen3","choices":[{"index":0,"finish_reason":"tool_calls",
 "message":{"role":"assistant","content":null,"tool_calls":[{"id":"t1","type":"function","function":{"name":"explanation","arguments":"{\"summary\":\"from a tool call\"}"}}]}}],
 "usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`

type recorded struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func (r *recorded) add(b map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bodies = append(r.bodies, b)
}

func newProvider(t *testing.T, url string) provider.Provider {
	t.Helper()
	p, err := New(provider.Config{Provider: "openai", Model: "qwen3", BaseURL: url, APIKey: "k", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func serve(t *testing.T, rec *recorded, handle func(body map[string]any, w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		var b map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		rec.add(b)
		w.Header().Set("Content-Type", "application/json")
		handle(b, w)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestJSONSchemaStrictOnAV1BaseURL(t *testing.T) {
	rec := &recorded{}
	s := serve(t, rec, func(_ map[string]any, w http.ResponseWriter) { io.WriteString(w, chatOK) })
	r, err := newProvider(t, s.URL+"/v1").Generate(context.Background(), request())
	if err != nil {
		t.Fatal(err)
	}
	if string(r.JSON) != `{"summary":"plotly is missing"}` || r.Usage != (provider.Usage{InputTokens: 100, OutputTokens: 20}) {
		t.Fatalf("response %+v", r)
	}
	rf := rec.bodies[0]["response_format"].(map[string]any)
	js := rf["json_schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["strict"] != true || js["name"] != "explanation" {
		t.Errorf("response_format %v", rf)
	}
	msgs, _ := json.Marshal(rec.bodies[0]["messages"])
	if !strings.Contains(string(msgs), `"role":"system"`) || strings.Count(string(msgs), "untrusted ref") != 1 {
		t.Errorf("messages %s", msgs)
	}
}

func TestFallsBackToAFunctionCallWhenJSONSchemaIsRejected(t *testing.T) {
	rec := &recorded{}
	s := serve(t, rec, func(b map[string]any, w http.ResponseWriter) {
		if _, ok := b["response_format"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"response_format json_schema is not supported","type":"invalid_request_error"}}`)
			return
		}
		io.WriteString(w, toolOK)
	})
	p := newProvider(t, s.URL+"/v1")
	for i := 0; i < 2; i++ {
		r, err := p.Generate(context.Background(), request())
		if err != nil || string(r.JSON) != `{"summary":"from a tool call"}` {
			t.Fatalf("call %d: %s %v", i, r.JSON, err)
		}
	}
	// The second call goes straight to the function call.
	if len(rec.bodies) != 3 {
		t.Fatalf("%d requests, want 3 (one rejected, then two function calls)", len(rec.bodies))
	}
	tc := rec.bodies[2]["tool_choice"].(map[string]any)
	if tc["type"] != "function" || tc["function"].(map[string]any)["name"] != "explanation" {
		t.Errorf("tool_choice %v", tc)
	}
}

func TestRateLimitAndOutages(t *testing.T) {
	rec := &recorded{}
	s := serve(t, rec, func(_ map[string]any, w http.ResponseWriter) {
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"slow down","type":"rate_limit"}}`)
	})
	_, err := newProvider(t, s.URL+"/v1").Generate(context.Background(), request())
	var rl *provider.RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter != 20*time.Second {
		t.Fatalf("429: %v", err)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if _, err := newProvider(t, closed.URL+"/v1").Generate(context.Background(), request()); !errors.Is(err, provider.ErrUnavailable) {
		t.Fatalf("refused: %v", err)
	}
}

// countingTransport counts the requests that go through it.
type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}

// A config's HTTP client sends the requests, so the caller decides where
// they may connect.
func TestRequestsGoThroughTheConfigsClient(t *testing.T) {
	s := serve(t, &recorded{}, func(_ map[string]any, w http.ResponseWriter) { io.WriteString(w, chatOK) })
	tr := &countingTransport{}
	p, err := New(provider.Config{Provider: "openai", Model: "qwen3", BaseURL: s.URL + "/v1", APIKey: "k", HTTPClient: &http.Client{Transport: tr}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Generate(context.Background(), request()); err != nil || tr.n.Load() != 1 {
		t.Fatalf("err %v, requests through the client %d", err, tr.n.Load())
	}
}

// platformHeaders vary with the Go version, the OS and the SDK release, not
// with what Tapas sends; the golden file masks their values.
var platformHeaders = map[string]bool{
	"User-Agent": true, "X-Stainless-Arch": true, "X-Stainless-Os": true, "X-Stainless-Package-Version": true,
	"X-Stainless-Runtime": true, "X-Stainless-Runtime-Version": true,
}

// wire is one request as it reached the server: its headers, sorted, then
// its body.
func wire(r *http.Request, body []byte) string {
	var lines []string
	for k, vs := range r.Header {
		for _, v := range vs {
			if platformHeaders[k] {
				v = "<platform>"
			}
			lines = append(lines, k+": "+v)
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n") + "\n\n" + string(body) + "\n"
}

// capture serves status, the response headers and body to every request and
// keeps each request as wire text and as headers.
func capture(t *testing.T, status int, header http.Header, body string) (*httptest.Server, *[]string, *[]http.Header) {
	t.Helper()
	var mu sync.Mutex
	var wires []string
	var headers []http.Header
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		wires = append(wires, wire(r, raw))
		headers = append(headers, r.Header.Clone())
		mu.Unlock()
		for k, vs := range header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s, &wires, &headers
}

const personBearer = "person-bearer-c2VjcmV0"

// A call with Bearer sends it in place of the configured key, and Headers
// are added to it.
func TestPerCallBearerAndHeaders(t *testing.T) {
	tags := map[string]string{"x-llm-usage-surface": "platform", "x-llm-usage-agent": "explain"}
	for _, tc := range []struct {
		name     string
		bearer   string
		headers  map[string]string
		wantAuth string
	}{
		{name: "bearer and headers", bearer: personBearer, headers: tags, wantAuth: "Bearer " + personBearer},
		{name: "bearer only", bearer: personBearer, wantAuth: "Bearer " + personBearer},
		{name: "headers only", headers: tags, wantAuth: "Bearer k"},
		{name: "neither", wantAuth: "Bearer k"},
		{name: "an Authorization header never replaces the bearer", bearer: personBearer,
			headers: map[string]string{"authorization": "Bearer other", "x-llm-usage-agent": "explain"}, wantAuth: "Bearer " + personBearer},
		{name: "an Authorization header never replaces the configured key",
			headers: map[string]string{"AUTHORIZATION": "Bearer other"}, wantAuth: "Bearer k"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, headers := capture(t, http.StatusOK, nil, chatOK)
			req := request()
			req.Bearer, req.Headers = tc.bearer, tc.headers
			if _, err := newProvider(t, s.URL+"/v1").Generate(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			h := (*headers)[0]
			if got := h.Values("Authorization"); len(got) != 1 || got[0] != tc.wantAuth {
				t.Errorf("Authorization %q, want %q", got, tc.wantAuth)
			}
			for k, v := range tc.headers {
				if strings.EqualFold(k, "Authorization") {
					continue
				}
				if got := h.Values(k); len(got) != 1 || got[0] != v {
					t.Errorf("%s %q, want %q", k, got, v)
				}
			}
			if tc.headers == nil {
				for k := range h {
					if strings.HasPrefix(strings.ToLower(k), "x-llm-") {
						t.Errorf("unexpected header %s", k)
					}
				}
			}
		})
	}
}

// With no Bearer and no Headers the request is the one Tapas sent before
// either existed (testdata/shared_request.golden, recorded from that code).
func TestSharedModeRequestIsUnchanged(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "shared_request.golden"))
	if err != nil {
		t.Fatal(err)
	}
	s, wires, _ := capture(t, http.StatusOK, nil, chatOK)
	if _, err := newProvider(t, s.URL+"/v1").Generate(context.Background(), request()); err != nil {
		t.Fatal(err)
	}
	if got := (*wires)[0]; got != string(want) {
		t.Errorf("request differs from the golden file\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// A 429 the spend-limit checker sent (x-llm-limit: exceeded) is a
// SpendLimitError; any other 429 is a RateLimitedError, as before. No error
// carries the person's bearer.
func TestTooManyRequests(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		header    http.Header
		body      string
		wantSpend bool
		wantRate  time.Duration
	}{
		{name: "spend limit", status: http.StatusTooManyRequests, header: http.Header{"X-Llm-Limit": {"exceeded"}},
			body: `{"error":{"message":"spend limit reached","type":"spend_limit_exceeded"}}`, wantSpend: true},
		{name: "spend limit lower-case header", status: http.StatusTooManyRequests, header: http.Header{"x-llm-limit": {"exceeded"}},
			body: `{"error":{"message":"spend limit reached","type":"spend_limit_exceeded"}}`, wantSpend: true},
		{name: "provider rate limit", status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"20"}},
			body: `{"error":{"message":"slow down","type":"rate_limit"}}`, wantRate: 20 * time.Second},
		{name: "other x-llm-limit value", status: http.StatusTooManyRequests, header: http.Header{"X-Llm-Limit": {"ok"}},
			body: `{"error":{"message":"slow down","type":"rate_limit"}}`, wantRate: time.Minute},
		{name: "server error echoing the bearer", status: http.StatusInternalServerError,
			body: `{"error":{"message":"bad key Bearer ` + personBearer + `","type":"server_error"}}`},
		{name: "forbidden echoing the bearer", status: http.StatusForbidden,
			body: `{"error":{"message":"bad key Bearer ` + personBearer + `","type":"invalid_request_error"}}`},
		{name: "unauthorized echoing the bearer", status: http.StatusUnauthorized,
			body: `{"error":{"message":"bad key Bearer ` + personBearer + `","type":"invalid_request_error"}}`},
		{name: "not found", status: http.StatusNotFound,
			body: `{"error":{"message":"no such model","type":"invalid_request_error"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := capture(t, tc.status, tc.header, tc.body)
			req := request()
			req.Bearer = personBearer
			_, err := newProvider(t, s.URL+"/v1").Generate(context.Background(), req)
			if err == nil {
				t.Fatal("no error")
			}
			var spend *provider.SpendLimitError
			if got := errors.As(err, &spend); got != tc.wantSpend {
				t.Errorf("SpendLimitError %v, want %v: %v", got, tc.wantSpend, err)
			}
			var rl *provider.RateLimitedError
			if got := errors.As(err, &rl); got != (tc.wantRate != 0) || (got && rl.RetryAfter != tc.wantRate) {
				t.Errorf("RateLimitedError %v (%v), want retry after %s", got, err, tc.wantRate)
			}
			if strings.Contains(err.Error(), personBearer) || strings.Contains(fmt.Sprintf("%+v", err), personBearer) {
				t.Errorf("error carries the bearer: %v", err)
			}
			// The SDK error keeps the request and its Authorization header.
			if errors.As(err, new(*sdk.Error)) {
				t.Errorf("error keeps the SDK error, and with it the request: %v", err)
			}
		})
	}
}
