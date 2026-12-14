package calendar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
)

// fakeReader answers every read with read, and counts the reads by person.
type fakeReader struct {
	conns   []connectors.Connector
	listErr error
	read    Read
	mu      sync.Mutex
	reads   map[string]int
}

func (f *fakeReader) Connectors(context.Context, connectors.Caller, string) ([]connectors.Connector, error) {
	return f.conns, f.listErr
}

func (f *fakeReader) Read(_ context.Context, c connectors.Caller, _ string, _ []byte) Read {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads == nil {
		f.reads = map[string]int{}
	}
	f.reads[c.Principal.ID]++
	return f.read
}

func (f *fakeReader) count(person string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[person]
}

type personKey struct{}

// clock is a time a test moves on.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var day = time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)

const oneMeeting = `{"events":[{"id":"standup","summary":"Standup","start":{"dateTime":"2026-12-14T09:00:00Z"},"end":{"dateTime":"2026-12-14T09:15:00Z"}}]}`

func gcal() []connectors.Connector {
	return []connectors.Connector{{Slug: "gcalendar", Name: "Google Calendar"}}
}

func newAPI(r Reader, c *clock) *API {
	return &API{
		Reader: r, PublicURL: "https://tapas.example.org/", Now: c.now,
		CallerOf: func(ctx context.Context) connectors.Caller {
			id, _ := ctx.Value(personKey{}).(string)
			return connectors.Caller{Principal: authz.Principal{ID: id}}
		},
	}
}

// get asks a for person's events of the day starting at from.
func get(a *API, person string, from time.Time) (CalendarEvents, error) {
	return a.events(context.WithValue(context.Background(), personKey{}, person), from, from.Add(24*time.Hour))
}

func status(err error) int {
	var se huma.StatusError
	if errors.As(err, &se) {
		return se.GetStatus()
	}
	return 0
}

// Each way a read ends is its own answer: a refusal by the policy is not
// told as no calendar, and a tool error or an answer that is not a listing
// is not an empty day.
func TestEachReadOutcomeHasItsOwnAnswer(t *testing.T) {
	window := []CalendarSpan{{Start: day.Add(13 * time.Hour), End: day.Add(13*time.Hour + 30*time.Minute)}}
	for _, tc := range []struct {
		name       string
		reader     *fakeReader
		state      State
		code       int
		events     int
		incomplete bool
	}{
		{name: "ok", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting)}}, state: StateOK, events: 1},
		{name: "withheld", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting), Withheld: window}}, state: StateOK, events: 1, incomplete: true},
		{name: "unasked", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting), Unasked: window}}, state: StateOK, events: 1, incomplete: true},
		{name: "another page", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(`{"events":[],"nextPageToken":"p2"}`)}}, state: StateOK, incomplete: true},
		{name: "not connected", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeNotConnected}}, state: StateNotConnected},
		{name: "denied", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeDenied}}, state: StateDenied},
		{name: "unavailable", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeUnavailable}}, state: StateOff},
		{name: "no connector", reader: &fakeReader{}, state: StateOff},
		{name: "failed", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeFailed}}, code: http.StatusBadGateway},
		{name: "tool error", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, ToolError: true, Listing: []byte(`{"events":[]}`)}}, code: http.StatusBadGateway},
		{name: "not a listing", reader: &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(`Calendar is busy`)}}, code: http.StatusBadGateway},
		{name: "connectors unreadable", reader: &fakeReader{listErr: errors.New("db down")}, code: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev, err := get(newAPI(tc.reader, &clock{t: day}), "alice", day)
			if tc.code != 0 {
				if status(err) != tc.code {
					t.Fatalf("err %v, want %d", err, tc.code)
				}
				return
			}
			if err != nil || ev.State != tc.state || len(ev.Events) != tc.events || ev.Incomplete != tc.incomplete {
				t.Fatalf("err %v, answer %+v", err, ev)
			}
			if tc.state != StateOK && ev.Message == "" {
				t.Errorf("no message for %s", tc.state)
			}
			if tc.state == StateNotConnected && ev.ConnectURL != "https://tapas.example.org/settings/connections" {
				t.Errorf("connectUrl %q", ev.ConnectURL)
			}
			if len(ev.Withheld) != len(tc.reader.read.Withheld) || len(ev.Unasked) != len(tc.reader.read.Unasked) {
				t.Errorf("withheld %v, unasked %v", ev.Withheld, ev.Unasked)
			}
		})
	}
}

func TestConnectorsOffIsNoCalendar(t *testing.T) {
	a := newAPI(nil, &clock{t: day})
	a.Reader = nil
	if ev, err := get(a, "alice", day); err != nil || ev.State != StateOff || ev.Message == "" {
		t.Fatalf("err %v, answer %+v", err, ev)
	}
}

// An answer is kept for one person's range for a minute: another person's
// read of the same range, and the same read a minute later, ask again.
func TestAnAnswerIsKeptPerPersonForAMinute(t *testing.T) {
	r := &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting)}}
	c := &clock{t: day}
	a := newAPI(r, c)
	for _, p := range []string{"alice", "alice", "bob"} {
		if _, err := get(a, p, day); err != nil {
			t.Fatal(err)
		}
	}
	if r.count("alice") != 1 || r.count("bob") != 1 {
		t.Fatalf("reads alice %d, bob %d", r.count("alice"), r.count("bob"))
	}
	c.t = day.Add(TTL - time.Second)
	_, _ = get(a, "alice", day)
	if r.count("alice") != 1 {
		t.Errorf("read again before a minute: %d", r.count("alice"))
	}
	c.t = day.Add(TTL)
	_, _ = get(a, "alice", day)
	if r.count("alice") != 2 {
		t.Errorf("not read again after a minute: %d", r.count("alice"))
	}
}

// A listing with times left unasked is not kept, so a reload asks again;
// one with windows withheld is, as asking again will not show them.
func TestOnlyACompleteOrWithheldAnswerIsKept(t *testing.T) {
	window := []CalendarSpan{{Start: day.Add(13 * time.Hour), End: day.Add(14 * time.Hour)}}
	for _, tc := range []struct {
		name  string
		read  Read
		reads int
	}{
		{"unasked", Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting), Unasked: window}, 2},
		{"withheld", Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting), Withheld: window}, 1},
		{"not connected", Read{Outcome: OutcomeNotConnected}, 2},
	} {
		r := &fakeReader{conns: gcal(), read: tc.read}
		a := newAPI(r, &clock{t: day})
		_, _ = get(a, "alice", day)
		_, _ = get(a, "alice", day)
		if r.count("alice") != tc.reads {
			t.Errorf("%s: %d reads, want %d", tc.name, r.count("alice"), tc.reads)
		}
	}
}

// Expired answers are freed, not only skipped.
func TestExpiredAnswersAreFreed(t *testing.T) {
	r := &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting)}}
	c := &clock{t: day}
	a := newAPI(r, c)
	_, _ = get(a, "alice", day)
	_, _ = get(a, "bob", day)
	c.t = day.Add(TTL)
	// alice's expired answer is dropped as it is looked up; bob's when the
	// next answer is kept.
	_, _ = get(a, "alice", day.Add(24*time.Hour))
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.entries) != 1 || len(a.order) != 1 {
		t.Errorf("%d entries, %d in order, want only the new one", len(a.entries), len(a.order))
	}
}

// One person cannot take the whole cache: past maxPerPerson ranges, their
// own oldest goes, and other people's answers stay.
func TestOnePersonKeepsAtMostMaxPerPerson(t *testing.T) {
	r := &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting)}}
	a := newAPI(r, &clock{t: day})
	_, _ = get(a, "bob", day)
	for i := range maxPerPerson + 1 {
		_, _ = get(a, "alice", day.Add(time.Duration(i)*time.Hour))
	}
	_, _ = get(a, "bob", day)
	if r.count("bob") != 1 {
		t.Errorf("bob's answer was dropped: %d reads", r.count("bob"))
	}
	_, _ = get(a, "alice", day)
	if r.count("alice") != maxPerPerson+2 {
		t.Errorf("alice's oldest range was kept: %d reads", r.count("alice"))
	}
}

// Past maxEntries answers the least recently kept goes first: a range
// read again once its answer expired moves to the back.
func TestTheLeastRecentlyKeptGoesFirst(t *testing.T) {
	r := &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting)}}
	c := &clock{t: day}
	a := newAPI(r, c)
	person := func(i int) string { return fmt.Sprintf("p%d", i) }
	_, _ = get(a, person(0), day)
	c.t = day.Add(TTL / 2)
	for i := 1; i < maxEntries; i++ {
		_, _ = get(a, person(i), day)
	}
	// person(0)'s answer expired: read again, it is now the most recent.
	c.t = day.Add(TTL)
	_, _ = get(a, person(0), day)
	// One answer too many: person(1), now the least recent, goes.
	_, _ = get(a, person(maxEntries), day)
	_, _ = get(a, person(0), day)
	_, _ = get(a, person(1), day)
	if r.count(person(0)) != 2 || r.count(person(1)) != 2 {
		t.Errorf("reads person 0: %d, person 1: %d; want 2 and 2", r.count(person(0)), r.count(person(1)))
	}
}

// A range is kept by whole seconds, so times a nanosecond apart are one.
func TestRangesAreKeptByTheSecond(t *testing.T) {
	r := &fakeReader{conns: gcal(), read: Read{Outcome: OutcomeOK, Listing: []byte(oneMeeting)}}
	a := newAPI(r, &clock{t: day})
	_, _ = get(a, "alice", day)
	_, _ = get(a, "alice", day.Add(time.Nanosecond))
	if r.count("alice") != 1 {
		t.Errorf("%d reads", r.count("alice"))
	}
}
