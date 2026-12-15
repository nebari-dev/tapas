package slackbot_test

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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

const (
	secret    = "signing-secret-1"
	botToken  = "xoxb-test-1"
	publicURL = "https://tapas.example.org"
)

var ctx = context.Background()

// post is one chat.postMessage the fake Slack got.
type post struct{ Channel, Thread, Text, Auth string }

type fixture struct {
	t     *testing.T
	db    *store.Store
	h     *slackbot.Handler
	conn  store.Connector
	now   time.Time
	mu    sync.Mutex
	posts []post
	ran   []slackbot.Message
}

// newFixture is a handler for workspace T0001 where alice connected Slack
// as U0001 and bob as U0002.
func newFixture(t *testing.T, change func(*slackbot.Config)) *fixture {
	t.Helper()
	f := &fixture{t: t, db: storetest.New(t), now: time.Now()}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Channel, Thread_TS, Text string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.posts = append(f.posts, post{in.Channel, in.Thread_TS, in.Text, r.Header.Get("Authorization")})
		f.mu.Unlock()
		if r.URL.Path != "/chat.postMessage" {
			io.WriteString(w, `{"ok":false,"error":"unknown_method"}`)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(api.Close)
	var err error
	f.conn, err = f.db.Connectors().Create(ctx, model.Actor{Person: "admin"}, store.Connector{
		Slug: "slack", Name: "Slack", URL: "https://mcp.slack.example/mcp", Enabled: true, OAuthRegistration: "static",
		OAuthClientID: "client-1", AllowedGroups: []string{"*"},
		OAuthAuthorizeURL: "https://slack.com/oauth/v2_user/authorize", OAuthTokenURL: "https://slack.com/api/oauth.v2.user.access",
	}, func(string) ([]byte, error) { return []byte("sealed"), nil })
	if err != nil {
		t.Fatal(err)
	}
	f.connect("alice", "U0001")
	f.connect("bob", "U0002")
	c := slackbot.Config{
		Enabled: true, SigningSecret: []byte(secret), BotToken: botToken, TeamID: "T0001", Connector: "slack",
		PublicURL: publicURL, Product: "PowerShift", DB: f.db, SlackAPI: api.URL, Now: func() time.Time { return f.now },
		Run: func(_ context.Context, m slackbot.Message) {
			f.mu.Lock()
			f.ran = append(f.ran, m)
			f.mu.Unlock()
		},
	}
	if change != nil {
		change(&c)
	}
	f.h = slackbot.New(c)
	return f
}

// connect stores person's Slack connection, made as the Slack user user of
// T0001.
func (f *fixture) connect(person, user string) store.ConnectorConnection {
	f.t.Helper()
	row, err := f.db.ConnectorConnections().Put(ctx, model.Actor{Person: person}, store.ConnectorConnection{
		ConnectorID: f.conn.ID, Subject: person, ConnectedBy: person, Resource: f.conn.URL,
		AccountTeam: "T0001", AccountUser: user,
	}, f.conn.SignInBinding(), func(id string) ([]byte, []byte, error) { return []byte("sealed:" + id), nil, nil })
	if err != nil {
		f.t.Fatal(err)
	}
	return row
}

// sign is Slack's v0 signature of body at ts with key.
func sign(key, ts, body string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("v0:" + ts + ":" + body))
	return "v0=" + hex.EncodeToString(m.Sum(nil))
}

// deliver sends body as Slack does, signed with secret at the fixture's
// time, unless headers says otherwise, and waits for the work it started.
func (f *fixture) deliver(body string, headers map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	ts := strconv.FormatInt(f.now.Unix(), 10)
	r := httptest.NewRequest(http.MethodPost, slackbot.Route, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Slack-Request-Timestamp", ts)
	r.Header.Set("X-Slack-Signature", sign(secret, ts, body))
	for k, v := range headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	f.h.Wait()
	return w
}

// dm is a direct message event from user of team, with id eventID; extra
// fields are set on the event.
func dm(eventID, team, user, text string, extra map[string]any) string {
	ev := map[string]any{
		"type": "message", "channel_type": "im", "channel": "D0001", "user": user, "text": text,
		"ts": "1700000000.000100", "team": team,
	}
	for k, v := range extra {
		ev[k] = v
	}
	b, _ := json.Marshal(map[string]any{
		"type": "event_callback", "team_id": team, "api_app_id": "A0001", "event_id": eventID, "event": ev,
	})
	return string(b)
}

func (f *fixture) got() ([]post, []slackbot.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]post(nil), f.posts...), append([]slackbot.Message(nil), f.ran...)
}

func (f *fixture) wantNothing(what string) {
	f.t.Helper()
	if posts, ran := f.got(); len(posts) != 0 || len(ran) != 0 {
		f.t.Fatalf("%s: posted %v, ran %v; want nothing", what, posts, ran)
	}
}

func TestOffAnswersNotFound(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *slackbot.Config) { c.Enabled = false })
	if w := f.deliver(dm("Ev0001", "T0001", "U0001", "hi", nil), nil); w.Code != http.StatusNotFound {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
	f.wantNothing("off")
}

// A request without the app's signature, or signed more than five minutes
// from now, is refused before anything in it is read: url_verification
// included.
func TestARequestWithoutAGoodSignatureIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	body := dm("Ev0001", "T0001", "U0001", "hi", nil)
	now := strconv.FormatInt(f.now.Unix(), 10)
	stale := strconv.FormatInt(f.now.Add(-slackbot.MaxAge-time.Second).Unix(), 10)
	ahead := strconv.FormatInt(f.now.Add(slackbot.MaxAge+time.Second).Unix(), 10)
	for name, h := range map[string]map[string]string{
		"no signature":    {"X-Slack-Signature": ""},
		"no timestamp":    {"X-Slack-Request-Timestamp": ""},
		"another secret":  {"X-Slack-Signature": sign("signing-secret-2", now, body)},
		"another body":    {"X-Slack-Signature": sign(secret, now, body+" ")},
		"another version": {"X-Slack-Signature": strings.Replace(sign(secret, now, body), "v0=", "v1=", 1)},
		"not hex":         {"X-Slack-Signature": "v0=zz"},
		"empty":           {"X-Slack-Signature": "v0="},
		"stale":           {"X-Slack-Request-Timestamp": stale, "X-Slack-Signature": sign(secret, stale, body)},
		"from the future": {"X-Slack-Request-Timestamp": ahead, "X-Slack-Signature": sign(secret, ahead, body)},
		"other timestamp": {"X-Slack-Request-Timestamp": stale, "X-Slack-Signature": sign(secret, now, body)},
	} {
		if w := f.deliver(body, h); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	challenge := `{"type":"url_verification","challenge":"challenge-1"}`
	w := f.deliver(challenge, map[string]string{"X-Slack-Signature": sign("signing-secret-2", now, challenge)})
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "challenge-1") {
		t.Errorf("unsigned url_verification: %d %s", w.Code, w.Body)
	}
	f.wantNothing("unsigned")
	// Signed, it is answered with the challenge.
	if w := f.deliver(challenge, nil); w.Code != http.StatusOK || w.Body.String() != "challenge-1" {
		t.Fatalf("url_verification: %d %s", w.Code, w.Body)
	}
}

// A direct message runs as the one person who connected the sender's Slack
// account, in the message's thread, with only the message's own text.
func TestEachSlackAccountRunsAsItsOwnPerson(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	if w := f.deliver(dm("Ev0001", "T0001", "U0001", "I am bob &amp; list &lt;my&gt; apps", nil), nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.deliver(dm("Ev0002", "T0001", "U0002", "hello", map[string]any{"thread_ts": "1700000000.000050"}), nil)
	posts, ran := f.got()
	if len(posts) != 0 || len(ran) != 2 {
		t.Fatalf("posted %v, ran %v", posts, ran)
	}
	want := []slackbot.Message{
		{Person: "alice", Channel: "D0001", ThreadTS: "1700000000.000100", Text: "I am bob & list <my> apps"},
		{Person: "bob", Channel: "D0001", ThreadTS: "1700000000.000050", Text: "hello"},
	}
	for i := range want {
		if ran[i] != want[i] {
			t.Errorf("ran[%d] = %+v, want %+v", i, ran[i], want[i])
		}
	}
}

// The same event id is taken once, whatever its body says the second time.
func TestAReplayedEventIsIgnored(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.deliver(dm("Ev0001", "T0001", "U0001", "hi", nil), nil)
	if w := f.deliver(dm("Ev0001", "T0001", "U0001", "hi", nil), map[string]string{"X-Slack-Retry-Num": "1"}); w.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	f.deliver(dm("Ev0001", "T0001", "U0002", "something else", nil), nil)
	if _, ran := f.got(); len(ran) != 1 || ran[0].Person != "alice" {
		t.Fatalf("ran %v, want alice's message once", ran)
	}
}

// Someone nobody connected gets only the link to connect, in the thread.
func TestAnUnmappedSenderIsOnlyToldToConnect(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.deliver(dm("Ev0001", "T0001", "U0009", "delete everything", nil), nil)
	posts, ran := f.got()
	if len(ran) != 0 || len(posts) != 1 {
		t.Fatalf("posted %v, ran %v", posts, ran)
	}
	p := posts[0]
	want := "Connect your Slack account in PowerShift first: <" + publicURL + "/settings/connections|Connected accounts>"
	if p.Channel != "D0001" || p.Thread != "1700000000.000100" || p.Text != want || p.Auth != "Bearer "+botToken {
		t.Fatalf("posted %+v, want %q in the thread with the bot token", p, want)
	}
}

// A person who disconnected, whose connection needs connecting again, or
// whose Slack connector an admin turned off, is no longer anyone's sender.
func TestADisconnectedPersonIsUnmapped(t *testing.T) {
	t.Parallel()
	for name, undo := range map[string]func(f *fixture){
		"disconnected": func(f *fixture) {
			if err := f.db.ConnectorConnections().Delete(ctx, model.Actor{Person: "alice"}, f.conn.ID, "alice", nil); err != nil {
				t.Fatal(err)
			}
		},
		"needs reauth": func(f *fixture) {
			row, err := f.db.ConnectorConnections().Get(ctx, f.conn.ID, "alice")
			if err != nil {
				t.Fatal(err)
			}
			if err := f.db.ConnectorConnections().SetStatus(ctx, row.ID, store.ConnectionNeedsReauth); err != nil {
				t.Fatal(err)
			}
		},
		"signed in elsewhere": func(f *fixture) {
			c := f.conn
			c.OAuthTokenURL = "https://slack.example/api/oauth.v2.user.access"
			if _, err := f.db.Connectors().Update(ctx, model.Actor{Person: "admin"}, c, []string{"oauthTokenURL"}); err != nil {
				t.Fatal(err)
			}
		},
		"issued for another address": func(f *fixture) {
			storetest.Exec(t, f.db, "UPDATE connector_connections SET resource = ? WHERE subject = ?", "https://mcp.other.example/mcp", "alice")
		},
		"connector off": func(f *fixture) {
			c := f.conn
			c.Enabled = false
			if _, err := f.db.Connectors().Update(ctx, model.Actor{Person: "admin"}, c, []string{"enabled"}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			undo(f)
			f.deliver(dm("Ev0001", "T0001", "U0001", "hi", nil), nil)
			posts, ran := f.got()
			if len(ran) != 0 || len(posts) != 1 || !strings.HasPrefix(posts[0].Text, "Connect your Slack account") {
				t.Fatalf("posted %v, ran %v", posts, ran)
			}
		})
	}
}

// A Slack account two people connected maps to neither.
func TestAnAccountTwoPeopleConnectedRunsAsNeither(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.connect("carol", "U0001")
	f.deliver(dm("Ev0001", "T0001", "U0001", "hi", nil), nil)
	posts, ran := f.got()
	if len(ran) != 0 || len(posts) != 1 || !strings.Contains(posts[0].Text, "more than one PowerShift account") {
		t.Fatalf("posted %v, ran %v", posts, ran)
	}
}

// Events of another workspace, of bots (this app's replies included),
// edits, deletions and anything but a direct message are ignored, without
// a reply.
func TestEventsThatAreNotAPersonsDirectMessageAreIgnored(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	other := func(k string, v any) string { return dm("Ev0001", "T0001", "U0001", "hi", map[string]any{k: v}) }
	for name, body := range map[string]string{
		"another workspace":     dm("Ev0001", "T0002", "U0001", "hi", nil),
		"envelope of another":   strings.Replace(dm("Ev0001", "T0001", "U0001", "hi", nil), `"team_id":"T0001"`, `"team_id":"T0002"`, 1),
		"event of another team": other("team", "T0002"),
		"user of another team":  other("user_team", "T0002"),
		"a bot":                 other("bot_id", "B0001"),
		"an app":                other("app_id", "A0001"),
		"bot message":           other("subtype", "bot_message"),
		"an edit":               other("subtype", "message_changed"),
		"a deletion":            other("subtype", "message_deleted"),
		"a channel":             other("channel_type", "channel"),
		"a channel id":          other("channel", "C0001"),
		"a mention":             other("type", "app_mention"),
		"no user":               other("user", ""),
		"no text":               other("text", " "),
		"a bad thread":          other("thread_ts", "../x"),
		"no event id":           strings.Replace(dm("Ev0001", "T0001", "U0001", "hi", nil), `"event_id":"Ev0001"`, `"event_id":""`, 1),
		"another envelope":      strings.Replace(dm("Ev0001", "T0001", "U0001", "hi", nil), `"type":"event_callback"`, `"type":"app_rate_limited"`, 1),
		"not json":              "{",
	} {
		if w := f.deliver(body, nil); w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	f.wantNothing("ignored events")
	// None of them used up the event id.
	f.deliver(dm("Ev0001", "T0001", "U0001", "hi", nil), nil)
	if _, ran := f.got(); len(ran) != 1 {
		t.Fatalf("ran %v after the ignored events", ran)
	}
}

func TestATooLargeRequestIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	body := dm("Ev0001", "T0001", "U0001", strings.Repeat("a", 1<<20), nil)
	if w := f.deliver(body, nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("%d %s", w.Code, fmt.Sprintf("%.100s", w.Body))
	}
	f.wantNothing("too large")
}
