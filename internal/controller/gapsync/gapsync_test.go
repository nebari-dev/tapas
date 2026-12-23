package gapsync_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
// and drops the connection before answering. Anything else is ignored, so
// a stray request (a port prober's GET /) is not counted.
type fakeGitHub struct {
	srv *httptest.Server

	mu     sync.Mutex
	issues []map[string]any
	auth   []string
	status int
	lose   bool
	// htmlURL, when set, is the issue address answered.
	htmlURL string
	// listed and comments answer GET .../issues and .../issues/comments;
	// with no listed, GET .../issues lists the issues filed.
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
			} else if list == nil {
				for i, in := range g.issues {
					n := i + 41
					list = append(list, map[string]any{"number": n, "title": in["title"], "body": in["body"], "state": "open",
						"html_url":   "https://github.example.com/acme/feedback/issues/" + strconv.Itoa(n),
						"created_at": "2026-12-15T09:00:00Z", "updated_at": "2026-12-15T09:00:00Z"})
				}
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
		if g.lose {
			// Filed, but the answer never arrives.
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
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
	cfg gapsync.Config
	s   *gapsync.Syncer
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: storetest.New(t), gh: newFakeGitHub(t), now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	tok := f.tokenFile(t)
	f.cfg = gapsync.Config{
		Store:     f.db,
		GitHub:    config.GapGitHubCfg{Repository: "acme/feedback", APIURL: f.gh.srv.URL + "/", TokenFile: tok, Labels: []string{"from-tapas"}},
		PublicURL: "https://tapas.example.com",
		Now:       func() time.Time { return f.now },
	}
	f.s = gapsync.New(f.cfg)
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
	// lose posts the message and drops the connection before answering.
	lose bool
	// history, when set, is the answer to conversations.history instead
	// of the messages posted.
	history string
	// read is the channels conversations.history was asked for.
	read []string
}

func newFakeSlack(t *testing.T) *fakeSlack {
	s := &fakeSlack{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/conversations.history" {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.read = append(s.read, r.URL.Query().Get("channel"))
			w.Header().Set("Content-Type", "application/json")
			if s.history != "" {
				io.WriteString(w, s.history)
				return
			}
			msgs := []map[string]string{}
			for i := len(s.posts) - 1; i >= 0; i-- {
				msgs = append(msgs, map[string]string{"type": "message", "text": s.posts[i]["text"], "ts": strconv.Itoa(i+1) + ".0"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": msgs, "has_more": false})
			return
		}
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
		if s.lose {
			// Posted, but the answer never arrives.
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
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

// Slack posting the message but its answer being lost does not announce
// the report twice: before trying again the syncer reads the channel and
// finds its message by the report's link.
func TestSyncDoesNotAnnounceTwiceWhenSlacksAnswerIsLost(t *testing.T) {
	f := newFixture(t)
	sl := f.withSlack(t, false)
	f.report(t, "r1", store.GapAttachments{})
	sl.lose = true
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.SlackError == "" {
		t.Fatalf("after the lost answer %+v", r)
	}
	sl.mu.Lock()
	sl.lose = false
	sl.mu.Unlock()
	for range 2 {
		f.now = f.now.Add(10 * time.Minute)
		if err := f.s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(sl.posted()); n != 1 {
		t.Fatalf("posted %d messages, want 1", n)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); r.SlackError != "" {
		t.Fatalf("the report still records a failure: %+v", r)
	}
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if len(sl.read) == 0 || sl.read[0] != "C0123ABCD" {
		t.Fatalf("read channels %v", sl.read)
	}
}

// When the channel cannot be read to check for an earlier message (the
// bot lacks the history scope), nothing is posted again: the reason is
// recorded and the check is tried later.
func TestSyncDoesNotPostAgainWithoutReadingTheChannel(t *testing.T) {
	f := newFixture(t)
	sl := f.withSlack(t, false)
	f.report(t, "r1", store.GapAttachments{})
	sl.lose = true
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	sl.mu.Lock()
	sl.lose = false
	sl.history = `{"ok":false,"error":"missing_scope"}`
	sl.mu.Unlock()
	f.now = f.now.Add(10 * time.Minute)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(sl.posted()); n != 1 {
		t.Fatalf("posted %d messages, want 1", n)
	}
	if r, _ := f.db.GapReports().Get(ctx, "r1"); !strings.Contains(r.SlackError, "missing_scope") || !strings.Contains(r.SlackError, "channels:history") {
		t.Fatalf("the failure does not say what the bot needs: %q", r.SlackError)
	}
}

// The Slack message names the platform by its brand, never Tapas.
func TestSyncAnnouncesWithTheBrand(t *testing.T) {
	f := newFixture(t)
	f.cfg.BrandName = "Acme Hub | Labs"
	sl := f.withSlack(t, true)
	f.report(t, "r1", store.GapAttachments{})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	got := sl.posted()
	if len(got) != 1 || !strings.Contains(got[0]["text"], "|Open the report in Acme Hub>") || strings.Contains(got[0]["text"], "Tapas") {
		t.Fatalf("posts %+v", got)
	}
}

// An edited comment changes the reporter's copy and shows as new again;
// a second read of the same text changes nothing.
func TestSyncReflectsAnEditedComment(t *testing.T) {
	f := newFixture(t)
	f.report(t, "r1", store.GapAttachments{})
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	comment := func(body, updated string) {
		f.gh.mu.Lock()
		defer f.gh.mu.Unlock()
		f.gh.comments = []map[string]any{{"id": 900, "issue_url": f.gh.srv.URL + "/repos/acme/feedback/issues/41", "body": body,
			"user": map[string]any{"login": "octo"}, "created_at": f.now.Add(time.Hour).Format(time.RFC3339), "updated_at": updated}}
	}
	comment("Fixed in 1.2", f.now.Add(time.Hour).Format(time.RFC3339))
	f.now = f.now.Add(2 * time.Hour)
	if err := f.s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GapReports().MarkSeen(ctx, "r1", f.now); err != nil {
		t.Fatal(err)
	}
	comment("Fixed in 1.3, not 1.2", f.now.Add(time.Hour).Format(time.RFC3339))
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
	if len(ups) != 1 || ups[0].Text != "Fixed in 1.3, not 1.2" || ups[0].Seen {
		t.Fatalf("updates %+v, want the edited comment, unseen", ups)
	}
	if unseen, _ := f.db.GapReports().Unseen(ctx, "alice"); len(unseen) != 1 || unseen[0].Count != 1 {
		t.Fatalf("unseen %+v", unseen)
	}
}

// With a retention set, a report whose issue was closed longer ago than
// it is deleted, with what is attached; an open one, or one closed more
// recently, stays. Without one nothing is deleted.
func TestSyncDeletesReportsClosedLongerThanTheRetention(t *testing.T) {
	for _, tt := range []struct {
		name      string
		retention time.Duration
		after     time.Duration
		gone      bool
	}{
		{"off", 0, 400 * 24 * time.Hour, false},
		{"closed more recently", 30 * 24 * time.Hour, 29 * 24 * time.Hour, false},
		{"closed longer ago", 30 * 24 * time.Hour, 31 * 24 * time.Hour, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.cfg.Retention = tt.retention
			f.s = gapsync.New(f.cfg)
			f.report(t, "r1", store.GapAttachments{})
			// Filed after r1 (issues are filed oldest first, then by id), as #42.
			f.report(t, "z-open", store.GapAttachments{})
			if err := f.s.Sync(ctx); err != nil {
				t.Fatal(err)
			}
			closedAt := f.now.Add(time.Hour)
			f.gh.mu.Lock()
			f.gh.listed = []map[string]any{{"number": 41, "state": "closed", "state_reason": "completed", "updated_at": closedAt.Format(time.RFC3339)}}
			f.gh.mu.Unlock()
			f.now = closedAt.Add(time.Minute)
			if err := f.s.Sync(ctx); err != nil {
				t.Fatal(err)
			}
			f.gh.mu.Lock()
			f.gh.listed = []map[string]any{}
			f.gh.mu.Unlock()
			f.now = closedAt.Add(tt.after)
			if err := f.s.Sync(ctx); err != nil {
				t.Fatal(err)
			}
			_, err := f.db.GapReports().Get(ctx, "r1")
			if gone := errors.Is(err, store.ErrNotFound); gone != tt.gone {
				t.Fatalf("r1 deleted = %v, want %v (%v)", gone, tt.gone, err)
			}
			if _, err := f.db.GapReports().Get(ctx, "z-open"); err != nil {
				t.Fatalf("the open report: %v", err)
			}
		})
	}
}
