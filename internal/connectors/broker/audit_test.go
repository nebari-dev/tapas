package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// failingCall is a forwarder whose tool calls fail with err; listing works.
type failingCall struct {
	client.Client
	err error
}

func (f *failingCall) CallTool(context.Context, client.Target, string, string, json.RawMessage) (*sdk.CallToolResult, error) {
	return nil, f.err
}

// stepClock answers t0 on its first reading and t0 plus 412 ms after, so
// a call lasts 412 ms.
func stepClock() func() time.Time {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	first := true
	return func() time.Time {
		if first {
			first = false
			return t0
		}
		return t0.Add(412 * time.Millisecond)
	}
}

// callRows are the connector.call rows in the audit log.
func callRows(t *testing.T, db *store.Store) []store.AuditEvent {
	t.Helper()
	all, err := db.Audit().List(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.AuditEvent
	for _, e := range all {
		if e.Action == "connector.call" {
			out = append(out, e)
		}
	}
	return out
}

// Every way a call ends writes exactly one row naming who called which
// connector's tool and how it ended.
func TestEachOutcomeWritesOneRow(t *testing.T) {
	t.Parallel()
	app := alice()
	app.Token.App = &token.App{Namespace: "ns", Name: "helper-1", Short: "helper"}
	bob := alice()
	bob.Principal = authz.Principal{ID: "bob", Groups: []string{"support"}}
	bob.Token = token.Token{ID: "t-2", Owner: "bob"}
	agent := app
	agent.AgentApp, agent.Agent = true, "helper"
	var seen policy.Input

	cases := []struct {
		name    string
		o       options
		caller  connectors.Caller
		tool    string
		args    string
		allowed bool
		detail  map[string]any
		noID    bool
	}{
		{name: "ok", caller: alice(), tool: "fake__echo", args: `{"text":"hi"}`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "ok", "policy": "allow"}},
		{name: "agent", caller: agent, tool: "fake__echo", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "ok", "policy": "allow", "agent": "helper-1"}},
		{name: "tool_error", caller: alice(), tool: "fake__echo", args: `[1]`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "tool_error"}},
		{name: "proposed", caller: proposing(writer()), tool: "fake__post", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "post", "tool_offered": true, "mode": "write", "outcome": "proposed", "policy": "allow", "plan": plans.StoredID("h-1")}},
		{name: "read token proposing", caller: proposing(alice()), tool: "fake__post", args: `{}`, allowed: false,
			detail: map[string]any{"tool": "post", "tool_offered": true, "mode": "write", "outcome": "denied_token"}},
		{name: "policy denies proposing", o: options{policy: &phased{deny: policy.PhasePropose}}, caller: proposing(writer()), tool: "fake__post", args: `{}`, allowed: false,
			detail: map[string]any{"tool": "post", "tool_offered": true, "mode": "write", "outcome": "denied_policy", "policy": "deny"}},
		{name: "denied_token", caller: app, tool: "fake__echo", args: `{}`, allowed: false, noID: true,
			detail: map[string]any{"tool": "echo", "outcome": "denied_token", "agent": "helper-1"}},
		{name: "denied_authz", caller: bob, tool: "fake__echo", args: `{}`, allowed: false,
			detail: map[string]any{"tool": "echo", "outcome": "denied_authz"}},
		{name: "rules and revision", o: options{policy: decided{policy.Decision{Effect: policy.Allow, Rules: []string{}, Revision: "rev-1"}}}, caller: alice(), tool: "fake__echo", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "ok", "policy": "allow", "policyRevision": "rev-1"}},
		{name: "denying rules", o: options{policy: decided{policy.Decision{Effect: policy.Deny, Reason: "No.", Rules: []string{"A", "B"}, Revision: "rev-2"}}}, caller: alice(), tool: "fake__echo", args: `{}`, allowed: false,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "denied_policy", "policy": "deny", "policyRules": []any{"A", "B"}, "policyRevision": "rev-2"}},
		{name: "rules asking approval of a plan", o: options{policy: decided{policy.Decision{Effect: policy.RequireApproval, Rules: []string{"Held"}, Revision: "rev-3"}}}, caller: proposing(writer()), tool: "fake__post", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "post", "tool_offered": true, "mode": "write", "outcome": "proposed", "policy": "require_approval", "policyRules": []any{"Held"}, "policyRevision": "rev-3", "plan": plans.StoredID("h-1")}},
		{name: "rules denying a plan", o: options{policy: decided{policy.Decision{Effect: policy.Deny, Reason: "No.", Rules: []string{"Never"}, Revision: "rev-4"}}}, caller: proposing(writer()), tool: "fake__post", args: `{}`, allowed: false,
			detail: map[string]any{"tool": "post", "tool_offered": true, "mode": "write", "outcome": "denied_policy", "policy": "deny", "policyRules": []any{"Never"}, "policyRevision": "rev-4"}},
		{name: "read held for approval", o: options{policy: decidedAt{policy.PhaseRead: {Effect: policy.RequireApproval, Rules: []string{"Held reads"}, Revision: "rev-5"}}}, caller: proposing(writer()), tool: "fake__echo", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "write", "outcome": "proposed", "policy": "require_approval", "policyRules": []any{"Held reads"}, "policyRevision": "rev-5", "plan": plans.StoredID("h-1")}},
		{name: "denied_policy", o: options{policy: denyAll{&seen}}, caller: alice(), tool: "fake__echo", args: `{}`, allowed: false,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "denied_policy", "policy": "deny"}},
		{name: "not_connected", o: options{tokens: connectorstest.StaticToken("")}, caller: alice(), tool: "fake__echo", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "echo", "outcome": "not_connected"}},
		{name: "upstream_error", o: options{forwarder: &failingCall{err: client.ErrUpstream}}, caller: alice(), tool: "fake__echo", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "upstream_error", "policy": "allow"}},
		{name: "timeout", o: options{forwarder: &failingCall{err: client.ErrTimeout}}, caller: alice(), tool: "fake__echo", args: `{}`, allowed: true,
			detail: map[string]any{"tool": "echo", "tool_offered": true, "mode": "read", "outcome": "timeout", "policy": "allow"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.o.now = stepClock()
			f := newFixture(t, tc.o)
			c := tc.caller
			if c.Propose != nil {
				c.Propose = planWith(f)
			}
			res := call(t, f, c, tc.tool, tc.args)
			// A policy denial is marked in every phase, and only a denial is.
			m, _ := res.StructuredContent.(map[string]any)
			if denied := tc.detail["outcome"] == "denied_policy"; denied != (m["outcome"] == broker.DeniedOutcome) || denied && m["message"] != text(t, res) {
				t.Errorf("structured content %#v", res.StructuredContent)
			}
			rows := callRows(t, f.db)
			if len(rows) != 1 {
				t.Fatalf("%d rows: %+v", len(rows), rows)
			}
			r := rows[0]
			who := tc.caller.Principal.ID
			wantID := f.conn.ID
			if tc.noID {
				wantID = ""
			}
			if r.Actor != who || r.Via != "token:"+tc.caller.Token.ID || r.ObjectKind != "connector" || r.ObjectName != "fake" ||
				r.ObjectID != wantID || r.ObjectOwner != who || r.Allowed != tc.allowed {
				t.Errorf("row %+v", r)
			}
			want := map[string]any{
				"tool": "", "mode": "", "outcome": "", "agent": "", "client": "claude-code",
				"policy": "", "ms": float64(412),
			}
			maps.Copy(want, tc.detail)
			var got map[string]any
			if err := json.Unmarshal(r.Detail, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("detail\n got %v\nwant %v", got, want)
			}
		})
	}
}

// The row says whether the tool is one the connector offers: an agent can
// ask for any name, so a name on a row is only a tool's when it does. The
// key is left out, not false, for every other call.
func TestARowSaysWhetherTheToolIsOffered(t *testing.T) {
	t.Parallel()
	bob := alice()
	bob.Principal = authz.Principal{ID: "bob", Groups: []string{"support"}}
	for _, tc := range []struct {
		name    string
		o       options
		caller  connectors.Caller
		tool    string
		off     bool // the admin turned echo off
		page    bool // a page of Tapas reads, in place of an agent's call
		outcome string
		offered bool
	}{
		{name: "a listed tool that succeeds", tool: "fake__echo", outcome: "ok", offered: true},
		{name: "a listed tool that fails", o: options{forwarder: &failingCall{err: client.ErrUpstream}}, tool: "fake__echo", outcome: "upstream_error", offered: true},
		{name: "a listed tool the policy refuses", o: options{policy: decided{policy.Decision{Effect: policy.Deny}}}, tool: "fake__echo", outcome: "denied_policy", offered: true},
		{name: "a listed write tool a page may not read", caller: aliceOnHome(), tool: "fake__post", page: true, outcome: "denied_authz", offered: true},
		{name: "a name the connector does not list", tool: "fake__jane_doe_salary", outcome: "denied_authz"},
		{name: "a name on no connector", tool: "nosuch__echo", outcome: "denied_authz"},
		{name: "a tool that is off", tool: "fake__echo", off: true, outcome: "denied_authz"},
		{name: "a person the connector is not for", caller: bob, tool: "fake__echo", outcome: "denied_authz"},
		{name: "a person not connected", o: options{tokens: connectorstest.StaticToken("")}, tool: "fake__echo", outcome: "not_connected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.o)
			if tc.off {
				if _, err := f.reg.Update(ctx, admin, f.conn.ID, registry.Input{
					Slug: "fake", Name: "Fake", URL: f.fake.URL, Enabled: true, Rev: f.conn.Rev,
					AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"echo": connectors.ToolOff},
				}); err != nil {
					t.Fatal(err)
				}
			}
			c := tc.caller
			if c.Principal.ID == "" {
				c = alice()
			}
			if tc.page {
				f.b.Read(ctx, c, tc.tool, json.RawMessage(`{}`))
			} else {
				call(t, f, c, tc.tool, `{}`)
			}
			rows := callRows(t, f.db)
			var d map[string]any
			if len(rows) != 1 || json.Unmarshal(rows[0].Detail, &d) != nil || d["outcome"] != tc.outcome {
				t.Fatalf("rows %+v, want one with outcome %s", rows, tc.outcome)
			}
			got, there := d["tool_offered"]
			if there != tc.offered || there && got != true {
				t.Errorf("tool_offered = %v (there: %v), want it true or left out: %v", got, there, tc.offered)
			}
		})
	}
}

// decided answers d to every call.
type decided struct{ d policy.Decision }

func (c decided) Check(context.Context, policy.Input) (policy.Decision, error) { return c.d, nil }

// decidedAt answers the decision of a call's phase, and allow in the others.
type decidedAt map[policy.Phase]policy.Decision

func (c decidedAt) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	if d, ok := c[in.Phase]; ok {
		return d, nil
	}
	return policy.Decision{Effect: policy.Allow}, nil
}

// Listing tools records nothing.
func TestListingWritesNoRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	f.b.Tools(ctx, alice())
	if rows := callRows(t, f.db); len(rows) != 0 {
		t.Fatalf("rows %+v", rows)
	}
}

type brokenAudit struct{}

func (brokenAudit) Append(context.Context, store.AuditEvent) error { return errors.New("disk full") }

// When the row cannot be written the connector's answer is withheld and
// the call fails, so no unaudited data leaves.
func TestAFailedAuditWithholdsTheResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{audit: brokenAudit{}})
	res := call(t, f, alice(), "fake__echo", `{"text":"secret-payload"}`)
	if len(f.fake.Calls()) != 1 {
		t.Fatalf("calls %v", f.fake.Calls())
	}
	if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgServerError) {
		t.Fatalf("result %+v", res)
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "secret-payload") {
		t.Fatalf("result leaked: %s", b)
	}
}

// A call planned but not stored as a plan (the plans route refused after
// the checks passed) is audited as failed, never as proposed.
func TestAPlanNotStoredIsNotAuditedAsProposed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	c := writer()
	c.Propose = func(ctx context.Context, p actions.Proposal) (connectors.Proposed, error) {
		if _, err := as(f, writer()).Plan(ctx, p); err != nil {
			t.Fatal(err)
		}
		return connectors.Proposed{}, &connectors.ProposalRefused{Text: "Could not store the plan."}
	}
	call(t, f, c, "fake__post", `{}`)
	rows := callRows(t, f.db)
	var d map[string]any
	if len(rows) != 1 || json.Unmarshal(rows[0].Detail, &d) != nil || d["outcome"] != "tool_error" || d["plan"] != nil {
		t.Fatalf("rows %+v", rows)
	}
}

// An interactive call's audit detail is byte for byte what it was before
// jobs could make calls, but for tool_offered: no job, run, jobPolicy or
// jobPolicyRules (golden).
func TestAnInteractiveCallsAuditDetailIsUnchanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		o    options
		want string
	}{
		{name: "an allowed read", want: `{"tool":"echo","tool_offered":true,"mode":"read","outcome":"ok","agent":"","client":"claude-code","policy":"allow","ms":412}`},
		{name: "a read the rules deny", o: options{policy: decided{policy.Decision{Effect: policy.Deny, Reason: "No.", Rules: []string{"A"}, Revision: "rev-2"}}},
			want: `{"tool":"echo","tool_offered":true,"mode":"read","outcome":"denied_policy","agent":"","client":"claude-code","policy":"deny","policyRules":["A"],"policyRevision":"rev-2","ms":412}`},
		{name: "a read of a person not connected", o: options{tokens: connectorstest.StaticToken("")},
			want: `{"tool":"echo","mode":"","outcome":"not_connected","agent":"","client":"claude-code","policy":"","ms":412}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.o.now = stepClock()
			f := newFixture(t, tc.o)
			call(t, f, alice(), "fake__echo", `{"text":"hi"}`)
			rows := callRows(t, f.db)
			if len(rows) != 1 || string(rows[0].Detail) != tc.want {
				t.Fatalf("detail\n got %s\nwant %s", rows[0].Detail, tc.want)
			}
		})
	}
}

// overlongTool is a connector__tool name of 300 characters, longer than
// any name Tapas offers (connectors.MaxToolName).
var overlongTool = "x__" + strings.Repeat("y", 297)

// refusingTokens is a token source no one is connected to.
var refusingTokens = connectorstest.StaticToken("")

// A job's call Tapas refused is recorded against its run, with the run's
// attempt, the tool, the reason and the message the call was answered with,
// and its audit row is a refusal (Allowed false) naming the job and run. A
// call the connector failed, one that names no run of the job, and one
// Tapas could not check are not refusals.
func TestAJobsRefusedCallIsRecordedAgainstItsRun(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, tool string
		edit       func(*jobs, *broker.Config)
		// outcome is the audit's; reason "" means no refusal row.
		outcome string
		allowed bool
		reason  reasons.Code
		message string
		// unnamed is an overlong or malformed name: its audit row names no
		// connector and no tool. Every other row names the call's.
		unnamed bool
	}{
		{name: "a tool not on the list", tool: "fake__post", edit: func(j *jobs, _ *broker.Config) { j.grant.Connectors.Calls = j.grant.Connectors.Calls[:1] },
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallNotListed, "fake__post")},
		{name: "a void grant", edit: func(j *jobs, _ *broker.Config) { j.grant.Void = connectors.VoidJobChanged },
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallGrantJobChanged, "fake__echo")},
		{name: "a connector changed since approval", edit: func(j *jobs, _ *broker.Config) { j.grant.Connectors.Calls[0].ConnectorID = "old-id" },
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallConnectorChanged, "fake__echo")},
		{name: "a tool's mode changed since approval", edit: func(j *jobs, _ *broker.Config) { j.grant.Connectors.Calls[0].Mode = "write" },
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallGrantToolModeChanged, "fake__echo")},
		{name: "a tool the connector no longer offers", tool: "fake__gone", edit: func(j *jobs, _ *broker.Config) {
			c := j.grant.Connectors.Calls[1]
			c.Tool = "fake__gone"
			j.grant.Connectors.Calls = append(j.grant.Connectors.Calls, c)
		}, outcome: "denied_authz", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallToolUnavailable, "fake__gone")},
		{name: "a connector the owner may not use", edit: func(_ *jobs, c *broker.Config) { c.Tokens = notForCaller{} },
			outcome: "denied_authz", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallToolUnavailable, "fake__echo")},
		{name: "a listed tool whose connector is disabled", edit: func(_ *jobs, c *broker.Config) {
			c.Connectors = editedConnectors{Connectors: c.Connectors, edit: func(conn *connectors.Connector) { conn.Enabled = false }}
		}, outcome: "denied_authz", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallToolUnavailable, "fake__echo")},
		{name: "a listed tool whose connector was deleted", edit: func(_ *jobs, c *broker.Config) {
			c.Connectors = editedConnectors{Connectors: c.Connectors, err: store.ErrNotFound}
		}, outcome: "denied_authz", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallToolUnavailable, "fake__echo")},
		{name: "a listed tool whose connector the owner may no longer use", edit: func(_ *jobs, c *broker.Config) {
			c.Connectors = editedConnectors{Connectors: c.Connectors, edit: func(conn *connectors.Connector) { conn.AllowedGroups = []string{"finance"} }}
		}, outcome: "denied_authz", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallToolUnavailable, "fake__echo")},
		{name: "an unlisted tool on a slug that is no connector", tool: "nosuch__tool",
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallNotListed, "nosuch__tool")},
		{name: "a tool name longer than any connector's", tool: overlongTool,
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallNotListed, overlongTool), unnamed: true},
		{name: "a tool name whose slug is malformed", tool: "Not A Slug__echo",
			outcome: "denied_grant", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallNotListed, "Not A Slug__echo"), unnamed: true},
		{name: "a job rule's deny", edit: func(j *jobs, c *broker.Config) {
			j.grant.Connectors.Rules = []model.JobRuleUse{{Template: "max-calls-per-run", Params: json.RawMessage(`{"tool":"fake__echo","max":1}`)}}
			c.JobPolicy = &jobRules{d: policy.Decision{Effect: policy.Deny, Reason: "Only to the owner."}}
		}, outcome: "denied_policy", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallDeniedByJobRule, "fake__echo", "Only to the owner")},
		{name: "an org rule's deny", edit: func(_ *jobs, c *broker.Config) {
			c.Policy = decided{policy.Decision{Effect: policy.Deny, Reason: "Not today."}}
		}, outcome: "denied_policy", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, "fake__echo", "Not today")},
		{name: "an org rule asking approval", edit: func(_ *jobs, c *broker.Config) {
			c.Policy = decided{policy.Decision{Effect: policy.RequireApproval, Reason: "Ask first."}}
		}, outcome: "denied_policy", reason: reasons.ConnectorCallRefused, message: reasons.Msg(reasons.MsgJobCallNeedsApproval, "fake__echo", "Ask first")},
		{name: "a lapsed connection", edit: func(_ *jobs, c *broker.Config) { c.Tokens = refusingTokens },
			outcome: "denied_not_connected", reason: reasons.ConnectorNotConnected,
			message: reasons.Msg(reasons.MsgJobCallNotConnected, "fake__echo", "Fake", "https://tapas.example.org/settings/connections")},
		{name: "a connection made with client settings that changed", edit: func(_ *jobs, c *broker.Config) { c.Tokens = failingTokens{connectors.ErrClientChanged} },
			outcome: "denied_not_connected", reason: reasons.ConnectorNotConnected,
			message: reasons.Msg(reasons.MsgJobCallSettingsChanged, "fake__echo", "Fake", "https://tapas.example.org/settings/connections")},
		{name: "a vendor that does not answer the refresh is not a refusal", edit: func(_ *jobs, c *broker.Config) { c.Tokens = failingTokens{connectors.ErrUnavailable} },
			outcome: "upstream_error", allowed: true},
		{name: "a connection the connector refuses when listing", edit: func(_ *jobs, c *broker.Config) {
			c.Forwarder = unauthorizedList{realClient()}
		}, outcome: "denied_not_connected", reason: reasons.ConnectorNotConnected,
			message: reasons.Msg(reasons.MsgJobCallNotConnected, "fake__echo", "Fake", "https://tapas.example.org/settings/connections")},
		{name: "a connection the connector refuses when called", edit: func(_ *jobs, c *broker.Config) {
			c.Forwarder = &failingCall{err: client.ErrUnauthorized}
		}, outcome: "denied_not_connected", reason: reasons.ConnectorNotConnected,
			message: reasons.Msg(reasons.MsgJobCallNotConnected, "fake__echo", "Fake", "https://tapas.example.org/settings/connections")},
		{name: "a connector that fails is not a refusal", edit: func(_ *jobs, c *broker.Config) { c.Forwarder = &failingCall{err: client.ErrUpstream} },
			outcome: "upstream_error", allowed: true},
		{name: "a connector that times out is not a refusal", edit: func(_ *jobs, c *broker.Config) { c.Forwarder = &failingCall{err: client.ErrTimeout} },
			outcome: "timeout", allowed: true},
		{name: "a count that cannot be read is not a refusal", edit: func(j *jobs, _ *broker.Config) { j.runErr = errors.New("disk on fire") },
			outcome: "upstream_error", allowed: true},
		{name: "a run that is not the job's is not recorded against it", edit: func(j *jobs, _ *broker.Config) { j.err = store.ErrNotFound },
			outcome: "denied_token"},
		{name: "a call that went through", outcome: "ok", allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			cfg := jobConfig(f, j, allowAll{}, nil)
			cfg.Now = func() time.Time { return at }
			if tc.edit != nil {
				tc.edit(j, &cfg)
			}
			f.b = broker.New(cfg)
			tool := tc.tool
			if tool == "" {
				tool = "fake__echo"
			}
			res := call(t, f, jobCaller(), tool, `{"text":"secret-payload"}`)
			rows := callRows(t, f.db)
			if len(rows) != 1 || rows[0].Allowed != tc.allowed {
				t.Fatalf("rows %+v, want allowed %v", rows, tc.allowed)
			}
			var d map[string]any
			if err := json.Unmarshal(rows[0].Detail, &d); err != nil {
				t.Fatal(err)
			}
			wantJob := tc.outcome != "denied_token"
			if d["outcome"] != tc.outcome || (d["job"] == "job-1") != wantJob || (d["run"] == "run-1") != wantJob {
				t.Fatalf("detail %v", d)
			}
			// The row names the connector and tool the call named, refused
			// by its grant before any other check or not.
			wantConn, wantTool, _ := strings.Cut(tool, "__")
			if tc.unnamed {
				wantConn, wantTool = "", ""
			}
			if rows[0].ObjectName != wantConn || d["tool"] != wantTool {
				t.Fatalf("audit names connector %q, tool %v; want %q, %q", rows[0].ObjectName, d["tool"], wantConn, wantTool)
			}
			got := j.refusals()
			if tc.reason == "" {
				if len(got) != 0 {
					t.Fatalf("refusals %+v, want none", got)
				}
				return
			}
			want := []model.RunRefusal{{JobID: "job-1", RunID: "run-1", Attempt: "nightly-run-1-abcde", At: at,
				Reason: string(tc.reason), Tool: tool, Message: tc.message}}
			if !reflect.DeepEqual(got, want) || text(t, res) != tc.message {
				t.Fatalf("refusals\n %+v\nwant\n %+v\nanswer %q", got, want, text(t, res))
			}
			for _, r := range got {
				if strings.Contains(fmt.Sprint(r), "secret-payload") {
					t.Fatalf("an argument reached a refusal row: %+v", r)
				}
			}
		})
	}
}

// editedConnectors reads connectors through Connectors, changing each one
// BySlug answers with edit, or answering err instead.
type editedConnectors struct {
	broker.Connectors
	edit func(*connectors.Connector)
	err  error
}

func (e editedConnectors) BySlug(ctx context.Context, slug string) (connectors.Connector, error) {
	if e.err != nil {
		return connectors.Connector{}, e.err
	}
	conn, err := e.Connectors.BySlug(ctx, slug)
	if err == nil && e.edit != nil {
		e.edit(&conn)
	}
	return conn, err
}

// failingRefusals is a broker.Jobs whose refusal rows cannot be written.
type failingRefusals struct{ *jobs }

func (failingRefusals) Refuse(context.Context, model.RunRefusal) error {
	return errors.New("disk full")
}

// A refusal row that cannot be written leaves the call refused as it was,
// with its audit row.
func TestARefusalRowThatCannotBeWrittenKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		edit func(*jobs)
		tool string
		want string
	}{
		{name: "a void grant", edit: func(j *jobs) { j.grant.Void = connectors.VoidJobChanged }, tool: "fake__echo",
			want: reasons.Msg(reasons.MsgJobCallGrantJobChanged, "fake__echo")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			tc.edit(j)
			f.b = broker.New(jobConfig(f, failingRefusals{j}, allowAll{}, nil))
			res := call(t, f, jobCaller(), tc.tool, `{}`)
			if !res.IsError || text(t, res) != tc.want {
				t.Fatalf("got %+v, want %q", res.Content, tc.want)
			}
			if rows := callRows(t, f.db); len(rows) != 1 || rows[0].Allowed {
				t.Fatalf("rows %+v", rows)
			}
		})
	}
}

// unauthorizedList is a forwarder whose connector refuses the token when its
// tools are listed.
type unauthorizedList struct{ client.Forwarder }

func (unauthorizedList) ListTools(context.Context, client.Target, string) ([]*sdk.Tool, error) {
	return nil, client.ErrUnauthorized
}

// notForCaller is a token source whose connector the caller may never use.
type notForCaller struct{}

func (notForCaller) Token(context.Context, connectors.Connector, string) (string, error) {
	return "", connectors.ErrNotForCaller
}
