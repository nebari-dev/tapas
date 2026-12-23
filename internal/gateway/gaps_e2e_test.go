package gateway_test

import (
	"context"
	"encoding/json"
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
	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// e2eGitHub is a GitHub with one repository, acme/feedback: issues are
// created, listed, commented on and closed. With loseNext, the next issue
// is created but its answer is dropped.
type e2eGitHub struct {
	srv *httptest.Server

	mu       sync.Mutex
	issues   []map[string]any
	comments []map[string]any
	loseNext bool
}

func newE2EGitHub(t *testing.T) *e2eGitHub {
	g := &e2eGitHub{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/feedback/issues":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			n := len(g.issues) + 7
			// GitHub answers labels as objects.
			var labels []map[string]any
			for _, l := range in["labels"].([]any) {
				labels = append(labels, map[string]any{"name": l})
			}
			in["number"], in["state"], in["labels"] = n, "open", labels
			in["html_url"] = "https://github.example.com/acme/feedback/issues/" + strconv.Itoa(n)
			in["updated_at"] = "2026-12-15T09:00:00Z"
			g.issues = append(g.issues, in)
			if g.loseNext {
				g.loseNext = false
				if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
					conn.Close()
				}
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(in)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/feedback/issues":
			_ = json.NewEncoder(w).Encode(g.issues)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/feedback/issues/comments":
			_ = json.NewEncoder(w).Encode(g.comments)
		default:
			// A stray request (a port prober's GET /) changes nothing.
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

// comment adds a comment on issue n by login, at.
func (g *e2eGitHub) comment(n int, login, body string, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.comments = append(g.comments, map[string]any{"id": 500 + len(g.comments), "body": body, "user": map[string]any{"login": login},
		"issue_url": g.srv.URL + "/repos/acme/feedback/issues/" + strconv.Itoa(n), "created_at": at.Format(time.RFC3339), "updated_at": at.Format(time.RFC3339)})
}

// close closes issue n as completed, at.
func (g *e2eGitHub) close(n int, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, is := range g.issues {
		if is["number"] == n {
			is["state"], is["state_reason"], is["updated_at"] = "closed", "completed", at.Format(time.RFC3339)
		}
	}
}

func (g *e2eGitHub) created() []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]map[string]any(nil), g.issues...)
}

// e2eSlack is a Slack workspace with one channel: messages are posted and
// read back. With loseNext, the next message is posted but its answer is
// dropped.
type e2eSlack struct {
	srv *httptest.Server

	mu       sync.Mutex
	posts    []string
	loseNext bool
}

func newE2ESlack(t *testing.T) *e2eSlack {
	s := &e2eSlack{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/chat.postMessage":
			var in struct{ Channel, Text string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Channel != "C0123ABCD" || r.Header.Get("Authorization") != "Bearer xoxb-e2e" {
				_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
				return
			}
			s.posts = append(s.posts, in.Text)
			if s.loseNext {
				s.loseNext = false
				if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
					conn.Close()
				}
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"channel":"C0123ABCD","ts":"1.1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/conversations.history" && r.URL.Query().Get("channel") == "C0123ABCD":
			msgs := []map[string]string{}
			for _, p := range s.posts {
				msgs = append(msgs, map[string]string{"type": "message", "text": p})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": msgs})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *e2eSlack) posted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.posts...)
}

func secretFile(t *testing.T, name, value string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Report a gap from end to end, with fake GitHub and Slack servers: alice
// sends a bug with a screenshot and a reply from her chat; the controller
// files it as one issue and announces it once in Slack, even when both
// answers are lost on the way; then a comment and the issue's closing
// reach alice's report and her count of updates to see, until she opens
// it.
func TestGapReportFromTheFormToGitHubSlackAndBack(t *testing.T) {
	ctx := context.Background()
	f, bridges := chatFixtureOpts(t, func(o *apitest.Options) {
		o.GapReports, o.GapReviewers, o.GapRepository = true, []string{gapReviewers}, "acme/feedback"
	})
	bridges[apitest.LocalAlice()].history = gapChatHistory
	gh, slack := newE2EGitHub(t), newE2ESlack(t)
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	syncer := gapsync.New(gapsync.Config{
		Store:     f.Db,
		GitHub:    config.GapGitHubCfg{Repository: "acme/feedback", APIURL: gh.srv.URL + "/", TokenFile: secretFile(t, "github-token", "ghp-e2e"), Labels: []string{"from-the-hub"}},
		Slack:     config.GapSlackCfg{Channel: "C0123ABCD", BotTokenFile: secretFile(t, "slack-bot-token", "xoxb-e2e"), APIURL: slack.srv.URL + "/"},
		PublicURL: "https://hub.example.com",
		BrandName: "Acme Hub | Labs",
		Now:       func() time.Time { return now },
	})
	sync := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := syncer.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// alice sends the report from the form: a screenshot uploaded first,
	// then the report with it and the reply she reported from.
	alice := f.LoginAlice()
	up := uploadShot(f, alice, "empty-chart.png", screenshot(t))
	wantCode(t, "upload", up, http.StatusCreated)
	shot := apitest.Decode[gapFileView](t, up)
	w := f.Do("POST", "/api/gaps", strings.TrimSuffix(bugReport, "}")+`,"files":["`+shot.ID+`"],"chats":[{"conversation":"`+chatConv+`","title":"Saving a job","messages":["m2"]}]}`, alice)
	wantCode(t, "send", w, http.StatusCreated)
	report := apitest.Decode[struct {
		ID    string           `json:"id"`
		Chats []gapChatSummary `json:"chats"`
	}](t, w)

	// GitHub creates the issue but its answer is lost; the next pass finds
	// it instead of filing again. Then Slack posts but its answer is lost;
	// the next pass finds the message instead of posting again.
	gh.mu.Lock()
	gh.loseNext = true
	gh.mu.Unlock()
	slack.mu.Lock()
	slack.loseNext = true
	slack.mu.Unlock()
	sync(0)
	for range 3 {
		sync(10 * time.Minute)
	}

	issues := gh.created()
	if len(issues) != 1 {
		t.Fatalf("GitHub has %d issues, want 1", len(issues))
	}
	body, _ := issues[0]["body"].(string)
	for _, want := range []string{"An error toast", "https://hub.example.com/reports/" + report.ID, "1 screenshot",
		"[Chat 1](https://hub.example.com/reports/" + report.ID + "/chats/" + report.Chats[0].ID + "), 1 message", "### In Acme Hub"} {
		if !strings.Contains(body, want) {
			t.Errorf("the issue lacks %q:\n%s", want, body)
		}
	}
	// What stays behind the sign-in: the chat's words, its title, the
	// reporter's name and email.
	for _, hidden := range []string{"permission denied", "Saving a job", "alice", "Tapas"} {
		if strings.Contains(body, hidden) {
			t.Errorf("the issue holds %q:\n%s", hidden, body)
		}
	}
	posts := slack.posted()
	if len(posts) != 1 || !strings.Contains(posts[0], "https://github.example.com/acme/feedback/issues/7") ||
		!strings.Contains(posts[0], "<https://hub.example.com/reports/"+report.ID+"|Open the report in Acme Hub>") {
		t.Fatalf("Slack has %q, want one message linking the issue and the report", posts)
	}
	view := apitest.Decode[struct {
		Issue struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		} `json:"issue"`
	}](t, f.Do("GET", "/api/gaps/"+report.ID, "", alice))
	if view.Issue.Number != 7 || view.Issue.URL != "https://github.example.com/acme/feedback/issues/7" {
		t.Fatalf("the report's issue %+v", view.Issue)
	}

	// The team comments and closes the issue; both reach alice's report
	// and her count of updates to see, once.
	gh.comment(7, "bob", "Fixed in 1.3, thanks for the screenshot.", now.Add(time.Minute))
	gh.close(7, now.Add(2*time.Minute))
	sync(time.Hour)
	sync(time.Minute)
	unseen := apitest.Decode[[]gapUnseen](t, f.Do("GET", "/api/gaps/unseen", "", alice))
	if len(unseen) != 1 || unseen[0].ID != report.ID || unseen[0].Updates != 2 {
		t.Fatalf("alice's updates to see %+v, want 2 on her report", unseen)
	}
	got := apitest.Decode[struct {
		Issue struct {
			State string `json:"state"`
		} `json:"issue"`
		Updates []struct {
			Kind, Author, Text string
			Seen               bool
		} `json:"updates"`
	}](t, f.Do("GET", "/api/gaps/"+report.ID, "", alice))
	if got.Issue.State != "closed" || len(got.Updates) != 2 || got.Updates[0].Kind != "comment" || got.Updates[0].Author != "bob" ||
		got.Updates[0].Text != "Fixed in 1.3, thanks for the screenshot." || got.Updates[1].Kind != "closed" || got.Updates[1].Text != "completed" {
		t.Fatalf("the report %+v", got)
	}
	wantCode(t, "seen", f.Do("POST", "/api/gaps/"+report.ID+"/seen", "", alice), http.StatusNoContent)
	if n := len(apitest.Decode[[]gapUnseen](t, f.Do("GET", "/api/gaps/unseen", "", alice))); n != 0 {
		t.Fatalf("%d reports with updates to see after opening it, want 0", n)
	}
	if n, p := len(gh.created()), len(slack.posted()); n != 1 || p != 1 {
		t.Fatalf("after following the issue: %d issues, %d messages, want 1 and 1", n, p)
	}
}
