//go:build !local

package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// slackJobs is jobPlans with alice's chat reached from Slack: a message to it
// proposes a job, as pi does, and sent is all that Slack was sent.
type slackJobs struct {
	*jobPlans
	slack  *slackFake
	bridge *fakeBridge
	chat   *model.App
	mu     sync.Mutex
	sent   []string
}

func newSlackJobs(t *testing.T) *slackJobs {
	t.Helper()
	alice, bob := apitest.LocalAlice(), apitest.PersonID("bob")
	f := &slackJobs{slack: newSlackFake(t), bridge: newFakeBridge(t, alice), chat: chatApp(alice, "chat", "Running")}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.sent = append(f.sent, string(body))
		f.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		f.slack.srv.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(api.Close)
	dir := t.TempDir()
	secretFile, tokenFile := filepath.Join(dir, "signing-secret"), filepath.Join(dir, "bot-token")
	for file, text := range map[string]string{secretFile: slackSecret, tokenFile: "xoxb-test-1"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tpl := chatTemplate()
	tpl.Spec.AgentDeploy, tpl.Spec.AgentModel = true, true
	f.jobPlans = newJobPlansOpts(t, func(o *apitest.Options) {
		o.PublicURL = "https://tapas.example.org"
		o.AppAddr = func(_ context.Context, ref workload.Ref, _ int32) (string, error) {
			if ref.Owner != alice {
				return "", fmt.Errorf("no pod for %s", ref.Owner)
			}
			return strings.TrimPrefix(f.bridge.srv.URL, "http://"), nil
		}
		o.Slack = slackbot.Config{
			Enabled: true, SigningSecretFile: secretFile, BotTokenFile: tokenFile, TeamID: "T0001", Connector: "slack", SlackAPI: api.URL,
		}
	}, tpl, f.chat)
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
	return f
}

// ask has alice's chat answer a Slack message by proposing the job nightly-sync
// with cron and the environment env, through its own token, and returns the plan's id once
// its card is posted. The card's buttons are in f.slack.buttons.
func (f *slackJobs) ask(t *testing.T, event, cron, env string) string {
	t.Helper()
	var plan struct{ PlanID string }
	f.bridge.mu.Lock()
	f.bridge.onMessage = func(string) string {
		job := `{"displayName": "Nightly sync", "template": "lab", "engine": "command", "command": "python sync.py", ` +
			`"schedule": {"cron": "` + cron + `", "timeZone": "Europe/London"}, "env": [` + env + `]}`
		param, err := json.Marshal(map[string]any{"job": json.RawMessage(job), "calls": []string{"fake__echo"}})
		if err != nil {
			t.Error(err)
		}
		res, text := callTool(t, f.connect(t, f.AppToken(f.chat, token.ScopeReadWrite)), "propose_plan", map[string]any{
			"action": actions.JobConnectors, "target": "nightly-sync", "params": map[string]any{"job": string(param), "words": "Syncs the records."},
		})
		if res.IsError || json.Unmarshal([]byte(text), &plan) != nil {
			t.Errorf("propose_plan: %s", text)
		}
		return fmt.Sprintf("data: {\"type\":\"start\"}\n\n"+
			"data: {\"type\":\"tool-output-available\",\"toolCallId\":\"c1\",\"output\":{},\"toolMetadata\":{\"tapas\":{\"kind\":\"approval\",\"planId\":%q}}}\n\n"+
			"data: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"I asked for it.\"}\n\n"+
			"data: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n", plan.PlanID)
	}
	f.bridge.mu.Unlock()
	f.slack.mu.Lock()
	n := len(f.slack.posts)
	clear(f.slack.buttons)
	f.slack.mu.Unlock()
	slackDM(t, f.Fixture, event, "U0001", "every Monday, sync the records")
	f.slack.waitPosts(t, n+3)
	return plan.PlanID
}

// button is the value of the card's button action; "" when it has none.
func (f *slackJobs) button(action string) string {
	f.slack.mu.Lock()
	defer f.slack.mu.Unlock()
	return f.slack.buttons[action]
}

// waitSent waits for Slack to be sent something with text in it.
func (f *slackJobs) waitSent(t *testing.T, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		f.mu.Lock()
		sent := slices.Clone(f.sent)
		f.mu.Unlock()
		if slices.ContainsFunc(sent, func(s string) bool { return strings.Contains(s, text) }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Slack was never sent %q, but\n%s", text, strings.Join(sent, "\n"))
		}
	}
}

func (f *slackJobs) plan(t *testing.T, id string) plans.Plan {
	t.Helper()
	p, err := (&plans.Service{DB: f.Db}).Get(context.Background(), apitest.LocalAlice(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const mondays = "0 9 * * 1"

// A scheduled job asked for in Slack is approved there: its card shows it
// whole, only its owner's press counts, and the press writes the job with the
// planned schedule and calls, once.
func TestAScheduledJobIsApprovedOnItsSlackCard(t *testing.T) {
	t.Parallel()
	alice := apitest.LocalAlice()
	f := newSlackJobs(t)
	id := f.ask(t, "Ev0001", mondays, "")
	for _, s := range []string{
		"Create the job Nightly sync and let it call Fake", "Syncs the records.", "Every Monday at 09:00 (Europe/London)", "python sync.py",
		"Its runs make the calls below without asking you again.", "Fake: echo (reads)",
	} {
		f.waitSent(t, s)
	}
	approve := f.button(slackbot.ApproveAction)
	if approve == "" || f.button(slackbot.DenyAction) == "" {
		t.Fatalf("buttons %v", f.slack.buttons)
	}
	n := len(f.slack.waitPosts(t, 3))
	slackPress(t, f.Fixture, "U0002", slackbot.ApproveAction, approve)
	f.slack.waitPosts(t, n+1) // bob is told, and
	if p := f.plan(t, id); p.State != plans.Pending || f.storedJob(t, alice, "nightly-sync").ID != "" {
		t.Fatalf("bob decided alice's plan: %s", p.State)
	}

	slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, approve)
	f.waitSent(t, "Approved: Create the job Nightly sync and let it call Fake")
	j := f.storedJob(t, alice, "nightly-sync")
	if j.Spec.Schedule == nil || j.Spec.Schedule.Cron != mondays || j.Spec.Schedule.TimeZone != "Europe/London" || !slices.Equal(j.Spec.Command, []string{"python", "sync.py"}) {
		t.Fatalf("job %+v", j.Spec)
	}
	if c := j.Connectors; c == nil || len(c.Calls) != 1 || c.Calls[0].Tool != "fake__echo" || c.Calls[0].ConnectorID != f.conn.ID || c.Calls[0].Mode != "read" ||
		c.Plan == "" || c.ProposedBy != "chat" || c.ApprovedBy != alice || len(c.Rules) != 0 {
		t.Fatalf("grant %+v", j.Connectors)
	}

	// A second press writes nothing more.
	slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, approve)
	time.Sleep(200 * time.Millisecond)
	if again := f.storedJob(t, alice, "nightly-sync"); again.Version != j.Version {
		t.Errorf("a second press wrote the job again: version %d, was %d", again.Version, j.Version)
	}

	// Its new schedule is one more card, from what to what.
	f.ask(t, "Ev0002", "30 8 * * 2", "")
	f.waitSent(t, "Change the job Nightly sync and let it call Fake")
	f.waitSent(t, `"Before:","type":"text"},{"text":" Every Monday at 09:00 (Europe/London)\n    ","type":"text"},{"style":{"bold":true},"text":"After:","type":"text"},{"text":" Every Tuesday at 08:30 (Europe/London)"`)
	f.waitSent(t, "It may make the same calls already.")
	slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, f.button(slackbot.ApproveAction))
	f.waitSent(t, "Approved: Change the job Nightly sync and let it call Fake")
	if j := f.storedJob(t, alice, "nightly-sync"); j.Spec.Schedule.Cron != "30 8 * * 2" || j.Connectors == nil {
		t.Errorf("job %+v", j)
	}
}

// Deny on the card, a job changed since its card, a plan withdrawn, and a job
// too long for a card each write nothing.
func TestAScheduledJobIsNotWrittenFromItsSlackCard(t *testing.T) {
	t.Parallel()
	alice, ctx := apitest.LocalAlice(), context.Background()
	t.Run("denied", func(t *testing.T) {
		t.Parallel()
		f := newSlackJobs(t)
		id := f.ask(t, "Ev0001", mondays, "")
		slackPress(t, f.Fixture, "U0001", slackbot.DenyAction, f.button(slackbot.DenyAction))
		f.waitSent(t, "Denied: Create the job Nightly sync and let it call Fake")
		slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, f.button(slackbot.ApproveAction))
		time.Sleep(200 * time.Millisecond)
		if p := f.plan(t, id); p.State != plans.Rejected || f.storedJob(t, alice, "nightly-sync").ID != "" {
			t.Errorf("plan %s", p.State)
		}
	})
	t.Run("changed since", func(t *testing.T) {
		t.Parallel()
		f := newSlackJobs(t)
		f.ask(t, "Ev0001", mondays, "")
		slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, f.button(slackbot.ApproveAction))
		f.waitSent(t, "Approved: Create")
		id := f.ask(t, "Ev0002", "30 8 * * 2", "")
		j := f.storedJob(t, alice, "nightly-sync")
		if _, err := f.Db.Jobs().UpdateSpec(ctx, model.Actor{Person: alice}, j.ID, j.Version, func(j *model.Job) error {
			j.Spec.Command = []string{"python", "other.py"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, f.button(slackbot.ApproveAction))
		f.waitSent(t, "Approved, but it failed: Change the job Nightly sync")
		if j := f.storedJob(t, alice, "nightly-sync"); j.Spec.Schedule.Cron != mondays || j.Spec.Command[1] != "other.py" {
			t.Errorf("job %+v", j.Spec)
		}
		if p := f.plan(t, id); p.State != plans.Failed {
			t.Errorf("plan %s", p.State)
		}
	})
	t.Run("withdrawn", func(t *testing.T) {
		t.Parallel()
		f := newSlackJobs(t)
		id := f.ask(t, "Ev0001", mondays, "")
		if ok, err := (&plans.Service{DB: f.Db}).WithdrawPending(ctx, alice, id, "no longer waited for"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		slackPress(t, f.Fixture, "U0001", slackbot.ApproveAction, f.button(slackbot.ApproveAction))
		time.Sleep(200 * time.Millisecond)
		if p := f.plan(t, id); p.State != plans.Failed || f.storedJob(t, alice, "nightly-sync").ID != "" {
			t.Errorf("plan %s", p.State)
		}
	})
	t.Run("too long", func(t *testing.T) {
		t.Parallel()
		f := newSlackJobs(t)
		f.ask(t, "Ev0001", mondays, `{"name": "NOTE", "value": "`+strings.Repeat("a", 3000)+`"}`)
		if f.button(slackbot.ApproveAction) != "" || f.button(slackbot.DenyAction) == "" {
			t.Errorf("buttons %v", f.slack.buttons)
		}
		f.waitSent(t, "The job is too long for a card.")
	})
}
