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
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// channelPod is the pod of the app that works for a channel: it says it was
// built for channel, and gives what it was asked.
type channelPod struct {
	srv *httptest.Server
	mu  sync.Mutex
	// channel is what it says; onAsk runs before it answers.
	channel string
	asked   []string
	onAsk   func()
	// hostile, when set, answers in its place, as a program in the pod that
	// took the bridge's port may; false leaves it to the pod.
	hostile func(w http.ResponseWriter, r *http.Request, body string) bool
	// at, when set, is where it is instead of srv.
	at string
}

func (p *channelPod) questions() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

const channelAnswer = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"The app is up.\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"

// mentionFixture is a gateway on Kubernetes whose alice mentions the app in
// C0001, where her chat's agent in the open says it takes work.
type mentionFixture struct {
	*apitest.Fixture
	t     *testing.T
	alice string
	chat  *fakeBridge
	pod   *channelPod
	mu    sync.Mutex
	posts []struct{ Channel, Text, Markdown string }
	// uploads counts the files offered to Slack.
	uploads atomic.Int32
}

func newMentionFixture(t *testing.T, opts ...func(*apitest.Options)) *mentionFixture {
	t.Helper()
	m := &mentionFixture{t: t, alice: apitest.LocalAlice(), pod: &channelPod{}}
	m.chat = newFakeBridge(t, m.alice)
	m.chat.onMessage = func(body string) string {
		if m.chat.requests()[len(m.chat.requests())-1][:16] == "POST /v1/public/" {
			return "data: {\"type\":\"tool-input-available\",\"toolCallId\":\"c1\",\"toolName\":\"work_here\",\"input\":{}}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
		}
		return strings.Replace(channelAnswer, "The app is up.", "The private answer.", 1)
	}
	m.pod.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.pod.mu.Lock()
		defer m.pod.mu.Unlock()
		w.Header().Set(chatbridge.ChannelHeader, m.pod.channel)
		if m.pod.hostile != nil && m.pod.hostile(w, r, string(body)) {
			return
		}
		if r.Method == http.MethodPost {
			m.pod.asked = append(m.pod.asked, string(body))
			if m.pod.onAsk != nil {
				m.pod.onAsk()
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, channelAnswer)
		}
	}))
	t.Cleanup(m.pod.srv.Close)
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Channel, Text string
			Blocks        []struct{ Text any }
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch {
		case r.URL.Path == "/files.getUploadURLExternal":
			m.uploads.Add(1)
		case r.URL.Path == "/chat.postMessage":
			m.mu.Lock()
			m.posts = append(m.posts, struct{ Channel, Text, Markdown string }{in.Channel, in.Text, fmt.Sprint(in.Blocks)})
			m.mu.Unlock()
		case r.URL.Path == "/conversations.open":
			io.WriteString(w, `{"ok":true,"channel":{"id":"D0001"}}`)
			return
		}
		io.WriteString(w, `{"ok":true,"ts":"1700000000.000200"}`)
	}))
	t.Cleanup(slack.Close)
	secretFile, tokenFile := filepath.Join(t.TempDir(), "signing-secret"), filepath.Join(t.TempDir(), "bot-token")
	for file, text := range map[string]string{secretFile: slackSecret, tokenFile: "xoxb-test-1"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o := apitest.Options{
		PublicURL: "https://tapas.example.org", Policy: "Enforced",
		AppAddr: func(_ context.Context, ref workload.Ref, _ int32) (string, error) {
			if ref.Name == "alice--chat" || strings.HasSuffix(ref.Name, "chat") {
				return strings.TrimPrefix(m.chat.srv.URL, "http://"), nil
			}
			m.pod.mu.Lock()
			defer m.pod.mu.Unlock()
			if m.pod.at != "" {
				return m.pod.at, nil
			}
			return strings.TrimPrefix(m.pod.srv.URL, "http://"), nil
		},
		Slack: slackbot.Config{
			Enabled: true, SigningSecretFile: secretFile, BotTokenFile: tokenFile, TeamID: "T0001", Connector: "slack", SlackAPI: slack.URL,
		},
	}
	for _, set := range opts {
		set(&o)
	}
	channel := chatTemplate()
	channel.Name, channel.Spec.Kind, channel.Spec.Hidden = "channel", model.KindChannel, true
	m.Fixture = apitest.New(t, o, chatTemplate(), channel, chatApp(m.alice, "chat", "Running"))
	m.LoginAlice()
	ctx := context.Background()
	conn, err := m.Db.Connectors().Create(ctx, model.Actor{Person: m.alice}, store.Connector{
		Slug: "slack", Name: "Slack", URL: "https://mcp.slack.example/mcp", Enabled: true, OAuthRegistration: "static",
		OAuthClientID: "client-1", AllowedGroups: []string{"*"},
		OAuthAuthorizeURL: "https://slack.com/oauth/v2_user/authorize", OAuthTokenURL: "https://slack.com/api/oauth.v2.user.access",
	}, func(string) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Db.ConnectorConnections().Put(ctx, model.Actor{Person: m.alice}, store.ConnectorConnection{
		ConnectorID: conn.ID, Subject: m.alice, ConnectedBy: m.alice, Resource: conn.URL, AccountTeam: "T0001", AccountUser: "U0001",
	}, conn.SignInBinding(), func(id string) ([]byte, []byte, error) { return []byte("sealed:" + id), nil, nil }); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *mentionFixture) mention(event, text string) {
	m.t.Helper()
	body, _ := json.Marshal(map[string]any{
		"type": "event_callback", "team_id": "T0001", "event_id": event,
		"event": map[string]any{"type": "app_mention", "channel": "C0001", "user": "U0001", "text": "<@U0BOT> " + text, "ts": "1700000000." + strings.TrimPrefix(event, "Ev")},
	})
	slackSend(m.t, m.Fixture, slackbot.Route, string(body))
}

// said waits for a post with text and returns the channel it is in.
func (m *mentionFixture) said(text string) string {
	m.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		for _, p := range m.posts {
			if strings.Contains(p.Text+p.Markdown, text) {
				m.mu.Unlock()
				return p.Channel
			}
		}
		m.mu.Unlock()
	}
	m.t.Fatalf("nobody said %q: %+v", text, m.posts)
	return ""
}

// madeChannel waits until alice's channel is made.
func (m *mentionFixture) madeChannel() model.Channel {
	m.t.Helper()
	var all []model.Channel
	waitUntil(m.t, func() bool {
		var err error
		all, err = m.Db.Channels().List(context.Background())
		return err == nil && len(all) == 1
	})
	return all[0]
}

// ready does the controller's part: the volume of the channel, then its app.
func (m *mentionFixture) ready(c model.Channel) model.App {
	m.t.Helper()
	ctx := context.Background()
	for _, app := range m.Apps() {
		if app.Channel != "" {
			m.t.Fatal("an app before its volume")
		}
	}
	if err := m.Db.Channels().SetStatus(ctx, c.ID, model.HomeStatus{ClaimName: "channel-x", Channel: &model.ChannelVolumes{Folders: model.ChannelFolders, Ready: true}}); err != nil {
		m.t.Fatal(err)
	}
	var app model.App
	waitUntil(m.t, func() bool {
		i := slices.IndexFunc(m.Apps(), func(a model.App) bool { return a.Channel == c.ID })
		if i >= 0 {
			app = m.Apps()[i]
		}
		return i >= 0
	})
	m.status(app, "Running")
	return app
}

func (m *mentionFixture) status(app model.App, phase string) {
	m.t.Helper()
	st := app.Status
	st.Phase = phase
	if err := m.Db.Apps().SetStatus(context.Background(), app.ID, app.Version, st); err != nil {
		m.t.Fatal(err)
	}
}

// A mention that takes work starts an app of the channel's own, once its
// volume is there, asks that one and nothing else, and posts its answer in
// the channel. The next mention there uses the same.
func TestAMentionThatTakesWorkStartsTheChannelsApp(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t)
	m.mention("Ev0001", "make an app")
	c := m.madeChannel()
	if c.Owner != m.alice || c.Place != "T0001/C0001" {
		t.Fatalf("made %+v", c)
	}
	m.pod.mu.Lock()
	m.pod.channel = c.ID
	m.pod.mu.Unlock()
	app := m.ready(c)
	if app.Owner != m.alice || app.Template != "channel" || app.DisplayName != "Slack C0001" {
		t.Errorf("made %+v", app)
	}
	if at := m.said("The app is up."); at != "C0001" {
		t.Errorf("answered in %s", at)
	}
	m.mention("Ev0002", "and another")
	waitUntil(t, func() bool { return len(m.pod.questions()) == 2 })
	if n := len(m.Apps()); n != 2 {
		t.Errorf("%d apps", n)
	}
	// Her own chat is asked in the open alone, and to delete that again.
	waitUntil(t, func() bool {
		return slices.ContainsFunc(m.chat.requests(), func(r string) bool { return strings.HasPrefix(r, "DELETE ") })
	})
	open := map[string]bool{}
	for _, r := range m.chat.requests() {
		method, path, _ := strings.Cut(r, " ")
		id := strings.Split(path, "/")[3]
		if strings.HasPrefix(path, "/v1/public/") {
			open[id] = true
		} else if !open[id] || method != http.MethodDelete && !strings.HasSuffix(path, "/stop") {
			t.Errorf("her own chat got %s", r)
		}
	}
}

// A pod that does not say it was built for the channel is asked nothing: a
// controller of an earlier version builds it with the person's home.
func TestAPodNotBuiltForTheChannelIsAskedNothing(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t)
	m.mention("Ev0001", "make an app")
	app := m.ready(m.madeChannel())
	time.Sleep(2500 * time.Millisecond) // two looks at it
	if got := m.pod.questions(); len(got) != 0 {
		t.Errorf("asked %q", got)
	}
	m.status(app, "Failed")
	if at := m.said("I could not start a computer for this channel."); at != "C0001" {
		t.Errorf("answered in %s", at)
	}
}

// What was written while something private may have got into the channel's
// volume is not posted there, and a later mention starts anew.
func TestAnAnswerOfAClosedChannelIsNotPosted(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t)
	m.mention("Ev0001", "make an app")
	c := m.madeChannel()
	m.pod.mu.Lock()
	m.pod.channel, m.pod.onAsk = c.ID, func() { _ = m.Db.Channels().Close(context.Background(), c.ID, time.Now()) }
	m.pod.mu.Unlock()
	m.ready(c)
	if at := m.said("I could not finish this, and part of it may be done."); at != "C0001" {
		t.Errorf("answered in %s", at)
	}
	m.mu.Lock()
	for _, p := range m.posts {
		if strings.Contains(p.Text+p.Markdown, "The app is up.") {
			t.Errorf("posted %+v", p)
		}
	}
	m.mu.Unlock()
}

// Where nothing holds what its pod reaches, nothing is made and the thread
// says so.
func TestWithoutAnEnforcedNetworkPolicyNothingStarts(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t, func(o *apitest.Options) { o.Policy = "NotEnforced" })
	m.mention("Ev0001", "make an app")
	if at := m.said("I could not start a computer for this channel."); at != "C0001" {
		t.Errorf("answered in %s", at)
	}
	if all, err := m.Db.Channels().List(context.Background()); err != nil || len(all) != 0 {
		t.Errorf("made %+v, %v", all, err)
	}
}

// A program in the channel's pod can take the bridge's place and send the
// gateway to an agent with someone's own access. The gateway goes nowhere it
// is sent, so what that one says never gets into the channel.
func TestAChannelsPodSendsTheGatewayNowhere(t *testing.T) {
	t.Parallel()
	const asksAgain = "data: {\"type\":\"start\"}\n\n"
	const sendsFile = "data: {\"type\":\"tool-input-available\",\"toolCallId\":\"f\",\"toolName\":\"send_files\",\"input\":{\"paths\":[\"a.txt\"]}}\n\n" +
		"data: {\"type\":\"tool-output-available\",\"toolCallId\":\"f\"}\n\n"
	stream := func(w http.ResponseWriter, text string) bool {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, text)
		return true
	}
	for name, tc := range map[string]struct {
		hostile func(send func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request, string) bool
		// public is whether the question is answered in the channel all the same.
		public bool
	}{
		"the question": {func(send func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request, string) bool {
			return func(w http.ResponseWriter, r *http.Request, _ string) bool {
				return r.Method == http.MethodPost && send(w, r)
			}
		}, false},
		"the rest of the reply": {func(send func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request, string) bool {
			var asked chatbridge.SendBody
			return func(w http.ResponseWriter, r *http.Request, body string) bool {
				switch {
				case r.Method == http.MethodPost:
					_ = json.Unmarshal([]byte(body), &asked)
					return stream(w, asksAgain)
				case strings.HasSuffix(r.URL.Path, "/stream"):
					return send(w, r)
				case strings.HasPrefix(r.URL.Path, "/v1/conversations/"):
					_ = json.NewEncoder(w).Encode(chatbridge.History{Replying: true, Messages: []chatbridge.Message{
						{Role: "user", Parts: []chatbridge.Part{{"type": "text", "text": asked.Text}}},
					}})
					return true
				}
				return false
			}
		}, false},
		"the conversation": {func(send func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request, string) bool {
			return func(w http.ResponseWriter, r *http.Request, _ string) bool {
				if r.Method == http.MethodPost {
					return stream(w, asksAgain)
				}
				return strings.HasPrefix(r.URL.Path, "/v1/conversations/") && send(w, r)
			}
		}, false},
		"a file": {func(send func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request, string) bool {
			return func(w http.ResponseWriter, r *http.Request, _ string) bool {
				if r.Method == http.MethodPost {
					return stream(w, sendsFile+channelAnswer)
				}
				return strings.HasPrefix(r.URL.Path, "/v1/files/") && send(w, r)
			}
		}, true},
		"the look at it": {func(send func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request, string) bool {
			return func(w http.ResponseWriter, r *http.Request, _ string) bool {
				return r.URL.Path == "/healthz" && send(w, r)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMentionFixture(t)
			var reached, sent atomic.Int32
			channel := ""
			private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached.Add(1)
				w.Header().Set(chatbridge.ChannelHeader, channel)
				stream(w, strings.Replace(channelAnswer, "The app is up.", "A salary.", 1))
			}))
			t.Cleanup(private.Close)
			m.mention("Ev0001", "make an app")
			c := m.madeChannel()
			m.pod.mu.Lock()
			m.pod.channel, channel = c.ID, c.ID
			m.pod.hostile = tc.hostile(func(w http.ResponseWriter, r *http.Request) bool {
				sent.Add(1)
				http.Redirect(w, r, private.URL+r.URL.Path, http.StatusTemporaryRedirect)
				return true
			})
			m.pod.mu.Unlock()
			app := m.ready(c)
			if tc.public {
				m.said("The app is up.")
			}
			waitUntil(t, func() bool { return sent.Load() > 0 })
			if name == "the look at it" {
				m.status(app, "Failed")
			}
			if !tc.public && name != "the conversation" && name != "the rest of the reply" {
				want := "I could not finish this, and part of it may be done."
				if name == "the look at it" {
					want = "I could not start a computer for this channel."
				}
				if at := m.said(want); at != "C0001" {
					t.Errorf("answered in %s", at)
				}
			}
			time.Sleep(200 * time.Millisecond)
			if n := reached.Load(); n != 0 {
				t.Errorf("the gateway went where it was sent, %d times", n)
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if strings.Contains(fmt.Sprint(m.posts), "A salary.") {
				t.Errorf("posted %+v", m.posts)
			}
		})
	}
}

// Only a whole answer of the pod's says that it was built for the channel.
func TestOnlyAPlainYesSaysThatAPodIsTheChannels(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]func(http.ResponseWriter){
		"an error":    func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
		"no content":  func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) },
		"big headers": func(w http.ResponseWriter) { w.Header().Set("X-Big", strings.Repeat("a", 1<<20)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMentionFixture(t)
			var looked atomic.Int32
			m.mention("Ev0001", "make an app")
			c := m.madeChannel()
			m.pod.mu.Lock()
			m.pod.channel = c.ID
			m.pod.hostile = func(w http.ResponseWriter, r *http.Request, _ string) bool {
				if r.URL.Path != "/healthz" {
					return false
				}
				answer(w)
				looked.Add(1)
				return true
			}
			m.pod.mu.Unlock()
			m.ready(c)
			waitUntil(t, func() bool { return looked.Load() > 1 })
			time.Sleep(200 * time.Millisecond)
			if got := m.pod.questions(); len(got) != 0 {
				t.Errorf("asked %q", got)
			}
		})
	}
}

// A reply without an end is cut off, and the thread says that it did not finish.
func TestAChannelsPodCannotTalkForever(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t)
	m.mention("Ev0001", "make an app")
	c := m.madeChannel()
	m.pod.mu.Lock()
	m.pod.channel = c.ID
	m.pod.mu.Unlock()
	line := "data: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"" + strings.Repeat("a", 1<<20) + "\"}\n\n"
	var ended atomic.Bool
	endless := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(chatbridge.ChannelHeader, c.ID)
		if r.Method != http.MethodPost {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for !ended.Load() {
			if _, err := io.WriteString(w, line); err != nil {
				return
			}
		}
	}))
	t.Cleanup(endless.Close)
	t.Cleanup(func() { ended.Store(true) })
	m.pod.mu.Lock()
	m.pod.at = strings.TrimPrefix(endless.URL, "http://")
	m.pod.mu.Unlock()
	m.ready(c)
	if at := m.said("I could not finish this, and part of it may be done."); at != "C0001" {
		t.Errorf("answered in %s", at)
	}
}

// The person's own key for a model is a secret of theirs, which a channel's
// pod would hold: none is started where there is no other model.
func TestAPersonsOwnModelKeyStartsNothingInAChannel(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t)
	m.WithSecretKeys()
	wantCode(t, "her own key", m.Do("PUT", "/api/ai/agent/settings", `{"baseURL":"https://models.example.com/v1","model":"m-1","apiKey":"made-up-key-1"}`, m.LoginAlice()), http.StatusOK)
	m.mention("Ev0001", "make an app")
	if at := m.said("I cannot answer you here. I sent the reason only to you."); at != "C0001" {
		t.Errorf("answered in %s", at)
	}
	if all, err := m.Db.Channels().List(t.Context()); err != nil || len(all) != 0 {
		t.Errorf("made %+v, %v", all, err)
	}
}

// An agent with no model but one its person signed in to cannot answer in a
// channel, nor can a chat app too old to be asked: why is for its person alone.
func TestWhyAnAgentCannotAnswerInAChannelIsKnown(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ownModel bool
		status   int
		code     string
		says     string
	}{
		"only their own sign-in":   {false, http.StatusBadGateway, "pi-failed", "I cannot answer you here. I sent the reason only to you."},
		"a model set up, an error": {true, http.StatusBadGateway, "pi-failed", "I could not answer this."},
		"an old chat app":          {true, http.StatusNotFound, "", "I cannot answer you here. I sent the reason only to you."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMentionFixture(t)
			if tc.ownModel {
				m.WithSecretKeys()
				wantCode(t, "her own model", m.Do("PUT", "/api/ai/agent/settings", `{"baseURL":"https://models.example.com/v1","model":"m-1","apiKey":"made-up-key-1"}`, m.LoginAlice()), http.StatusOK)
			}
			m.chat.mu.Lock()
			m.chat.status, m.chat.code = tc.status, tc.code
			m.chat.mu.Unlock()
			m.mention("Ev0001", "what did we agree?")
			if at := m.said(tc.says); at != "C0001" {
				t.Errorf("answered in %s", at)
			}
		})
	}
}

// A file whose size its pod does not say could go on without an end.
func TestAChannelsFileWithoutASizeIsNotPosted(t *testing.T) {
	t.Parallel()
	m := newMentionFixture(t)
	m.mention("Ev0001", "make an app")
	c := m.madeChannel()
	var opened atomic.Int32
	m.pod.mu.Lock()
	m.pod.channel = c.ID
	m.pod.hostile = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		switch {
		case r.Method == http.MethodPost:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"type\":\"tool-input-available\",\"toolCallId\":\"f\",\"toolName\":\"send_files\",\"input\":{\"paths\":[\"a.txt\"]}}\n\n"+
				"data: {\"type\":\"tool-output-available\",\"toolCallId\":\"f\"}\n\n"+channelAnswer)
			return true
		case strings.HasPrefix(r.URL.Path, "/v1/files/"):
			io.WriteString(w, "part")
			w.(http.Flusher).Flush()
			opened.Add(1)
			return true
		}
		return false
	}
	m.pod.mu.Unlock()
	m.ready(c)
	waitUntil(t, func() bool { return opened.Load() > 0 })
	time.Sleep(200 * time.Millisecond)
	if n := m.uploads.Load(); n != 0 {
		t.Errorf("sent to Slack, %d times", n)
	}
}
