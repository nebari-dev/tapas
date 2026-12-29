package agenttoken

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

const issuer = "https://idp.example"

// confirmer answers ConfirmOffline with what the test sets.
type confirmer struct {
	*fakeMinter
	claims identity.Claims
	keep   string
	err    error
	asked  []string
}

func (c *confirmer) ConfirmOffline(_ context.Context, offline string) (identity.Claims, string, error) {
	c.asked = append(c.asked, offline)
	return c.claims, c.keep, c.err
}

// A person who never opens the browser stays confirmed while the provider
// vouches for them, and only then.
func TestConfirmAll(t *testing.T) {
	alice := identity.Claims{Issuer: issuer, Subject: "sub-alice", Groups: []string{"new"}}
	for name, tc := range map[string]struct {
		claims     identity.Claims
		keep       string
		err        error
		stored     string // the offline token kept; "" when it went
		groups     []string
		live, gone bool // confirmed just now; paused at once
	}{
		"vouched for":            {alice, "off-1", nil, "off-1", []string{"new"}, true, false},
		"with a rotated token":   {alice, "off-2", nil, "off-2", []string{"new"}, true, false},
		"disabled":               {identity.Claims{}, "", authprovider.ErrRevoked, "", nil, false, true},
		"only the token ran out": {identity.Claims{}, "", authprovider.ErrExpired, "", []string{"old"}, false, false},
		"the provider is down":   {identity.Claims{}, "", authprovider.ErrUnavailable, "off-1", []string{"old"}, false, false},
		"another person's token": {identity.Claims{Issuer: issuer, Subject: "sub-bob", Groups: []string{"new"}}, "off-1", nil, "off-1", []string{"old"}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, ctx := newFixture(t), context.Background()
			people := f.db.People(store.IDRange{First: 100000, Last: 199999})
			var person model.Person
			for _, n := range []string{"bob", "alice"} {
				p, err := people.Ensure(ctx, store.Claims{Issuer: issuer, Subject: "sub-" + n, Username: n, Groups: []string{"old"}})
				if err != nil {
					t.Fatal(err)
				}
				person = p
			}
			f.collect(person.Name, "off-1")
			c := &confirmer{fakeMinter: f.m, claims: tc.claims, keep: tc.keep, err: tc.err}
			f.b.minter, f.b.people = c, people
			time.Sleep(5 * time.Millisecond) // the store dates to the millisecond
			if err := f.b.ConfirmAll(ctx); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(c.asked, []string{"off-1"}) {
				t.Errorf("asked with %q", c.asked)
			}
			if got := f.stored(person.Name); got != tc.stored {
				t.Errorf("stored %q, want %q", got, tc.stored)
			}
			if tc.stored != "" {
				f.noLease(person.Name)
			}
			now, err := people.ByName(ctx, person.Name)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(now.Groups, tc.groups) {
				t.Errorf("groups %q, want %q", now.Groups, tc.groups)
			}
			if now.LastLoginAt.After(person.LastLoginAt) != tc.live || (now.LastLoginAt.Unix() == 0) != tc.gone {
				t.Errorf("confirmed at %v, was %v", now.LastLoginAt, person.LastLoginAt)
			}
		})
	}
}

// A token the provider took lately is as good as one just collected.
func TestAConfirmedTokenDoesNotAge(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	people := f.db.People(store.IDRange{First: 100000, Last: 199999})
	p, err := people.Ensure(ctx, store.Claims{Issuer: issuer, Subject: "sub-alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	row := f.collect(p.Name, "off-1")
	f.b.minter = &confirmer{fakeMinter: f.m, claims: identity.Claims{Issuer: issuer, Subject: "sub-alice"}, keep: "off-1"}
	f.b.people = people
	time.Sleep(5 * time.Millisecond)
	if err := f.b.ConfirmAll(ctx); err != nil {
		t.Fatal(err)
	}
	got := f.row(p.Name)
	if !got.UpdatedAt.After(row.UpdatedAt) || !got.CollectedAt.Equal(row.CollectedAt) || got.Gen != row.Gen {
		t.Errorf("the row is %+v, was %+v", got, row)
	}
	old, err := f.rows.Expired(ctx, got.UpdatedAt)
	if err != nil || len(old) != 0 {
		t.Errorf("expired %v, %v", old, err)
	}
}
