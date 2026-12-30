package connectors_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// sharedView is a connector's shared connection as an admin sees it.
type sharedView struct {
	Credential, Header, ConnectedBy, ConnectedAt, State string
	Groups                                              []string
}

type adminShared struct {
	adminConnector
	Connections int
	Tools       []struct{ Name string }
	Shared      *sharedView
}

// mineShared is a person's view of a connector with its shared connection.
type mineShared struct {
	myConnector
	Shared *struct {
		InUse bool
		State string
	}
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

// An admin connects an account once for some groups, with the same
// sign-in people use. People in those groups see it on their list, others
// do not, and it is no person's own connection.
func TestAnAdminConnectsTheSharedAccount(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	if v := f.adminShared(t, id); v.Shared != nil {
		t.Fatalf("before connecting: %+v", v.Shared)
	}
	connect := "/api/admin/connectors/" + id + "/shared/connect"
	if w := f.Do("POST", connect, `{"groups":["bad group!"]}`, f.admin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad groups: %d %s", w.Code, w.Body)
	}
	body := f.startWith(t, connect, `{"groups":["team"]}`, f.admin)
	alice := f.Session(apitest.AliceID, "sales", "team")
	if w := f.Do("POST", "/api/connectors/oauth/complete", body, alice); w.Code != http.StatusBadRequest {
		t.Fatalf("alice finishes the admin's shared sign-in: %d %s", w.Code, w.Body)
	}
	// An admin who lost the admin role meanwhile cannot finish one.
	body = f.startWith(t, connect, `{"groups":["team"]}`, f.admin)
	if w := f.Do("POST", "/api/connectors/oauth/complete", body, f.Session(apitest.AdminID, "sales")); w.Code != http.StatusForbidden {
		t.Fatalf("a former admin finishes a shared sign-in: %d %s", w.Code, w.Body)
	}
	if v := f.adminShared(t, id); v.Shared != nil {
		t.Fatalf("a refused shared sign-in was kept: %+v", v.Shared)
	}
	body = f.startWith(t, connect, `{"groups":["team"]}`, f.admin)
	w := f.Do("POST", "/api/connectors/oauth/complete", body, f.admin)
	if w.Code != http.StatusOK || !apitest.Decode[struct{ Shared bool }](t, w).Shared {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	v := f.adminShared(t, id)
	if v.Shared == nil || v.Shared.Credential != "oauth" || v.Shared.ConnectedBy != apitest.AdminID ||
		len(v.Shared.Groups) != 1 || v.Shared.Groups[0] != "team" || v.Shared.State != "connected" || v.Connections != 0 {
		t.Fatalf("admin view %+v %+v", v.Shared, v)
	}
	if got := f.mineShared(t, alice); len(got) != 1 || got[0].Connected || got[0].Shared == nil || !got[0].Shared.InUse {
		t.Fatalf("alice's list %+v", got)
	}
	if got := f.mineShared(t, f.Session(apitest.MemberID, "sales")); len(got) != 1 || got[0].Shared != nil {
		t.Fatalf("someone outside the group sees %+v", got[0].Shared)
	}
	// Removing it revokes its tokens at the vendor.
	if w := f.Do("DELETE", "/api/admin/connectors/"+id+"/shared", "", f.admin); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if r := f.as.Revocations(); len(r) == 0 {
		t.Fatal("the shared tokens were not revoked")
	}
	if got := f.mineShared(t, alice); got[0].Shared != nil {
		t.Fatalf("after removing: %+v", got[0].Shared)
	}
	if w := f.Do("DELETE", "/api/admin/connectors/"+id+"/shared", "", f.admin); w.Code != http.StatusNotFound {
		t.Fatalf("second remove: %d %s", w.Code, w.Body)
	}
}

// An admin gives a key for the shared connection, sent in a header they
// name. The key is never answered back, headers that could override
// sign-in, the host or the connection are refused, and the key alone is
// enough to take a snapshot of the tools.
func TestAnAdminGivesAKeyForTheSharedConnection(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	path := "/api/admin/connectors/" + id + "/shared"
	if w := f.Do("PUT", path, `{"groups":["team"]}`, f.admin); w.Code != http.StatusNotFound ||
		apitest.Decode[problemJSON](t, w).Title != reasons.Msg(reasons.MsgConnectorSharedNotFound) {
		t.Fatalf("groups without a shared connection: %d %s", w.Code, w.Body)
	}
	for _, h := range []string{"Authorization", "host", "Cookie", "Connection", "X-Forwarded-For", "Mcp-Session-Id", "Bad Header"} {
		if w := f.Do("PUT", path, `{"groups":["team"],"key":"`+teamKey+`","header":"`+h+`"}`, f.admin); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("header %q: %d %s", h, w.Code, w.Body)
		}
	}
	if w := f.Do("PUT", path, `{"groups":["team"],"header":"X-Api-Key"}`, f.admin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a header without its key: %d %s", w.Code, w.Body)
	}
	w := f.Do("PUT", path, `{"groups":["team"],"key":"`+teamKey+`","header":"X-Api-Key"}`, f.admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), teamKey) {
		t.Fatalf("set the key: %d %s", w.Code, w.Body)
	}
	if v := apitest.Decode[adminShared](t, w); v.Shared == nil || v.Shared.Credential != "key" || v.Shared.Header != "X-Api-Key" {
		t.Fatalf("admin view %+v", v.Shared)
	}
	f.mcp.AcceptKey("X-Api-Key", teamKey)
	w = f.Do("POST", "/api/admin/connectors/"+id+"/tools/refresh", "", f.admin)
	if w.Code != http.StatusOK || len(apitest.Decode[adminShared](t, w).Tools) != 2 {
		t.Fatalf("refresh with the shared key: %d %s", w.Code, w.Body)
	}
	if calls := f.mcp.Calls(); len(calls) != 0 {
		t.Fatalf("a snapshot called tools: %+v", calls)
	}
	// Groups change without the key.
	w = f.Do("PUT", path, `{"groups":["team","ops"]}`, f.admin)
	if v := apitest.Decode[adminShared](t, w); w.Code != http.StatusOK || len(v.Shared.Groups) != 2 || v.Shared.Credential != "key" {
		t.Fatalf("groups: %d %s", w.Code, w.Body)
	}
	for _, c := range []*http.Cookie{f.Session(apitest.AliceID, "sales", "team"), f.LoginAlice()} {
		if w := f.Do("GET", "/api/admin/connectors/"+id, "", c); strings.Contains(w.Body.String(), teamKey) {
			t.Fatal("the key is answered")
		}
	}
}

// Only an admin in the browser connects, changes or removes a shared
// connection: not a member, and not with a token.
func TestSharedConnectionsAreForAdminsInTheBrowser(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	routes := []struct{ method, path, body string }{
		{"POST", "/api/admin/connectors/" + id + "/shared/connect", `{"groups":["team"]}`},
		{"PUT", "/api/admin/connectors/" + id + "/shared", `{"groups":["team"],"key":"` + teamKey + `"}`},
		{"DELETE", "/api/admin/connectors/" + id + "/shared", ""},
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
	if v := f.adminShared(t, id); v.Shared != nil {
		t.Fatalf("stored %+v", v.Shared)
	}
}

// Someone with their own connection and the shared one chooses which their
// calls use. Without their own, there is nothing to choose; outside the
// group, the shared one cannot be chosen.
func TestAPersonChoosesTheSharedConnection(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	if w := f.Do("PUT", "/api/admin/connectors/"+id+"/shared", `{"groups":["team"],"key":"`+teamKey+`"}`, f.admin); w.Code != http.StatusOK {
		t.Fatalf("set the key: %d %s", w.Code, w.Body)
	}
	alice := f.Session(apitest.AliceID, "sales", "team")
	use := "/api/connectors/" + id + "/use"
	if w := f.Do("PUT", use, `{"shared":true}`, alice); w.Code != http.StatusConflict ||
		apitest.Decode[problemJSON](t, w).Title != reasons.Msg(reasons.MsgConnectorSharedNeedsOwn) {
		t.Fatalf("choosing without her own: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/connectors/oauth/complete", f.start(t, "/api/connectors/"+id+"/connect", alice), alice); w.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	if got := f.mineShared(t, alice); !got[0].Connected || got[0].Shared == nil || got[0].Shared.InUse {
		t.Fatalf("with her own: %+v", got[0])
	}
	w := f.Do("PUT", use, `{"shared":true}`, alice)
	if c := apitest.Decode[struct{ Connector mineShared }](t, w).Connector; w.Code != http.StatusOK || c.Shared == nil || !c.Shared.InUse {
		t.Fatalf("choose shared: %d %s", w.Code, w.Body)
	}
	tok := f.NewToken(f.LoginAlice(), `{"name":"agent","scope":"read-write"}`).Token
	if w := f.Bearer("PUT", use, `{"shared":false}`, tok, nil); w.Code != http.StatusForbidden {
		t.Fatalf("a token chooses: %d %s", w.Code, w.Body)
	}
	// Out of the group the shared one is not offered, and cannot be chosen.
	out := f.Session(apitest.AliceID, "sales")
	if got := f.mineShared(t, out); got[0].Shared != nil {
		t.Fatalf("out of the group: %+v", got[0].Shared)
	}
	if w := f.Do("PUT", use, `{"shared":true}`, out); w.Code != http.StatusNotFound {
		t.Fatalf("out of the group, choose shared: %d %s", w.Code, w.Body)
	}
	if w := f.Do("PUT", use, `{"shared":false}`, out); w.Code != http.StatusOK {
		t.Fatalf("out of the group, back to her own: %d %s", w.Code, w.Body)
	}
}
