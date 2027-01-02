package connectors_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// sharedView is a shared account as an admin sees it.
type sharedView struct {
	ID, Rev, Name, Account, Credential, Header, ConnectedBy, ConnectedAt, State string
	Confirmed                                                                   bool
	Groups                                                                      []string
}

type adminShared struct {
	adminConnector
	Connections int
	Tools       []struct{ Name string }
	Shared      []sharedView
}

// mineShared is a person's view of a connector with the shared accounts
// open to them.
type mineShared struct {
	myConnector
	Using  string
	Shared []struct{ ID, Name, Account, State string }
}

func (f *oauthFixture) adminShared(t *testing.T, id string) adminShared {
	t.Helper()
	w := f.Do("GET", "/api/admin/connectors/"+id, "", f.admin)
	if w.Code != http.StatusOK {
		t.Fatalf("admin get: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[adminShared](t, w)
}

func (f *oauthFixture) mineShared(t *testing.T, c *http.Cookie) []mineShared {
	t.Helper()
	w := f.Do("GET", "/api/connectors", "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[struct{ Items []mineShared }](t, w).Items
}

const teamKey = "team-key-sentinel-1"

// confirm confirms the connector's shared account sh.
func (f *oauthFixture) confirm(t *testing.T, id, sh string) {
	t.Helper()
	rev := ""
	for _, s := range f.adminShared(t, id).Shared {
		if s.ID == sh {
			rev = s.Rev
		}
	}
	if w := f.Do("POST", "/api/admin/connectors/"+id+"/shared/"+sh+"/confirm", `{"rev":"`+rev+`"}`, f.admin); w.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
}

// An admin connects an account once for some groups, with the same sign-in
// people use, and sees which account it is before confirming it. Only then
// do people in those groups see it, others never do, and it is no person's
// own connection.
func TestAnAdminConnectsAndConfirmsASharedAccount(t *testing.T) {
	t.Parallel()
	f := newOAuthFixtureWith(t, connectorstest.AuthServerOptions{CodeAnswer: map[string]any{
		"team": map[string]any{"id": "T1", "name": "Example"}, "authed_user": map[string]any{"id": "U1"},
	}})
	id := f.create(t)
	connect := "/api/admin/connectors/" + id + "/shared/connect"
	for _, bad := range []string{`{"name":"Sales","groups":["bad group!"]}`, `{"groups":["team"]}`} {
		if w := f.Do("POST", connect, bad, f.admin); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	const sales = `{"name":"Sales","groups":["team"]}`
	alice := f.Session(apitest.AliceID, "sales", "team")
	if w := f.Do("POST", "/api/connectors/oauth/complete", f.startWith(t, connect, sales, f.admin), alice); w.Code != http.StatusBadRequest {
		t.Fatalf("alice finishes the admin's shared sign-in: %d %s", w.Code, w.Body)
	}
	// An admin who lost the admin role meanwhile cannot finish one.
	if w := f.Do("POST", "/api/connectors/oauth/complete", f.startWith(t, connect, sales, f.admin), f.Session(apitest.AdminID, "sales")); w.Code != http.StatusForbidden {
		t.Fatalf("a former admin finishes a shared sign-in: %d %s", w.Code, w.Body)
	}
	if v := f.adminShared(t, id); len(v.Shared) != 0 {
		t.Fatalf("a refused shared sign-in was kept: %+v", v.Shared)
	}
	if r := f.as.Revocations(); len(r) != 0 {
		t.Fatalf("a refused sign-in was revoked, and with it what works for that account: %+v", r)
	}
	w := f.Do("POST", "/api/connectors/oauth/complete", f.startWith(t, connect, sales, f.admin), f.admin)
	if w.Code != http.StatusOK || !apitest.Decode[struct{ Shared bool }](t, w).Shared {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	v := f.adminShared(t, id)
	if len(v.Shared) != 1 || v.Connections != 0 {
		t.Fatalf("admin view %+v", v)
	}
	sh := v.Shared[0]
	if sh.Name != "Sales" || sh.Account != "Example, user U1" || sh.Confirmed || sh.Credential != "oauth" || sh.ConnectedBy != apitest.AdminID ||
		len(sh.Groups) != 1 || sh.Groups[0] != "team" || sh.State != "connected" {
		t.Fatalf("admin view %+v", sh)
	}
	use := "/api/connectors/" + id + "/use"
	if got := f.mineShared(t, alice); len(got[0].Shared) != 0 {
		t.Fatalf("alice sees an account no admin confirmed: %+v", got)
	}
	if w := f.Do("PUT", use, `{"shared":"`+sh.ID+`"}`, alice); w.Code != http.StatusNotFound {
		t.Fatalf("alice chose an account no admin confirmed: %d %s", w.Code, w.Body)
	}
	f.confirm(t, id, sh.ID)
	got := f.mineShared(t, alice)
	if got[0].Connected || got[0].Using != "" || len(got[0].Shared) != 1 || got[0].Shared[0].Account != "Example, user U1" {
		t.Fatalf("alice's list %+v", got)
	}
	if got := f.mineShared(t, f.Session(apitest.MemberID, "sales")); len(got) != 1 || len(got[0].Shared) != 0 {
		t.Fatalf("someone outside the group sees %+v", got[0].Shared)
	}
	if w := f.Do("POST", connect, sales, f.admin); w.Code != http.StatusOK {
		t.Fatalf("start another: %d %s", w.Code, w.Body)
	}
	// Signing in to the same account again keeps it, confirmed.
	again := f.startWith(t, connect, `{"connection":"`+sh.ID+`"}`, f.admin)
	if w := f.Do("POST", "/api/connectors/oauth/complete", again, f.admin); w.Code != http.StatusOK {
		t.Fatalf("connect again: %d %s", w.Code, w.Body)
	}
	if v := f.adminShared(t, id); len(v.Shared) != 1 || v.Shared[0].ID != sh.ID || !v.Shared[0].Confirmed {
		t.Fatalf("after connecting again %+v", v.Shared)
	}
	// Removing it revokes its tokens at the vendor.
	one := "/api/admin/connectors/" + id + "/shared/" + sh.ID
	if w := f.Do("DELETE", one, "", f.admin); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"revoke":"ok"`) {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if r := f.as.Revocations(); len(r) == 0 {
		t.Fatal("the shared tokens were not revoked")
	}
	if got := f.mineShared(t, alice); len(got[0].Shared) != 0 {
		t.Fatalf("after removing: %+v", got[0].Shared)
	}
	if w := f.Do("DELETE", one, "", f.admin); w.Code != http.StatusNotFound {
		t.Fatalf("second remove: %d %s", w.Code, w.Body)
	}
}

// A service that does not say which account signed in leaves the account
// empty, for the page to say so, and a later sign-in cannot take its place.
func TestASharedAccountTheServiceDoesNotName(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	connect := "/api/admin/connectors/" + id + "/shared/connect"
	if w := f.Do("POST", "/api/connectors/oauth/complete", f.startWith(t, connect, `{"name":"Sales","groups":["team"]}`, f.admin), f.admin); w.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	sh := f.adminShared(t, id).Shared[0]
	if sh.Account != "" {
		t.Fatalf("account %q", sh.Account)
	}
	w := f.Do("POST", "/api/connectors/oauth/complete", f.startWith(t, connect, `{"connection":"`+sh.ID+`"}`, f.admin), f.admin)
	if w.Code != http.StatusConflict || apitest.Decode[problemJSON](t, w).Title != reasons.Msg(reasons.MsgConnectorSharedOtherAccount) {
		t.Fatalf("connect again: %d %s", w.Code, w.Body)
	}
	if r := f.as.Revocations(); len(r) != 0 {
		t.Fatalf("a refused sign-in was revoked, and with it what works for that account: %+v", r)
	}
}

// An admin adds a shared account by its key, sent in a header they name.
// The key is never answered back, headers that could override sign-in, the
// host or the connection are refused, and the key alone is enough to take a
// snapshot of the tools once it is confirmed.
func TestAnAdminAddsASharedAccountByItsKey(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	path := "/api/admin/connectors/" + id + "/shared"
	for _, h := range []string{"Authorization", "host", "Cookie", "Connection", "X-Forwarded-For", "Mcp-Session-Id", "Bad Header"} {
		if w := f.Do("POST", path, `{"name":"Sales","groups":["team"],"key":"`+teamKey+`","header":"`+h+`"}`, f.admin); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("header %q: %d %s", h, w.Code, w.Body)
		}
	}
	add := `{"name":"Sales","groups":["team"],"key":"` + teamKey + `","header":"X-Api-Key"}`
	w := f.Do("POST", path, add, f.admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), teamKey) {
		t.Fatalf("add the key: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[adminShared](t, w)
	if len(v.Shared) != 1 || v.Shared[0].Credential != "key" || v.Shared[0].Header != "X-Api-Key" || v.Shared[0].Confirmed {
		t.Fatalf("admin view %+v", v.Shared)
	}
	if w := f.Do("POST", path, add, f.admin); w.Code != http.StatusConflict || apitest.Decode[problemJSON](t, w).Title != reasons.Msg(reasons.MsgConnectorSharedNameTaken) {
		t.Fatalf("the same name twice: %d %s", w.Code, w.Body)
	}
	one := path + "/" + v.Shared[0].ID
	f.mcp.AcceptKey("X-Api-Key", teamKey)
	refresh := "/api/admin/connectors/" + id + "/tools/refresh"
	if w := f.Do("POST", refresh, "", f.admin); w.Code != http.StatusConflict {
		t.Fatalf("refresh before it is confirmed: %d %s", w.Code, w.Body)
	}
	f.confirm(t, id, v.Shared[0].ID)
	w = f.Do("POST", refresh, "", f.admin)
	if w.Code != http.StatusOK || len(apitest.Decode[adminShared](t, w).Tools) != 2 {
		t.Fatalf("refresh with the shared key: %d %s", w.Code, w.Body)
	}
	if calls := f.mcp.Calls(); len(calls) != 0 {
		t.Fatalf("a snapshot called tools: %+v", calls)
	}
	// Groups change without the key.
	w = f.Do("PUT", one, `{"groups":["team","ops"]}`, f.admin)
	if v := apitest.Decode[adminShared](t, w); w.Code != http.StatusOK || len(v.Shared[0].Groups) != 2 || !v.Shared[0].Confirmed {
		t.Fatalf("groups: %d %s", w.Code, w.Body)
	}
	// A new key must be said to be the same account's.
	if w := f.Do("PUT", one+"/key", `{"key":"new-key","sameAccount":false}`, f.admin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a key not said to be the same account's: %d %s", w.Code, w.Body)
	}
	w = f.Do("PUT", one+"/key", `{"key":"new-key","sameAccount":true}`, f.admin)
	if got := apitest.Decode[adminShared](t, w); w.Code != http.StatusOK || got.Shared[0].ID != v.Shared[0].ID || got.Shared[0].Confirmed || strings.Contains(w.Body.String(), "new-key") {
		t.Fatalf("a new key: %d %s", w.Code, w.Body)
	}
	// Confirming what was there before the new key is refused.
	if w := f.Do("POST", one+"/confirm", `{"rev":"`+v.Shared[0].Rev+`"}`, f.admin); w.Code != http.StatusConflict || f.adminShared(t, id).Shared[0].Confirmed {
		t.Fatalf("confirm a key the admin did not see: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", path+"/no-such", `{"groups":["team"]}`, f.admin); w.Code != http.StatusNotFound {
		t.Fatalf("groups of none: %d %s", w.Code, w.Body)
	}
}

// Only an admin in the browser connects, confirms, changes or removes a
// shared account: not a member, and not with a token.
func TestSharedAccountsAreForAdminsInTheBrowser(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	base := "/api/admin/connectors/" + id + "/shared"
	w := f.Do("POST", base, `{"name":"Sales","groups":["team"],"key":"`+teamKey+`"}`, f.admin)
	one := base + "/" + apitest.Decode[adminShared](t, w).Shared[0].ID
	routes := []struct{ method, path, body string }{
		{"POST", base + "/connect", `{"name":"Support","groups":["team"]}`},
		{"POST", base, `{"name":"Support","groups":["team"],"key":"` + teamKey + `"}`},
		{"POST", one + "/confirm", `{"rev":"r"}`},
		{"PUT", one, `{"groups":["sales"]}`},
		{"PUT", one + "/key", `{"key":"other","sameAccount":true}`},
		{"DELETE", one, ""},
	}
	member := f.Session(apitest.MemberID, "sales", "team")
	tok := f.NewToken(f.LoginAlice(), `{"name":"agent","scope":"admin","expiresInDays":7}`).Token // alice is a platform admin
	for _, r := range routes {
		if w := f.Do(r.method, r.path, r.body, member); w.Code != http.StatusForbidden {
			t.Errorf("a member: %s %s = %d", r.method, r.path, w.Code)
		}
		if w := f.Bearer(r.method, r.path, r.body, tok, nil); w.Code != http.StatusForbidden {
			t.Errorf("an admin token: %s %s = %d", r.method, r.path, w.Code)
		}
	}
	if v := f.adminShared(t, id); len(v.Shared) != 1 || v.Shared[0].Confirmed || v.Shared[0].Groups[0] != "team" {
		t.Fatalf("changed: %+v", v.Shared)
	}
}

// A person's calls use their own account until they choose a shared one,
// with or without an account of their own; Disconnect does not move them to
// one, and outside the group it cannot be chosen.
func TestAPersonChoosesASharedAccount(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	w := f.Do("POST", "/api/admin/connectors/"+id+"/shared", `{"name":"Sales","groups":["team"],"key":"`+teamKey+`"}`, f.admin)
	sh := apitest.Decode[adminShared](t, w).Shared[0].ID
	f.confirm(t, id, sh)
	alice := f.Session(apitest.AliceID, "sales", "team")
	use, choose := "/api/connectors/"+id+"/use", `{"shared":"`+sh+`"}`
	if got := f.mineShared(t, alice)[0]; got.Connected || got.Using != "" || len(got.Shared) != 1 {
		t.Fatalf("before choosing: %+v", got)
	}
	w = f.Do("PUT", use, choose, alice)
	if c := apitest.Decode[struct{ Connector mineShared }](t, w).Connector; w.Code != http.StatusOK || c.Using != sh {
		t.Fatalf("choose shared without her own: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", use, `{"shared":""}`, alice); w.Code != http.StatusOK {
		t.Fatalf("back to her own: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/connectors/oauth/complete", f.start(t, "/api/connectors/"+id+"/connect", alice), alice); w.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	if w := f.Do("DELETE", "/api/connectors/"+id+"/connection", "", alice); w.Code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", w.Code, w.Body)
	}
	if got := f.mineShared(t, alice)[0]; got.Connected || got.Using != "" {
		t.Fatalf("after Disconnect: %+v", got)
	}
	tok := f.NewToken(f.LoginAlice(), `{"name":"agent","scope":"read-write"}`).Token
	if w := f.Bearer("PUT", use, choose, tok, nil); w.Code != http.StatusForbidden {
		t.Fatalf("a token chooses: %d %s", w.Code, w.Body)
	}
	out := f.Session(apitest.AliceID, "sales")
	if got := f.mineShared(t, out); len(got[0].Shared) != 0 {
		t.Fatalf("out of the group: %+v", got[0].Shared)
	}
	if w := f.Do("PUT", use, choose, out); w.Code != http.StatusNotFound {
		t.Fatalf("out of the group, choose shared: %d %s", w.Code, w.Body)
	}
}
