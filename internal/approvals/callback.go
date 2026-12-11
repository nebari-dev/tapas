package approvals

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/store"
)

// Callback delivery: after every change of a request that names a
// callbackPath, its app is sent CallbackBody. It is a nudge, not proof: the
// app reads the request with its own token before acting on it.
const (
	// MaxCallbackAttempts is how many times one change is sent before it is
	// given up; the app can still read the request.
	MaxCallbackAttempts = 10
	// CallbacksPerApp is how many of one app's callbacks one round sends,
	// and CallbackWorkers how many are on their way at once.
	CallbacksPerApp    = 3
	CallbackWorkers    = 8
	callbackFirstRetry = 10 * time.Second
	callbackMaxRetry   = 10 * time.Minute
)

// CallbackBody is what the app is sent.
type CallbackBody struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Step  int    `json:"step"`
}

// Callbacks sends the callbacks requests owe their apps. Several gateways
// may run it: each due callback is claimed by one before it is sent.
type Callbacks struct {
	Service *Service
	// Send posts body to r's app at r.CallbackPath; an error (or an answer
	// other than 2xx) is retried later.
	Send func(ctx context.Context, r store.ApprovalRequest, body []byte) error
}

// SendDue sends the callbacks due now, at most CallbacksPerApp per app,
// CallbackWorkers at a time, so an app that does not answer holds up no
// other; it returns how many the apps took.
func (c *Callbacks) SendDue(ctx context.Context) (int, error) {
	db := c.Service.DB.Approvals()
	now := c.Service.now()
	due, err := db.DueCallbacks(ctx, now, 50, CallbacksPerApp)
	if err != nil {
		return 0, err
	}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		sent  int
		first error
	)
	slots := make(chan struct{}, CallbackWorkers)
	for _, row := range due {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			ok, err := c.sendOne(ctx, row, now)
			mu.Lock()
			defer mu.Unlock()
			if ok {
				sent++
			}
			if err != nil && first == nil {
				first = err
			}
		})
	}
	wg.Wait()
	return sent, first
}

// sendOne claims and sends row's callback; true when the app took it.
func (c *Callbacks) sendOne(ctx context.Context, row store.ApprovalRequest, now time.Time) (bool, error) {
	db := c.Service.DB.Approvals()
	if row.CallbackAttempts >= MaxCallbackAttempts {
		slog.Warn("approval.callback_failed", "request", row.ID, "app", row.AppShort, "namespace", row.AppNamespace, "attempts", row.CallbackAttempts)
		return false, db.CallbackSent(ctx, row.ID, row.CallbackDue)
	}
	next := now.Add(retryAfter(row.CallbackAttempts + 1))
	ok, err := db.ClaimCallback(ctx, row.ID, row.CallbackDue, next)
	if err != nil || !ok {
		return false, err // !ok: another gateway took it, or a newer change replaced it
	}
	r, err := c.Service.view(row)
	if err != nil {
		return false, err
	}
	body, err := json.Marshal(CallbackBody{ID: r.ID, State: r.State, Step: r.Step})
	if err != nil {
		return false, err
	}
	if err := c.Send(ctx, row, body); err != nil {
		slog.Info("approval.callback_retry", "request", row.ID, "app", row.AppShort, "namespace", row.AppNamespace, "attempt", row.CallbackAttempts+1, "err", err)
		return false, nil
	}
	return true, db.CallbackSent(ctx, row.ID, next)
}

// retryAfter is how long after the attempt-th send the next one is due:
// doubling from callbackFirstRetry up to callbackMaxRetry.
func retryAfter(attempt int) time.Duration {
	d := callbackFirstRetry
	for i := 1; i < attempt && d < callbackMaxRetry; i++ {
		d *= 2
	}
	return min(d, callbackMaxRetry)
}

// Run sends due callbacks every interval until ctx ends.
func (c *Callbacks) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := c.SendDue(ctx); err != nil {
				slog.Error("send approval callbacks", "err", err)
			}
		}
	}
}
