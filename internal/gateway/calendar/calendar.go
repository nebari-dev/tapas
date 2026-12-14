// Package calendar serves the signed-in person's Google Calendar events to
// the browser, for Home (nebari-dev/tapas#296). It reads through the
// person's own google-calendar connector, by the connector broker's page
// read, so the connector policy, the audit row and the narrowing around
// restricted events apply as they do to an agent's list_events call.
package calendar

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

const eventsRoute = "/api/calendar/events"

// CatalogID is the catalogue entry the events are read from, and ListTool
// the tool.
const (
	CatalogID = "google-calendar"
	ListTool  = "list_events"
)

// MaxSpan is the longest range one request may name: Google's own default
// span for list_events, and what one narrowing is sized for.
const MaxSpan = 7 * 24 * time.Hour

// TTL is how long an answer is kept for the same person and range, so
// Home loaded again soon after does not call Google again. A change in
// Google Calendar, or a connection made or dropped in Tapas, shows after
// at most this long.
const TTL = time.Minute

// maxEntries bounds the answers kept, and maxPerPerson one person's, so
// one person reading many ranges cannot take the room of others. The least
// recently kept go first.
const (
	maxEntries   = 1024
	maxPerPerson = 16
)

// Outcome is how a read ended; the same words as the broker's.
type Outcome string

const (
	OutcomeOK           Outcome = "ok"
	OutcomeNotConnected Outcome = "not_connected"
	OutcomeDenied       Outcome = "denied"
	OutcomeUnavailable  Outcome = "unavailable"
	OutcomeFailed       Outcome = "failed"
)

// CalendarSpan is a part of the range asked for, [Start, End).
type CalendarSpan struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Read is what one read of a connector's list_events answered: the
// listing as the connector gave it (structured content, else its first
// text), whether the connector answered a tool error, and the spans left
// out of a narrowed listing.
type Read struct {
	Outcome           Outcome
	Listing           []byte
	ToolError         bool
	Withheld, Unasked []CalendarSpan
}

// Reader reads connectors for a page: the broker in production.
type Reader interface {
	// Connectors are the enabled connectors of catalogID the person may
	// use, by short name.
	Connectors(ctx context.Context, caller connectors.Caller, catalogID string) ([]connectors.Connector, error)
	// Read calls the read tool name (slug__tool) with args as caller.
	Read(ctx context.Context, caller connectors.Caller, name string, args []byte) Read
}

// API is the calendar route. A nil Reader means connectors are off: the
// route answers state off.
type API struct {
	Reader Reader
	// CallerOf is who the browser request in ctx calls connectors as.
	CallerOf  func(context.Context) connectors.Caller
	PublicURL string
	Now       func() time.Time

	mu      sync.Mutex
	entries map[key]entry
	order   []key
}

// State is how the events answer stands.
type State string

const (
	// StateOK: the events are the person's calendar for the range.
	StateOK State = "ok"
	// StateOff: there is no calendar to read: connectors are off, no
	// Google Calendar connector is there for the person, or its
	// list_events is not a read tool.
	StateOff State = "off"
	// StateNotConnected: the person has not connected Google Calendar, or
	// must connect it again.
	StateNotConnected State = "not_connected"
	// StateDenied: the connector policy does not let Home read it.
	StateDenied State = "denied"
)

// CalendarEvents is the answer.
type CalendarEvents struct {
	State      State           `json:"state" enum:"ok,off,not_connected,denied" doc:"ok: events holds the range. off: there is no calendar to read. not_connected: connect Google Calendar at connectUrl. denied: the connector policy does not let Home read it"`
	Message    string          `json:"message,omitempty" doc:"Why, for any state but ok"`
	ConnectURL string          `json:"connectUrl,omitempty" doc:"The page to connect it at, with not_connected"`
	Connector  string          `json:"connector,omitempty" doc:"The connector's name, once one was found"`
	Events     []CalendarEvent `json:"events" doc:"The range's events by start: each day's all-day events first, then its timed ones by time. Cancelled ones are left out; empty for any state but ok"`
	// Incomplete is true when some of the range was left out.
	Incomplete bool           `json:"incomplete" doc:"true when withheld or unasked is not empty, or the calendar had more events than one answer holds"`
	Withheld   []CalendarSpan `json:"withheld" doc:"Times a Google Workspace policy restricts; asking again will not show them"`
	Unasked    []CalendarSpan `json:"unasked" doc:"Times not read this time, as Google limited the calls; asking again may show them"`
}

type eventsInput struct {
	From time.Time `query:"from" required:"true" doc:"Start of the range, RFC 3339"`
	To   time.Time `query:"to" required:"true" doc:"End of the range, RFC 3339; after from, and at most 7 days after it"`
}

// Register adds the calendar route.
func (a *API) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listCalendarEvents", Method: http.MethodGet, Path: eventsRoute,
		Summary: "Your Google Calendar events for a range (browser session only)",
		Description: "Read through your own Google Calendar connector, as an agent's list_events call is: the connector " +
			"policy is asked and the read is audited. A person with no calendar connected, or with connectors off, gets " +
			"200 with a state saying so. An answer is kept for a minute for the same range. Any API token gets 403: an " +
			"agent reads the calendar through /mcp. 502 when Google Calendar fails.",
		Tags:     []string{"calendar"},
		Security: authn.SessionOnly,
		Errors:   []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusBadGateway},
	}, func(ctx context.Context, in *eventsInput) (*struct{ Body CalendarEvents }, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCalendarSessionOnly))
		}
		if !in.To.After(in.From) || in.To.Sub(in.From) > MaxSpan {
			return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgCalendarRange))
		}
		ev, err := a.events(ctx, in.From, in.To)
		if err != nil {
			return nil, err
		}
		return &struct{ Body CalendarEvents }{Body: ev}, nil
	})
}

// events answers the person's events from from to to: kept from an
// earlier read of the same range, else read now.
func (a *API) events(ctx context.Context, from, to time.Time) (CalendarEvents, error) {
	if a.Reader == nil {
		return off(reasons.Msg(reasons.MsgCalendarOff)), nil
	}
	caller := a.CallerOf(ctx)
	k := key{person: caller.Principal.ID, from: from.Unix(), to: to.Unix()}
	if ev, ok := a.kept(k); ok {
		return ev, nil
	}
	ev, err := a.read(ctx, caller, from, to)
	// Times left unasked may show on the next read, so that answer is not
	// kept; withheld ones will not, so it is.
	if err == nil && ev.State == StateOK && len(ev.Unasked) == 0 {
		a.keep(k, ev)
	}
	return ev, err
}

// read asks each Google Calendar connector the person may use, by short
// name, until one is connected: its answer is theirs.
func (a *API) read(ctx context.Context, caller connectors.Caller, from, to time.Time) (CalendarEvents, error) {
	conns, err := a.Reader.Connectors(ctx, caller, CatalogID)
	if err != nil {
		slog.Error("list the calendar connectors", "person", caller.Principal.ID, "err", err)
		return CalendarEvents{}, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgCalendarFailed))
	}
	if len(conns) == 0 {
		return off(reasons.Msg(reasons.MsgCalendarNone)), nil
	}
	args := listArgs(from, to)
	for _, conn := range conns {
		r := a.Reader.Read(ctx, caller, conn.Slug+connectors.ToolSeparator+ListTool, args)
		switch r.Outcome {
		case OutcomeNotConnected:
			continue
		case OutcomeDenied:
			ev := off(reasons.Msg(reasons.MsgCalendarDenied, conn.Name))
			ev.State, ev.Connector = StateDenied, conn.Name
			return ev, nil
		case OutcomeUnavailable:
			ev := off(reasons.Msg(reasons.MsgCalendarNone))
			ev.Connector = conn.Name
			return ev, nil
		case OutcomeOK:
			if !r.ToolError {
				return answered(conn, r)
			}
		}
		slog.Warn("a calendar read failed", "connector", conn.Slug, "outcome", r.Outcome, "toolError", r.ToolError)
		return CalendarEvents{}, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgCalendarFailed))
	}
	ev := off(reasons.Msg(reasons.MsgCalendarNotConnected, conns[0].Name))
	ev.State, ev.Connector = StateNotConnected, conns[0].Name
	ev.ConnectURL = strings.TrimRight(a.PublicURL, "/") + connectionsPath
	return ev, nil
}

// connectionsPath is the page of the UI people connect accounts at.
const connectionsPath = "/settings/connections"

// listArgs are list_events' arguments for the range: Google's largest
// page, so a day rarely has a second.
func listArgs(from, to time.Time) []byte {
	return []byte(`{"startTime":"` + from.Format(time.RFC3339) + `","endTime":"` + to.Format(time.RFC3339) + `","pageSize":250}`)
}

// answered is the events of conn's listing r.
func answered(conn connectors.Connector, r Read) (CalendarEvents, error) {
	evs, more, ok := eventsOf(r.Listing)
	if !ok {
		slog.Warn("a calendar listing could not be read", "connector", conn.Slug)
		return CalendarEvents{}, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgCalendarFailed))
	}
	ev := CalendarEvents{State: StateOK, Connector: conn.Name, Events: evs, Withheld: spansOf(r.Withheld), Unasked: spansOf(r.Unasked)}
	ev.Incomplete = more || len(ev.Withheld) > 0 || len(ev.Unasked) > 0
	return ev, nil
}

func spansOf(s []CalendarSpan) []CalendarSpan {
	if s == nil {
		return []CalendarSpan{}
	}
	return s
}

// off is an answer of state off saying msg.
func off(msg string) CalendarEvents {
	return CalendarEvents{State: StateOff, Message: msg, Events: []CalendarEvent{}, Withheld: []CalendarSpan{}, Unasked: []CalendarSpan{}}
}

// key is one person's range, to the second.
type key struct {
	person   string
	from, to int64
}

type entry struct {
	ev CalendarEvents
	at time.Time
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// kept is k's answer when it was kept less than TTL ago; an expired one is
// dropped.
func (a *API) kept(k key) (CalendarEvents, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.entries[k]
	if !ok {
		return CalendarEvents{}, false
	}
	if a.now().Sub(e.at) >= TTL {
		a.drop(k)
		return CalendarEvents{}, false
	}
	return e.ev, true
}

// keep stores ev as k's answer, the most recently kept. Expired answers
// are dropped first; then, past maxPerPerson answers of k's person or
// maxEntries in all, the least recently kept.
func (a *API) keep(k key, ev CalendarEvents) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.entries == nil {
		a.entries = map[key]entry{}
	}
	now := a.now()
	for _, old := range slices.Clone(a.order) {
		if now.Sub(a.entries[old].at) >= TTL {
			a.drop(old)
		}
	}
	a.drop(k)
	a.entries[k] = entry{ev: ev, at: now}
	a.order = append(a.order, k)
	theirs := 0
	for i := len(a.order) - 1; i >= 0; i-- {
		if a.order[i].person != k.person {
			continue
		}
		if theirs++; theirs > maxPerPerson {
			a.drop(a.order[i])
		}
	}
	for len(a.order) > maxEntries {
		a.drop(a.order[0])
	}
}

// drop forgets k's answer, if any.
func (a *API) drop(k key) {
	if _, ok := a.entries[k]; !ok {
		return
	}
	delete(a.entries, k)
	a.order = slices.DeleteFunc(a.order, func(o key) bool { return o == k })
}
