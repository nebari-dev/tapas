package broker_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// appWriter is a fake broker.AppWriter: PlanApp answers planned (or err),
// ApplyApp keeps what it was asked to write and answers applyErr.
type appWriter struct {
	mu       sync.Mutex
	planned  connectors.AppPlanned
	err      error
	asked    []string
	applied  []appliedApp
	applyErr error
}

type appliedApp struct {
	target string
	pin    connectors.AppPin
	grant  model.AppConnectors
}

func (w *appWriter) PlanApp(_ context.Context, target string) (connectors.AppPlanned, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, target)
	return w.planned, w.err
}

func (w *appWriter) ApplyApp(_ context.Context, target string, pin connectors.AppPin, c model.AppConnectors) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.applied = append(w.applied, appliedApp{target: target, pin: pin, grant: c})
	return w.applyErr
}

// board is alice's app board as the apps API read it.
func board() connectors.AppPlanned {
	return connectors.AppPlanned{ID: "app-1", Name: "board", DisplayName: "Team board", Owner: "alice", OwnerEmail: "alice@example.com", RunsDigest: "digest-1"}
}

// appProposalOf is an app-connectors proposal for app board with calls and
// rules, a JSON list.
func appProposalOf(rules string, calls ...string) actions.Proposal {
	list, _ := json.Marshal(calls)
	return actions.Proposal{Action: actions.AppConnectors, Target: "board", Params: map[string]string{
		"app": fmt.Sprintf(`{"calls": %s, "rules": %s}`, list, rules),
	}}
}

func appAction(b *broker.Broker, c connectors.Caller, w broker.AppWriter) *broker.AppAction {
	return b.AppAction(func(context.Context) connectors.Caller { return c }, w, broker.AppActionOptions{Enabled: true})
}

const mergeLimit = `{"template": "argument-limits", "params": {"tool": "github__merge_everything", "arguments": ["owner"], "limits": [{"argument": "owner", "equals": "nebari-dev"}]}}`

// An app lists the calls it makes and the limits on them in the shape a
// job does; a write with no limit may be listed, since each of its calls
// then asks the person using the app. The approval page shows the app, the
// calls and the limits in the platform's words.
func TestPlanningAnAppsCalls(t *testing.T) {
	t.Parallel()
	b := planBroker(t, &orgRules{}, nil)
	w := &appWriter{planned: board()}
	pl, err := appAction(b, piAgent(), w).Plan(ctx, appProposalOf("["+repoRule+", "+mergeLimit+"]", "github__get_file_contents", "github__create_branch", "github__merge_everything", "github__delete_file"))
	if err != nil {
		t.Fatal(err)
	}
	if pl.Owner != "alice" || pl.Target != "board" || pl.TargetName != "Team board" || pl.App == nil {
		t.Fatalf("planned %+v", pl)
	}
	a := pl.App
	if a.ID != "app-1" || a.Name != "board" || a.DisplayName != "Team board" || a.Owner != "alice" {
		t.Errorf("app %+v", a)
	}
	wantCalls := []actions.JobPlanCall{
		{Connector: "github", ConnectorName: "GitHub", Tool: "github__get_file_contents", Mode: "read"},
		{Connector: "github", ConnectorName: "GitHub", Tool: "github__create_branch", Mode: "write"},
		{Connector: "github", ConnectorName: "GitHub", Tool: "github__merge_everything", Mode: "write"},
		{Connector: "github", ConnectorName: "GitHub", Tool: "github__delete_file", Mode: "write"},
	}
	if !reflect.DeepEqual(a.Calls, wantCalls) {
		t.Errorf("calls %+v", a.Calls)
	}
	if len(a.Rules) != 2 || a.Rules[0].Tool != "github__create_branch" || a.Rules[1].Tool != "github__merge_everything" {
		t.Errorf("rules %+v", a.Rules)
	}
	for _, r := range a.Rules {
		if r.Title == "" || strings.Contains(r.Title+r.Description, "job") {
			t.Errorf("rule %+v is not worded for an app", r)
		}
	}
	if !strings.Contains(pl.Summary, "Team board") {
		t.Errorf("summary %q names no app", pl.Summary)
	}
}

func TestPlanningAnAppsCallsRefuses(t *testing.T) {
	t.Parallel()
	inBrowser := aliceInBrowser()
	bobsAgent := piAgent()
	bobsAgent.Principal.ID, bobsAgent.Token.Owner = "bob", "bob"
	others := board()
	others.OthersCode = true
	isOwnerLimit := `{"template": "argument-limits", "params": {"tool": "gmail__send_message", "arguments": ["to", "cc", "bcc", "subject", "body"], "limits": [{"argument": "to", "isOwner": true}]}}`
	callCap := `{"template": "max-calls-per-run", "params": {"tool": "github__get_file_contents", "n": 3}}`
	for _, tc := range []struct {
		name    string
		caller  connectors.Caller
		planned connectors.AppPlanned
		p       actions.Proposal
		off     bool
		kind    broker.Refused
		says    string
	}{
		{name: "app plans off", caller: piAgent(), off: true, p: appProposalOf("[]", "github__get_file_contents"), kind: broker.RefusedUnsupported, says: reasons.Msg(reasons.MsgAppPlansOff)},
		{name: "a browser session", caller: inBrowser, p: appProposalOf("[]", "github__get_file_contents"), kind: broker.RefusedForbidden},
		{name: "another person's app", caller: bobsAgent, p: func() actions.Proposal {
			p := appProposalOf("[]", "github__get_file_contents")
			p.Owner = "alice"
			return p
		}(), kind: broker.RefusedForbidden, says: reasons.Msg(reasons.MsgAppPlanOwnerOnly)},
		{name: "an app running others' code", caller: piAgent(), planned: others, p: appProposalOf("[]", "github__get_file_contents"), kind: broker.RefusedRejected, says: reasons.Msg(reasons.MsgAppPlanOthersCode, "Team board")},
		{name: "a Frames tool", caller: piAgent(), p: appProposalOf("[]", "frames__list_frames"), kind: broker.RefusedRejected, says: reasons.Msg(reasons.MsgAppPlanFramesTool, "frames__list_frames")},
		{name: "no calls", caller: piAgent(), p: appProposalOf("[]"), kind: broker.RefusedRejected, says: reasons.Msg(reasons.MsgAppPlanNoCalls)},
		{name: "a field it does not know", caller: piAgent(), p: actions.Proposal{Action: actions.AppConnectors, Target: "board", Params: map[string]string{
			"app": `{"calls": ["github__get_file_contents"], "rules": [], "job": {}}`}}, kind: broker.RefusedRejected, says: reasons.Msg(reasons.MsgAppPlanBodyInvalid)},
		{name: "a rule about the job's owner", caller: piAgent(), p: appProposalOf("["+ownerRule+"]", "gmail__send_message"), kind: broker.RefusedRejected,
			says: reasons.Msg(reasons.MsgAppPlanRuleNotForApps, 1, "recipient-is-owner")},
		{name: "a cap per run", caller: piAgent(), p: appProposalOf("["+callCap+"]", "github__get_file_contents"), kind: broker.RefusedRejected,
			says: reasons.Msg(reasons.MsgAppPlanRuleNotForApps, 1, "max-calls-per-run")},
		{name: "a limit to the owner's address", caller: piAgent(), p: appProposalOf("["+isOwnerLimit+"]", "gmail__send_message"), kind: broker.RefusedRejected,
			says: reasons.Msg(reasons.MsgAppPlanRuleNotForApps, 1, "argument-limits")},
		{name: "an unknown tool", caller: piAgent(), p: appProposalOf("[]", "github__nope"), kind: broker.RefusedNotFound},
		{name: "a connector not connected", caller: piAgent(), p: appProposalOf("[]", "notion__search"), kind: broker.RefusedNotConnected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			planned := tc.planned
			if planned.ID == "" {
				planned = board()
			}
			b := planBroker(t, &orgRules{}, nil)
			w := &appWriter{planned: planned}
			o := broker.AppActionOptions{Enabled: !tc.off}
			_, err := b.AppAction(func(context.Context) connectors.Caller { return tc.caller }, w, o).Plan(ctx, tc.p)
			r := refused(t, err)
			if r.Kind != tc.kind || tc.says != "" && !strings.Contains(r.Message, tc.says) {
				t.Fatalf("refused %v %q, want %v %q", r.Kind, r.Message, tc.kind, tc.says)
			}
		})
	}
}

// The owner approves in the browser: every check runs again, and the grant
// pins each call's connector by id and address with the tool's mode.
func TestApprovingAnAppsCallsWritesItsGrant(t *testing.T) {
	t.Parallel()
	b := planBroker(t, &orgRules{}, nil)
	w := &appWriter{planned: board()}
	pl, err := appAction(b, piAgent(), w).Plan(ctx, appProposalOf("["+repoRule+"]", "github__create_branch", "github__get_file_contents"))
	if err != nil {
		t.Fatal(err)
	}
	svc := &plans.Service{DB: storetest.New(t)}
	stored, err := svc.Create(ctx, "alice", plans.SourcePalette, plans.Requester{}, pl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, model.Actor{Person: "alice"}, "alice", stored.ID, plans.Audit{}, appAction(b, aliceInBrowser(), w).Apply); err != nil {
		t.Fatal(err)
	}
	if len(w.applied) != 1 {
		t.Fatalf("applied %d times", len(w.applied))
	}
	got := w.applied[0]
	if got.target != "board" || got.pin != board().Pin() {
		t.Errorf("applied %q pinned %+v", got.target, got.pin)
	}
	g := got.grant
	wantCalls := []model.JobConnectorCall{
		{Tool: "github__create_branch", ConnectorID: "conn-gh", ConnectorURL: "https://gh.example/mcp", Mode: "write"},
		{Tool: "github__get_file_contents", ConnectorID: "conn-gh", ConnectorURL: "https://gh.example/mcp", Mode: "read"},
	}
	if !reflect.DeepEqual(g.Calls, wantCalls) {
		t.Errorf("calls %+v", g.Calls)
	}
	if len(g.Rules) != 1 || len(g.Described) != 1 || g.Described[0].Title != pl.App.Rules[0].Title {
		t.Errorf("rules %+v described %+v", g.Rules, g.Described)
	}
	if g.Plan != plans.StoredID(stored.ID) || g.ApprovedBy != "alice" || !g.ApprovedAt.Equal(approvedAt) ||
		g.ProposedBy != "pi" || g.ProposedByName != "pi-agent-1" || g.OwnerEmail != "alice@example.com" {
		t.Errorf("grant %+v", g)
	}
	g.RunsDigest = "set by the store"
	if err := g.Validate(); err != nil {
		t.Errorf("the grant is not one the store takes: %v", err)
	}
}

func TestApprovingAnAppsCallsRefusesWhatChanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(w *appWriter, conns jobConns)
		caller connectors.Caller
		kind   broker.Refused
	}{
		{name: "with a token", caller: piAgent(), kind: broker.RefusedForbidden},
		{name: "the app changed", change: func(w *appWriter, _ jobConns) { w.planned.RunsDigest = "digest-2" }, kind: broker.RefusedChanged},
		{name: "a new owner", change: func(w *appWriter, _ jobConns) { w.planned.Owner = "bob" }, kind: broker.RefusedChanged},
		{name: "a tool's mode changed", change: func(_ *appWriter, conns jobConns) {
			gh := conns["github"]
			gh.ToolModes = map[string]connectors.ToolMode{"get_file_contents": connectors.ToolWrite}
			conns["github"] = gh
		}, kind: broker.RefusedChanged},
		{name: "the connector moved", change: func(_ *appWriter, conns jobConns) {
			gh := conns["github"]
			gh.URL = "https://elsewhere.example/mcp"
			conns["github"] = gh
		}, kind: broker.RefusedChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conns := jobConnsOf()
			b := planBrokerOver(t, conns, connectionsOf(), &orgRules{}, nil)
			w := &appWriter{planned: board()}
			pl, err := appAction(b, piAgent(), w).Plan(ctx, appProposalOf("[]", "github__get_file_contents"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(w, conns)
			}
			caller := aliceInBrowser()
			if tc.caller.Token.ID != "" {
				caller = tc.caller
			}
			pl.Proposal.Owner = "alice"
			err = appAction(b, caller, w).Apply(ctx, pl.Proposal)
			r := refused(t, err)
			if r.Kind != tc.kind {
				t.Fatalf("refused %v %q, want %v", r.Kind, r.Message, tc.kind)
			}
			if len(w.applied) != 0 {
				t.Fatal("a grant was written")
			}
		})
	}
}

// Each visitor calls with their own account, the owner too: an owner who
// chose a shared account and connected none of their own is told to connect
// when the list is proposed, not after approving it.
func TestPlanningAnAppsCallsTakesTheOwnersOwnAccount(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	b := appBrokerWith(t, f, &orgRules{}, f.vault)
	owner := chooses(t, f, person("alice", "sales", "team"), "Team")
	w := &appWriter{planned: board()}
	p := appProposalOf("[]", "fake__echo")
	if pl, err := appAction(b, owner, w).Plan(ctx, p); err == nil {
		t.Fatalf("planned %+v", pl)
	}
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	chooses(t, f, owner, "Team")
	pl, err := appAction(b, owner, w).Plan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	owner.Token, owner.Client = token.Token{}, ""
	if err := appAction(b, owner, w).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
}
