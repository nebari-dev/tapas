package aisettings_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/ai/aitest"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

const (
	configKey = "sk-config-PLACEHOLDER-1111"
	uiKey     = "sk-ui-PLACEHOLDER-9876"
)

var admin = model.Actor{Person: "admin-1"}

// built records each provider config the live settings build from.
type built struct {
	mu   sync.Mutex
	cfgs []provider.Config
}

func (b *built) build(c provider.Config) (provider.Provider, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfgs = append(b.cfgs, c)
	if c.Provider == "anthropic" && c.APIKey == "" {
		return nil, errors.New("anthropic: no API key")
	}
	return aitest.New(), nil
}

func (b *built) last() provider.Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfgs[len(b.cfgs)-1]
}

func helm() config.AICfg {
	c := config.AICfg{Enabled: true, Provider: "openai", Model: "helm/model", BaseURL: "https://helm.example.com/v1"}
	c.Agent.Models = []string{"helm/extra"}
	return c
}

func newLive(t *testing.T, c config.AICfg) (*aisettings.Live, *built, *store.Store) {
	t.Helper()
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	db := storetest.New(t)
	b := &built{}
	return &aisettings.Live{Config: c, ConfigKey: configKey, DB: db, Seal: key, Build: b.build}, b, db
}

// With nothing set, the platform config applies with its key; settings saved
// apply to the next call, with the key pasted; a reset goes back.
func TestSettingsOverrideTheConfigAndResetFallsBack(t *testing.T) {
	ctx := context.Background()
	l, b, _ := newLive(t, helm())
	first, err := l.Backend(ctx)
	if err != nil || first.Model != "helm/model" {
		t.Fatalf("backend %+v, %v", first, err)
	}
	if c := b.last(); c.Provider != "openai" || c.BaseURL != "https://helm.example.com/v1" || c.APIKey != configKey || c.HTTPClient != nil {
		t.Fatalf("config build %+v", c)
	}
	// A saved address is spoken to as an OpenAI-compatible server.
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.com", Model: "ui/model", APIKey: uiKey}); err != nil {
		t.Fatal(err)
	}
	second, err := l.Backend(ctx)
	if err != nil || second.Model != "ui/model" || second.Rev == first.Rev {
		t.Fatalf("after save %+v, %v", second, err)
	}
	if c := b.last(); c.Provider != "openai" || c.BaseURL != "https://llm.example.com" || c.APIKey != uiKey || c.HTTPClient == nil {
		t.Fatalf("settings build %+v", c)
	}
	// Unchanged settings build nothing new.
	n := len(b.cfgs)
	if again, _ := l.Backend(ctx); again.Rev != second.Rev || len(b.cfgs) != n {
		t.Fatalf("rebuilt without a change: %d builds", len(b.cfgs))
	}
	if err := l.Reset(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if back, _ := l.Backend(ctx); back.Model != "helm/model" || b.last().APIKey != configKey {
		t.Fatalf("after reset %+v, key %q", back, b.last().APIKey)
	}
}

// The key is stored sealed, shown as its last four characters, kept when
// other fields change, and removed on request.
func TestKeyIsSealedKeptAndRemoved(t *testing.T) {
	ctx := context.Background()
	l, b, db := newLive(t, helm())
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.com/v1", Model: "m1", APIKey: uiKey}); err != nil {
		t.Fatal(err)
	}
	row, err := db.AISettings().Get(ctx)
	if err != nil || len(row.KeySealed) == 0 || bytes.Contains(row.KeySealed, []byte(uiKey)) || row.KeyLast4 != "9876" {
		t.Fatalf("stored %+v, %v", row, err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.com/v1", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != uiKey || b.last().Model != "m2" {
		t.Fatalf("key not kept: %+v %v", b.last(), err)
	}
	v, err := l.View(ctx)
	if err != nil || v.KeyLast4 != "9876" || !v.KeyStored || v.KeyFrom != aisettings.KeyFromSettings || v.Model != "m2" || !v.Overridden {
		t.Fatalf("view %+v, %v", v, err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.com/v1", Model: "m2", RemoveKey: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != "" {
		t.Fatalf("key not removed: %q %v", b.last().APIKey, err)
	}
	if v, _ := l.View(ctx); v.KeyStored || v.KeyLast4 != "" || v.KeyFrom != aisettings.KeyFromNone {
		t.Fatalf("view after removal %+v", v)
	}
}

// The stored key goes only to the server it was saved for. A platform admin
// who could move the address and keep the key would have it sent to a
// server of theirs, and read it there.
func TestStoredKeyStaysWithTheServerItWasSavedFor(t *testing.T) {
	ctx := context.Background()
	l, b, _ := newLive(t, helm())
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.com/v1", Model: "m1", APIKey: uiKey}); err != nil {
		t.Fatal(err)
	}
	for _, elsewhere := range []string{"https://llm.example.net/v1", "https://llm.example.com:8443/v1", ""} {
		err := l.Save(ctx, admin, aisettings.Input{BaseURL: elsewhere, Model: "m1"})
		if fe := (*aisettings.FieldError)(nil); !errors.As(err, &fe) || fe.Field != "apiKey" || fe.Code != reasons.MsgKeyForNewAddress {
			t.Fatalf("%q without the key: %v", elsewhere, err)
		}
	}
	if v, err := l.View(ctx); err != nil || v.BaseURL != "https://llm.example.com/v1" {
		t.Fatalf("a refused save was stored: %+v, %v", v, err)
	}
	// Another path on the same server keeps the key.
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://LLM.example.com:443/v2", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != uiKey {
		t.Fatalf("key not kept on the same server: %+v %v", b.last(), err)
	}
	// Elsewhere with its own key, or with the stored key removed.
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.net/v1", Model: "m1", RemoveKey: true}); err != nil {
		t.Fatalf("moving without any key: %v", err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != "" {
		t.Fatalf("after moving with the key removed: %+v %v", b.last(), err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://llm.example.org/v1", Model: "m1"}); err != nil {
		t.Fatalf("moving with no key stored: %v", err)
	}
}

// The config's key goes only to the config's provider and address: with
// another address and no key pasted, no key is sent.
func TestConfigKeyStaysWithTheConfigsEndpoint(t *testing.T) {
	ctx := context.Background()
	l, b, _ := newLive(t, helm())
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://helm.example.com/v1", Model: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != configKey {
		t.Fatalf("same endpoint: key %q, %v", b.last().APIKey, err)
	}
	if v, _ := l.View(ctx); v.KeyFrom != aisettings.KeyFromConfig {
		t.Fatalf("key from %q", v.KeyFrom)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://elsewhere.example.com/v1", Model: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != "" {
		t.Fatalf("another endpoint got key %q, %v", b.last().APIKey, err)
	}
}

// With the config on a provider's own API, the config's key goes to that
// provider's other addresses (such as Anthropic's OpenAI-compatible one),
// and still to no other server.
func TestConfigKeyFollowsTheConfigsServer(t *testing.T) {
	ctx := context.Background()
	c := helm()
	c.Provider, c.BaseURL = "anthropic", ""
	l, b, _ := newLive(t, c)
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://api.anthropic.com/v1/", Model: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != configKey || b.last().Provider != "openai" {
		t.Fatalf("same server: %+v, %v", b.last(), err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://api.anthropic.com.example.com/v1", Model: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Backend(ctx); err != nil || b.last().APIKey != "" {
		t.Fatalf("another server got key %q, %v", b.last().APIKey, err)
	}
}

func TestSaveRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	l, _, db := newLive(t, helm())
	ok := aisettings.Input{BaseURL: "https://llm.example.com/v1", Model: "m", APIKey: uiKey}
	for name, tc := range map[string]struct {
		edit  func(*aisettings.Input)
		field string
		code  reasons.MessageCode
	}{
		"plain http":         {func(i *aisettings.Input) { i.BaseURL = "http://llm.example.com/v1" }, "baseURL", reasons.MsgAISettingsBaseURL},
		"loopback over http": {func(i *aisettings.Input) { i.BaseURL = "http://127.0.0.1:8000/v1" }, "baseURL", reasons.MsgAISettingsBaseURL},
		"credentials in url": {func(i *aisettings.Input) { i.BaseURL = "https://u:p@llm.example.com/v1" }, "baseURL", reasons.MsgAISettingsBaseURL},
		"no host":            {func(i *aisettings.Input) { i.BaseURL = "https:///v1" }, "baseURL", reasons.MsgAISettingsBaseURL},
		"metadata ip":        {func(i *aisettings.Input) { i.BaseURL = "https://169.254.169.254/latest" }, "baseURL", reasons.MsgAISettingsBaseURLHost},
		"link-local v6":      {func(i *aisettings.Input) { i.BaseURL = "https://[fe80::1]/v1" }, "baseURL", reasons.MsgAISettingsBaseURLHost},
		"mapped metadata":    {func(i *aisettings.Input) { i.BaseURL = "https://[::ffff:169.254.169.254]/" }, "baseURL", reasons.MsgAISettingsBaseURLHost},
		"metadata name":      {func(i *aisettings.Input) { i.BaseURL = "https://Metadata.Google.Internal./v1" }, "baseURL", reasons.MsgAISettingsBaseURLHost},
		"empty model":        {func(i *aisettings.Input) { i.Model = "" }, "model", reasons.MsgAISettingsModel},
		"padded model":       {func(i *aisettings.Input) { i.Model = " m" }, "model", reasons.MsgAISettingsModel},
		"long model":         {func(i *aisettings.Input) { i.Model = strings.Repeat("m", 201) }, "model", reasons.MsgAISettingsModel},
		"key too long":       {func(i *aisettings.Input) { i.APIKey = strings.Repeat("k", aisettings.MaxKeyBytes+1) }, "apiKey", reasons.MsgAISettingsKey},
		"key with newline":   {func(i *aisettings.Input) { i.APIKey = "sk-a\nb" }, "apiKey", reasons.MsgAISettingsKey},
		"key and remove":     {func(i *aisettings.Input) { i.RemoveKey = true }, "apiKey", reasons.MsgAISettingsKeyOrRemove},
	} {
		in := ok
		tc.edit(&in)
		err := l.Save(ctx, admin, in)
		if fe := (*aisettings.FieldError)(nil); !errors.As(err, &fe) || fe.Field != tc.field || fe.Code != tc.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := db.AISettings().Get(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused save was stored: %v", err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{Model: "m"}); err != nil {
		t.Fatalf("an empty address is the provider's own: %v", err)
	}
}

// The coding agents' endpoint follows the settings: off for a provider that
// is not OpenAI-compatible, on with the settings' model and key otherwise.
// The controller reads the same model without the key.
func TestAgentEndpointFollowsTheSettings(t *testing.T) {
	ctx := context.Background()
	c := helm()
	c.Provider = "anthropic"
	l, _, db := newLive(t, c)
	agentModel := aisettings.AgentModelOf(db, c)
	if _, ok := l.Upstream(ctx); ok || l.AgentModel(ctx) != "" {
		t.Fatal("an anthropic config has no agent endpoint")
	}
	if m, err := agentModel(ctx); err != nil || m != "" {
		t.Fatalf("controller sees %q, %v", m, err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://router.example.com/api/v1", Model: "ui/agent", APIKey: uiKey}); err != nil {
		t.Fatal(err)
	}
	up, ok := l.Upstream(ctx)
	if !ok || up.BaseURL != "https://router.example.com/api/v1" || up.APIKey != uiKey || up.Model != "ui/agent" || len(up.More) != 1 || up.Client == nil {
		t.Fatalf("upstream %+v, %v", up, ok)
	}
	if l.AgentModel(ctx) != "ui/agent" {
		t.Fatalf("agent model %q", l.AgentModel(ctx))
	}
	if m, err := agentModel(ctx); err != nil || m != "ui/agent" {
		t.Fatalf("controller sees %q, %v", m, err)
	}
	// The endpoint's client never connects to a link-local address, whatever
	// a name resolves to.
	_, err := up.Client.Get("https://169.254.169.254/latest/meta-data/")
	if !errors.Is(err, httpx.ErrBlockedAddress) {
		t.Fatalf("link-local connect: %v", err)
	}
}

// The view lists the coding agents' models in force, the default first,
// and those of them that take images: the chart's lists, which settings
// saved here do not change, around the model in force.
func TestViewListsTheAgentModels(t *testing.T) {
	ctx := context.Background()
	c := helm()
	c.Agent.ImageModels = []string{"helm/model", "ui/agent", "not/allowed"}
	l, _, _ := newLive(t, c)
	v, err := l.View(ctx)
	if err != nil || !slices.Equal(v.AgentModels, []string{"helm/model", "helm/extra"}) || !slices.Equal(v.ImageModels, []string{"helm/model"}) {
		t.Fatalf("view %+v, %v", v, err)
	}
	if err := l.Save(ctx, admin, aisettings.Input{BaseURL: "https://helm.example.com/v1", Model: "ui/agent"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := l.View(ctx); !slices.Equal(v.AgentModels, []string{"ui/agent", "helm/extra"}) || !slices.Equal(v.ImageModels, []string{"ui/agent"}) {
		t.Fatalf("after save %+v", v)
	}
	// No agent model, no list.
	c.Provider = "anthropic"
	off, _, _ := newLive(t, c)
	if v, _ := off.View(ctx); v.AgentModels != nil || v.ImageModels != nil {
		t.Fatalf("anthropic %+v", v)
	}
}

// Every change calls Changed, so the gateway can run the new provider's
// self-test.
func TestChangesAreAnnounced(t *testing.T) {
	ctx := context.Background()
	l, _, _ := newLive(t, helm())
	n := 0
	l.Changed = func() { n++ }
	if err := l.Save(ctx, admin, aisettings.Input{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Reset(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("changed %d times", n)
	}
}

// Calls and saves may run at once (go test -race).
func TestConcurrentCallsAndSaves(t *testing.T) {
	ctx := context.Background()
	l, _, _ := newLive(t, helm())
	var wg sync.WaitGroup
	deadline := time.Now().Add(300 * time.Millisecond)
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				if i == 0 {
					_ = l.Save(ctx, admin, aisettings.Input{Model: "m"})
					continue
				}
				if _, err := l.Backend(ctx); err != nil {
					t.Error(err)
					return
				}
				l.Upstream(ctx)
			}
		}()
	}
	wg.Wait()
}

// A model call carries the agent's W3C trace context (traceparent,
// tracestate) as a client span of the agent's request, and nothing else the
// agent sent: never its token, cookies, baggage or other headers. Streaming
// is unchanged.
//
// The server side is otelhttp.NewHandler with the same propagators as
// telemetry.Handler (TraceContext and Baggage) and the subtest's own tracer
// provider, not telemetry.Handler itself: that uses the global provider, and
// the first otel.SetTracerProvider permanently sets the default global's
// delegate, so restoring it would not undo a subtest's provider. The model
// call's transport takes the provider from the server span in the request
// context.
func TestAgentCallCarriesOnlyTraceContext(t *testing.T) {
	const (
		traceID   = "4bf92f3577b34da6a3ce929d0eaf4736"
		spanID    = "00f067aa0ba902b7"
		zeroTrace = "00000000000000000000000000000000"
		stream    = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
		plainBody = `{"choices":[{"message":{"content":"hi"}}]}`
	)
	// What the provider must get as trace context.
	const (
		none      = iota // no traceparent, no tracestate
		continued        // the agent's trace, a new span id, its tracestate
		same             // the agent's traceparent and tracestate unchanged
		fresh            // a new trace of the gateway's own, no tracestate
	)
	sampled := map[string]string{"traceparent": "00-" + traceID + "-" + spanID + "-01", "tracestate": "vendor=x"}
	malformed := map[string]string{"traceparent": "ff-zzz"}
	cases := []struct {
		name     string
		incoming map[string]string
		stream   bool
		recorder bool
		want     int
	}{
		{name: "sampled trace", incoming: sampled, recorder: true, want: continued},
		{name: "streamed", incoming: sampled, stream: true, recorder: true, want: continued},
		{name: "no incoming trace, no tracer", want: none},
		{name: "malformed incoming traceparent", incoming: malformed, want: none},
		{name: "telemetry off, valid incoming trace", incoming: sampled, want: same},
		{name: "telemetry on, malformed incoming traceparent", incoming: malformed, recorder: true, want: fresh},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			var tp trace.TracerProvider = noop.NewTracerProvider()
			if tc.recorder {
				sdk := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
				t.Cleanup(func() { _ = sdk.Shutdown(context.Background()) })
				tp = sdk
			}

			var (
				mu   sync.Mutex
				seen []http.Header
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Clone())
				mu.Unlock()
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, stream)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, plainBody)
			}))
			t.Cleanup(srv.Close)

			c := helm()
			c.BaseURL = srv.URL
			live, _, _ := newLive(t, c)
			p := &agentproxy.Proxy{
				Upstream:        live.Upstream,
				Caller:          func(context.Context) (string, bool) { return "p", true },
				MaxRequestBytes: 1 << 20,
			}
			mux := http.NewServeMux()
			p.Register(mux)
			h := otelhttp.NewHandler(mux, "javo",
				otelhttp.WithTracerProvider(tp),
				otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})))

			body := `{"model":"helm/model","messages":[{"role":"user","content":"hi"}]}`
			if tc.stream {
				body = `{"model":"helm/model","stream":true,"messages":[{"role":"user","content":"hi"}]}`
			}
			req := httptest.NewRequest(http.MethodPost, agentproxy.Route+"/chat/completions", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer agent-token")
			req.Header.Set("Cookie", "s=1")
			req.Header.Set("baggage", "user=alice")
			req.Header.Set("X-Custom", "1")
			for k, v := range tc.incoming {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			want := plainBody
			if tc.stream {
				want = stream
			}
			if got := w.Body.String(); got != want {
				t.Fatalf("answer %q, want %q", got, want)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 1 {
				t.Fatalf("provider saw %d requests", len(seen))
			}
			got := seen[0]

			names := map[string]bool{}
			for k := range got {
				switch k := strings.ToLower(k); k {
				case "user-agent", "accept-encoding", "content-length":
				default:
					names[k] = true
				}
			}
			wantNames := map[string]bool{"content-type": true, "authorization": true}
			if tc.stream {
				wantNames["accept"] = true
			}
			if tc.want != none {
				wantNames["traceparent"] = true
			}
			if tc.want == continued || tc.want == same {
				wantNames["tracestate"] = true
			}
			if !maps.Equal(names, wantNames) {
				t.Fatalf("provider headers %v, want %v", slices.Sorted(maps.Keys(names)), slices.Sorted(maps.Keys(wantNames)))
			}
			if a := got.Get("Authorization"); a != "Bearer "+configKey {
				t.Fatalf("authorization %q, want the upstream key", a)
			}
			if tc.want == none {
				if tparent := got.Get("traceparent"); tparent != "" {
					t.Fatalf("traceparent %q sent without a trace", tparent)
				}
				return
			}
			if tc.want == continued || tc.want == same {
				if ts := got.Get("tracestate"); ts != "vendor=x" {
					t.Fatalf("tracestate %q", ts)
				}
			}
			if tc.want == same {
				if tparent := got.Get("traceparent"); tparent != sampled["traceparent"] {
					t.Fatalf("traceparent %q, want the agent's %q unchanged", tparent, sampled["traceparent"])
				}
				return
			}
			parts := strings.Split(got.Get("traceparent"), "-")
			if len(parts) != 4 {
				t.Fatalf("traceparent %q", got.Get("traceparent"))
			}
			var server, client []sdktrace.ReadOnlySpan
			for _, s := range rec.Ended() {
				switch s.SpanKind() {
				case trace.SpanKindServer:
					server = append(server, s)
				case trace.SpanKindClient:
					client = append(client, s)
				}
			}
			if len(server) != 1 || len(client) != 1 {
				t.Fatalf("%d server and %d client spans recorded, want one each", len(server), len(client))
			}
			if client[0].Parent().SpanID() != server[0].SpanContext().SpanID() {
				t.Fatalf("client span's parent %s is not the server span %s", client[0].Parent().SpanID(), server[0].SpanContext().SpanID())
			}
			if client[0].SpanContext().SpanID().String() != parts[2] {
				t.Fatalf("traceparent span %s is not the client span %s", parts[2], client[0].SpanContext().SpanID())
			}
			switch tc.want {
			case continued:
				if parts[1] != traceID || parts[2] == spanID {
					t.Fatalf("traceparent %q: want trace %s, a new span", got.Get("traceparent"), traceID)
				}
			case fresh:
				if parts[1] == zeroTrace || parts[1] != server[0].SpanContext().TraceID().String() {
					t.Fatalf("traceparent %q: want the server span's trace %s", got.Get("traceparent"), server[0].SpanContext().TraceID())
				}
			}
		})
	}
}

// In person mode (spec T7) a model call carries the person's token, the
// three usage tags of their credential and the W3C trace context, and
// nothing else: never the admin's key, the agent's token, cookies, baggage,
// or the tags and identity headers the agent sent itself.
// TestAgentCallCarriesOnlyTraceContext pins shared mode.
func TestPersonModeAgentCallCarriesOnlyThePersonsHeaders(t *testing.T) {
	const (
		traceID     = "4bf92f3577b34da6a3ce929d0eaf4736"
		spanID      = "00f067aa0ba902b7"
		personToken = "kc-person-PLACEHOLDER-2222"
		stream      = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
		plainBody   = `{"choices":[{"message":{"content":"hi"}}]}`
	)
	tags := map[string]string{"x-llm-usage-surface": "chat", "x-llm-usage-agent": "pi", "x-llm-usage-instance": "ns-alice/chat-1"}
	cases := []struct {
		name     string
		traced   bool // the agent sends a sampled trace and telemetry is on
		stream   bool
		noAgent  bool // the credential has no agent tag
		wantTags []string
	}{
		{name: "traced", traced: true, wantTags: []string{"x-llm-usage-surface", "x-llm-usage-agent", "x-llm-usage-instance"}},
		{name: "streamed", traced: true, stream: true, wantTags: []string{"x-llm-usage-surface", "x-llm-usage-agent", "x-llm-usage-instance"}},
		{name: "no trace", wantTags: []string{"x-llm-usage-surface", "x-llm-usage-agent", "x-llm-usage-instance"}},
		{name: "an empty tag is left out", noAgent: true, wantTags: []string{"x-llm-usage-surface", "x-llm-usage-instance"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tp trace.TracerProvider = noop.NewTracerProvider()
			if tc.traced {
				sdk := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(tracetest.NewSpanRecorder()))
				t.Cleanup(func() { _ = sdk.Shutdown(context.Background()) })
				tp = sdk
			}
			var (
				mu   sync.Mutex
				seen []http.Header
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Clone())
				mu.Unlock()
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, stream)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, plainBody)
			}))
			t.Cleanup(srv.Close)

			// The config still holds a key: person mode must not send it.
			c := helm()
			c.BaseURL = srv.URL
			live, _, _ := newLive(t, c)
			cred := provider.Credential{Bearer: personToken, Headers: maps.Clone(tags), Model: "helm/model", Models: []string{"helm/model"}}
			if tc.noAgent {
				delete(cred.Headers, "x-llm-usage-agent")
			}
			p := &agentproxy.Proxy{
				Upstream:        live.Upstream,
				Caller:          func(context.Context) (string, bool) { return "p", true },
				MaxRequestBytes: 1 << 20,
				Credentials:     func(context.Context) (provider.Credential, error) { return cred, nil },
			}
			mux := http.NewServeMux()
			p.Register(mux)
			h := otelhttp.NewHandler(mux, "javo",
				otelhttp.WithTracerProvider(tp),
				otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})))

			body := `{"model":"helm/model","messages":[{"role":"user","content":"hi"}]}`
			if tc.stream {
				body = `{"model":"helm/model","stream":true,"messages":[{"role":"user","content":"hi"}]}`
			}
			req := httptest.NewRequest(http.MethodPost, agentproxy.Route+"/chat/completions", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer agent-token")
			req.Header.Set("Cookie", "s=1")
			req.Header.Set("baggage", "user=alice")
			req.Header.Set("X-Custom", "1")
			req.Header.Set("x-llm-usage-surface", "platform")
			req.Header.Set("x-llm-usage-agent", "spoofed")
			req.Header.Set("x-auth-client", "spoofed")
			req.Header.Set("x-auth-audience", "spoofed")
			if tc.traced {
				req.Header.Set("traceparent", "00-"+traceID+"-"+spanID+"-01")
				req.Header.Set("tracestate", "vendor=x")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 1 {
				t.Fatalf("provider saw %d requests", len(seen))
			}
			got := seen[0]
			names := map[string]bool{}
			for k := range got {
				switch k := strings.ToLower(k); k {
				case "user-agent", "accept-encoding", "content-length":
				default:
					names[k] = true
				}
			}
			wantNames := map[string]bool{"content-type": true, "authorization": true}
			for _, n := range tc.wantTags {
				wantNames[n] = true
			}
			if tc.stream {
				wantNames["accept"] = true
			}
			if tc.traced {
				wantNames["traceparent"], wantNames["tracestate"] = true, true
			}
			if !maps.Equal(names, wantNames) {
				t.Fatalf("provider headers %v, want %v", slices.Sorted(maps.Keys(names)), slices.Sorted(maps.Keys(wantNames)))
			}
			if got.Get("Authorization") != "Bearer "+personToken {
				t.Fatal("authorization is not the person's token")
			}
			for _, n := range tc.wantTags {
				if got.Get(n) != tags[n] {
					t.Errorf("%s = %q, want the credential's %q", n, got.Get(n), tags[n])
				}
			}
			if tc.traced && !strings.Contains(got.Get("traceparent"), traceID) {
				t.Fatalf("traceparent %q does not continue the agent's trace", got.Get("traceparent"))
			}
		})
	}
}
