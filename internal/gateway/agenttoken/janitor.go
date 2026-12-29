package agenttoken

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/nebari-dev/javo/internal/model"
)

// JanitorEvery is how often each replica sweeps (Q75).
const JanitorEvery = time.Hour

// JanitorFirst is the first sweep after start (Q106, Q110): PurgeOptions'
// default Wait, the time discovery is given to finish.
const JanitorFirst = 2 * time.Minute

// gateway is the actor of the janitor's and Purge's deletions (Q44, Q75).
var gateway = model.Actor{System: model.SystemGateway}

// Sweep ends at the provider and deletes the waiting revocations, whatever
// their age (Q87, Q95, Q96), and the live rows whose token the provider last
// took more than MaxAge ago (Q75). For each, a value that does not open is deleted without a
// call; otherwise the token is sent to RevokeOffline first, and
// authprovider.ErrUnavailable (a refusal among them, Q102) keeps the row
// with one slog.Warn and no audit row, for the next run (Q79). A live row
// is deleted with DeleteGen as system:gateway, which writes one
// agent_access.revoke audit row and deletes nothing when a sign-in replaced
// the row or another replica deleted it first; the person's cache entries
// in this replica are dropped when it went. A waiting row is deleted with
// DeleteRevoking and no audit row (Q94). The count is of rows this call
// deleted. A store error ends the run and is returned. A nil broker does
// nothing.
func (b *Broker) Sweep(ctx context.Context) (int, error) {
	if b == nil {
		return 0, nil
	}
	waiting, err := b.rows.Revoking(ctx)
	if err != nil {
		return 0, fmt.Errorf("agenttoken: read the waiting revocations: %w", err)
	}
	n := 0
	for _, w := range waiting {
		gone, err := b.endMoved(ctx, w)
		if err != nil {
			return n, err
		}
		if gone {
			n++
		}
	}
	expired, err := b.rows.Expired(ctx, b.now().Add(-b.maxAge))
	if err != nil {
		return n, fmt.Errorf("agenttoken: read the expired tokens: %w", err)
	}
	for _, row := range expired {
		if offline, err := b.vault.open(row.Person, row.Sealed); err == nil {
			if b.ask(ctx, row.Person, offline) == answerWaits {
				continue
			}
		}
		gone, err := b.rows.DeleteGen(ctx, gateway, row.Person, row.Gen)
		if err != nil {
			return n, fmt.Errorf("agenttoken: delete an expired token: %w", err)
		}
		if gone {
			n++
			b.cache.drop(row.Person)
		}
	}
	return n, nil
}

// RunJanitor calls ConfirmAll and Sweep once first after it starts and then
// every interval until ctx is done (Q106), as session.DBStore.RunJanitor does
// with its interval. Every gateway replica with the switch on runs it, with
// JanitorFirst and JanitorEvery; the deletes are idempotent across
// replicas. A failed sweep is one slog.Error. A nil broker returns at once.
func (b *Broker) RunJanitor(ctx context.Context, first, every time.Duration) {
	if b == nil {
		return
	}
	sweep := func() {
		if err := b.ConfirmAll(ctx); err != nil {
			slog.Error("confirm the people of agent tokens", "err", err)
		}
		if _, err := b.Sweep(ctx); err != nil {
			slog.Error("sweep agent tokens", "err", err)
		}
	}
	t := time.NewTimer(first)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return
	case <-t.C:
		sweep()
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sweep()
		}
	}
}
