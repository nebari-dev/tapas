package gateway_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

type followUpJSON struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Owner     string `json:"owner"`
	Due       string `json:"due"`
	Meeting   string `json:"meeting"`
	MeetingID string `json:"meetingId"`
	State     string `json:"state"`
	AddedBy   struct {
		App   string `json:"app"`
		Token string `json:"token"`
		Job   bool   `json:"job"`
	} `json:"addedBy"`
}

const newFollowUp = `{"title":"Open the PR for the parser","owner":"bob","due":"2026-12-18","meeting":"Weekly sync","meetingId":"ev-1"}`

// Off, as by default, every follow-up route says so.
func TestFollowUpsWhenOffSaysSo(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	alice := f.Session(apitest.LocalAlice())
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/follow-ups", ""},
		{"POST", "/api/follow-ups", newFollowUp},
		{"POST", "/api/follow-ups/f-1/done", ""},
	} {
		w := f.Do(tc.method, tc.path, tc.body, alice)
		wantCode(t, tc.method+" "+tc.path, w, http.StatusNotFound)
		if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgFollowUpsOff)) {
			t.Errorf("%s %s body %s", tc.method, tc.path, w.Body)
		}
	}
}

// A person adds an item, sees it on their own list, and marks it done;
// another person neither sees it nor can mark it done.
func TestFollowUpsAreThePersons(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{FollowUps: true})
	alice, bob := f.Session(apitest.LocalAlice()), f.Session(bobMemoryOwner)

	w := f.Do("POST", "/api/follow-ups", newFollowUp, alice)
	wantCode(t, "add", w, http.StatusCreated)
	added := apitest.Decode[followUpJSON](t, w)
	if added.ID == "" || added.Title != "Open the PR for the parser" || added.Owner != "bob" || added.Due != "2026-12-18" ||
		added.Meeting != "Weekly sync" || added.MeetingID != "ev-1" || added.State != "open" {
		t.Fatalf("added %+v", added)
	}

	if got := apitest.Decode[[]followUpJSON](t, f.Do("GET", "/api/follow-ups", "", bob)); len(got) != 0 {
		t.Fatalf("bob sees %+v", got)
	}
	wantCode(t, "bob marks alice's done", f.Do("POST", "/api/follow-ups/"+added.ID+"/done", "", bob), http.StatusNotFound)

	w = f.Do("POST", "/api/follow-ups/"+added.ID+"/done", "", alice)
	wantCode(t, "done", w, http.StatusOK)
	if got := apitest.Decode[followUpJSON](t, w); got.State != "done" {
		t.Fatalf("after done: %+v", got)
	}
	got := apitest.Decode[[]followUpJSON](t, f.Do("GET", "/api/follow-ups", "", alice))
	if len(got) != 1 || got[0].ID != added.ID || got[0].State != "done" {
		t.Fatalf("alice's list %+v", got)
	}
}

// An item needs a title, an owner and a real date.
func TestFollowUpsRefusesABadItem(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{FollowUps: true})
	alice := f.Session(apitest.LocalAlice())
	for _, body := range []string{
		`{"title":"","owner":"bob","due":"2026-12-18"}`,
		`{"title":"Open the PR","owner":"","due":"2026-12-18"}`,
		`{"title":"Open the PR","owner":"bob","due":"next week"}`,
		`{"title":"Open the PR","owner":"bob","due":"2026-02-30"}`,
		`{"title":"` + strings.Repeat("x", 201) + `","owner":"bob","due":"2026-12-18"}`,
	} {
		wantCode(t, body, f.Do("POST", "/api/follow-ups", body, alice), http.StatusUnprocessableEntity)
	}
	if got := apitest.Decode[[]followUpJSON](t, f.Do("GET", "/api/follow-ups", "", alice)); len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

// An agent in the person's app records items for them, but cannot read the
// list back or mark one done: an app may be shared, and its viewers would
// see the person's meetings.
func TestFollowUpsAnAppTokenOnlyAdds(t *testing.T) {
	t.Parallel()
	f := newAgentFixtureWith(t, false, apitest.Options{FollowUps: true})
	w := f.agent("POST", "/api/follow-ups", newFollowUp)
	wantCode(t, "add with an app token", w, http.StatusCreated)
	id := apitest.Decode[followUpJSON](t, w).ID
	wantCode(t, "list with an app token", f.agent("GET", "/api/follow-ups", ""), http.StatusForbidden)
	wantCode(t, "done with an app token", f.agent("POST", "/api/follow-ups/"+id+"/done", ""), http.StatusForbidden)
	got := apitest.Decode[[]followUpJSON](t, f.Do("GET", "/api/follow-ups", "", f.alice))
	if len(got) != 1 || got[0].ID != id || got[0].State != "open" {
		t.Fatalf("alice's list %+v", got)
	}
}

// Past the cap of open items an add is refused, saying so.
func TestFollowUpsCap(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{FollowUps: true})
	alice := f.Session(apitest.LocalAlice())
	for i := range store.MaxOpenFollowUps {
		body := fmt.Sprintf(`{"title":"Item %d","owner":"bob","due":"2026-12-18"}`, i)
		wantCode(t, "add", f.Do("POST", "/api/follow-ups", body, alice), http.StatusCreated)
	}
	w := f.Do("POST", "/api/follow-ups", newFollowUp, alice)
	wantCode(t, "add past the cap", w, http.StatusConflict)
	if want := reasons.Msg(reasons.MsgLimitOpenFollowUps, store.MaxOpenFollowUps); !strings.Contains(w.Body.String(), want) {
		t.Errorf("body %s, want %q", w.Body, want)
	}
}

// No app's or job's own token reads, finishes or deletes an item, a trusted
// coding agent's included, and the item says which app added it.
func TestFollowUpsATrustedAgentOnlyAdds(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, apitest.Options{FollowUps: true})
	f.trust(f.alice, 8)
	w := f.agent("POST", "/api/follow-ups", newFollowUp)
	wantCode(t, "add with a trusted agent's token", w, http.StatusCreated)
	id := apitest.Decode[followUpJSON](t, w).ID
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/follow-ups"},
		{"POST", "/api/follow-ups/" + id + "/done"},
		{"DELETE", "/api/follow-ups/" + id},
	} {
		w := f.agent(tc.method, tc.path, "")
		wantCode(t, tc.method+" "+tc.path, w, http.StatusForbidden)
		if !strings.Contains(w.Body.String(), reasons.Msg(reasons.MsgFollowUpsListPersonOnly)) {
			t.Errorf("%s %s body %s", tc.method, tc.path, w.Body)
		}
	}
	got := apitest.Decode[[]followUpJSON](t, f.Do("GET", "/api/follow-ups", "", f.alice))
	if len(got) != 1 || got[0].State != "open" || got[0].AddedBy.App != "pi" {
		t.Fatalf("alice's list %+v, want one open item added by pi", got)
	}
}

// The person deletes an item; another person cannot.
func TestFollowUpsDelete(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{FollowUps: true})
	alice, bob := f.Session(apitest.LocalAlice()), f.Session(bobMemoryOwner)
	id := apitest.Decode[followUpJSON](t, f.Do("POST", "/api/follow-ups", newFollowUp, alice)).ID
	wantCode(t, "bob deletes", f.Do("DELETE", "/api/follow-ups/"+id, "", bob), http.StatusNotFound)
	wantCode(t, "alice deletes", f.Do("DELETE", "/api/follow-ups/"+id, "", alice), http.StatusNoContent)
	if got := apitest.Decode[[]followUpJSON](t, f.Do("GET", "/api/follow-ups", "", alice)); len(got) != 0 {
		t.Fatalf("alice's list %+v after delete", got)
	}
}
