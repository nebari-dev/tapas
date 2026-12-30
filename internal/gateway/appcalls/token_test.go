package appcalls_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/secrets"
)

func newTokens(t *testing.T, now *time.Time) *appcalls.Tokens {
	t.Helper()
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return &appcalls.Tokens{Seal: key, Now: func() time.Time { return *now }}
}

var bobOnBoard = appcalls.Claims{Person: "bob", Session: "s-1", App: "a-1", Plan: "plan-7"}

// A call token opens to what it was minted for while it lives, and to
// nothing after; it never starts as a platform token or a JSON Web Token
// does, so neither can be taken for the other.
func TestACallTokenLivesBriefly(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	tokens := newTokens(t, &now)
	raw, err := tokens.Mint(bobOnBoard)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, appcalls.TokenPrefix) || strings.HasPrefix(raw, "javo_") || strings.Count(raw, ".") != 0 {
		t.Fatalf("token %q", raw)
	}
	got, err := tokens.Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Person != "bob" || got.Session != "s-1" || got.App != "a-1" || got.Plan != "plan-7" {
		t.Fatalf("claims %+v", got)
	}
	now = now.Add(appcalls.TokenTTL)
	if _, err := tokens.Open(raw); err == nil {
		t.Fatal("a token past its lifetime opened")
	}
}

// Only a token this gateway minted opens: not one sealed with another
// key, cut, changed or without its prefix.
func TestOnlyACallTokenMintedHereOpens(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	tokens, other := newTokens(t, &now), newTokens(t, &now)
	raw, err := tokens.Mint(bobOnBoard)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := other.Mint(bobOnBoard)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimPrefix(raw, appcalls.TokenPrefix)
	flipped := []byte(body)
	flipped[len(flipped)/2] ^= 1
	for name, tok := range map[string]string{
		"another key":    elsewhere,
		"cut":            raw[:len(raw)-4],
		"changed":        appcalls.TokenPrefix + string(flipped),
		"without prefix": body,
		"empty":          "",
		"a platform one": "javo_abc_def",
	} {
		if _, err := tokens.Open(tok); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
}
