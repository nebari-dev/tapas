package gateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/workload"
)

const chatConv = "11111111-2222-4333-8444-555555555555"

// fakeBridge stands for one person's chat pod (internal/chatbridge). It
// records the requests it gets and answers with what the test set.
type fakeBridge struct {
	owner string
	srv   *httptest.Server

	mu   sync.Mutex
	got  []string
	body []string

	// stream is the body of a message's answer; status and code, when set,
	// answer it with a bridge error instead.
	stream      string
	contentType string
	status      int
	code        string
	history     string
	// following is the body of a GET .../stream; empty answers 204.
	following string
	// hold, when set, keeps a message's stream open after its first event
	// until it is closed.
	hold chan struct{}
	// replying is how many replies the pod says are running.
	replying int
	// extract answers POST /v1/extract; empty answers that the text of the
	// path sent is at that path with .md added.
	extract string
	// commands answers GET /v1/commands.
	commands string
	// onMessage, when set, runs when a message arrives, before its answer,
	// and its result is the answer's stream.
	onMessage func(body string) string
	// textOnly refuses a message with images, as a chat app whose model
	// takes text only does.
	textOnly bool
}

func newFakeBridge(t *testing.T, owner string) *fakeBridge {
	b := &fakeBridge{owner: owner, contentType: "text/event-stream"}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		b.got = append(b.got, r.Method+" "+r.URL.Path)
		b.body = append(b.body, string(body))
		b.mu.Unlock()
		if b.status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(b.status)
			fmt.Fprintf(w, `{"code":%q,"error":"x"}`, b.code)
			return
		}
		if b.textOnly && strings.Contains(string(body), `"images":`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprintf(w, `{"code":%q,"error":"x"}`, chatbridge.CodeNoImages)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/extract":
			b.mu.Lock()
			answer := b.extract
			b.mu.Unlock()
			if answer == "" {
				var in struct{ Path string }
				_ = json.Unmarshal(body, &in)
				answer = fmt.Sprintf(`{"text":%q}`, in.Path+".md")
			}
			io.WriteString(w, answer)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/replying":
			b.mu.Lock()
			fmt.Fprintf(w, `{"replying":%d}`, b.replying)
			b.mu.Unlock()
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/stream"):
			if b.following == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, b.following)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/commands":
			io.WriteString(w, b.commands)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/conversations":
			fmt.Fprintf(w, `{"items":[{"id":%q,"title":"%s's chat","createdAt":"2026-11-28T15:57:47Z","updatedAt":"2026-11-28T16:00:00Z"},{"id":"../../etc","title":"bad id"}]}`, chatConv, owner)
		case r.Method == http.MethodGet:
			io.WriteString(w, b.history)
		case strings.HasSuffix(r.URL.Path, "/messages") && b.onMessage != nil:
			w.Header().Set("Content-Type", b.contentType)
			io.WriteString(w, b.onMessage(string(body)))
		case strings.HasSuffix(r.URL.Path, "/messages"):
			w.Header().Set("Content-Type", b.contentType)
			if b.hold != nil {
				first, rest, _ := strings.Cut(b.stream, "\n\n")
				io.WriteString(w, first+"\n\n")
				w.(http.Flusher).Flush()
				<-b.hold
				io.WriteString(w, rest)
				return
			}
			io.WriteString(w, b.stream)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *fakeBridge) requests() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.got...)
}

func chatTemplate() *model.Template {
	t := gatewaytest.Template("chat", "chat")
	t.Spec.Port, t.Spec.Category, t.Spec.BasePath = 7681, model.CategoryAgents, "Strip"
	t.Spec.APIToken = true
	return t
}

func chatApp(owner, name, phase string) *model.App {
	app := gatewaytest.App(owner, name)
	app.Template = "chat"
	app.Status.Phase = phase
	return app
}

// chatFixture is a gateway where alice and bob each have a running chat app
// whose pod is their own fake bridge.
func chatFixture(t *testing.T, objs ...any) (*apitest.Fixture, map[string]*fakeBridge) {
	t.Helper()
	return chatFixtureWith(t, nil, objs...)
}

// chatFixtureWith is chatFixture with the admin's agent models, when agent
// is set.
func chatFixtureWith(t *testing.T, agent *apps.AgentConfig, objs ...any) (*apitest.Fixture, map[string]*fakeBridge) {
	t.Helper()
	return chatFixtureOpts(t, func(o *apitest.Options) {
		if agent != nil {
			o.Agent = *agent
		}
	}, objs...)
}

// chatFixtureOpts is chatFixture with options set by opts.
func chatFixtureOpts(t *testing.T, opts func(*apitest.Options), objs ...any) (*apitest.Fixture, map[string]*fakeBridge) {
	t.Helper()
	alice, bob := apitest.LocalAlice(), "bob-1"
	bridges := map[string]*fakeBridge{alice: newFakeBridge(t, alice), bob: newFakeBridge(t, bob)}
	addr := func(_ context.Context, ref workload.Ref, port int32) (string, error) {
		if port != 7681 {
			return "", fmt.Errorf("port %d", port)
		}
		b, ok := bridges[ref.Owner]
		if !ok {
			return "", fmt.Errorf("no pod for %s", ref.Owner)
		}
		return strings.TrimPrefix(b.srv.URL, "http://"), nil
	}
	// A chat template among objs stands in for the usual one.
	var tpl any = chatTemplate()
	objs = slices.DeleteFunc(objs, func(o any) bool {
		t, ok := o.(*model.Template)
		if ok && t.Name == "chat" {
			tpl = t
		}
		return ok && t.Name == "chat"
	})
	objs = append([]any{tpl, chatApp(alice, "chat", "Running"), chatApp(bob, "chat", "Running")}, objs...)
	o := apitest.Options{AppAddr: addr}
	opts(&o)
	return apitest.New(t, o, objs...), bridges
}

// A message may name a model the admin allows, which reaches the chat app;
// any other name is refused before it does.
func TestChatMessageNamesAnAllowedModel(t *testing.T) {
	agent := &apps.AgentConfig{Model: apitest.AgentModel("admin/default"), More: []string{"fast/model"}}
	f, bridges := chatFixtureWith(t, agent)
	alice := bridges[apitest.LocalAlice()]
	alice.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	c := f.LoginAlice()
	path := "/api/chat/conversations/" + chatConv + "/messages"
	for _, body := range []string{`{"text":"hi","model":"other/model"}`, `{"text":"hi","model":"` + strings.Repeat("m", 201) + `"}`} {
		if w := f.Do("POST", path, body, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%.40s: %d %s", body, w.Code, w.Body)
		}
	}
	if got := alice.requests(); len(got) != 0 {
		t.Fatalf("refused requests reached the pod: %v", got)
	}
	for body, want := range map[string]string{
		`{"text":"hi","model":"fast/model"}`:    `{"text":"hi","model":"fast/model"}`,
		`{"text":"hi","model":"admin/default"}`: `{"text":"hi","model":"admin/default"}`,
		`{"text":"hi"}`:                         `{"text":"hi"}`,
	} {
		if w := f.Do("POST", path, body, c); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		alice.mu.Lock()
		got := alice.body[len(alice.body)-1]
		alice.mu.Unlock()
		if got != want {
			t.Errorf("%s reached the pod as %s", body, got)
		}
	}

	// With no admin model (a person's own key), no model may be named.
	f, bridges = chatFixture(t)
	if w := f.Do("POST", path, `{"text":"hi","model":"admin/default"}`, f.LoginAlice()); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("with no admin model: %d %s", w.Code, w.Body)
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 0 {
		t.Errorf("a refused request reached the pod: %v", got)
	}
}

// A message's off connectors reach the chat app as sent; anything that is
// not a slug is refused before it does.
func TestChatMessageTurnsConnectorsOff(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := bridges[apitest.LocalAlice()]
	alice.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	c := f.LoginAlice()
	path := "/api/chat/conversations/" + chatConv + "/messages"
	many := `"aa"` + strings.Repeat(`,"aa"`, 100)
	for _, body := range []string{`{"text":"hi","connectorsOff":["Slack"]}`, `{"text":"hi","connectorsOff":["slack github"]}`, `{"text":"hi","connectorsOff":[` + many + `]}`} {
		if w := f.Do("POST", path, body, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%.50s: %d %s", body, w.Code, w.Body)
		}
	}
	if got := alice.requests(); len(got) != 0 {
		t.Fatalf("refused requests reached the pod: %v", got)
	}
	for body, want := range map[string]string{
		`{"text":"hi","connectorsOff":["slack","github"]}`: `{"text":"hi","connectorsOff":["slack","github"]}`,
		`{"text":"hi","connectorsOff":[]}`:                 `{"text":"hi"}`,
	} {
		if w := f.Do("POST", path, body, c); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		alice.mu.Lock()
		got := alice.body[len(alice.body)-1]
		alice.mu.Unlock()
		if got != want {
			t.Errorf("%s reached the pod as %s", body, got)
		}
	}
}

func TestChatReachesOnlyTheCallersOwnPod(t *testing.T) {
	f, bridges := chatFixture(t)
	alice, bob := f.LoginAlice(), f.Session("bob-1")

	for _, c := range []struct {
		cookie *http.Cookie
		owner  string
	}{{alice, apitest.LocalAlice()}, {bob, "bob-1"}} {
		w := f.Do("GET", "/api/chat/conversations", "", c.cookie)
		if w.Code != http.StatusOK {
			t.Fatalf("list: %d %s", w.Code, w.Body)
		}
		var out struct {
			Items []struct{ ID, Title string } `json:"items"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if len(out.Items) != 1 || out.Items[0].Title != c.owner+"'s chat" || out.Items[0].ID != chatConv {
			t.Errorf("%s sees %+v: want their own conversation only, and no bad id", c.owner, out.Items)
		}
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 1 {
		t.Errorf("alice's pod got %v", got)
	}
	if got := bridges["bob-1"].requests(); len(got) != 1 {
		t.Errorf("bob's pod got %v", got)
	}

	// No part of the request names an owner or an app: bob loading or
	// stopping alice's conversation id reaches his own pod.
	bridges["bob-1"].history = `{"id":"` + chatConv + `","messages":[]}`
	f.Do("GET", "/api/chat/conversations/"+chatConv, "", bob)
	f.Do("POST", "/api/chat/conversations/"+chatConv+"/stop", "", bob)
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 1 {
		t.Errorf("bob's requests reached alice's pod: %v", got)
	}
}

// Deleting a conversation asks the caller's own chat pod to remove it, and
// passes on its refusal while pi replies.
func TestChatDeleteReachesTheCallersOwnPod(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := f.LoginAlice()
	w := f.Do("DELETE", "/api/chat/conversations/"+chatConv, "", alice)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 1 || got[0] != "DELETE /v1/conversations/"+chatConv {
		t.Errorf("alice's pod got %v", got)
	}
	if got := bridges["bob-1"].requests(); len(got) != 0 {
		t.Errorf("bob's pod got %v", got)
	}
	bridges[apitest.LocalAlice()].status, bridges[apitest.LocalAlice()].code = http.StatusConflict, "busy"
	w = f.Do("DELETE", "/api/chat/conversations/"+chatConv, "", alice)
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatBusy) {
		t.Errorf("delete while replying: %d %s", w.Code, w.Body)
	}
}

func TestChatWithAPersonalToken(t *testing.T) {
	f, bridges := chatFixture(t)
	c := f.LoginAlice()
	tok := f.NewToken(c, `{"name":"cli","scope":"read-write"}`)
	bridges[apitest.LocalAlice()].stream = "data: {\"type\":\"start\",\"messageId\":\"m1\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	w := f.Bearer("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"hi"}`, tok.Token, nil)
	if w.Code != http.StatusOK || !strings.HasSuffix(w.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("send with a personal token: %d %s", w.Code, w.Body)
	}
	b := bridges[apitest.LocalAlice()]
	if b.body[0] != `{"text":"hi"}` {
		t.Errorf("the bridge got %q", b.body[0])
	}
}

func TestChatRefusesAnAppsToken(t *testing.T) {
	f, bridges := chatFixture(t)
	_ = f.LoginAlice()
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, token.Token{
		Name: "chat", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite,
		App: &token.App{Namespace: gatewaytest.Namespace, Name: f.GetWorkspace(apitest.LocalAlice(), "chat").ObjectName(), Short: "chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/chat/conversations", ""},
		{"GET", "/api/chat/conversations/" + chatConv, ""},
		{"POST", "/api/chat/conversations/" + chatConv + "/messages", `{"text":"hi"}`},
		{"POST", "/api/chat/conversations/" + chatConv + "/stop", ""},
		{"DELETE", "/api/chat/conversations/" + chatConv, ""},
	} {
		if w := f.Bearer(r.method, r.path, r.body, text, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s %s with an app's token: %d %s", r.method, r.path, w.Code, w.Body)
		}
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 0 {
		t.Errorf("an app's token reached the chat pod: %v", got)
	}
}

func TestChatWithoutARunningChatApp(t *testing.T) {
	f := apitest.New(t, apitest.Options{AppAddr: func(context.Context, workload.Ref, int32) (string, error) { return "127.0.0.1:1", nil }},
		chatTemplate(), chatApp("bob-1", "chat", "Stopped"), gatewaytest.Workspace("sales", apitest.LocalAlice(), "Sales"))
	w := f.Do("GET", "/api/chat/conversations", "", f.LoginAlice())
	if w.Code != http.StatusNotFound || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatNoApp) {
		t.Errorf("no chat app: %d %s", w.Code, w.Body)
	}
	w = f.Do("GET", "/api/chat/conversations", "", f.Session("bob-1"))
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatNotRunning) {
		t.Errorf("a stopped chat app: %d %s", w.Code, w.Body)
	}
	// The reason tells it from a reply still streaming, also a 409.
	if got := apitest.Decode[map[string]any](t, w)["reason"]; got != string(reasons.MsgChatNotRunning) {
		t.Errorf("reason %v", got)
	}
}

func TestChatStreamPassesOnlyKnownChunks(t *testing.T) {
	f, bridges := chatFixture(t)
	b := bridges[apitest.LocalAlice()]
	b.stream = strings.Join([]string{
		`data: {"type":"start","messageId":"m1"}`,
		`data: not json`,
		`data: {"type":"text-start","id":"t1"}`,
		`: a comment`,
		`data: {"type":"text-delta","id":"t1","delta":"<b>hi</b>"}`,
		`data: {"type":"data-planted","data":{"x":1}}`,
		`data: {"type":"text-end","id":"t1"}`,
		`data: {"type":"finish","finishReason":"stop"}`,
		`data: {"type":"text-delta","id":"t1","delta":"after the finish"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"hi"}`, f.LoginAlice())
	if w.Code != http.StatusOK {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("content type %q", got)
	}
	if got := w.Header().Get("X-Vercel-Ai-Ui-Message-Stream"); got != "v1" {
		t.Errorf("stream header %q", got)
	}
	want := strings.Join([]string{
		`data: {"messageId":"m1","type":"start"}`,
		`data: {"id":"t1","type":"text-start"}`,
		// Re-encoded, with < and > escaped.
		`data: {"delta":"\u003cb\u003ehi\u003c/b\u003e","id":"t1","type":"text-delta"}`,
		`data: {"id":"t1","type":"text-end"}`,
		`data: {"finishReason":"stop","type":"finish"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	if w.Body.String() != want {
		t.Errorf("stream:\n%s\nwant:\n%s", w.Body, want)
	}
}

func TestChatStreamThatBreaksOffIsEnded(t *testing.T) {
	f, bridges := chatFixture(t)
	bridges[apitest.LocalAlice()].stream = "data: {\"type\":\"start\",\"messageId\":\"m1\"}\n\ndata: {\"type\":\"text-start\",\"id\":\"t1\"}\n\n"
	w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"hi"}`, f.LoginAlice())
	body := w.Body.String()
	if !strings.Contains(body, `"type":"error"`) || !strings.Contains(body, `{"finishReason":"error","type":"finish"}`) || !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Errorf("a broken stream is not ended:\n%s", body)
	}
}

func TestChatRefusesAPodAnswerThatIsNotAStream(t *testing.T) {
	f, bridges := chatFixture(t)
	b := bridges[apitest.LocalAlice()]
	b.contentType, b.stream = "text/html", "<script>alert(1)</script>"
	w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"hi"}`, f.LoginAlice())
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "<script>") {
		t.Errorf("html from the pod: %d %s", w.Code, w.Body)
	}
}

func TestChatBridgeErrors(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		want   int
		title  string
	}{
		{http.StatusConflict, "busy", http.StatusConflict, reasons.Msg(reasons.MsgChatBusy)},
		{http.StatusNotFound, "not-found", http.StatusNotFound, reasons.Msg(reasons.MsgChatNotFound)},
		{http.StatusTooManyRequests, "too-many", http.StatusTooManyRequests, reasons.Msg(reasons.MsgChatTooMany)},
		{http.StatusBadGateway, "pi-failed", http.StatusBadGateway, reasons.Msg(reasons.MsgChatUnavailable)},
		{http.StatusForbidden, "refused", http.StatusBadGateway, reasons.Msg(reasons.MsgChatUnavailable)},
		{http.StatusConflict, "no-model", http.StatusConflict, reasons.Msg(reasons.MsgChatModelUnavailable)},
		{http.StatusMethodNotAllowed, "", http.StatusConflict, reasons.Msg(reasons.MsgChatAppOutdated)},
		{http.StatusNotFound, "", http.StatusConflict, reasons.Msg(reasons.MsgChatAppOutdated)},
	} {
		f, bridges := chatFixture(t)
		bridges[apitest.LocalAlice()].status, bridges[apitest.LocalAlice()].code = c.status, c.code
		w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"hi"}`, f.LoginAlice())
		if w.Code != c.want || apitest.Decode[apitest.Problem](t, w).Title != c.title {
			t.Errorf("bridge %d %s: %d %s", c.status, c.code, w.Code, w.Body)
		}
	}
}

func TestChatValidatesTheRequest(t *testing.T) {
	f, bridges := chatFixture(t)
	c := f.LoginAlice()
	for _, r := range []struct{ path, body string }{
		{"/api/chat/conversations/NOT-A-UUID/messages", `{"text":"hi"}`},
		{"/api/chat/conversations/" + chatConv + "/messages", `{"text":""}`},
		{"/api/chat/conversations/" + chatConv + "/messages", `{"text":"   "}`},
		{"/api/chat/conversations/" + chatConv + "/messages", `{"text":"` + strings.Repeat("a", 100_001) + `"}`},
	} {
		if w := f.Do("POST", r.path, r.body, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s %.30s: %d %s", r.path, r.body, w.Code, w.Body)
		}
	}
	if w := f.Do("GET", "/api/chat/conversations/..%2F..%2Fetc", "", c); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusNotFound {
		t.Errorf("a path for an id: %d", w.Code)
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 0 {
		t.Errorf("refused requests reached the pod: %v", got)
	}
}

func TestChatHistoryLeavesOutWhatTheBrowserDoesNotShow(t *testing.T) {
	f, bridges := chatFixture(t)
	bridges[apitest.LocalAlice()].history = `{"id":"` + chatConv + `","messages":[
		{"id":"m0","role":"system","parts":[{"type":"text","text":"You are an expert coding assistant"}]},
		{"id":"m1","role":"user","parts":[{"type":"text","text":"hi"}]},
		{"id":"m2","role":"assistant","parts":[{"type":"step-start"},{"type":"data-x","data":1},{"type":"text","text":"hello","state":"done"}],
		 "metadata":{"usage":{"inputTokens":5,"outputTokens":2,"totalTokens":7},"model":"fast/model","cost":1}}]}`
	w := f.Do("GET", "/api/chat/conversations/"+chatConv, "", f.LoginAlice())
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "expert coding assistant") || strings.Contains(w.Body.String(), "data-x") {
		t.Errorf("history %s", w.Body)
	}
	var h struct {
		Messages []struct {
			Role     string
			Parts    []map[string]any
			Metadata struct {
				Usage struct{ TotalTokens int }
				Model string
			}
		}
	}
	_ = json.Unmarshal(w.Body.Bytes(), &h)
	if len(h.Messages) != 2 || len(h.Messages[1].Parts) != 2 || h.Messages[1].Metadata.Usage.TotalTokens != 7 || h.Messages[1].Metadata.Model != "fast/model" {
		t.Errorf("history %+v", h.Messages)
	}
}

func chatStatus(t *testing.T, f *apitest.Fixture, c *http.Cookie) map[string]any {
	t.Helper()
	w := f.Do("GET", "/api/chat/status", "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("status Cache-Control %q", cc)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func TestChatStatus(t *testing.T) {
	f := apitest.New(t, apitest.Options{}, chatTemplate(), chatApp("bob-1", "chat", "Stopped"))
	got := chatStatus(t, f, f.LoginAlice())
	if got["enabled"] != true || got["template"] != "chat" || got["app"] != nil {
		t.Errorf("alice, with no chat app: %v", got)
	}
	got = chatStatus(t, f, f.Session("bob-1"))
	app, _ := got["app"].(map[string]any)
	if got["enabled"] != true || app["name"] != "chat" || app["phase"] != "Stopped" || got["startOnHome"] != true {
		t.Errorf("bob, with a stopped chat app: %v", got)
	}
}

// chat.startOnHome false leaves the start to the first message.
func TestChatStatusWithoutStartOnHome(t *testing.T) {
	f := apitest.New(t, apitest.Options{NoChatStartOnHome: true}, chatTemplate(), chatApp("bob-1", "chat", "Stopped"))
	if got := chatStatus(t, f, f.Session("bob-1")); got["enabled"] != true || got["startOnHome"] != nil {
		t.Errorf("status with startOnHome off: %v", got)
	}
}

func TestChatStatusWithoutAChatTemplateToUse(t *testing.T) {
	tpl := chatTemplate()
	tpl.Spec.AllowedUsers = []string{"bob-1"}
	f := apitest.New(t, apitest.Options{}, tpl)
	if got := chatStatus(t, f, f.Session("carol-1")); got["enabled"] != false || got["template"] != nil {
		t.Errorf("carol may not use the chat template: %v", got)
	}
	if got := chatStatus(t, f, f.Session("bob-1")); got["enabled"] != true {
		t.Errorf("bob may: %v", got)
	}
}

func TestChatTurnedOff(t *testing.T) {
	f := apitest.New(t, apitest.Options{ChatOff: true, AppAddr: func(context.Context, workload.Ref, int32) (string, error) { return "127.0.0.1:1", nil }},
		chatTemplate(), chatApp(apitest.LocalAlice(), "chat", "Running"))
	c := f.LoginAlice()
	if got := chatStatus(t, f, c); got["enabled"] != false || got["app"] != nil || got["startOnHome"] != nil {
		t.Errorf("status with chat off: %v", got)
	}
	conv := "/api/chat/conversations/" + chatConv
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/chat/conversations", ""},
		{"GET", conv, ""},
		{"POST", conv + "/messages", `{"text":"hi"}`},
		{"GET", conv + "/stream", ""},
		{"POST", conv + "/stop", ""},
		{"DELETE", conv, ""},
	} {
		w := f.Do(r.method, r.path, r.body, c)
		if w.Code != http.StatusNotFound || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatOff) {
			t.Errorf("%s %s with chat off: %d %s", r.method, r.path, w.Code, w.Body)
		}
	}
}

func TestHiddenTemplateIsListedAsHidden(t *testing.T) {
	tpl := chatTemplate()
	tpl.Spec.Hidden = true
	f := apitest.New(t, apitest.Options{}, tpl)
	w := f.Do("GET", "/api/templates", "", f.LoginAlice())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"hidden":true`) {
		t.Errorf("templates: %d %s", w.Code, w.Body)
	}
}

const chatReply = "data: {\"type\":\"start\",\"messageId\":\"m1\"}\n\n" +
	"data: {\"type\":\"text-start\",\"id\":\"t1\"}\n\ndata: {\"type\":\"text-delta\",\"id\":\"t1\",\"delta\":\"so far\"}\n\n" +
	"data: {\"type\":\"text-end\",\"id\":\"t1\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"

// A reply streaming now is followed from a new request (a reload) through
// the gateway, from the person's own pod; with nothing streaming, or no
// running chat app, there is nothing to follow (204).
func TestChatResumeFollowsTheReply(t *testing.T) {
	f, bridges := chatFixture(t)
	b := bridges[apitest.LocalAlice()]
	path := "/api/chat/conversations/" + chatConv + "/stream"
	if w := f.Do("GET", path, "", f.LoginAlice()); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("nothing streaming: %d %s", w.Code, w.Body)
	}
	b.following = chatReply
	w := f.Do("GET", path, "", f.LoginAlice())
	if w.Code != http.StatusOK || w.Header().Get("X-Vercel-Ai-Ui-Message-Stream") != "v1" ||
		!strings.Contains(w.Body.String(), `"delta":"so far"`) || !strings.HasSuffix(w.Body.String(), "data: [DONE]\n\n") {
		t.Errorf("following: %d %s", w.Code, w.Body)
	}
	if got := b.requests(); got[len(got)-1] != "GET /v1/conversations/"+chatConv+"/stream" {
		t.Errorf("the pod got %v", got)
	}
	if len(bridges["bob-1"].requests()) != 0 {
		t.Error("bob's pod was asked")
	}

	b.history = `{"id":"` + chatConv + `","replying":true,"messages":[{"id":"m0","role":"user","parts":[{"type":"text","text":"hi"}]}]}`
	if h := apitest.Decode[map[string]any](t, f.Do("GET", "/api/chat/conversations/"+chatConv, "", f.LoginAlice())); h["replying"] != true {
		t.Errorf("history while replying: %v", h)
	}
}

func TestChatResumeWithoutARunningChatApp(t *testing.T) {
	f := apitest.New(t, apitest.Options{AppAddr: func(context.Context, workload.Ref, int32) (string, error) { return "127.0.0.1:1", nil }},
		chatTemplate(), chatApp("bob-1", "chat", "Stopped"))
	path := "/api/chat/conversations/" + chatConv + "/stream"
	if w := f.Do("GET", path, "", f.LoginAlice()); w.Code != http.StatusNoContent {
		t.Errorf("no chat app: %d %s", w.Code, w.Body)
	}
	if w := f.Do("GET", path, "", f.Session("bob-1")); w.Code != http.StatusNoContent {
		t.Errorf("a stopped chat app: %d %s", w.Code, w.Body)
	}
}

type seenWriter struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func (s *seenWriter) NoteActivity(_ context.Context, seen map[string]time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.seen, seen)
	return nil
}

// flushSignal is a browser that closes flushed when the first part of an
// answer reaches it.
type flushSignal struct {
	*httptest.ResponseRecorder
	once    sync.Once
	flushed chan struct{}
}

func (s *flushSignal) Flush() {
	s.ResponseRecorder.Flush()
	s.once.Do(func() { close(s.flushed) })
}

// startReply sends Alice's message and returns once the reply's first part
// has reached the browser; done closes when the request ends. The pod having
// the request is too early to go on: the gateway counts the app in use only
// when the pod's answer comes back.
func startReply(ctx context.Context, t *testing.T, f *apitest.Fixture) (done <-chan struct{}) {
	t.Helper()
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/chat/conversations/"+chatConv+"/messages", strings.NewReader(`{"text":"hi"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(authn.RequestHeader, "1")
	r.AddCookie(f.LoginAlice())
	w := &flushSignal{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{})}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		f.Srv.ServeHTTP(w, r)
	}()
	select {
	case <-w.flushed:
	case <-ended:
		t.Fatalf("the reply ended before it began: %d %s", w.Code, w.Body)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the reply to begin")
	}
	return ended
}

// A reply that streams for longer than the idle limit keeps the chat app in
// use the whole time, so "Stop when idle" never stops it mid-reply.
func TestChatReplyKeepsTheAppInUse(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var clock sync.Mutex
	tick := func(d time.Duration) time.Time {
		clock.Lock()
		defer clock.Unlock()
		now = now.Add(d)
		return now
	}
	tracker := activity.NewTracker(func() time.Time { return tick(0) })
	alice := apitest.LocalAlice()
	b := newFakeBridge(t, alice)
	app := chatApp(alice, "chat", "Running")
	f := apitest.New(t, apitest.Options{Activity: tracker, AppAddr: func(context.Context, workload.Ref, int32) (string, error) {
		return strings.TrimPrefix(b.srv.URL, "http://"), nil
	}}, chatTemplate(), app)
	b.stream, b.hold = chatReply, make(chan struct{})
	// The reply ends whatever the test finds, so the pod's server can close.
	finish := sync.OnceFunc(func() { close(b.hold) })
	defer finish()
	done := startReply(context.Background(), t, f)

	w := &seenWriter{seen: map[string]time.Time{}}
	id := f.GetWorkspace(alice, "chat").ID
	for range 3 {
		// An hour passes at a time, far past any idle limit; the reply is
		// still streaming, so the app is used at every flush.
		at := tick(time.Hour)
		if err := tracker.Flush(context.Background(), w); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		got := w.seen[id]
		w.mu.Unlock()
		if !got.Equal(at) {
			t.Fatalf("while the reply streams, the app was last used at %v, want %v", got, at)
		}
	}
	finish()
	<-done
}

// A reply goes on in the chat app when the browser leaves, and keeps the
// app in use until it ends, though nobody follows it.
func TestChatReplyNobodyFollowsKeepsTheAppInUse(t *testing.T) {
	// Before the real clock, so what the pod reports is capped at this one.
	now := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	var clock sync.Mutex
	tick := func(d time.Duration) time.Time {
		clock.Lock()
		defer clock.Unlock()
		now = now.Add(d)
		return now
	}
	tracker := activity.NewTracker(func() time.Time { return tick(0) })
	alice := apitest.LocalAlice()
	b := newFakeBridge(t, alice)
	f := apitest.New(t, apitest.Options{Activity: tracker, AppAddr: func(context.Context, workload.Ref, int32) (string, error) {
		return strings.TrimPrefix(b.srv.URL, "http://"), nil
	}}, chatTemplate(), chatApp(alice, "chat", "Running"))
	b.stream, b.hold, b.replying = chatReply, make(chan struct{}), 1
	defer close(b.hold)

	// The browser sends, and leaves while the reply streams.
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	done := startReply(ctx, t, f)
	leave()
	<-done

	w := &seenWriter{seen: map[string]time.Time{}}
	id := f.GetWorkspace(alice, "chat").ID
	used := func() time.Time {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.seen[id]
	}
	for range 3 {
		at := tick(time.Hour)
		if err := tracker.Flush(context.Background(), w); err != nil {
			t.Fatal(err)
		}
		if got := used(); !got.Equal(at) {
			t.Fatalf("while the reply runs with nobody following, the app was last used at %v, want %v", got, at)
		}
	}

	// The reply ends: the app is no longer used.
	b.mu.Lock()
	b.replying = 0
	b.mu.Unlock()
	last := used()
	for range 2 {
		tick(time.Hour)
		if err := tracker.Flush(context.Background(), w); err != nil {
			t.Fatal(err)
		}
	}
	if got := used(); !got.Equal(last) {
		t.Errorf("after the reply ended, the app was last used at %v, want %v", got, last)
	}
	if n := strings.Count(strings.Join(b.requests(), "\n"), "GET /v1/replying"); n != 4 {
		t.Errorf("the pod was asked %d times whether it replies, want 4 (the watch ends with the reply)", n)
	}
}

// Following a reply counts against the person's open streams, as sending
// one does: one person cannot hold the gateway's connections open without
// end.
func TestChatStreamsAreCappedPerPerson(t *testing.T) {
	alice := apitest.LocalAlice()
	b := newFakeBridge(t, alice)
	f := apitest.New(t, apitest.Options{APILimits: config.APILimitsCfg{StreamsPerPerson: 1}, AppAddr: func(context.Context, workload.Ref, int32) (string, error) {
		return strings.TrimPrefix(b.srv.URL, "http://"), nil
	}}, chatTemplate(), chatApp(alice, "chat", "Running"))
	b.stream, b.hold, b.following = chatReply, make(chan struct{}), chatReply
	finish := sync.OnceFunc(func() { close(b.hold) })
	defer finish()
	c := f.LoginAlice()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"hi"}`, c)
	}()
	waitUntil(t, func() bool { return len(b.requests()) == 1 })

	w := f.Do("GET", "/api/chat/conversations/"+chatConv+"/stream", "", c)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("a second stream at the cap: %d %s", w.Code, w.Body)
	}
	finish()
	<-done
	if w := f.Do("GET", "/api/chat/conversations/"+chatConv+"/stream", "", c); w.Code != http.StatusOK {
		t.Errorf("a stream once the first ended: %d %s", w.Code, w.Body)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

// A person has one chat app: Home's chat uses it, and a second would change
// where their conversations go. Another person's chat app is no bar.
func TestASecondChatAppIsRefused(t *testing.T) {
	f, _ := chatFixture(t)
	w := f.Do("POST", "/api/workspaces", `{"displayName":"Another chat","template":"chat"}`, f.LoginAlice())
	if w.Code != http.StatusConflict || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatAppExists, "chat") {
		t.Fatalf("a second chat app: %d %s", w.Code, w.Body)
	}
	if n := f.WorkspaceCount(); n != 2 {
		t.Errorf("%d apps, want the 2 chat apps only", n)
	}
	f2 := apitest.New(t, apitest.Options{}, chatTemplate(), chatApp("bob-1", "chat", "Running"))
	if w := f2.Do("POST", "/api/workspaces", `{"displayName":"pi chat","template":"chat"}`, f2.LoginAlice()); w.Code != http.StatusCreated {
		t.Errorf("a first chat app, beside bob's: %d %s", w.Code, w.Body)
	}
}
