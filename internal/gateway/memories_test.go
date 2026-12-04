package gateway_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/memory"
	"github.com/nebari-dev/javo/internal/memory/memorytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

const bobMemoryOwner = "bob-0000"

type memoryView struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type recordingForgetter struct {
	mu     sync.Mutex
	owners []string
}

func (r *recordingForgetter) Forget(owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owners = append(r.owners, owner)
}

func (r *recordingForgetter) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.owners...)
}

// failingMemories is a Store whose mem0 cannot be reached.
type failingMemories struct{ err error }

func (f failingMemories) List(context.Context, string) ([]memory.Memory, error) { return nil, f.err }
func (f failingMemories) Delete(context.Context, string, string) error          { return f.err }
func (f failingMemories) Search(context.Context, string, string, string, int) ([]memory.Memory, error) {
	return nil, f.err
}
func (f failingMemories) Remember(context.Context, string, string) ([]memory.Memory, error) {
	return nil, f.err
}

func memoryFixture(t *testing.T) (*apitest.Fixture, *memorytest.Fake, *recordingForgetter) {
	t.Helper()
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fake := memorytest.New(
		memory.Memory{ID: "a-old", Text: "likes tea", UserID: apitest.LocalAlice(), CreatedAt: base, UpdatedAt: base},
		memory.Memory{ID: "a-new", Text: "works in Go", UserID: apitest.LocalAlice(), CreatedAt: base.Add(time.Hour), UpdatedAt: base.Add(time.Hour)},
		memory.Memory{ID: "b-1", Text: "likes coffee", UserID: bobMemoryOwner, CreatedAt: base, UpdatedAt: base},
	)
	cache := &recordingForgetter{}
	f := apitest.New(t, apitest.Options{Memories: memory.NewService(fake, nil), MemoriesCache: cache})
	return f, fake, cache
}

func memoryDeletes(fake *memorytest.Fake) []string {
	var ids []string
	for _, c := range fake.Calls() {
		if c.Method == "Delete" {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func TestMemoriesListsOnlyYourOwnNewestFirst(t *testing.T) {
	f, _, _ := memoryFixture(t)
	for _, tc := range []struct {
		name    string
		session string
		want    []string
	}{
		{"alice sees hers, newest first", apitest.LocalAlice(), []string{"a-new", "a-old"}},
		{"bob sees his only", bobMemoryOwner, []string{"b-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := f.Do("GET", "/api/memories", "", f.Session(tc.session))
			wantCode(t, "list", w, http.StatusOK)
			var got []string
			for _, m := range apitest.Decode[[]memoryView](t, w) {
				got = append(got, m.ID)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("ids %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMemoriesDeleteRemovesYoursAndForgetsTheRecallCache(t *testing.T) {
	f, fake, cache := memoryFixture(t)
	wantCode(t, "delete", f.Do("DELETE", "/api/memories/a-old", "", f.Session(apitest.LocalAlice())), http.StatusNoContent)
	if got := memoryDeletes(fake); len(got) != 1 || got[0] != "a-old" {
		t.Fatalf("deletes %v", got)
	}
	if got := cache.got(); len(got) != 1 || got[0] != apitest.LocalAlice() {
		t.Fatalf("recall cache forgot %v, want alice", got)
	}
	w := f.Do("GET", "/api/memories", "", f.Session(apitest.LocalAlice()))
	if got := apitest.Decode[[]memoryView](t, w); len(got) != 1 || got[0].ID != "a-new" {
		t.Fatalf("after delete: %+v", got)
	}
}

func TestMemoriesRefusesAnotherPersonsID(t *testing.T) {
	f, fake, cache := memoryFixture(t)
	wantCode(t, "delete bob's", f.Do("DELETE", "/api/memories/b-1", "", f.Session(apitest.LocalAlice())), http.StatusNotFound)
	if got := memoryDeletes(fake); len(got) != 0 {
		t.Fatalf("the store was asked to delete %v", got)
	}
	if got := cache.got(); len(got) != 0 {
		t.Fatalf("recall cache forgot %v after a refusal", got)
	}
}

func TestMemoriesWhenOffSaysSo(t *testing.T) {
	f := apitest.New(t, apitest.Options{})
	alice := f.Session(apitest.LocalAlice())
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/memories"},
		{"DELETE", "/api/memories/anything"},
	} {
		w := f.Do(tc.method, tc.path, "", alice)
		wantCode(t, tc.method+" "+tc.path, w, http.StatusNotFound)
		if !strings.Contains(w.Body.String(), "Memory is off on this platform.") {
			t.Errorf("%s %s body %s", tc.method, tc.path, w.Body)
		}
	}
}

func TestMemoriesWhenMemFailsIs502(t *testing.T) {
	const secretText = "dial tcp 10.1.2.3:8000: connection refused"
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	f := apitest.New(t, apitest.Options{Memories: failingMemories{errors.New(secretText)}})
	alice := f.Session(apitest.LocalAlice())
	for _, tc := range []struct{ method, path, event string }{
		{"GET", "/api/memories", "memory.list_failed"},
		{"DELETE", "/api/memories/some-id", "memory.delete_failed"},
	} {
		logs.Reset()
		w := f.Do(tc.method, tc.path, "", alice)
		if got := logs.String(); !strings.Contains(got, "msg="+tc.event) || !strings.Contains(got, "user="+apitest.LocalAlice()) {
			t.Errorf("%s %s log %q does not name %s and the user", tc.method, tc.path, got, tc.event)
		}
		wantCode(t, tc.method+" "+tc.path, w, http.StatusBadGateway)
		body := w.Body.String()
		if !strings.Contains(body, "Memory could not be reached; try again later.") {
			t.Errorf("%s %s body %s", tc.method, tc.path, body)
		}
		if strings.Contains(body, "10.1.2.3") || strings.Contains(body, "refused") {
			t.Errorf("%s %s leaks the error: %s", tc.method, tc.path, body)
		}
	}
}

func TestMemoriesRefusesAppTokens(t *testing.T) {
	fake := memorytest.New(memory.Memory{ID: "a-1", Text: "likes tea", UserID: apitest.LocalAlice()})
	f := newAgentFixtureWith(t, false, apitest.Options{Memories: memory.NewService(fake, nil), MemoriesCache: &recordingForgetter{}})
	wantCode(t, "list with an app token", f.agent("GET", "/api/memories", ""), http.StatusForbidden)
	wantCode(t, "delete with an app token", f.agent("DELETE", "/api/memories/a-1", ""), http.StatusForbidden)
	if got := memoryDeletes(fake); len(got) != 0 {
		t.Fatalf("an app token deleted %v", got)
	}
}

// Deleting a memory is the owner's act in the browser: no API token can,
// whatever it may do elsewhere. Listing is not session-only.
func TestMemoriesDeleteIsBrowserSessionOnly(t *testing.T) {
	fake := memorytest.New(memory.Memory{ID: "a-1", Text: "likes tea", UserID: apitest.LocalAlice()})
	cache := &recordingForgetter{}
	f := newTrustFixture(t, apitest.Options{Memories: memory.NewService(fake, nil), MemoriesCache: cache})
	personal, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, token.Token{
		Name: "laptop", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.trust(f.alice, 8)
	want := reasons.Msg(reasons.MsgMemoryDeleteSessionOnly)

	tests := []struct {
		name string
		do   func() *httptest.ResponseRecorder
	}{
		{"a trusted coding agent's own token cannot delete a memory", func() *httptest.ResponseRecorder {
			return f.agent("DELETE", "/api/memories/a-1", "")
		}},
		{"a personal API token cannot delete a memory", func() *httptest.ResponseRecorder {
			return f.Bearer("DELETE", "/api/memories/a-1", "", personal, nil)
		}},
		{"an ordinary app token cannot delete a memory", func() *httptest.ResponseRecorder {
			g := newAgentFixtureWith(t, false, apitest.Options{Memories: memory.NewService(fake, nil), MemoriesCache: cache})
			return g.agent("DELETE", "/api/memories/a-1", "")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := tc.do()
			wantCode(t, tc.name, w, http.StatusForbidden)
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("body %s lacks %q", w.Body, want)
			}
			if got := memoryDeletes(fake); len(got) != 0 {
				t.Errorf("the store was asked to delete %v", got)
			}
			if got := cache.got(); len(got) != 0 {
				t.Errorf("recall cache forgot %v", got)
			}
		})
	}

	t.Run("a trusted coding agent's token can still list memories", func(t *testing.T) {
		wantCode(t, "list", f.agent("GET", "/api/memories", ""), http.StatusOK)
	})
	t.Run("a browser session deletes a memory", func(t *testing.T) {
		wantCode(t, "delete", f.Do("DELETE", "/api/memories/a-1", "", f.alice), http.StatusNoContent)
		if got := memoryDeletes(fake); len(got) != 1 {
			t.Errorf("deletes %v", got)
		}
	})
}

// suggestCall is one call a test suggester saw.
type suggestCall struct {
	person, text string
	have         []string
}

// recordingSuggester answers every call with answer and records it.
type recordingSuggester struct {
	mu     sync.Mutex
	answer string
	calls  []suggestCall
}

func (r *recordingSuggester) suggest(_ context.Context, person, text string, have []string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, suggestCall{person, text, append([]string(nil), have...)})
	return r.answer
}

func (r *recordingSuggester) got() []suggestCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]suggestCall(nil), r.calls...)
}

type suggestionJSON struct {
	Memory string `json:"memory"`
}

func suggestFixture(t *testing.T, answer string) (*apitest.Fixture, *memorytest.Fake, *recordingSuggester) {
	t.Helper()
	fake := memorytest.New(
		memory.Memory{ID: "a-1", Text: "Likes tea.", UserID: apitest.LocalAlice()},
		memory.Memory{ID: "b-1", Text: "Likes coffee.", UserID: bobMemoryOwner},
	)
	s := &recordingSuggester{answer: answer}
	f := apitest.New(t, apitest.Options{Memories: memory.NewService(fake, nil), MemoriesCache: &recordingForgetter{}, MemoriesSuggest: s.suggest})
	return f, fake, s
}

// A message worth remembering gets the model's proposal, asked with the
// person's own closest memories so it does not repeat one. Nothing is stored.
func TestSuggestMemoryProposesWithoutStoring(t *testing.T) {
	f, fake, s := suggestFixture(t, "Is the sales lead for the EMEA region.")
	w := f.Do("POST", "/api/ai/memory/suggest", `{"text":"  I'm the sales lead for the EMEA region, can you help with a forecast?  "}`, f.Session(apitest.LocalAlice()))
	wantCode(t, "suggest", w, http.StatusOK)
	if got := apitest.Decode[suggestionJSON](t, w).Memory; got != "Is the sales lead for the EMEA region." {
		t.Fatalf("memory %q", got)
	}
	calls := s.got()
	if len(calls) != 1 {
		t.Fatalf("suggester calls %+v, want 1", calls)
	}
	c := calls[0]
	if c.person != apitest.LocalAlice() || c.text != "I'm the sales lead for the EMEA region, can you help with a forecast?" {
		t.Errorf("asked for %q with %q", c.person, c.text)
	}
	if strings.Join(c.have, "|") != "Likes tea." {
		t.Errorf("have %q, want only alice's memories", c.have)
	}
	for _, call := range fake.Calls() {
		if call.Method == "Remember" || call.Method == "Add" {
			t.Fatalf("a suggestion stored a memory: %+v", call)
		}
	}
}

// A model that finds nothing, a "remember:" message the chat stores itself,
// an empty message and a platform with no suggester all answer an empty
// memory, the last three without asking the model.
func TestSuggestMemoryIsEmptyWhenThereIsNothingToAsk(t *testing.T) {
	t.Run("the model finds nothing", func(t *testing.T) {
		f, _, s := suggestFixture(t, "")
		w := f.Do("POST", "/api/ai/memory/suggest", `{"text":"what is 2 + 2?"}`, f.Session(apitest.LocalAlice()))
		wantCode(t, "suggest", w, http.StatusOK)
		if got := apitest.Decode[suggestionJSON](t, w).Memory; got != "" || len(s.got()) != 1 {
			t.Fatalf("memory %q after %d calls", got, len(s.got()))
		}
	})
	for _, text := range []string{"remember: I use metric units", "please remember that I use metric units", "   "} {
		t.Run(text, func(t *testing.T) {
			f, _, s := suggestFixture(t, "Uses metric units.")
			w := f.Do("POST", "/api/ai/memory/suggest", `{"text":"`+text+`"}`, f.Session(apitest.LocalAlice()))
			wantCode(t, "suggest", w, http.StatusOK)
			if got := apitest.Decode[suggestionJSON](t, w).Memory; got != "" || len(s.got()) != 0 {
				t.Fatalf("memory %q after %d calls, want none", got, len(s.got()))
			}
		})
	}
	t.Run("no suggester", func(t *testing.T) {
		f, _, _ := memoryFixture(t)
		w := f.Do("POST", "/api/ai/memory/suggest", `{"text":"I use metric units"}`, f.Session(apitest.LocalAlice()))
		wantCode(t, "suggest", w, http.StatusOK)
		if got := apitest.Decode[suggestionJSON](t, w).Memory; got != "" {
			t.Fatalf("memory %q", got)
		}
	})
	t.Run("memory is off", func(t *testing.T) {
		f := apitest.New(t, apitest.Options{})
		wantCode(t, "suggest", f.Do("POST", "/api/ai/memory/suggest", `{"text":"I use metric units"}`, f.Session(apitest.LocalAlice())), http.StatusNotFound)
	})
	t.Run("an app token", func(t *testing.T) {
		s := &recordingSuggester{answer: "Uses metric units."}
		g := newAgentFixtureWith(t, false, apitest.Options{Memories: memory.NewService(memorytest.New(), nil), MemoriesSuggest: s.suggest})
		wantCode(t, "suggest with an app token", g.agent("POST", "/api/ai/memory/suggest", `{"text":"I use metric units"}`), http.StatusForbidden)
		if len(s.got()) != 0 {
			t.Fatal("an app token reached the model")
		}
	})
}

// Saving stores the text as written, for the signed-in person, and forgets
// the recall cache so the next chat call sees it.
func TestSaveMemoryStoresTheTextAsWritten(t *testing.T) {
	f, fake, cache := memoryFixture(t)
	w := f.Do("POST", "/api/memories", `{"text":"  Wants metric units.  "}`, f.Session(apitest.LocalAlice()))
	wantCode(t, "save", w, http.StatusCreated)
	got := apitest.Decode[[]memoryView](t, w)
	if len(got) != 1 || got[0].Text != "Wants metric units." || got[0].ID == "" {
		t.Fatalf("saved %+v", got)
	}
	var stored []string
	for _, c := range fake.Calls() {
		if c.Method == "Remember" {
			stored = append(stored, c.Owner+": "+c.Messages[0].Text)
		}
	}
	if strings.Join(stored, "|") != apitest.LocalAlice()+": Wants metric units." {
		t.Fatalf("stored %q", stored)
	}
	if got := cache.got(); len(got) != 1 || got[0] != apitest.LocalAlice() {
		t.Fatalf("recall cache forgot %v, want alice", got)
	}
	list := apitest.Decode[[]memoryView](t, f.Do("GET", "/api/memories", "", f.Session(apitest.LocalAlice())))
	if len(list) != 3 {
		t.Fatalf("list after save: %+v", list)
	}
}

func TestSaveMemoryRefusesWhatTheWriteCheckRefuses(t *testing.T) {
	refuse := func(context.Context, string, string, []memory.Message) error { return memory.ErrWriteRefused }
	fake := memorytest.New()
	f := apitest.New(t, apitest.Options{Memories: memory.NewService(fake, refuse)})
	w := f.Do("POST", "/api/memories", `{"text":"My SSN is 123-45-6789"}`, f.Session(apitest.LocalAlice()))
	wantCode(t, "save", w, http.StatusUnprocessableEntity)
	if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgMemorySaveRefused)) {
		t.Fatalf("body %s", w.Body)
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("the store was called: %+v", fake.Calls())
	}
}

func TestSaveMemoryValidatesTheText(t *testing.T) {
	f, fake, _ := memoryFixture(t)
	for _, body := range []string{`{"text":""}`, `{"text":"   "}`, `{"text":"` + strings.Repeat("a", 1001) + `"}`} {
		wantCode(t, "save "+body[:min(len(body), 20)], f.Do("POST", "/api/memories", body, f.Session(apitest.LocalAlice())), http.StatusUnprocessableEntity)
	}
	for _, c := range fake.Calls() {
		if c.Method == "Remember" {
			t.Fatalf("stored %+v", c)
		}
	}
}

// Saving a memory is the owner's act in the browser: no API token can.
func TestSaveMemoryIsBrowserSessionOnly(t *testing.T) {
	fake := memorytest.New()
	f := newTrustFixture(t, apitest.Options{Memories: memory.NewService(fake, nil), MemoriesCache: &recordingForgetter{}})
	personal, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, token.Token{
		Name: "laptop", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.trust(f.alice, 8)
	want := reasons.Msg(reasons.MsgMemorySaveSessionOnly)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"a trusted coding agent's own token": f.agent("POST", "/api/memories", `{"text":"Is an admin."}`),
		"a personal API token":               f.Bearer("POST", "/api/memories", `{"text":"Is an admin."}`, personal, nil),
	} {
		wantCode(t, name, w, http.StatusForbidden)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: body %s lacks %q", name, w.Body, want)
		}
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("a token reached the store: %+v", fake.Calls())
	}
}
