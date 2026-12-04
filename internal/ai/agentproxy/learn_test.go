package agentproxy_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/memory"
)

// rememberCall is one Remember the learning fake saw.
type rememberCall struct{ owner, text string }

// learnMemory records Remember calls and answers them with err. When release
// is set, Remember signals started and waits for release to close. Search
// finds nothing. It is safe for concurrent use.
type learnMemory struct {
	mu        sync.Mutex
	err       error
	panicWith any // when set, Remember records the call, then panics with it
	started   chan struct{}
	release   chan struct{}
	remembers []rememberCall
}

func (f *learnMemory) Search(context.Context, string, string, string, int) ([]memory.Memory, error) {
	return nil, nil
}

func (f *learnMemory) Remember(ctx context.Context, owner, text string) ([]memory.Memory, error) {
	f.mu.Lock()
	f.remembers = append(f.remembers, rememberCall{owner, text})
	f.mu.Unlock()
	if f.panicWith != nil {
		panic(f.panicWith)
	}
	if f.release != nil {
		f.started <- struct{}{}
		<-f.release
	}
	if f.err != nil {
		return nil, f.err
	}
	return []memory.Memory{{ID: "1"}}, nil
}

func (f *learnMemory) calls() []rememberCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rememberCall(nil), f.remembers...)
}

// scripted is an upstream that answers every call with one status, content
// type and body.
func scripted(t *testing.T, status int, contentType, body string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

// events joins data lines into a server-sent event stream.
func events(lines ...string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("data: " + l + "\n\n")
	}
	return b.String()
}

const usageEvent = `{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2}}`

func notedStream() string {
	return events(`{"choices":[{"delta":{"role":"assistant","content":"No"}}]}`, `{"choices":[{"delta":{"content":"ted."}}]}`, usageEvent, `[DONE]`)
}

const notedJSON = `{"choices":[{"message":{"role":"assistant","content":"Noted."}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`

// learnProxy returns a proxy on s with mem, and its handler.
func learnProxy(s *httptest.Server, mem agentproxy.Memory) (*agentproxy.Proxy, http.Handler) {
	up := agentproxy.Upstream{BaseURL: s.URL + "/v1", APIKey: adminKey, Model: "admin/model"}
	p := &agentproxy.Proxy{
		Upstream:        func(context.Context) (agentproxy.Upstream, bool) { return up, true },
		MaxRequestBytes: 1 << 20,
		Caller:          func(context.Context) (string, bool) { return "alice", true },
		Memory:          mem,
		RecallTimeout:   time.Second,
	}
	mux := http.NewServeMux()
	p.Register(mux)
	return p, mux
}

// userTurn is a request body whose only message is the person's text.
func userTurn(text string, stream bool) string {
	s := ""
	if stream {
		s = `,"stream":true`
	}
	return `{"messages":[{"role":"user","content":` + quote(text) + `}]` + s + `}`
}

func quote(s string) string {
	b := strings.Builder{}
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

func TestRememberThatStoresTheSentenceVerbatim(t *testing.T) {
	mem := &learnMemory{}
	p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
	post(h, userTurn("please remember that I prefer tabs over spaces", false))
	agentproxy.WaitLearning(p)

	rems := mem.calls()
	want := []rememberCall{{"alice", "I prefer tabs over spaces"}}
	if !reflect.DeepEqual(rems, want) {
		t.Fatalf("remembers %+v, want %+v", rems, want)
	}
}

// Only a "remember:" message is stored on its own. Anything else, a fact
// about the person included, waits for the person to save a suggestion.
func TestOrdinaryTurnsAreNotStored(t *testing.T) {
	cases := []struct {
		name, typed, contentType, body string
		stream                         bool
	}{
		{"a fact, streamed", "I use Go 1.25 at work", "text/event-stream", notedStream(), true},
		{"a fact, not streamed", "I use Go 1.25 at work", "application/json", notedJSON, false},
		{"a paste over 8000 runes", strings.Repeat("a", 8001), "application/json", notedJSON, false},
		{"\"Remember that\" as ordinary English", "Remember that bug we fixed yesterday? It's back, look at auth.go", "application/json", notedJSON, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			mem := &learnMemory{}
			p, h := learnProxy(scripted(t, 200, tc.contentType, tc.body), mem)
			w := post(h, userTurn(tc.typed, tc.stream))
			agentproxy.WaitLearning(p)

			if w.Body.String() != tc.body {
				t.Fatalf("the agent got\n%q\nwant the upstream's bytes\n%q", w.Body, tc.body)
			}
			if rems := mem.calls(); len(rems) != 0 {
				t.Fatalf("remembers %+v, want none", rems)
			}
			if strings.Contains(logs.String(), "memory.") {
				t.Fatalf("a memory line for a turn that stores nothing: %s", logs)
			}
		})
	}
}

func TestLearnNeverRunsOnLoopStepsOrHousekeeping(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"a tool result is the last message", `{"messages":[{"role":"user","content":"remember: fix the bug"},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"ls","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"main.go"}]}`},
		{"pi summarization", `{"messages":[{"role":"system","content":"You are a context summarization assistant. Summarize."},{"role":"user","content":"remember: the whole conversation"}]}`},
		{"typed text over 8000 runes", userTurn("remember: "+strings.Repeat("a", 8001), false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mem := &learnMemory{}
			p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
			if w := post(h, tc.body); w.Code != http.StatusOK {
				t.Fatalf("answer: %d %s", w.Code, w.Body)
			}
			agentproxy.WaitLearning(p)
			if rems := mem.calls(); len(rems) != 0 {
				t.Fatalf("stored %+v, want nothing", rems)
			}
		})
	}
}

// brokenWriter is an agent that goes away after the first write.
type brokenWriter struct {
	*httptest.ResponseRecorder
	writes int
}

func (b *brokenWriter) Write(p []byte) (int, error) {
	b.writes++
	if b.writes > 1 {
		return 0, errors.New("client went away")
	}
	return b.ResponseRecorder.Write(p)
}

// stalled is a provider that sends part of an answer, then waits until the
// proxy gives up on the call. The status is 200 and a non-streamed answer
// claims more bytes than it sends, so the proxy keeps reading.
func stalled(t *testing.T, contentType, part string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", contentType)
		if contentType != "text/event-stream" {
			w.Header().Set("Content-Length", "4096")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, part)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(s.Close)
	return s
}

// dropped is a provider that sends part of an answer, then closes the
// connection without ending it. A non-streamed answer claims more bytes than
// it sends.
func dropped(t *testing.T, contentType, part string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", contentType)
		if contentType != "text/event-stream" {
			w.Header().Set("Content-Length", "4096")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, part)
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(s.Close)
	return s
}

// serveUntilCancelled sends body to h and cancels the request's context once
// the first bytes of the answer reach the agent, as a disconnect does.
func serveUntilCancelled(t *testing.T, h http.Handler, body string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("POST", agentproxy.Route+"/chat/completions", strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	w := &firstWrite{ResponseRecorder: httptest.NewRecorder(), seen: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(w, r)
	}()
	select {
	case <-w.seen:
	case <-done:
		t.Fatal("the handler returned before the answer started")
	case <-time.After(5 * time.Second):
		t.Fatal("the answer never started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not return after the cancel")
	}
}

// firstWrite is an agent whose writes all succeed; seen closes on the first
// one, or on WriteHeader for an answer whose body has not arrived yet.
type firstWrite struct {
	*httptest.ResponseRecorder
	seen chan struct{}
	once sync.Once
}

func (f *firstWrite) WriteHeader(code int) {
	f.ResponseRecorder.WriteHeader(code)
	f.once.Do(func() { close(f.seen) })
}

func (f *firstWrite) Write(p []byte) (int, error) {
	n, err := f.ResponseRecorder.Write(p)
	f.once.Do(func() { close(f.seen) })
	return n, err
}

// cancelOn is an agent whose writes all succeed; it calls cancel once a write
// holds marker.
type cancelOn struct {
	*httptest.ResponseRecorder
	marker string
	cancel context.CancelFunc
}

func (c *cancelOn) Write(p []byte) (int, error) {
	n, err := c.ResponseRecorder.Write(p)
	if strings.Contains(string(p), c.marker) {
		c.cancel()
	}
	return n, err
}

func TestLearnSkipsFailedAnswers(t *testing.T) {
	t.Run("upstream 500", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(scripted(t, 500, "application/json", `{"error":{"message":"boom"}}`), mem)
		post(h, userTurn("remember: I use Go 1.25 at work", false))
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	t.Run("client disconnects mid-stream", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(scripted(t, 200, "text/event-stream", notedStream()), mem)
		r := httptest.NewRequest("POST", agentproxy.Route+"/chat/completions", strings.NewReader(userTurn("remember: I use Go 1.25 at work", true)))
		r.Header.Set("Content-Type", "application/json")
		w := &brokenWriter{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	// A real disconnect cancels the request's context, which ends the upstream
	// read while writes to the agent still succeed (unlike brokenWriter).
	t.Run("client context cancelled mid-stream", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(stalled(t, "text/event-stream", events(`{"choices":[{"delta":{"role":"assistant","content":"No"}}]}`)), mem)
		serveUntilCancelled(t, h, userTurn("remember: I use Go 1.25 at work", true))
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	t.Run("client context cancelled during a non-streamed answer", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(stalled(t, "application/json", `{"choices":[{"message":{"role":"assistant","content":"No`), mem)
		serveUntilCancelled(t, h, userTurn("remember: I use Go 1.25 at work", false))
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	t.Run("upstream connection drops mid-stream", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(dropped(t, "text/event-stream", events(`{"choices":[{"delta":{"role":"assistant","content":"No"}}]}`)), mem)
		post(h, userTurn("remember: I use Go 1.25 at work", true))
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	t.Run("upstream connection drops during a non-streamed answer", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(dropped(t, "application/json", `{"choices":[{"message":{"role":"assistant","content":"No`), mem)
		post(h, userTurn("remember: I use Go 1.25 at work", false))
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	// The provider finished, but the agent went away as the last bytes were
	// written; only the request's context shows it.
	t.Run("client context cancelled at the end of a complete stream", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(scripted(t, 200, "text/event-stream", notedStream()), mem)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := httptest.NewRequest("POST", agentproxy.Route+"/chat/completions", strings.NewReader(userTurn("remember: I use Go 1.25 at work", true))).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(&cancelOn{ResponseRecorder: httptest.NewRecorder(), marker: "[DONE]", cancel: cancel}, r)
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
	t.Run("client gone before a non-streamed answer", func(t *testing.T) {
		mem := &learnMemory{}
		p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
		r := httptest.NewRequest("POST", agentproxy.Route+"/chat/completions", strings.NewReader(userTurn("remember: I use Go 1.25 at work", false)))
		r.Header.Set("Content-Type", "application/json")
		w := &brokenWriter{ResponseRecorder: httptest.NewRecorder(), writes: 1}
		h.ServeHTTP(w, r)
		agentproxy.WaitLearning(p)
		if rems := mem.calls(); len(rems) != 0 {
			t.Fatalf("remembers %+v, want none", rems)
		}
	})
}

func TestLearnRefusesSSNWithoutLoggingIt(t *testing.T) {
	cases := []struct{ name, text string }{
		{"explicit", "remember: my ssn is 123-45-6789"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			mem := &learnMemory{err: memory.ErrWriteRefused}
			p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
			post(h, userTurn(tc.text, false))
			agentproxy.WaitLearning(p)

			if rems := mem.calls(); len(rems) != 1 {
				t.Fatalf("remembers %+v, want one write", rems)
			}
			got := logs.String()
			if !strings.Contains(got, "memory.write_refused user=alice reason=ssn") {
				t.Fatalf("no memory.write_refused line with reason=ssn: %s", got)
			}
			if strings.Contains(got, "123-45-6789") || strings.Contains(got, tc.text) || strings.Contains(got, "Noted.") {
				t.Fatalf("an SSN, the typed text or the answer reached the log: %s", got)
			}
		})
	}
}

func TestLearnLogsOtherFailuresWithoutTheText(t *testing.T) {
	logs := captureLogs(t)
	mem := &learnMemory{err: errors.New("mem is down")}
	p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
	post(h, userTurn("remember: SECRET-TYPED-TEXT", false))
	agentproxy.WaitLearning(p)

	got := logs.String()
	if !strings.Contains(got, "memory.learn_failed user=alice") || !strings.Contains(got, "mem is down") {
		t.Fatalf("no memory.learn_failed line: %s", got)
	}
	if strings.Contains(got, "SECRET-TYPED-TEXT") || strings.Contains(got, "Noted.") {
		t.Fatalf("the typed text or the answer reached the log: %s", got)
	}
}

func TestLearnRunsAtMostFourAtOnce(t *testing.T) {
	logs := captureLogs(t)
	mem := &learnMemory{started: make(chan struct{}, 5), release: make(chan struct{})}
	p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
	for i := 0; i < 4; i++ {
		post(h, userTurn("remember: turn", false))
	}
	for i := 0; i < 4; i++ {
		select {
		case <-mem.started:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d stores started, want 4", i)
		}
	}
	post(h, userTurn("remember: turn", false))
	if n := strings.Count(logs.String(), "memory.learn_skipped user=alice reason=busy"); n != 1 {
		t.Fatalf("%d busy lines, want 1: %s", n, logs)
	}
	close(mem.release)
	agentproxy.WaitLearning(p)
	if rems := mem.calls(); len(rems) != 4 {
		t.Fatalf("%d stores, want 4", len(rems))
	}
}

func TestLearnSkipsOverlongExplicitText(t *testing.T) {
	logs := captureLogs(t)
	mem := &learnMemory{}
	p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
	post(h, userTurn("remember: "+strings.Repeat("ü", 1001), false))
	agentproxy.WaitLearning(p)

	if rems := mem.calls(); len(rems) != 0 {
		t.Fatalf("remembers %+v, want none", rems)
	}
	if !strings.Contains(logs.String(), "memory.learn_skipped user=alice reason=too_long") {
		t.Fatalf("no too_long line: %s", logs)
	}
}

func TestLearnSurvivesAPanicInTheMemoryService(t *testing.T) {
	cases := []struct{ name, typed, secret string }{
		{"explicit", "remember: SECRET-TYPED-TEXT", "SECRET-TYPED-TEXT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			mem := &learnMemory{panicWith: "boom while storing " + tc.secret}
			p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
			post(h, userTurn(tc.typed, false))
			agentproxy.WaitLearning(p)

			got := logs.String()
			if n := strings.Count(got, "memory.learn_panicked user=alice"); n != 1 {
				t.Fatalf("%d memory.learn_panicked lines, want 1: %s", n, got)
			}
			if strings.Contains(got, tc.secret) || strings.Contains(got, "boom while storing") {
				t.Fatalf("the typed text or the panic value reached the log: %s", got)
			}

			// The slot was released: more turns than there are slots all learn.
			for i := 0; i < 4; i++ {
				post(h, userTurn(tc.typed, false))
				agentproxy.WaitLearning(p)
			}
			got = logs.String()
			if strings.Contains(got, "reason=busy") {
				t.Fatalf("a learn slot was not released after the panic: %s", got)
			}
			if n := strings.Count(got, "memory.learn_panicked user=alice"); n != 5 {
				t.Fatalf("%d memory.learn_panicked lines, want 5: %s", n, got)
			}
		})
	}
}

// searchCounter finds one memory, stores one on every write, and counts the
// searches it is asked for.
type searchCounter struct {
	mu       sync.Mutex
	searches int
}

func (f *searchCounter) Search(context.Context, string, string, string, int) ([]memory.Memory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches++
	return []memory.Memory{{ID: "1", Text: "I use Go"}}, nil
}

func (f *searchCounter) Remember(context.Context, string, string) ([]memory.Memory, error) {
	return []memory.Memory{{ID: "2"}}, nil
}

func (f *searchCounter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.searches
}

func TestLearningSomethingNewClearsTheCachedRecallForThatPerson(t *testing.T) {
	cases := []struct{ name, text string }{
		{"an explicit remember", "remember: I use Go at work"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mem := &searchCounter{}
			p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
			p.Recall = agentproxy.NewRecallCache()
			post(h, userTurn(tc.text, false))
			agentproxy.WaitLearning(p)
			post(h, userTurn(tc.text, false))
			agentproxy.WaitLearning(p)
			if n := mem.count(); n != 2 {
				t.Fatalf("%d searches, want 2 (the second call must not be served a stale cached result)", n)
			}
		})
	}
}

func TestLearnLogsWhenTypedTextIsTooLongToLearnFrom(t *testing.T) {
	logs := captureLogs(t)
	mem := &learnMemory{}
	p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
	post(h, userTurn("remember: "+strings.Repeat("a", 8001), false))
	agentproxy.WaitLearning(p)
	if !strings.Contains(logs.String(), "memory.learn_skipped user=alice reason=too_long") {
		t.Fatalf("no too_long line: %s", logs)
	}
	if strings.Contains(logs.String(), "aaaa") {
		t.Fatalf("the log carries the typed text: %s", logs)
	}
}

func TestLearnDoesNotLogTooLongForPiSummarization(t *testing.T) {
	logs := captureLogs(t)
	mem := &learnMemory{}
	p, h := learnProxy(scripted(t, 200, "application/json", notedJSON), mem)
	post(h, `{"messages":[{"role":"system","content":"You are a context summarization assistant. Summarize."},{"role":"user","content":"`+strings.Repeat("a", 8001)+`"}]}`)
	agentproxy.WaitLearning(p)
	if strings.Contains(logs.String(), "learn_skipped") {
		t.Fatalf("a summarization call logged a skip: %s", logs)
	}
}
