package gateway_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/store"
)

// openRun has alice's agent answer the conversation c1 in the open.
func openRun(t *testing.T, f agentFixture) func() store.OpenRun {
	t.Helper()
	app := f.GetWorkspace(apitest.LocalAlice(), "pi")
	runs := f.Db.OpenRuns()
	if err := runs.Open(context.Background(), "c1", store.OpenRunApp(app.Namespace, app.ObjectName()), time.Now()); err != nil {
		t.Fatal(err)
	}
	return func() store.OpenRun {
		t.Helper()
		r, err := runs.Get(context.Background(), "c1")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
}

// What an agent needs to make, change and start apps leaves its run in the
// open. Anything else it asks the API for, also what nobody thought of,
// has turned the run private by the time it is answered.
func TestOnlyWorkOnAppsLeavesARunOpen(t *testing.T) {
	t.Parallel()
	for request, open := range map[string]bool{
		"GET /api/templates": true, "GET /api/sizes": true, "GET /api/environments": true, "GET /api/me": true,
		"GET /api/workspaces": true, "GET /api/workspaces/plain": true, "GET /api/workspaces/plain/logs?tail=5": true,
		"POST /api/workspaces/plain/restart": true, "POST /api/workspaces": true, "POST /api/plans": true, "GET /api/jobs": true,

		"GET /api/chat/conversations": false, "GET /api/memories": false, "GET /api/files?path=": false, "GET /api/plans": false,
		"GET /api/secret-names": false, "GET /api/home": false, "GET /api/workspaces/export": false, "GET /api/approval-requests": false,
		"GET /api/jobs/plainjob/runs/r-1/log": false, "GET /api/never-heard-of-it": false,
	} {
		t.Run(request, func(t *testing.T) {
			t.Parallel()
			f := newAgentFixture(t, true)
			run := openRun(t, f)
			method, path, _ := strings.Cut(request, " ")
			body := ""
			if method == http.MethodPost {
				body = "{}"
			}
			f.agent(method, path, body)
			if got := run(); got.Open(time.Now()) != open || !open && got.Needs == "" {
				t.Errorf("open %v (%q), want %v", got.Open(time.Now()), got.Needs, open)
			}
		})
	}
}

// The person's own requests, in the browser, say nothing of the agent.
func TestThePersonsOwnRequestsLeaveTheRunOpen(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t, true)
	run := openRun(t, f)
	f.Do("GET", "/api/files?path=", "", f.alice)
	if !run().Open(time.Now()) {
		t.Error("the run turned private")
	}
}

// An app that is about to use what the gateway cannot see says so first.
// What it says in its own words goes nowhere.
func TestAnAppSaysThatItUsesSomethingPrivate(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]struct {
		code  int
		needs string
	}{
		`{"what":"files"}`: {http.StatusNoContent, "your files"}, `{"what":"tools"}`: {http.StatusNoContent, "a tool of your own"},
		`{"what":"her salary is 10"}`: {http.StatusUnprocessableEntity, ""},
	} {
		f := newAgentFixture(t, true)
		run := openRun(t, f)
		wantCode(t, body, f.agent("POST", "/api/chat/private", body), want.code)
		if got := run(); got.Open(time.Now()) != (want.needs == "") || got.Needs != want.needs {
			t.Errorf("%s: %+v", body, got)
		}
	}
}

// While an agent answers in the open its model is not told what the person
// said in other chats; before and after, it is.
func TestAnOpenRunIsNotToldMemories(t *testing.T) {
	t.Parallel()
	var seen string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(up.Close)
	f := newAgentFixtureWith(t, true, apitest.Options{Memory: &searchSpy{}, AgentModel: &agentproxy.Proxy{
		Upstream: apitest.FixedUpstream(agentproxy.Upstream{BaseURL: up.URL, APIKey: "sk-admin", Model: "m"}), MaxRequestBytes: 1 << 20,
	}})
	told := func() bool {
		t.Helper()
		wantCode(t, "a model call", f.agent("POST", agentproxy.Route+"/chat/completions", `{"model":"m","messages":[{"role":"user","content":"which editor do I like"}]}`), http.StatusOK)
		return strings.Contains(seen, "note for ")
	}
	if !told() {
		t.Fatal("no memories to leave out")
	}
	run := openRun(t, f)
	if told() || !run().Open(time.Now()) {
		t.Errorf("told a memory in the open; run %+v", run())
	}
	f.agent("GET", "/api/memories", "")
	if !told() {
		t.Error("not told a memory in private")
	}
}
