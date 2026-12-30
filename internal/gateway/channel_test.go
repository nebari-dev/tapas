package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// channelFixture is an agentFixture where alice's agent also works for a
// Slack channel, in the app "work", with that one's token.
type channelFixture struct {
	agentFixture
	channel model.Channel
	work    string
}

func newChannelFixture(t *testing.T) channelFixture {
	t.Helper()
	f := channelFixture{agentFixture: newAgentFixtureWith(t, true, apitest.Options{Mcp: true})}
	ctx := context.Background()
	tpl := apitest.AgentTemplate()
	tpl.Name, tpl.Spec.Kind, tpl.Spec.Hidden, tpl.Spec.Category = "channel", model.KindChannel, true, model.CategoryAgents
	tpl.Source = store.SourceBuiltin
	if _, err := f.Db.Templates().Put(ctx, model.Actor{System: model.SystemController}, *tpl, 0); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.channel, err = f.Db.Channels().Ensure(ctx, gatewaytest.Namespace, apitest.LocalAlice(), "T1/C1", time.Now()); err != nil {
		t.Fatal(err)
	}
	app := gatewaytest.Workspace("work", apitest.LocalAlice(), "Work")
	app.Template, app.Channel = "channel", f.channel.ID
	made, err := f.Db.Apps().Create(ctx, model.Actor{Person: apitest.LocalAlice()}, app)
	if err != nil {
		t.Fatal(err)
	}
	f.work, _, err = f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, token.Token{
		Name: "work", Owner: apitest.LocalAlice(), Scope: token.ScopeChannel,
		App: &token.App{Namespace: made.Namespace, Name: made.ObjectName(), Short: "work"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f channelFixture) ask(method, path, body string) *httptest.ResponseRecorder {
	f.T.Helper()
	return f.Bearer(method, path, body, f.work, nil)
}

// Every route of the API is refused to a channel's token but those named for
// it: one added later is refused until it is named.
func TestAChannelsTokenIsRefusedOnEveryOtherRoute(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	named, refused, open := 0, 0, 0
	fill := strings.NewReplacer("{name}", "plain", "{owner}", "alice", "{", "", "}", "")
	for path, item := range f.Srv.API.OpenAPI().Paths {
		for method, op := range map[string]bool{
			"GET": item.Get != nil, "POST": item.Post != nil, "PUT": item.Put != nil, "PATCH": item.Patch != nil, "DELETE": item.Delete != nil,
		} {
			if !op {
				continue
			}
			at := fill.Replace(path)
			if token.ScopeChannel.Allows(method, at) {
				named++
				continue
			}
			if w := f.Bearer(method, at, "{}", "", nil); w.Code != http.StatusUnauthorized {
				open++ // anyone may call it: signing in, its options
				continue
			}
			w := f.ask(method, at, "{}")
			if w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
			}
			refused++
		}
	}
	if named == 0 || refused < 100 || open > 10 {
		t.Errorf("%d named, %d refused and %d open to anyone", named, refused, open)
	}
	wantCode(t, "a named route", f.ask("GET", "/api/templates", ""), http.StatusOK)
	if w := f.ask("GET", "/api/files", ""); !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgTokenChannelOnly)) {
		t.Errorf("refused with %s", w.Body)
	}
}

// It is nobody on the other doors that take a token: connectors and Tapas's
// tools over MCP, and the person's open apps.
func TestAChannelsTokenOpensNoOtherDoor(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	for _, tc := range [][2]string{{"POST", "/mcp"}, {"GET", "/api/open/plain/"}} {
		if w := f.ask(tc[0], tc[1], ""); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d %s", tc[0], tc[1], w.Code, w.Body)
		}
	}
}

// Once its channel is closed the token is nobody's, the model included.
func TestAClosedChannelsTokenIsNobodys(t *testing.T) {
	t.Parallel()
	f := newChannelFixture(t)
	if err := f.Db.Channels().Close(t.Context(), f.channel.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "templates", f.ask("GET", "/api/templates", ""), http.StatusUnauthorized)
}
