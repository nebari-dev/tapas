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
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/modelerr"
)

// fakeUsage keeps each run's model use as the store would: tokens counted
// and tokens held for requests still going.
type fakeUsage struct {
	lock                              sync.Mutex
	requests, tokIn, tokOut, reserved map[string]int64
}

func newFakeUsage() *fakeUsage {
	return &fakeUsage{requests: map[string]int64{}, tokIn: map[string]int64{}, tokOut: map[string]int64{}, reserved: map[string]int64{}}
}

func (f *fakeUsage) Used(_ context.Context, run string) (int64, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	return f.tokIn[run] + f.tokOut[run] + f.reserved[run], nil
}

func (f *fakeUsage) Reserve(_ context.Context, run string, amount, max int64) (bool, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.tokIn[run]+f.tokOut[run]+f.reserved[run]+amount > max {
		return false, nil
	}
	f.reserved[run] += amount
	return true, nil
}

func (f *fakeUsage) Settle(_ context.Context, run string, amount, in, out int64) error {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.reserved[run] -= amount
	f.requests[run]++
	f.tokIn[run] += in
	f.tokOut[run] += out
	return nil
}

func (f *fakeUsage) total(run string) (requests, tokens, reserved int64) {
	f.lock.Lock()
	defer f.lock.Unlock()
	return f.requests[run], f.tokIn[run] + f.tokOut[run], f.reserved[run]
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
// answer; a request whose answer reports no usage is charged all it held:
// its estimated input and the most output it could ask for.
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
	if usage.requests["r1"] != 3 || usage.tokIn["r1"] != 220+1 || usage.tokOut["r1"] != 50+agentproxy.DefaultMaxOutput || usage.reserved["r1"] != 0 {
		t.Fatalf("usage = %d requests, %d in, %d out, %d held; want 3, 221, %d, 0", usage.requests["r1"], usage.tokIn["r1"], usage.tokOut["r1"], usage.reserved["r1"], 50+agentproxy.DefaultMaxOutput)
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
	// The input is estimated from every field: (2+2 + 3+2) / 3 = 3 tokens.
	if got := u.body["max_tokens"]; got != float64(7) {
		t.Fatalf("max_tokens = %v, want the 10 left less the input's 3", got)
	}
	usage.tokIn["r1"], usage.tokOut["r1"] = 990, 5
	post(h, `{"messages":[],"max_completion_tokens":"700"}`)
	if got := u.body["max_completion_tokens"]; got != float64(2) {
		t.Fatalf("max_completion_tokens = %v, want the 5 left less the input's 3", got)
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

// A streamed answer the caller cuts off before the provider reports its
// usage still costs the run: it is charged what was held for it, never
// nothing, so dropping streams cannot run past the cap.
func TestAStreamCutShortIsChargedWhatWasHeld(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		for range 50 {
			if _, err := io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"word \"}}]}\n\n"); err != nil {
				return
			}
			f.Flush()
			time.Sleep(10 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":100000,\"completion_tokens\":5000}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(up.Close)
	usage := newFakeUsage()
	s := httptest.NewServer(runProxy(up.URL, usage, 200000, nil, true))
	t.Cleanup(s.Close)
	resp, err := http.Post(s.URL+agentproxy.Route+"/chat/completions", "application/json",
		strings.NewReader(`{"stream":true,"max_tokens":1000,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 64)
	_, _ = resp.Body.Read(line)
	resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		requests, tokens, reserved := usage.total("r1")
		if requests == 1 {
			if tokens < 1000 || reserved != 0 {
				t.Fatalf("charged %d tokens with %d still held; want at least the 1000 asked for", tokens, reserved)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the cut request was never counted")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Requests sent at once share the run's cap: what each may use is held
// before it is sent, so they cannot all pass a check made before any of
// them was counted.
func TestRequestsAtOnceCannotPassTheCapTogether(t *testing.T) {
	u := newUpstream(t)
	usage := newFakeUsage()
	h := runProxy(u.URL+"/v1", usage, 1000, nil, true)
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := post(h, `{"messages":[{"role":"user","content":"hi"}]}`)
			mu.Lock()
			codes[w.Code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[http.StatusOK] != 1 || codes[modelerr.TokenCapStatus] != 19 {
		t.Fatalf("answers %v, want one sent and the rest refused at the cap", codes)
	}
}

// A request whose input alone is more than the run has left is refused
// before it is sent.
func TestAnInputLargerThanWhatIsLeftIsRefused(t *testing.T) {
	u := newUpstream(t)
	usage := newFakeUsage()
	h := runProxy(u.URL+"/v1", usage, 1000, nil, true)
	big := strings.Repeat("x", 6000)
	w := post(h, `{"messages":[{"role":"user","content":"`+big+`"}]}`)
	if w.Code != modelerr.TokenCapStatus || u.calls != 0 {
		t.Fatalf("a large input: %d %s, %d calls", w.Code, w.Body, u.calls)
	}
}

// cutAt posts body to h's server and hangs up after wait, before or while
// the answer comes; it returns once the run's request was counted.
func cutAt(t *testing.T, h http.Handler, usage *fakeUsage, body string, wait time.Duration) (tokens int64) {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+agentproxy.Route+"/chat/completions", strings.NewReader(body))
	if resp, err := http.DefaultClient.Do(req); err == nil {
		line := make([]byte, 64)
		_, _ = resp.Body.Read(line)
		<-ctx.Done()
		resp.Body.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		requests, tokens, reserved := usage.total("r1")
		if requests == 1 && reserved == 0 {
			return tokens
		}
		if time.Now().After(deadline) {
			t.Fatalf("the request was never settled: %d requests, %d held", requests, reserved)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A caller that hangs up before the answer comes has still asked the
// provider: the request is charged all it held, not nothing.
func TestHangingUpBeforeTheAnswerIsChargedWhatWasHeld(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":900,"completion_tokens":100}}`)
	}))
	t.Cleanup(up.Close)
	usage := newFakeUsage()
	if got := cutAt(t, runProxy(up.URL, usage, 200000, nil, true), usage, `{"max_tokens":1000,"messages":[{"role":"user","content":"hi"}]}`, 100*time.Millisecond); got < 1000 {
		t.Fatalf("charged %d tokens, want at least the 1000 it could ask for", got)
	}
}

// A stream cut after an early chunk that reported only the input is charged
// all it held: the output it was writing was never reported.
func TestAStreamCutAfterAnEarlyUsageIsChargedWhatWasHeld(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":0}}\n\n")
		f.Flush()
		for range 50 {
			if _, err := io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"word \"}}]}\n\n"); err != nil {
				return
			}
			f.Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}))
	t.Cleanup(up.Close)
	usage := newFakeUsage()
	if got := cutAt(t, runProxy(up.URL, usage, 200000, nil, true), usage, `{"stream":true,"max_tokens":1000,"messages":[{"role":"user","content":"hi"}]}`, 100*time.Millisecond); got < 1000 {
		t.Fatalf("charged %d tokens, want at least the 1000 it could ask for", got)
	}
}

// Everything the request sends is input: a large response schema, and each
// image, which costs far more than the bytes naming it.
func TestTheInputEstimateCountsTheWholeRequest(t *testing.T) {
	u := newUpstream(t)
	h := runProxy(u.URL+"/v1", newFakeUsage(), 3000, nil, true)
	schema := `{"type":"json_schema","json_schema":{"name":"s","schema":{"description":"` + strings.Repeat("x", 9000) + `"}}}`
	if w := post(h, `{"messages":[{"role":"user","content":"hi"}],"response_format":`+schema+`}`); w.Code != modelerr.TokenCapStatus {
		t.Fatalf("a large schema: %d %s", w.Code, w.Body)
	}
	img := `{"type":"image_url","image_url":{"url":"https://example.org/a.png"}}`
	if w := post(h, `{"messages":[{"role":"user","content":[`+img+`,`+img+`]}]}`); w.Code != modelerr.TokenCapStatus {
		t.Fatalf("two images: %d %s", w.Code, w.Body)
	}
	if u.calls != 0 {
		t.Fatalf("%d requests were sent", u.calls)
	}
}

// A request that cannot be made lets its hold go.
func TestARequestThatCannotBeMadeLetsItsHoldGo(t *testing.T) {
	usage := newFakeUsage()
	if w := post(runProxy("http://bad host", usage, 200000, nil, true), `{"messages":[]}`); w.Code < 500 {
		t.Fatalf("a bad provider address: %d %s", w.Code, w.Body)
	}
	if _, _, reserved := usage.total("r1"); reserved != 0 {
		t.Fatalf("%d tokens still held", reserved)
	}
}
