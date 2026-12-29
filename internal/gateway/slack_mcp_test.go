//go:build !local

package gateway_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

const slackSecret = "signing-secret-1"

// slackFake is Slack's Web API: it keeps the messages the app posts.
type slackFake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	posts []string
	// buttons are the values of the buttons posted, by action.
	buttons map[string]string
}

func newSlackFake(t *testing.T) *slackFake {
	s := &slackFake{buttons: map[string]string{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text   string
			Blocks []struct {
				Elements []struct{ Action_ID, Value string }
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.HasSuffix(r.URL.Path, "/chat.postMessage") {
			s.mu.Lock()
			s.posts = append(s.posts, in.Text)
			for _, b := range in.Blocks {
				for _, e := range b.Elements {
					s.buttons[e.Action_ID] = e.Value
				}
			}
			s.mu.Unlock()
		}
		io.WriteString(w, `{"ok":true,"ts":"1700000000.000200"}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// waitPosts waits up to ten seconds for n posts and returns them.
func (s *slackFake) waitPosts(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.mu.Lock()
		got := append([]string(nil), s.posts...)
		s.mu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			if len(got) < n {
				t.Fatalf("posted %q, want %d posts", got, n)
			}
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// slackDM delivers a direct message from Slack user user of T0001, signed
// as Slack signs it.
func slackDM(t *testing.T, f *apitest.Fixture, eventID, user, text string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"type": "event_callback", "team_id": "T0001", "event_id": eventID,
		"event": map[string]any{"type": "message", "channel_type": "im", "channel": "D0001", "user": user, "text": text, "ts": "1700000000.000100"},
	})
	slackSend(t, f, slackbot.Route, string(body))
}

// slackPress delivers Slack user user's press of the button action with value.
func slackPress(t *testing.T, f *apitest.Fixture, user, action, value string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{
		"type": "block_actions", "team": map[string]any{"id": "T0001"}, "user": map[string]any{"id": user, "team_id": "T0001"},
		"channel": map[string]any{"id": "D0001"}, "message": map[string]any{"ts": "1700000000.000200", "thread_ts": "1700000000.000100", "user": "U0BOT"},
		"actions": []any{map[string]any{"action_id": action, "value": value}},
	})
	slackSend(t, f, slackbot.InteractionsRoute, "payload="+url.QueryEscape(string(b)))
}

func slackSend(t *testing.T, f *apitest.Fixture, route, body string) {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	m := hmac.New(sha256.New, []byte(slackSecret))
	m.Write([]byte("v0:" + ts + ":" + body))
	r := httptest.NewRequest("POST", route, strings.NewReader(body))
	r.Header.Set("X-Slack-Request-Timestamp", ts)
	r.Header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(m.Sum(nil)))
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %s", route, w.Code, w.Body)
	}
}

// A Slack direct message runs in its sender's own chat, as them and never
// as an admin, through the gateway's real chat path: a change the agent
// makes from it is a plan only that person can approve, with its button, and
// another person's Slack account reaches only their own chat.
func TestASlackMessageRunsAsItsSenderAndItsChangesWaitForApproval(t *testing.T) {
	t.Parallel()
	alice, bob := apitest.LocalAlice(), apitest.PersonID("bob")
	bridges := map[string]*fakeBridge{alice: newFakeBridge(t, alice), bob: newFakeBridge(t, bob)}
	addr := func(_ context.Context, ref workload.Ref, _ int32) (string, error) {
		b, ok := bridges[ref.Owner]
		if !ok {
			return "", fmt.Errorf("no pod for %s", ref.Owner)
		}
		return strings.TrimPrefix(b.srv.URL, "http://"), nil
	}
	slack := newSlackFake(t)
	secretFile, tokenFile := filepath.Join(t.TempDir(), "signing-secret"), filepath.Join(t.TempDir(), "bot-token")
	for file, text := range map[string]string{secretFile: slackSecret, tokenFile: "xoxb-test-1"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	aliceChat := chatApp(alice, "chat", "Running")
	f := apitest.New(t, apitest.Options{
		Mcp: true, PublicURL: "https://tapas.example.org", AppAddr: addr, People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})},
		Slack: slackbot.Config{
			Enabled: true, SigningSecretFile: secretFile, BotTokenFile: tokenFile, TeamID: "T0001", Connector: "slack", SlackAPI: slack.srv.URL,
		},
	}, chatTemplate(), aliceChat, chatApp(bob, "chat", "Running"), gatewaytest.Template("streamlit", "streamlit"), apitest.RunningSalesOf(alice))
	aliceSession := f.LoginAlice() // alice, an admin, has signed in
	mcpSrv := httptest.NewServer(f.Srv)
	t.Cleanup(mcpSrv.Close)

	ctx := context.Background()
	conn, err := f.Db.Connectors().Create(ctx, model.Actor{Person: alice}, store.Connector{
		Slug: "slack", Name: "Slack", URL: "https://mcp.slack.example/mcp", Enabled: true, OAuthRegistration: "static",
		OAuthClientID: "client-1", AllowedGroups: []string{"*"},
		OAuthAuthorizeURL: "https://slack.com/oauth/v2_user/authorize", OAuthTokenURL: "https://slack.com/api/oauth.v2.user.access",
	}, func(string) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	for person, user := range map[string]string{alice: "U0001", bob: "U0002"} {
		if _, err := f.Db.ConnectorConnections().Put(ctx, model.Actor{Person: person}, store.ConnectorConnection{
			ConnectorID: conn.ID, Subject: person, ConnectedBy: person, Resource: conn.URL, AccountTeam: "T0001", AccountUser: user,
		}, conn.SignInBinding(), func(id string) ([]byte, []byte, error) { return []byte("sealed:" + id), nil, nil }); err != nil {
			t.Fatal(err)
		}
	}

	// Alice's chat does what pi would: it calls a write tool with her chat
	// app's own token, and answers with the plan the call became.
	var plan struct{ PlanID, State string }
	bridges[alice].onMessage = func(string) string {
		c := sdk.NewClient(&sdk.Implementation{Name: "pi", Version: "1"}, nil)
		base := &http.Transport{}
		defer base.CloseIdleConnections()
		cs, err := c.Connect(ctx, &sdk.StreamableClientTransport{
			Endpoint: mcpSrv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{f.AppToken(aliceChat, token.ScopeReadWrite), base}}, MaxRetries: -1,
		}, nil)
		if err != nil {
			t.Error(err)
			return ""
		}
		defer cs.Close()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "stop_workspace", Arguments: map[string]any{"name": "sales"}})
		if err != nil || res.IsError || json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &plan) != nil {
			t.Errorf("stop_workspace: %v %+v", err, res)
			return ""
		}
		return fmt.Sprintf("data: {\"type\":\"start\"}\n\n"+
			"data: {\"type\":\"tool-output-available\",\"toolCallId\":\"c1\",\"output\":{},\"toolMetadata\":{\"tapas\":{\"kind\":\"approval\",\"planId\":%q}}}\n\n"+
			"data: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"I asked to stop sales.\"}\n\n"+
			"data: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n", plan.PlanID)
	}
	slackDM(t, f, "Ev0001", "U0001", "stop the sales app")
	posts := slack.waitPosts(t, 3)

	if got := bridges[bob].requests(); len(got) != 0 {
		t.Fatalf("alice's Slack message reached bob's chat: %v", got)
	}
	aliceGot := bridges[alice].requests()
	if len(aliceGot) != 1 || !strings.HasPrefix(aliceGot[0], "POST /v1/conversations/") || bridges[alice].body[0] != `{"text":"stop the sales app"}` {
		t.Fatalf("alice's chat got %v %v", aliceGot, bridges[alice].body)
	}
	// The plan is alice's, and waits for her in the browser.
	if w := f.Do("GET", "/api/plans/"+plan.PlanID, "", aliceSession); w.Code != http.StatusOK || plan.State != "awaiting_approval" ||
		apitest.Decode[struct{ State string }](t, w).State != store.PlanPending {
		t.Fatalf("alice's plan: %d %s", w.Code, w.Body)
	}
	if f.GetWorkspace(alice, "sales").Paused {
		t.Fatal("a Slack message stopped the app")
	}
	if posts[0] != "Working on it." || !strings.HasPrefix(posts[1], "Stop Sales: <https://tapas.example.org/approvals/"+plan.PlanID+"|") || !strings.HasPrefix(posts[2], "I asked to stop sales.") {
		t.Fatalf("posted %q", posts)
	}
	// Bob pressing alice's button does nothing; alice's own press stops the app.
	slackPress(t, f, "U0002", slackbot.ApproveAction, slack.buttons[slackbot.ApproveAction])
	if posts := slack.waitPosts(t, 4); f.GetWorkspace(alice, "sales").Paused || strings.Contains(posts[3], "Approved") {
		t.Fatalf("bob approved alice's plan: %q", posts)
	}
	slackPress(t, f, "U0001", slackbot.ApproveAction, slack.buttons[slackbot.ApproveAction])
	for deadline := time.Now().Add(5 * time.Second); !f.GetWorkspace(alice, "sales").Paused; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("alice's approval in Slack did not stop the app")
		}
	}
	var decided bool
	for deadline := time.Now().Add(5 * time.Second); !decided && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		rows, err := f.Db.Audit().List(ctx, 50)
		if err != nil {
			t.Fatal(err)
		}
		decided = slices.ContainsFunc(rows, func(e store.AuditEvent) bool {
			return e.Actor == alice && strings.Contains(string(e.Detail), `"decided_in":"slack"`)
		})
	}
	if !decided {
		t.Fatal("the audit log does not say the plan was decided in Slack")
	}

	// Bob's Slack account reaches bob's chat only.
	bridges[bob].stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"Hi bob\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	slackDM(t, f, "Ev0002", "U0002", "hello")
	slack.waitPosts(t, 6)
	if got := bridges[alice].requests(); len(got) != 1 {
		t.Fatalf("bob's Slack message reached alice's chat: %v", got)
	}
	if got := bridges[bob].requests(); len(got) != 1 || bridges[bob].body[0] != `{"text":"hello"}` {
		t.Fatalf("bob's chat got %v", got)
	}
}
