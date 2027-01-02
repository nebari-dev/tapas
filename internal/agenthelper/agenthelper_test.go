package agenthelper

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// seen is what an upstream test server got.
type seen struct {
	method, path, auth, cookie string
	body                       string
}

func upstream(t *testing.T, got *seen) *url.URL {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = seen{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Cookie"), string(b)}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u
}

func do(t *testing.T, h http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7690"+target, strings.NewReader(`{"a":1}`))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// An API call reaches the gateway with the app's token, whatever the client
// sent as its own credentials.
func TestAPICallsGetTheTokenInsteadOfTheClients(t *testing.T) {
	var got seen
	h := Handler(Config{API: upstream(t, &got), Token: "app-token", Log: quiet()})
	rec := do(t, h, "POST", "/api/workspaces", map[string]string{"Authorization": "Bearer stolen", "Cookie": "s=1"})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got.method != "POST" || got.path != "/api/workspaces" || got.auth != "Bearer app-token" || got.cookie != "" || got.body != `{"a":1}` {
		t.Fatalf("upstream got %+v", got)
	}
}

// MCP calls reach the gateway's /mcp with the app's token, so the agent
// gets its owner's connectors without holding the token.
func TestMCPCallsGetTheToken(t *testing.T) {
	var got seen
	h := Handler(Config{API: upstream(t, &got), Token: "app-token", Log: quiet()})
	rec := do(t, h, "POST", "/mcp", map[string]string{"Authorization": "Bearer stolen"})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got.method != "POST" || got.path != "/mcp" || got.auth != "Bearer app-token" || got.body != `{"a":1}` {
		t.Fatalf("upstream got %+v", got)
	}
	for _, p := range []string{"/mcpx", "/mcp/../api/me", "/mcp/x"} {
		got = seen{}
		if rec := do(t, h, "POST", p, nil); rec.Code != http.StatusNotFound || got.path != "" {
			t.Errorf("%s: status %d, upstream got %+v", p, rec.Code, got)
		}
	}
}

// Model calls go to the model's base URL with the model key; the base's
// own path is kept.
func TestModelCallsGetTheModelKey(t *testing.T) {
	var api, model seen
	m := upstream(t, &model)
	m.Path = "/api/ai/openai/v1"
	h := Handler(Config{API: upstream(t, &api), Token: "app-token", Model: m, ModelKey: "model-key", Log: quiet()})
	rec := do(t, h, "POST", ModelPrefix+"/chat/completions", map[string]string{"Authorization": "Bearer javo-agent-helper"})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if model.path != "/api/ai/openai/v1/chat/completions" || model.auth != "Bearer model-key" {
		t.Fatalf("model upstream got %+v", model)
	}
	if api.path != "" {
		t.Fatalf("the API got %+v", api)
	}
}

// Nothing but the API and the model goes out: no other path, no path that
// climbs out of /api/, no other host, and no model route without a model.
func TestOtherRequestsAreRefused(t *testing.T) {
	var got seen
	h := Handler(Config{API: upstream(t, &got), Token: "app-token", Log: quiet()})
	for _, target := range []string{
		"/", "/metrics", "/apix", "/api/../admin", "/api/%2e%2e/admin", "/api/x/../../admin",
		ModelPrefix + "/chat/completions",
	} {
		rec := do(t, h, "GET", target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", target, rec.Code)
		}
	}
	if got.path != "" {
		t.Fatalf("upstream got %+v", got)
	}
}

// A request naming another host reaches nothing, the named host included.
func TestAnotherHostIsRefused(t *testing.T) {
	var got seen
	api := upstream(t, &got)
	h := Handler(Config{API: api, Token: "app-token", Log: quiet()})
	req := httptest.NewRequest("GET", "http://127.0.0.1:7690/api/me", nil)
	req.Host = "evil.example.net"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || got.path != "" {
		t.Fatalf("status %d, upstream %+v", rec.Code, got)
	}
}

// The log names the method and the path, never a credential or a body.
func TestTheLogHoldsNoSecret(t *testing.T) {
	var got seen
	var buf bytes.Buffer
	h := Handler(Config{API: upstream(t, &got), Token: "app-token-text", Log: slog.New(slog.NewTextHandler(&buf, nil))})
	do(t, h, "POST", "/api/me", map[string]string{"Authorization": "Bearer client-secret"})
	out := buf.String()
	if !strings.Contains(out, "POST") || !strings.Contains(out, "/api/me") {
		t.Fatalf("log %q", out)
	}
	for _, s := range []string{"app-token-text", "client-secret", `"a":1`} {
		if strings.Contains(out, s) {
			t.Fatalf("log holds %q: %q", s, out)
		}
	}
}

// Run serves on a unix socket and on a local TCP address until ctx ends.
func TestRunServesOnTheSocketAndLocally(t *testing.T) {
	var got seen
	cfg := Config{API: upstream(t, &got), Token: "app-token", Log: quiet()}
	dir, err := os.MkdirTemp("", "ah") // short: a socket path is limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "api.sock")
	// A socket left by an earlier run does not stop a new one.
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, sock, addr) }()

	unix := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	for _, c := range []struct {
		client *http.Client
		url    string
	}{{unix, "http://socket/api/me"}, {http.DefaultClient, "http://" + addr + "/api/me"}} {
		var res *http.Response
		deadline := time.Now().Add(5 * time.Second)
		for {
			res, err = c.client.Get(c.url)
			if err == nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 || got.auth != "Bearer app-token" {
			t.Fatalf("%s: status %d, upstream %+v", c.url, res.StatusCode, got)
		}
	}
	if err := Ready(sock); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := Ready(sock); err == nil {
		t.Fatal("Ready after Run ended")
	}
}

// Without a token (an app with no API access) the API route is closed.
func TestNoTokenNoAPI(t *testing.T) {
	var got seen
	h := Handler(Config{API: upstream(t, &got), Log: quiet()})
	if rec := do(t, h, "GET", "/api/me", nil); rec.Code != http.StatusNotFound || got.path != "" {
		t.Fatalf("status %d, upstream %+v", rec.Code, got)
	}
}

// The helper's container gives it the gateway (its address inside the
// cluster first), the token and the model by variables.
func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"JAVO_URL": "https://javo.example.com", "JAVO_API_URL": "http://gateway.javo:8080", "JAVO_TOKEN": "tok",
		"JAVO_AGENT_BASE_URL": "https://llm.example.com/v1", "JAVO_AGENT_KEY": "key",
	}
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.API.String() != "http://gateway.javo:8080" || c.Token != "tok" || c.Model.String() != "https://llm.example.com/v1" || c.ModelKey != "key" {
		t.Fatalf("%+v", c)
	}
	delete(env, "JAVO_API_URL")
	delete(env, "JAVO_AGENT_BASE_URL")
	if c, err = ConfigFromEnv(func(k string) string { return env[k] }); err != nil || c.API.String() != "https://javo.example.com" || c.Model != nil {
		t.Fatalf("%+v, %v", c, err)
	}
	env["JAVO_URL"] = "not a url"
	if _, err := ConfigFromEnv(func(k string) string { return env[k] }); err == nil {
		t.Fatal("a bad URL is taken")
	}
}

// The gateway may answer an MCP call with an event stream: each event
// reaches the agent as it comes, not when the stream ends.
func TestMCPStreamsEvents(t *testing.T) {
	release := make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"first\":true}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(gw.Close)
	t.Cleanup(func() { close(release) })
	api, _ := url.Parse(gw.URL)
	helper := httptest.NewServer(Handler(Config{API: api, Token: "app-token", Log: quiet()}))
	t.Cleanup(helper.Close)

	// A helper that buffered would send not even the headers until the
	// stream ends, so the whole request runs under the deadline.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	lines := make(chan string, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST", helper.URL+MCPPath, strings.NewReader(`{}`))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			lines <- "error: " + err.Error()
			return
		}
		defer res.Body.Close()
		b := make([]byte, 256)
		n, _ := res.Body.Read(b)
		lines <- string(b[:n])
	}()
	select {
	case got := <-lines:
		if !strings.Contains(got, `data: {"first":true}`) {
			t.Fatalf("first read %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first event did not arrive before the stream ended")
	}
}

// The helper no longer serves a Frames route: Frames is one of the
// connectors on MCPPath. Every path under /frames is refused.
func TestThereIsNoFramesRoute(t *testing.T) {
	h := Handler(Config{API: &url.URL{Scheme: "http", Host: "gateway.invalid"}, Token: "app-token", Log: quiet()})
	for _, p := range []string{"/frames", "/frames/mcp", "/frames/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "http://127.0.0.1:7690"+p, strings.NewReader(`{}`)))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, w.Code)
		}
	}
}

// A job's helper names its run on /mcp and on the run's own API routes
// (RunRoute) and nothing else does: whatever run headers the client sends,
// in any case and however often, never reach the upstream. With Run set,
// those routes carry exactly the helper's own values; every other route,
// and they without Run, carry neither header.
func TestOnlyTheHelperNamesTheRun(t *testing.T) {
	var hdr http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	up, _ := url.Parse(srv.URL)
	model := *up
	model.Path = "/v1"

	// The client's attempts: canonical, lower and upper case keys (as a
	// handler may see them when built in-process), and repeated values.
	dashes := http.Header{
		"Tapas-Run":         {"client-run", "client-run-2"},
		"tapas-run":         {"client-run-3"},
		"TAPAS-RUN-ATTEMPT": {"client-pod"},
		"Tapas-Run-Attempt": {"client-pod-2", "client-pod-3"},
	}
	// The same names with "_" for "-", which a proxy in front of the
	// gateway may read as the dashed name.
	underscores := http.Header{
		"Tapas_Run":         {"client-run"},
		"tapas_run":         {"client-run-2"},
		"TAPAS_RUN_ATTEMPT": {"client-pod"},
		"Tapas-Run_Attempt": {"client-pod-2"},
		"Tapas_Run-Attempt": {"client-pod-3"},
	}
	tests := []struct {
		name        string
		client      http.Header
		run         string
		path        string
		wantRun     []string
		wantAttempt []string
	}{
		{"mcp with a run", dashes, "run-1", MCPPath, []string{"run-1"}, []string{"job-pod-abc"}},
		{"mcp without a run", dashes, "", MCPPath, nil, nil},
		{"api with a run", dashes, "run-1", "/api/me", nil, nil},
		{"api without a run", dashes, "", "/api/me", nil, nil},
		{"the run route with a run", dashes, "run-1", RunRoute, []string{"run-1"}, []string{"job-pod-abc"}},
		{"under the run route with a run", dashes, "run-1", RunRoute + "/questions", []string{"run-1"}, []string{"job-pod-abc"}},
		{"under the run route without a run", dashes, "", RunRoute + "/questions", nil, nil},
		{"a route that only looks like the run route", dashes, "run-1", RunRoute + "s", nil, nil},
		{"model with a run", dashes, "run-1", ModelPrefix + "/chat/completions", nil, nil},
		{"model without a run", dashes, "", ModelPrefix + "/chat/completions", nil, nil},
		{"mcp with a run, underscores", underscores, "run-1", MCPPath, []string{"run-1"}, []string{"job-pod-abc"}},
		{"mcp without a run, underscores", underscores, "", MCPPath, nil, nil},
		{"api with a run, underscores", underscores, "run-1", "/api/me", nil, nil},
		{"model with a run, underscores", underscores, "run-1", ModelPrefix + "/chat/completions", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hdr = nil
			h := Handler(Config{
				API: up, Token: "app-token", Model: &model, ModelKey: "model-key",
				Run: tt.run, Attempt: "job-pod-abc", Log: quiet(),
			})
			req := httptest.NewRequest("POST", "http://127.0.0.1:7690"+tt.path, strings.NewReader(`{}`))
			for k, v := range tt.client {
				req.Header[k] = append([]string(nil), v...)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 200 || hdr == nil {
				t.Fatalf("status %d, upstream reached: %v", rec.Code, hdr != nil)
			}
			if got := hdr.Values(RunHeader); !slices.Equal(got, tt.wantRun) {
				t.Errorf("%s = %q, want %q", RunHeader, got, tt.wantRun)
			}
			if got := hdr.Values(AttemptHeader); !slices.Equal(got, tt.wantAttempt) {
				t.Errorf("%s = %q, want %q", AttemptHeader, got, tt.wantAttempt)
			}
			// No other spelling of either name reaches the upstream.
			for k, v := range hdr {
				if k == RunHeader || k == AttemptHeader {
					continue
				}
				n := strings.ReplaceAll(k, "_", "-")
				if strings.EqualFold(n, RunHeader) || strings.EqualFold(n, AttemptHeader) {
					t.Errorf("upstream got %q: %q", k, v)
				}
			}
		})
	}
}

// The helper's run headers are the names the gateway reads on /mcp.
func TestRunHeaderNames(t *testing.T) {
	tests := []struct{ got, want string }{
		{RunHeader, "Tapas-Run"},
		{AttemptHeader, "Tapas-Run-Attempt"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("header %q, want %q", tt.got, tt.want)
		}
	}
}

// A request for an app of the owner's keeps the app's cookies and the path
// as it was written; the credential is still the helper's.
func TestRequestsForAnAppKeepItsCookiesAndPath(t *testing.T) {
	var got seen
	var raw string
	api := upstream(t, &got)
	h := Handler(Config{API: api, Token: "app-token", Log: quiet()})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { raw = r.URL.EscapedPath() }))
	defer srv.Close()
	if rec := do(t, h, "POST", "/api/open/videos/upload", map[string]string{"Authorization": "Bearer stolen", "Cookie": "csrf=1"}); rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if got.path != "/api/open/videos/upload" || got.auth != "Bearer app-token" || got.cookie != "csrf=1" {
		t.Fatalf("upstream got %+v", got)
	}
	u, _ := url.Parse(srv.URL)
	do(t, Handler(Config{API: u, Token: "app-token", Log: quiet()}), "GET", "/api/open/videos/a%2Fb%20c", nil)
	if raw != "/api/open/videos/a%2Fb%20c" {
		t.Errorf("upstream was asked for %q", raw)
	}
	for _, p := range []string{"/api/open/videos/../../me", "/api/open/videos/%2e%2e/x", "/api/open/videos/a%2F..%2Fb", "/api%2Fopen/videos/x"} {
		got = seen{}
		if rec := do(t, h, "GET", p, nil); rec.Code != http.StatusNotFound || got.path != "" {
			t.Errorf("%s: status %d, upstream got %+v", p, rec.Code, got)
		}
	}
}

// A page in the person's browser cannot use the helper: neither from
// another site nor by a name of its own that leads to this address.
func TestTheHelperRefusesOtherSites(t *testing.T) {
	var got seen
	base, sock := serve(t, upstream(t, &got))
	port := base[strings.LastIndex(base, ":")+1:]
	onSocket := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("unix", sock)
	}}}
	for name, c := range map[string]struct {
		socket bool
		host   string
		header map[string]string
		ok     bool
	}{
		"plain":                           {ok: true},
		"localhost":                       {host: "localhost:" + port, ok: true},
		"IPv6":                            {host: "[::1]:" + port, ok: true},
		"its own origin":                  {header: map[string]string{"Origin": "http://127.0.0.1:" + port, "Sec-Fetch-Site": "same-origin"}, ok: true},
		"opened by the person":            {header: map[string]string{"Sec-Fetch-Site": "none"}, ok: true},
		"another origin":                  {header: map[string]string{"Origin": "https://evil.example.org"}},
		"another port of this machine":    {header: map[string]string{"Origin": "http://127.0.0.1:3000"}},
		"no origin of its own":            {header: map[string]string{"Origin": "null"}},
		"an image or link elsewhere":      {header: map[string]string{"Sec-Fetch-Site": "cross-site"}},
		"a page on another port":          {header: map[string]string{"Sec-Fetch-Site": "same-site"}},
		"a name leading here":             {host: "evil.example.org:" + port},
		"a name leading here, own origin": {host: "evil.example.org:" + port, header: map[string]string{"Origin": "http://evil.example.org:" + port}},
		"another port":                    {host: "127.0.0.1:1"},
		"no port":                         {host: "localhost"},
		"javo-api on the socket":          {socket: true, host: "javo-agent-helper", ok: true},
		"curl on the socket":              {socket: true, host: "localhost", ok: true},
		"another origin on the socket":    {socket: true, host: "localhost", header: map[string]string{"Origin": "https://evil.example.org"}},
	} {
		got = seen{}
		r, _ := http.NewRequest("GET", base+"/api/me", nil)
		r.Host = c.host
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		client := http.DefaultClient
		if c.socket {
			client = onSocket
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if c.ok != (res.StatusCode == http.StatusOK) || c.ok != (got.path != "") || !c.ok && res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d, upstream got %q", name, res.StatusCode, got.path)
		}
	}
}

// Node's own fetch, which the agents' MCP and model clients use, is let in.
func TestNodesFetchReachesTheHelper(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	var got seen
	base, _ := serve(t, upstream(t, &got))
	out, err := exec.Command(node, "--input-type=module", "-e", `const u = process.argv[1]
const post = await fetch(u, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' })
const get = await fetch(u, { headers: { Accept: 'text/event-stream' } })
console.log(post.status, get.status)`, base+MCPPath).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "200 200" {
		t.Errorf("%v: %s", err, out)
	}
}

// serve runs a helper in front of api; base is its local address.
func serve(t *testing.T, api *url.URL) (base, sock string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ah")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	sock = filepath.Join(dir, "api.sock")
	go func() { _ = Run(t.Context(), Config{API: api, Token: "app-token", Log: quiet()}, sock, addr) }()
	for deadline := time.Now().Add(5 * time.Second); Ready(sock) != nil; {
		if time.Now().After(deadline) {
			t.Fatal("the helper did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "http://" + addr, sock
}
