package workflows_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

const eventSpec = "task: report\ntriggers:\n  - kind: event\n    inputs: [title]\n  - kind: schedule\ninputs:\n" +
	"  - {name: title, type: string, default: \"\"}\n  - {name: region, type: string, default: eu}\n"

// eventsOn turns on starting workflows from events, with limit runs a copy
// may start from events per hour.
func eventsOn(limit int) func(*apitest.Options) {
	return func(o *apitest.Options) {
		o.Workflows.Events = workflows.EventOptions{Enabled: true, Limit: store.EventLimit{Runs: limit, Per: time.Hour}}
	}
}

// bobsEventCopy publishes alice's folder with workflow.yaml spec and answers the
// name of bob's installed copy of it.
func bobsEventCopy(t *testing.T, f *apitest.Fixture, homes *apitest.MemHomes, spec string) string {
	t.Helper()
	homes.Save(t.Context(), apitest.AliceID, "flows/sales/workflow.yaml", []byte(spec), "")
	id := publishV1(t, f)
	w := f.Do("POST", "/api/workflows/"+id+"/install", `{"schedule":null}`, f.Session(apitest.BobID))
	if w.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[installedJSON](t, w).Job.Name
}

type addressJSON struct {
	URL       string    `json:"url"`
	Secret    string    `json:"secret"`
	Approved  bool      `json:"approved"`
	Notice    string    `json:"notice"`
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
}

type addressViewJSON struct {
	Address *addressJSON `json:"address"`
}

func makeAddress(t *testing.T, f *apitest.Fixture, job string, c *http.Cookie) addressJSON {
	t.Helper()
	w := f.Do("POST", "/api/jobs/"+job+"/event-address", "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("make the address: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[addressJSON](t, w)
}

func sign(secret, id, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// send posts body to the address at rawURL as event id, signed with secret
// at time at; header changes what is sent after signing.
func send(t *testing.T, f *apitest.Fixture, rawURL, secret, id, body string, at time.Time, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	ts := strconv.FormatInt(at.Unix(), 10)
	r := httptest.NewRequest("POST", u.Path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Event-Id", id)
	r.Header.Set("X-Event-Timestamp", ts)
	r.Header.Set("X-Event-Signature", sign(secret, id, ts, []byte(body)))
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w
}

func bobsRuns(t *testing.T, f *apitest.Fixture) []model.Run {
	t.Helper()
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID {
			runs, err := f.Db.Jobs().Runs(context.Background(), j.ID)
			if err != nil {
				t.Fatal(err)
			}
			return runs
		}
	}
	t.Fatal("bob has no copy")
	return nil
}

// The owner makes their copy an address and a secret shown once; an event
// signed with it starts one run with the inputs it fills, the event shown
// on the run, and the same event again starts nothing more.
func TestAnEventAtTheCopysAddressStartsOneRun(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	bob := f.Session(apitest.BobID)
	a := makeAddress(t, f, job, bob)
	if !a.Approved || len(a.Secret) < 40 || !strings.Contains(a.URL, "/hooks/events/") || a.Notice == "" {
		t.Fatalf("address %+v", a)
	}
	view := f.Do("GET", "/api/jobs/"+job+"/event-address", "", bob)
	if v := apitest.Decode[addressViewJSON](t, view); v.Address == nil || v.Address.URL != a.URL || !v.Address.Approved || strings.Contains(view.Body.String(), a.Secret) {
		t.Fatalf("view: %s", view.Body)
	}
	body := `{"title": "Disk full", "region": "intruders", "unknown": {"deep": [1]}}`
	if w := send(t, f, a.URL, a.Secret, "ev-1", body, time.Now()); w.Code != http.StatusAccepted {
		t.Fatalf("event: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-1", body, time.Now()); w.Code != http.StatusAccepted {
		t.Fatalf("the same event again: %d %s", w.Code, w.Body)
	}
	runs := bobsRuns(t, f)
	if len(runs) != 1 || runs[0].Trigger != store.TriggerEvent || runs[0].Event == nil || runs[0].Event.ID != "ev-1" {
		t.Fatalf("runs %+v", runs)
	}
	if p := runs[0].Parameters; len(p) != 1 || p["title"] != "Disk full" {
		t.Errorf("parameters %v: want title alone, region stays the installer's", p)
	}
	detail := f.Do("GET", "/api/jobs/"+job, "", bob)
	var d struct {
		Runs []struct {
			Trigger string `json:"trigger"`
			Event   *struct {
				Source     string    `json:"source"`
				ID         string    `json:"id"`
				ReceivedAt time.Time `json:"at"`
			} `json:"event"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &d); err != nil || len(d.Runs) != 1 || d.Runs[0].Event == nil || d.Runs[0].Event.ID != "ev-1" || d.Runs[0].Event.Source != model.EventSourceAddress {
		t.Errorf("the run's view: %s", detail.Body)
	}
	events, err := f.Db.Audit().List(context.Background(), 200)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(events)
	if strings.Contains(string(raw), a.Secret) || strings.Contains(string(raw), a.URL) {
		t.Error("the secret or the address reached the audit log")
	}
}

// Anything wrong with a delivery gets the answer an address that does not
// exist gets, so a caller learns nothing about which addresses exist or
// why theirs failed.
func TestAnEventAddressAnswersTheSameForAnythingWrong(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	bob := f.Session(apitest.BobID)
	old := makeAddress(t, f, job, bob)
	a := makeAddress(t, f, job, bob)
	now := time.Now()
	nothing := send(t, f, strings.Replace(a.URL, "/hooks/events/", "/hooks/events/x", 1), a.Secret, "ev-1", `{}`, now)
	if nothing.Code != http.StatusNotFound {
		t.Fatalf("an unknown address: %d %s", nothing.Code, nothing.Body)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"a replaced address":        send(t, f, old.URL, old.Secret, "ev-1", `{}`, now),
		"another secret":            send(t, f, a.URL, old.Secret, "ev-1", `{}`, now),
		"a changed body":            send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "X-Event-Id", "ev-2"),
		"no signature":              send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "X-Event-Signature", ""),
		"a signature not in hex":    send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "X-Event-Signature", "sha256=zz"),
		"too old":                   send(t, f, a.URL, a.Secret, "ev-1", `{}`, now.Add(-6*time.Minute)),
		"from the future":           send(t, f, a.URL, a.Secret, "ev-1", `{}`, now.Add(6*time.Minute)),
		"a timestamp that is words": send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "X-Event-Timestamp", "soon"),
	} {
		if w.Code != nothing.Code || w.Body.String() != nothing.Body.String() {
			t.Errorf("%s: %d %s, want the answer of no address", name, w.Code, w.Body)
		}
	}
	if runs := bobsRuns(t, f); len(runs) != 0 {
		t.Errorf("runs %+v", runs)
	}
}

// A signed event with a bad value, a body that is not an object or one too
// large starts nothing.
func TestABadEventStartsNoRun(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	a := makeAddress(t, f, job, f.Session(apitest.BobID))
	for name, tc := range map[string]struct {
		body string
		code int
	}{
		"a value that is an object": {`{"title": {"x": 1}}`, http.StatusUnprocessableEntity},
		"a list":                    {`["title"]`, http.StatusUnprocessableEntity},
		"not JSON":                  {`title=x`, http.StatusUnprocessableEntity},
		"too large":                 {`{"title": "` + strings.Repeat("a", 70<<10) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		if w := send(t, f, a.URL, a.Secret, "ev-"+name, tc.body, time.Now()); w.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, tc.code)
		}
	}
	if w := send(t, f, a.URL, a.Secret, "two\nlines", `{}`, time.Now()); w.Code == http.StatusAccepted {
		t.Errorf("an id of two lines: %d", w.Code)
	}
	// A dot would let the signed text split into id, time and body more
	// than one way.
	if w := send(t, f, a.URL, a.Secret, "ev.1", `{}`, time.Now()); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("an id with a dot: %d %s, want 422", w.Code, w.Body)
	}
	if runs := bobsRuns(t, f); len(runs) != 0 {
		t.Errorf("runs %+v", runs)
	}
}

// knock posts an unsigned event to path from the client at remote.
func knock(f *apitest.Fixture, path, remote string) int {
	r := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
	r.RemoteAddr = remote
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w.Code
}

// The receiver turns away an address that cannot exist before counting
// it, and limits deliveries per client, an IPv6 client by its /64, and
// across all clients, before reading any address.
func TestTheEventReceiverLimitsCallers(t *testing.T) {
	t.Parallel()
	f, _, _ := published(t, eventsOn(60))
	unknown := "/hooks/events/" + strings.Repeat("A", 22)
	for range 100 {
		if c := knock(f, "/hooks/events/not-an-address", "203.0.113.9:1"); c != http.StatusNotFound {
			t.Fatalf("an address of the wrong shape: %d, want 404", c)
		}
	}
	if c := knock(f, unknown, "203.0.113.9:1"); c != http.StatusNotFound {
		t.Errorf("after addresses of the wrong shape: %d, want 404 (they count for nothing)", c)
	}
	for i := 0; knock(f, unknown, "[2001:db8::1]:1") != http.StatusTooManyRequests; i++ {
		if i > 1000 {
			t.Fatal("one client is never limited")
		}
	}
	if c := knock(f, unknown, "[2001:db8::2]:1"); c != http.StatusTooManyRequests {
		t.Errorf("another address of the same /64: %d, want 429", c)
	}
	if c := knock(f, unknown, "[2001:db8:0:1::1]:1"); c != http.StatusNotFound {
		t.Errorf("another /64: %d, want 404", c)
	}
	for i := 2; knock(f, unknown, fmt.Sprintf("[2001:db8:%x::1]:1", i)) != http.StatusTooManyRequests; i++ {
		if i > 5000 {
			t.Fatal("many clients together are never limited")
		}
	}
}

// A copy starts at most the configured runs from events per hour.
func TestEventsAreLimitedPerCopy(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(1))
	job := bobsEventCopy(t, f, homes, eventSpec)
	a := makeAddress(t, f, job, f.Session(apitest.BobID))
	if w := send(t, f, a.URL, a.Secret, "ev-1", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-2", `{}`, time.Now()); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("second: %d %s", w.Code, w.Body)
	}
}

// An address an API token makes (an agent's, or the owner's own) waits
// until the owner, in the browser, turns on the address they saw; a token
// cannot turn it on. A token may remove one.
func TestAnAddressATokenMakesWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	bob := f.Session(apitest.BobID)
	tok := f.NewToken(bob, `{"name":"cli","scope":"read-write"}`).Token
	w := f.Bearer("POST", "/api/jobs/"+job+"/event-address", "", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("token makes an address: %d %s", w.Code, w.Body)
	}
	a := apitest.Decode[addressJSON](t, w)
	if a.Approved || a.Secret == "" {
		t.Fatalf("address %+v, want it waiting", a)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-1", `{}`, time.Now()); w.Code != http.StatusNotFound {
		t.Fatalf("a waiting address took an event: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[addressViewJSON](t, f.Do("GET", "/api/jobs/"+job+"/event-address", "", bob))
	if v.Address == nil || v.Address.ID == "" {
		t.Fatalf("view %+v", v)
	}
	approve := `{"id":"` + v.Address.ID + `"}`
	if w := f.Bearer("POST", "/api/jobs/"+job+"/event-address/approve", approve, tok, nil); w.Code != http.StatusForbidden {
		t.Errorf("a token turns it on: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/"+job+"/event-address/approve", `{"id":"another"}`, bob); w.Code != http.StatusNotFound {
		t.Errorf("turning on an address not shown: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/"+job+"/event-address/approve", approve, bob); w.Code != http.StatusOK {
		t.Fatalf("the owner turns it on: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-1", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Fatalf("event after approval: %d %s", w.Code, w.Body)
	}
	if w := f.Bearer("DELETE", "/api/jobs/"+job+"/event-address", "", tok, nil); w.Code != http.StatusNoContent {
		t.Fatalf("token removes it: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-2", `{}`, time.Now()); w.Code != http.StatusNotFound {
		t.Errorf("a removed address: %d %s", w.Code, w.Body)
	}
}

// Only the owner reaches their copy's address, only a copy whose version
// takes events has one, and with events off there is none.
func TestEventAddressesAreTheOwnersAndOffByDefault(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	if w := f.Do("POST", "/api/jobs/"+job+"/event-address", "", f.Session(apitest.AliceID)); w.Code != http.StatusNotFound {
		t.Errorf("alice on bob's copy: %d %s", w.Code, w.Body)
	}
	g, _, homes2 := published(t, eventsOn(60))
	plain := bobsEventCopy(t, g, homes2, folder["workflow.yaml"])
	if w := g.Do("POST", "/api/jobs/"+plain+"/event-address", "", g.Session(apitest.BobID)); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("a copy without the event trigger: %d %s", w.Code, w.Body)
	}
	off, _, homes3 := published(t)
	offJob := bobsEventCopy(t, off, homes3, eventSpec)
	if w := off.Do("POST", "/api/jobs/"+offJob+"/event-address", "", off.Session(apitest.BobID)); w.Code != http.StatusNotFound {
		t.Errorf("events off: %d %s", w.Code, w.Body)
	}
	r := httptest.NewRequest("POST", "/hooks/events/anything", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	off.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("the receiver with events off: %d %s", w.Code, w.Body)
	}
}
