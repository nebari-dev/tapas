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

// idClaims is what accountOf reads of an ID token (OpenID Connect Core 1.0,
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

// accountOf is the account tok's answer says signed in, and what a person
// knows it by: team.id with authed_user.id (Slack's oauth.v2.access) or
// user_id (oauth.v2.user.access), else an ID token's issuer and subject with
// the email or the name it gives. The zero Account when it says neither. The
// answer comes from the token endpoint Tapas itself called over TLS with the
// code, so it is the account that signed in and the ID token's signature says
// nothing more (OpenID Connect Core 1.0, section 3.1.3.7); it must be for
// client, not expired at now, and from issuer when that is known. An issuer
// is kept without its https://, which some leave out (Google says either).
// The name is shown to people and agents, so it is cut to visible characters
// and maxIdentity; an id too long to keep whole is none, since a cut one
// could be another account's.
func accountOf(tok *oauth2.Token, client, issuer string, now time.Time) (vault.Account, string) {
	a, name := teamAccount(tok)
	if a == (vault.Account{}) {
		a, name = idTokenAccount(tok, client, issuer, now)
	}
	if a.ID() == "" || len(a.ID()) > maxIdentity {
		return vault.Account{}, ""
	}
	r := []rune(strings.TrimSpace(connectors.Visible(name)))
	if len(r) > maxIdentity {
		r = append(r[:maxIdentity], '…')
	}
	return a, string(r)
}

func teamAccount(tok *oauth2.Token) (vault.Account, string) {
	str := func(v any) string { s, _ := v.(string); return s }
	field := func(v any, k string) string { m, _ := v.(map[string]any); return str(m[k]) }
	a := vault.Account{Team: field(tok.Extra("team"), "id"), User: field(tok.Extra("authed_user"), "id")}
	if a.User == "" {
		a.User = str(tok.Extra("user_id"))
	}
	if a.ID() == "" {
		return vault.Account{}, ""
	}
	team := field(tok.Extra("team"), "name")
	if team == "" {
		team = a.Team
	}
	return a, team + ", user " + a.User
}

func idTokenAccount(tok *oauth2.Token, client, issuer string, now time.Time) (vault.Account, string) {
	raw, _ := tok.Extra("id_token").(string)
	c, ok := claimsOf(raw)
	if !ok || issuer != "" && c.Issuer != issuer || !slices.Contains(c.Audience, client) || c.Expiry <= now.Unix() {
		return vault.Account{}, ""
	}
	name := c.Email
	if name == "" || c.EmailVerified != nil && !*c.EmailVerified {
		if name = c.Username; name == "" {
			name = c.Name
		}
	}
	return vault.Account{Team: strings.TrimPrefix(c.Issuer, "https://"), User: c.Subject}, name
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
