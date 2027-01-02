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
	"github.com/nebari-dev/javo/internal/connectors/vault"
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

// An app calls with the visitor's own account or none, whatever shared
// account they may use and chose for their agents. That holds for the app's
// read, for its write when it is asked for, and for a write they approve in
// their browser, also one recorded with the shared account. The connections
// are the vault's own, as on a running platform.
func TestAnAppNeverCallsWithASharedAccount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		chose, ownToken bool
	}{
		{name: "no own account"},
		{name: "chose the shared account", chose: true},
		{name: "chose the shared account beside their own", chose: true, ownToken: true},
	} {
		// setup is bob's caller through the app and in his browser.
		setup := func(t *testing.T) (*fixture, *broker.Broker, connectors.Caller, *broker.CallAction, actions.Proposal) {
			t.Helper()
			f := sharedFixture(t)
			b := appBrokerWith(t, f, &orgRules{}, f.vault)
			agent := chooses(t, f, person("bob", "sales", "team"), "Team")
			viaTeam, err := b.Action(func(context.Context) connectors.Caller { return agent }).Plan(ctx, proposal(`{"text":"bye"}`))
			if err != nil || viaTeam.Account == "" {
				t.Fatalf("his agent's plan by the shared account = %+v, %v", viaTeam, err)
			}
			if !tc.chose {
				chooses(t, f, agent, "")
			}
			if tc.ownToken {
				if err := f.vault.Put(ctx, admin, f.conn, "bob", vault.Tokens{Access: bearer}); err != nil {
					t.Fatal(err)
				}
				chooses(t, f, agent, "Team")
			}
			visitor := bobUsing(boardOf(f.conn), nil)
			visitor.Principal = agent.Principal
			browser := visitor
			browser.App = nil
			return f, b, visitor, b.Action(func(context.Context) connectors.Caller { return browser }), viaTeam.Proposal
		}
		// madeWith fails unless the calls made are n, all by bob's own account.
		madeWith := func(t *testing.T, f *fixture, n int) {
			t.Helper()
			calls := f.fake.Calls()
			if len(calls) != n {
				t.Fatalf("calls %+v, want %d", calls, n)
			}
			for _, c := range calls {
				if c.Bearer != bearer || c.Key != "" {
					t.Fatalf("call %+v, want his own account", c)
				}
			}
		}
		own := 0
		if tc.ownToken {
			own = 1
		}
		t.Run(tc.name+"/read", func(t *testing.T) {
			t.Parallel()
			f, b, visitor, _, _ := setup(t)
			_, answer := b.AppCall(ctx, visitor, "fake__echo", json.RawMessage(`{}`))
			if !tc.ownToken && answer != broker.AppNotConnected {
				t.Errorf("answer %v, want not connected", answer)
			}
			madeWith(t, f, own)
		})
		t.Run(tc.name+"/planned write", func(t *testing.T) {
			t.Parallel()
			f, _, visitor, act, _ := setup(t)
			pl, err := act.PlanFor(ctx, visitor, proposal(`{"text":"bye"}`))
			if !tc.ownToken {
				if err == nil {
					t.Fatalf("planned %+v", pl)
				}
				return
			}
			if err != nil || pl.Account != "" {
				t.Fatalf("plan = %+v, %v, want his own account", pl, err)
			}
			if err := act.Apply(ctx, pl.Proposal); err != nil {
				t.Fatal(err)
			}
			madeWith(t, f, 1)
		})
		t.Run(tc.name+"/approved write", func(t *testing.T) {
			t.Parallel()
			f, _, _, act, viaTeam := setup(t)
			viaTeam.Params["via"] = `{"id":"a-1","name":"board","owner":"alice","plan":"plan-7"}`
			if err := act.Apply(ctx, viaTeam); err == nil {
				t.Error("made")
			}
			madeWith(t, f, 0)
		})
	}
}

// A visitor who disconnects their own account between the app's write and
// their approval of it is refused, and nothing is sent: the shared account
// they chose for their agents does not take its place.
func TestAnAppsWriteIsNotMadeAfterItsPersonDisconnects(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	b := appBrokerWith(t, f, &orgRules{}, f.vault)
	if err := f.vault.Put(ctx, admin, f.conn, "bob", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	visitor := bobUsing(boardOf(f.conn), nil)
	visitor.Principal = chooses(t, f, person("bob", "sales", "team"), "Team").Principal
	browser := visitor
	browser.App = nil
	act := b.Action(func(context.Context) connectors.Caller { return browser })
	pl, err := act.PlanFor(ctx, visitor, proposal(`{"text":"bye"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.vault.Delete(ctx, admin, f.conn, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := act.Apply(ctx, pl.Proposal); err == nil || kind(t, err) != broker.RefusedNotConnected {
		t.Errorf("apply = %v, want not connected", err)
	}
	if calls := f.fake.Calls(); len(calls) != 0 {
		t.Errorf("sent %+v", calls)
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
