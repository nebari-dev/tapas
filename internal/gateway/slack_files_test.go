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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// A PDF sent to the Slack app goes through the chat's own upload path: it
// is saved in the sender's home, under the conversation's uploads, its
// text read by their chat app, and their chat gets both paths with the
// message, as a browser upload has them. One larger than chat.uploadBytes
// is never downloaded.
func TestASlackFileIsSavedAsAChatUpload(t *testing.T) {
	t.Parallel()
	alice := apitest.LocalAlice()
	bridge := newFakeBridge(t, alice)
	bridge.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"Read it.\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	addr := func(_ context.Context, ref workload.Ref, _ int32) (string, error) {
		if ref.Owner != alice {
			return "", fmt.Errorf("no pod for %s", ref.Owner)
		}
		return strings.TrimPrefix(bridge.srv.URL, "http://"), nil
	}
	var mu sync.Mutex
	var downloads, posts []string
	var slackURL string
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/files.info" && strings.Contains(string(raw), "F0001"):
			fmt.Fprintf(w, `{"ok":true,"file":{"id":"F0001","name":"report.pdf","size":9,"url_private_download":"%s/dl/report.pdf","ims":["D0001"]}}`, slackURL)
		case r.URL.Path == "/files.info" && strings.Contains(string(raw), "F0003"):
			fmt.Fprintf(w, `{"ok":true,"file":{"id":"F0003","name":"shot.png","size":9,"url_private_download":"%s/dl/shot.png","ims":["D0001"]}}`, slackURL)
		case r.URL.Path == "/chat.postMessage":
			var in struct{ Text string }
			_ = json.Unmarshal(raw, &in)
			mu.Lock()
			posts = append(posts, in.Text)
			mu.Unlock()
			io.WriteString(w, `{"ok":true,"ts":"1700000000.000200"}`)
		case r.URL.Path == "/files.info":
			fmt.Fprintf(w, `{"ok":true,"file":{"id":"F0002","name":"big.zip","size":2048,"url_private_download":"%s/dl/big.zip","ims":["D0001"]}}`, slackURL)
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			mu.Lock()
			downloads = append(downloads, r.URL.Path+" "+r.Header.Get("Authorization"))
			mu.Unlock()
			io.WriteString(w, "%PDF-1.7")
			io.WriteString(w, "\n")
		default:
			io.WriteString(w, `{"ok":true,"ts":"1700000000.000200"}`)
		}
	}))
	t.Cleanup(slack.Close)
	slackURL = slack.URL
	secretFile, tokenFile := filepath.Join(t.TempDir(), "signing-secret"), filepath.Join(t.TempDir(), "bot-token")
	for file, text := range map[string]string{secretFile: slackSecret, tokenFile: "xoxb-test-1"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	homes := &apitest.StubFilesLister{}
	f := apitest.New(t, apitest.Options{
		PublicURL: "https://tapas.example.org", AppAddr: addr, Files: homes, ChatUploadBytes: 1024,
		Slack: slackbot.Config{
			Enabled: true, SigningSecretFile: secretFile, BotTokenFile: tokenFile, TeamID: "T0001", Connector: "slack", SlackAPI: slack.URL,
		},
	}, chatTemplate(), chatApp(alice, "chat", "Running"))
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

	body, _ := json.Marshal(map[string]any{
		"type": "event_callback", "team_id": "T0001", "event_id": "Ev0001",
		"event": map[string]any{
			"type": "message", "subtype": "file_share", "channel_type": "im", "channel": "D0001", "user": "U0001", "text": "summarize this",
			"ts": "1700000000.000100", "files": []any{map[string]any{"id": "F0001"}, map[string]any{"id": "F0002"}},
		},
	})
	slackSend(t, f, slackbot.Route, string(body))

	var sent chatbridge.SendBody
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		bridge.mu.Lock()
		for i, got := range bridge.got {
			if strings.HasSuffix(got, "/messages") {
				_ = json.Unmarshal([]byte(bridge.body[i]), &sent)
			}
		}
		bridge.mu.Unlock()
		if sent.Text != "" || time.Now().After(deadline) {
			break
		}
	}
	mu.Lock()
	if len(downloads) != 1 || downloads[0] != "/dl/report.pdf Bearer xoxb-test-1" {
		t.Fatalf("downloaded %q, want report.pdf only, with the bot token", downloads)
	}
	mu.Unlock()
	if len(homes.Puts) != 1 || !strings.HasPrefix(homes.Puts[0], alice+":chat-uploads/") || !strings.HasSuffix(homes.Puts[0], "/report.pdf:1024:%PDF-1.7\n") {
		t.Fatalf("saved %q in the home", homes.Puts)
	}
	dir := strings.Split(homes.Puts[0], ":")[1]
	dir = dir[:strings.LastIndex(dir, "/")]
	if !strings.HasPrefix(sent.Text, "summarize this\n\n") ||
		!strings.Contains(sent.Text, "- \"big.zip\", sent by me: not saved.") ||
		!strings.HasSuffix(sent.Text, "Files in my home folder:\n- "+dir+"/report.pdf\n- "+dir+"/report.pdf.md") {
		t.Fatalf("the chat got %q", sent.Text)
	}

	// A picture is shown to the model; a chat whose model takes text only
	// gets it by path instead, and the person is told.
	bridge.mu.Lock()
	bridge.textOnly, bridge.got, bridge.body = true, nil, nil
	bridge.mu.Unlock()
	body, _ = json.Marshal(map[string]any{
		"type": "event_callback", "team_id": "T0001", "event_id": "Ev0002",
		"event": map[string]any{
			"type": "message", "subtype": "file_share", "channel_type": "im", "channel": "D0001", "user": "U0001", "text": "what is this?",
			"ts": "1700000000.000300", "files": []any{map[string]any{"id": "F0003"}},
		},
	})
	slackSend(t, f, slackbot.Route, string(body))
	told := false
	for deadline := time.Now().Add(10 * time.Second); !told && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		for _, p := range posts {
			told = told || strings.Contains(p, "The model cannot see images, so it opened them as files.")
		}
		mu.Unlock()
	}
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	var asked []chatbridge.SendBody
	for i, got := range bridge.got {
		if strings.HasSuffix(got, "/messages") {
			var b chatbridge.SendBody
			_ = json.Unmarshal([]byte(bridge.body[i]), &b)
			asked = append(asked, b)
		}
	}
	if !told || len(asked) != 2 || len(asked[0].Images) != 1 || !strings.HasSuffix(asked[0].Images[0], "/shot.png") || len(asked[1].Images) != 0 || asked[1].Text != asked[0].Text {
		t.Fatalf("told %v; the chat got %+v", told, asked)
	}
}
