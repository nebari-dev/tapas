// Package deliver brings a person word that something waits for them. A
// notice says which item, for whom, in what words and where to act on it;
// a channel (Slack, email) brings it to the person. Notices wait in the
// database (store.Deliveries) until one channel delivers each, so a notice
// reaches its person once, through the first channel that can reach them,
// across restarts and several replicas, and none is sent once its item has
// ended or its due date has passed. A notice never decides anything for the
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
)

// Lead is what every channel puts before a notice's words: what kind of
// notice it is, "" for Info.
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
	// From says who the item comes from, as a line put before its words
	// (AskedBy); "" for none. It holds names people chose: untrusted text.
	From string
	// Words are what the item says, written by someone else: untrusted
	// text, shown as plain text.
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
	// Send brings n to n.To. An error leaves n to be offered again.
	Send(ctx context.Context, n Notice) error
}

// Outbox offers a channel the notices it can reach their person for.
type Outbox interface {
	// Take claims at most limit notices due at now. Each is claimed by one
	// caller only, on any replica; one not Sent is offered again later.
	Take(ctx context.Context, now time.Time, limit int) ([]Notice, error)
	// Sent records that channel delivered n: it is never offered again.
	Sent(ctx context.Context, n Notice, channel string) error
}

// Pass sends through ch at most limit notices box offers at now, and says
// how many it delivered. A notice ch fails is logged and offered again
// later; the others are still sent.
func Pass(ctx context.Context, box Outbox, ch Channel, now time.Time, limit int) (int, error) {
	notices, err := box.Take(ctx, now, limit)
	sent := 0
	for _, n := range notices {
		if ctx.Err() != nil {
			break
		}
		if err := ch.Send(ctx, n); err != nil {
			slog.Warn("deliver.not_sent", "channel", ch.Name(), "kind", n.Kind, "item", n.Item, "err", err)
			continue
		}
		if err := box.Sent(ctx, n, ch.Name()); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, err
}

// AskedBy is the From of a question the owner's workflow asks: the line a
// question shows above its words wherever it is shown, so the person knows
// whose it is. ownerIsYou when it asks its own owner.
func AskedBy(owner, workflow string, ownerIsYou bool) string {
	if ownerIsYou {
		return "Your workflow " + workflow + " asks:"
	}
	return owner + "'s workflow " + workflow + " asks:"
}

// MinGap is the least time between two notices about one job's runs; the
// runs in between tell nobody, so a job that runs every minute does not
// flood its owner.
const MinGap = 5 * time.Minute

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
