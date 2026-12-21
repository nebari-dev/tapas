package gapsync_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/controller/gapsync"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var ctx = context.Background()

// fakeGitHub answers POST /repos/acme/feedback/issues and records each;
// status, when set, is its answer instead; with lose, it files the issue
// and drops the connection before answering. GET of the same path lists
// the issues filed, oldest first. Anything else is ignored, so a stray
// request (a port prober's GET /) is not counted.
type fakeGitHub struct {
	srv *httptest.Server

	mu     sync.Mutex
	issues []map[string]any
	auth   []string
	status int
	lose   bool
	// htmlURL, when set, is the issue address answered.
	htmlURL string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/acme/feedback/issues" {
			g.mu.Lock()
			defer g.mu.Unlock()
			out := []map[string]any{}
			for i, in := range g.issues {
				n := i + 41
				out = append(out, map[string]any{"number": n, "title": in["title"], "body": in["body"], "state": "open",
					"html_url":   "https://github.example.com/acme/feedback/issues/" + strconv.Itoa(n),
					"created_at": "2026-12-15T09:00:00Z", "updated_at": "2026-12-15T09:00:00Z"})
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/repos/acme/feedback/issues" {
			http.NotFound(w, r)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.status != 0 {
			w.WriteHeader(g.status)
			io.WriteString(w, `{"message":"try later"}`)
			return
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		g.issues = append(g.issues, in)
		g.auth = append(g.auth, r.Header.Get("Authorization"))
		if g.lose {
			// Filed, but the answer never arrives.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		n := len(g.issues) + 40
		addr := "https://github.example.com/acme/feedback/issues/" + strconv.Itoa(n)
		if g.htmlURL != "" {
			addr = g.htmlURL
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"number": n, "html_url": addr})
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) filed() []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]map[string]any(nil), g.issues...)
}

type fixture struct {
	db  *store.Store
	gh  *fakeGitHub
	s   *gapsync.Syncer
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: storetest.New(t), gh: newFakeGitHub(t), now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	tok := f.tokenFile(t)
	f.s = gapsync.New(gapsync.Config{
		Store:     f.db,
		GitHub:    config.GapGitHubCfg{Repository: "acme/feedback", APIURL: f.gh.srv.URL + "/", TokenFile: tok, Labels: []string{"from-tapas"}},
		PublicURL: "https://tapas.example.com",
		Now:       func() time.Time { return f.now },
	})
	return f
}

// tokenFile is a GitHub token file for the fake.
func (f *fixture) tokenFile(t *testing.T) string {
	t.Helper()
	tok := filepath.Join(t.TempDir(), "github-token")
	if err := os.WriteFile(tok, []byte("ghp-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tok
}

func (f *fixture) report(t *testing.T, id string, att store.GapAttachments) {
	t.Helper()
	r := store.GapReport{ID: id, Reporter: "alice", Kind: "bug", Title: "Saving a job fails @lead",
		Details: map[string]string{"happened": "An error, @team look, see other/repo#12", "expected": "Saved", "steps": "1. Open\n2. Save"}, CreatedAt: f.now,
		Repository: "acme/feedback"}
	if err := f.db.GapReports().Create(ctx, model.Actor{Person: "alice"}, r, 10, f.now.Add(-time.Hour), att); err != nil {
		t.Fatal(err)
	}
}

// A new report becomes one issue: its title, its text with no live
// mention, links back to the report and each chat in Tapas, the labels.
func TestSyncFilesANewReportOnce(t *testing.T) {
	f := newFixture(t)
	if err := f.db.GapReports().AddFile(ctx, store.GapFile{ID: "f1", Owner: "alice", Name: "a.png", ContentType: "image/png", Data: []byte("x"), CreatedAt: f.now}, 5, f.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.report(t, "r1", store.GapAttachments{Files: []string{"f1"}, Chats: []store.GapChat{{ID: "c1", Conversation: "conv", Title: "password is hunter2", Messages: []byte("[]"), Count: 2}}})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	got := f.gh.filed()
	if len(got) != 1 {
		t.Fatalf("filed %d issues, want 1", len(got))
	}
	body, _ := got[0]["body"].(string)
	for _, want := range []string{"What happened", "An error, @\u200bteam look", "other/repo#\u200b12", "1. Open\n2. Save",
		"https://tapas.example.com/reports/r1", "https://tapas.example.com/reports/r1/chats/c1", "1 screenshot"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	// No live mention or cross-repository reference, no reporter's name,
	// and no chat's title (the start of a private message).
	for _, bad := range []string{"@team", "alice", "other/repo#12", "hunter2"} {
		if strings.Contains(body, bad) {
			t.Errorf("body holds %q:\n%s", bad, body)
		}
	}
	if !strings.Contains(body, "[Chat 1](https://tapas.example.com/reports/r1/chats/c1), 2 messages") {
		t.Errorf("body does not list the chat:\n%s", body)
	}
	if got[0]["title"] != "Saving a job fails @\u200blead" || len(got[0]["labels"].([]any)) != 1 || f.gh.auth[0] != "Bearer ghp-test-token" {
		t.Fatalf("issue %+v auth %q", got[0], f.gh.auth[0])
	}
	r, err := f.db.GapReports().Get(ctx, "r1")
	if err != nil || r.IssueNumber != 41 || !strings.HasPrefix(r.IssueURL, "https://github.example.com/acme/feedback/issues/") {
		t.Fatalf("report %+v, %v", r, err)
	}
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.gh.filed()); n != 1 {
		t.Fatalf("filed %d issues after a second pass, want 1", n)
	}
}

// A failure is recorded on the report and tried again after a while, not
// at the next pass.
func TestSyncTriesAFailedReportAgainLater(t *testing.T) {
	f := newFixture(t)
	f.report(t, "r1", store.GapAttachments{})
	f.gh.status = http.StatusBadGateway
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.IssueNumber != 0 || r.IssueError == "" || strings.Contains(r.IssueError, "ghp-test-token") {
		t.Fatalf("after a failure %+v", r)
	}
	f.gh.mu.Lock()
	f.gh.status = 0
	f.gh.mu.Unlock()
	f.now = f.now.Add(time.Minute)
	if err := f.s.Sync(ctx); err != nil || len(f.gh.filed()) != 0 {
		t.Fatalf("tried again a minute later: %v, %d", err, len(f.gh.filed()))
	}
	f.now = f.now.Add(10 * time.Minute)
	if err := f.s.Sync(ctx); err != nil || len(f.gh.filed()) != 1 {
		t.Fatalf("not tried again after its wait: %v, %d", err, len(f.gh.filed()))
	}
}

// Without a repository nothing is filed and GitHub is not called.
func TestSyncWithoutARepositoryFilesNothing(t *testing.T) {
	f := newFixture(t)
	f.report(t, "r1", store.GapAttachments{})
	s := gapsync.New(gapsync.Config{Store: f.db, PublicURL: "https://tapas.example.com", Now: func() time.Time { return f.now }})
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.gh.filed()); n != 0 {
		t.Fatalf("filed %d", n)
	}
}

// An issue address that is not https is not kept: the UI links it.
func TestSyncKeepsOnlyAnHTTPSIssueAddress(t *testing.T) {
	f := newFixture(t)
	f.gh.htmlURL = "javascript:alert(1)"
	f.report(t, "r1", store.GapAttachments{})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.IssueNumber != 41 || r.IssueURL != "" {
		t.Fatalf("report %+v", r)
	}
}

// A report is filed only in the repository its form named when it was
// sent: not one sent with none, nor one sent before the repository changed.
func TestSyncFilesOnlyInTheRepositoryTheFormNamed(t *testing.T) {
	f := newFixture(t)
	for id, repo := range map[string]string{"none": "", "old": "acme/old-feedback"} {
		r := store.GapReport{ID: id, Reporter: "alice", Kind: "bug", Title: "t", Details: map[string]string{"happened": "h", "expected": "e"}, CreatedAt: f.now, Repository: repo}
		if err := f.db.GapReports().Create(ctx, model.Actor{Person: "alice"}, r, 10, f.now.Add(-time.Hour), store.GapAttachments{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.gh.filed()); n != 0 {
		t.Fatalf("filed %d", n)
	}
}

// GitHub filing the issue but its answer being lost (a dropped
// connection, a timeout) does not file the report twice: the next try
// finds the issue by the report's marker in its body and records it.
func TestSyncDoesNotFileTwiceWhenGitHubsAnswerIsLost(t *testing.T) {
	f := newFixture(t)
	f.report(t, "r1", store.GapAttachments{})
	f.gh.lose = true
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.IssueNumber != 0 || r.IssueError == "" {
		t.Fatalf("after the lost answer %+v", r)
	}
	f.gh.mu.Lock()
	f.gh.lose = false
	f.gh.mu.Unlock()
	f.now = f.now.Add(10 * time.Minute)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.gh.filed()); n != 1 {
		t.Fatalf("filed %d issues, want 1", n)
	}
	r, err := f.db.GapReports().Get(ctx, "r1")
	if err != nil || r.IssueNumber != 41 || r.IssueURL != "https://github.example.com/acme/feedback/issues/41" || r.IssueError != "" {
		t.Fatalf("report %+v, %v", r, err)
	}
}

// The issue names the platform by its configured brand, never Tapas.
func TestSyncNamesThePlatformByItsBrand(t *testing.T) {
	for _, tt := range []struct{ brand, want string }{{"", "PowerShift"}, {"Acme Hub | Labs", "Acme Hub"}} {
		f := newFixture(t)
		f.s = gapsync.New(gapsync.Config{
			Store:     f.db,
			GitHub:    config.GapGitHubCfg{Repository: "acme/feedback", APIURL: f.gh.srv.URL + "/", TokenFile: f.tokenFile(t)},
			PublicURL: "https://hub.example.com",
			BrandName: tt.brand,
			Now:       func() time.Time { return f.now },
		})
		f.report(t, "r1", store.GapAttachments{})
		if err := f.s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		body, _ := f.gh.filed()[0]["body"].(string)
		if !strings.Contains(body, "### In "+tt.want+"\n") || strings.Contains(body, "Tapas") {
			t.Errorf("brand %q: body does not name %q, or names Tapas:\n%s", tt.brand, tt.want, body)
		}
	}
}
