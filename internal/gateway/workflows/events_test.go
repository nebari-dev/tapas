package workflows_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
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

	OldSecretsUntil []time.Time `json:"oldSecretsUntil"`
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
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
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
	r.Header.Set("webhook-id", id)
	r.Header.Set("webhook-timestamp", ts)
	r.Header.Set("webhook-signature", sign(secret, id, ts, []byte(body)))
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
	if !a.Approved || !strings.HasPrefix(a.Secret, "whsec_") || len(a.Secret) < 40 || !strings.Contains(a.URL, "/hooks/events/") || a.Notice == "" {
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
	if w := f.Do("DELETE", "/api/jobs/"+job+"/event-address", "", bob); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	a := makeAddress(t, f, job, bob)
	now := time.Now()
	nothing := send(t, f, strings.Replace(a.URL, "/hooks/events/", "/hooks/events/x", 1), a.Secret, "ev-1", `{}`, now)
	if nothing.Code != http.StatusNotFound {
		t.Fatalf("an unknown address: %d %s", nothing.Code, nothing.Body)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"a removed address":         send(t, f, old.URL, old.Secret, "ev-1", `{}`, now),
		"another secret":            send(t, f, a.URL, old.Secret, "ev-1", `{}`, now),
		"a changed body":            send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "webhook-id", "ev-2"),
		"no signature":              send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "webhook-signature", ""),
		"a signature not in base64": send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "webhook-signature", "v1,zz"),
		"too old":                   send(t, f, a.URL, a.Secret, "ev-1", `{}`, now.Add(-6*time.Minute)),
		"from the future":           send(t, f, a.URL, a.Secret, "ev-1", `{}`, now.Add(6*time.Minute)),
		"a timestamp that is words": send(t, f, a.URL, a.Secret, "ev-1", `{}`, now, "webhook-timestamp", "soon"),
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

// knock posts an event to path from the client at remote, signed by
// guesswork.
func knock(f *apitest.Fixture, path, remote string) int {
	return knockWith(f, path, remote, strings.NewReader(`{}`))
}

func knockWith(f *apitest.Fixture, path, remote string, body io.Reader) int {
	r := httptest.NewRequest("POST", path, body)
	r.RemoteAddr = remote
	r.Header.Set("webhook-id", "ev-x")
	r.Header.Set("webhook-timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	r.Header.Set("webhook-signature", "v1,Ceo5qEr07ixe2NLpvHk3FH9bwy/WavXrAFQ/9tdO6mc=")
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w.Code
}

// Unsigned deliveries are limited per client, an IPv6 client by its /64,
// and take nothing from a signed sender, at the address they hit included.
func TestUnsignedEventsSpendNoSignedSendersLimit(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	a := makeAddress(t, f, job, f.Session(apitest.BobID))
	u, err := url.Parse(a.URL)
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if c := knock(f, "/hooks/events/not-an-address", "203.0.113.9:1"); c != http.StatusNotFound {
			t.Fatalf("an address of the wrong shape: %d, want 404", c)
		}
	}
	if c := knock(f, u.Path, "203.0.113.9:1"); c != http.StatusNotFound {
		t.Errorf("after addresses of the wrong shape: %d, want 404 (they count for nothing)", c)
	}
	for i := 0; knock(f, u.Path, "[2001:db8::1]:1") != http.StatusTooManyRequests; i++ {
		if i > 1000 {
			t.Fatal("one client is never limited")
		}
	}
	if c := knock(f, u.Path, "[2001:db8::2]:1"); c != http.StatusTooManyRequests {
		t.Errorf("another address of the same /64: %d, want 429", c)
	}
	for i := range 1000 {
		if c := knock(f, u.Path, fmt.Sprintf("[2001:db8:%x::1]:1", i+1)); c != http.StatusNotFound {
			t.Fatalf("client %d: %d, want 404: the others' requests count against it", i, c)
		}
	}
	// send comes from the address httptest gives every request: use it up too.
	for knock(f, u.Path, "192.0.2.1:1") != http.StatusTooManyRequests {
	}
	if w := send(t, f, a.URL, a.Secret, "ev-1", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("a signed event from a guesser's address: %d %s", w.Code, w.Body)
	}
	// Behind a proxy nobody listed every client looks the same: nobody's
	// guesses shut out the sender there either.
	for range 200 {
		knock(f, u.Path, "10.0.0.1:1")
	}
	if c := knock(f, u.Path, "10.0.0.1:1"); c != http.StatusNotFound {
		t.Errorf("behind an unlisted proxy: %d, want 404", c)
	}
}

// together is a request body that is read only once every request of the
// group has come this far.
type together struct {
	io.Reader
	all *sync.WaitGroup
	one sync.Once
}

func (b *together) Read(p []byte) (int, error) {
	b.one.Do(func() { b.all.Done(); b.all.Wait() })
	return b.Reader.Read(p)
}

// Unsigned deliveries sent all at once are counted one by one: no more get
// past the limit than when sent one after another.
func TestUnsignedEventsAtOnceAreAllCounted(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	u, err := url.Parse(makeAddress(t, f, job, f.Session(apitest.BobID)).URL)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	codes := make(chan int, 500)
	var all sync.WaitGroup
	all.Add(cap(codes))
	for range cap(codes) {
		go func() {
			codes <- knockWith(f, u.Path, "203.0.113.9:1", &together{Reader: strings.NewReader(`{}`), all: &all})
		}()
	}
	past := 0
	for range cap(codes) {
		if <-codes != http.StatusTooManyRequests {
			past++
		}
	}
	if most := 61 + int(time.Since(start)/(500*time.Millisecond)); past > most {
		t.Errorf("%d got past the limit, want at most %d", past, most)
	}
}

// A signed sender has a limit of its own.
func TestASignedSenderIsLimited(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	a := makeAddress(t, f, job, f.Session(apitest.BobID))
	for i := 0; ; i++ {
		w := send(t, f, a.URL, a.Secret, "ev-1", `{}`, time.Now())
		if w.Code == http.StatusTooManyRequests {
			if w.Header().Get("Retry-After") == "" {
				t.Error("no Retry-After")
			}
			return
		}
		if w.Code != http.StatusAccepted || i > 1000 {
			t.Fatalf("delivery %d: %d %s", i, w.Code, w.Body)
		}
	}
}

// A database that does not answer is no wrong signature: the sender is told
// to try again, and does not take the address for gone.
func TestADatabaseFaultIsNotAWrongSignature(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	a := makeAddress(t, f, job, f.Session(apitest.BobID))
	if err := f.Db.Close(); err != nil {
		t.Fatal(err)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-1", `{}`, time.Now()); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Errorf("signed event without a database: %d %s, want 503 with Retry-After", w.Code, w.Body)
	}
}

// More events than may wait are refused before they are recorded, so the
// sender's next try starts the run.
func TestMoreEventsThanMayWaitAreRefusedAndTriedAgain(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(1000))
	job := bobsEventCopy(t, f, homes, eventSpec)
	a := makeAddress(t, f, job, f.Session(apitest.BobID))
	id := ""
	for _, j := range f.Jobs() {
		if j.Owner == apitest.BobID {
			id = j.ID
		}
	}
	for i := range store.MaxWaitingEvents {
		ev := model.WorkflowEvent{Source: model.EventSourceAddress, ID: fmt.Sprint("ev-", i), At: time.Now()}
		if _, err := f.Db.Events().Deliver(t.Context(), id, ev, store.EventLimit{Runs: 1000, Per: time.Hour}); err != nil {
			t.Fatal(err)
		}
	}
	if w := send(t, f, a.URL, a.Secret, "ev-late", `{}`, time.Now()); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("one more: %d %s, want 429 with Retry-After", w.Code, w.Body)
	}
	started := bobsRuns(t, f)[0]
	started.Handle, started.Outcome = "run-0", model.RunOutcomeRunning
	if _, err := f.Db.Jobs().RecordRun(t.Context(), started); err != nil {
		t.Fatal(err)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-late", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Fatalf("tried again: %d %s", w.Code, w.Body)
	}
	if runs := bobsRuns(t, f); len(runs) != store.MaxWaitingEvents+1 || runs[0].Event.ID != "ev-late" {
		t.Errorf("%d runs, want one for the event tried again", len(runs))
	}
}

// Pause stops a copy's events, with a schedule or without one, until it is
// resumed; the sender is told to try again. Editing the copy does not
// resume it.
func TestPauseStopsEvents(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	bob := f.Session(apitest.BobID)
	a := makeAddress(t, f, job, bob)
	type view struct {
		Paused   bool            `json:"paused"`
		Source   string          `json:"source"`
		Command  string          `json:"command"`
		Template string          `json:"template"`
		Schedule json.RawMessage `json:"schedule"`
	}
	do := func(method, path, body string) view {
		t.Helper()
		w := f.Do(method, "/api/jobs/"+job+path, body, bob)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return apitest.Decode[view](t, w)
	}
	expect := func(when, id string, code int) {
		t.Helper()
		if w := send(t, f, a.URL, a.Secret, id, `{}`, time.Now()); w.Code != code || code != http.StatusAccepted && w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s, want %d", when, w.Code, w.Body, code)
		}
	}
	v := do("POST", "/pause", "")
	if !v.Paused {
		t.Error("the copy does not show as paused")
	}
	expect("paused", "ev-1", http.StatusServiceUnavailable)
	edit := func(schedule string) view {
		t.Helper()
		return do("PUT", "", fmt.Sprintf(`{"displayName":"Sales copy","template":%q,"engine":"workflow","source":%q,"command":%q%s}`, v.Template, v.Source, v.Command, schedule))
	}
	if got := edit(`,"schedule":{"cron":"0 8 * * 1","timeZone":"UTC"}`); !got.Paused {
		t.Error("giving a paused copy a schedule resumed it")
	}
	expect("paused, then given a schedule", "ev-1", http.StatusServiceUnavailable)
	if got := edit(""); !got.Paused {
		t.Error("taking a paused copy's schedule off resumed it")
	}
	expect("paused, then its schedule taken off", "ev-1", http.StatusServiceUnavailable)
	if got := do("POST", "/resume", ""); got.Paused {
		t.Error("still paused")
	}
	expect("resumed", "ev-1", http.StatusAccepted)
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
// cannot turn it on, nor remove it once it works. A token may remove one
// that waits.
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
	if w := f.Bearer("DELETE", "/api/jobs/"+job+"/event-address", "", tok, nil); w.Code != http.StatusForbidden {
		t.Errorf("a token removes a working address: %d %s, want 403", w.Code, w.Body)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-after", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("after the refused token: %d %s", w.Code, w.Body)
	}
	if w := f.Do("DELETE", "/api/jobs/"+job+"/event-address", "", bob); w.Code != http.StatusNoContent {
		t.Fatalf("the owner removes it: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, a.URL, a.Secret, "ev-2", `{}`, time.Now()); w.Code != http.StatusNotFound {
		t.Errorf("a removed address: %d %s", w.Code, w.Body)
	}
	if w := f.Bearer("POST", "/api/jobs/"+job+"/event-address", "", tok, nil); w.Code != http.StatusOK {
		t.Fatalf("token makes another: %d %s", w.Code, w.Body)
	}
	if w := f.Bearer("DELETE", "/api/jobs/"+job+"/event-address", "", tok, nil); w.Code != http.StatusNoContent {
		t.Errorf("a token removes an address that waits: %d %s", w.Code, w.Body)
	}
}

// A new secret keeps the address, and events signed with the old one are
// taken while it lasts. No token makes one for an address that works.
func TestChangingTheSecretLosesNoEvent(t *testing.T) {
	t.Parallel()
	f, _, homes := published(t, eventsOn(60))
	job := bobsEventCopy(t, f, homes, eventSpec)
	bob := f.Session(apitest.BobID)
	old := makeAddress(t, f, job, bob)
	tok := f.NewToken(bob, `{"name":"cli","scope":"read-write"}`).Token
	if w := f.Bearer("POST", "/api/jobs/"+job+"/event-address", "", tok, nil); w.Code != http.StatusForbidden {
		t.Errorf("a token makes a working address a new secret: %d %s, want 403", w.Code, w.Body)
	}
	if w := send(t, f, old.URL, old.Secret, "ev-1", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("after the refused token: %d %s", w.Code, w.Body)
	}
	next := makeAddress(t, f, job, bob)
	if next.URL != old.URL || next.Secret == old.Secret || len(next.OldSecretsUntil) != 1 || !strings.Contains(next.Notice, "24") {
		t.Fatalf("a new secret: %+v, want the same address and until when the old one works", next)
	}
	if w := send(t, f, old.URL, old.Secret, "ev-2", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("signed with the old secret: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, next.URL, next.Secret, "ev-3", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("signed with the new secret: %d %s", w.Code, w.Body)
	}
	// Pressed again, the sender on the first secret is not cut off.
	last := makeAddress(t, f, job, bob)
	for i, s := range []string{old.Secret, next.Secret, last.Secret} {
		if w := send(t, f, old.URL, s, fmt.Sprint("ev-again-", i), `{}`, time.Now()); w.Code != http.StatusAccepted {
			t.Errorf("with two new secrets made, secret %d: %d %s", i, w.Code, w.Body)
		}
	}
	for range store.MaxOldEventSecrets - 2 {
		last = makeAddress(t, f, job, bob)
	}
	if w := f.Do("POST", "/api/jobs/"+job+"/event-address", "", bob); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "5 old secrets") {
		t.Errorf("one new secret too many: %d %s, want 409 with the reason", w.Code, w.Body)
	}
	if w := send(t, f, old.URL, old.Secret, "ev-kept", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("the first secret after that refusal: %d %s", w.Code, w.Body)
	}
	// The owner ends the old ones at once, and nobody else.
	end := "/api/jobs/" + job + "/event-address/old-secrets"
	if w := f.Bearer("DELETE", end, "", tok, nil); w.Code != http.StatusForbidden {
		t.Errorf("a token ends the old secrets: %d %s, want 403", w.Code, w.Body)
	}
	if w := f.Do("DELETE", end, "", f.Session(apitest.AliceID)); w.Code != http.StatusNotFound {
		t.Errorf("alice ends them: %d %s, want 404", w.Code, w.Body)
	}
	if w := f.Do("DELETE", end, "", bob); w.Code != http.StatusNoContent {
		t.Fatalf("the owner ends them: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, old.URL, old.Secret, "ev-leaked", `{}`, time.Now()); w.Code != http.StatusNotFound {
		t.Errorf("an ended secret: %d %s", w.Code, w.Body)
	}
	if w := send(t, f, old.URL, last.Secret, "ev-last", `{}`, time.Now()); w.Code != http.StatusAccepted {
		t.Errorf("the current secret: %d %s", w.Code, w.Body)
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
