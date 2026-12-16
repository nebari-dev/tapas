package gapsync_test

import (
	"cmp"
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
// status, when set, is its answer instead. Anything else is ignored, so a
// stray request (a port prober's GET /) is not counted.
type fakeGitHub struct {
	srv *httptest.Server

	mu     sync.Mutex
	issues []map[string]any
	auth   []string
	status int
	// htmlURL, when set, is the issue address answered.
	htmlURL string
	// listed and comments answer GET .../issues and .../issues/comments.
	listed, comments []map[string]any
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && (r.URL.Path == "/repos/acme/feedback/issues" || r.URL.Path == "/repos/acme/feedback/issues/comments") {
			g.mu.Lock()
			defer g.mu.Unlock()
			list := g.listed
			if strings.HasSuffix(r.URL.Path, "/comments") {
				list = g.comments
			}
			// Pages as GitHub gives them: per_page at a time, and a Link
			// to the next while there is more.
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			page, per = max(page, 1), cmp.Or(per, 30)
			from, to := min((page-1)*per, len(list)), min(page*per, len(list))
			if to < len(list) {
				q := r.URL.Query()
				q.Set("page", strconv.Itoa(page+1))
				w.Header().Set("Link", "<"+g.srv.URL+r.URL.Path+"?"+q.Encode()+`>; rel="next"`)
			}
			_ = json.NewEncoder(w).Encode(append([]map[string]any{}, list[from:to]...))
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
	cfg gapsync.Config
	s   *gapsync.Syncer
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: storetest.New(t), gh: newFakeGitHub(t), now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	tok := filepath.Join(t.TempDir(), "github-token")
	if err := os.WriteFile(tok, []byte("ghp-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.cfg = gapsync.Config{
		Store:     f.db,
		GitHub:    config.GapGitHubCfg{Repository: "acme/feedback", APIURL: f.gh.srv.URL + "/", TokenFile: tok, Labels: []string{"from-tapas"}},
		PublicURL: "https://tapas.example.com",
		Now:       func() time.Time { return f.now },
	}
	f.s = gapsync.New(f.cfg)
	return f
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

// fakeSlack answers POST /chat.postMessage and records each message's
// channel and text; answer, when set, is its JSON answer instead of ok.
type fakeSlack struct {
	srv *httptest.Server

	mu     sync.Mutex
	posts  []map[string]string
	auth   []string
	answer string
	// hang, when set, never answers.
	hang bool
}

func newFakeSlack(t *testing.T) *fakeSlack {
	s := &fakeSlack{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat.postMessage" {
			http.NotFound(w, r)
			return
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		hang := s.hang
		s.mu.Unlock()
		if hang {
			<-r.Context().Done()
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if s.answer != "" {
			io.WriteString(w, s.answer)
			return
		}
		channel, _ := in["channel"].(string)
		text, _ := in["text"].(string)
		s.posts = append(s.posts, map[string]string{"channel": channel, "text": text})
		s.auth = append(s.auth, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		io.WriteString(w, `{"ok":true,"channel":"C0123ABCD","ts":"1.2"}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *fakeSlack) posted() []map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]string(nil), s.posts...)
}

func (f *fixture) withSlack(t *testing.T, github bool) *fakeSlack {
	t.Helper()
	sl := newFakeSlack(t)
	tok := filepath.Join(t.TempDir(), "slack-bot-token")
	if err := os.WriteFile(tok, []byte("xoxb-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := f.cfg
	cfg.Slack = config.GapSlackCfg{Channel: "C0123ABCD", BotTokenFile: tok, APIURL: sl.srv.URL + "/"}
	cfg.RequestTimeout = 500 * time.Millisecond
	if !github {
		cfg.GitHub = config.GapGitHubCfg{}
	}
	f.s = gapsync.New(cfg)
	return sl
}

// Once filed, a report is announced once in the channel, linking its issue
// and the report in Tapas, with its title made plain text.
func TestSyncAnnouncesAFiledReportOnce(t *testing.T) {
	f := newFixture(t)
	sl := f.withSlack(t, true)
	r := store.GapReport{ID: "r1", Reporter: "alice", Kind: "bug", Title: "Save <!channel> & fail",
		Details: map[string]string{"happened": "x", "expected": "y"}, CreatedAt: f.now, Repository: "acme/feedback"}
	if err := f.db.GapReports().Create(ctx, model.Actor{Person: "alice"}, r, 10, f.now.Add(-time.Hour), store.GapAttachments{}); err != nil {
		t.Fatal(err)
	}
	f.gh.status = http.StatusBadGateway
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(sl.posted()); n != 0 {
		t.Fatalf("announced %d before the issue was filed", n)
	}
	f.gh.mu.Lock()
	f.gh.status = 0
	f.gh.mu.Unlock()
	f.now = f.now.Add(10 * time.Minute)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	got := sl.posted()
	if len(got) != 1 || got[0]["channel"] != "C0123ABCD" || sl.auth[0] != "xoxb-test-token" {
		t.Fatalf("posts %+v auth %v", got, sl.auth)
	}
	text := got[0]["text"]
	for _, want := range []string{"New bug report", "Save &lt;!channel&gt; &amp; fail", "https://github.example.com/acme/feedback/issues/41", "https://tapas.example.com/reports/r1"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q: %s", want, text)
		}
	}
	if err := f.s.Sync(ctx); err != nil || len(sl.posted()) != 1 {
		t.Fatalf("a second pass: %v, %d posts", err, len(sl.posted()))
	}
}

// Without a repository a report is announced at once, linking Tapas; a
// refusal from Slack is kept and tried again later.
func TestSyncAnnouncesWithoutGitHubAndRetries(t *testing.T) {
	f := newFixture(t)
	sl := f.withSlack(t, false)
	f.report(t, "r1", store.GapAttachments{})
	sl.answer = `{"ok":false,"error":"not_in_channel"}`
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); !strings.Contains(r.SlackError, "not_in_channel") || strings.Contains(r.SlackError, "xoxb") {
		t.Fatalf("after a refusal %+v", r)
	}
	sl.mu.Lock()
	sl.answer = ""
	sl.mu.Unlock()
	if err := f.s.Sync(ctx); err != nil || len(sl.posted()) != 0 {
		t.Fatalf("tried again at once: %v, %d", err, len(sl.posted()))
	}
	f.now = f.now.Add(10 * time.Minute)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sl.posted(); len(got) != 1 || !strings.Contains(got[0]["text"], "https://tapas.example.com/reports/r1") || strings.Contains(got[0]["text"], "github") {
		t.Fatalf("posts %+v", got)
	}
	if n := len(f.gh.filed()); n != 0 {
		t.Fatalf("filed %d issues without a repository", n)
	}
}

// A Slack that never answers holds a pass up for the request timeout only:
// the report records the failure and the rest of the loop goes on.
func TestSyncGivesUpOnASlackThatDoesNotAnswer(t *testing.T) {
	f := newFixture(t)
	sl := f.withSlack(t, false)
	sl.hang = true
	f.report(t, "r1", store.GapAttachments{})
	done := make(chan error, 1)
	go func() { done <- f.s.Sync(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pass waited on Slack")
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.SlackError == "" {
		t.Fatal("the failure was not recorded")
	}
}

// What happens on a filed report's issue reaches the report once: a
// comment, its closing, its labels (but those every issue gets). Issues
// of no report, and pull requests, are left alone.
func TestSyncFollowsTheIssuesOfReports(t *testing.T) {
	f := newFixture(t)
	f.report(t, "r1", store.GapAttachments{})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	at := f.now.Add(time.Hour).Format(time.RFC3339)
	f.gh.mu.Lock()
	f.gh.listed = []map[string]any{
		{"number": 41, "state": "closed", "state_reason": "completed", "updated_at": at,
			"labels": []map[string]any{{"name": "from-tapas"}, {"name": "fixed"}}},
		{"number": 99, "state": "closed", "updated_at": at},
		{"number": 41, "state": "open", "updated_at": at, "pull_request": map[string]any{"url": "x"}},
	}
	f.gh.comments = []map[string]any{
		{"id": 900, "issue_url": f.gh.srv.URL + "/repos/acme/feedback/issues/41", "body": "Fixed in the next release", "user": map[string]any{"login": "octo"}, "created_at": at},
		{"id": 901, "issue_url": f.gh.srv.URL + "/repos/acme/feedback/issues/99", "body": "not a report", "user": map[string]any{"login": "octo"}, "created_at": at},
	}
	f.gh.mu.Unlock()
	f.now = f.now.Add(2 * time.Hour)
	for range 2 {
		if err := f.s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ups, err := f.db.GapReports().Updates(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, u := range ups {
		got[u.Kind] = u.Author + ":" + u.Text
	}
	want := map[string]string{"comment": "octo:Fixed in the next release", "closed": ":completed", "labels": ":fixed"}
	if len(ups) != 3 || got["comment"] != want["comment"] || got["closed"] != want["closed"] || got["labels"] != want["labels"] {
		t.Fatalf("updates %+v, want %v", ups, want)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.IssueState != "closed" {
		t.Fatalf("issue state %q", r.IssueState)
	}
}

// Every page of changes is read: a burst of comments does not hide the
// ones after it.
func TestSyncReadsEveryPageOfComments(t *testing.T) {
	f := newFixture(t)
	f.report(t, "r1", store.GapAttachments{})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	at := f.now.Add(time.Hour).Format(time.RFC3339)
	f.gh.mu.Lock()
	for i := range 250 {
		f.gh.comments = append(f.gh.comments, map[string]any{"id": 1000 + i, "issue_url": f.gh.srv.URL + "/repos/acme/feedback/issues/41",
			"body": "comment " + strconv.Itoa(i), "user": map[string]any{"login": "someone"}, "created_at": at, "updated_at": at})
	}
	f.gh.mu.Unlock()
	f.now = f.now.Add(2 * time.Hour)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if ups, _ := f.db.GapReports().Updates(ctx, "r1"); len(ups) != 250 {
		t.Fatalf("%d updates, want 250", len(ups))
	}
}

// An issue is a report's only in the repository the report was filed in:
// after the repository changes, the new one's issue of the same number is
// not the old report's.
func TestSyncMatchesIssuesByRepositoryAndNumber(t *testing.T) {
	f := newFixture(t)
	old := store.GapReport{ID: "old", Reporter: "bob", Kind: "bug", Title: "t", Details: map[string]string{"happened": "h", "expected": "e"},
		CreatedAt: f.now.Add(-time.Minute), Repository: "acme/old-feedback"}
	if err := f.db.GapReports().Create(ctx, model.Actor{Person: "bob"}, old, 10, f.now.Add(-time.Hour), store.GapAttachments{}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GapReports().Issued(ctx, "old", 41, "https://github.example.com/acme/old-feedback/issues/41"); err != nil {
		t.Fatal(err)
	}
	f.report(t, "r1", store.GapAttachments{})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	at := f.now.Add(time.Hour).Format(time.RFC3339)
	f.gh.mu.Lock()
	f.gh.comments = []map[string]any{{"id": 7, "issue_url": f.gh.srv.URL + "/repos/acme/feedback/issues/41", "body": "hi", "user": map[string]any{"login": "octo"}, "created_at": at}}
	f.gh.mu.Unlock()
	f.now = f.now.Add(2 * time.Hour)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if ups, _ := f.db.GapReports().Updates(ctx, "old"); len(ups) != 0 {
		t.Fatalf("the old repository's report got %+v", ups)
	}
	if ups, _ := f.db.GapReports().Updates(ctx, "r1"); len(ups) != 1 {
		t.Fatalf("r1 got %+v", ups)
	}
}
