package store_test

import (
	"errors"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var bob = model.Actor{Person: "bob"}

func yes(person, plan string) store.AppCallConsent {
	return store.AppCallConsent{Person: person, App: "a-1", AppName: "Team board", AppOwner: "alice", Plan: plan}
}

// A person's yes to an app's calls is kept for that app and the plan they
// agreed to; agreeing again replaces it, and taking it back removes it.
// Each is audited, and nobody else's yes is touched.
func TestAPersonsYesToAnAppsCalls(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := s.AppCallConsents()
	if _, err := c.Get(ctx, "bob", "a-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("before agreeing: %v", err)
	}
	if err := c.Agree(ctx, bob, yes("bob", "plan-7")); err != nil {
		t.Fatal(err)
	}
	if err := c.Agree(ctx, model.Actor{Person: "carol"}, yes("carol", "plan-7")); err != nil {
		t.Fatal(err)
	}
	if err := c.Agree(ctx, bob, yes("bob", "plan-8")); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx, "bob", "a-1")
	if err != nil || got.Plan != "plan-8" || got.AppName != "Team board" || got.AppOwner != "alice" || got.AgreedAt.IsZero() {
		t.Fatalf("consent %+v, %v", got, err)
	}
	list, err := c.List(ctx, "bob")
	if err != nil || len(list) != 1 || list[0].App != "a-1" {
		t.Fatalf("list %+v, %v", list, err)
	}
	gone, err := c.Withdraw(ctx, bob, "bob", "a-1")
	if err != nil || !gone {
		t.Fatalf("withdraw %v, %v", gone, err)
	}
	if again, _ := c.Withdraw(ctx, bob, "bob", "a-1"); again {
		t.Fatal("withdrew twice")
	}
	if _, err := c.Get(ctx, "bob", "a-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("after withdrawing: %v", err)
	}
	if _, err := c.Get(ctx, "carol", "a-1"); err != nil {
		t.Fatalf("carol's yes: %v", err)
	}
	events, _ := s.Audit().List(ctx, 10)
	var actions []string
	for _, e := range events {
		actions = append(actions, e.Action)
	}
	want := map[string]int{"app.call_consent.agree": 3, "app.call_consent.withdraw": 1}
	for _, a := range actions {
		want[a]--
	}
	for a, n := range want {
		if n != 0 {
			t.Errorf("%s audited %d times too few, rows %v", a, n, actions)
		}
	}
}

// Every yes of a person who is removed goes, audited once with how many;
// other people's stay, and someone with none leaves no row.
func TestEveryYesOfARemovedPersonGoes(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := s.AppCallConsents()
	other := yes("bob", "plan-9")
	other.App = "a-2"
	for _, y := range []store.AppCallConsent{yes("bob", "plan-7"), other, yes("carol", "plan-7")} {
		if err := c.Agree(ctx, bob, y); err != nil {
			t.Fatal(err)
		}
	}
	cli := model.Actor{System: model.SystemCLI}
	for _, want := range []int64{2, 0} {
		if n, err := c.DeleteFor(ctx, cli, "bob"); err != nil || n != want {
			t.Fatalf("deleted %d, %v, want %d", n, err, want)
		}
	}
	if left, err := c.List(ctx, "bob"); err != nil || len(left) != 0 {
		t.Fatalf("left %+v, %v", left, err)
	}
	if left, err := c.List(ctx, "carol"); err != nil || len(left) != 1 {
		t.Fatalf("carol's %+v, %v", left, err)
	}
	events, err := s.Audit().List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var rows []store.AuditEvent
	for _, e := range events {
		if e.Action == "app.call_consent.withdraw" {
			rows = append(rows, e)
		}
	}
	if len(rows) != 1 || rows[0].ObjectOwner != "bob" || string(rows[0].Detail) != `{"consents":2}` {
		t.Fatalf("audit %+v", rows)
	}
}
