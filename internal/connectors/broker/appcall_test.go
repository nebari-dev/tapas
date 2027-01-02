package broker_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// postOnlyHi limits fake__post to the text "hi".
var postOnlyHi = model.JobRuleUse{Template: "argument-limits", Params: json.RawMessage(
	`{"tool": "fake__post", "arguments": ["text"], "limits": [{"argument": "text", "equals": "hi"}]}`)}

// appBroker is a broker over f's connector that decides an app's own
// rules with the shipped templates and the org rules with org.
func appBroker(t *testing.T, f *fixture, org policy.Checker) *broker.Broker {
	t.Helper()
	return appBrokerWith(t, f, org, &perPerson{tokens: map[string]string{"bob": bearer}})
}

// appBrokerWith is appBroker with tokens as the connections.
func appBrokerWith(t *testing.T, f *fixture, org policy.Checker, tokens connectors.TokenSource) *broker.Broker {
	t.Helper()
	return broker.New(broker.Config{
		Connectors: f.reg, Forwarder: &client.Client{HTTP: &http.Client{}}, Tokens: tokens, Policy: org, Audit: f.db.Audit(),
		PublicURL: "https://tapas.example.org", Plans: f.plans, JobPolicy: mustJobRules(t),
	})
}

// boardOf is the app board of alice, whose approved list lets it read with
// fake__echo and write with fake__post on conn, under rules.
func boardOf(conn connectors.Connector, rules ...model.JobRuleUse) *connectors.AppCaller {
	return &connectors.AppCaller{
		ID: "a-1", Name: "board", DisplayName: "Team board", Owner: "alice",
		Grant: model.AppConnectors{
			Calls: []model.JobConnectorCall{
				{Tool: "fake__echo", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"},
				{Tool: "fake__post", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "write"},
			},
			Rules: rules, Plan: "plan-7", ApprovedBy: "alice",
		},
	}
}

// proposals records the plans an app's writes became.
type proposals struct {
	mu  sync.Mutex
	got []actions.Proposal
}

func (p *proposals) propose(_ context.Context, pr actions.Proposal) (connectors.Proposed, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, pr)
	return connectors.Proposed{ID: "plan-9", ApproveURL: "https://tapas.example.org/approvals/plan-9"}, nil
}

// bobUsing is bob, who opened app, calling through it: no token at all.
func bobUsing(app *connectors.AppCaller, p *proposals) connectors.Caller {
	c := connectors.Caller{
		Principal: authz.Principal{ID: "bob", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember},
		App: app,
	}
	if p != nil {
		c.Propose = p.propose
	}
	return c
}

// An app's listed read runs as the person using the app, with their own
// connection; the org rules are told it is that app's call, under its
// owner's approval, for that person.
func TestAnAppsListedReadRunsAsThePersonUsingIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	org := &orgRules{}
	conns := &perPerson{tokens: map[string]string{"bob": bearer, "alice": "alices-own"}}
	res, _ := appBrokerWith(t, f, org, conns).Call(ctx, bobUsing(boardOf(f.conn), nil), "fake__echo", json.RawMessage(`{"text":"hi"}`))
	if res.IsError {
		t.Fatalf("%+v", text(t, res))
	}
	if len(conns.asked) != 1 || conns.asked[0] != "bob" {
		t.Fatalf("connections asked %v, want bob's only", conns.asked)
	}
	if got := f.fake.Calls(); len(got) != 1 || got[0].Tool != "echo" {
		t.Fatalf("forwarded %+v", got)
	}
	asked := org.asked()
	if len(asked) != 1 {
		t.Fatalf("org rules asked %d times", len(asked))
	}
	in := asked[0]
	want := policy.App{ID: "a-1", Name: "board", Owner: "alice", Plan: "plan-7"}
	if in.Who.Person != "bob" || in.App == nil || *in.App != want || in.Agent != (policy.Agent{}) || in.Grant != nil || in.Job != nil || in.Phase != policy.PhaseRead {
		t.Fatalf("org input %+v app %+v", in, in.App)
	}
}

// A write a rule of the app's list covers runs without a plan when the
// rule allows it, and is refused when it does not. A write no rule covers
// becomes the person's own plan, which they approve as any connector write.
func TestAnAppsWriteRunsOnlyWhereItsLimitsAllowIt(t *testing.T) {
	t.Parallel()
	t.Run("allowed by its rule", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, options{})
		org := &orgRules{}
		p := &proposals{}
		res, _ := appBroker(t, f, org).Call(ctx, bobUsing(boardOf(f.conn, postOnlyHi), p), "fake__post", json.RawMessage(`{"text":"hi"}`))
		if res.IsError || len(f.fake.Calls()) != 1 || len(p.got) != 0 {
			t.Fatalf("result %+v, forwarded %d, proposed %d", res, len(f.fake.Calls()), len(p.got))
		}
		if in := org.asked(); len(in) != 1 || in[0].Phase != policy.PhaseApply || in[0].App == nil {
			t.Fatalf("org asked %+v", in)
		}
	})
	t.Run("denied by its rule", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, options{})
		p := &proposals{}
		res, _ := appBroker(t, f, &orgRules{}).Call(ctx, bobUsing(boardOf(f.conn, postOnlyHi), p), "fake__post", json.RawMessage(`{"text":"bye"}`))
		if !res.IsError || len(f.fake.Calls()) != 0 || len(p.got) != 0 {
			t.Fatalf("result %+v, forwarded %d, proposed %d", res, len(f.fake.Calls()), len(p.got))
		}
		if got := text(t, res); !strings.HasPrefix(got, reasons.Msg(reasons.MsgAppCallDeniedByAppRule, "fake__post", "")[:20]) {
			t.Fatalf("answer %q", got)
		}
	})
	t.Run("covered by no rule", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, options{})
		p := &proposals{}
		res, _ := appBroker(t, f, &orgRules{}).Call(ctx, bobUsing(boardOf(f.conn), p), "fake__post", json.RawMessage(`{"text":"bye"}`))
		if res.IsError || len(f.fake.Calls()) != 0 || len(p.got) != 1 {
			t.Fatalf("result %+v, forwarded %d, proposed %d", res, len(f.fake.Calls()), len(p.got))
		}
		if got := p.got[0]; got.Action != actions.ConnectorCall || got.Target != "fake__post" {
			t.Fatalf("proposed %+v", got)
		}
		if out, _ := res.StructuredContent.(map[string]any); out["state"] != "awaiting_approval" || out["planId"] != "plan-9" {
			t.Fatalf("answer %+v", res.StructuredContent)
		}
	})
}

// The org rules win: their deny refuses a call the app's rules allow, and
// their require_approval makes such a write the person's plan.
func TestTheOrgRulesWinOverAnAppsList(t *testing.T) {
	t.Parallel()
	t.Run("deny", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, options{})
		org := &orgRules{decide: func(policy.Input) policy.Decision {
			return policy.Decision{Effect: policy.Deny, Reason: "Not from apps."}
		}}
		res, _ := appBroker(t, f, org).Call(ctx, bobUsing(boardOf(f.conn, postOnlyHi), &proposals{}), "fake__post", json.RawMessage(`{"text":"hi"}`))
		if !res.IsError || len(f.fake.Calls()) != 0 || !strings.Contains(text(t, res), "Not from apps") {
			t.Fatalf("result %+v, forwarded %d", res, len(f.fake.Calls()))
		}
	})
	t.Run("require approval", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, options{})
		org := &orgRules{decide: func(policy.Input) policy.Decision { return policy.Decision{Effect: policy.RequireApproval} }}
		p := &proposals{}
		res, _ := appBroker(t, f, org).Call(ctx, bobUsing(boardOf(f.conn, postOnlyHi), p), "fake__post", json.RawMessage(`{"text":"hi"}`))
		if res.IsError || len(f.fake.Calls()) != 0 || len(p.got) != 1 {
			t.Fatalf("result %+v, forwarded %d, proposed %d", res, len(f.fake.Calls()), len(p.got))
		}
	})
	// Asking the person never stretches the app's limits: a write outside
	// them is refused, not planned.
	t.Run("require approval outside the app's limits", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, options{})
		org := &orgRules{decide: func(policy.Input) policy.Decision { return policy.Decision{Effect: policy.RequireApproval} }}
		p := &proposals{}
		res, _ := appBroker(t, f, org).Call(ctx, bobUsing(boardOf(f.conn, postOnlyHi), p), "fake__post", json.RawMessage(`{"text":"bye"}`))
		if !res.IsError || len(f.fake.Calls()) != 0 || len(p.got) != 0 {
			t.Fatalf("result %+v, forwarded %d, proposed %d", res, len(f.fake.Calls()), len(p.got))
		}
	})
}

// A call the app's list does not allow is refused, naming the tool, before
// anything is forwarded: a tool not listed, a connector moved or made again
// since the owner approved, a tool whose mode the admin changed, and a
// caller that came with a token, which no app's call does.
func TestAnAppsCallOutsideItsListIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		tool   string
		edit   func(c *connectors.Caller)
		want   string
		denied bool
	}{
		{name: "not listed", tool: "fake__post", edit: func(c *connectors.Caller) { c.App.Grant.Calls = c.App.Grant.Calls[:1] },
			want: reasons.Msg(reasons.MsgAppCallNotListed, "fake__post")},
		{name: "connector moved", tool: "fake__echo", edit: func(c *connectors.Caller) { c.App.Grant.Calls[0].ConnectorURL = "https://elsewhere.example/mcp" },
			want: reasons.Msg(reasons.MsgAppCallChanged, "fake__echo")},
		{name: "mode changed", tool: "fake__echo", edit: func(c *connectors.Caller) { c.App.Grant.Calls[0].Mode = "write" },
			want: reasons.Msg(reasons.MsgAppCallChanged, "fake__echo")},
		{name: "with a token", tool: "fake__echo", edit: func(c *connectors.Caller) { c.Token = token.Token{ID: "t-1", Owner: "bob"} },
			want: reasons.Msg(reasons.MsgConnectorNotForAppTokens)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			c := bobUsing(boardOf(f.conn), &proposals{})
			tc.edit(&c)
			res, _ := appBroker(t, f, &orgRules{}).Call(ctx, c, tc.tool, json.RawMessage(`{"text":"hi"}`))
			if !res.IsError || len(f.fake.Calls()) != 0 || text(t, res) != tc.want {
				t.Fatalf("result %q, forwarded %d", text(t, res), len(f.fake.Calls()))
			}
		})
	}
}

// A person who has not connected the service is told so, with where to
// connect it.
func TestAnAppsCallForAPersonNotConnectedSaysWhereToConnect(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	c := bobUsing(boardOf(f.conn), nil)
	c.Principal.ID = "carol"
	res, _ := appBroker(t, f, &orgRules{}).Call(ctx, c, "fake__echo", json.RawMessage(`{}`))
	if !res.IsError || !strings.Contains(text(t, res), "https://tapas.example.org/settings/connections") {
		t.Fatalf("result %q", text(t, res))
	}
}

// Every call an app makes is audited as the person's, naming the app and
// its owner and the tool.
func TestAnAppsCallIsAuditedWithTheAppAndItsOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	appBroker(t, f, &orgRules{}).Call(ctx, bobUsing(boardOf(f.conn), nil), "fake__echo", json.RawMessage(`{}`))
	rows := callRows(t, f.db)
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	var d map[string]any
	if err := json.Unmarshal(rows[0].Detail, &d); err != nil {
		t.Fatal(err)
	}
	if rows[0].Actor != "bob" || d["tool"] != "echo" || d["app"] != "a-1" || d["appName"] != "board" || d["appOwner"] != "alice" || d["outcome"] != "ok" {
		t.Fatalf("row %+v detail %v", rows[0], d)
	}
}

// ownOrShared is a token source with a shared account beside people's own:
// a caller without an own account gets the shared one's token, unless the
// caller takes the person's own alone (Caller.OwnOnly). The connector takes
// the shared one's token, so a call made with it counts as made.
type ownOrShared struct {
	own map[string]string
}

func (s ownOrShared) Token(context.Context, connectors.Connector, string) (string, error) {
	return bearer, nil
}

func (s ownOrShared) TokenFor(_ context.Context, _ connectors.Connector, caller connectors.Caller) (string, error) {
	switch tok := s.own[caller.Principal.ID]; {
	case tok != "":
		return tok, nil
	case caller.OwnOnly:
		return "", connectors.ErrNotConnected
	}
	return bearer, nil
}

// An app calls with the visitor's own account or none: a visitor without
// one is told to connect, and is never served from an account shared with
// them. That holds for the app's read, its write when it is asked for, and
// that write when the visitor approves it in their browser.
func TestAnAppNeverCallsWithASharedAccount(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	bob := connectors.Caller{Principal: authz.Principal{ID: "bob", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember}}
	with := func(own map[string]string) (*broker.Broker, *broker.CallAction) {
		b := appBrokerWith(t, f, &orgRules{}, ownOrShared{own: own})
		return b, b.Action(func(context.Context) connectors.Caller { return bob })
	}
	write := actions.Proposal{Action: actions.ConnectorCall, Target: "fake__post", Params: map[string]string{"arguments": `{"text":"bye"}`}}
	_, connected := with(map[string]string{"bob": bearer})
	planned, err := connected.PlanFor(ctx, bobUsing(boardOf(f.conn), nil), write)
	if err != nil {
		t.Fatal(err)
	}

	b, act := with(nil)
	if _, answer := b.AppCall(ctx, bobUsing(boardOf(f.conn), nil), "fake__echo", json.RawMessage(`{}`)); answer != broker.AppNotConnected {
		t.Errorf("a read without an own account: %v, want not connected", answer)
	}
	if _, err := act.PlanFor(ctx, bobUsing(boardOf(f.conn), nil), write); err == nil {
		t.Error("a write without an own account was planned")
	}
	if err := act.Apply(ctx, planned.Proposal); err == nil {
		t.Error("an approved write was made without an own account")
	}
	if got := f.fake.Calls(); len(got) != 0 {
		t.Errorf("forwarded %+v", got)
	}
}

// An app's write is planned for the person using the app, recording the
// app, so the org rules are told of it again when the person approves it
// in the browser. A plan proposed any other way records no app, whatever
// its parameters say.
func TestAnAppsWriteIsThePersonsPlanNamingTheApp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	org := &orgRules{}
	b := appBroker(t, f, org)
	bobInBrowser := connectors.Caller{Principal: authz.Principal{ID: "bob", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember}}
	act := b.Action(func(context.Context) connectors.Caller { return bobInBrowser })
	write := actions.Proposal{Action: actions.ConnectorCall, Target: "fake__post", Params: map[string]string{"arguments": `{"text":"bye"}`}}
	pl, err := act.PlanFor(ctx, bobUsing(boardOf(f.conn), nil), write)
	if err != nil {
		t.Fatal(err)
	}
	var via policy.App
	if pl.Owner != "bob" || json.Unmarshal([]byte(pl.Params["via"]), &via) != nil || via != (policy.App{ID: "a-1", Name: "board", Owner: "alice", Plan: "plan-7"}) {
		t.Fatalf("planned %+v", pl.Proposal)
	}
	if err := act.Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	asked := org.asked()
	last := asked[len(asked)-1]
	if last.Phase != policy.PhaseApply || last.App == nil || *last.App != via || last.Approval == nil || len(f.fake.Calls()) != 1 {
		t.Fatalf("org asked %+v, forwarded %d", last, len(f.fake.Calls()))
	}

	t.Run("not through an app", func(t *testing.T) {
		forged := actions.Proposal{Action: actions.ConnectorCall, Target: "fake__post", Params: map[string]string{"arguments": `{}`, "via": pl.Params["via"]}}
		bob := bobInBrowser
		bob.Token = token.Token{ID: "t-2", Owner: "bob"}
		pl, err := b.Action(func(context.Context) connectors.Caller { return bob }).Plan(ctx, forged)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := pl.Params["via"]; ok {
			t.Fatalf("planned %+v", pl.Params)
		}
	})
}
