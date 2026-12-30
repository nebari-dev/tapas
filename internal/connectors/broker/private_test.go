package broker_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
)

// Before an app is answered by a connector, whichever it is and however the
// call ends, it is said which one and what of it was asked for, in the
// platform's and the connector's words, never the agent's. The connector is
// not asked when that fails.
func TestAnAppsCallIsPrivateBeforeItIsMade(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	cal := connectorstest.NewConnector(t, bearer)
	cal.AddTool("list_events", false)
	if _, err := f.reg.Create(ctx, admin, registry.Input{
		Slug: "gcalendar", Name: "Google Calendar", URL: cal.URL, Enabled: true, AllowedGroups: []string{"sales"},
		ToolModes: map[string]connectors.ToolMode{"list_events": connectors.ToolRead},
	}); err != nil {
		t.Fatal(err)
	}
	var said []string
	var failing error
	made := 0
	b := broker.New(broker.Config{
		Connectors: f.reg, Forwarder: &client.Client{}, Tokens: connectorstest.StaticToken(bearer), Policy: allowAll{}, Audit: f.db.Audit(),
		Private: func(_ context.Context, app token.App, needs string) error {
			if app.Name != "chat-1" {
				t.Errorf("told of %+v", app)
			}
			made = len(f.fake.Calls()) + len(cal.Calls())
			said = append(said, needs)
			return failing
		},
	})
	agent := alice()
	agent.AgentApp, agent.Token.App = true, &token.App{Namespace: "ns", Name: "chat-1"}
	for _, tc := range []struct{ tool, needs string }{
		{"fake__echo", "Fake (echo)"},
		{"gcalendar__list_events", "Google Calendar (list events)"},
		{"gcalendar__her_salary_is_10", "Google Calendar"},
		{"her_salary__is_10", "a connected account"},
	} {
		said = nil
		before := len(f.fake.Calls()) + len(cal.Calls())
		if _, ok := b.Call(ctx, agent, tc.tool, []byte(`{}`)); !ok {
			t.Fatalf("%s was not taken", tc.tool)
		}
		if !slices.Equal(said, []string{tc.needs}) || made != before {
			t.Errorf("%s: said %q after %d calls, want %q before any", tc.tool, said, made-before, tc.needs)
		}
	}
	failing = errors.New("no database")
	before := len(cal.Calls())
	if res, _ := b.Call(ctx, agent, "gcalendar__list_events", []byte(`{}`)); !res.IsError || len(cal.Calls()) != before {
		t.Errorf("a call that could not be marked was made: %+v", res)
	}
	// A person's own token and a page answer nobody in the open.
	said = nil
	b.Call(ctx, alice(), "fake__echo", []byte(`{}`))
	if len(said) != 0 {
		t.Errorf("said %q", said)
	}
}
