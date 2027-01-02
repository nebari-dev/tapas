package oauth

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/vault"
)

// maxIdentity caps what a service calls an account, in characters, and its
// id for it.
const maxIdentity = 200

// idClaims is what identityOf reads of an ID token (OpenID Connect Core 1.0,
// section 2).
type idClaims struct {
	Issuer        string   `json:"iss"`
	Subject       string   `json:"sub"`
	Audience      audience `json:"aud"`
	Expiry        int64    `json:"exp"`
	Email         string   `json:"email"`
	EmailVerified *bool    `json:"email_verified"`
	Username      string   `json:"preferred_username"`
	Name          string   `json:"name"`
}

// audience is one client id, or several.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	err := json.Unmarshal(b, &many)
	*a = many
	return err
}

// identityOf is which account tok's answer says signed in: an ID token's
// subject at its issuer, with the email or the name it gives; or Slack's
// workspace and user. The zero Identity when it says neither. The answer
// comes from the token endpoint Tapas itself called, so the ID token's
// signature says nothing more (OpenID Connect Core 1.0, section 3.1.3.7); it
// must be for client, not expired at now, and from issuer when that is
// known. What the service says is shown to people and agents, so it is cut
// to visible characters and maxIdentity.
func identityOf(tok *oauth2.Token, client, issuer string, now time.Time) vault.Identity {
	if raw, _ := tok.Extra("id_token").(string); raw != "" {
		c, ok := claimsOf(raw)
		if !ok || c.Issuer == "" || c.Subject == "" || issuer != "" && c.Issuer != issuer || !slices.Contains(c.Audience, client) || c.Expiry <= now.Unix() {
			return vault.Identity{}
		}
		name := c.Email
		if name == "" || c.EmailVerified != nil && !*c.EmailVerified {
			if name = c.Username; name == "" {
				name = c.Name
			}
		}
		return identity(c.Issuer+" "+c.Subject, name)
	}
	if a := accountOf(tok); a != (vault.Account{}) {
		team, _ := tok.Extra("team").(map[string]any)
		name, _ := team["name"].(string)
		if name == "" {
			name = a.Team
		}
		return identity(a.Team+" "+a.User, name+", user "+a.User)
	}
	return vault.Identity{}
}

// identity is id with name; none when id is too long to keep whole, since a
// cut one could be another account's.
func identity(id, name string) vault.Identity {
	if len(id) > maxIdentity {
		return vault.Identity{}
	}
	r := []rune(strings.TrimSpace(connectors.Visible(name)))
	if len(r) > maxIdentity {
		r = append(r[:maxIdentity], '…')
	}
	return vault.Identity{ID: id, Name: string(r)}
}

// claimsOf reads the claims of the ID token raw, a compact JWS.
func claimsOf(raw string) (idClaims, bool) {
	var c idClaims
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return c, false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	return c, err == nil && json.Unmarshal(b, &c) == nil
}
