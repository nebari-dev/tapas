package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Google's Calendar MCP server fails a whole list_events call when one event
// in its range is restricted by a Workspace DLP or AI-access rule
// (nebari-dev/tapas#151). Tapas cannot drop one event from the server's
// answer, so it asks again for halves of the range, and halves of the halves
// that still fail, until each restricted event sits in a short window. The
// events of every other window are answered together, and notes name the
// windows left out: the ones that stayed restricted, and the ones never
// asked for because the calls ran out or the connector stopped answering
// (nebari-dev/tapas#181).

// rangedTool is a connector tool whose calls name a time range that can be
// split.
type rangedTool struct {
	catalogID, tool string
}

// rangedTools are the tools narrowed. Google's search_events has no range
// and get_event names one event, so neither can be.
var rangedTools = []rangedTool{{catalogID: "google-calendar", tool: "list_events"}}

// restrictedText is how Google's server says a policy restricts an event in
// the range.
const restrictedText = "restricted by dlp or grounding policies"

// rateLimitTexts are how a tool error says the connector wants fewer
// requests, lower case: Google's APIs answer one of these.
var rateLimitTexts = []string{"rate limit", "quota", "resource_exhausted", "too many requests"}

// Bounds of one narrowing. One agent call makes callsPerDay calls to the
// connector for each day of its range (a part of a day counts as one), at
// least minNarrowCalls and at most maxNarrowCalls, the first included:
// isolating one restricted event in a day takes about 13 calls, one on each
// day of a week about 115, and the most is a week's worth. A window is not
// split below minWindow; narrowParallel windows are asked at once, until
// the connector limits one. A limited window is asked again after the wait
// the connector named, else narrowBackoff doubled each time, never more
// than maxNarrowWait, and narrowRetries times in a row at most.
const (
	callsPerDay    = 24
	minNarrowCalls = 32
	maxNarrowCalls = 168
	minWindow      = 30 * time.Minute
	narrowParallel = 4
	narrowRetries  = 3
	narrowBackoff  = 500 * time.Millisecond
	maxNarrowWait  = 10 * time.Second
	// listPageSize is the page size of a narrowed call, Google's largest,
	// so a window rarely has a second page; one that does is split again.
	listPageSize = 250
	// defaultSpan is Google's range when a call gives no endTime.
	defaultSpan = 7 * 24 * time.Hour
)

// timeLayouts are the forms startTime and endTime are read in. A time is
// written back in the form it came in, so one given without an offset
// stays in the person's own time zone, as the server reads it.
var timeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", dateOnly}

const dateOnly = "2006-01-02"

// window is a part of the range asked for, [start, end).
type window struct{ start, end time.Time }

// narrowable reports whether c is a call narrowing applies to.
func narrowable(c *call) bool {
	return (c.phase == phaseCall || c.phase == phasePage) && slices.Contains(rangedTools, rangedTool{c.conn.CatalogID, c.tool})
}

// restricted reports whether res is the server's policy refusal.
func restricted(res *sdk.CallToolResult) bool {
	if res == nil || !res.IsError {
		return false
	}
	for _, ct := range res.Content {
		if t, ok := ct.(*sdk.TextContent); ok && strings.Contains(strings.ToLower(t.Text), restrictedText) {
			return true
		}
	}
	return false
}

// narrowed answers c, whose first call came back restricted (first), by
// asking for parts of its range. A call without a startTime, or with a
// pageToken (which names a page of the whole range), cannot be narrowed:
// first is answered with a note saying how to ask instead.
func (b *Broker) narrowed(ctx context.Context, c *call, first *sdk.CallToolResult) *sdk.CallToolResult {
	n, ok := newNarrowing(c.args)
	if !ok {
		out := *first
		out.Content = append(slices.Clone(first.Content), &sdk.TextContent{Text: reasons.Msg(reasons.MsgConnectorRangeNotNarrowed)})
		return &out
	}
	// One session for every window where the forwarder can hold one: a
	// session per window is several requests each, which is what gets a
	// narrowing rate limited.
	var res *sdk.CallToolResult
	err := client.Calls(ctx, b.c.Forwarder, client.Target{URL: c.conn.URL, Header: c.used.Header}, c.bearer, c.tool, func(call client.CallFunc) error {
		n.call = call
		var err error
		res, err = n.run(ctx)
		return err
	})
	c.upstreamCalls = n.calls
	c.withheld, c.unasked = n.withheld, n.unasked
	if n.stopped != "" {
		slog.Warn("a calendar listing was not asked for in full", "connector", c.conn.Slug, "why", n.stopped, "calls", n.calls)
	}
	if err != nil {
		return b.failed(c, err)
	}
	if res.IsError {
		c.outcome = outcomeToolError
		return res
	}
	c.outcome = outcomeOK
	return res
}

// narrowing is one split of a call's range.
type narrowing struct {
	args       map[string]json.RawMessage
	start, end time.Time
	// startLayout and endLayout are the forms the times came in.
	startLayout, endLayout string
	desc                   bool
	call                   func(context.Context, json.RawMessage) (*sdk.CallToolResult, error)
	// calls counts the calls to the connector, the first one included, and
	// budget is the most there may be.
	calls, budget int
	// parallel is how many windows are asked at once.
	parallel int
	// stopped says, for the log, why windows were left unasked: "" when
	// none were.
	stopped string
	// withheld and unasked are the windows left out, joined, once run has
	// merged the answer.
	withheld, unasked []Window
}

// newNarrowing reads the range of args; false when it cannot be split.
func newNarrowing(args json.RawMessage) (*narrowing, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(args, &obj) != nil {
		return nil, false
	}
	if _, paged := obj["pageToken"]; paged {
		return nil, false
	}
	n := &narrowing{args: obj, calls: 1, parallel: narrowParallel}
	var ok bool
	if n.start, n.startLayout, ok = timeArg(obj, "startTime"); !ok {
		return nil, false
	}
	if _, given := obj["endTime"]; given {
		if n.end, n.endLayout, ok = timeArg(obj, "endTime"); !ok {
			return nil, false
		}
	} else {
		n.end, n.endLayout = n.start.Add(defaultSpan), n.startLayout
	}
	if !n.end.After(n.start) {
		return nil, false
	}
	days := int((n.end.Sub(n.start) + 24*time.Hour - 1) / (24 * time.Hour))
	n.budget = min(max(days*callsPerDay, minNarrowCalls), maxNarrowCalls)
	var order string
	_ = json.Unmarshal(obj["orderBy"], &order)
	n.desc = order == "startTimeDesc"
	return n, true
}

// timeArg reads the time args[name] and the layout it is in.
func timeArg(args map[string]json.RawMessage, name string) (time.Time, string, bool) {
	var s string
	if json.Unmarshal(args[name], &s) != nil {
		return time.Time{}, "", false
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			if l == dateOnly {
				// A window can start mid-day, which a date cannot say.
				l = dateOnly + "T15:04:05"
			}
			return t, l, true
		}
	}
	return time.Time{}, "", false
}

// windowResult is what asking for one window answered. skipped is a
// window not asked for because one before it failed or was limited.
type windowResult struct {
	w       window
	res     *sdk.CallToolResult
	err     error
	skipped bool
}

// limited reports whether r is the connector asking for fewer requests,
// and the wait it named (zero when it named none).
func (r windowResult) limited() (time.Duration, bool) {
	var rl *client.RateLimitedError
	if errors.As(r.err, &rl) {
		return rl.RetryAfter, true
	}
	if r.res == nil || !r.res.IsError {
		return 0, false
	}
	for _, ct := range r.res.Content {
		if t, ok := ct.(*sdk.TextContent); ok {
			text := strings.ToLower(t.Text)
			if slices.ContainsFunc(rateLimitTexts, func(s string) bool { return strings.Contains(text, s) }) {
				return 0, true
			}
		}
	}
	return 0, false
}

// failed reports whether r is a failure narrowing cannot work around.
func (r windowResult) failed() bool {
	return r.err != nil || (r.res.IsError && !restricted(r.res))
}

// run splits the range level by level: each window that is restricted, or
// has a second page, is halved for the next level, until it is minWindow
// or shorter: those are withheld. A window the connector limits is asked
// again after a wait, one at a time from then on. Windows are left unasked
// when the calls run out, when the connector still limits after
// narrowRetries waits in a row, or when a window fails some other way: the
// windows read so far are still answered. Only when none was read is the
// failure itself the answer.
func (n *narrowing) run(ctx context.Context) (*sdk.CallToolResult, error) {
	level := halves(window{n.start, n.end})
	var read []windowResult
	var withheld, unasked []window
	var failure *windowResult
	waits := 0
	for len(level) > 0 {
		if room := n.budget - n.calls; room < len(level) {
			unasked = append(unasked, level[room:]...)
			level = level[:room]
			n.stopped = "the calls ran out"
		}
		var next, again []window
		var wait time.Duration
		var limit *windowResult
		for _, r := range n.ask(ctx, level) {
			if r.skipped {
				again = append(again, r.w)
				continue
			}
			n.calls++
			after, limited := r.limited()
			switch {
			case limited:
				again, wait, limit = append(again, r.w), max(wait, after), &r
			case r.failed():
				again = append(again, r.w)
				if failure == nil {
					failure = &r
				}
			case restricted(r.res) || hasNextPage(r.res):
				if r.w.end.Sub(r.w.start) <= minWindow {
					withheld = append(withheld, r.w)
				} else {
					next = append(next, halves(r.w)...)
				}
			default:
				read = append(read, r)
			}
		}
		level = append(again, next...)
		switch {
		case failure != nil:
			n.stopped = "a window failed"
		case limit == nil:
			waits = 0
			continue
		case waits == narrowRetries || !sleep(ctx, backoff(wait, waits)):
			n.stopped, failure = "the connector limited the calls", limit
		default:
			waits++
			n.parallel = 1
			continue
		}
		unasked = append(unasked, level...)
		break
	}
	if len(read) == 0 && failure != nil {
		return failure.res, failure.err
	}
	n.withheld, n.unasked = windows(joined(withheld)), windows(joined(unasked))
	return n.merge(read, withheld, unasked)
}

// backoff is the wait before asking a limited window again: the one the
// connector named, else narrowBackoff doubled for each wait before it.
func backoff(named time.Duration, waits int) time.Duration {
	if named <= 0 {
		named = narrowBackoff << waits
	}
	return min(named, maxNarrowWait)
}

// sleep waits d; false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// ask calls the connector for each window, n.parallel at a time, and
// answers in the order of ws. Once a window fails or is limited, the
// windows not yet started are skipped, so a connector that asked for fewer
// requests is not sent the rest of the level.
func (n *narrowing) ask(ctx context.Context, ws []window) []windowResult {
	out := make([]windowResult, len(ws))
	sem := make(chan struct{}, n.parallel)
	var halt atomic.Bool
	var wg sync.WaitGroup
	for i, w := range ws {
		sem <- struct{}{}
		if halt.Load() {
			<-sem
			out[i] = windowResult{w: w, skipped: true}
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			defer caught("ask a connector for part of a range", func(err error) {
				halt.Store(true)
				out[i] = windowResult{w: w, err: err}
			})
			res, err := n.call(ctx, n.argsFor(w))
			r := windowResult{w: w, res: res, err: err}
			if _, limited := r.limited(); limited || r.failed() {
				halt.Store(true)
			}
			out[i] = r
		}()
	}
	wg.Wait()
	return out
}

// caught, deferred, logs a panic and gives it to then as an error. Out of a
// goroutine of the broker's own nothing else would catch it.
func caught(what string, then func(error)) {
	if p := recover(); p != nil {
		slog.Error("panic in the broker", "doing", what, "panic", p, "stack", string(debug.Stack()))
		if then != nil {
			then(fmt.Errorf("broker: %s: %v", what, p))
		}
	}
}

// argsFor is the call's arguments for w: its own times, the largest page.
func (n *narrowing) argsFor(w window) json.RawMessage {
	args := make(map[string]json.RawMessage, len(n.args)+2)
	for k, v := range n.args {
		args[k] = v
	}
	args["startTime"], _ = json.Marshal(w.start.Format(n.startLayout))
	args["endTime"], _ = json.Marshal(w.end.Format(n.endLayout))
	args["pageSize"] = json.RawMessage(strconv.Itoa(listPageSize))
	b, _ := json.Marshal(args) // raw messages that parsed: cannot fail
	return b
}

// halves splits w in two at its middle, to the minute.
func halves(w window) []window {
	mid := w.start.Add(w.end.Sub(w.start) / 2).Truncate(time.Minute)
	if !mid.After(w.start) || !mid.Before(w.end) {
		return []window{w}
	}
	return []window{{w.start, mid}, {mid, w.end}}
}

// listing is a list_events answer: its fields as they came, its events.
type listing struct {
	fields map[string]json.RawMessage
	events []json.RawMessage
}

// listingOf reads res's object: its structured content, else its first
// text.
func listingOf(res *sdk.CallToolResult) (listing, bool) {
	var raw []byte
	if res.StructuredContent != nil {
		raw, _ = json.Marshal(res.StructuredContent)
	} else {
		for _, ct := range res.Content {
			if t, ok := ct.(*sdk.TextContent); ok {
				raw = []byte(t.Text)
				break
			}
		}
	}
	var l listing
	if json.Unmarshal(raw, &l.fields) != nil || l.fields == nil {
		return listing{}, false
	}
	if ev, ok := l.fields["events"]; ok && json.Unmarshal(ev, &l.events) != nil {
		return listing{}, false
	}
	return l, true
}

// hasNextPage reports whether res says there is another page.
func hasNextPage(res *sdk.CallToolResult) bool {
	l, ok := listingOf(res)
	if !ok {
		return false
	}
	var tok string
	_ = json.Unmarshal(l.fields["nextPageToken"], &tok)
	return tok != ""
}

// merge is one answer of the windows read, in the order asked, each event
// once (one that crosses a split is in both halves), and, when windows were
// withheld or left unasked, a note naming each kind.
func (n *narrowing) merge(read []windowResult, withheld, unasked []window) (*sdk.CallToolResult, error) {
	slices.SortFunc(read, func(a, b windowResult) int { return a.w.start.Compare(b.w.start) })
	if n.desc {
		slices.Reverse(read)
	}
	var fields map[string]json.RawMessage
	events := []json.RawMessage{}
	seen := map[string]bool{}
	structured := false
	for _, r := range read {
		l, ok := listingOf(r.res)
		if !ok {
			return nil, client.ErrUpstream
		}
		if fields == nil {
			fields, structured = l.fields, r.res.StructuredContent != nil
		}
		for _, ev := range l.events {
			var id struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(ev, &id)
			if id.ID != "" && seen[id.ID] {
				continue
			}
			seen[id.ID] = id.ID != ""
			events = append(events, ev)
		}
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	delete(fields, "nextPageToken")
	fields["events"], _ = json.Marshal(events)
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, client.ErrUpstream
	}
	if len(body) > client.MaxResult {
		return nil, client.ErrTooLarge
	}
	out := &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(body)}}}
	if structured {
		out.StructuredContent = json.RawMessage(body)
	}
	if w := joined(withheld); len(w) > 0 {
		out.Content = append(out.Content, &sdk.TextContent{Text: reasons.Msg(reasons.MsgConnectorEventsWithheld, n.describe(w))})
	}
	if w := joined(unasked); len(w) > 0 {
		out.Content = append(out.Content, &sdk.TextContent{Text: reasons.Msg(reasons.MsgConnectorEventsNotAsked, n.describe(w))})
	}
	return out, nil
}

// joined is ws in order with windows that touch made one.
func joined(ws []window) []window {
	ws = slices.Clone(ws)
	slices.SortFunc(ws, func(a, b window) int { return a.start.Compare(b.start) })
	var out []window
	for _, w := range ws {
		if k := len(out) - 1; k >= 0 && !w.start.After(out[k].end) {
			out[k].end = later(out[k].end, w.end)
			continue
		}
		out = append(out, w)
	}
	return out
}

// windows is ws as Windows.
func windows(ws []window) []Window {
	var out []Window
	for _, w := range ws {
		out = append(out, Window{Start: w.start, End: w.end})
	}
	return out
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// describe names ws in the forms the times were given in.
func (n *narrowing) describe(ws []window) string {
	var b bytes.Buffer
	for i, w := range ws {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(w.start.Format(n.startLayout) + " to " + w.end.Format(n.endLayout))
	}
	return b.String()
}
