//go:build !local

package gateway_test

import (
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

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// slackNotes is Slack's Web API with one file, F0001, handed over once slow
// is closed. It keeps what each thread's note said was going on, each once.
type slackNotes struct {
	srv  *httptest.Server
	slow chan struct{}
	mu   sync.Mutex
	// thread is where each note is, by its ts.
	thread map[string]string
	said   map[string][]string
	first  map[string]time.Time
}

func newSlackNotes(t *testing.T) *slackNotes {
	s := &slackNotes{slow: make(chan struct{}), thread: map[string]string{}, said: map[string][]string{}, first: map[string]time.Time{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/files.info":
			fmt.Fprintf(w, `{"ok":true,"file":{"id":"F0001","name":"plan.txt","size":4,"url_private_download":"http://%s/dl/plan.txt","ims":["D0001"]}}`, r.Host)
			return
		case "/dl/plan.txt":
			<-s.slow
			io.WriteString(w, "plan")
			return
		}
		var in struct {
			TS, Thread_TS string
			Blocks        []struct {
				Elements []struct{ Text json.RawMessage }
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		defer s.mu.Unlock()
		if in.TS == "" {
			in.TS = fmt.Sprintf("1700000001.%06d", len(s.thread))
			s.thread[in.TS] = in.Thread_TS
		}
		line := ""
		for _, b := range in.Blocks {
			for _, e := range b.Elements {
				var text struct{ Text string }
				if json.Unmarshal(e.Text, &text) != nil {
					_ = json.Unmarshal(e.Text, &text.Text)
				}
				if strings.HasPrefix(text.Text, "Now: ") || strings.Contains(text.Text, "|Open in ") {
					line = strings.TrimSpace(line + " " + strings.SplitN(text.Text, "/chat/", 2)[0])
				}
			}
		}
		at := s.thread[in.TS]
		if said := s.said[at]; line != "" && (len(said) == 0 || said[len(said)-1] != line) {
			s.said[at] = append(said, line)
			if len(said) == 0 {
				s.first[at] = time.Now()
			}
		}
		fmt.Fprintf(w, `{"ok":true,"ts":%q}`, in.TS)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// until waits until the note in thread says line.
func (s *slackNotes) until(t *testing.T, thread, line string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		said := slices.Clone(s.said[thread])
		s.mu.Unlock()
		if len(said) > 0 && said[len(said)-1] == line {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the note said %q, want %q last", said, line)
		}
	}
}

// From the moment a message is taken its note says what is going on, through
// a file Slack is slow to hand over, a pod slow to start and a model that
// never says a word.
func TestTheSlackNoteSaysWhatIsGoingOnFromTheStart(t *testing.T) {
	t.Parallel()
	alice := apitest.LocalAlice()
	bridge := newFakeBridge(t, alice)
	bridge.stream, bridge.hold = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"start-step\"}\n\n", make(chan struct{})
	bridge.history = `{"id":"x","messages":[]}`
	slack := newSlackNotes(t)
	secretFile, tokenFile := filepath.Join(t.TempDir(), "signing-secret"), filepath.Join(t.TempDir(), "bot-token")
	for file, text := range map[string]string{secretFile: slackSecret, tokenFile: "xoxb-test-1"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := apitest.New(t, apitest.Options{
		PublicURL: "https://tapas.example.org", Files: &apitest.StubFilesLister{},
		AppAddr: func(context.Context, workload.Ref, int32) (string, error) {
			return strings.TrimPrefix(bridge.srv.URL, "http://"), nil
		},
		Slack: slackbot.Config{
			Enabled: true, SigningSecretFile: secretFile, BotTokenFile: tokenFile, TeamID: "T0001", Connector: "slack", SlackAPI: slack.srv.URL,
			StatusEvery: 10 * time.Millisecond,
		},
	}, chatTemplate(), chatApp(alice, "chat", "Starting"))
	f.LoginAlice()
	ctx := context.Background()
	conn, err := f.Db.Connectors().Create(ctx, model.Actor{Person: alice}, store.Connector{
		Slug: "slack", Name: "Slack", URL: "https://mcp.slack.example/mcp", Enabled: true, OAuthRegistration: "static",
		OAuthClientID: "client-1", AllowedGroups: []string{"*"},
		OAuthAuthorizeURL: "https://slack.com/oauth/v2_user/authorize", OAuthTokenURL: "https://slack.com/api/oauth.v2.user.access",
	}, func(string) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Db.ConnectorConnections().Put(ctx, model.Actor{Person: alice}, store.ConnectorConnection{
		ConnectorID: conn.ID, Subject: alice, ConnectedBy: alice, Resource: conn.URL, AccountTeam: "T0001", AccountUser: "U0001",
	}, conn.SignInBinding(), func(id string) ([]byte, []byte, error) { return []byte("sealed:" + id), nil, nil }); err != nil {
		t.Fatal(err)
	}
	send := func(event, ts string, files ...any) {
		body, _ := json.Marshal(map[string]any{"type": "event_callback", "team_id": "T0001", "event_id": event, "event": map[string]any{
			"type": "message", "channel_type": "im", "channel": "D0001", "user": "U0001", "text": "sum it up", "ts": ts, "files": files,
		}})
		sent := time.Now()
		slackSend(t, f, slackbot.Route, string(body))
		for deadline := sent.Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			slack.mu.Lock()
			first := slack.first[ts]
			slack.mu.Unlock()
			if !first.IsZero() || time.Now().After(deadline) {
				if first.IsZero() || first.Sub(sent) > time.Second {
					t.Errorf("the first note of %s came at %v, sent at %v", event, first, sent)
				}
				return
			}
		}
	}
	const cold, warm = "1700000000.000100", "1700000000.000200"
	const linked = " <https://tapas.example.org"
	send("Ev0001", cold, map[string]any{"id": "F0001"})
	slack.until(t, cold, "Now: Saving plan.txt")
	close(slack.slow)
	slack.until(t, cold, "Now: Starting the agent")
	apps, err := f.Db.Apps().List(ctx, alice, false)
	if err != nil || len(apps) != 1 {
		t.Fatalf("apps %+v, %v", apps, err)
	}
	now := apps[0]
	st := now.Status
	st.Phase = "Running"
	if err := f.Db.Apps().SetStatus(ctx, now.ID, now.Version, st); err != nil {
		t.Fatal(err)
	}
	slack.until(t, cold, "Now: Reading the message"+linked)
	send("Ev0002", warm)
	slack.until(t, warm, "Now: Reading the message"+linked)
	close(bridge.hold)
	slack.mu.Lock()
	defer slack.mu.Unlock()
	t.Logf("cold: %q, warm: %q", slack.said[cold], slack.said[warm])
}
