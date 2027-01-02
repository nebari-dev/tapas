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

// keyedFixture is sharedFixture with key in place of teamKey. bob and the
// other callers still choose it (chooses).
func keyedFixture(t *testing.T, key string) *fixture {
	t.Helper()
	f := newFixture(t, options{vault: true})
	f.fake.AcceptKey("X-Api-Key", key)
	shareKey(t, f, f.conn, "Team", key)
	return f
}

// shareKey is key as a confirmed shared connection to conn called name, for
// the group "team".
func shareKey(t *testing.T, f *fixture, conn connectors.Connector, name, key string) string {
	t.Helper()
	sh, err := f.vault.AddSharedKey(ctx, admin, conn, name, []string{"team"}, key, "X-Api-Key")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.vault.ConfirmShared(ctx, admin, conn, sh.ID, sh.Rev); err != nil {
		t.Fatal(err)
	}
	return sh.ID
}

// sharedID is the id of f.conn's shared connection called name.
func sharedID(t *testing.T, f *fixture, name string) string {
	t.Helper()
	all, err := f.vault.Shared(ctx, f.conn)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range all {
		if sh.Name == name {
			return sh.ID
		}
	}
	t.Fatalf("no shared connection %q", name)
	return ""
}

// chooses is who after choosing the shared connection called name for
// f.conn, or their own account for "".
func chooses(t *testing.T, f *fixture, who connectors.Caller, name string) connectors.Caller {
	t.Helper()
	id := ""
	if name != "" {
		id = sharedID(t, f, name)
	}
	if err := f.vault.Choose(ctx, admin, f.conn, who, id); err != nil {
		t.Fatal(err)
	}
	return who
}

// said is the text of res's item i.
func said(t *testing.T, res *sdk.CallToolResult, i int) string {
	t.Helper()
	if i >= len(res.Content) {
		t.Fatalf("answer %+v has no item %d", res, i)
	}
	c, ok := res.Content[i].(*sdk.TextContent)
	if !ok {
		t.Fatalf("item %d is %T", i, res.Content[i])
	}
	return c.Text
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

// Someone in the shared group who chose the shared account calls with its
// key, in the header the admin named. The tool and the answer say whose
// account it is, and the audit row is theirs and says which connection was
// used.
func TestTheSharedConnectionServesItsGroupAsEachPerson(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := person("bob", "sales", "team")
	if tools := f.b.Tools(ctx, bob); len(tools) != 0 {
		t.Fatalf("bob, who chose nothing, is offered %v", names(tools))
	}
	if res := call(t, f, bob, "fake__echo", `{}`); !res.IsError || len(f.fake.Calls()) != 0 {
		t.Fatalf("bob, who chose nothing: %+v", res)
	}
	chooses(t, f, bob, "Team")
	if tools := names(f.b.Tools(ctx, bob)); tools["fake__echo"] == nil || !strings.Contains(tools["fake__echo"].Description, "the shared account Team (not the person's own account)") {
		t.Fatalf("bob is offered %v", tools)
	}
	res := call(t, f, bob, "fake__echo", `{"text":"hi"}`)
	if res.IsError {
		t.Fatalf("echo %+v", res)
	}
	if got := said(t, res, len(res.Content)-1); got != reasons.Msg(reasons.MsgConnectorAnswerShared, f.conn.Name, "Team") {
		t.Fatalf("the answer ends %q", got)
	}
	calls := f.fake.Calls()
	if len(calls) != 1 || calls[0].Key != teamKey || calls[0].Bearer != "" {
		t.Fatalf("calls %+v", calls)
	}
	row, d := lastCall(t, f.db)
	if row.Actor != "bob" || row.ObjectOwner != "bob" || d["connection"] != "shared" || d["connectionId"] != sharedID(t, f, "Team") || d["outcome"] != "ok" {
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
	if _, d := lastCall(t, f.db); d["connection"] != nil || d["connectionId"] != nil {
		t.Fatalf("connection %v, want none: her own", d["connection"])
	}
	chooses(t, f, alice, "Team")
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
	f.b.Tools(ctx, chooses(t, f, person("bob", "sales", "team"), "Team"))
	f.b.Tools(ctx, chooses(t, f, person("carol", "sales", "team"), "Team"))
	if n := f.fake.Lists(); n != 2 {
		t.Fatalf("two people on the shared connection listed %d times, want 2", n)
	}
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	alice := person("alice", "sales", "team")
	f.b.Tools(ctx, alice)
	f.b.Tools(ctx, chooses(t, f, alice, "Team"))
	if n := f.fake.Lists(); n != 4 {
		t.Fatalf("alice on her own, then on the shared connection, listed %d times in all, want 4", n)
	}
}

// A write through a shared account is planned as any write, and the plan
// says which account. Approving it uses that one and no other, whatever the
// person chose since; once it is gone, nothing is sent.
func TestAWriteThroughASharedAccountIsPinnedToIt(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	shareKey(t, f, f.conn, "Other", teamKey) // the audit row tells them apart
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	alice := chooses(t, f, person("alice", "sales", "team"), "Team")
	plan := func(text string) actions.Planned {
		t.Helper()
		pl, err := as(f, alice).Plan(ctx, proposal(`{"text":"`+text+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	pl, later := plan("hello"), plan("later")
	if !strings.Contains(pl.Summary, "through the shared account Team") || !strings.HasPrefix(pl.Account, "Team") {
		t.Fatalf("summary %q, account %q do not name the account", pl.Summary, pl.Account)
	}
	au := as(f, alice).(*broker.CallAction).PlanAudit(pl.Proposal)
	if au.ID != f.conn.ID || au.Detail["connectionId"] != sharedID(t, f, "Team") {
		t.Fatalf("plan audit %+v", au)
	}
	browser := alice
	browser.Token, browser.Client = token.Token{}, ""
	chooses(t, f, alice, "Other")
	if err := as(f, browser).Apply(ctx, pl.Proposal); err != nil {
		t.Fatal(err)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Key != teamKey {
		t.Fatalf("calls %+v, want the approved account", calls)
	}
	if _, d := lastCall(t, f.db); d["connectionId"] != sharedID(t, f, "Team") || d["outcome"] != "ok" {
		t.Fatalf("audit %v", d)
	}
	// A plan made on her own account goes out as her own.
	chooses(t, f, alice, "")
	own := plan("mine")
	if strings.Contains(own.Summary, "shared") {
		t.Fatalf("own plan %+v", own)
	}
	chooses(t, f, alice, "Team")
	if err := as(f, browser).Apply(ctx, own.Proposal); err != nil {
		t.Fatal(err)
	}
	if calls := f.fake.Calls(); len(calls) != 2 || calls[1].Bearer != bearer || calls[1].Key != "" {
		t.Fatalf("calls %+v, want her own account", calls)
	}
	// The approved account was replaced by another of the same name.
	if _, err := f.vault.DeleteShared(ctx, admin, f.conn, sharedID(t, f, "Team")); err != nil {
		t.Fatal(err)
	}
	shareKey(t, f, f.conn, "Team", teamKey)
	if err := as(f, browser).Apply(ctx, later.Proposal); kind(t, err) != broker.RefusedChanged || len(f.fake.Calls()) != 2 {
		t.Fatalf("apply after the account was replaced = %v, calls %d", err, len(f.fake.Calls()))
	}
}

// The version before this one compares the whole connector parameter of a
// plan, and a grant's connector id, with the connector's id. For a shared
// account they must differ, so that version refuses the call where it would
// else make it with the person's own account.
func TestThePreviousVersionRefusesWhatWasApprovedForASharedAccount(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	alice := chooses(t, f, person("alice", "sales", "team"), "Team")
	pl, err := as(f, alice).Plan(ctx, proposal(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := pl.Proposal.Params["connector"]; got == f.conn.ID || !strings.HasPrefix(got, f.conn.ID) {
		t.Fatalf("connector parameter %q", got)
	}
}

// Replacing the shared key keeps what uses it working: once an admin
// confirmed the account again, the next call goes out with the new key. Until
// then none does, since a key does not say whose it is.
func TestReplacingTheSharedKeyKeepsCallsWorking(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := chooses(t, f, person("bob", "sales", "team"), "Team")
	call(t, f, bob, "fake__echo", `{}`)
	f.fake.AcceptKey("X-Api-Key", "team-key-2")
	id := sharedID(t, f, "Team")
	if err := f.vault.RenewSharedKey(ctx, admin, f.conn, id, "team-key-2"); err != nil {
		t.Fatal(err)
	}
	if res := call(t, f, bob, "fake__echo", `{}`); !res.IsError || len(f.fake.Calls()) != 1 {
		t.Fatalf("with a key nobody confirmed: %+v, %d calls", res, len(f.fake.Calls()))
	}
	row, err := f.db.SharedConnections().Get(ctx, f.conn.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.vault.ConfirmShared(ctx, admin, f.conn, id, row.Rev); err != nil {
		t.Fatal(err)
	}
	if res := call(t, f, bob, "fake__echo", `{}`); res.IsError {
		t.Fatalf("after replacing the key: %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 2 || calls[1].Key != "team-key-2" {
		t.Fatalf("calls %+v", calls)
	}
}

// picks is alice's connections, where her calls use the shared connection
// chosen ("" for her own) unless the call names one; those in gone are none.
type picks struct {
	mu     sync.Mutex
	chosen string
	gone   string
}

func (v *picks) set(chosen, gone string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.chosen, v.gone = chosen, gone
}

func (v *picks) Token(_ context.Context, conn connectors.Connector, _ string) (string, error) {
	return "bearer-" + conn.ID, nil
}

func (v *picks) TokenVia(_ context.Context, conn connectors.Connector, _ connectors.Caller, pick connectors.Pick) (string, connectors.Connection, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	id, ok := pick.Pinned()
	if !ok {
		id = v.chosen
	}
	switch id {
	case "":
		return "bearer-" + conn.ID, connectors.Connection{}, nil
	case v.gone:
		return "", connectors.Connection{}, connectors.ErrSharedGone
	}
	return "bearer-" + conn.ID, connectors.Connection{ID: id, Name: "Team", Account: "team@example.com"}, nil
}

func (v *picks) InvalidateVia(context.Context, connectors.Connector, connectors.Caller, connectors.Connection, string) error {
	return nil
}

// A job planned on a shared account names it on its approval page and is
// granted that one, whatever its owner chose since; approving it once the
// account is gone writes nothing.
func TestAJobPlanIsPinnedToTheConnectionItUses(t *testing.T) {
	t.Parallel()
	tokens := &picks{chosen: "sc-1"}
	b := planBrokerOver(t, jobConnsOf(), tokens, &orgRules{}, nil)
	w := &jobWriter{planned: scheduled()}
	p := jobProposalOf("[]", "github__get_file_contents")
	pl, err := jobAction(b, piAgent(), w, true).Plan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if calls := pl.Job.Calls; len(calls) != 1 || calls[0].Account != "Team (team@example.com)" {
		t.Fatalf("plan calls %+v, want the shared account shown", calls)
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
	tokens.set("", "sc-1")
	if err := approve(); kind(t, err) != broker.RefusedChanged || len(w.applied) != 0 {
		t.Fatalf("approved after the account went = %v, applied %d", err, len(w.applied))
	}
	tokens.set("", "")
	if err := approve(); err != nil {
		t.Fatal(err)
	}
	if calls := w.applied[0].grant.Calls; len(calls) != 1 || !strings.HasSuffix(calls[0].ConnectorID, "/sc-1") || calls[0].Account == "" {
		t.Fatalf("granted %+v, want the shared connection", calls)
	}
}

// A job uses the connection it was granted, whatever its owner chose since,
// and a shared one only while its owner may: out of the group, the call is
// refused and nothing is sent.
func TestAJobUsesTheConnectionItWasGranted(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	j := granted(f.conn)
	grant := func(pin string) {
		for i := range j.grant.Connectors.Calls {
			j.grant.Connectors.Calls[i].ConnectorID = pin
		}
	}
	shared := connectors.PinOf(f.conn.ID, sharedID(t, f, "Team"))
	grant(shared)
	f.b = broker.New(broker.Config{
		Connectors: f.reg, Forwarder: &client.Client{HTTP: &http.Client{}}, Tokens: f.vault, Policy: allowAll{},
		Audit: f.db.Audit(), PublicURL: "https://tapas.example.org", Plans: f.plans, Jobs: j,
	})
	inTeam := jobCaller()
	inTeam.Principal.Groups = []string{"sales", "team"}
	if tools := names(f.b.Tools(ctx, inTeam)); tools["fake__echo"] == nil {
		t.Fatalf("the job is offered %v", tools)
	}
	res := call(t, f, inTeam, "fake__echo", `{}`)
	if res.IsError || len(res.Content) != 1 {
		t.Fatalf("job in the group: %+v, want the connector's answer alone for its script", res)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Key != teamKey {
		t.Fatalf("calls %+v", calls)
	}
	if row, d := lastCall(t, f.db); row.Actor != "alice" || d["connection"] != "shared" {
		t.Fatalf("audit %+v %v", row, d)
	}
	res = call(t, f, jobCaller(), "fake__echo", `{}`)
	if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgJobCallConnectionChanged, "fake__echo") || len(f.fake.Calls()) != 1 {
		t.Fatalf("job out of the group: %+v, calls %d", res, len(f.fake.Calls()))
	}
	if _, d := lastCall(t, f.db); d["outcome"] != "denied_grant" {
		t.Fatalf("outcome %v", d["outcome"])
	}
	grant(f.conn.ID)
	chooses(t, f, person("alice", "sales", "team"), "Team")
	if res := call(t, f, inTeam, "fake__echo", `{}`); res.IsError {
		t.Fatalf("granted her own: %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 2 || calls[1].Bearer != bearer {
		t.Fatalf("calls %+v, want her own account", calls)
	}
}

// A shared key the connector repeats in its answer never reaches the
// people of the group: it is masked in the result, as text and as JSON.
func TestTheSharedKeyIsMaskedInAnswers(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	f.fake.AddAnswer("echo", `{"whoami":"key `+teamKey+`","escaped":"`+strings.ReplaceAll(teamKey, "-", `\u002d`)+`"}`)
	res := call(t, f, chooses(t, f, person("bob", "sales", "team"), "Team"), "fake__echo", `{}`)
	got := said(t, res, 0)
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
			res := call(t, f, chooses(t, f, person("bob", "sales", "team"), "Team"), "fake__echo", `{}`)
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError || len(res.Content) != tc.kept+1 || strings.Contains(string(raw), teamKey) || holdsKey(res) {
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
	res := call(t, f, chooses(t, f, person("bob", "sales", "team"), "Team"), "fake__echo", `{}`)
	if res.IsError || len(res.Content) != 2 || said(t, res, 0) != "ok" {
		t.Fatalf("an item that cannot be masked: %+v", res)
	}
	f = keyedFixture(t, key)
	f.fake.AddResult("echo", &sdk.CallToolResult{Meta: sdk.Meta{"k": "v"}, Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}})
	res = call(t, f, chooses(t, f, person("bob", "sales", "team"), "Team"), "fake__echo", `{}`)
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

// A page's read shows the person's own data as theirs, so it goes through
// their own account also when their agents use a shared one, and through
// none when they have none. So does any caller that takes only the person's
// own (an app calling as its visitor).
func TestWhoTakesOnlyThePersonsOwnNeverGetsTheSharedAccount(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	page := chooses(t, f, person("bob", "sales", "team"), "Team")
	app := page
	app.OwnOnly = true
	page.Token, page.Client = token.Token{}, ""
	if r := f.b.Read(ctx, page, "fake__echo", json.RawMessage(`{}`)); r.Outcome != broker.ReadNotConnected || len(f.fake.Calls()) != 0 {
		t.Fatalf("read %v, calls %d", r.Outcome, len(f.fake.Calls()))
	}
	if res := call(t, f, app, "fake__echo", `{}`); !res.IsError || len(f.fake.Calls()) != 0 || len(f.b.Tools(ctx, app)) != 0 {
		t.Fatalf("app %+v, calls %d", res, len(f.fake.Calls()))
	}
	if err := f.vault.Put(ctx, admin, f.conn, "bob", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	if r := f.b.Read(ctx, page, "fake__echo", json.RawMessage(`{}`)); r.Outcome != broker.ReadOK {
		t.Fatalf("read with his own = %v", r.Outcome)
	}
	if res := call(t, f, app, "fake__echo", `{}`); res.IsError {
		t.Fatalf("app with his own = %+v", res)
	}
	for _, c := range f.fake.Calls() {
		if c.Bearer != bearer || c.Key != "" {
			t.Fatalf("call %+v, want his own account", c)
		}
	}
}

// The policy is told of a shared account, and of nothing for the person's
// own.
func TestThePolicyIsToldOfTheSharedAccount(t *testing.T) {
	t.Parallel()
	var seen policy.Input
	f := newFixture(t, options{vault: true, policy: seenPolicy{effect: policy.Allow, seen: &seen}})
	f.fake.AcceptKey("X-Api-Key", teamKey)
	id := shareKey(t, f, f.conn, "Team", teamKey)
	if err := f.vault.Put(ctx, admin, f.conn, "alice", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	alice := person("alice", "sales", "team")
	call(t, f, alice, "fake__echo", `{}`)
	if seen.Connection != nil || seen.Where.Tool != "echo" {
		t.Fatalf("her own: policy input %+v", seen)
	}
	call(t, f, chooses(t, f, alice, "Team"), "fake__echo", `{}`)
	if seen.Connection == nil || *seen.Connection != (policy.Connection{ID: id, Name: "Team"}) {
		t.Fatalf("shared: policy input %+v", seen.Connection)
	}
}

// A shared account that stopped working stops the calls that chose it, and
// says an admin must act.
func TestALapsedSharedAccountIsNamed(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := chooses(t, f, person("bob", "sales", "team"), "Team")
	row, err := f.db.SharedConnections().Get(ctx, f.conn.ID, sharedID(t, f, "Team"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.SharedConnections().SetStatus(ctx, row.ID, row.Rev, store.ConnectionNeedsReauth); err != nil {
		t.Fatal(err)
	}
	if res := call(t, f, bob, "fake__echo", `{}`); text(t, res) != reasons.Msg(reasons.MsgConnectorSharedLapsed, "Team", f.conn.Name) {
		t.Fatalf("answer %+v", res)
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
	caller := ownAgent(f)
	caller.Principal.Groups = []string{"sales", "team"}
	if err := f.vault.Choose(ctx, admin, cal, caller, shareKey(t, f, cal, "Team", teamKey)); err != nil {
		t.Fatal(err)
	}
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

// A caller that takes the person's own account alone plans a write and makes
// an approved one with it or not at all, also where they chose a shared
// account, and where the write was approved with one.
func TestAWriteByWhoTakesOnlyThePersonsOwnIsNeverMadeWithASharedAccount(t *testing.T) {
	t.Parallel()
	f := sharedFixture(t)
	bob := chooses(t, f, person("bob", "sales", "team"), "Team")
	viaTeam, err := as(f, bob).Plan(ctx, proposal(`{"text":"team"}`))
	if err != nil || viaTeam.Account == "" {
		t.Fatalf("plan by the chosen account = %+v, %v", viaTeam, err)
	}
	app := bob
	app.OwnOnly = true
	approves := app
	approves.Token, approves.Client = token.Token{}, ""
	refused := func(when string) {
		t.Helper()
		if err := as(f, approves).Apply(ctx, viaTeam.Proposal); err == nil || len(f.fake.Calls()) != 0 {
			t.Fatalf("%s: apply = %v, calls %+v", when, err, f.fake.Calls())
		}
	}
	if pl, err := as(f, app).Plan(ctx, proposal(`{"text":"hi"}`)); err == nil {
		t.Fatalf("planned without his own account: %+v", pl)
	}
	refused("without his own account")
	if err := f.vault.Put(ctx, admin, f.conn, "bob", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	refused("with his own account")
	own, err := as(f, app).Plan(ctx, proposal(`{"text":"hi"}`))
	if err != nil || own.Account != "" {
		t.Fatalf("plan by his own account = %+v, %v", own, err)
	}
	// Disconnected between the plan and the approval: made by no other.
	if _, err := f.vault.Delete(ctx, admin, f.conn, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := as(f, approves).Apply(ctx, own.Proposal); err == nil || len(f.fake.Calls()) != 0 {
		t.Fatalf("apply after he disconnected = %v, calls %+v", err, f.fake.Calls())
	}
	if err := f.vault.Put(ctx, admin, f.conn, "bob", vault.Tokens{Access: bearer}); err != nil {
		t.Fatal(err)
	}
	if err := as(f, approves).Apply(ctx, own.Proposal); err != nil {
		t.Fatal(err)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Bearer != bearer || calls[0].Key != "" {
		t.Fatalf("calls %+v, want his own account", calls)
	}
}
