package store

import (
	"context"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// QuestionItem is the deliver.Notice item of the question id.
func QuestionItem(id string) string { return questionItemPrefix + id }

// ItemQuestion is the question an item names, if it names one.
func ItemQuestion(item string) (string, bool) { return strings.CutPrefix(item, questionItemPrefix) }

const questionItemPrefix = "question/"

// Deliveries is the deliveries table: the notices (deliver.Notice) that wait
// for a channel to bring them to their person.
type Deliveries struct{ s *Store }

// Deliveries returns the deliveries table.
func (s *Store) Deliveries() *Deliveries { return &Deliveries{s} }

// BySlack is the outbox of the people with an active connection to the
// connector c made with a Slack account of team: To is that account.
func (x *Deliveries) BySlack(c Connector, team string) deliver.Outbox {
	return outbox{x.s, func(ctx context.Context, now time.Time, limit int) ([]sqlcgen.ListDeliveriesForSlackRow, error) {
		return x.s.q.ListDeliveriesForSlack(ctx, sqlcgen.ListDeliveriesForSlackParams{
			ConnectorID: c.ID, AccountTeam: team, Status: ConnectionActive, Resource: c.URL,
			SendAt: dbtime.From(now), HeldUntil: dbtime.From(now), DueAt: nullTime(now), Limit: int32(limit),
		})
	}}
}

// ByEmail is the outbox of the people with a verified email address whose
// last sign-in is at most signInAge old, so still let in without a live
// sign-in (as identity.GroupsStale says; a sign-in their provider revoked,
// or a removal, moves it to the epoch): To is that address. A notice is
// offered grace after it is due to go, so that a channel that reaches its
// person at once delivers it first.
func (x *Deliveries) ByEmail(grace, signInAge time.Duration) deliver.Outbox {
	return outbox{x.s, func(ctx context.Context, now time.Time, limit int) ([]sqlcgen.ListDeliveriesForSlackRow, error) {
		rows, err := x.s.q.ListDeliveriesForEmail(ctx, sqlcgen.ListDeliveriesForEmailParams{
			LastLoginAt: dbtime.From(now.Add(-signInAge)), SendAt: dbtime.From(now.Add(-grace)), HeldUntil: dbtime.From(now), DueAt: nullTime(now), Limit: int32(limit),
		})
		out := make([]sqlcgen.ListDeliveriesForSlackRow, len(rows))
		for i, r := range rows {
			out[i] = sqlcgen.ListDeliveriesForSlackRow(r)
		}
		return out, err
	}}
}

// Prune deletes the notices that were due to go before before, and says how
// many. A pending notice whose item still waits for its person (any kind
// but deliver.Info) is kept: its item ending ends it, and a channel that
// reaches the person later still delivers it.
func (x *Deliveries) Prune(ctx context.Context, before time.Time) (int64, error) {
	return x.s.q.PruneDeliveries(ctx, sqlcgen.PruneDeliveriesParams{SendAt: dbtime.From(before), Kind: string(deliver.Info)})
}

// outbox offers the notices list finds, claiming each: one not Sent is
// offered again after a minute, then twice as long each time up to an hour
// (retryHold), for as long as it is pending.
type outbox struct {
	s    *Store
	list func(ctx context.Context, now time.Time, limit int) ([]sqlcgen.ListDeliveriesForSlackRow, error)
}

func (o outbox) Take(ctx context.Context, now time.Time, limit int) ([]deliver.Notice, error) {
	rows, err := o.list(ctx, now, limit)
	if err != nil {
		return nil, err
	}
	var out []deliver.Notice
	for _, r := range rows {
		n, err := o.s.q.ClaimDelivery(ctx, sqlcgen.ClaimDeliveryParams{HeldUntil: dbtime.From(now.Add(retryHold(r.Tries))), Item: r.Item, Kind: r.Kind, HeldUntil_2: dbtime.From(now)})
		if err != nil {
			return out, err
		}
		if n == 1 {
			out = append(out, deliver.Notice{Kind: deliver.Kind(r.Kind), Item: r.Item, Person: r.Person, To: r.Address, From: r.Origin, Words: r.Words, Link: r.Link, DueAt: timeOf(r.DueAt)})
		}
	}
	return out, nil
}

func (o outbox) Sent(ctx context.Context, n deliver.Notice, channel string) error {
	_, err := o.s.q.SentDelivery(ctx, sqlcgen.SentDeliveryParams{Channel: channel, Item: n.Item, Kind: string(n.Kind)})
	return err
}

// addDelivery puts n in the outbox, to go from sendAt; an item has one
// notice of each kind.
func addDelivery(ctx context.Context, tx *sqlcgen.Queries, n deliver.Notice, sendAt time.Time) error {
	return tx.AddDelivery(ctx, sqlcgen.AddDeliveryParams{
		Kind: string(n.Kind), Item: n.Item, Person: n.Person, Origin: n.From, Words: n.Words, Link: n.Link, DueAt: nullTime(n.DueAt), SendAt: dbtime.From(sendAt),
	})
}

// retryHold is how long what failed on its try'th try, counted from 0, is
// held before it is tried again: a minute, then double each time, to an hour.
func retryHold(try int64) time.Duration {
	return min(time.Minute<<min(try, 6), time.Hour)
}
