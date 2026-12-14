//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// calendarListing is a list_events answer of one day with one meeting.
const calendarListing = `{"summary":"alice@example.org","timeZone":"UTC","events":[
 {"id":"standup","summary":"Standup","htmlLink":"https://www.google.com/calendar/event?eid=1",
  "start":{"dateTime":"2026-12-14T09:00:00Z"},"end":{"dateTime":"2026-12-14T09:15:00Z"},
  "attendees":[{"email":"alice@example.org","self":true,"responseStatus":"accepted"}]}]}`

type calendarAnswer struct {
	State      string `json:"state"`
	Message    string `json:"message"`
	ConnectURL string `json:"connectUrl"`
	Connector  string `json:"connector"`
	Events     []struct {
		ID, Title, Start, End, RSVP, Link string
		AllDay                            bool
	} `json:"events"`
	Incomplete bool              `json:"incomplete"`
	Withheld   []json.RawMessage `json:"withheld"`
}

const dayRange = "from=2026-12-14T00:00:00Z&to=2026-12-15T00:00:00Z"

// calendarFixture is a gateway with connectors on and, when add is true, a
// Google Calendar connector over a fake that answers calendarListing to a
// person connected with bearer.
func calendarFixture(t *testing.T, bearer string, add bool) (*mcpFixture, *connectorstest.Connector) {
	t.Helper()
	fake := connectorstest.NewConnector(t, "tok-cal")
	fake.AddAnswer("list_events", calendarListing)
	f := newConnectorsFixture(t, bearer)
	if add {
		_, err := f.Connectors.Create(context.Background(), model.Actor{Person: "alice"}, registry.Input{
			CatalogID: "google-calendar", Slug: "gcalendar", Name: "Google Calendar", URL: fake.URL, Enabled: true,
			AllowedGroups: []string{"*"}, ToolModes: map[string]connectors.ToolMode{"list_events": connectors.ToolRead},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return f, fake
}

func getCalendar(t *testing.T, f *apitest.Fixture, c *http.Cookie, query string) (int, calendarAnswer) {
	t.Helper()
	w := f.Do(http.MethodGet, "/api/calendar/events?"+query, "", c)
	var a calendarAnswer
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, a
}

// Home reads the person's own calendar through the broker: the events in
// the browser's shape, one call to Google for repeated loads of the same
// range, and one audit row naming the page.
func TestCalendarEventsAreReadThroughThePersonsConnector(t *testing.T) {
	t.Parallel()
	f, fake := calendarFixture(t, "tok-cal", true)
	code, a := getCalendar(t, f.Fixture, f.alice, dayRange)
	if code != http.StatusOK || a.State != "ok" || a.Connector != "Google Calendar" || a.Incomplete {
		t.Fatalf("%d %+v", code, a)
	}
	if len(a.Events) != 1 || a.Events[0].Title != "Standup" || a.Events[0].RSVP != "going" || a.Events[0].Start != "2026-12-14T09:00:00Z" ||
		a.Events[0].Link != "https://www.google.com/calendar/event?eid=1" || a.Events[0].AllDay {
		t.Errorf("events %+v", a.Events)
	}
	calls := fake.Calls()
	if len(calls) != 1 || calls[0].Tool != "list_events" || calls[0].Bearer != "tok-cal" {
		t.Fatalf("calls %+v", calls)
	}
	var args struct{ StartTime, EndTime string }
	_ = json.Unmarshal(calls[0].Arguments, &args)
	if args.StartTime != "2026-12-14T00:00:00Z" || args.EndTime != "2026-12-15T00:00:00Z" {
		t.Errorf("arguments %s", calls[0].Arguments)
	}
	// Home loaded again soon after: the answer is kept.
	if code, again := getCalendar(t, f.Fixture, f.alice, dayRange); code != http.StatusOK || len(again.Events) != 1 || len(fake.Calls()) != 1 {
		t.Errorf("again: %d %+v, calls %d", code, again, len(fake.Calls()))
	}
	rows, err := f.Db.Audit().List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var calendarRows int
	for _, r := range rows {
		if r.Action == "connector.call" && r.ObjectName == "gcalendar" {
			calendarRows++
			if !strings.Contains(string(r.Detail), `"client":"tapas-page"`) || !strings.Contains(string(r.Detail), `"outcome":"ok"`) {
				t.Errorf("row detail %s", r.Detail)
			}
		}
	}
	if calendarRows != 1 {
		t.Errorf("%d audit rows for the calendar, want 1", calendarRows)
	}
}

func TestCalendarEventsSayWhenNoCalendarIsThere(t *testing.T) {
	t.Parallel()
	f, _ := calendarFixture(t, "tok-cal", false)
	if code, a := getCalendar(t, f.Fixture, f.alice, dayRange); code != http.StatusOK || a.State != "off" || a.Message == "" || len(a.Events) != 0 {
		t.Fatalf("%d %+v", code, a)
	}
}

func TestCalendarEventsSayWhereToConnect(t *testing.T) {
	t.Parallel()
	f, fake := calendarFixture(t, "", true)
	code, a := getCalendar(t, f.Fixture, f.alice, dayRange)
	if code != http.StatusOK || a.State != "not_connected" || !strings.HasSuffix(a.ConnectURL, "/settings/connections") || len(fake.Calls()) != 0 {
		t.Fatalf("%d %+v", code, a)
	}
}

// An agent reads the calendar through /mcp; this route is the browser's.
func TestCalendarEventsRefuseATokenAndABadRange(t *testing.T) {
	t.Parallel()
	f, fake := calendarFixture(t, "tok-cal", true)
	tok := f.NewToken(f.alice, `{"name":"agent","scope":"read"}`).Token
	w := f.DoWith(http.MethodGet, "/api/calendar/events?"+dayRange, "", nil, map[string]string{"Authorization": "Bearer " + tok})
	if w.Code != http.StatusForbidden {
		t.Errorf("token: %d %s", w.Code, w.Body)
	}
	day := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	q := func(from, to time.Time) string {
		return "from=" + url.QueryEscape(from.Format(time.RFC3339)) + "&to=" + url.QueryEscape(to.Format(time.RFC3339))
	}
	for _, bad := range []string{q(day, day), q(day, day.Add(-time.Hour)), q(day, day.Add(8*24*time.Hour)), "from=today&to=tomorrow", ""} {
		if code, _ := getCalendar(t, f.Fixture, f.alice, bad); code < 400 || code >= 500 {
			t.Errorf("%q: %d", bad, code)
		}
	}
	if len(fake.Calls()) != 0 {
		t.Errorf("calls %+v", fake.Calls())
	}
}
