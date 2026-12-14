package broker_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/reasons"
)

const layout = "2006-01-02T15:04:05"

// event is one event of the fake calendar; restricted ones fail any
// listing whose range they overlap, as Google's server does.
type event struct {
	id         string
	start, end string
	restricted bool
}

// calendar is a forwarder that answers list_events from its events.
type calendar struct {
	events []event
	// toolError, when set, is the text every call fails with.
	toolError string
	// instead, when set, answers call number n (from 1) when it returns
	// true: a rate limit or another failure in the middle of a narrowing.
	instead func(n int) (*sdk.CallToolResult, error, bool)
	mu      sync.Mutex
	calls   []map[string]any
}

func (c *calendar) ListTools(context.Context, client.Target, string) ([]*sdk.Tool, error) {
	return []*sdk.Tool{{Name: "list_events", InputSchema: map[string]any{"type": "object"}}}, nil
}

func (c *calendar) CallTool(_ context.Context, _ client.Target, _, _ string, args json.RawMessage) (*sdk.CallToolResult, error) {
	var a map[string]any
	_ = json.Unmarshal(args, &a)
	c.mu.Lock()
	c.calls = append(c.calls, a)
	n := len(c.calls)
	c.mu.Unlock()
	if c.instead != nil {
		if res, err, ok := c.instead(n); ok {
			return res, err
		}
	}
	if c.toolError != "" {
		return failure(c.toolError), nil
	}
	start, _ := a["startTime"].(string)
	end, _ := a["endTime"].(string)
	// As Google's server: no start is now (here, any time), no end a week
	// after the start.
	from, _ := time.Parse(layout, start)
	to := from.Add(7 * 24 * time.Hour)
	if end != "" {
		to, _ = time.Parse(layout, end)
	}
	if start == "" {
		to = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	evs := []map[string]any{}
	for _, e := range c.events {
		s, _ := time.Parse(layout, e.start)
		f, _ := time.Parse(layout, e.end)
		if !s.Before(to) || !f.After(from) {
			continue
		}
		if e.restricted {
			return failure("Request contains an event restricted by DLP or grounding policies."), nil
		}
		evs = append(evs, map[string]any{"id": e.id, "start": map[string]string{"dateTime": e.start}})
	}
	body := map[string]any{"summary": "alice@example.org", "timeZone": "America/New_York", "events": evs}
	b, _ := json.Marshal(body)
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}, StructuredContent: body}, nil
}

func failure(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

func (c *calendar) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// calendarFixture is a broker with a Google Calendar connector over cal.
func calendarFixture(t *testing.T, cal *calendar) *fixture {
	t.Helper()
	return calendarFixtureWith(t, cal, options{})
}

// calendarFixtureWith is calendarFixture with o's other options.
func calendarFixtureWith(t *testing.T, cal *calendar, o options) *fixture {
	t.Helper()
	o.forwarder = cal
	f := newFixture(t, o)
	_, err := f.reg.Create(ctx, admin, registry.Input{
		CatalogID: "google-calendar", Slug: "gcalendar", Name: "Google Calendar", URL: f.fake.URL, Enabled: true,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"list_events": connectors.ToolRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// listed is the event ids of res's first text, and its other texts.
func listed(t *testing.T, res *sdk.CallToolResult) ([]string, []string) {
	t.Helper()
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("result %+v", res)
	}
	var body struct {
		Events []struct {
			ID string `json:"id"`
		} `json:"events"`
		NextPageToken *string `json:"nextPageToken"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &body); err != nil {
		t.Fatal(err)
	}
	if body.NextPageToken != nil {
		t.Errorf("a merged listing keeps a page token")
	}
	var ids, notes []string
	for _, e := range body.Events {
		ids = append(ids, e.ID)
	}
	for _, c := range res.Content[1:] {
		notes = append(notes, c.(*sdk.TextContent).Text)
	}
	return ids, notes
}

func TestARestrictedEventIsLeftOutAndTheRestListed(t *testing.T) {
	cal := &calendar{events: []event{
		{id: "standup", start: "2026-12-08T08:30:00", end: "2026-12-08T09:00:00"},
		{id: "external", start: "2026-12-08T09:00:00", end: "2026-12-08T09:30:00", restricted: true},
		// Crosses the first split at noon, so both halves list it.
		{id: "lunch", start: "2026-12-08T11:30:00", end: "2026-12-08T12:30:00"},
		{id: "review", start: "2026-12-08T15:00:00", end: "2026-12-08T16:00:00"},
	}}
	f := calendarFixture(t, cal)
	res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-08T00:00:00","endTime":"2026-12-09T00:00:00","pageSize":10}`)
	ids, notes := listed(t, res)
	if strings.Join(ids, ",") != "standup,lunch,review" {
		t.Errorf("events %v, want standup, lunch and review once each, in order", ids)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "incomplete") {
		t.Fatalf("notes %q", notes)
	}
	// The withheld window holds 09:00 to 09:30 and is no longer than an
	// hour: the event was isolated, not the whole morning.
	at := strings.Index(notes[0], "2026-12-08T0")
	if at < 0 {
		t.Fatalf("note names no window: %q", notes[0])
	}
	from, err1 := time.Parse(layout, notes[0][at:at+19])
	to, err2 := time.Parse(layout, notes[0][at+23:at+42])
	if err1 != nil || err2 != nil || from.After(mustTime("2026-12-08T09:00:00")) || to.Before(mustTime("2026-12-08T09:30:00")) || to.Sub(from) > time.Hour {
		t.Errorf("withheld window %s to %s, from note %q", from, to, notes[0])
	}
	if n := cal.count(); n > 32 {
		t.Errorf("%d calls to the connector, cap is 32", n)
	}
	for _, a := range cal.calls[1:] {
		if a["pageSize"] != float64(250) {
			t.Errorf("a narrowed call asked for page size %v", a["pageSize"])
		}
	}
	rows := callRows(t, f.db)
	if len(rows) != 1 || !strings.Contains(string(rows[0].Detail), `"outcome":"ok"`) || !strings.Contains(string(rows[0].Detail), `"upstreamCalls":`) {
		t.Errorf("audit rows %v", rows)
	}
}

// daily is a calendar of days days from December 1, each with a restricted
// event at 09:00 and a readable one, y<day>, at 14:00.
func daily(days int) *calendar {
	cal := &calendar{}
	for d := 0; d < days; d++ {
		day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).AddDate(0, 0, d)
		cal.events = append(cal.events,
			event{id: "x" + day.Format("0102"), start: day.Format(layout), end: day.Add(30 * time.Minute).Format(layout), restricted: true},
			event{id: "y" + day.Format("0102"), start: day.Add(5 * time.Hour).Format(layout), end: day.Add(6 * time.Hour).Format(layout)})
	}
	return cal
}

// noteOf is the one note of notes that is the message code, without its
// windows; "" when there is none.
func noteOf(notes []string, code reasons.MessageCode) string {
	head, _, _ := strings.Cut(reasons.Msg(code, "\x00"), "\x00")
	for _, n := range notes {
		if strings.HasPrefix(n, head) {
			return n
		}
	}
	return ""
}

// A week with a restricted event every day is the case of
// nebari-dev/tapas#181: every other event is listed, and only the short
// windows around the restricted ones are left out.
func TestAWeekWithARestrictedEventEveryDayIsListedInFull(t *testing.T) {
	cal := daily(7)
	f := calendarFixture(t, cal)
	res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-01T00:00:00"}`)
	ids, notes := listed(t, res)
	if strings.Join(ids, ",") != "y1201,y1202,y1203,y1204,y1205,y1206,y1207" {
		t.Errorf("events %v, want every day's readable event", ids)
	}
	if len(notes) != 1 || noteOf(notes, reasons.MsgConnectorEventsWithheld) == "" {
		t.Fatalf("notes %q, want only the restricted windows", notes)
	}
	if got := strings.Count(notes[0], " to "); got != 7 {
		t.Errorf("%d windows withheld, want one a day: %q", got, notes[0])
	}
	if n := cal.count(); n > 168 {
		t.Errorf("%d calls to the connector, cap for a week is 168", n)
	}
}

func TestNarrowingStopsAtTheCallCap(t *testing.T) {
	cal := daily(30)
	f := calendarFixture(t, cal)
	res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-01T00:00:00","endTime":"2026-12-31T00:00:00"}`)
	ids, notes := listed(t, res)
	if n := cal.count(); n > 168 {
		t.Errorf("%d calls to the connector, cap is 168", n)
	}
	if len(ids) == 0 {
		t.Errorf("no events listed")
	}
	if n := noteOf(notes, reasons.MsgConnectorEventsNotAsked); !strings.Contains(n, "2026-12-") {
		t.Errorf("notes %q, want the windows not asked for", notes)
	}
}

// A connector that limits a window is asked for it again after the wait
// it named, and the listing is whole.
func TestALimitedWindowIsAskedAgain(t *testing.T) {
	for name, limit := range map[string]func() (*sdk.CallToolResult, error){
		"HTTP 429": func() (*sdk.CallToolResult, error) {
			return nil, &client.RateLimitedError{RetryAfter: time.Millisecond}
		},
		"tool error": func() (*sdk.CallToolResult, error) { return failure("Rate Limit Exceeded"), nil },
	} {
		t.Run(name, func(t *testing.T) {
			cal := daily(1)
			cal.instead = func(n int) (*sdk.CallToolResult, error, bool) {
				res, err := limit()
				return res, err, n == 3
			}
			f := calendarFixture(t, cal)
			res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-01T00:00:00","endTime":"2026-12-02T00:00:00"}`)
			ids, notes := listed(t, res)
			if strings.Join(ids, ",") != "y1201" || len(notes) != 1 || noteOf(notes, reasons.MsgConnectorEventsNotAsked) != "" {
				t.Errorf("events %v, notes %q", ids, notes)
			}
		})
	}
}

// A connector that keeps limiting, or fails some other way, in the middle
// of a narrowing does not lose the windows already read: they are listed,
// the rest are named as not asked for, and the connector is left alone.
func TestAFailureMidNarrowingKeepsWhatWasRead(t *testing.T) {
	for name, fail := range map[string]func() (*sdk.CallToolResult, error){
		"limited": func() (*sdk.CallToolResult, error) {
			return nil, &client.RateLimitedError{RetryAfter: time.Millisecond}
		},
		"unreachable": func() (*sdk.CallToolResult, error) { return nil, client.ErrUpstream },
		"tool error":  func() (*sdk.CallToolResult, error) { return failure("backend error"), nil },
	} {
		t.Run(name, func(t *testing.T) {
			// The afternoon half is read in the first level; every call
			// from the fourth on fails.
			cal := daily(1)
			cal.instead = func(n int) (*sdk.CallToolResult, error, bool) {
				res, err := fail()
				return res, err, n >= 4
			}
			f := calendarFixture(t, cal)
			res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-01T00:00:00","endTime":"2026-12-02T00:00:00"}`)
			ids, notes := listed(t, res)
			if strings.Join(ids, ",") != "y1201" {
				t.Errorf("events %v, want the afternoon's", ids)
			}
			if n := noteOf(notes, reasons.MsgConnectorEventsNotAsked); !strings.Contains(n, "2026-12-01T00:00:00 to 2026-12-01T12:00:00") {
				t.Errorf("notes %q, want the morning not asked for", notes)
			}
			if n := cal.count(); n > 8 {
				t.Errorf("%d calls to a connector that stopped answering", n)
			}
		})
	}
}

// When no window was read, the failure is the answer, as for any call.
func TestAFailureBeforeAnyWindowIsReadIsTheAnswer(t *testing.T) {
	cal := daily(1)
	cal.instead = func(n int) (*sdk.CallToolResult, error, bool) { return failure("backend error"), nil, n >= 2 }
	f := calendarFixture(t, cal)
	res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-01T00:00:00","endTime":"2026-12-02T00:00:00"}`)
	if !res.IsError || text(t, res) != "backend error" {
		t.Errorf("result %+v", res)
	}
}

// sessions is a calendar that can hold a session, and counts them.
type sessions struct {
	*calendar
	opened, inSession int
}

func (s *sessions) CallTools(ctx context.Context, t client.Target, bearer, name string, do func(client.CallFunc) error) error {
	s.opened++
	return do(func(ctx context.Context, args json.RawMessage) (*sdk.CallToolResult, error) {
		s.mu.Lock()
		s.inSession++
		s.mu.Unlock()
		return s.calendar.CallTool(ctx, t, bearer, name, args)
	})
}

// Every window of a narrowing is asked on one session.
func TestANarrowingAsksOnOneSession(t *testing.T) {
	cal := &sessions{calendar: daily(1)}
	f := newFixture(t, options{forwarder: cal})
	_, err := f.reg.Create(ctx, admin, registry.Input{
		CatalogID: "google-calendar", Slug: "gcalendar", Name: "Google Calendar", URL: f.fake.URL, Enabled: true,
		AllowedGroups: []string{"sales"}, ToolModes: map[string]connectors.ToolMode{"list_events": connectors.ToolRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-01T00:00:00","endTime":"2026-12-02T00:00:00"}`)
	if ids, _ := listed(t, res); strings.Join(ids, ",") != "y1201" {
		t.Errorf("events %v", ids)
	}
	if cal.opened != 1 || cal.inSession != cal.count()-1 {
		t.Errorf("%d sessions for %d of %d calls, want one for all but the first", cal.opened, cal.inSession, cal.count())
	}
}

func TestARangeThatCannotBeSplitSaysHowToAsk(t *testing.T) {
	for _, args := range []string{`{}`, `{"startTime":"2026-12-08T00:00:00","pageToken":"p2"}`} {
		cal := &calendar{events: []event{{id: "external", start: "2026-12-08T09:00:00", end: "2026-12-08T09:30:00", restricted: true}}}
		f := calendarFixture(t, cal)
		res := call(t, f, alice(), "gcalendar__list_events", args)
		if !res.IsError || len(res.Content) != 2 || res.Content[1].(*sdk.TextContent).Text != reasons.Msg(reasons.MsgConnectorRangeNotNarrowed) {
			t.Errorf("%s: result %+v", args, res)
		}
		if n := cal.count(); n != 1 {
			t.Errorf("%s: %d calls, want 1", args, n)
		}
	}
}

func TestOtherToolErrorsAreNotNarrowed(t *testing.T) {
	cal := &calendar{toolError: "calendar not found"}
	f := calendarFixture(t, cal)
	res := call(t, f, alice(), "gcalendar__list_events", `{"startTime":"2026-12-08T00:00:00"}`)
	if !res.IsError || text(t, res) != "calendar not found" || cal.count() != 1 {
		t.Errorf("result %+v after %d calls", res, cal.count())
	}
}

func mustTime(s string) time.Time {
	t, err := time.Parse(layout, s)
	if err != nil {
		panic(err)
	}
	return t
}
