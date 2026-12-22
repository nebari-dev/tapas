// Package lokiread is a client of the audit route: lgtm-pack's address that
// answers reads of the audit store, a Loki. Every call carries a person's own
// token as the bearer. The bearer, a filter's value, an event's field and an
// answer's body are never logged or put in an error.
package lokiread

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/audit"
)

const (
	path = "/loki/api/v1/query_range"
	// maxBody caps what one answer may be.
	maxBody = 4 << 20
	// maxEntries is the most entries Loki returns to one query: the default
	// of its max_entries_limit_per_query, which lgtm-pack leaves as it is.
	maxEntries = 5000
	// kept is how far back a read with no From goes. The audit store keeps
	// 8760h and refuses an event older than 8784h, so nothing is older.
	kept = 8784 * time.Hour
	// ahead is how far after now an event's time may be: the default of
	// Loki's creation_grace_period, for a source whose clock is fast.
	ahead = 10 * time.Minute
)

// What stops a read. ErrTimeout is the route's 504 or the call's own
// deadline. ErrUnavailable is any other failure of the route.
var (
	ErrForbidden    = errors.New("the audit route refused the person")
	ErrUnauthorized = errors.New("the audit route refused the token")
	ErrTimeout      = errors.New("the audit route did not answer in time")
	ErrUnavailable  = errors.New("the audit route failed")
)

// Client reads the audit store through the route at BaseURL. Redirects are
// never followed, so the bearer goes only to the address it was configured
// for. Window and Budget must be set.
type Client struct {
	BaseURL string
	HTTP    *http.Client  // nil means a client with the defaults of net/http
	Window  time.Duration // the most time one request to the route spans
	Budget  time.Duration // the most time one call spends
}

// Query is what to read. An empty filter matches everything. From is
// inclusive and To is not. A zero From is the oldest time kept. A zero To is 10
// minutes after now, so that an event from a fast clock is listed; a later To
// is cut to that. Before continues an earlier read.
type Query struct {
	App, Action, ActorSubject, ObjectKind, ObjectID, Result string
	From, To                                                time.Time
	Before                                                  *Cursor
	Limit                                                   int
}

// Cursor is a place in a read, newest first: every entry after At is behind
// it, and of those at At, the ones in Seen.
type Cursor struct {
	At   time.Time
	Seen []string // a short hash of the app, ID and body of each entry already listed at At
}

// Item is one stored version of an event.
type Item struct {
	audit.Event
	Body     string // the stored body: the event's ID and the hash of its fields
	Conflict bool   // another entry in this page has the same app and ID and another body
}

// Page is what one call found. It may be short or empty while Next is set.
type Page struct {
	Items      []Item
	Next       *Cursor   // nil only when From or the oldest time kept is reached
	SearchedTo time.Time // how far back this read got: every match from here on is listed
	// Asked is whether the route answered a request of this read. A range
	// with no time in it is an empty page with nothing asked, which does
	// not say that the route admits the bearer's owner.
	Asked bool
}

// Oldest is how far back a read of q goes at now: SearchedTo once it is done.
func Oldest(q Query, now time.Time) time.Time {
	from, _ := bounds(q, now)
	return from
}

// Events lists the events that match q, newest first. It asks the route for
// one Window after another until it has q.Limit items, reaches the end, or
// has spent the Budget. Running out of time is ErrTimeout only when the call
// got no further than where it began; otherwise it is a page with a Next, so
// that the next call goes on from there.
//
// An exact repeat is listed once. Two bodies of one event are both listed and
// marked. An entry that is not an event of the format is left out and counted
// in the log.
func (c *Client) Events(ctx context.Context, bearer string, q Query) (Page, error) {
	if c.Window <= 0 || c.Budget <= 0 {
		return Page{}, errors.New("lokiread: the client needs a window and a budget")
	}
	if q.Limit < 1 {
		return Page{}, errors.New("lokiread: the limit must be 1 or more")
	}
	query, err := logQL(q)
	if err != nil {
		return Page{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.Budget)
	defer cancel()

	// The read's place: every match at or after end is listed, and so are
	// those in seen, which are all at the last nanosecond before end.
	from, end := bounds(q, time.Now())
	seen := map[string]bool{}
	if q.Before != nil && q.Before.At.Before(end) {
		end = q.Before.At.Add(1)
		for _, k := range q.Before.Seen {
			seen[k] = true
		}
	}

	var page Page
	moved := false // whether this call got further than where it began
	atLeast := 0   // the least to ask for, raised when an answer holds nothing new
	skipped := 0
	defer func() {
		if skipped > 0 {
			slog.Warn("audit.read_skipped", "entries", skipped)
		}
	}()
	for from.Before(end) && len(page.Items) < q.Limit {
		start := end.Add(-c.Window)
		if start.Before(from) {
			start = from
		}
		// Loki may answer entries that share a time in any order, so the ones
		// in seen are asked for again and passed over here.
		ask := min(max(q.Limit-len(page.Items)+len(seen), atLeast), maxEntries)
		entries, err := c.query(ctx, bearer, query, start, end, ask)
		if errors.Is(err, ErrTimeout) && moved {
			break
		}
		if err != nil {
			return Page{}, err
		}
		page.Asked = true
		read, listed := 0, false
		for _, e := range entries {
			if len(page.Items) == q.Limit {
				break
			}
			read++
			if after := e.at.Add(1); after.Before(end) {
				end, seen = after, map[string]bool{}
			}
			key := e.key()
			if seen[key] {
				continue
			}
			seen[key], listed = true, true
			if ev, ok := e.event(); ok {
				page.Items = append(page.Items, Item{Event: ev, Body: e.body})
			} else {
				skipped++
			}
		}
		switch {
		case read == len(entries) && len(entries) < ask: // all there is in the window
			end, seen = start, map[string]bool{}
			moved, atLeast = true, 0
		case listed:
			moved, atLeast = true, 0
		case ask == maxEntries:
			return Page{}, fmt.Errorf("lokiread: %w: more entries share one time than it returns to a query", ErrUnavailable)
		default:
			atLeast = 2 * ask
		}
	}
	markConflicts(page.Items)
	page.SearchedTo = from
	if from.Before(end) {
		page.SearchedTo = end
		page.Next = &Cursor{At: end.Add(-1), Seen: slices.Sorted(maps.Keys(seen))}
	}
	return page, nil
}

// Admitted says whether the route admits the bearer's owner, by the cheapest
// request it forwards. A 403 is false with no error.
func (c *Client) Admitted(ctx context.Context, bearer string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Budget)
	defer cancel()
	now := time.Now()
	resp, err := c.send(ctx, bearer, everyApp, now.Add(-time.Second), now, 1)
	if errors.Is(err, ErrForbidden) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return true, nil
}

// bounds returns the range q reads, from inclusive and end not, cut to times
// that the store can hold and that Loki accepts.
func bounds(q Query, now time.Time) (from, end time.Time) {
	from, end = q.From, q.To
	if from.IsZero() {
		from = now.Add(-kept)
	} else if epoch := time.Unix(0, 0); from.Before(epoch) {
		from = epoch
	}
	if latest := now.Add(ahead); end.IsZero() || end.After(latest) {
		end = latest
	}
	// Round(0) drops the monotonic clock reading that now has.
	return from.UTC().Round(0), end.UTC().Round(0)
}

const everyApp = `{app=~".+"}`

// appName is a DNS label, the only name lgtm-pack gives an app.
var appName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// logQL returns the query for q's filters. app is the store's only stream
// label; the event's fields are structured metadata. A value that breaks the
// format's pattern is an error, so no query text can come in with one.
func logQL(q Query) (string, error) {
	// The filters in an event that is otherwise valid, so that Validate
	// checks each by its own rule. An absent filter needs a value only where
	// the format requires the field.
	or := func(v, absent string) string {
		if v == "" {
			return absent
		}
		return v
	}
	if err := (audit.Event{
		Version: audit.Version, ID: "x", Time: time.Unix(1, 0), ActorKind: "person", ViaKind: "session",
		Action: or(q.Action, "x"), Result: or(q.Result, audit.ResultAllowed), ObjectKind: or(q.ObjectKind, "x"),
		ActorSubject: q.ActorSubject, ObjectID: q.ObjectID,
	}).Validate(); err != nil {
		return "", fmt.Errorf("lokiread: bad filter: %w", err)
	}
	query := everyApp
	if q.App != "" {
		if !appName.MatchString(q.App) {
			return "", errors.New("lokiread: bad filter: app is not a DNS label")
		}
		query = "{app=" + strconv.Quote(q.App) + "}"
	}
	for _, f := range []struct{ name, value string }{
		{"audit_action", q.Action},
		{"audit_actor_subject", q.ActorSubject},
		{"audit_object_kind", q.ObjectKind},
		{"audit_object_id", q.ObjectID},
		{"audit_result", q.Result},
	} {
		if f.value != "" {
			query += " | " + f.name + "=" + strconv.Quote(f.value)
		}
	}
	return query, nil
}

// entry is one stored entry as Loki answers it.
type entry struct {
	at     time.Time
	body   string
	fields map[string]string // the stream label app and the structured metadata
}

// key is the entry's place in Cursor.Seen: 12 bytes of SHA-256 in 16
// characters, since a cursor goes into a URL. The parts are quoted, so that
// no two entries have the same text to hash.
func (e entry) key() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q", e.fields["app"], e.fields["audit_id"], e.body))
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

// event returns the entry as an event, and false when it is not one the
// format allows.
func (e entry) event() (audit.Event, bool) {
	f := e.fields
	ok := f["app"] != ""
	number := func(name string) *int64 {
		v, found := f[name]
		if !found {
			return nil
		}
		n, err := strconv.ParseInt(v, 10, 64)
		ok = ok && err == nil
		return &n
	}
	ev := audit.Event{
		ID:             f["audit_id"],
		Time:           e.at,
		App:            f["app"],
		Action:         f["audit_action"],
		Result:         f["audit_result"],
		Outcome:        f["audit_outcome"],
		Operation:      f["audit_operation"],
		Count:          number("audit_count"),
		Bytes:          number("audit_bytes"),
		ActorKind:      f["audit_actor_kind"],
		ActorComponent: f["audit_actor_component"],
		ActorSubject:   f["audit_actor_subject"],
		ViaKind:        f["audit_via_kind"],
		ViaTokenID:     f["audit_via_token_id"],
		ObjectKind:     f["audit_object_kind"],
		ObjectID:       f["audit_object_id"],
		ObjectOwner:    f["audit_object_owner_subject"],
		SourceIP:       f["audit_source_ip"],
	}
	if v := number("audit_audit_version"); v != nil {
		ev.Version = int(*v)
	}
	return ev, ok && ev.Validate() == nil
}

// markConflicts marks every item whose app and ID another item has with
// another body.
func markConflicts(items []Item) {
	type event struct{ app, id string }
	bodies := map[event]map[string]bool{}
	for _, it := range items {
		k := event{it.App, it.ID}
		if bodies[k] == nil {
			bodies[k] = map[string]bool{}
		}
		bodies[k][it.Body] = true
	}
	for i, it := range items {
		items[i].Conflict = len(bodies[event{it.App, it.ID}]) > 1
	}
}

// query returns at most limit entries of [start, end), newest first. An
// answer that is not whole is an error.
func (c *Client) query(ctx context.Context, bearer, query string, start, end time.Time, limit int) ([]entry, error) {
	resp, err := c.send(ctx, bearer, query, start, end, limit)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, failure(ctx, err)
	}
	if len(raw) > maxBody {
		return nil, fmt.Errorf("lokiread: %w: its answer is larger than %d bytes", ErrUnavailable, maxBody)
	}
	// The causes are left out on purpose: they can quote bytes of the answer.
	notEntries := fmt.Errorf("lokiread: %w: its answer is not a list of entries", ErrUnavailable)
	var answer struct {
		Data struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Stream map[string]string   `json:"stream"`
				Values [][]json.RawMessage `json:"values"` // time, line, and the labels by kind
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Data.ResultType != "streams" {
		return nil, notEntries
	}
	var out []entry
	for _, s := range answer.Data.Result {
		for _, v := range s.Values {
			var ts string
			e := entry{fields: maps.Clone(s.Stream)}
			if len(v) < 2 || json.Unmarshal(v[0], &ts) != nil || json.Unmarshal(v[1], &e.body) != nil {
				return nil, notEntries
			}
			ns, err := strconv.ParseInt(ts, 10, 64)
			if err != nil {
				return nil, notEntries
			}
			e.at = time.Unix(0, ns).UTC()
			if e.at.Before(start) || !e.at.Before(end) {
				return nil, fmt.Errorf("lokiread: %w: its answer has entries outside the time asked for", ErrUnavailable)
			}
			if len(v) > 2 {
				var labels struct {
					StructuredMetadata map[string]string `json:"structuredMetadata"`
				}
				if json.Unmarshal(v[2], &labels) == nil && e.fields != nil {
					maps.Copy(e.fields, labels.StructuredMetadata)
					// Only the stream label, which the audit collector
					// sets, says which app wrote the event.
					e.fields["app"] = s.Stream["app"]
				}
			}
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b entry) int { return b.at.Compare(a.at) })
	return out, nil
}

// send asks the route for query over [start, end) and returns a 200 answer,
// whose body the caller closes.
func (c *Client) send(ctx context.Context, bearer, query string, start, end time.Time, limit int) (*http.Response, error) {
	params := url.Values{
		"query":     {query},
		"start":     {strconv.FormatInt(start.UnixNano(), 10)},
		"end":       {strconv.FormatInt(end.UnixNano(), 10)},
		"limit":     {strconv.Itoa(limit)},
		"direction": {"backward"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.BaseURL, "/")+path+"?"+params.Encode(), nil)
	if err != nil {
		// The cause is left out on purpose: it repeats the address, which may
		// carry userinfo.
		return nil, fmt.Errorf("lokiread: %w: bad address", ErrUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	// Without it Loki makes the metadata part of the stream's labels, one
	// stream for each entry. query reads both forms.
	req.Header.Set("X-Loki-Response-Encoding-Flags", "categorize-labels")
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, failure(ctx, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	cause := ErrUnavailable
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		cause = ErrUnauthorized
	case http.StatusForbidden:
		cause = ErrForbidden
	case http.StatusGatewayTimeout:
		cause = ErrTimeout
	}
	return nil, fmt.Errorf("lokiread: %w: status %d", cause, resp.StatusCode)
}

// client returns a copy of c.HTTP (or a default one) that does not follow
// redirects; the Client's own is left as it was.
func (c *Client) client() *http.Client {
	var hc http.Client
	if c.HTTP != nil {
		hc = *c.HTTP
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &hc
}

// failure is the error of a request that got no whole answer: the caller's
// own cancellation, ErrTimeout past a deadline, or ErrUnavailable. It names
// the cause only when that is the connection's: net/http's other errors can
// repeat the address or quote the answer.
func failure(ctx context.Context, err error) error {
	var conn *net.OpError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return fmt.Errorf("lokiread: %w", context.Canceled)
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("lokiread: %w", ErrTimeout)
	case errors.As(err, &conn):
		return fmt.Errorf("lokiread: %w: %w", ErrUnavailable, conn)
	case errors.As(err, &cert):
		return fmt.Errorf("lokiread: %w: %w", ErrUnavailable, cert)
	}
	return fmt.Errorf("lokiread: %w", ErrUnavailable)
}
