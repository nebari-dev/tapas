package appcalls

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"
)

// TokenPrefix starts every call token. It is not a platform token's
// ("javo_"), which every other API and /mcp take, and a call token holds no
// dot, so it is never a JSON Web Token either (such as the identity that
// tells an app who calls one of its tools): no route takes one in place of
// the other.
const TokenPrefix = "tapas-call_"

// TokenTTL is how long a call token works. The app proxy mints a fresh one
// with each request the person sends the app, so a request's work has it
// for that long and no longer.
const TokenTTL = 2 * time.Minute

// TokenHeader is the request header the app proxy sends an app a call token
// in, and URLHeader the one that says where to make the calls. Both are
// under the viewer headers' prefix, which the proxy drops from what the
// client sends.
const (
	TokenHeader = "X-Tapas-Call-Token"
	URLHeader   = "X-Tapas-Call-Url"
)

// Route is where an app makes its calls with a call token.
const Route = "/api/app-calls"

// tokenContext binds a sealed call token to its use: a value sealed with
// the same key for anything else (a route cookie) does not open as one.
var tokenContext = []byte("tapas app call token v1")

// Claims is what a call token says: the person using the app, the ID of
// their ui session, the app's row id and the plan its owner approved its
// calls in, when the proxy minted it.
type Claims struct {
	Person  string `json:"p"`
	Session string `json:"s"`
	App     string `json:"a"`
	Plan    string `json:"g"`
	Expires int64  `json:"e"`
}

// ErrToken is a call token that does not open: not one, sealed with another
// key or for another use, changed, or past its lifetime.
var ErrToken = errors.New("appcalls: not a live call token")

// Tokens mints and opens call tokens: sealed (tink AEAD), so an app can
// neither read nor make one, and short lived. Seal is the sessions key,
// which every replica has.
type Tokens struct {
	Seal tink.AEAD
	Now  func() time.Time
}

func (t *Tokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Mint is a call token for c, lasting TokenTTL from now.
func (t *Tokens) Mint(c Claims) (string, error) {
	c.Expires = t.now().Add(TokenTTL).Unix()
	plain, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sealed, err := t.Seal.Encrypt(plain, tokenContext)
	if err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open is what raw, a call token, says; ErrToken for any that is not live.
func (t *Tokens) Open(raw string) (Claims, error) {
	body, ok := strings.CutPrefix(raw, TokenPrefix)
	if !ok {
		return Claims{}, ErrToken
	}
	sealed, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return Claims{}, ErrToken
	}
	plain, err := t.Seal.Decrypt(sealed, tokenContext)
	if err != nil {
		return Claims{}, ErrToken
	}
	var c Claims
	if json.Unmarshal(plain, &c) != nil || c.Person == "" || c.Session == "" || c.App == "" || c.Plan == "" {
		return Claims{}, ErrToken
	}
	if !t.now().Before(time.Unix(c.Expires, 0)) {
		return Claims{}, ErrToken
	}
	return c, nil
}
