package deliver_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/deliver"
)

// box offers its notices once each, as the database does to one caller.
type box struct {
	waiting []deliver.Notice
	sent    map[string]string // item: channel
}

func (b *box) Take(_ context.Context, _ time.Time, limit int) ([]deliver.Notice, error) {
	n := min(limit, len(b.waiting))
	out := b.waiting[:n]
	b.waiting = b.waiting[n:]
	return out, nil
}

func (b *box) Sent(_ context.Context, n deliver.Notice, channel string) error {
	b.sent[n.Item] = channel
	return nil
}

// mail fails for the addresses in down.
type mail struct {
	down map[string]bool
	got  []string
}

func (m *mail) Name() string { return "email" }

func (m *mail) Send(_ context.Context, n deliver.Notice) error {
	if m.down[n.To] {
		return errors.New("refused")
	}
	m.got = append(m.got, n.To)
	return nil
}

// A pass sends what the outbox offers the channel and records only what
// the channel took: a failure does not stop the others, and is not
// recorded, so it is offered again.
func TestAPassRecordsWhatTheChannelTook(t *testing.T) {
	t.Parallel()
	b := &box{sent: map[string]string{}, waiting: []deliver.Notice{
		{Kind: deliver.Waiting, Item: "question/q-1", To: "alice@example.com"},
		{Kind: deliver.Waiting, Item: "question/q-2", To: "bob@example.com"},
		{Kind: deliver.Reminder, Item: "question/q-3", To: "carol@example.com"},
	}}
	m := &mail{down: map[string]bool{"bob@example.com": true}}
	n, err := deliver.Pass(context.Background(), b, m, time.Now(), 2)
	if err != nil || n != 1 || len(b.sent) != 1 || b.sent["question/q-1"] != "email" {
		t.Fatalf("sent %d, recorded %v, %v", n, b.sent, err)
	}
	if n, _ := deliver.Pass(context.Background(), b, m, time.Now(), 2); n != 1 || b.sent["question/q-3"] != "email" {
		t.Fatalf("second pass sent %d, recorded %v", n, b.sent)
	}
}

// A reminder comes once, a day before the due date, or halfway there when
// that is closer; a question due within the hour it was asked gets none.
func TestAReminderComesBeforeTheDueDate(t *testing.T) {
	t.Parallel()
	asked := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		due  time.Duration
		want time.Duration // after asked; 0: none
	}{
		{7 * 24 * time.Hour, 6 * 24 * time.Hour},
		{48 * time.Hour, 24 * time.Hour},
		{10 * time.Hour, 5 * time.Hour},
		{59 * time.Minute, 0},
	} {
		at, ok := deliver.RemindAt(asked, asked.Add(tc.due))
		if ok != (tc.want != 0) || ok && !at.Equal(asked.Add(tc.want)) {
			t.Errorf("due in %v: reminded at %v (%v), want %v later", tc.due, at, ok, tc.want)
		}
	}
	if _, ok := deliver.RemindAt(asked, time.Time{}); ok {
		t.Error("a question without a due date is reminded")
	}
}

// Who asks is said the same way everywhere: the owner's workflow, or the
// person's own.
func TestAskedByNamesTheOwnersWorkflow(t *testing.T) {
	t.Parallel()
	if got := deliver.AskedBy("Alice", "Talk", false); got != "Alice's workflow Talk asks:" {
		t.Errorf("someone else's: %q", got)
	}
	if got := deliver.AskedBy("Alice", "Talk", true); got != "Your workflow Talk asks:" {
		t.Errorf("their own: %q", got)
	}
}
