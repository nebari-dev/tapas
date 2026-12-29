package authoidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/features/authoidc"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// mintFixture is a ready provider for a confidential client and a live
// offline token at the fake provider.
func mintFixture(t *testing.T, timeout time.Duration) (*fixture, string) {
	t.Helper()
	return mintFixtureWith(t, timeout, nil)
}

// mintFixtureWith is mintFixture with before applied to the fake provider
// once it holds the client secret and before discovery.
func mintFixtureWith(t *testing.T, timeout time.Duration, before func(*op)) (*fixture, string) {
	t.Helper()
	o := newOP(t)
	secret := "secret-" + rand.Text()
	file := filepath.Join(t.TempDir(), "client-secret")
	if err := os.WriteFile(file, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.set(func() { o.clientSecret, o.issued = secret, append(o.issued, secret) })
	if before != nil {
		o.set(func() { before(o) })
	}
	c := oidcConfig(o)
	c.ClientSecretFile = file
	f := newFixtureFor(t, o, c, &http.Client{Timeout: timeout})
	f.waitReady()
	return f, o.offline()
}

// captureLogs sends the default logger to a buffer for the test.
func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	var buf lockedBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// noSecretIn fails the test when any value the provider handed out (tokens,
// the client secret, error bodies) is in text.
func noSecretIn(t *testing.T, o *op, what, text string) {
	t.Helper()
	o.mu.Lock()
	issued := slices.Clone(o.issued)
	o.mu.Unlock()
	if len(issued) == 0 {
		t.Fatal("test provider issued nothing")
	}
	for _, secret := range issued {
		if strings.Contains(text, secret) {
			t.Fatalf("a token, secret or response body is in the %s: %.12s...", what, secret)
		}
	}
}

func TestMintRefreshesThenExchangesWithTheFormValues(t *testing.T) {
	for _, tc := range []struct {
		name, audience, scope string
	}{
		{"the service's audience scope", "frames", "openid email frames-audience"},
		{"the default scope", "frames", "openid email"},
		{"another audience", "other-service", "openid email other-audience"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, offline := mintFixture(t, 2*time.Second)
			m, err := f.p.Mint(context.Background(), offline, tc.audience, tc.scope)
			if err != nil {
				t.Fatal(err)
			}
			o := f.op
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.refreshes != 1 || len(o.exchanges) != 1 {
				t.Fatalf("%d refreshes and %d exchanges, want 1 and 1", o.refreshes, len(o.exchanges))
			}
			x := o.exchanges[0]
			want := map[string]string{
				"grant_type":         "urn:ietf:params:oauth:grant-type:token-exchange",
				"subject_token":      o.lastAccess,
				"subject_token_type": "urn:ietf:params:oauth:token-type:access_token",
				"audience":           tc.audience,
				"scope":              tc.scope,
			}
			for k, v := range want {
				if got := x[k]; len(got) != 1 || got[0] != v {
					t.Errorf("exchange form %s = %q, want %q", k, got, v)
				}
			}
			if _, ok := x["client_secret"]; ok {
				t.Error("the client secret is in the exchange form; it goes in the Authorization header")
			}
			if m.Token == "" || !slices.Contains(o.issued, m.Token) {
				t.Fatalf("minted token %.12q is not the one the exchange issued", m.Token)
			}
			if !slices.Equal(m.Audience, []string{tc.audience}) {
				t.Errorf("audience %q, want [%q]", m.Audience, tc.audience)
			}
			// The fake issues tokens with exp an hour after iat.
			if d := time.Until(m.Expires); d < 59*time.Minute || d > time.Hour {
				t.Errorf("expires in %v, want the issued exp, an hour from now", d)
			}
			if m.Offline == "" || m.Offline == offline || m.Offline != o.refresh {
				t.Errorf("offline token to keep is not the rotated one")
			}
		})
	}
}

// A provider that does not rotate leaves the token Mint was given as the one
// to keep.
func TestMintKeepsTheGivenOfflineTokenWhenNotRotated(t *testing.T) {
	f, offline := mintFixture(t, 2*time.Second)
	f.op.set(func() { f.op.refreshNoRotate = true })
	m, err := f.p.Mint(context.Background(), offline, "frames", "openid email")
	if err != nil {
		t.Fatal(err)
	}
	if m.Offline != offline {
		t.Fatal("the offline token to keep is not the one given")
	}
}

// Mint does not judge aud (the broker does): it returns it as issued.
func TestMintReturnsTheAudienceAsIssued(t *testing.T) {
	for _, tc := range []struct {
		name string
		aud  any
		want []string
	}{
		{"a string", "frames", []string{"frames"}},
		{"a one-element array", []string{"frames"}, []string{"frames"}},
		{"an array with another audience", []string{"frames", "account"}, []string{"frames", "account"}},
		{"another audience altogether", "other", []string{"other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, offline := mintFixture(t, 2*time.Second)
			f.op.set(func() { f.op.exchangeAud = tc.aud })
			m, err := f.p.Mint(context.Background(), offline, "frames", "openid email frames-audience")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(m.Audience, tc.want) {
				t.Fatalf("audience %q, want %q", m.Audience, tc.want)
			}
		})
	}
}

func TestMintBeforeDiscoveryIsUnavailable(t *testing.T) {
	o := newOP(t)
	o.set(func() { o.down = true })
	f := newFixtureFor(t, o, oidcConfig(o), &http.Client{Timeout: time.Second})
	m, err := f.p.Mint(context.Background(), "offline", "frames", "openid email")
	if !errors.Is(err, authprovider.ErrUnavailable) || m.Offline != "" {
		t.Fatalf("err %v, offline set %v", err, m.Offline != "")
	}
}

// ConfirmOffline says who the person is now, and tells a person who is gone
// from a token that is no good any more.
func TestConfirmOffline(t *testing.T) {
	refuse := func(reason string) func(*op) {
		return func(o *op) {
			o.refreshStatus, o.refreshError, o.refreshReason = http.StatusBadRequest, "invalid_grant", reason
		}
	}
	for name, tc := range map[string]struct {
		setup func(*op)
		want  error
	}{
		"vouched for":     {func(o *op) { o.refreshGroups = []string{"/org/ml"} }, nil},
		"disabled":        {refuse("User disabled"), authprovider.ErrRevoked},
		"session ended":   {refuse("Offline session not active"), authprovider.ErrExpired},
		"no reason given": {refuse(""), authprovider.ErrExpired},
		"no groups":       {func(*op) {}, authprovider.ErrUnavailable},
		"down": {func(o *op) {
			o.refreshStatus, o.refreshError = http.StatusServiceUnavailable, "temporarily_unavailable"
		}, authprovider.ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f, offline := mintFixture(t, 2*time.Second)
			f.op.set(func() { tc.setup(f.op) })
			c, keep, err := f.p.ConfirmOffline(context.Background(), offline)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
			if tc.want == nil && (c.Subject != "u-alice" || !slices.Equal(c.Groups, []string{"/org/ml"}) || keep == "") {
				t.Errorf("claims %+v, a token to keep: %v", c, keep != "")
			}
			if strings.Contains(fmt.Sprint(err), offline) {
				t.Error("the error holds the token")
			}
		})
	}
}

func TestMintFailures(t *testing.T) {
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		setup func(*op)
		want  error
		// refreshed: the refresh succeeded, so Offline must be set.
		refreshed bool
		exchanges int
	}{
		{"the refresh answers invalid_grant", func(o *op) {
			o.refreshStatus, o.refreshError = http.StatusBadRequest, "invalid_grant"
		}, authprovider.ErrRevoked, false, 0},
		{"the refresh answers another refusal", func(o *op) {
			o.refreshStatus, o.refreshError = http.StatusBadRequest, "invalid_client"
		}, authprovider.ErrUnavailable, false, 0},
		{"the refresh answers 503", func(o *op) {
			o.refreshStatus, o.refreshError = http.StatusServiceUnavailable, "temporarily_unavailable"
		}, authprovider.ErrUnavailable, false, 0},
		{"the refresh answers 500", func(o *op) {
			o.refreshStatus, o.refreshError = http.StatusInternalServerError, "server_error"
		}, authprovider.ErrUnavailable, false, 0},
		{"the refresh times out", func(o *op) { o.refreshDelay = 2 * time.Second }, authprovider.ErrUnavailable, false, 0},
		{"the refresh answers 302 to a page that answers 200", func(o *op) {
			o.refreshRedirect = http.StatusFound
		}, authprovider.ErrUnavailable, false, 0},
		{"the refresh answers 307 to a page that answers 200", func(o *op) {
			o.refreshRedirect = http.StatusTemporaryRedirect
		}, authprovider.ErrUnavailable, false, 0},
		{"the refreshed access token is not a JWT", func(o *op) { o.refreshAccessOpaque = true }, authprovider.ErrUnverifiable, true, 0},
		{"the exchange answers 400", func(o *op) {
			o.exchangeStatus, o.exchangeError = http.StatusBadRequest, "invalid_request"
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 403", func(o *op) {
			o.exchangeStatus, o.exchangeError = http.StatusForbidden, "access_denied"
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 401 for the client", func(o *op) {
			o.exchangeStatus, o.exchangeError = http.StatusUnauthorized, "invalid_client"
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 429", func(o *op) {
			o.exchangeStatus, o.exchangeError = http.StatusTooManyRequests, "slow_down"
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 500", func(o *op) {
			o.exchangeStatus, o.exchangeError = http.StatusInternalServerError, "server_error"
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 503", func(o *op) {
			o.exchangeStatus, o.exchangeError = http.StatusServiceUnavailable, "temporarily_unavailable"
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange times out", func(o *op) { o.exchangeDelay = 2 * time.Second }, authprovider.ErrUnavailable, true, 1},
		{"the exchange connection is closed without an answer", func(o *op) { o.exchangeHangUp = true }, authprovider.ErrUnavailable, true, 1},
		{"the exchange answers 302 to a page that answers 200", func(o *op) {
			o.exchangeRedirect = http.StatusFound
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 307 to a page that answers 200", func(o *op) {
			o.exchangeRedirect = http.StatusTemporaryRedirect
		}, authprovider.ErrExchangeRefused, true, 1},
		{"the exchange answers 200 with a body that is not JSON", func(o *op) { o.exchangeBody = "<html>ok</html>" }, authprovider.ErrUnverifiable, true, 1},
		{"the exchange answers 200 with no access token", func(o *op) { o.exchangeBody = `{"token_type":"Bearer"}` }, authprovider.ErrUnverifiable, true, 1},
		{"the issued token is not a JWT", func(o *op) { o.exchangeOpaque = true }, authprovider.ErrUnverifiable, true, 1},
		{"the issued token is signed with another key", func(o *op) { o.exchangeKey = otherKey }, authprovider.ErrUnverifiable, true, 1},
		{"the issued token is from another issuer", func(o *op) {
			o.exchangeMod = func(c map[string]any) { c["iss"] = "http://elsewhere.test/realms/x" }
		}, authprovider.ErrUnverifiable, true, 1},
		{"the issued token has expired", func(o *op) {
			o.exchangeMod = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }
		}, authprovider.ErrUnverifiable, true, 1},
		{"the issued token names another subject", func(o *op) { o.exchangeSub = "u-mallory" }, authprovider.ErrUnverifiable, true, 1},
		{"the issued token names no subject", func(o *op) {
			o.exchangeMod = func(c map[string]any) { delete(c, "sub") }
		}, authprovider.ErrUnverifiable, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			f, offline := mintFixture(t, 500*time.Millisecond)
			f.op.set(func() { tc.setup(f.op) })
			m, err := f.p.Mint(context.Background(), offline, "frames", "openid email frames-audience")
			if !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
			if m.Token != "" || m.Audience != nil || !m.Expires.IsZero() {
				t.Fatalf("a failed mint handed out a token: %+v", m.Audience)
			}
			f.op.mu.Lock()
			refreshed, exchanges, refreshes := f.op.refresh, len(f.op.exchanges), f.op.refreshes
			f.op.mu.Unlock()
			// One attempt: a failed refresh is not sent again (C2).
			if refreshes != 1 {
				t.Fatalf("%d refresh requests, want exactly 1", refreshes)
			}
			switch {
			case tc.refreshed && (m.Offline == "" || m.Offline != refreshed):
				t.Fatal("the refresh succeeded but the offline token to keep is not the rotated one")
			case !tc.refreshed && m.Offline != "":
				t.Fatal("the refresh failed but an offline token to keep was returned")
			}
			if exchanges != tc.exchanges {
				t.Fatalf("%d exchanges, want %d", exchanges, tc.exchanges)
			}
			f.op.mu.Lock()
			landings := f.op.landings
			f.op.mu.Unlock()
			if landings != 0 {
				t.Fatalf("a redirect was followed: the target got %d requests", landings)
			}
			noSecretIn(t, f.op, "error", err.Error())
			noSecretIn(t, f.op, "log", logs.String())
		})
	}
}

// A successful mint logs nothing that holds a token or the client secret.
func TestMintLogsHoldNoTokens(t *testing.T) {
	logs := captureLogs(t)
	f, offline := mintFixture(t, 2*time.Second)
	if _, err := f.p.Mint(context.Background(), offline, "frames", "openid email frames-audience"); err != nil {
		t.Fatal(err)
	}
	noSecretIn(t, f.op, "log", logs.String())
}

// RevokeOffline's answers under Q102: only a 2xx is final, and a provider with
// no revocation endpoint is a plain error; everything else is ErrUnavailable,
// naming the status when an answer came, so the broker keeps the row waiting.
func TestRevokeOfflineAnswers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*op)
		// notReady leaves discovery unfinished.
		notReady bool
		// want: nil, ErrUnavailable, or errPlain (an error that is not ErrUnavailable).
		want   error
		status int // the HTTP status the error text names; 0 for none
	}{
		{"200", nil, false, nil, 0},
		{"400", func(o *op) { o.revokeStatus = http.StatusBadRequest }, false, authprovider.ErrUnavailable, 400},
		{"401", func(o *op) { o.revokeStatus = http.StatusUnauthorized }, false, authprovider.ErrUnavailable, 401},
		{"401 for a wrong client secret", func(o *op) { o.clientSecret = "another-" + rand.Text() }, false, authprovider.ErrUnavailable, 401},
		{"403", func(o *op) { o.revokeStatus = http.StatusForbidden }, false, authprovider.ErrUnavailable, 403},
		{"429", func(o *op) { o.revokeStatus = http.StatusTooManyRequests }, false, authprovider.ErrUnavailable, 429},
		{"500", func(o *op) { o.revokeStatus = http.StatusInternalServerError }, false, authprovider.ErrUnavailable, 500},
		{"503", func(o *op) { o.revokeStatus = http.StatusServiceUnavailable }, false, authprovider.ErrUnavailable, 503},
		{"a closed connection", func(o *op) { o.revokeHangUp = true }, false, authprovider.ErrUnavailable, 0},
		{"a timeout", func(o *op) { o.revokeDelay = 2 * time.Second }, false, authprovider.ErrUnavailable, 0},
		{"discovery not finished", func(o *op) { o.down = true }, true, authprovider.ErrUnavailable, 0},
		{"no revocation_endpoint", func(o *op) { o.noRevocation = true }, false, errPlain, 0},
		{"a 302 to a page that answers 200", func(o *op) { o.revokeRedirect = http.StatusFound }, false, authprovider.ErrUnavailable, 302},
		{"a 307 to a page that answers 200", func(o *op) { o.revokeRedirect = http.StatusTemporaryRedirect }, false, authprovider.ErrUnavailable, 307},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			var f *fixture
			var offline string
			if tc.notReady {
				o := newOP(t)
				o.set(func() { tc.setup(o) })
				f = newFixtureFor(t, o, oidcConfig(o), &http.Client{Timeout: 500 * time.Millisecond})
				offline = o.offline()
			} else {
				f, offline = mintFixtureWith(t, 500*time.Millisecond, tc.setup)
			}
			err := f.p.RevokeOffline(context.Background(), offline)
			switch {
			case tc.want == nil:
				if err != nil {
					t.Fatalf("err %v, want nil", err)
				}
			case tc.want == errPlain:
				if err == nil || errors.Is(err, authprovider.ErrUnavailable) {
					t.Fatalf("err %v, want an error that is not ErrUnavailable", err)
				}
			default:
				if !errors.Is(err, tc.want) {
					t.Fatalf("err %v, want %v", err, tc.want)
				}
			}
			if want := "revocation endpoint answered " + strconv.Itoa(tc.status); tc.status != 0 && !strings.Contains(err.Error(), want) {
				t.Fatalf("err %q does not say %q", err, want)
			}
			f.op.mu.Lock()
			landings := f.op.landings
			f.op.mu.Unlock()
			if landings != 0 {
				t.Fatalf("a redirect was followed: the target got %d requests", landings)
			}
			if err != nil {
				noSecretIn(t, f.op, "error", err.Error())
			}
			noSecretIn(t, f.op, "log", logs.String())
		})
	}
}

// errPlain stands for "an error that is not ErrUnavailable" in the table.
var errPlain = errors.New("plain error")

// The revocation request is the one slice 1 sent to Keycloak: the offline
// token with token_type_hint=refresh_token, the client authenticated in the
// Authorization header, and afterwards the token no longer refreshes.
func TestRevokeOfflineSendsTheTokenWithClientAuthentication(t *testing.T) {
	f, offline := mintFixture(t, 2*time.Second)
	if err := f.p.RevokeOffline(context.Background(), offline); err != nil {
		t.Fatal(err)
	}
	o := f.op
	o.mu.Lock()
	revokes := slices.Clone(o.revokes)
	o.mu.Unlock()
	if len(revokes) != 1 {
		t.Fatalf("%d authenticated revocation requests, want 1", len(revokes))
	}
	r := revokes[0]
	if r.Get("token") != offline || r.Get("token_type_hint") != "refresh_token" {
		t.Errorf("revocation form token matches %v, token_type_hint %q", r.Get("token") == offline, r.Get("token_type_hint"))
	}
	if _, ok := r["client_secret"]; ok {
		t.Error("the client secret is in the revocation form; it goes in the Authorization header")
	}
	if _, err := f.p.Mint(context.Background(), offline, "frames", "openid email"); !errors.Is(err, authprovider.ErrRevoked) {
		t.Fatalf("Mint after the revocation: err %v, want ErrRevoked", err)
	}
}

// A public client names itself in the form, as in the exchange.
func TestRevokeOfflinePublicClientSendsItsID(t *testing.T) {
	o := newOP(t)
	f := newFixtureFor(t, o, oidcConfig(o), &http.Client{Timeout: 2 * time.Second})
	f.waitReady()
	offline := o.offline()
	if err := f.p.RevokeOffline(context.Background(), offline); err != nil {
		t.Fatal(err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.revokes) != 1 || o.revokes[0].Get("client_id") != opClientID || o.revokes[0].Get("token") != offline {
		t.Fatalf("revocation forms %d; want one with client_id %q and the token", len(o.revokes), opClientID)
	}
}

// Mint's refresh authenticates one way, in one attempt: a confidential client
// in the Authorization header with no secret in the form (as exchange and
// RevokeOffline do), a public client with its id in the form and no header.
func TestMintRefreshAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name         string
		confidential bool
	}{
		{"a confidential client", true},
		{"a public client", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f *fixture
			var offline string
			if tc.confidential {
				f, offline = mintFixture(t, 2*time.Second)
			} else {
				o := newOP(t)
				f = newFixtureFor(t, o, oidcConfig(o), &http.Client{Timeout: 2 * time.Second})
				f.waitReady()
				offline = o.offline()
			}
			if _, err := f.p.Mint(context.Background(), offline, "frames", "openid email"); err != nil {
				t.Fatal(err)
			}
			o := f.op
			o.mu.Lock()
			defer o.mu.Unlock()
			if len(o.refreshAuth) != 1 {
				t.Fatalf("%d refresh requests, want 1", len(o.refreshAuth))
			}
			got := o.refreshAuth[0]
			if _, ok := got.form["client_secret"]; ok {
				t.Error("the refresh form carries client_secret")
			}
			if tc.confidential {
				req := &http.Request{Header: http.Header{"Authorization": {got.authorization}}}
				id, pw, ok := req.BasicAuth()
				if !ok || id != opClientID || pw != o.clientSecret {
					t.Errorf("the refresh does not carry the client credentials in the Authorization header (basic auth %v, id %q)", ok, id)
				}
				return
			}
			if got.authorization != "" {
				t.Error("a public client's refresh has an Authorization header")
			}
			if got.form.Get("client_id") != opClientID {
				t.Errorf("a public client's refresh form has client_id %q, want %q", got.form.Get("client_id"), opClientID)
			}
		})
	}
}

// liveCookie is the cookie whose name starts with prefix that w sets and
// does not clear; nil when there is none.
func liveCookie(w *httptest.ResponseRecorder, prefix string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if strings.HasPrefix(c.Name, prefix) && c.MaxAge >= 0 {
			return c
		}
	}
	return nil
}

// collectFixture is a ready provider with the agent tokens switch on
// (WithOfflineTokens), mounted on a fakeHost.
func collectFixture(t *testing.T) *fixture {
	t.Helper()
	o := newOP(t)
	f := newFixtureAt(t, o, oidcConfig(o), &http.Client{Timeout: 2 * time.Second},
		config.URLs{Scheme: "http", UIHost: "javo.test"}, authoidc.WithOfflineTokens())
	f.waitReady()
	return f
}

// secondLeg plays the browser's trip for the second request that signIn
// (the sign-in callback's answer) started, and returns the callback's
// answer. It goes through get, the host's routes.
func secondLeg(t *testing.T, o *op, get func(string, ...*http.Cookie) *httptest.ResponseRecorder, signIn *httptest.ResponseRecorder, claims map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	loc := signIn.Header().Get("Location")
	flow := liveCookie(signIn, "javo_oidc_")
	if flow == nil {
		t.Fatalf("no second request was started: %d -> %q", signIn.Code, loc)
	}
	code := o.authorize(loc, claims)
	return get("/auth/oidc/callback?code="+code+"&state="+mustQuery(t, loc).Get("state"), flow)
}

// collectFailures counts the agent_token.collect_failed lines in logs and
// returns the reason of the last one.
func collectFailures(logs string) (n int, reason string) {
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "msg=agent_token.collect_failed") {
			continue
		}
		n++
		if !strings.Contains(line, "level=WARN") {
			return n, "not a warning: " + line
		}
		if _, r, ok := strings.Cut(line, "reason="); ok {
			reason, _, _ = strings.Cut(r, " ")
		}
	}
	return n, reason
}

// authoidc to Keycloak: after Complete, and only when the host wants a token,
// the sign-in callback starts the second request: scope "openid
// offline_access", prompt=none, the same redirect address, PKCE, a nonce and a
// flow of its own marked k=offline. Its callback hands the offline token and
// the ID token's issuer and subject to the host, and sets no session cookie.
func TestSecondRequestCollectsTheOfflineToken(t *testing.T) {
	buf := captureLogs(t)
	f := collectFixture(t)

	loc, first := f.start("/apps/mine")
	code := f.op.authorize(loc, map[string]any{"preferred_username": "alice"})
	firstState := mustQuery(t, loc).Get("state")
	w := f.get("/auth/oidc/callback?code="+code+"&state="+firstState, first)

	if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), opIssuer+"/protocol/openid-connect/auth?") {
		t.Fatalf("sign-in callback %d -> %q: %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if c := cookieNamed(w, "javo_session"); c == nil || c.Value != "tok" {
		t.Fatal("the session cookie from Complete was not set before the second request")
	}
	if len(f.host.completed) != 1 {
		t.Fatalf("completed %d", len(f.host.completed))
	}
	if len(f.host.wanted) != 1 || !reflect.DeepEqual(f.host.wanted[0], identity.Claims{Issuer: opIssuer, Subject: "u-alice"}) {
		t.Fatalf("host asked about %+v, want only the issuer and subject", f.host.wanted)
	}
	q := mustQuery(t, w.Header().Get("Location"))
	for k, want := range map[string]string{
		"scope": "openid offline_access", "prompt": "none", "client_id": opClientID, "response_type": "code",
		"redirect_uri": "http://javo.test/auth/oidc/callback", "code_challenge_method": "S256",
	} {
		if got := q.Get(k); got != want {
			t.Errorf("second request %s = %q, want %q", k, got, want)
		}
	}
	state := q.Get("state")
	if q.Get("code_challenge") == "" || q.Get("nonce") == "" || state == "" || state == firstState {
		t.Fatalf("second request %v", q)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == first.Name && c.MaxAge >= 0 {
			t.Fatalf("the sign-in's flow cookie was not cleared: %+v", c)
		}
	}
	flow := liveCookie(w, "javo_oidc_")
	if flow == nil || flow.Name != "javo_oidc_"+state[:8] || !flow.HttpOnly || flow.SameSite != http.SameSiteLaxMode ||
		flow.Path != "/" || flow.MaxAge != 600 {
		t.Fatalf("second flow cookie %+v", flow)
	}
	if v, err := url.ParseQuery(flow.Value); err != nil || v.Get("k") != "offline" || v.Get("x") != "/apps/mine" {
		t.Fatalf("second flow cookie value %q", flow.Value)
	}

	w2 := secondLeg(t, f.op, f.get, w, nil)
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/apps/mine" {
		t.Fatalf("second callback %d -> %q: %s", w2.Code, w2.Header().Get("Location"), w2.Body)
	}
	if c := cookieNamed(w2, "javo_session"); c != nil {
		t.Fatalf("the second callback set a session cookie: %+v", c)
	}
	if c := liveCookie(w2, "javo_oidc_"); c != nil {
		t.Fatalf("the second callback left a flow: %+v", c)
	}
	if len(f.host.completed) != 1 {
		t.Fatalf("the second callback completed a sign-in: %d", len(f.host.completed))
	}
	f.op.mu.Lock()
	offline, offlineCodes := f.op.refresh, f.op.offlineCodes
	f.op.mu.Unlock()
	if offlineCodes != 1 {
		t.Fatalf("%d codes for offline_access redeemed, want 1", offlineCodes)
	}
	if len(f.host.kept) != 1 || f.host.kept[0] != offline {
		t.Fatalf("host kept %d tokens, want the offline token", len(f.host.kept))
	}
	if !reflect.DeepEqual(f.host.keptFor[0], identity.Claims{Issuer: opIssuer, Subject: "u-alice"}) {
		t.Fatalf("kept for %+v", f.host.keptFor[0])
	}
	if n, _ := collectFailures(buf.String()); n != 0 {
		t.Fatalf("%d collect_failed lines:\n%s", n, buf)
	}
	noSecretIn(t, f.op, "log", buf.String())
}

// Journey 9: with the switch off nothing asks for offline_access, the host is
// not asked, and the sign-in goes straight to next. With it on, the sign-in's
// own request still does not ask for it.
func TestSignInAsksForNoOfflineAccess(t *testing.T) {
	for _, tc := range []struct {
		name       string
		switchOn   bool
		wantSecond bool
	}{
		{name: "switch off", switchOn: false, wantSecond: false},
		{name: "switch on", switchOn: true, wantSecond: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOP(t)
			var opts []authoidc.Option
			if tc.switchOn {
				opts = append(opts, authoidc.WithOfflineTokens())
			}
			f := newFixtureAt(t, o, oidcConfig(o), &http.Client{Timeout: 2 * time.Second},
				config.URLs{Scheme: "http", UIHost: "javo.test"}, opts...)
			w := f.login("/apps/mine", map[string]any{"preferred_username": "alice"})
			o.mu.Lock()
			reqs := slices.Clone(o.authRequests)
			o.mu.Unlock()
			if len(reqs) != 1 || slices.Contains(strings.Fields(reqs[0].Get("scope")), "offline_access") {
				t.Fatalf("sign-in's authorization requests %v", reqs)
			}
			if !tc.wantSecond {
				if w.Code != http.StatusFound || w.Header().Get("Location") != "/apps/mine" {
					t.Fatalf("callback %d -> %q", w.Code, w.Header().Get("Location"))
				}
				if len(f.host.wanted) != 0 || liveCookie(w, "javo_oidc_") != nil {
					t.Fatalf("with the switch off the host was asked (%d) or a flow started", len(f.host.wanted))
				}
				if strings.Contains(w.Header().Get("Location"), "offline_access") {
					t.Fatal("offline_access in the answer")
				}
				return
			}
			if !strings.Contains(mustQuery(t, w.Header().Get("Location")).Get("scope"), "offline_access") {
				t.Fatalf("with the switch on no second request: %q", w.Header().Get("Location"))
			}
		})
	}
}

// scopedLeg is a second leg whose token response's scope is scope, or the
// raw JSON scopeJSON when that is set.
func scopedLeg(scope, scopeJSON string) func(*testing.T, *fixture, *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	return func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		f.op.set(func() {
			f.op.tokenScope = scope
			if scopeJSON != "" {
				f.op.tokenScopeJSON = json.RawMessage(scopeJSON)
			}
		})
		return secondLeg(t, f.op, f.get, w, nil)
	}
}

// Q4, Q5, Q60: whatever goes wrong with the collection, the person is signed
// in by the first callback and the second answers 302 to next with no session
// cookie, one agent_token.collect_failed warning with the reason, and no
// token, code or body in the log. A host that does not want a token (the
// person is blocked) gets no second request and no warning.
func TestCollectionFailuresStillSignIn(t *testing.T) {
	notFound := fmt.Errorf("authn: find the person signing in: %w", authprovider.ErrPersonUnknown)
	for _, tc := range []struct {
		name string
		host func(*fakeHost) // before the sign-in
		// leg runs the second request; nil means none is expected.
		leg        func(t *testing.T, f *fixture, signIn *httptest.ResponseRecorder) *httptest.ResponseRecorder
		wantReason string // "" means no warning
		wantKept   int
	}{
		{name: "host does not want one (blocked)", host: func(h *fakeHost) { h.notWanted = true }},
		{name: "unknown person when asked", host: func(h *fakeHost) { h.wantErr = notFound }, wantReason: "person_unknown"},
		{name: "store failure when asked", host: func(h *fakeHost) { h.wantErr = errors.New("database is down") }, wantReason: "store_failed"},
		{
			name: "provider refuses prompt=none", wantReason: "idp_refused",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				loc := w.Header().Get("Location")
				return f.get("/auth/oidc/callback?error=login_required&state="+mustQuery(t, loc).Get("state"), liveCookie(w, "javo_oidc_"))
			},
		},
		{
			name: "code refused", wantReason: "exchange_failed",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				loc := w.Header().Get("Location")
				f.op.authorize(loc, nil)
				return f.get("/auth/oidc/callback?code=stolen&state="+mustQuery(t, loc).Get("state"), liveCookie(w, "javo_oidc_"))
			},
		},
		{
			name: "provider unreachable at the exchange", wantReason: "exchange_failed",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				loc := w.Header().Get("Location")
				code := f.op.authorize(loc, nil)
				f.op.set(func() { f.op.down = true })
				return f.get("/auth/oidc/callback?code="+code+"&state="+mustQuery(t, loc).Get("state"), liveCookie(w, "javo_oidc_"))
			},
		},
		{
			name: "ID token for another client", wantReason: "id_token_refused",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				f.op.set(func() { f.op.tokenMod = func(c map[string]any) { c["aud"] = "another-client" } })
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
		{
			name: "ID token with another flow's nonce", wantReason: "id_token_refused",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				f.op.set(func() { f.op.tokenMod = func(c map[string]any) { c["nonce"] = "someone-elses" } })
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
		{
			name: "ID token for another subject than the sign-in's", wantReason: "id_token_refused",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				return secondLeg(t, f.op, f.get, w, map[string]any{"sub": "u-mallory"})
			},
		},
		{
			name: "response scope without offline_access (Q5)", wantReason: "no_offline_scope",
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				f.op.set(func() { f.op.offlineNoScope = true })
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
		// Q5 on the second callback (Review Focus 2): the response scope is
		// a set, read as the sign-in's is. Set after the sign-in, whose own
		// response must not list offline_access (Q92).
		{name: "scope reordered with a doubled space is stored", wantKept: 1, leg: scopedLeg("email  offline_access openid", "")},
		{name: "Keycloak's scope (checks C2) is stored", wantKept: 1, leg: scopedLeg("openid profile groups email offline_access", "")},
		{name: "a JSON array scope listing offline_access is stored", wantKept: 1, leg: scopedLeg("", `["openid","offline_access","email"]`)},
		{name: "a longer word holding offline_access stores nothing", wantReason: "no_offline_scope", leg: scopedLeg("openid offline_access_x", "")},
		{
			name: "unknown person when kept", host: func(h *fakeHost) { h.keepErr = notFound }, wantReason: "person_unknown", wantKept: 1,
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
		{
			name: "blocked after the host was asked", host: func(h *fakeHost) { h.keepErr = authprovider.ErrBlocked }, wantReason: "blocked", wantKept: 1,
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
		{
			name: "host has the switch off when kept", host: func(h *fakeHost) { h.keepErr = agenttoken.ErrOff }, wantReason: "store_failed", wantKept: 1,
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
		{
			name: "store failure when kept", host: func(h *fakeHost) { h.keepErr = errors.New("database is down") }, wantReason: "store_failed", wantKept: 1,
			leg: func(t *testing.T, f *fixture, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				return secondLeg(t, f.op, f.get, w, nil)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLogs(t)
			f := collectFixture(t)
			if tc.host != nil {
				tc.host(f.host)
			}
			w := f.login("/apps/mine", map[string]any{"preferred_username": "alice"})
			if c := cookieNamed(w, "javo_session"); c == nil || len(f.host.completed) != 1 {
				t.Fatalf("not signed in: %d %s", w.Code, w.Body)
			}
			if len(f.host.wanted) != 1 {
				t.Fatalf("host asked %d times", len(f.host.wanted))
			}
			last := w
			if tc.leg == nil {
				if liveCookie(w, "javo_oidc_") != nil {
					t.Fatal("a second request was started")
				}
				f.op.mu.Lock()
				n := len(f.op.authRequests)
				f.op.mu.Unlock()
				if n != 1 {
					t.Fatalf("%d authorization requests", n)
				}
			} else {
				last = tc.leg(t, f, w)
				if c := cookieNamed(last, "javo_session"); c != nil {
					t.Fatalf("the second callback set a session cookie: %+v", c)
				}
			}
			if last.Code != http.StatusFound || last.Header().Get("Location") != "/apps/mine" {
				t.Fatalf("answer %d -> %q: %s", last.Code, last.Header().Get("Location"), last.Body)
			}
			if len(f.host.kept) != tc.wantKept {
				t.Fatalf("host kept %d tokens, want %d", len(f.host.kept), tc.wantKept)
			}
			if len(f.host.completed) != 1 {
				t.Fatalf("completed %d", len(f.host.completed))
			}
			logs := buf.String()
			n, reason := collectFailures(logs)
			switch {
			case tc.wantReason == "" && n != 0:
				t.Fatalf("%d collect_failed lines, want none:\n%s", n, logs)
			case tc.wantReason != "" && (n != 1 || reason != tc.wantReason):
				t.Fatalf("%d collect_failed lines, reason %q, want one with %q:\n%s", n, reason, tc.wantReason, logs)
			}
			noSecretIn(t, f.op, "log", logs)
			noSecretIn(t, f.op, "page", last.Body.String())
		})
	}
}

// A second callback that reaches a provider with the switch off (another
// replica during a switch-off) redeems no code, keeps nothing and sends the
// person on: they were signed in by the first callback. A flow cookie with
// any other k is not a flow.
func TestOfflineFlowCallbackWithTheSwitchOffRedeemsNothing(t *testing.T) {
	on := collectFixture(t)
	off := newFixtureAt(t, on.op, oidcConfig(on.op), &http.Client{Timeout: 2 * time.Second},
		config.URLs{Scheme: "http", UIHost: "javo.test"})
	off.waitReady()
	w := on.login("/apps/mine", map[string]any{"preferred_username": "alice"})
	w2 := secondLeg(t, on.op, off.get, w, nil)
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/apps/mine" {
		t.Fatalf("second callback at the switched-off provider %d -> %q", w2.Code, w2.Header().Get("Location"))
	}
	on.op.mu.Lock()
	redeemed := on.op.offlineCodes
	on.op.mu.Unlock()
	if redeemed != 0 || len(off.host.kept) != 0 || len(off.host.completed) != 0 || cookieNamed(w2, "javo_session") != nil {
		t.Fatalf("redeemed %d, kept %d, completed %d", redeemed, len(off.host.kept), len(off.host.completed))
	}

	loc, flow := on.start("/apps/mine")
	code := on.op.authorize(loc, nil)
	bogus := &http.Cookie{Name: flow.Name, Value: flow.Value + "&k=other"}
	w3 := on.get("/auth/oidc/callback?code="+code+"&state="+mustQuery(t, loc).Get("state"), bogus)
	if w3.Code != http.StatusBadRequest || !strings.Contains(w3.Body.String(), title(reasons.SignInLinkExpired)) || len(on.host.completed) != 1 {
		t.Fatalf("flow with k=other: %d, completed %d", w3.Code, len(on.host.completed))
	}
	// An offline flow without the sign-in's subject is not a flow either.
	w4 := on.login("/apps/mine", map[string]any{"preferred_username": "alice"})
	flow4 := liveCookie(w4, "javo_oidc_")
	v, err := url.ParseQuery(flow4.Value)
	if err != nil {
		t.Fatal(err)
	}
	v.Del("u")
	loc4 := w4.Header().Get("Location")
	code4 := on.op.authorize(loc4, nil)
	w5 := on.get("/auth/oidc/callback?code="+code4+"&state="+mustQuery(t, loc4).Get("state"), &http.Cookie{Name: flow4.Name, Value: v.Encode()})
	if w5.Code != http.StatusBadRequest || len(on.host.kept) != 0 {
		t.Fatalf("offline flow without u: %d, kept %d", w5.Code, len(on.host.kept))
	}
}

// realHost is the real authoidc Provider (switch on) mounted by a real
// authn.Authenticator over a real store, with a real agent token broker as
// its OfflineTokens and the Provider as the broker's minter: the gateway's
// sign-in path with the broker in place, without the gateway's wiring.
type realHost struct {
	t      *testing.T
	op     *op
	mux    *http.ServeMux
	broker *agenttoken.Broker
	rows   *store.OfflineTokens
	people *store.People
	tokens *session.DBStore
}

// framesService is the service a minted token is asked for in these tests.
var framesService = agenttoken.Service{Name: "frames", Audience: "frames-api", Scope: "openid email frames-audience", MinScope: token.ScopeRead}

func newRealHost(t *testing.T) *realHost {
	t.Helper()
	o := newOP(t)
	p := authoidc.New(oidcConfig(o), config.URLs{Scheme: "http", UIHost: "javo.test"}, &http.Client{Timeout: 2 * time.Second},
		authoidc.WithRetryBackoff(5*time.Millisecond, 20*time.Millisecond), authoidc.WithOfflineTokens())
	t.Cleanup(p.Close)
	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	h := &realHost{t: t, op: o, mux: http.NewServeMux(), rows: db.OfflineTokens(), people: db.People(store.IDRange{}),
		tokens: &session.DBStore{Sessions: db.Sessions()}}
	h.broker, err = agenttoken.New(agenttoken.Config{Services: []agenttoken.Service{framesService}, Rows: h.rows, Key: key,
		Minter: p, MaxAge: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	providers := registry.New[authprovider.Provider]()
	providers.Register(p)
	a := &authn.Authenticator{Providers: providers, People: h.people, Sessions: h.tokens, OfflineTokens: h.broker}
	_, api := humatest.New(t)
	a.Register(api, h.mux)
	select {
	case <-p.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("discovery never succeeded")
	}
	return h
}

func (h *realHost) get(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, req)
	return w
}

// signIn runs alice's sign-in callback through the host and returns its
// answer and the session cookie it set.
func (h *realHost) signIn() (*httptest.ResponseRecorder, *http.Cookie) {
	h.t.Helper()
	return h.signInAs("alice", "u-alice")
}

// signInAs is signIn for the person with this username and subject.
func (h *realHost) signInAs(username, subject string) (*httptest.ResponseRecorder, *http.Cookie) {
	h.t.Helper()
	w := h.get("/auth/oidc/start?next=/apps/mine")
	loc, flow := w.Header().Get("Location"), liveCookie(w, "javo_oidc_")
	code := h.op.authorize(loc, map[string]any{"preferred_username": username, "sub": subject})
	w = h.get("/auth/oidc/callback?code="+code+"&state="+mustQuery(h.t, loc).Get("state"), flow)
	sess := liveCookie(w, "javo_session")
	if sess == nil {
		h.t.Fatalf("sign-in %d set no session: %s", w.Code, w.Body)
	}
	if _, err := h.tokens.Get(context.Background(), sess.Value); err != nil {
		h.t.Fatalf("the sign-in's session: %v", err)
	}
	return w, sess
}

// collect runs a whole sign-in with its second request and checks the
// second callback answered as a collection does: 302 to next, no session
// cookie.
func (h *realHost) collect() {
	h.t.Helper()
	w, _ := h.signIn()
	w2 := secondLeg(h.t, h.op, h.get, w, nil)
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/apps/mine" {
		h.t.Fatalf("second callback %d -> %q: %s", w2.Code, w2.Header().Get("Location"), w2.Body)
	}
	if c := cookieNamed(w2, "javo_session"); c != nil {
		h.t.Fatalf("the second callback set a session cookie: %+v", c)
	}
}

// alice is the person the host made for alice's subject.
func (h *realHost) alice() string {
	h.t.Helper()
	p, err := h.people.BySubject(context.Background(), opIssuer, "u-alice")
	if err != nil {
		h.t.Fatal(err)
	}
	return p.Name
}

func (h *realHost) token(person string) (agenttoken.Issued, error) {
	return h.broker.Token(context.Background(), agenttoken.Request{
		Person: person, Agent: agenttoken.Agent{Kind: agenttoken.AgentApp, ID: "alice/agent"},
		Service: framesService.Name, TokenScope: token.ScopeReadWrite,
	})
}

// Provider to host, and Journey 8: a person with no stored token is refused
// by the broker; one sign-in through the real host stores the token under the
// person of the ID token's subject, with no session cookie on the second
// callback, and the broker then serves a token minted from it. The refusal is
// checked between the sign-in's two callbacks, once the person exists.
func TestCollectedTokenLandsUnderTheSubjectsPerson(t *testing.T) {
	h := newRealHost(t)
	w, _ := h.signIn()
	name := h.alice()
	if _, err := h.token(name); !errors.Is(err, agenttoken.ErrSignInAgain) {
		t.Fatalf("before the token is collected: %v, want ErrSignInAgain", err)
	}
	w2 := secondLeg(t, h.op, h.get, w, nil)
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/apps/mine" {
		t.Fatalf("second callback %d -> %q: %s", w2.Code, w2.Header().Get("Location"), w2.Body)
	}
	if c := cookieNamed(w2, "javo_session"); c != nil {
		t.Fatalf("the second callback set a session cookie: %+v", c)
	}
	row, err := h.rows.Get(context.Background(), name)
	if err != nil {
		t.Fatalf("no row for the subject's person: %v", err)
	}
	if !strings.HasPrefix(row.Sealed, "v1.") {
		t.Fatal("the stored token is not sealed")
	}
	st, err := h.broker.Status(context.Background(), name)
	if err != nil || !st.Active {
		t.Fatalf("status %+v, %v", st, err)
	}
	iss, err := h.token(name)
	if err != nil || iss.Token == "" {
		t.Fatalf("after sign-in: %v", err)
	}
	h.op.mu.Lock()
	exchanges := len(h.op.exchanges)
	h.op.mu.Unlock()
	if exchanges != 1 {
		t.Fatalf("%d token exchanges, want 1", exchanges)
	}
}

// Provider to host (Q3): a second sign-in replaces the person's row with the
// token it collected; the broker mints from the new one (the fake provider
// refreshes only the latest).
func TestSecondSignInReplacesTheRow(t *testing.T) {
	h := newRealHost(t)
	h.collect()
	name := h.alice()
	before, err := h.rows.Get(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	h.collect()
	after, err := h.rows.Get(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if after.Gen == before.Gen || after.Sealed == before.Sealed {
		t.Fatal("the second sign-in did not replace the row")
	}
	if _, err := h.token(name); err != nil {
		t.Fatalf("mint from the replaced row: %v", err)
	}
}

// Provider to host (Q46, Q60): a blocked person's sign-in succeeds, makes no
// second request to the provider and stores nothing.
func TestBlockedPersonsSignInMakesNoSecondRequest(t *testing.T) {
	h := newRealHost(t)
	h.collect()
	name := h.alice()
	if err := h.broker.Block(context.Background(), model.Actor{Person: "admin"}, name); err != nil {
		t.Fatal(err)
	}
	h.op.mu.Lock()
	requests, redeemed := len(h.op.authRequests), h.op.offlineCodes
	h.op.mu.Unlock()

	w, _ := h.signIn()
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/apps/mine" || liveCookie(w, "javo_oidc_") != nil {
		t.Fatalf("blocked sign-in %d -> %q", w.Code, w.Header().Get("Location"))
	}
	h.op.mu.Lock()
	requestsAfter, redeemedAfter := len(h.op.authRequests), h.op.offlineCodes
	h.op.mu.Unlock()
	if requestsAfter != requests+1 || redeemedAfter != redeemed {
		t.Fatalf("authorization requests %d -> %d, offline codes %d -> %d: a second request was made",
			requests, requestsAfter, redeemed, redeemedAfter)
	}
	if _, err := h.rows.Get(context.Background(), name); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a row for a blocked person: %v", err)
	}
}

// Provider to host (Q4): when the collection fails the person stays signed
// in with the first callback's session and nothing is stored. A block that
// lands between the two callbacks keeps no live row and sends the collected
// token to the provider's revocation endpoint (Q109).
func TestCollectionFailureKeepsTheSignIn(t *testing.T) {
	for _, tc := range []struct {
		name        string
		leg         func(h *realHost, signIn *httptest.ResponseRecorder) *httptest.ResponseRecorder
		wantReason  string
		wantRevoked bool
	}{
		{
			name: "provider refuses prompt=none", wantReason: "idp_refused",
			leg: func(h *realHost, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				loc := w.Header().Get("Location")
				return h.get("/auth/oidc/callback?error=login_required&state="+mustQuery(h.t, loc).Get("state"), liveCookie(w, "javo_oidc_"))
			},
		},
		{
			name: "blocked between the two callbacks", wantReason: "blocked", wantRevoked: true,
			leg: func(h *realHost, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
				if err := h.broker.Block(context.Background(), model.Actor{Person: "admin"}, h.alice()); err != nil {
					h.t.Fatal(err)
				}
				return secondLeg(h.t, h.op, h.get, w, nil)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLogs(t)
			h := newRealHost(t)
			w, sess := h.signIn()
			w2 := tc.leg(h, w)
			if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/apps/mine" || cookieNamed(w2, "javo_session") != nil {
				t.Fatalf("second callback %d -> %q", w2.Code, w2.Header().Get("Location"))
			}
			if _, err := h.tokens.Get(context.Background(), sess.Value); err != nil {
				t.Fatalf("the sign-in's session is gone: %v", err)
			}
			if _, err := h.rows.Get(context.Background(), h.alice()); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("a live row after a failed collection: %v", err)
			}
			if n, reason := collectFailures(buf.String()); n != 1 || reason != tc.wantReason {
				t.Fatalf("%d collect_failed lines, reason %q, want %q:\n%s", n, reason, tc.wantReason, buf)
			}
			h.op.mu.Lock()
			revokes := len(h.op.revokes)
			h.op.mu.Unlock()
			if tc.wantRevoked != (revokes == 1) {
				t.Fatalf("%d revocations, want revoked %v", revokes, tc.wantRevoked)
			}
			noSecretIn(t, h.op, "log", buf.String())
		})
	}
}

// The second request is bound to the person who just signed in: its flow
// carries the sign-in's subject, and an ID token on the second callback that
// names another subject (here a person the host knows) stores nothing for
// either person, with one id_token_refused warning and no token in the log.
func TestSecondCallbackForAnotherSubjectStoresNothing(t *testing.T) {
	buf := captureLogs(t)
	h := newRealHost(t)
	// mallory is a person with no stored token: her own collection was refused.
	wm, _ := h.signInAs("mallory", "u-mallory")
	loc := wm.Header().Get("Location")
	h.get("/auth/oidc/callback?error=login_required&state="+mustQuery(t, loc).Get("state"), liveCookie(wm, "javo_oidc_"))
	mallory, err := h.people.BySubject(context.Background(), opIssuer, "u-mallory")
	if err != nil {
		t.Fatal(err)
	}

	w, _ := h.signIn()
	if v, err := url.ParseQuery(liveCookie(w, "javo_oidc_").Value); err != nil || v.Get("u") != "u-alice" {
		t.Fatalf("second flow cookie does not carry the sign-in's subject: %v", v)
	}
	before := strings.Count(buf.String(), "msg=agent_token.collect_failed")
	w2 := secondLeg(t, h.op, h.get, w, map[string]any{"sub": "u-mallory"})
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/apps/mine" || cookieNamed(w2, "javo_session") != nil {
		t.Fatalf("second callback %d -> %q", w2.Code, w2.Header().Get("Location"))
	}
	for _, name := range []string{h.alice(), mallory.Name} {
		if _, err := h.rows.Get(context.Background(), name); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("a row for %s: %v", name, err)
		}
	}
	logs := buf.String()
	if n := strings.Count(logs, "msg=agent_token.collect_failed") - before; n != 1 {
		t.Fatalf("%d new collect_failed lines, want 1:\n%s", n, logs)
	}
	if _, reason := collectFailures(logs); reason != "id_token_refused" {
		t.Fatalf("reason %q, want id_token_refused:\n%s", reason, logs)
	}
	noSecretIn(t, h.op, "log", logs)
}
