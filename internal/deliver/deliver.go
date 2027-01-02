// Package deliver brings a person word that something waits for them. A
// notice says which item, for whom, in what words and where to act on it;
// a channel (Slack, email) brings it to the person. Notices wait in the
// database (store.Deliveries) until one channel delivers each, across restarts
// and several replicas: a notice reaches its person at least once, normally
// once, through the first channel that can reach them (it comes again only
// when a channel took it and that could not be recorded). None is sent once
// its item has ended or its due date has passed. A notice never decides anything for the
// person: its words are text someone else wrote, shown as plain text, and it
// carries no secret and no run output.
package deliver

import (
	"context"
	"log/slog"
	"time"
)

// Kind is what a notice tells the person.
type Kind string

const (
	// Waiting: the item now waits for the person.
	Waiting Kind = "waiting"
	// Reminder: the item still waits for them and its due date is near.
	Reminder Kind = "reminder"
	// Info: for their information; nothing waits for them.
	Info Kind = "info"
	// Failed: a run of theirs failed; nothing waits for them.
	Failed Kind = "failed"
)

// Lead is what every channel puts before a notice's words: what kind of
// notice it is, "" for one whose words say it (Info, Failed).
func Lead(k Kind) string {
	switch k {
	case Waiting:
		return "Waiting for you"
	case Reminder:
		return "Reminder"
	}
	return ""
}

// Notice is one thing to tell one person.
type Notice struct {
	Kind Kind
	// Item names what it is about as "<type>/<id>", such as question/<id>.
	Item string
	// Person is the person's name (model.Person.Name).
	Person string
	// To is the person's address on the channel that took the notice: a
	// Slack account, an email address.
	To string
	// From is who asks the item (Asker); "" when nobody does. It holds
	// names people chose: untrusted text.
	From string
	// Words are what the item says, when From is set written by someone
	// else, and then private between them and Person: untrusted text, shown
	// as plain text.
	Words string
	// Link is where the person acts on it: a path inside the platform.
	Link string
	// DueAt is the item's due date; zero when it has none.
	DueAt time.Time
}

// Channel brings notices to people one way.
type Channel interface {
	// Name is recorded with each notice the channel delivered.
	Name() string
	// Send brings ns, which an Outbox offered together, to the one person
	// they are for. An error leaves them all to be offered again.
	Send(ctx context.Context, ns []Notice) error
}

// Outbox offers a channel the notices it can reach their person for.
type Outbox interface {
	// Next claims for channel the notices due at now that go to one person
	// in one message; none when nothing is due. Each is claimed by one
	// caller only, on any replica and any channel, for a minute, so it is
	// claimed just before it is sent; one not Sent is offered to this channel
	// again later, each time after a longer wait of the channel's own.
	Next(ctx context.Context, channel string, now time.Time) ([]Notice, error)
	// Sent records that channel delivered ns: they are never offered again.
	Sent(ctx context.Context, channel string, ns []Notice) error
}

// recordTimeout is how long recording what was sent may take, also when the
// process is told to stop meanwhile.
const recordTimeout = 10 * time.Second

// Pass sends through ch what box offers, at most limit messages, and says how
// many it delivered. What ch fails is logged and offered again later; the
// others are still sent.
func Pass(ctx context.Context, box Outbox, ch Channel, now func() time.Time, limit int) (int, error) {
	sent := 0
	for range limit {
		if ctx.Err() != nil {
			break
		}
		ns, err := box.Next(ctx, ch.Name(), now())
		if err != nil || len(ns) == 0 {
			return sent, err
		}
		if err := ch.Send(ctx, ns); err != nil {
			slog.Warn("deliver.not_sent", "channel", ch.Name(), "kind", ns[0].Kind, "item", ns[0].Item, "notices", len(ns), "err", err)
			continue
		}
		if err := record(ctx, box, ch, ns); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

// record records that ch delivered ns, also when ctx ended since: otherwise
// they would be sent again after a restart.
func record(ctx context.Context, box Outbox, ch Channel, ns []Notice) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	return box.Sent(ctx, ch.Name(), ns)
}

// Asker is who asks a question of the owner's workflow: "Alice's workflow
// Talk", or "Your workflow Talk" when it asks its own owner (ownerIsYou).
func Asker(owner, workflow string, ownerIsYou bool) string {
	if ownerIsYou {
		return "Your workflow " + workflow
	}
	return owner + "'s workflow " + workflow
}

// AskedBy is the line a question shows above its words wherever it is shown,
// so the person knows whose it is.
func AskedBy(asker string) string { return asker + " asks:" }

// MinGap is the least time between two notices that a job's runs succeeded,
// and between two failure notices to the recipients an operator configured.
const MinGap = 5 * time.Minute

// RepeatEvery is the least time between two notices to an owner that their
// job fails: they are told when it starts to, then this rarely. A notice
// about a run that reached nobody for as long is dropped, so at most one of a
// job's failures waits for a person.
const RepeatEvery = 4 * time.Hour

// remindBefore is how long before its due date a question is reminded, at
// most; remindMin is the least time from asking to the due date for which
// a reminder is worth sending.
const (
	remindBefore = 24 * time.Hour
	remindMin    = time.Hour
)

// RemindAt is when an item asked at asked and due at due is reminded: a day
// before its due date, or halfway there when that is later. An item without
// a due date, or due within the hour, gets no reminder (false).
func RemindAt(asked, due time.Time) (time.Time, bool) {
	if due.IsZero() || due.Sub(asked) < remindMin {
		return time.Time{}, false
	}
	return due.Add(-min(remindBefore, due.Sub(asked)/2)), true
}
