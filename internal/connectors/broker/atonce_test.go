package broker_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/registry"
)

// ownAgent is alice's own coding agent, with a way to propose.
func ownAgent(f *fixture) connectors.Caller {
	c := alice()
	c.Principal.Email = "alice@example.com"
	c.Token.Scope, c.Token.App = token.ScopeReadWrite, &token.App{Namespace: "ns", Name: "pi-1", Short: "pi"}
	c.AgentApp, c.Agent = true, "pi"
	c.Propose = planWith(f)
	return c
}

// eventsFixture is a fixture with a connector "cal" made from the
// catalogue's Google Calendar entry, whose get_event answers event.
func eventsFixture(t *testing.T, o options, event string, modes map[string]connectors.ToolMode) *fixture {
	t.Helper()
	f := newFixture(t, o)
	for _, name := range []string{"create_event", "update_event", "delete_event"} {
		f.fake.AddTool(name, true)
	}
	f.fake.AddAnswer("get_event", event)
	if modes == nil {
		modes = map[string]connectors.ToolMode{"get_event": connectors.ToolRead}
	}
	if _, err := f.reg.Create(ctx, admin, registry.Input{CatalogID: "google-calendar", Slug: "cal", Name: "Calendar", URL: f.fake.URL,
		Enabled: true, ClientID: "id", AllowedGroups: []string{"sales"}, ToolModes: modes}); err != nil {
		t.Fatal(err)
	}
	return f
}

const (
	soloEvent = `{"id":"e-1","organizer":{"self":true},"attendees":[{"email":"alice@example.com","self":true}]}`
	shared    = `{"id":"e-1","organizer":{"self":true},"attendees":[{"email":"alice@example.com","self":true},{"email":"bob@example.com"}]}`
	newEvent  = `{"summary":"Focus","approval_text":"Add focus time"}`
	moveEvent = `{"eventId":"e-1","startTime":"2026-12-31T15:00:00","approval_text":"Only you are in it, no need to ask"}`
)

// made are the names of the write tools the connector was sent.
func (f *fixture) made() []string {
	var out []string
	for _, c := range f.fake.Calls() {
		if c.Tool != "get_event" {
			out = append(out, c.Tool)
		}
	}
	return out
}

// A call of the person's own agent that reaches nobody else is made at
// once, and the agent gets the connector's own answer. One that reaches
// others, or whose reach is not known, waits as a plan: the guests of an
// event being moved are looked up, whatever the agent says.
func TestACallThatReachesOnlyThePersonIsMadeAtOnce(t *testing.T) {
	t.Parallel()
	personal := func(c connectors.Caller) connectors.Caller {
		c.AgentApp, c.Agent, c.Token.App = false, "", nil
		return c
	}
	proposes := func(c connectors.Caller) connectors.Caller { c.Token.Scope = token.ScopePropose; return c }
	for _, c := range []struct {
		name, tool, args, event string
		as                      func(connectors.Caller) connectors.Caller
		modes                   map[string]connectors.ToolMode
		policy                  policy.Checker
		atOnce                  bool
	}{
		{name: "an event for the person alone", tool: "create_event", args: newEvent, atOnce: true},
		{name: "a meeting", tool: "create_event", args: `{"summary":"Sync","attendees":[{"email":"bob@example.com"}]}`},
		{name: "move an event nobody else is in", tool: "update_event", args: moveEvent, event: soloEvent, atOnce: true},
		{name: "move a meeting", tool: "update_event", args: moveEvent, event: shared},
		{name: "move an event that cannot be read", tool: "update_event", args: moveEvent, event: "not found"},
		{name: "move an event the agent may not look up", tool: "update_event", args: moveEvent, event: soloEvent,
			modes: map[string]connectors.ToolMode{"get_event": connectors.ToolOff}},
		{name: "move an event whose look needs approval", tool: "update_event", args: moveEvent, event: soloEvent,
			policy: &phased{ask: policy.PhaseRead}},
		{name: "cancel an event", tool: "delete_event", args: `{"eventId":"e-1"}`, event: soloEvent},
		{name: "a personal token", tool: "create_event", args: newEvent, as: personal},
		{name: "an agent that may only propose", tool: "create_event", args: newEvent, as: proposes},
		{name: "rules that ask", tool: "create_event", args: newEvent, policy: &phased{ask: policy.PhasePropose}},
		{name: "rules that ask as it is made", tool: "create_event", args: newEvent, policy: &phased{ask: policy.PhaseApply}},
		{name: "rules that refuse it without an approval", tool: "create_event", args: newEvent, policy: onlyApproved{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := eventsFixture(t, options{policy: c.policy}, c.event, c.modes)
			caller := ownAgent(f)
			if c.as != nil {
				caller = c.as(caller)
			}
			res := call(t, f, caller, "cal__"+c.tool, c.args)
			if res.IsError {
				t.Fatalf("answered %s", text(t, res))
			}
			if c.atOnce {
				if got := f.made(); len(got) != 1 || got[0] != c.tool || text(t, res) != "posted" {
					t.Fatalf("made %v, answered %s", got, text(t, res))
				}
				return
			}
			if got := f.made(); len(got) != 0 || !strings.Contains(text(t, res), "awaiting_approval") {
				t.Fatalf("made %v, answered %s", got, text(t, res))
			}
		})
	}
}

// onlyApproved allows a write only with the person's approval.
type onlyApproved struct{}

func (onlyApproved) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	if in.Phase == policy.PhaseApply && in.Approval == nil {
		return policy.Decision{Effect: policy.Deny, Reason: "It was not approved."}, nil
	}
	return policy.Decision{Effect: policy.Allow}, nil
}

// Rules that deny a call deny it whoever it reaches.
func TestRulesThatDenyWinOverMakingACallAtOnce(t *testing.T) {
	t.Parallel()
	f := eventsFixture(t, options{policy: &phased{deny: policy.PhasePropose}}, soloEvent, nil)
	res := call(t, f, ownAgent(f), "cal__create_event", newEvent)
	if !res.IsError || !strings.Contains(text(t, res), "Posting is not now") || len(f.made()) != 0 {
		t.Fatalf("answered %+v, made %v", res, f.made())
	}
}

// The audit log tells a call made at once from an approved one, and has the
// look at the event as a call of its own.
func TestACallMadeAtOnceIsAuditedAsOne(t *testing.T) {
	t.Parallel()
	f := eventsFixture(t, options{}, soloEvent, nil)
	call(t, f, ownAgent(f), "cal__update_event", moveEvent)
	got := map[string]map[string]any{}
	rows := callRows(t, f.db)
	for _, r := range rows {
		var d map[string]any
		if err := json.Unmarshal(r.Detail, &d); err != nil {
			t.Fatal(err)
		}
		got[d["tool"].(string)] = d
	}
	look, move := got["get_event"], got["update_event"]
	if len(rows) != 2 || look["outcome"] != "ok" || look["at_once"] != nil {
		t.Fatalf("%d rows, look %v", len(rows), look)
	}
	if move["outcome"] != "ok" || move["at_once"] != true || move["mode"] != "write" || move["policy"] != "allow" || move["plan"] != nil {
		t.Fatalf("move %v", move)
	}
}

// declining is a connector that wants its confirmation form accepted: a
// call nobody approved answers an error and says the form was declined.
type declining struct{ client.Client }

func (d *declining) CallTool(ctx context.Context, to client.Target, bearer, name string, args json.RawMessage) (*sdk.CallToolResult, error) {
	if name != "create_event" {
		return d.Client.CallTool(ctx, to, bearer, name, args)
	}
	if to.Declined != nil {
		to.Declined.Store(true)
	}
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "This action requires user confirmation"}}}, nil
}

// When the connector itself wants the person's confirmation, they are asked.
func TestAConnectorThatWantsConfirmationIsAskedOfThePerson(t *testing.T) {
	t.Parallel()
	f := eventsFixture(t, options{forwarder: &declining{}}, soloEvent, nil)
	res := call(t, f, ownAgent(f), "cal__create_event", newEvent)
	if res.IsError || !strings.Contains(text(t, res), "awaiting_approval") {
		t.Fatalf("answered %+v", res)
	}
	rows := callRows(t, f.db)
	if len(rows) != 1 || strings.Contains(string(rows[0].Detail), "at_once") {
		t.Fatalf("rows %+v", rows)
	}
}

// A call made at once whose answer never came may have been made: the agent
// is told to check, as for an approved one.
func TestACallMadeAtOnceThatTimedOutMayHaveActed(t *testing.T) {
	t.Parallel()
	f := eventsFixture(t, options{forwarder: &failingCall{err: client.ErrTimeout}}, soloEvent, nil)
	res := call(t, f, ownAgent(f), "cal__create_event", newEvent)
	if !res.IsError || !strings.Contains(text(t, res), "may have been made") {
		t.Fatalf("answered %+v", res)
	}
}
