package store

import (
	"context"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// QuestionItem is the deliver.Notice item of the question id. The queries on
// deliveries know its prefix too.
func QuestionItem(id string) string { return questionItemPrefix + id }

// ItemQuestion is the question an item names, if it names one.
func ItemQuestion(item string) (string, bool) { return strings.CutPrefix(item, questionItemPrefix) }

const (
	questionItemPrefix = "question/"
	runItemPrefix      = "run/"
)

// slackTogether is the most notices about runs in one Slack message, which
// holds at most 50 blocks (two for each).
const slackTogether = 20

// deliveriesListed bounds what one look at the outbox reads: more than the
// most questions that can wait for one person (MaxOpenQuestionsOfPerson).
const deliveriesListed = 200

// deliveryHold is how long a channel has a notice for itself to send it: no
// channel takes longer, and one that failed leaves it to the others after.
const deliveryHold = time.Minute

// Deliveries is the deliveries table: the notices (deliver.Notice) that wait
// for a channel to bring them to their person.
type Deliveries struct{ s *Store }

// Deliveries returns the deliveries table.
func (s *Store) Deliveries() *Deliveries { return &Deliveries{s} }

// BySlack is the outbox of the people with an active connection to the
// connector c made with a Slack account of team: To is that account. What
// is about a question is a message of its own; what is about runs goes
// together, for those who did not switch it off (People.SetNoticeSettings).
func (x *Deliveries) BySlack(c Connector, team string) deliver.Outbox {
	return outbox{s: x.s, together: func(first, r sqlcgen.ListDeliveriesForSlackRow) bool { return aboutRun(first.Item) && aboutRun(r.Item) }, most: slackTogether, list: func(ctx context.Context, channel string, now time.Time) ([]sqlcgen.ListDeliveriesForSlackRow, error) {
		at := dbtime.From(now)
		return x.s.q.ListDeliveriesForSlack(ctx, sqlcgen.ListDeliveriesForSlackParams{
			ConnectorID: c.ID, AccountTeam: team, Status: ConnectionActive, Resource: c.URL, Channel: channel,
			SendAt: at, HeldUntil: at, HeldUntil_2: at, DueAt: nullTime(now), SendAt_2: staleBefore(now), Limit: deliveriesListed,
		})
	}}
}

// ByEmail is the outbox of the people with a verified email address who did
// not switch these mails off (People.SetNoticeSettings) and whose last sign-in is at
// most signInAge old, so still let in without a live sign-in (as
// identity.GroupsStale says; a sign-in their provider revoked, or a removal,
// moves it to the epoch): To is that address. A notice is offered grace
// after it is due to go, so that a channel that reaches its person at once
// delivers it first. All that wait for one person go together.
func (x *Deliveries) ByEmail(grace, signInAge time.Duration) deliver.Outbox {
	return outbox{s: x.s, together: func(_, _ sqlcgen.ListDeliveriesForSlackRow) bool { return true }, most: deliveriesListed, list: func(ctx context.Context, channel string, now time.Time) ([]sqlcgen.ListDeliveriesForSlackRow, error) {
		at := dbtime.From(now)
		rows, err := x.s.q.ListDeliveriesForEmail(ctx, sqlcgen.ListDeliveriesForEmailParams{
			LastLoginAt: dbtime.From(now.Add(-signInAge)), Channel: channel,
			SendAt: dbtime.From(now.Add(-grace)), HeldUntil: at, HeldUntil_2: at, DueAt: nullTime(now), SendAt_2: staleBefore(now), Limit: deliveriesListed,
		})
		out := make([]sqlcgen.ListDeliveriesForSlackRow, len(rows))
		for i, r := range rows {
			out[i] = sqlcgen.ListDeliveriesForSlackRow(r)
		}
		return out, err
	}}
}

// QueueOld queues, for Slack only, at most limit open questions that are in
// no outbox and have no card, of the people BySlack reaches: those asked
// before there was one, or by an earlier version that serves beside this
// one. Nobody is mailed or reminded of them.
func (x *Deliveries) QueueOld(ctx context.Context, c Connector, team string, limit int) error {
	rows, err := x.s.q.ListUnqueuedQuestionsForSlack(ctx, sqlcgen.ListUnqueuedQuestionsForSlackParams{
		ConnectorID: c.ID, AccountTeam: team, Status: ConnectionActive, Resource: c.URL, Limit: int32(limit),
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		q, err := questionOf(r)
		if err != nil {
			return err
		}
		job, err := readJob(ctx, x.s.q, q.JobID)
		if err != nil {
			return err
		}
		n, err := questionNotice(ctx, x.s.q, q, job)
		if err != nil {
			return err
		}
		if err := addDelivery(ctx, x.s.q, n, q.JobID, q.CreatedAt, true); err != nil {
			return err
		}
	}
	return nil
}

// Prune deletes the notices that were due to go before before, and says how
// many. One about a question still open is kept: a channel that reaches the
// person later still delivers it, and a delivered one is not queued again.
func (x *Deliveries) Prune(ctx context.Context, before time.Time) (int64, error) {
	return x.s.q.PruneDeliveries(ctx, dbtime.From(before))
}

// staleBefore is when what is about a run had to be due for it to be told at
// now: older news of a job is dropped.
func staleBefore(now time.Time) dbtime.Time { return dbtime.From(now.Add(-deliver.RepeatEvery)) }

// aboutRun says whether item is a run.
func aboutRun(item string) bool { return strings.HasPrefix(item, runItemPrefix) }

// outbox offers the notices list finds, claiming each: together says whether
// r goes in one message with first, which is for the same person, at most
// most of them. One not Sent is offered to the same channel again after a minute,
// then twice as long each time up to an hour (retryHold), for as long as it
// is pending.
type outbox struct {
	s        *Store
	together func(first, r sqlcgen.ListDeliveriesForSlackRow) bool
	most     int
	list     func(ctx context.Context, channel string, now time.Time) ([]sqlcgen.ListDeliveriesForSlackRow, error)
}

func (o outbox) Next(ctx context.Context, channel string, now time.Time) ([]deliver.Notice, error) {
	rows, err := o.list(ctx, channel, now)
	if err != nil {
		return nil, err
	}
	var first sqlcgen.ListDeliveriesForSlackRow
	var out []deliver.Notice
	for _, r := range rows {
		if len(out) == o.most {
			break
		}
		if len(out) > 0 && (r.Person != first.Person || !o.together(first, r)) {
			continue
		}
		n, err := o.s.q.ClaimDelivery(ctx, sqlcgen.ClaimDeliveryParams{HeldUntil: dbtime.From(now.Add(deliveryHold)), Item: r.Item, Kind: r.Kind, HeldUntil_2: dbtime.From(now)})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		if err := o.s.q.TriedDelivery(ctx, sqlcgen.TriedDeliveryParams{Item: r.Item, Kind: r.Kind, Channel: channel, HeldUntil: dbtime.From(now.Add(retryHold(r.Tries)))}); err != nil {
			return nil, err
		}
		if len(out) == 0 {
			first = r
		}
		out = append(out, deliver.Notice{Kind: deliver.Kind(r.Kind), Item: r.Item, Person: r.Person, To: r.Address, From: r.Origin, Words: r.Words, Link: r.Link, DueAt: timeOf(r.DueAt)})
	}
	return out, nil
}

func (o outbox) Sent(ctx context.Context, channel string, ns []deliver.Notice) error {
	return o.s.inTx(ctx, func(tx *sqlcgen.Queries) error {
		for _, n := range ns {
			if err := tx.SentDelivery(ctx, sqlcgen.SentDeliveryParams{Channel: channel, Item: n.Item, Kind: string(n.Kind)}); err != nil {
				return err
			}
		}
		return nil
	})
}

// addDelivery puts n, about the job jobID, in the outbox, to go from sendAt, by Slack only if
// slackOnly; an item has one notice of each kind.
func addDelivery(ctx context.Context, tx *sqlcgen.Queries, n deliver.Notice, jobID string, sendAt time.Time, slackOnly bool) error {
	p := sqlcgen.AddDeliveryParams{
		Kind: string(n.Kind), Item: n.Item, Person: n.Person, Origin: n.From, Words: n.Words, Link: n.Link, DueAt: nullTime(n.DueAt), SendAt: dbtime.From(sendAt), JobID: jobID,
	}
	if slackOnly {
		p.SlackOnly = 1
	}
	return tx.AddDelivery(ctx, p)
}

// retryHold is how long what failed on its try'th try, counted from 0, is
// held before it is tried again: a minute, then double each time, to an hour.
func retryHold(try int64) time.Duration {
	return min(time.Minute<<min(try, 6), time.Hour)
}
