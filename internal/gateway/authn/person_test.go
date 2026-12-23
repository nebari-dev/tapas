package authn_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A person acted for outside a browser (a Slack message) is who a personal
// token of theirs is: their groups from their last sign-in, never an
// admin's roles, and nobody once that sign-in is older than GroupsMaxAge.
func TestPersonContextIsThePersonAsATokenOfTheirsIs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	people := db.People(store.IDRange{First: 100000, Last: 199999})
	bob, err := people.Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "u-bob", Username: "bob", Groups: []string{"sales", "admins"}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := &authn.Authenticator{People: people, GroupsMaxAge: 30 * 24 * time.Hour, Clock: func() time.Time { return now }}
	got, err := a.PersonContext(ctx, bob.Name)
	if err != nil {
		t.Fatal(err)
	}
	p := authn.User(got)
	if p.ID != bob.Name || len(p.Groups) != 2 || !p.MemberOnly || authn.ViaToken(got) || authn.ViaAppToken(got) || authn.Actor(got).Person != bob.Name {
		t.Fatalf("PersonContext = %+v", p)
	}
	if _, err := a.PersonContext(ctx, "nobody-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unknown person: %v, want ErrNotFound", err)
	}
	now = now.Add(31 * 24 * time.Hour)
	if _, err := a.PersonContext(ctx, bob.Name); !errors.Is(err, authn.ErrSignInAgain) {
		t.Fatalf("a sign-in older than GroupsMaxAge: %v, want ErrSignInAgain", err)
	}
}
