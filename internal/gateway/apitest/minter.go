package apitest

import (
	"context"
	"time"

	"github.com/nebari-dev/javo/internal/ext/authprovider"
)

// ModelMinter is an identity provider's token exchange for Options.AgentTokens:
// the token it mints for a stored offline token is "model-token-" and that
// offline token, so a test can tell whose sign-in a call carried.
type ModelMinter struct{}

// Mint is authprovider.OfflineMinter.
func (ModelMinter) Mint(_ context.Context, offline, audience, _ string) (authprovider.Minted, error) {
	return authprovider.Minted{Token: "model-token-" + offline, Expires: time.Now().Add(time.Hour), Audience: []string{audience}}, nil
}

// RevokeOffline is authprovider.OfflineMinter.
func (ModelMinter) RevokeOffline(context.Context, string) error { return nil }
