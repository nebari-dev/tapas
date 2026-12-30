package appmcp

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
)

// memKeys is a KeyStore in memory, shared by the Identities of one test as
// the meta table is by replicas.
type memKeys struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKeys) Meta(_ context.Context, key string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[key]
	if !ok {
		return "", store.ErrNotFound
	}
	return v, nil
}

func (k *memKeys) AddMeta(_ context.Context, key, value string) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]string{}
	}
	if _, ok := k.m[key]; ok {
		return false, nil
	}
	k.m[key] = value
	return true, nil
}

func (k *memKeys) SwapMeta(_ context.Context, key, was, value string) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m[key] != was {
		return false, nil
	}
	k.m[key] = value
	return true, nil
}

func newSeal(t *testing.T) tink.AEAD {
	t.Helper()
	k, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var bob = authz.Principal{ID: "bob-1", Username: "bob", Email: "bob@example.com", DisplayName: "Bob", Groups: []string{"staff"}}

// An identity is good for the app it names, for a minute, and only as it
// was signed.
func TestIdentityIsForOneAppAndLastsAMinute(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	id := &Identity{Issuer: "https://platform.example.com", Now: func() time.Time { return now }}
	const notes, other = "https://platform.example.com/u/alice/notes/", "https://platform.example.com/u/alice/other/"
	tok, err := id.Mint(ctx, notes, bob)
	if err != nil {
		t.Fatal(err)
	}
	who, err := id.verify(ctx, tok, notes)
	if err != nil || who.Subject != bob.ID || who.Email != bob.Email || who.Name != bob.DisplayName || len(who.Groups) != 1 {
		t.Fatalf("verify: %+v %v", who, err)
	}
	if _, err := id.verify(ctx, tok, other); err == nil {
		t.Fatal("another app took it")
	}
	stranger := &Identity{Now: id.Now}
	if forged, _ := stranger.Mint(ctx, notes, bob); forged != "" {
		if _, err := id.verify(ctx, forged, notes); err == nil {
			t.Fatal("a token signed by another key was taken")
		}
	}
	parts := strings.Split(tok, ".")
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	widened := strings.Replace(string(body), bob.ID, "alice-1", 1)
	if _, err := id.verify(ctx, parts[0]+"."+base64.RawURLEncoding.EncodeToString([]byte(widened))+"."+parts[2], notes); err == nil {
		t.Fatal("a changed token was taken")
	}
	now = now.Add(IdentityTTL)
	if _, err := id.verify(ctx, tok, notes); err == nil {
		t.Fatal("an expired token was taken")
	}
	if _, err := id.Mint(ctx, notes, authz.Principal{Anonymous: true}); err == nil {
		t.Fatal("signed an identity for nobody")
	}
}

// Replicas over one database sign with one key; a stored key the sealing
// key no longer opens is replaced.
func TestEveryReplicaSignsWithTheSameKey(t *testing.T) {
	ctx := context.Background()
	keys, seal := &memKeys{}, newSeal(t)
	a, b := &Identity{Keys: keys, Seal: seal}, &Identity{Keys: keys, Seal: seal}
	tok, err := a.Mint(ctx, "https://platform.example.com/u/alice/notes/", bob)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.verify(ctx, tok, "https://platform.example.com/u/alice/notes/"); err != nil {
		t.Fatalf("the other replica refused it: %v", err)
	}
	stored, _ := keys.Meta(ctx, keyName)

	resealed := &Identity{Keys: keys, Seal: newSeal(t)}
	pub, err := resealed.PublicKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := a.PublicKeys(ctx)
	if pub[0].X == old[0].X {
		t.Fatal("the key that no longer opens was kept")
	}
	if now, _ := keys.Meta(ctx, keyName); now == stored {
		t.Fatal("the replaced key was not stored")
	}
}
