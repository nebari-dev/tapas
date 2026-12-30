package appcalls_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/model"
)

// An app gets a call token, for the person and their session, and where to
// call, only while app calls are on, its owner approved its calls and a
// person is signed in.
func TestOnlyAnApprovedAppGetsACallTokenForASignedInPerson(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	tokens := newTokens(t, &now)
	m := &appcalls.Minter{Enabled: true, Tokens: tokens, PublicURL: "https://tapas.example.org/"}
	granted := &model.App{ID: "a-1", Connectors: &model.AppConnectors{Plan: "plan-7"}}
	bob := authz.Principal{ID: "bob"}

	h := m.Headers(granted, bob, "s-1")
	if h.Get(appcalls.URLHeader) != "https://tapas.example.org"+appcalls.Route {
		t.Fatalf("headers %v", h)
	}
	c, err := tokens.Open(h.Get(appcalls.TokenHeader))
	if err != nil || c.Person != "bob" || c.Session != "s-1" || c.App != "a-1" || c.Plan != "plan-7" {
		t.Fatalf("claims %+v, %v", c, err)
	}
	for name, h := range map[string]http.Header{
		"not approved": m.Headers(&model.App{ID: "a-1"}, bob, "s-1"),
		"nobody":       m.Headers(granted, authz.Principal{Anonymous: true}, ""),
		"no session":   m.Headers(granted, bob, ""),
		"off":          (&appcalls.Minter{Tokens: tokens}).Headers(granted, bob, "s-1"),
	} {
		if h.Get(appcalls.TokenHeader) != "" {
			t.Errorf("%s: a token", name)
		}
	}
}
