package agentproxy_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/modelerr"
)

// fakeUsage keeps each run's model use as the store would.
type fakeUsage struct {
	mu                      sync.Mutex
	requests, tokIn, tokOut map[string]int64
}

func newFakeUsage() *fakeUsage {
	return &fakeUsage{requests: map[string]int64{}, tokIn: map[string]int64{}, tokOut: map[string]int64{}}
}

func (f *fakeUsage) Used(_ context.Context, run string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokIn[run] + f.tokOut[run], nil
}

func (f *fakeUsage) Add(_ context.Context, run string, in, out int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests[run]++
	f.tokIn[run] += in
	f.tokOut[run] += out
	return nil
}

// runProxy is the proxy as a job's run calls it: run r1, capped at maxTokens.
func runProxy(base string, usage *fakeUsage, maxTokens int64, mem agentproxy.Memory, model bool) http.Handler {
	up := agentproxy.Upstream{BaseURL: base, APIKey: adminKey, Model: "admin/model"}
	p := &agentproxy.Proxy{
		Upstream:        func(context.Context) (agentproxy.Upstream, bool) { return up, model },
		MaxRequestBytes: 1 << 20,
		Caller: func(*http.Request) (agentproxy.Caller, bool) {
			return agentproxy.Caller{Person: "alice", Run: &agentproxy.Run{ID: "r1", MaxTokens: maxTokens}}, true
		},
		Usage:  usage,
		Memory: mem,
	}
	mux := http.NewServeMux()
	p.Register(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		agentproxy.WaitLearning(p)
	})
}

// errorCode is the code of an OpenAI-shaped error body.
func errorCode(t *testing.T, body string) string {
	t.Helper()
	var v struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not an error body: %s", body)
	}
	return v.Error.Code
}

// A run's tokens, input and output, are summed from a plain and a streamed
// answer; a request whose answer reports no usage still counts.
func TestAJobRunsUsageIsSummed(t *testing.T) {
	u := newUpstream(t)
	usage := newFakeUsage()
	h := runProxy(u.URL+"/v1", usage, 200000, nil, true)
	if w := post(h, `{"messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusOK {
		t.Fatalf("plain: %d %s", w.Code, w.Body)
	}
	if w := post(h, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusOK {
		t.Fatalf("streamed: %d %s", w.Code, w.Body)
	}
	bare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(bare.Close)
	if w := post(runProxy(bare.URL, usage, 200000, nil, true), `{"messages":[]}`); w.Code != http.StatusOK {
		t.Fatalf("no usage: %d %s", w.Code, w.Body)
	}
	if usage.requests["r1"] != 3 || usage.tokIn["r1"] != 220 || usage.tokOut["r1"] != 50 {
		t.Fatalf("usage = %d requests, %d in, %d out; want 3, 220, 50", usage.requests["r1"], usage.tokIn["r1"], usage.tokOut["r1"])
	}
}

// A run that has used its cap is refused with the token cap error, and
// nothing is sent; one below it may ask for at most what is left.
func TestAJobRunIsHeldToItsTokenCap(t *testing.T) {
	u := newUpstream(t)
	usage := newFakeUsage()
	usage.tokIn["r1"], usage.tokOut["r1"] = 900, 90
	h := runProxy(u.URL+"/v1", usage, 1000, nil, true)
	if w := post(h, `{"messages":[],"max_tokens":500}`); w.Code != http.StatusOK {
		t.Fatalf("below the cap: %d %s", w.Code, w.Body)
	}
	if got := u.body["max_tokens"]; got != float64(10) {
		t.Fatalf("max_tokens = %v, want the 10 left", got)
	}
	usage.tokIn["r1"], usage.tokOut["r1"] = 990, 5
	post(h, `{"messages":[],"max_completion_tokens":"700"}`)
	if got := u.body["max_completion_tokens"]; got != float64(5) {
		t.Fatalf("max_completion_tokens = %v, want the 5 left", got)
	}
	calls := u.calls
	usage.tokOut["r1"] = 10
	w := post(h, `{"messages":[]}`)
	if w.Code != modelerr.TokenCapStatus || errorCode(t, w.Body.String()) != modelerr.TokenCapCode {
		t.Fatalf("at the cap: %d %s", w.Code, w.Body)
	}
	if u.calls != calls {
		t.Fatal("a request at the cap was sent")
	}
}

// With no admin model a run gets the unavailable error, so it fails with
// the right reason.
func TestAJobRunWithoutAModelIsUnavailable(t *testing.T) {
	u := newUpstream(t)
	w := post(runProxy(u.URL+"/v1", newFakeUsage(), 1000, nil, false), `{"messages":[]}`)
	if w.Code != modelerr.UnavailableStatus || errorCode(t, w.Body.String()) != modelerr.UnavailableCode {
		t.Fatalf("no model: %d %s", w.Code, w.Body)
	}
	if u.calls != 0 {
		t.Fatal("a request was sent")
	}
}

// A run's request is neither given memories nor learned from.
func TestAJobRunGetsNoMemory(t *testing.T) {
	u := newUpstream(t)
	fake := &fakeMemory{}
	w := post(runProxy(u.URL+"/v1", newFakeUsage(), 200000, fake, true),
		`{"messages":[{"role":"user","content":"what are my focus areas this week?"}]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Hello") {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	if len(fake.seen()) != 0 || fake.others != 0 {
		t.Fatalf("memory used: %d searches, %d others", len(fake.seen()), fake.others)
	}
}
