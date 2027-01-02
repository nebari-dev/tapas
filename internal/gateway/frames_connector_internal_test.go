//go:build !local

package gateway

import (
	"context"
	"testing"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
)

// pickingTokens is a vault whose calls go through the shared connection,
// recording what it was asked to replace.
type pickingTokens struct{ replaced []connectors.Connection }

func (*pickingTokens) Token(context.Context, connectors.Connector, string) (string, error) {
	return "own", nil
}

func (*pickingTokens) TokenVia(context.Context, connectors.Connector, connectors.Caller, connectors.Pick) (string, connectors.Connection, error) {
	return "team", connectors.Connection{ID: "sc-1", Header: "X-Api-Key"}, nil
}

func (p *pickingTokens) InvalidateVia(_ context.Context, _ connectors.Connector, _ connectors.Caller, used connectors.Connection, _ string) error {
	p.replaced = append(p.replaced, used)
	return nil
}

// With Frames on, a connector other than Frames still gets the connection
// the vault picks for the caller, shared or their own, and a refused token
// is replaced on that connection.
func TestFramesTokensKeepTheVaultsPick(t *testing.T) {
	t.Parallel()
	base := &pickingTokens{}
	tokens := framesTokens{base: base, service: "frames"}
	conn := connectors.Connector{Slug: "fake"}
	caller := connectors.Caller{Principal: authz.Principal{ID: "alice"}}
	bearer, via, err := tokens.TokenVia(context.Background(), conn, caller, connectors.Pick{})
	if err != nil || bearer != "team" || !via.Shared() || via.Header != "X-Api-Key" {
		t.Fatalf("TokenVia = %q %+v %v", bearer, via, err)
	}
	if err := tokens.InvalidateVia(context.Background(), conn, caller, via, "team"); err != nil || len(base.replaced) != 1 || !base.replaced[0].Shared() {
		t.Fatalf("InvalidateVia = %v, replaced %+v", err, base.replaced)
	}
	if _, via, err := tokens.TokenVia(context.Background(), connectors.Connector{Slug: FramesConnectorSlug}, caller, connectors.Pick{}); err == nil || via.Shared() {
		t.Fatalf("Frames without a service token: %+v %v", via, err)
	}
	if err := tokens.InvalidateVia(context.Background(), connectors.Connector{Slug: FramesConnectorSlug}, caller, connectors.Connection{}, "x"); err == nil {
		t.Fatal("a refused Frames token was replaced")
	}
}
