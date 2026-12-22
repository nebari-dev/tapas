package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Queue, Sender and Meter are what the Exporter needs. Queue is the export
// state of Tapas's audit rows (store.AuditExport).
type Queue interface {
	Lease(ctx context.Context, holder string, leaseFor time.Duration) (bool, error)
	Pending(ctx context.Context, limit int) ([]Row, error)
	Newest(ctx context.Context) (Row, bool, error)                        // the second probe's row, tried only after the oldest was refused
	Sent(ctx context.Context, ids []string) error                         // marks sent only rows still waiting
	SetAside(ctx context.Context, id, failure string, refused bool) error // refused: by the pipeline; false for a Validate failure
	Stats(ctx context.Context) (Stats, error)
}

// Send answers nil when the audit Loki has every event, an error wrapping
// ErrRefused when the answer is HTTP 400 and only then, and otherwise an
// error wrapping a *SendError, when the batch may be sent again. The
// exporter logs only a SendError's status, never an error's text.
type Sender interface {
	Send(ctx context.Context, events []Event) error
}

// ErrRefused is the pipeline's refusal for good: HTTP 400.
var ErrRefused = errors.New("audit: refused for good")

// SendError is a send that may be tried again: the HTTP status of the
// answer, or 0 when there was no answer. It holds nothing else, so it is
// safe to log.
type SendError struct{ Status int }

func (e *SendError) Error() string {
	if e.Status == 0 {
		return "audit: send: no answer"
	}
	return "audit: send: status " + strconv.Itoa(e.Status)
}

// Meter reports how the export stands and counts failed sends.
type Meter interface {
	Waiting(ctx context.Context, s Stats, now time.Time)
	Failed(ctx context.Context)
}

// refusedStatus is what a row the pipeline refused records as its failure,
// and refusedCode what the log lines say: only HTTP 400 is a refusal.
const (
	refusedStatus = "400"
	refusedCode   = 400
)

// sentTimeout bounds marking an accepted send's rows sent, which goes on
// when the tick's context is cancelled: the pipeline already has them.
const sentTimeout = 5 * time.Second

// Exporter sends the waiting audit rows to the audit pipeline, oldest
// first, from the one gateway replica that holds the lease. Every row is
// sent until the pipeline has it; one it refuses with a 400 is set aside,
// up to MaxRefused in a row, and then export stops until a probe is
// accepted. A row is never sent while another replica holds the lease, and
// the lease is renewed before every send.
type Exporter struct {
	Rows       Queue
	Send       Sender
	Meter      Meter
	Holder     string
	Batch      int
	MaxRefused int           // stop setting aside after this many in a row
	LeaseFor   time.Duration // renewed before every send
	Now        func() time.Time
}

// Run calls Flush every interval until ctx is done, as the janitors do. An
// error of the store is logged and the next tick tries again.
func (x *Exporter) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := x.Flush(ctx); err != nil && ctx.Err() == nil {
				slog.Error("audit export", "err", err)
			}
		}
	}
}

// Flush is one tick of the export: it takes or renews the lease, probes
// when export has stopped, sends one batch of the oldest waiting rows, and
// reports how the export stands. It answers how many rows the pipeline
// accepted. A failed send is counted and logged here and is not an error;
// an error is the store's, and the rows it left keep waiting.
func (x *Exporter) Flush(ctx context.Context) (sent int, err error) {
	held, err := x.Rows.Lease(ctx, x.Holder, x.LeaseFor)
	if err != nil {
		return 0, fmt.Errorf("audit export: %w", err)
	}
	if held {
		sent, err = x.flush(ctx)
		if err != nil {
			return sent, fmt.Errorf("audit export: %w", err)
		}
	}
	st, err := x.Rows.Stats(ctx)
	if err != nil {
		return sent, fmt.Errorf("audit export: %w", err)
	}
	x.Meter.Waiting(ctx, st, x.now())
	return sent, nil
}

func (x *Exporter) now() time.Time {
	if x.Now == nil {
		return time.Now()
	}
	return x.Now()
}

// flush is Flush with the lease held.
func (x *Exporter) flush(ctx context.Context) (int, error) {
	st, err := x.Rows.Stats(ctx)
	if err != nil {
		return 0, err
	}
	sent := 0
	if st.Refused >= x.MaxRefused {
		n, goOn, err := x.probe(ctx)
		sent += n
		if err != nil || !goOn {
			return sent, err
		}
	}
	rows, err := x.Rows.Pending(ctx, x.Batch)
	if err != nil {
		return sent, err
	}
	var events []Event
	for _, r := range rows {
		e, ok, err := x.valid(ctx, r)
		if err != nil {
			return sent, err
		}
		if ok {
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return sent, nil
	}
	held, answer, err := x.send(ctx, events)
	if err != nil || !held {
		return sent, err
	}
	switch {
	case answer == nil:
		if err := x.sent(ctx, idsOf(events)); err != nil {
			return sent, err
		}
		return sent + len(events), nil
	case errors.Is(answer, ErrRefused):
		n, err := x.oneByOne(ctx, events)
		return sent + n, err
	default:
		x.failed(ctx, len(events), answer)
		return sent, nil
	}
}

// probe is a tick while export is stopped: it sends the oldest waiting row
// alone, and only if that is refused, the newest alone. goOn is true when
// one of them was accepted, so the refusals in a row are 0 again.
func (x *Exporter) probe(ctx context.Context) (sent int, goOn bool, err error) {
	// Invalid rows ahead of the oldest valid one are set aside, at most a
	// batch of them a tick, as the batch path does.
	var oldest Event
	found := false
	for range x.Batch {
		rows, err := x.Rows.Pending(ctx, 1)
		if err != nil || len(rows) == 0 {
			return 0, false, err
		}
		e, ok, err := x.valid(ctx, rows[0])
		if err != nil {
			return 0, false, err
		}
		if ok {
			oldest, found = e, true
			break
		}
	}
	if !found {
		return 0, false, nil
	}
	held, answer, err := x.send(ctx, []Event{oldest})
	if err != nil || !held {
		return 0, false, err
	}
	switch {
	case answer == nil:
		return x.accepted(ctx, oldest)
	case !errors.Is(answer, ErrRefused):
		x.failed(ctx, 1, answer)
		return 0, false, nil
	}
	row, ok, err := x.Rows.Newest(ctx)
	if err != nil {
		return 0, false, err
	}
	if !ok || row.ID == oldest.ID {
		x.halted(ctx, oldest, "")
		return 0, false, nil
	}
	newest, ok, err := x.valid(ctx, row)
	if err != nil {
		return 0, false, err
	}
	if !ok {
		// The newest row was set aside as invalid; the next tick probes again.
		x.halted(ctx, oldest, "")
		return 0, false, nil
	}
	held, answer, err = x.send(ctx, []Event{newest})
	if err != nil || !held {
		return 0, false, err
	}
	switch {
	case answer == nil:
		return x.accepted(ctx, newest)
	case errors.Is(answer, ErrRefused):
		x.halted(ctx, oldest, newest.ID)
	default:
		x.failed(ctx, 1, answer)
	}
	return 0, false, nil
}

// accepted marks a probe's row sent, which returns the refusals in a row to 0.
func (x *Exporter) accepted(ctx context.Context, e Event) (int, bool, error) {
	if err := x.sent(ctx, []string{e.ID}); err != nil {
		return 0, false, err
	}
	return 1, true, nil
}

// oneByOne sends a refused batch's events one at a time, in order. One
// refused again is set aside, until the refusals in a row reach
// MaxRefused: then it is left waiting and export stops. Any other failure
// ends the tick with the rest waiting.
func (x *Exporter) oneByOne(ctx context.Context, events []Event) (int, error) {
	sent := 0
	for _, e := range events {
		held, answer, err := x.send(ctx, []Event{e})
		if err != nil || !held {
			return sent, err
		}
		switch {
		case answer == nil:
			if err := x.sent(ctx, []string{e.ID}); err != nil {
				return sent, err
			}
			sent++
			continue
		case !errors.Is(answer, ErrRefused):
			x.failed(ctx, 1, answer)
			return sent, nil
		}
		// Read the count again: an operator's retry or discard returns it to 0.
		st, err := x.Rows.Stats(ctx)
		if err != nil {
			return sent, err
		}
		if st.Refused >= x.MaxRefused {
			x.halted(ctx, e, "")
			return sent, nil
		}
		if err := x.Rows.SetAside(ctx, e.ID, refusedStatus, true); err != nil {
			return sent, err
		}
		slog.Error("audit.export_set_aside", "id", e.ID, "status", refusedCode)
	}
	return sent, nil
}

// valid answers the event of a row, or sets the row aside with the rule it
// breaks, not counted as a refusal by the pipeline, and answers false.
func (x *Exporter) valid(ctx context.Context, r Row) (Event, bool, error) {
	e := Translate(r)
	err := e.Validate()
	if err == nil {
		return e, true, nil
	}
	rule := strings.TrimPrefix(err.Error(), "audit: rule ")
	if err := x.Rows.SetAside(ctx, r.ID, rule, false); err != nil {
		return Event{}, false, err
	}
	// The row's own ID: the event's is empty when the ID broke the rule.
	slog.Error("audit.export_set_aside", "id", r.ID, "rule", rule)
	return Event{}, false, nil
}

// send renews the lease and sends events. held is false when another
// replica has taken the lease, and then nothing is sent; answer is the
// sender's; err is the store's from the renewal.
func (x *Exporter) send(ctx context.Context, events []Event) (held bool, answer, err error) {
	held, err = x.Rows.Lease(ctx, x.Holder, x.LeaseFor)
	if err != nil || !held {
		return held, nil, err
	}
	return true, x.Send.Send(ctx, events), nil
}

// sent marks ids sent. The pipeline has them, so this goes on when the
// tick is cancelled, bounded by sentTimeout, and a shutdown does not send
// them again.
func (x *Exporter) sent(ctx context.Context, ids []string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sentTimeout)
	defer cancel()
	return x.Rows.Sent(ctx, ids)
}

// failed counts and logs a send that may be tried again. Only how many
// events and the status are logged, 0 when there was no answer or the
// error is not a SendError: the error's text is the sender's, and could
// hold what the pipeline answered. A send cut short by the tick's context,
// as at shutdown, is not the pipeline's failure: it is neither counted nor
// logged, and the rows keep waiting.
func (x *Exporter) failed(ctx context.Context, n int, answer error) {
	if ctx.Err() != nil {
		return
	}
	x.Meter.Failed(ctx)
	status := 0
	if se, ok := errors.AsType[*SendError](answer); ok {
		status = se.Status
	}
	slog.Warn("audit.export_failed", "events", n, "status", status)
}

// halted counts and logs a tick that ended because export has stopped: e
// is the event refused that was left waiting, newest the second probe's
// row when one was sent.
func (x *Exporter) halted(ctx context.Context, e Event, newest string) {
	x.Meter.Failed(ctx)
	args := []any{"id", e.ID, "status", refusedCode}
	if newest != "" {
		args = append(args, "newest_id", newest)
	}
	slog.Error("audit.export_halted", args...)
}

func idsOf(events []Event) []string {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	return ids
}
