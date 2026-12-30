// Package appidentity signs the short-lived identity an app is sent with
// each call of one of its tools (internal/appmcp), and publishes the key
// apps check it with. It holds no MCP code, so a binary built with the tag
// local carries it to answer the keys route.
package appidentity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/store"
)

// TTL is how long the identity an app is sent works: one call.
const TTL = 60 * time.Second

// KeysRoute is where an app reads the public key its callers' identities
// are signed with, as a JSON Web Key Set (RFC 7517). It is public: the key
// proves nothing to anyone but an app that checks a token against it.
const KeysRoute = "/api/app-identity/keys"

// KeyStore keeps the signing key, sealed, for every gateway replica: the
// store's meta table in production.
type KeyStore interface {
	Meta(ctx context.Context, key string) (string, error)
	AddMeta(ctx context.Context, key, value string) (bool, error)
	SwapMeta(ctx context.Context, key, was, value string) (bool, error)
}

// Identity signs the token that tells an app who calls one of its tools: a
// JSON Web Token (RFC 7519) signed with Ed25519 (alg EdDSA), whose audience
// is the app's own address, issued by Issuer, lasting TTL. Its
// subject is the caller's stable name (the X-Tapas-Id an app sees on a
// page), with their username, email, name and groups.
//
// It is useless anywhere else: the platform's API and MCP endpoint take
// only their own tokens (and, on /mcp, the identity provider's), never one
// signed by this key; and another app that checks the audience refuses it.
// The gateway sends it only to the app it names. The key is one for all
// replicas, kept in Keys sealed with Seal so a copy of the database cannot
// sign; without either, a key made at start and kept in memory (tests, one
// replica).
type Identity struct {
	Issuer string
	Keys   KeyStore
	Seal   tink.AEAD
	Now    func() time.Time

	mu  sync.Mutex
	key ed25519.PrivateKey
}

// keyName is the meta key of the sealed signing key.
const keyName = "app-identity-key"

// sealContext binds the sealed key to its use.
var sealContext = []byte("javo app identity key v1")

func (i *Identity) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

// signingKey is the key, read once: the one stored, made and stored when
// there is none. A stored key that does not open (the sealing key changed)
// is replaced, once, by whichever replica gets there first.
func (i *Identity) signingKey(ctx context.Context) (ed25519.PrivateKey, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.key != nil {
		return i.key, nil
	}
	if i.Keys == nil || i.Seal == nil {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		i.key = k
		return k, nil
	}
	for range 3 {
		stored, err := i.Keys.Meta(ctx, keyName)
		switch {
		case errors.Is(err, store.ErrNotFound):
			fresh, err := i.sealNew()
			if err != nil {
				return nil, err
			}
			if _, err := i.Keys.AddMeta(ctx, keyName, fresh); err != nil {
				return nil, err
			}
			continue // read what won
		case err != nil:
			return nil, err
		}
		if k, err := i.open(stored); err == nil {
			i.key = k
			return k, nil
		}
		slog.Warn("app_identity.key_replaced", "reason", "the stored key does not open with the sessions key")
		fresh, err := i.sealNew()
		if err != nil {
			return nil, err
		}
		if _, err := i.Keys.SwapMeta(ctx, keyName, stored, fresh); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("appidentity: the identity key could not be read")
}

// sealNew is a new key, sealed.
func (i *Identity) sealNew() (string, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return "", err
	}
	ct, err := i.Seal.Encrypt(seed, sealContext)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ct), nil
}

func (i *Identity) open(stored string) (ed25519.PrivateKey, error) {
	ct, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return nil, err
	}
	seed, err := i.Seal.Decrypt(ct, sealContext)
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("appidentity: the stored key has the wrong size")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// kid names a public key: the start of its hash.
func kid(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

// Claims is what a token says of its caller.
type Claims struct {
	Issuer   string   `json:"iss"`
	Audience string   `json:"aud"`
	Subject  string   `json:"sub"`
	Issued   int64    `json:"iat"`
	Expires  int64    `json:"exp"`
	ID       string   `json:"jti"`
	Username string   `json:"preferred_username,omitempty"`
	Email    string   `json:"email,omitempty"`
	Name     string   `json:"name,omitempty"`
	Groups   []string `json:"groups"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

// Mint signs who's identity for the app at aud.
func (i *Identity) Mint(ctx context.Context, aud string, who authz.Principal) (string, error) {
	if who.ID == "" || who.Anonymous || aud == "" {
		return "", errors.New("appidentity: an identity needs a person and an app")
	}
	k, err := i.signingKey(ctx)
	if err != nil {
		return "", err
	}
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	now := i.now()
	groups := who.Groups
	if groups == nil {
		groups = []string{}
	}
	claims := Claims{
		Issuer: i.Issuer, Audience: aud, Subject: who.ID, Issued: now.Unix(), Expires: now.Add(TTL).Unix(),
		ID: base64.RawURLEncoding.EncodeToString(jti), Username: who.Username, Email: who.Email, Name: who.DisplayName, Groups: groups,
	}
	head, _ := json.Marshal(jwtHeader{Alg: "EdDSA", Typ: "JWT", Kid: kid(k.Public().(ed25519.PublicKey))})
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signed := b64(head) + "." + b64(body)
	return signed + "." + b64(ed25519.Sign(k, []byte(signed))), nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Verify is what tok, signed by this key for aud and not expired, says.
func (i *Identity) Verify(ctx context.Context, tok, aud string) (Claims, error) {
	bad := func(why string) (Claims, error) {
		return Claims{}, fmt.Errorf("appidentity: identity refused: %s", why)
	}
	k, err := i.signingKey(ctx)
	if err != nil {
		return Claims{}, err
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return bad("not a JWT")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(k.Public().(ed25519.PublicKey), []byte(parts[0]+"."+parts[1]), sig) {
		return bad("signature")
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return bad("body")
	}
	var c Claims
	if err := json.Unmarshal(body, &c); err != nil {
		return bad("body")
	}
	if subtle.ConstantTimeCompare([]byte(c.Audience), []byte(aud)) != 1 {
		return bad("audience")
	}
	if i.now().Unix() >= c.Expires {
		return bad("expired")
	}
	return c, nil
}

// JWK is a public key as a JSON Web Key (RFC 8037's OKP form).
type JWK struct {
	Kty string `json:"kty" enum:"OKP"`
	Crv string `json:"crv" enum:"Ed25519"`
	X   string `json:"x" doc:"The public key, base64url without padding"`
	Kid string `json:"kid"`
	Use string `json:"use" enum:"sig"`
	Alg string `json:"alg" enum:"EdDSA"`
}

// PublicKeys is the key set apps check identities with.
func (i *Identity) PublicKeys(ctx context.Context) ([]JWK, error) {
	k, err := i.signingKey(ctx)
	if err != nil {
		return nil, err
	}
	pub := k.Public().(ed25519.PublicKey)
	return []JWK{{Kty: "OKP", Crv: "Ed25519", X: b64(pub), Kid: kid(pub), Use: "sig", Alg: "EdDSA"}}, nil
}
