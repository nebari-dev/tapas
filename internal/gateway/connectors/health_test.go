package connectors_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// connected is a person's session after they connected the connector id.
func (f *oauthFixture) connected(t *testing.T, id, person string) *http.Cookie {
	t.Helper()
	c := f.Session(person, "sales")
	if w := f.Do("POST", "/api/connectors/oauth/complete", f.start(t, "/api/connectors/"+id+"/connect", c), c); w.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	return c
}

// check presses Check on the connector id as c.
func (f *oauthFixture) check(t *testing.T, id string, c *http.Cookie, want int) myConnector {
	t.Helper()
	w := f.Do("POST", "/api/connectors/"+id+"/check", "", c)
	if w.Code != want {
		t.Fatalf("check: %d %s, want %d", w.Code, w.Body, want)
	}
	if want != http.StatusOK {
		return myConnector{}
	}
	return apitest.Decode[struct{ Connector myConnector }](t, w).Connector
}

// A connection says it is connected only while the vendor takes it. Check
// tries it now: once the vendor no longer takes the client it was made
// with, the row says it needs connecting again because the settings
// changed, and when. Checks are rate limited.
func TestCheckShowsAConnectionMadeWithSettingsThatChanged(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	alice := f.connected(t, id, apitest.AliceID)
	if got := f.mine(t, alice)[0]; got.State != "connected" || got.StateSince != got.ConnectedAt {
		t.Fatalf("after connecting: %+v", got)
	}
	f.as.SetClientSecret("secret-2")
	got := f.check(t, id, alice, http.StatusOK)
	if got.State != "settings_changed" || got.StateSince == "" || got.StateSince == got.ConnectedAt {
		t.Fatalf("after a check the vendor refused for the client: %+v", got)
	}
	f.check(t, id, alice, http.StatusTooManyRequests)
	if got := f.mine(t, alice)[0]; got.State != "settings_changed" {
		t.Fatalf("list after the check: %+v", got)
	}
}

// A check the vendor does not answer says it is not working for now.
func TestCheckShowsAVendorThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	alice := f.connected(t, id, apitest.AliceID)
	f.as.FailToken(true)
	if got := f.check(t, id, alice, http.StatusOK); got.State != "unavailable" || got.StateSince == "" || !got.Connected {
		t.Fatalf("after a check the vendor did not answer: %+v", got)
	}
}

// Only someone connected can check.
func TestCheckWithoutAConnectionIsNotFound(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	f.check(t, id, f.Session(apitest.AliceID, "sales"), http.StatusNotFound)
}

// A sign-in whose code exchange the vendor refuses for the client marks
// the pasted client rejected on the admin's page only. It is a warning: the
// sign-in answers the vendor's code as before, every member's row keeps its
// own state (not connected rows can still connect), and once the vendor
// takes the client again the next sign-in works. Saving the client again
// clears the mark.
func TestAClientTheVendorRefusesIsAWarningForAdminsOnly(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t)
	id := f.create(t)
	alice := f.connected(t, id, apitest.AliceID)
	f.as.SetClientSecret("secret-2")
	carol := f.Session(apitest.MemberID, "sales")
	w := f.Do("POST", "/api/connectors/oauth/complete", f.start(t, "/api/connectors/"+id+"/connect", carol), carol)
	if w.Code != http.StatusBadGateway || apitest.Decode[problemJSON](t, w).Title != reasons.Msg(reasons.MsgConnectorSignInFailed, "invalid_client") {
		t.Fatalf("a sign-in refused for the client: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[adminView](t, f.Do("GET", "/api/admin/connectors/"+id, "", f.admin))
	if v.OAuth.ClientStatus != "rejected" {
		t.Fatalf("admin view %+v", v)
	}
	if got := f.mine(t, alice)[0]; got.State != "connected" {
		t.Fatalf("alice's row once the client is marked: %+v", got)
	}
	if got := f.mine(t, carol)[0]; got.State != "not_connected" || got.ConnectURL == "" {
		t.Fatalf("carol's row once the client is marked: %+v", got)
	}
	f.as.SetClientSecret(connectorstest.ClientSecret)
	f.connected(t, id, apitest.MemberID)
	body := `{"name":"Fake","url":"` + f.mcp.URL + `","enabled":true,"oauth":{"clientId":"` + connectorstest.ClientID +
		`","clientSecret":"` + connectorstest.ClientSecret + `"},"allowedGroups":["sales"],"toolModes":{"echo":"read"},"rev":"` + v.Rev + `"}`
	if w := f.Do("PUT", "/api/admin/connectors/"+id, body, f.admin); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if v := apitest.Decode[adminView](t, f.Do("GET", "/api/admin/connectors/"+id, "", f.admin)); v.OAuth.ClientStatus == "rejected" {
		t.Fatalf("admin view after saving the client: %+v", v)
	}
}
