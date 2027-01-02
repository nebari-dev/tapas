package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// as is the connector-call action acting for c.
func as(f *fixture, c connectors.Caller) actions.Action {
	return f.b.Action(func(context.Context) connectors.Caller { return c })
}

// owner is alice in her browser session: how a plan is approved.
func owner() connectors.Caller {
	c := alice()
	c.Token, c.Client = token.Token{}, ""
	return c
}

func writer() connectors.Caller {
	c := alice()
	c.Token.Scope = token.ScopePropose
	return c
}

func proposal(args string) actions.Proposal {
	return actions.Proposal{Action: actions.ConnectorCall, Target: "fake__post", Params: map[string]string{"arguments": args}}
}

// kind is why the broker refused, from its typed refusal.
func kind(t *testing.T, err error) broker.Refused {
	t.Helper()
	var r *broker.Refusal
	if !errors.As(err, &r) {
		t.Fatalf("error %v is not a refusal", err)
	}
	return r.Kind
}

// Planning a call checks it and shows every argument as it will be sent,
// without reaching the connector.
func TestPlanningACallShowsItsExactArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	pl, err := as(f, writer()).Plan(ctx, proposal(`{ "channel": "c-1", "text": "hello",
		"blocks": [ {"type": "section"} ] }`))
	if err != nil {
		t.Fatal(err)
	}
	if pl.Summary != "Fake: post" || pl.Owner != "alice" || pl.TargetName != "Fake" || !pl.Destructive ||
		pl.Params["arguments"] != `{"channel":"c-1","text":"hello","blocks":[{"type":"section"}]}` {
		t.Fatalf("planned %+v", pl)
	}
	want := []actions.Change{{Field: "channel", To: "c-1"}, {Field: "text", To: "hello"}, {Field: "blocks › #1 › type", To: "section"}}
	if len(pl.Changes) != len(want) {
		t.Fatalf("changes %+v", pl.Changes)
	}
	for i := range want {
		if pl.Changes[i] != want[i] {
			t.Errorf("change %d: %+v, want %+v", i, pl.Changes[i], want[i])
		}
	}
	if len(f.fake.Calls()) != 0 {
		t.Fatalf("calls %v", f.fake.Calls())
	}
}

// Planning repeats every check of a call, as the person in the request.
func TestPlanningRepeatsTheCallsChecks(t *testing.T) {
	t.Parallel()
	bob := writer()
	bob.Principal = authz.Principal{ID: "bob", Groups: []string{"support"}}
	app := writer()
	app.Token.App = &token.App{Namespace: "ns", Name: "helper-1", Short: "helper"}
	var seen policy.Input
	cases := []struct {
		name   string
		o      options
		caller connectors.Caller
		p      actions.Proposal
		want   broker.Refused
	}{
		{"outside the groups", options{}, bob, proposal(`{}`), broker.RefusedNotFound},
		{"an app's token", options{}, app, proposal(`{}`), broker.RefusedForbidden},
		{"a browser session", options{}, owner(), proposal(`{}`), broker.RefusedForbidden},
		{"unknown tool", options{}, writer(), actions.Proposal{Action: actions.ConnectorCall, Target: "fake__nope"}, broker.RefusedNotFound},
		{"another owner", options{}, writer(), actions.Proposal{Action: actions.ConnectorCall, Target: "fake__post", Owner: "bob"}, broker.RefusedNotFound},
		{"not an object", options{}, writer(), proposal(`[1]`), broker.RefusedRejected},
		{"a field twice", options{}, writer(), proposal(`{"text":"hi","text":"bye"}`), broker.RefusedRejected},
		{"policy denies", options{policy: denyAll{&seen}}, writer(), proposal(`{}`), broker.RefusedForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.o)
			_, err := as(f, tc.caller).Plan(ctx, tc.p)
			if got := kind(t, err); got != tc.want {
				t.Fatalf("refused %v (%v), want %v", got, err, tc.want)
			}
		})
	}
	if seen.Phase != policy.PhasePropose || seen.Where.Mode != "write" || seen.Where.Tool != "post" || seen.Approval != nil {
		t.Fatalf("policy saw %+v", seen)
	}
}

// Applying sends exactly the stored arguments once, with the connection's
// token, and audits the call.
func TestApplyingSendsTheStoredArgumentsOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	pl, err := as(f, writer()).Plan(ctx, proposal(`{"text": "hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := as(f, owner()).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	calls := f.fake.Calls()
	if len(calls) != 1 || calls[0].Tool != "post" || calls[0].Bearer != bearer || string(calls[0].Arguments) != pl.Params["arguments"] {
		t.Fatalf("calls %+v", calls)
	}
	r := planThenApply(t, f.db)
	var d map[string]any
	if json.Unmarshal(r.Detail, &d) != nil || d["outcome"] != "ok" || d["mode"] != "write" || d["policy"] != "allow" ||
		r.Actor != "alice" || !r.Allowed {
		t.Fatalf("row %+v", r)
	}
}

// recording allows every call and keeps what it was asked.
type recording struct {
	mu   sync.Mutex
	seen []policy.Input
}

func (r *recording) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, in)
	return policy.Decision{Effect: policy.Allow, Rules: []string{}, Revision: "rev-1"}, nil
}

// Applying asks the policy as the plan's owner with the approval, and names
// the agent that proposed the call, as stored with the plan: an agent the
// rules deny cannot get a call made by having it approved.
func TestApplyingTellsThePolicyWhoProposedAndThatItIsApproved(t *testing.T) {
	t.Parallel()
	r := &recording{}
	f := newFixture(t, options{policy: r})
	agent := writer()
	agent.Token.App = &token.App{Namespace: "ns", Name: "helper-1", Short: "helper"}
	agent.AgentApp, agent.Agent = true, "helper"
	pl, err := as(f, agent).Plan(ctx, proposal(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := as(f, owner()).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	if len(r.seen) != 2 {
		t.Fatalf("asked %d times: %+v", len(r.seen), r.seen)
	}
	planned, applied := r.seen[0], r.seen[1]
	wantAgent := policy.Agent{Name: "helper", App: "helper-1", Token: "t-1"}
	if planned.Phase != policy.PhasePropose || planned.Agent != wantAgent || planned.Approval != nil {
		t.Fatalf("planning saw %+v", planned)
	}
	if applied.Phase != policy.PhaseApply || applied.Agent != wantAgent || applied.Approval == nil || applied.Approval.By != "alice" ||
		applied.Who.Person != "alice" || string(applied.What.Arguments) != `{"text":"hello"}` || applied.Where != planned.Where {
		t.Fatalf("applying saw %+v (approval %+v)", applied, applied.Approval)
	}
	// The agent cannot choose what the apply is told: the param is the
	// planner's, whatever the proposal carried.
	p := proposal(`{}`)
	p.Params["agent"] = `{"name":"someone-else"}`
	pl, err = as(f, agent).Plan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := as(f, owner()).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	if got := r.seen[len(r.seen)-1].Agent; got != wantAgent {
		t.Fatalf("applying saw agent %+v", got)
	}
}

// A plan whose record of the proposing agent cannot be read is not made:
// the policy could not be told who asked for it.
func TestApplyingAnUnreadableProposerDenies(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	pl, err := as(f, writer()).Plan(ctx, proposal(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"{not json", ""} {
		pl.Params["agent"] = agent
		if err := as(f, owner()).Apply(ctx, pl.Proposal); err == nil || len(f.fake.Calls()) != 0 {
			t.Fatalf("agent %q applied: %v, calls %v", agent, err, f.fake.Calls())
		}
		var d map[string]any
		if r := callRows(t, f.db)[0]; json.Unmarshal(r.Detail, &d) != nil || d["outcome"] != "denied_policy" || r.Allowed {
			t.Fatalf("agent %q row %+v", agent, r)
		}
	}
}

// A plan asked for through the API whose audit row cannot be written is
// not made: the row is the decision's only record.
func TestPlanningWithoutAnAuditRowIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{audit: brokenAudit{}})
	pctx := plans.Proposing(ctx)
	pl, err := as(f, writer()).Plan(pctx, proposal(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	svc := &plans.Service{DB: f.db}
	if _, err := svc.Create(pctx, "alice", plans.SourcePalette, plans.Requester{}, pl); kind(t, err) != broker.RefusedUnavailable {
		t.Fatalf("stored: %v", err)
	}
	if pending, err := svc.Pending(ctx, "alice"); err != nil || len(pending) != 0 {
		t.Fatalf("pending %+v, %v", pending, err)
	}
}

// A plan asked for through the API is audited once it is stored, naming
// it; one that could not be stored is audited as failed.
func TestPlanningThroughTheAPIAuditsThePlan(t *testing.T) {
	t.Parallel()
	for _, stored := range []bool{true, false} {
		f := newFixture(t, options{})
		pctx := plans.Proposing(ctx)
		pl, err := as(f, writer()).Plan(pctx, proposal(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if rows := callRows(t, f.db); len(rows) != 0 {
			t.Fatalf("audited before the plan was stored: %+v", rows)
		}
		cctx := pctx
		if !stored {
			var cancel context.CancelFunc
			cctx, cancel = context.WithCancel(pctx)
			cancel()
		}
		p, err := (&plans.Service{DB: f.db}).Create(cctx, "alice", plans.SourcePalette, plans.Requester{}, pl)
		if (err == nil) != stored {
			t.Fatalf("stored %v: %v", stored, err)
		}
		want := map[string]any{"outcome": "upstream_error", "plan": nil}
		if stored {
			want = map[string]any{"outcome": "proposed", "plan": plans.StoredID(p.ID)}
		}
		rows := callRows(t, f.db)
		var d map[string]any
		if len(rows) != 1 || json.Unmarshal(rows[0].Detail, &d) != nil || d["outcome"] != want["outcome"] || d["plan"] != want["plan"] {
			t.Fatalf("stored %v: rows %+v", stored, rows)
		}
	}
}

// planThenApply is the row of an apply, the newest of exactly two: the
// plan's row, then the apply's.
func planThenApply(t *testing.T, db *store.Store) store.AuditEvent {
	t.Helper()
	rows := callRows(t, db)
	var d map[string]any
	if len(rows) != 2 || json.Unmarshal(rows[1].Detail, &d) != nil || d["outcome"] != "proposed" {
		t.Fatalf("rows %+v", rows)
	}
	return rows[0]
}

// A plan asked for through the API, not through /mcp, is audited with the
// policy's decision too: allowed or denied.
func TestPlanningThroughTheAPIIsAudited(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		policy  policy.Checker
		outcome string
		effect  string
		allowed bool
	}{
		{"allowed", decided{policy.Decision{Effect: policy.Allow, Revision: "rev-1"}}, "proposed", "allow", true},
		{"held", decided{policy.Decision{Effect: policy.RequireApproval, Rules: []string{"Held"}, Revision: "rev-1"}}, "proposed", "require_approval", true},
		{"denied", decided{policy.Decision{Effect: policy.Deny, Reason: "No.", Rules: []string{"Never"}, Revision: "rev-1"}}, "denied_policy", "deny", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, options{policy: tc.policy})
			pctx := plans.Proposing(ctx)
			if pl, err := as(f, writer()).Plan(pctx, proposal(`{}`)); err == nil {
				if _, err := (&plans.Service{DB: f.db}).Create(pctx, "alice", plans.SourcePalette, plans.Requester{}, pl); err != nil {
					t.Fatal(err)
				}
			}
			rows := callRows(t, f.db)
			var d map[string]any
			if len(rows) != 1 || json.Unmarshal(rows[0].Detail, &d) != nil || d["outcome"] != tc.outcome || d["policy"] != tc.effect ||
				d["policyRevision"] != "rev-1" || rows[0].Allowed != tc.allowed || rows[0].Actor != "alice" {
				t.Fatalf("rows %+v", rows)
			}
		})
	}
}

// Anything that changed since the plan was made stops it before the
// connector: the plan fails with the reason.
func TestApplyingChecksAgain(t *testing.T) {
	t.Parallel()
	pl := func(t *testing.T, f *fixture) actions.Proposal {
		p, err := as(f, writer()).Plan(ctx, proposal(`{"text":"hello"}`))
		if err != nil {
			t.Fatal(err)
		}
		return p.Proposal
	}
	t.Run("disabled", func(t *testing.T) {
		f := newFixture(t, options{})
		p := pl(t, f)
		if _, err := f.reg.Update(ctx, admin, f.conn.ID, registry.Input{
			Slug: "fake", Name: "Fake", URL: f.fake.URL, Enabled: false, Rev: f.conn.Rev,
			AllowedGroups: []string{"sales"}, ToolModes: f.conn.ToolModes,
		}); err != nil {
			t.Fatal(err)
		}
		if err := as(f, owner()).Apply(ctx, p); err == nil || len(f.fake.Calls()) != 0 {
			t.Fatalf("applied: %v, calls %v", err, f.fake.Calls())
		}
	})
	// The person approved a call to one server: a connector moved to
	// another address, or deleted and made again under the same short name,
	// is not that one.
	t.Run("moved", func(t *testing.T) {
		f := newFixture(t, options{})
		p := pl(t, f)
		elsewhere := connectorstest.NewConnector(t, bearer)
		if _, err := f.reg.Update(ctx, admin, f.conn.ID, registry.Input{
			Slug: "fake", Name: "Fake", URL: elsewhere.URL, Enabled: true, Rev: f.conn.Rev,
			AllowedGroups: []string{"sales"}, ToolModes: f.conn.ToolModes,
		}); err != nil {
			t.Fatal(err)
		}
		if err := as(f, owner()).Apply(ctx, p); err == nil || len(f.fake.Calls()) != 0 || len(elsewhere.Calls()) != 0 {
			t.Fatalf("applied: %v, calls %v and %v", err, f.fake.Calls(), elsewhere.Calls())
		}
	})
	t.Run("made again", func(t *testing.T) {
		f := newFixture(t, options{})
		p := pl(t, f)
		if err := f.reg.Delete(ctx, admin, f.conn.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.reg.Create(ctx, admin, registry.Input{
			Slug: "fake", Name: "Fake", URL: f.fake.URL, Enabled: true,
			AllowedGroups: []string{"sales"}, ToolModes: f.conn.ToolModes,
		}); err != nil {
			t.Fatal(err)
		}
		if err := as(f, owner()).Apply(ctx, p); err == nil || len(f.fake.Calls()) != 0 {
			t.Fatalf("applied: %v, calls %v", err, f.fake.Calls())
		}
	})
	t.Run("policy", func(t *testing.T) {
		checker := &phased{deny: policy.PhaseApply}
		f := newFixture(t, options{policy: checker})
		p := pl(t, f)
		err := as(f, owner()).Apply(ctx, p)
		if err == nil || !strings.Contains(err.Error(), "not now") || len(f.fake.Calls()) != 0 {
			t.Fatalf("applied: %v, calls %v", err, f.fake.Calls())
		}
		var d map[string]any
		if r := planThenApply(t, f.db); json.Unmarshal(r.Detail, &d) != nil || d["outcome"] != "denied_policy" {
			t.Fatalf("row %+v", r)
		}
	})
	t.Run("approval is not enough", func(t *testing.T) {
		f := newFixture(t, options{policy: &phased{ask: policy.PhaseApply}})
		if err := as(f, owner()).Apply(ctx, pl(t, f)); err == nil || len(f.fake.Calls()) != 0 {
			t.Fatalf("applied: %v", err)
		}
	})
	t.Run("someone else", func(t *testing.T) {
		f := newFixture(t, options{})
		bob := owner()
		bob.Principal = authz.Principal{ID: "bob", Groups: []string{"sales"}}
		if err := as(f, bob).Apply(ctx, pl(t, f)); err == nil || len(f.fake.Calls()) != 0 {
			t.Fatalf("applied: %v", err)
		}
	})
}

// A tool error from the connector fails the plan, without the connector's
// own words, which could hold anything.
func TestAToolErrorFailsThePlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	pl, err := as(f, writer()).Plan(ctx, proposal(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	f.fake.ToolError(true)
	err = as(f, owner()).Apply(ctx, pl.Proposal)
	if err == nil || strings.Contains(err.Error(), "channel not found") || len(f.fake.Calls()) != 1 {
		t.Fatalf("applied: %v", err)
	}
	if kind(t, err) != broker.RefusedRejected || err.Error() != reasons.Msg(reasons.MsgConnectorCallFailed) {
		t.Fatalf("refusal %v", err)
	}
}

// An approved call the connector may have made but whose answer did not
// come back whole (it took too long, or was too large) fails the plan
// saying so, so the person checks the service before asking again; the
// audit row keeps what happened.
func TestAnApprovedCallWithNoAnswerMayHaveActed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, outcome, says string
		// timeout is short only where the case waits it out; the size case
		// gets seconds so a busy machine never times out before the check.
		timeout time.Duration
		knob    func(*connectorstest.Connector)
	}{
		{"timeout", "timeout", "did not answer in time", 200 * time.Millisecond, func(c *connectorstest.Connector) { c.Hang(true) }},
		{"too large", "upstream_error", "too large", 10 * time.Second, func(c *connectorstest.Connector) { c.Oversize(client.MaxResult + 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{forwarder: &client.Client{HTTP: &http.Client{}, CallTimeout: tc.timeout}})
			pl, err := as(f, writer()).Plan(ctx, proposal(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			tc.knob(f.fake)
			err = as(f, owner()).Apply(ctx, pl.Proposal)
			want := "so the change may have been made. Check Fake before you ask for it again."
			if err == nil || !strings.Contains(err.Error(), tc.says) || !strings.Contains(err.Error(), want) {
				t.Fatalf("applied: %v", err)
			}
			var d map[string]any
			if r := planThenApply(t, f.db); json.Unmarshal(r.Detail, &d) != nil || d["outcome"] != tc.outcome {
				t.Fatalf("row %+v", r)
			}
		})
	}
}

// phased denies at phase deny and asks for approval at phase ask.
type phased struct{ deny, ask policy.Phase }

func (p *phased) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	switch in.Phase {
	case p.deny:
		return policy.Decision{Effect: policy.Deny, Reason: "Posting is not now."}, nil
	case p.ask:
		return policy.Decision{Effect: policy.RequireApproval}, nil
	}
	return policy.Decision{Effect: policy.Allow}, nil
}

// targets records the targets a forwarder was called with, then lets the
// fake connector answer.
type targets struct {
	client.Forwarder
	mu   sync.Mutex
	seen []client.Target
}

func (r *targets) CallTool(ctx context.Context, t client.Target, bearer, name string, args json.RawMessage) (*sdk.CallToolResult, error) {
	r.mu.Lock()
	r.seen = append(r.seen, t)
	r.mu.Unlock()
	return r.Forwarder.CallTool(ctx, t, bearer, name, args)
}

// asking is a connector whose form an approval does not answer.
type asking struct {
	client.Forwarder
	failed bool
	err    error
}

func (a asking) CallTool(_ context.Context, to client.Target, _, _ string, _ json.RawMessage) (*sdk.CallToolResult, error) {
	q := "Remove it for all 40 guests?"
	to.Asked.Store(&q)
	if a.err != nil {
		return nil, a.err
	}
	return &sdk.CallToolResult{IsError: a.failed, Content: []sdk.Content{&sdk.TextContent{Text: "declined"}}}, nil
}

// What a connector asked that the approval did not answer is told to the
// person, and to them alone.
func TestAQuestionTheApprovalDoesNotAnswerIsToldToThePerson(t *testing.T) {
	t.Parallel()
	// Some servers answer a declined form with a tool error or an error of
	// the protocol, others with neither.
	fwd := &client.Client{HTTP: &http.Client{}}
	for _, a := range []asking{{fwd, true, nil}, {fwd, false, nil}, {fwd, false, errors.New("declined")}, {fwd, false, client.ErrTimeout}} {
		f := newFixture(t, options{forwarder: a})
		pl, err := as(f, writer()).Plan(ctx, proposal(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		err = as(f, owner()).Apply(ctx, pl.Proposal)
		var r *broker.Refusal
		if !errors.As(err, &r) || r.Said != "Fake asked something that your approval does not answer, so it was left unanswered. Check Fake, and make the change there if it was not made. It asked: Remove it for all 40 guests?" ||
			strings.Contains(r.Error(), "guests") {
			t.Fatalf("refused %#v", err)
		}
	}
}

// Only the call that applies an approved plan tells the connector it was
// approved; a read the agent makes on its own does not.
func TestOnlyAnApprovedCallIsMarkedApproved(t *testing.T) {
	t.Parallel()
	rec := &targets{Forwarder: &client.Client{HTTP: &http.Client{}}}
	f := newFixture(t, options{forwarder: rec})
	call(t, f, alice(), "fake__echo", `{}`)
	pl, err := as(f, writer()).Plan(ctx, proposal(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := as(f, owner()).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	if len(rec.seen) != 2 || rec.seen[0].Approved || !rec.seen[1].Approved {
		t.Fatalf("targets %+v", rec.seen)
	}
}

// A decided plan about a connector records the connector's ID, found by its
// short name when the call was proposed, and its exported event has the
// short name as object.id; a plan with no pinned connector (Plan refuses a
// connector that does not exist, so none is pinned) records no ID and
// exports no object.id.
func TestAConnectorCallPlanIsAuditedWithTheConnectorsID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	pl, err := as(f, writer()).Plan(ctx, proposal(`{"text": "hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		p      actions.Proposal
		wantID string
		export string
	}{
		{"a planned call", pl.Proposal, f.conn.ID, "fake"},
		{"a plan with no pinned connector", actions.Proposal{Action: actions.ConnectorCall, Target: "ghost__post", Owner: "alice"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := f.b.Action(func(context.Context) connectors.Caller { return owner() }).PlanAudit(tc.p)
			slug, tool, _ := connectors.SplitTool(tc.p.Target)
			if got.Kind != "connector" || got.Name != slug || got.ID != tc.wantID || got.Owner != "alice" || got.Detail["tool"] != tool {
				t.Errorf("audit %+v, want connector %s with ID %q", got, slug, tc.wantID)
			}
			ev := audit.Translate(audit.Row{ID: "e1", Action: "ActionApplied", At: time.Now(), Allowed: true, Via: "session",
				ObjectKind: got.Kind, ObjectName: got.Name, ObjectID: got.ID})
			if ev.ObjectID != tc.export {
				t.Errorf("exported object.id %q, want %q", ev.ObjectID, tc.export)
			}
		})
	}
}
