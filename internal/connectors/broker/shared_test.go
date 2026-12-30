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
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// teamKey is the key the fake connector takes in X-Api-Key, shared with the
// group "team".
const teamKey = "team-key-1"

// sharedFixture is a fixture whose connector, open to "sales", has a shared key
// for "team" sent in X-Api-Key.
func sharedFixture(t *testing.T) *fixture {
	t.Helper()
	return keyedFixture(t, teamKey)
}

// keyedFixture is sharedFixture with key in place of teamKey.
func keyedFixture(t *testing.T, key string) *fixture {
	t.Helper()
	return keyedFixtureWith(t, key, options{})
}

// keyedFixtureWith is keyedFixture built with o, its connections in the vault.
func keyedFixtureWith(t *testing.T, key string, o options) *fixture {
	t.Helper()
	o.vault = true
	f := newFixture(t, o)
	f.fake.AcceptKey("X-Api-Key", key)
	if err := f.vault.PutSharedKey(ctx, admin, f.conn, []string{"team"}, key, "X-Api-Key"); err != nil {
		t.Fatal(err)
	}
	return f
}

// person is someone in groups calling with their own token t-<id>.
func person(id string, groups ...string) connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: id, Groups: groups}, Roles: []authz.Role{authz.RoleMember},
		Token: token.Token{ID: "t-" + id, Owner: id, Scope: token.ScopePropose}, Client: "claude-code",
	}
}

// lastCall is the detail of the newest connector.call audit row, and the row.
func lastCall(t *testing.T, db *store.Store) (store.AuditEvent, map[string]any) {
	t.Helper()
	events, err := db.Audit().List(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == "connector.call" {
			var d map[string]any
			if err := json.Unmarshal(e.Detail, &d); err != nil {
				t.Fatal(err)
			}
			return e, d
		}
	}
	t.Fatal("no connector.call row")
	return store.AuditEvent{}, nil
}

// Someone in the shared group, with no connection of their own, calls with
// the shared key, in the header the admin named. The audit row is theirs
// and says the shared connection was used.
func TestTheSharedConnectionServesItsGroupAsEachPerson(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := person("bob", "sales", "team")
	if tools := names(f.b.Tools(ctx, bob)); tools["fake__echo"] == nil {
		t.Fatalf("bob is offered %v", tools)
	}
	res := call(t, f, bob, "fake__echo", `{"text":"hi"}`)
	if res.IsError {
		t.Fatalf("echo %+v", res)
	}
	calls := f.fake.Calls()
	if len(calls) != 1 || calls[0].Key != teamKey || calls[0].Bearer != "" {
		t.Fatalf("calls %+v", calls)
	}
	row, d := lastCall(t, f.db)
	if row.Actor != "bob" || row.ObjectOwner != "bob" || d["connection"] != "shared" || d["outcome"] != "ok" {
		t.Fatalf("audit %+v %v", row, d)
	}
	if strings.Contains(string(row.Detail), teamKey) {
		t.Fatal("the audit row holds the key")
	}

	// Out of the group at the next call: refused, nothing sent.
	out := person("bob", "sales")
	if res := call(t, f, out, "fake__echo", `{}`); !res.IsError || len(f.fake.Calls()) != 1 {
		t.Fatalf("bob out of the group: %+v, calls %d", res, len(f.fake.Calls()))
	}
	if _, d := lastCall(t, f.db); d["outcome"] != "not_connected" {
		t.Fatalf("outcome %v", d["outcome"])
	}
	if tools := f.b.Tools(ctx, out); len(tools) != 0 {
		t.Fatalf("bob out of the group is offered %v", names(tools))
	}
	// In the shared group, but not one the connector is open to.
	if res := call(t, f, person("carol", "team"), "fake__echo", `{}`); !res.IsError || text(t, res) != reasons.Msg(reasons.MsgConnectorToolNotFound) {
		t.Fatalf("carol, not allowed the connector: %+v", res)
	}
}

// Someone with their own connection keeps using it until they choose the
// shared one, and the audit row says which.
func TestTheOwnConnectionIsUsedUntilTheSharedOneIsChosen(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	alice := person("alice", "sales", "team")
	call(t, f, alice, "fake__echo", `{}`)
	if _, d := lastCall(t, f.db); d["connection"] != nil {
		t.Fatalf("connection %v, want none: her own", d["connection"])
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	call(t, f, alice, "fake__echo", `{}`)
	calls := f.fake.Calls()
	if len(calls) != 2 || calls[0].Bearer != bearer || calls[1].Key != teamKey || calls[1].Bearer != "" {
		t.Fatalf("calls %+v", calls)
	}
	if _, d := lastCall(t, f.db); d["connection"] != "shared" {
		t.Fatalf("connection %v, want shared", d["connection"])
	}
}

// A tool list is kept per person and per connection, never across people:
// what one person's connection lists is not what another is offered.
func TestToolListsAreKeptPerPersonAndConnection(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	f.b.Tools(ctx, person("bob", "sales", "team"))
	f.b.Tools(ctx, person("carol", "sales", "team"))
	if n := f.fake.Lists(); n != 2 {
		t.Fatalf("two people on the shared connection listed %d times, want 2", n)
	}
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	alice := person("alice", "sales", "team")
	f.b.Tools(ctx, alice)
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	f.b.Tools(ctx, alice)
	if n := f.fake.Lists(); n != 4 {
		t.Fatalf("alice on her own, then on the shared connection, listed %d times in all, want 4", n)
	}
}

// A write through the shared connection is planned as any write, the plan
// says it goes through the shared connection, and approving it after the
// person's calls moved to another connection sends nothing.
func TestAWriteThroughTheSharedConnectionIsPinnedToIt(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	alice := person("alice", "sales", "team")
	pl, err := as(f, alice).Plan(ctx, proposal(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Summary, "shared connection") {
		t.Fatalf("summary %q does not say the shared connection is used", pl.Summary)
	}
	browser := alice
	browser.Token, browser.Client = token.Token{}, ""
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", false); err != nil {
		t.Fatal(err)
	}
	err = as(f, browser).Apply(ctx, pl.Proposal)
	if kind(t, err) != broker.RefusedChanged || len(f.fake.Calls()) != 0 {
		t.Fatalf("apply after moving to her own = %v, calls %v", err, f.fake.Calls())
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	if err := as(f, browser).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Key != teamKey {
		t.Fatalf("calls %+v", calls)
	}
	if _, d := lastCall(t, f.db); d["connection"] != "shared" || d["outcome"] != "ok" {
		t.Fatalf("audit %v", d)
	}
	// A plan made on her own connection does not go out through the shared one.
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", false); err != nil {
		t.Fatal(err)
	}
	own, err := as(f, alice).Plan(ctx, proposal(`{"text":"mine"}`))
	if err != nil || strings.Contains(own.Summary, "shared") {
		t.Fatalf("own plan %+v, %v", own, err)
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	if err := as(f, browser).Apply(ctx, own.Proposal); kind(t, err) != broker.RefusedChanged {
		t.Fatalf("apply of her own plan through the shared one = %v", err)
	}
}

// Replacing the shared key keeps what uses it working: the next call goes
// out with the new key.
func TestReplacingTheSharedKeyKeepsCallsWorking(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := person("bob", "sales", "team")
	call(t, f, bob, "fake__echo", `{}`)
	f.fake.AcceptKey("X-Api-Key", "team-key-2")
	if err := f.vault.PutSharedKey(ctx, admin, f.conn, []string{"team"}, "team-key-2", "X-Api-Key"); err != nil {
		t.Fatal(err)
	}
	if res := call(t, f, bob, "fake__echo", `{}`); res.IsError {
		t.Fatalf("after replacing the key: %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 2 || calls[1].Key != "team-key-2" {
		t.Fatalf("calls %+v", calls)
	}
}

// viaShared is alice's connections where her calls use the shared
// connection while shared is set.
type viaShared struct {
	mu     sync.Mutex
	shared bool
}

func (v *viaShared) set(shared bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.shared = shared
}

func (v *viaShared) Token(_ context.Context, conn connectors.Connector, _ string) (string, error) {
	return "bearer-" + conn.ID, nil
}

func (v *viaShared) TokenVia(_ context.Context, conn connectors.Connector, _ connectors.Caller) (string, connectors.Via, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return "bearer-" + conn.ID, connectors.Via{Shared: v.shared}, nil
}

func (v *viaShared) InvalidateVia(context.Context, connectors.Connector, connectors.Caller, connectors.Via, string) error {
	return nil
}

// A job planned on the shared connection says so on its approval page and
// is granted that connection; approving it after the owner's calls moved to
// their own writes nothing.
func TestAJobPlanIsPinnedToTheConnectionItUses(t *testing.T) {
	t.Parallel()
	tokens := &viaShared{shared: true}
	b := planBrokerOver(t, jobConnsOf(), tokens, &orgRules{}, nil)
	w := &jobWriter{planned: scheduled()}
	p := jobProposalOf("[]", "github__get_file_contents")
	pl, err := jobAction(b, piAgent(), w, true).Plan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if calls := pl.Job.Calls; len(calls) != 1 || !calls[0].Shared {
		t.Fatalf("plan calls %+v, want the shared connection shown", calls)
	}
	approve := func() error {
		svc := &plans.Service{DB: storetest.New(t)}
		stored, err := svc.Create(ctx, "alice", plans.SourcePalette, plans.Requester{}, pl)
		if err != nil {
			t.Fatal(err)
		}
		_, err = svc.Approve(ctx, model.Actor{Person: "alice"}, "alice", stored.ID, plans.Audit{},
			jobAction(b, aliceInBrowser(), w, true).Apply)
		return err
	}
	tokens.set(false)
	if err := approve(); kind(t, err) != broker.RefusedChanged || len(w.applied) != 0 {
		t.Fatalf("approved after moving to her own = %v, applied %d", err, len(w.applied))
	}
	tokens.set(true)
	if err := approve(); err != nil {
		t.Fatal(err)
	}
	if calls := w.applied[0].grant.Calls; len(calls) != 1 || !calls[0].Shared {
		t.Fatalf("granted %+v, want the shared connection", calls)
	}
}

// A job granted the shared connection uses it only while its owner may, as
// the run calls: out of the group, the call is refused and nothing is sent.
// A job granted its owner's own connection is refused once the owner's
// calls move to the shared one.
func TestAJobUsesTheConnectionItWasGranted(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	if err := f.vault.SetUseShared(ctx, admin, f.conn, "alice", true); err != nil {
		t.Fatal(err)
	}
	j := granted(f.conn)
	for i := range j.grant.Connectors.Calls {
		j.grant.Connectors.Calls[i].Shared = true
	}
	f.b = broker.New(broker.Config{
		Connectors: f.reg, Forwarder: &client.Client{HTTP: &http.Client{}}, Tokens: f.vault, Policy: allowAll{},
		Audit: f.db.Audit(), PublicURL: "https://tapas.example.org", Plans: f.plans, Jobs: j,
	})
	inTeam := jobCaller()
	inTeam.Principal.Groups = []string{"sales", "team"}
	if res := call(t, f, inTeam, "fake__echo", `{}`); res.IsError {
		t.Fatalf("job in the group: %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Key != teamKey {
		t.Fatalf("calls %+v", calls)
	}
	if row, d := lastCall(t, f.db); row.Actor != "alice" || d["connection"] != "shared" {
		t.Fatalf("audit %+v %v", row, d)
	}
	// Out of the group: her calls are her own again, not the granted one.
	if res := call(t, f, jobCaller(), "fake__echo", `{}`); !res.IsError || len(f.fake.Calls()) != 1 {
		t.Fatalf("job out of the group: %+v, calls %d", res, len(f.fake.Calls()))
	}
	if _, d := lastCall(t, f.db); d["outcome"] != "denied_grant" {
		t.Fatalf("outcome %v", d["outcome"])
	}
	// Granted her own; her calls use the shared one.
	for i := range j.grant.Connectors.Calls {
		j.grant.Connectors.Calls[i].Shared = false
	}
	res := call(t, f, inTeam, "fake__echo", `{}`)
	if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgJobCallConnectionChanged, "fake__echo") || len(f.fake.Calls()) != 1 {
		t.Fatalf("own grant on the shared connection: %+v, calls %d", res, len(f.fake.Calls()))
	}
}

// A shared key the connector repeats in its answer never reaches the
// people of the group: it is masked in the result, as text and as JSON.
func TestTheSharedKeyIsMaskedInAnswers(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	f.fake.AddAnswer("echo", `{"whoami":"key `+teamKey+`","escaped":"`+strings.ReplaceAll(teamKey, "-", `\u002d`)+`"}`)
	res := call(t, f, person("bob", "sales", "team"), "fake__echo", `{}`)
	got := text(t, res)
	if res.IsError || strings.Contains(got, teamKey) || strings.Contains(got, `team\u002dkey`) || !strings.Contains(got, "[masked]") {
		t.Fatalf("answer %q", got)
	}
}

// Whatever a connector answers through the shared connection, its key
// never reaches the caller: every text the answer carries is masked, and
// binary content that holds the key, which cannot be masked, is left out.
func TestTheSharedKeyIsMaskedInEveryPartOfAnAnswer(t *testing.T) {
	t.Parallel()
	link := "https://svc.example.com/f?key=" + teamKey
	for _, tc := range []struct {
		name string
		res  *sdk.CallToolResult
		kept int
	}{
		{"embedded resource text", answer(&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "file:///notes", MIMEType: "text/plain", Text: "key " + teamKey}}), 2},
		{"embedded resource uri", answer(&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: link, Text: "x"}}), 2},
		{"embedded resource meta", answer(&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "file:///n", Text: "x", Meta: sdk.Meta{"k": teamKey}}}), 2},
		{"resource link", answer(&sdk.ResourceLink{URI: link, Name: "f", Title: teamKey, Description: "see " + teamKey}), 2},
		{"an item's meta", answer(&sdk.TextContent{Text: "hi", Meta: sdk.Meta{"k": teamKey}}), 2},
		{"the result's meta", &sdk.CallToolResult{Meta: sdk.Meta{"k": teamKey}, Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, 1},
		{"an image holding it", answer(&sdk.ImageContent{MIMEType: "image/png", Data: []byte("png " + teamKey)}), 1},
		{"audio holding it", answer(&sdk.AudioContent{MIMEType: "audio/wav", Data: []byte("wav " + teamKey)}), 1},
		{"a blob holding it", answer(&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "file:///b", Blob: []byte("bin " + teamKey)}}), 1},
		{"an image without it", answer(&sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")}), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := sharedFixture(t)
			f.fake.AddResult("echo", tc.res)
			res := call(t, f, person("bob", "sales", "team"), "fake__echo", `{}`)
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError || len(res.Content) != tc.kept || strings.Contains(string(raw), teamKey) || holdsKey(res) {
				t.Fatalf("answer %s", raw)
			}
		})
	}
}

// What still does not read once the key is masked is not passed on: an
// item is left out, and an answer whose own parts do not read is withheld.
// The key here takes JSON apart wherever an answer names a field "k".
func TestAnAnswerThatCannotBeMaskedIsNotPassedOn(t *testing.T) {
	t.Parallel()
	const key = `k":"`
	f := keyedFixture(t, key)
	f.fake.AddResult("echo", answer(&sdk.TextContent{Text: "hi", Meta: sdk.Meta{"k": "v"}}))
	res := call(t, f, person("bob", "sales", "team"), "fake__echo", `{}`)
	if res.IsError || len(res.Content) != 1 || text(t, res) != "ok" {
		t.Fatalf("an item that cannot be masked: %+v", res)
	}
	f = keyedFixture(t, key)
	f.fake.AddResult("echo", &sdk.CallToolResult{Meta: sdk.Meta{"k": "v"}, Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}})
	res = call(t, f, person("bob", "sales", "team"), "fake__echo", `{}`)
	if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgConnectorAnswerWithheld) || res.Meta != nil {
		t.Fatalf("an answer that cannot be masked: %+v", res)
	}
}

// answer is a connector's answer of "ok" and item.
func answer(item sdk.Content) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}, item}}
}

// holdsKey is whether binary content of res holds teamKey.
func holdsKey(res *sdk.CallToolResult) bool {
	for _, item := range res.Content {
		var data []byte
		switch x := item.(type) {
		case *sdk.ImageContent:
			data = x.Data
		case *sdk.AudioContent:
			data = x.Data
		case *sdk.EmbeddedResource:
			data = x.Resource.Blob
		}
		if strings.Contains(string(data), teamKey) {
			return true
		}
	}
	return false
}

// A page's read shows the person's own data as theirs, so it never goes
// through the shared account: without their own, it is not connected.
func TestAPagesReadNeverUsesTheSharedAccount(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := person("bob", "sales", "team")
	bob.Token, bob.Client = token.Token{}, ""
	if r := f.b.Read(ctx, bob, "fake__echo", json.RawMessage(`{}`)); r.Outcome != broker.ReadNotConnected || len(f.fake.Calls()) != 0 {
		t.Fatalf("read %v, calls %d", r.Outcome, len(f.fake.Calls()))
	}
}

// A change through the shared account reaches everyone who shares it, so
// it is never made at once as one that reaches only the person: an event
// only "they" are in is in the shared calendar.
func TestAChangeThroughTheSharedAccountIsNeverMadeAtOnce(t *testing.T) {
	t.Parallel()
	f := eventsFixture(t, options{vault: true}, soloEvent, nil)
	cal, err := f.reg.Get(ctx, calID(t, f))
	if err != nil {
		t.Fatal(err)
	}
	f.fake.AcceptKey("X-Api-Key", teamKey)
	if err := f.vault.PutSharedKey(ctx, admin, cal, []string{"team"}, teamKey, "X-Api-Key"); err != nil {
		t.Fatal(err)
	}
	caller := ownAgent(f)
	caller.Principal.Groups = []string{"sales", "team"}
	caller.Propose = func(context.Context, actions.Proposal) (connectors.Proposed, error) {
		return connectors.Proposed{ID: "h-1", ApproveURL: "https://tapas.example.org/approvals/h-1"}, nil
	}
	res := call(t, f, caller, "cal__create_event", newEvent)
	if got := f.made(); res.IsError || len(got) != 0 || !strings.Contains(text(t, res), "awaiting_approval") {
		t.Fatalf("made %v, answered %+v", got, res)
	}
}

// calID is the id of eventsFixture's calendar connector.
func calID(t *testing.T, f *fixture) string {
	t.Helper()
	all, err := f.reg.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		if c.Slug == "cal" {
			return c.ID
		}
	}
	t.Fatal("no cal connector")
	return ""
}
