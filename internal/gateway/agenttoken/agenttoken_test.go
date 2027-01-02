package agenttoken

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// frames is the service most tests ask for. Its audience differs from its
// name so a test can tell that the audience value is not logged.
var frames = Service{Name: "frames", Audience: "frames-api", Scope: "openid email frames-audience", MinScope: token.ScopeRead}

// mintStep is one scripted answer of the fake minter.
type mintStep struct {
	m   authprovider.Minted
	err error
	// during runs inside Mint before it answers: a revoke landing mid-mint.
	during func()
	// hold, when set, is waited on before Mint answers.
	hold chan struct{}
}

type mintCall struct{ offline, audience, scope string }

// fakeMinter answers Mint from a script, or from each when the script is
// empty, counts calls and fails the test on a call nothing expected. A
// RevokeOffline call takes the next scripted answer from revokes and fails
// the test when there is none: Slice 1's C6 means the mint paths never send
// one, so only a test of a revoke scripts an answer.
type fakeMinter struct {
	t     *testing.T
	mu    sync.Mutex
	steps []mintStep
	each  func(offline string) (authprovider.Minted, error)
	calls []mintCall
	// deadlines is each Mint context's deadline; zero when it has none.
	deadlines []time.Time
	active    int
	most      int
	started   chan string // when set, gets the offline token of each call as it starts

	// revokes is RevokeOffline's scripted answers; revoked is the tokens it was sent.
	revokes []error
	revoked []string
}

func (f *fakeMinter) Mint(ctx context.Context, offline, audience, scope string) (authprovider.Minted, error) {
	f.mu.Lock()
	f.calls = append(f.calls, mintCall{offline, audience, scope})
	deadline, _ := ctx.Deadline()
	f.deadlines = append(f.deadlines, deadline)
	f.active++
	f.most = max(f.most, f.active)
	var step mintStep
	scripted := len(f.steps) > 0
	if scripted {
		step, f.steps = f.steps[0], f.steps[1:]
	}
	each, started := f.each, f.started
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	if started != nil {
		started <- offline
	}
	switch {
	case scripted:
		if step.during != nil {
			step.during()
		}
		if step.hold != nil {
			<-step.hold
		}
		return step.m, step.err
	case each != nil:
		return each(offline)
	}
	f.t.Errorf("unexpected Mint call")
	return authprovider.Minted{}, errors.New("unexpected Mint call")
}

func (f *fakeMinter) RevokeOffline(_ context.Context, offline string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, offline)
	if len(f.revokes) == 0 {
		f.t.Errorf("unexpected RevokeOffline call")
		return errors.New("unexpected RevokeOffline call")
	}
	var err error
	err, f.revokes = f.revokes[0], f.revokes[1:]
	return err
}

// answerRevokes scripts RevokeOffline's next answers, in order.
func (f *fakeMinter) answerRevokes(errs ...error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokes = append(f.revokes, errs...)
}

func (f *fakeMinter) revokeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.revoked...)
}

func (f *fakeMinter) script(steps ...mintStep) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, steps...)
}

func (f *fakeMinter) mintCalls() []mintCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mintCall(nil), f.calls...)
}

func (f *fakeMinter) left() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.steps)
}

// clock is a broker's Now that a test can move.
type clock struct {
	mu  sync.Mutex
	off time.Duration
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.off)
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.off += d
}

type fixture struct {
	t     *testing.T
	b     *Broker
	db    *store.Store
	rows  *store.OfflineTokens
	key   tink.AEAD
	m     *fakeMinter
	clock *clock
}

const maxAge = 7 * 24 * time.Hour

func newKey(t *testing.T) tink.AEAD {
	t.Helper()
	k, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newFixture(t *testing.T, services ...Service) *fixture {
	t.Helper()
	if len(services) == 0 {
		services = []Service{frames}
	}
	db := storetest.New(t)
	f := &fixture{t: t, db: db, rows: db.OfflineTokens(), key: newKey(t), m: &fakeMinter{t: t}, clock: &clock{}}
	f.b = f.broker(f.key, f.m, f.clock, services...)
	t.Cleanup(func() {
		if n := f.m.left(); n > 0 {
			t.Errorf("%d scripted Mint answers were not asked for", n)
		}
		f.m.mu.Lock()
		n := len(f.m.revokes)
		f.m.mu.Unlock()
		if n > 0 {
			t.Errorf("%d scripted RevokeOffline answers were not asked for", n)
		}
	})
	return f
}

// broker is another broker over the fixture's database: a second replica.
func (f *fixture) broker(key tink.AEAD, m authprovider.OfflineMinter, c *clock, services ...Service) *Broker {
	f.t.Helper()
	if len(services) == 0 {
		services = []Service{frames}
	}
	b, err := New(Config{Services: services, Rows: f.rows, Key: key, Minter: m, MaxAge: maxAge, Now: c.now})
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// collect stores offline for person as a sign-in would.
func (f *fixture) collect(person, offline string) store.OfflineToken {
	f.t.Helper()
	sealed, err := f.b.vault.seal(person, offline)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.rows.Put(context.Background(), person, sealed); err != nil {
		f.t.Fatal(err)
	}
	return f.row(person)
}

func (f *fixture) row(person string) store.OfflineToken {
	f.t.Helper()
	r, err := f.rows.Get(context.Background(), person)
	if err != nil {
		f.t.Fatalf("the row of %s: %v", person, err)
	}
	return r
}

// stored is the person's stored offline token, opened; "" when there is no row.
func (f *fixture) stored(person string) string {
	f.t.Helper()
	r, err := f.rows.Get(context.Background(), person)
	if errors.Is(err, store.ErrNotFound) {
		return ""
	}
	if err != nil {
		f.t.Fatal(err)
	}
	v, err := f.b.vault.open(person, r.Sealed)
	if err != nil {
		f.t.Fatalf("the stored token does not open: %v", err)
	}
	return v
}

// noLease fails the test when the person's row is leased: taking a lease
// succeeds only when none is held. It clears the lease it took.
func (f *fixture) noLease(person string) {
	f.t.Helper()
	r := f.row(person)
	ok, err := f.rows.Lease(context.Background(), person, r.Rev, LeaseFor)
	if err != nil {
		f.t.Fatal(err)
	}
	if !ok {
		f.t.Fatal("the row is still leased")
	}
	if err := f.rows.Release(context.Background(), person, r.Rev); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) waiting() []store.OfflineRevocation {
	f.t.Helper()
	w, err := f.rows.Revoking(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

// cached reports whether the broker holds any cache entry for person.
func (f *fixture) cached(person string) bool {
	f.b.cache.mu.Lock()
	defer f.b.cache.mu.Unlock()
	return len(f.b.cache.m[person]) > 0
}

func req(person string) Request {
	return Request{Person: person, Agent: Agent{Kind: AgentApp, ID: "ns-" + person + "/pi"}, Service: frames.Name, TokenScope: token.ScopeReadWrite}
}

// minted is a token for frames, an hour from expiry.
func minted(tok, offline string) authprovider.Minted {
	return authprovider.Minted{Token: tok, Expires: time.Now().Add(time.Hour), Audience: []string{frames.Audience}, Offline: offline}
}

var actor = model.Actor{Person: "admin"}

// lockedBuffer is a log sink safe for concurrent writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// lines is the log lines that carry msg.
func (l *lockedBuffer) lines(msg string) []string {
	var out []string
	for _, line := range strings.Split(l.String(), "\n") {
		if strings.Contains(line, "msg="+msg+" ") || strings.HasSuffix(line, "msg="+msg) {
			out = append(out, line)
		}
	}
	return out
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

// noSecretIn fails the test when any of secrets is in text.
func noSecretIn(t *testing.T, what, text string, secrets ...string) {
	t.Helper()
	for i, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			t.Errorf("the %s carries secret number %d of the list", what, i)
		}
	}
}

func TestNewRefuses(t *testing.T) {
	db := storetest.New(t)
	key := newKey(t)
	good := func() Config {
		return Config{Services: []Service{frames}, Rows: db.OfflineTokens(), Key: key, Minter: &fakeMinter{t: t}, MaxAge: maxAge}
	}
	for _, tc := range []struct {
		name string
		edit func(*Config)
	}{
		{"no key", func(c *Config) { c.Key = nil }},
		{"no rows", func(c *Config) { c.Rows = nil }},
		{"no minter", func(c *Config) { c.Minter = nil }},
		{"zero MaxAge", func(c *Config) { c.MaxAge = 0 }},
		{"negative MaxAge", func(c *Config) { c.MaxAge = -time.Hour }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := good()
			tc.edit(&c)
			if b, err := New(c); err == nil || b != nil {
				t.Fatalf("New = %v, %v; want an error and no broker", b, err)
			}
		})
	}
	if b, err := New(good()); err != nil || b == nil {
		t.Fatalf("New with a whole config = %v, %v", b, err)
	}
}

// Journey 9: with the switch off the broker is nil and hands out nothing.
func TestTokenOffOnNilBroker(t *testing.T) {
	var b *Broker
	if b.Enabled() {
		t.Error("a nil broker is enabled")
	}
	if _, err := b.Token(context.Background(), req("ada")); !errors.Is(err, ErrOff) {
		t.Fatalf("Token on a nil broker = %v, want ErrOff", err)
	}
	f := newFixture(t)
	if !f.b.Enabled() {
		t.Error("a broker from New is not enabled")
	}
}

// Journey 3, Review Focus 1: aud must be exactly the service's audience. A
// token whose aud was one string reaches the broker as a one-element list,
// as authoidc gives it (aud as issued, Slice 8).
func TestTokenAudience(t *testing.T) {
	for _, tc := range []struct {
		name string
		aud  []string
		ok   bool
	}{
		// aud as a string or a one-element array is one list here: the
		// decoding is authoidc's (Slice 8).
		{"exactly the audience (a string or a one-element array, decoded by authoidc)", []string{frames.Audience}, true},
		{"the audience and another", []string{frames.Audience, "account"}, false},
		{"another first", []string{"account", frames.Audience}, false},
		{"another audience", []string{"other-api"}, false},
		{"the service name, not its audience", []string{frames.Name}, false},
		{"no audience", nil, false},
		{"the audience twice", []string{frames.Audience, frames.Audience}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newFixture(t)
			f.collect("ada", "off-ada")
			m := minted("svc-ada", "off-ada")
			m.Audience = tc.aud
			f.m.script(mintStep{m: m})
			got, err := f.b.Token(context.Background(), req("ada"))
			calls := f.m.mintCalls()
			if len(calls) != 1 || calls[0] != (mintCall{"off-ada", frames.Audience, frames.Scope}) {
				t.Fatalf("Mint calls %+v, want one with the offline token, the service's audience and its scope", calls)
			}
			if tc.ok {
				if err != nil || got.Token != "svc-ada" {
					t.Fatalf("Token = %+v, %v; want the minted token", got, err)
				}
				if n := len(logs.lines("agent_token.audience_mismatch")); n != 0 {
					t.Errorf("%d audience_mismatch lines for a good aud", n)
				}
				return
			}
			if !errors.Is(err, ErrUnavailable) || got != (Issued{}) {
				t.Fatalf("Token = %+v, %v; want nothing and ErrUnavailable", got, err)
			}
			lines := logs.lines("agent_token.audience_mismatch")
			if len(lines) != 1 || !strings.Contains(lines[0], "service=frames") || !strings.Contains(lines[0], "level=ERROR") {
				t.Fatalf("audience_mismatch lines %q, want one error naming the service", lines)
			}
			if n := len(logs.lines("agent_token.issued")); n != 0 {
				t.Errorf("%d issued lines for a refused token", n)
			}
			if f.cached("ada") {
				t.Error("a refused token was cached")
			}
			if f.stored("ada") != "off-ada" {
				t.Error("the stored token is not kept")
			}
			f.noLease("ada")
			noSecretIn(t, "log", logs.String(), "svc-ada", "off-ada", f.row("ada").Sealed, "other-api", "account")
		})
	}
}

// Journey 5: one issued line per token handed out, cache hits included,
// naming the person, the agent and the service, never the token, the
// audience or the expiry.
func TestTokenLogsEachTokenHandedOut(t *testing.T) {
	logs := captureLogs(t)
	f := newFixture(t)
	f.collect("ada", "off-ada")
	m := minted("svc-ada", "off-ada-2")
	f.m.script(mintStep{m: m})
	for i := range 2 {
		got, err := f.b.Token(context.Background(), req("ada"))
		if err != nil || got.Token != "svc-ada" || !got.Expires.Equal(m.Expires) {
			t.Fatalf("call %d: Token = %+v, %v", i, got, err)
		}
	}
	lines := logs.lines("agent_token.issued")
	if len(lines) != 2 {
		t.Fatalf("issued lines %q, want two", lines)
	}
	for i, want := range []string{"cached=false", "cached=true"} {
		for _, field := range []string{"level=INFO", "person=ada", "agent_kind=app", "agent_id=ns-ada/pi", "service=frames", want} {
			if !strings.Contains(lines[i], field) {
				t.Errorf("issued line %d %q lacks %s", i, lines[i], field)
			}
		}
	}
	noSecretIn(t, "log", logs.String(), "svc-ada", "off-ada", "off-ada-2", f.row("ada").Sealed, frames.Audience,
		m.Expires.Format(time.RFC3339), m.Expires.UTC().Format(time.RFC3339))
}

// Journey 6: an unlisted service is refused before anything is read or
// asked; the fake fails the test on any Mint.
func TestTokenUnlistedService(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	r := req("ada")
	r.Service = "nebi"
	if _, err := f.b.Token(context.Background(), r); !errors.Is(err, ErrServiceNotListed) {
		t.Fatalf("Token = %v, want ErrServiceNotListed", err)
	}
	if n := len(f.m.mintCalls()); n != 0 {
		t.Fatalf("%d Mint calls", n)
	}
}

// Journey 8: a person with no stored token signs in again; after a sign-in
// the same call works.
func TestTokenNoRowSignsInAgain(t *testing.T) {
	f := newFixture(t)
	if _, err := f.b.Token(context.Background(), req("ada")); !errors.Is(err, ErrSignInAgain) {
		t.Fatalf("Token = %v, want ErrSignInAgain", err)
	}
	f.collect("ada", "off-ada")
	f.m.script(mintStep{m: minted("svc-ada", "off-ada")})
	if got, err := f.b.Token(context.Background(), req("ada")); err != nil || got.Token != "svc-ada" {
		t.Fatalf("after a sign-in Token = %+v, %v", got, err)
	}
}

// Journey 11: two people's agents at once each get only their own token.
func TestTokenTwoPeopleAtOnce(t *testing.T) {
	f := newFixture(t)
	people := []string{"ada", "bob"}
	for _, p := range people {
		f.collect(p, "off-"+p)
	}
	f.m.each = func(offline string) (authprovider.Minted, error) {
		time.Sleep(10 * time.Millisecond)
		return minted("svc-for-"+offline, offline), nil
	}
	var wg sync.WaitGroup
	for i := range 20 {
		p := people[i%2]
		wg.Go(func() {
			got, err := f.b.Token(context.Background(), req(p))
			if err != nil || got.Token != "svc-for-off-"+p {
				t.Errorf("%s got %q, %v", p, got.Token, err)
			}
		})
	}
	wg.Wait()
	// One Mint per person: those that waited for the person's lock used
	// what the first one cached.
	if n := len(f.m.mintCalls()); n != 2 {
		t.Errorf("%d Mint calls, want one per person", n)
	}
}

// Q47: a rotation keeps gen, so the next call is a cache hit with no Mint.
func TestTokenCacheHitAfterRotation(t *testing.T) {
	f := newFixture(t)
	before := f.collect("ada", "off-ada")
	f.m.script(mintStep{m: minted("svc-ada", "off-ada-2")})
	for i := range 3 {
		if got, err := f.b.Token(context.Background(), req("ada")); err != nil || got.Token != "svc-ada" {
			t.Fatalf("call %d: Token = %+v, %v", i, got, err)
		}
	}
	after := f.row("ada")
	if after.Rev == before.Rev || after.Gen != before.Gen {
		t.Fatalf("rotation: rev %s->%s gen %s->%s; want a new rev and the same gen", before.Rev, after.Rev, before.Gen, after.Gen)
	}
	if f.stored("ada") != "off-ada-2" {
		t.Error("the rotated token is not stored")
	}
	if n := len(f.m.mintCalls()); n != 1 {
		t.Fatalf("%d Mint calls, want 1", n)
	}
}

// Q51: each failure the provider names is one mint_failed with its reason;
// the row is kept, rotated when Mint rotated it, and no lease is left.
func TestTokenMintFailed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		rotated string
		reason  string
	}{
		{"exchange refused", authprovider.ErrExchangeRefused, "", "exchange_refused"},
		{"exchange refused after a rotation", authprovider.ErrExchangeRefused, "off-ada-2", "exchange_refused"},
		{"unverifiable", authprovider.ErrUnverifiable, "", "unverifiable"},
		{"unverifiable after a rotation", authprovider.ErrUnverifiable, "off-ada-2", "unverifiable"},
		{"unavailable", authprovider.ErrUnavailable, "", "unavailable"},
		{"wrapped unavailable", fmt.Errorf("%w: refresh: timeout", authprovider.ErrUnavailable), "", "unavailable"},
		{"anything else", errors.New("boom"), "", "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newFixture(t)
			f.collect("ada", "off-ada")
			f.m.script(mintStep{m: authprovider.Minted{Offline: tc.rotated}, err: tc.err})
			got, err := f.b.Token(context.Background(), req("ada"))
			if !errors.Is(err, ErrUnavailable) || got != (Issued{}) {
				t.Fatalf("Token = %+v, %v; want ErrUnavailable", got, err)
			}
			lines := logs.lines("agent_token.mint_failed")
			if len(lines) != 1 || !strings.Contains(lines[0], "reason="+tc.reason) ||
				!strings.Contains(lines[0], "service=frames") || !strings.Contains(lines[0], "level=ERROR") {
				t.Fatalf("mint_failed lines %q, want one error with reason=%s", lines, tc.reason)
			}
			want := "off-ada"
			if tc.rotated != "" {
				want = tc.rotated
			}
			if got := f.stored("ada"); got != want {
				t.Errorf("stored %q, want %q (a rotated token is kept)", got, want)
			}
			f.noLease("ada")
			if f.cached("ada") {
				t.Error("something was cached")
			}
			noSecretIn(t, "log", logs.String(), "off-ada", "off-ada-2", f.row("ada").Sealed)
			noSecretIn(t, "error", err.Error(), "off-ada", "off-ada-2", f.row("ada").Sealed)
		})
	}
}

// invalid_grant re-reads the row once before deleting it.
func TestTokenRevokedByProvider(t *testing.T) {
	for _, tc := range []struct {
		name string
		// during runs inside the refused Mint.
		during func(f *fixture)
		// then is the second Mint's answer, when one is expected.
		then    *mintStep
		want    error
		stored  string
		waiting int
	}{
		{name: "the same rev is deleted", want: ErrSignInAgain, stored: ""},
		{
			name: "another rev mints once more with the new token",
			during: func(f *fixture) {
				r := f.row("ada")
				sealed, err := f.b.vault.seal("ada", "off-ada-other")
				if err != nil {
					f.t.Error(err)
				}
				if _, err := f.rows.Rotate(context.Background(), "ada", r.Rev, sealed); err != nil {
					f.t.Error(err)
				}
			},
			then:   &mintStep{m: minted("svc-ada", "off-ada-other")},
			stored: "off-ada-other",
		},
		{
			name: "no row after a revoke",
			during: func(f *fixture) {
				if _, err := f.rows.MarkRevoking(context.Background(), actor, "ada"); err != nil {
					f.t.Error(err)
				}
			},
			want: ErrSignInAgain, stored: "", waiting: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.collect("ada", "off-ada")
			step := mintStep{err: authprovider.ErrRevoked}
			if tc.during != nil {
				step.during = func() { tc.during(f) }
			}
			f.m.script(step)
			if tc.then != nil {
				f.m.script(*tc.then)
			}
			got, err := f.b.Token(context.Background(), req("ada"))
			if !errors.Is(err, tc.want) {
				t.Fatalf("Token = %+v, %v; want %v", got, err, tc.want)
			}
			if tc.want == nil && got.Token != "svc-ada" {
				t.Fatalf("Token = %+v", got)
			}
			calls := f.m.mintCalls()
			if tc.then != nil && (len(calls) != 2 || calls[1].offline != "off-ada-other") {
				t.Fatalf("Mint calls %+v, want a second with the new token", calls)
			}
			if got := f.stored("ada"); got != tc.stored {
				t.Errorf("stored %q, want %q", got, tc.stored)
			}
			if n := len(f.waiting()); n != tc.waiting {
				t.Errorf("%d waiting revocations, want %d", n, tc.waiting)
			}
			if tc.want != nil && f.cached("ada") {
				t.Error("something was cached")
			}
		})
	}
}

// Q67, Q77: the scope is compared with the service's minimum and nothing
// else, before the row is read, and is in no cache key.
func TestTokenScope(t *testing.T) {
	readMin := frames
	rwMin := Service{Name: "writer", Audience: "writer-api", Scope: "openid email", MinScope: token.ScopeReadWrite}
	f := newFixture(t, readMin, rwMin)
	f.collect("ada", "off-ada")
	f.m.each = func(offline string) (authprovider.Minted, error) {
		m := minted("svc-ada", offline)
		return m, nil
	}
	// A service whose minimum is read: every scope gets the same token,
	// minted once.
	for _, s := range []token.Scope{token.ScopeRead, token.ScopePropose, token.ScopeReadWrite} {
		r := req("ada")
		r.TokenScope = s
		if got, err := f.b.Token(context.Background(), r); err != nil || got.Token != "svc-ada" {
			t.Fatalf("%s: Token = %+v, %v", s, got, err)
		}
	}
	if n := len(f.m.mintCalls()); n != 1 {
		t.Fatalf("%d Mint calls for three scopes, want 1: the scope is in no cache key", n)
	}
	// The default minimum, read-write: read and propose are refused before
	// the row is read (bob has none, so a read would answer ErrSignInAgain).
	for _, s := range []token.Scope{token.ScopeRead, token.ScopePropose, "", "bogus"} {
		r := req("bob")
		r.Service, r.TokenScope = rwMin.Name, s
		if _, err := f.b.Token(context.Background(), r); !errors.Is(err, ErrScopeTooLow) {
			t.Fatalf("%q: Token = %v, want ErrScopeTooLow", s, err)
		}
	}
	f.m.each = func(string) (authprovider.Minted, error) {
		return authprovider.Minted{Token: "svc-writer", Expires: time.Now().Add(time.Hour), Audience: []string{rwMin.Audience}, Offline: "off-ada"}, nil
	}
	for _, s := range []token.Scope{token.ScopeReadWrite, token.ScopeAdmin} {
		r := req("ada")
		r.Service, r.TokenScope = rwMin.Name, s
		if got, err := f.b.Token(context.Background(), r); err != nil || got.Token != "svc-writer" {
			t.Fatalf("%s: Token = %+v, %v", s, got, err)
		}
	}
	if n := len(f.m.mintCalls()); n != 2 {
		t.Fatalf("%d Mint calls, want 2", n)
	}
}

// Q75: a row collected longer ago than MaxAge is refused with no Mint, also
// while a cached token for it is fresh, and is left for the janitor.
func TestTokenPastMaxAge(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	f.m.script(mintStep{m: minted("svc-ada", "off-ada")})
	if _, err := f.b.Token(context.Background(), req("ada")); err != nil {
		t.Fatal(err)
	}
	if !f.cached("ada") {
		t.Fatal("the token was not cached")
	}
	f.clock.add(maxAge + time.Minute)
	if _, err := f.b.Token(context.Background(), req("ada")); !errors.Is(err, ErrSignInAgain) {
		t.Fatalf("Token = %v, want ErrSignInAgain", err)
	}
	if n := len(f.m.mintCalls()); n != 1 {
		t.Fatalf("%d Mint calls, want only the first", n)
	}
	if f.stored("ada") != "off-ada" {
		t.Error("the row past MaxAge was not left for the janitor")
	}
	if f.cached("ada") {
		t.Error("the person's cache entries were not dropped")
	}
}

// Review Focus 3: a token within the cache margin of its exp is handed out,
// never cached, and the next call mints again.
func TestTokenNearExpiryIsNotCached(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	for _, left := range []time.Duration{10 * time.Second, cacheMargin} {
		m := minted("svc-ada", "off-ada")
		m.Expires = time.Now().Add(left)
		f.m.script(mintStep{m: m})
		got, err := f.b.Token(context.Background(), req("ada"))
		if err != nil || got.Token != "svc-ada" {
			t.Fatalf("%v left: Token = %+v, %v", left, got, err)
		}
		if f.cached("ada") {
			t.Fatalf("a token %v from exp was cached", left)
		}
	}
	if n := len(f.m.mintCalls()); n != 2 {
		t.Fatalf("%d Mint calls, want 2", n)
	}
}

// Q89, Q105: two brokers over one database (two replicas) asking for one
// person at once never Mint at the same time; the second mints with the
// token the first rotated. The brokers' clocks do not matter.
func TestTokenTwoBrokersOneLease(t *testing.T) {
	for _, skew := range []time.Duration{0, time.Hour, -time.Hour} {
		t.Run(fmt.Sprint("skew ", skew), func(t *testing.T) {
			f := newFixture(t)
			f.collect("ada", "off-ada")
			other := f.broker(f.key, f.m, &clock{off: skew})
			refused := make(chan struct{}, 1)
			take := other.takeLease
			other.takeLease = func(ctx context.Context, person, rev string, d time.Duration) (bool, error) {
				ok, err := take(ctx, person, rev, d)
				if !ok && err == nil {
					select {
					case refused <- struct{}{}:
					default:
					}
				}
				return ok, err
			}
			hold := make(chan struct{})
			f.m.started = make(chan string, 2)
			f.m.script(
				mintStep{m: minted("svc-1", "off-ada-2"), hold: hold},
				mintStep{m: minted("svc-2", "off-ada-3")},
			)
			first := make(chan error, 1)
			go func() {
				_, err := f.b.Token(context.Background(), req("ada"))
				first <- err
			}()
			<-f.m.started
			second := make(chan error, 1)
			go func() {
				_, err := other.Token(context.Background(), req("ada"))
				second <- err
			}()
			<-refused // the second waits on the lease
			close(hold)
			if err := <-first; err != nil {
				t.Fatalf("first: %v", err)
			}
			if err := <-second; err != nil {
				t.Fatalf("second: %v", err)
			}
			calls := f.m.mintCalls()
			if len(calls) != 2 || calls[0].offline != "off-ada" || calls[1].offline != "off-ada-2" {
				t.Fatalf("Mint calls %+v, want the second with the rotated token", calls)
			}
			if f.m.most != 1 {
				t.Fatalf("%d Mints at once, want 1", f.m.most)
			}
			if f.stored("ada") != "off-ada-3" {
				t.Error("the second rotation is not stored")
			}
			f.noLease("ada")
		})
	}
}

// Q89, Q97: a broker that cannot take the lease within its wait (LeaseWait;
// shortened here, it is a real timer) answers ErrUnavailable after rereading
// the row more than once, and deletes nothing.
func TestTokenLeaseHeldPastWait(t *testing.T) {
	logs := captureLogs(t)
	f := newFixture(t)
	f.collect("ada", "off-ada")
	other := f.broker(f.key, f.m, &clock{})
	if other.leaseWait != LeaseWait {
		t.Fatalf("a new broker waits %v for a lease, want LeaseWait %v", other.leaseWait, LeaseWait)
	}
	other.leaseWait = 3 * LeaseRecheck
	var tries atomic.Int32
	take := other.takeLease
	other.takeLease = func(ctx context.Context, person, rev string, d time.Duration) (bool, error) {
		tries.Add(1)
		return take(ctx, person, rev, d)
	}
	hold := make(chan struct{})
	f.m.started = make(chan string, 1)
	f.m.script(mintStep{m: minted("svc-1", "off-ada"), hold: hold})
	first := make(chan error, 1)
	go func() {
		_, err := f.b.Token(context.Background(), req("ada"))
		first <- err
	}()
	<-f.m.started
	start := time.Now()
	_, err := other.Token(context.Background(), req("ada"))
	waited := time.Since(start)
	close(hold)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("second: %v, want ErrUnavailable", err)
	}
	if waited < other.leaseWait {
		t.Errorf("gave up after %v, want at least %v", waited, other.leaseWait)
	}
	if n := tries.Load(); n < 3 {
		t.Errorf("%d tries at the lease, want the first and at least two rereads", n)
	}
	if err := <-first; err != nil {
		t.Fatalf("first: %v", err)
	}
	if n := len(f.m.mintCalls()); n != 1 {
		t.Fatalf("%d Mint calls, want 1", n)
	}
	if f.stored("ada") != "off-ada" {
		t.Error("the row was not kept")
	}
	if n := len(logs.lines("agent_token.mint_failed")); n != 0 {
		t.Errorf("%d mint_failed lines for a lease wait; the provider was not asked", n)
	}
}

// Q89: a lease left by a broker that stopped mid-mint is taken once it has
// passed.
func TestTokenTakesALeaseThatPassed(t *testing.T) {
	f := newFixture(t)
	r := f.collect("ada", "off-ada")
	ok, err := f.rows.Lease(context.Background(), "ada", r.Rev, 300*time.Millisecond)
	if err != nil || !ok {
		t.Fatalf("Lease = %v, %v", ok, err)
	}
	f.m.script(mintStep{m: minted("svc-ada", "off-ada")})
	if got, err := f.b.Token(context.Background(), req("ada")); err != nil || got.Token != "svc-ada" {
		t.Fatalf("Token = %+v, %v", got, err)
	}
	f.noLease("ada")
}

// Q89: a Mint that does not rotate, or fails, leaves no lease.
func TestTokenLeavesNoLease(t *testing.T) {
	for _, tc := range []struct {
		name string
		step mintStep
	}{
		{"no rotation", mintStep{m: minted("svc-ada", "off-ada")}},
		{"a rotation", mintStep{m: minted("svc-ada", "off-ada-2")}},
		{"a failure", mintStep{err: authprovider.ErrUnavailable}},
		{"a failure after a rotation", mintStep{m: authprovider.Minted{Offline: "off-ada-2"}, err: authprovider.ErrExchangeRefused}},
		{"a wrong audience", mintStep{m: authprovider.Minted{Token: "svc-ada", Expires: time.Now().Add(time.Hour), Audience: []string{"x"}, Offline: "off-ada"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.collect("ada", "off-ada")
			f.m.script(tc.step)
			_, _ = f.b.Token(context.Background(), req("ada"))
			f.noLease("ada")
		})
	}
}

// Q48, Q61, Q74, Q103 with Slice 1's C6 (one revocation ends more than the
// token sent): a revoke or a DeleteRev landing during Mint gives
// ErrSignInAgain and caches nothing; the rotated token is neither added to
// the waiting revocations nor sent to RevokeOffline (the fake fails the
// test on that call).
func TestTokenRevokeDuringMint(t *testing.T) {
	markRevoking := func(f *fixture) {
		if _, err := f.rows.MarkRevoking(context.Background(), actor, "ada"); err != nil {
			f.t.Error(err)
		}
	}
	deleteRev := func(f *fixture) {
		if ok, err := f.rows.DeleteRev(context.Background(), "ada", f.row("ada").Rev); err != nil || !ok {
			f.t.Error("DeleteRev", ok, err)
		}
	}
	for _, tc := range []struct {
		name    string
		during  func(*fixture)
		offline string // what Mint answers as the token to keep
		waiting int    // waiting revocations afterwards: only the one the revoke moved
	}{
		{"a revoke, rotated", markRevoking, "off-ada-2", 1},
		{"a revoke, not rotated", markRevoking, "off-ada", 1},
		{"a DeleteRev, rotated", deleteRev, "off-ada-2", 0},
		{"a DeleteRev, not rotated", deleteRev, "off-ada", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newFixture(t)
			before := f.collect("ada", "off-ada")
			f.m.script(mintStep{m: minted("svc-ada", tc.offline), during: func() { tc.during(f) }})
			got, err := f.b.Token(context.Background(), req("ada"))
			if !errors.Is(err, ErrSignInAgain) || got != (Issued{}) {
				t.Fatalf("Token = %+v, %v; want nothing and ErrSignInAgain", got, err)
			}
			if f.cached("ada") {
				t.Error("a token was cached")
			}
			if f.stored("ada") != "" {
				t.Error("a live row came back")
			}
			w := f.waiting()
			if len(w) != tc.waiting {
				t.Fatalf("%d waiting revocations, want %d", len(w), tc.waiting)
			}
			if tc.waiting == 1 && w[0].Sealed != before.Sealed {
				t.Error("the waiting row is not the one the revoke moved")
			}
			if n := len(logs.lines("agent_token.issued")); n != 0 {
				t.Errorf("%d issued lines", n)
			}
		})
	}
}

// Q61: a revoke and a new sign-in during a Mint that did not rotate: another
// gen starts the call over once with the new row.
func TestTokenNewGenDuringMintStartsOver(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	f.m.script(
		mintStep{m: minted("svc-old", "off-ada"), during: func() {
			if _, err := f.rows.MarkRevoking(context.Background(), actor, "ada"); err != nil {
				t.Error(err)
			}
			f.collect("ada", "off-ada-new")
		}},
		mintStep{m: minted("svc-new", "off-ada-new")},
	)
	got, err := f.b.Token(context.Background(), req("ada"))
	if err != nil || got.Token != "svc-new" {
		t.Fatalf("Token = %+v, %v; want the token minted from the new row", got, err)
	}
	calls := f.m.mintCalls()
	if len(calls) != 2 || calls[1].offline != "off-ada-new" {
		t.Fatalf("Mint calls %+v", calls)
	}
}

// Q61: another writer rotated the row while Mint ran: its value stays, the
// token is handed out and not cached.
func TestTokenRotateConflict(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	f.m.script(mintStep{m: minted("svc-ada", "off-ada-mine"), during: func() {
		sealed, err := f.b.vault.seal("ada", "off-ada-theirs")
		if err != nil {
			t.Error(err)
		}
		if _, err := f.rows.Rotate(context.Background(), "ada", f.row("ada").Rev, sealed); err != nil {
			t.Error(err)
		}
	}})
	got, err := f.b.Token(context.Background(), req("ada"))
	if err != nil || got.Token != "svc-ada" {
		t.Fatalf("Token = %+v, %v", got, err)
	}
	if f.stored("ada") != "off-ada-theirs" {
		t.Error("the other writer's value did not stay")
	}
	if f.cached("ada") {
		t.Error("a token was cached after a conflict")
	}
	f.noLease("ada")
}

// A store write after Mint that hangs (a stalled connection, a person lock
// held elsewhere) ends when the lease would let another replica in: the call
// returns an error and the person's lock is free for the next call.
func TestTokenPostMintWriteIsBounded(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	f.b.leaseFor = 500 * time.Millisecond
	f.b.rotate = func(ctx context.Context, _, _, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	f.m.script(mintStep{m: minted("svc-ada", "off-ada-2")})
	done := make(chan error, 1)
	go func() {
		_, err := f.b.Token(context.Background(), req("ada"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, ErrSignInAgain) {
			t.Fatalf("Token = %v, want the write's error", err)
		}
		noSecretIn(t, "error", err.Error(), "off-ada", "off-ada-2", "svc-ada")
	case <-time.After(5 * time.Second):
		t.Fatal("the write after Mint is not bounded")
	}
	// The person's lock is free: a second call for ada proceeds. The
	// hung write left the lease to pass, as a stopped broker's does.
	f.b.rotate = f.rows.Rotate
	f.m.script(mintStep{m: minted("svc-ada-2", "off-ada-3")})
	got, err := f.b.Token(context.Background(), req("ada"))
	if err != nil || got.Token != "svc-ada-2" {
		t.Fatalf("second Token = %+v, %v", got, err)
	}
	if f.stored("ada") != "off-ada-3" {
		t.Error("the second rotation is not stored")
	}
}

// A caller that goes away during Mint after the refresh rotated the token
// does not lose the rotated token.
func TestTokenCancelledCallerKeepsRotatedToken(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.m.script(mintStep{m: minted("svc-ada", "off-ada-2"), during: cancel})
	_, _ = f.b.Token(ctx, req("ada"))
	if got := f.stored("ada"); got != "off-ada-2" {
		t.Fatalf("stored %q, want the rotated token", got)
	}
	f.noLease("ada")
}

// Spec "Refresh lease": a lease does not pass while its holder still talks
// to Keycloak. Mint's deadline is measured from the start of the Lease call
// that took the lease, so a slow lease commit does not stretch it.
func TestTokenMintDeadlineCountsFromTheLease(t *testing.T) {
	f := newFixture(t)
	f.collect("ada", "off-ada")
	var started time.Time
	f.b.takeLease = func(ctx context.Context, person, rev string, d time.Duration) (bool, error) {
		started = time.Now()
		ok, err := f.rows.Lease(ctx, person, rev, d)
		time.Sleep(300 * time.Millisecond) // a slow commit
		return ok, err
	}
	f.m.script(mintStep{m: minted("svc-ada", "off-ada")})
	if _, err := f.b.Token(context.Background(), req("ada")); err != nil {
		t.Fatal(err)
	}
	f.m.mu.Lock()
	deadline := f.m.deadlines[0]
	f.m.mu.Unlock()
	if deadline.IsZero() {
		t.Fatal("Mint ran with no deadline")
	}
	if latest := started.Add(MintDeadline); deadline.After(latest) {
		t.Fatalf("Mint's deadline is %v past the lease's start plus MintDeadline", deadline.Sub(latest))
	}
}

// Owner decision on checkpoint C4: a caller that went away during a Mint
// that then fails is not the provider failing. No mint_failed line, the
// context's error, and a rotated token is still kept.
func TestTokenCancelledCallerIsNotMintFailed(t *testing.T) {
	logs := captureLogs(t)
	f := newFixture(t)
	f.collect("ada", "off-ada")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.m.script(mintStep{m: authprovider.Minted{Offline: "off-ada-2"}, err: authprovider.ErrUnavailable, during: cancel})
	_, err := f.b.Token(ctx, req("ada"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Token = %v, want the context's error", err)
	}
	if n := len(logs.lines("agent_token.mint_failed")); n != 0 {
		t.Errorf("%d mint_failed lines for a caller that went away", n)
	}
	if got := f.stored("ada"); got != "off-ada-2" {
		t.Errorf("stored %q, want the rotated token", got)
	}
	f.noLease("ada")
}

// errNoEndpoint is RevokeOffline's answer for a provider with no revocation
// endpoint: a plain error, final (Q102).
var errNoEndpoint = errors.New("the provider has no revocation endpoint")

// errDown is RevokeOffline's answer for an endpoint that answered 503: not
// final (Q102).
var errDown = fmt.Errorf("%w: revocation endpoint answered 503", authprovider.ErrUnavailable)

// warnLines is the WARN lines in the logs.
func warnLines(logs *lockedBuffer) []string {
	var out []string
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "level=WARN") {
			out = append(out, line)
		}
	}
	return out
}

// Every method but Token, on a nil broker (the switch off): Wanted false,
// Keep refused with ErrOff and nothing stored, Status the zero value, and
// the revokes do nothing.
func TestNilBrokerMethods(t *testing.T) {
	var b *Broker
	ctx := context.Background()
	if ok, err := b.Wanted(ctx, "ada"); ok || err != nil {
		t.Errorf("Wanted = %v, %v; want false, nil", ok, err)
	}
	if err := b.Keep(ctx, "ada", "off-ada"); !errors.Is(err, ErrOff) {
		t.Errorf("Keep = %v, want ErrOff", err)
	}
	if s, err := b.Status(ctx, "ada"); s != (Status{}) || err != nil {
		t.Errorf("Status = %+v, %v; want the zero Status", s, err)
	}
	if err := b.Revoke(ctx, actor, "ada"); err != nil {
		t.Errorf("Revoke = %v", err)
	}
	if err := b.Block(ctx, actor, "ada"); err != nil {
		t.Errorf("Block = %v", err)
	}
	if err := b.Unblock(ctx, actor, "ada"); err != nil {
		t.Errorf("Unblock = %v", err)
	}
}

// Q60: the host is asked before the second request; a blocked person is
// not wanted.
func TestWanted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		blocked bool
		want    bool
	}{
		{"not blocked", false, true},
		{"blocked", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.blocked {
				if _, _, err := f.rows.Block(context.Background(), actor, "ada"); err != nil {
					t.Fatal(err)
				}
			}
			got, err := f.b.Wanted(context.Background(), "ada")
			if err != nil || got != tc.want {
				t.Fatalf("Wanted = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// Q3, Q47, Q70: Keep stores the token sealed for the person with a new gen,
// and replacing a row sends nothing to RevokeOffline (the fake fails the
// test on an unscripted call).
func TestKeepReplacesWithoutRevoking(t *testing.T) {
	f := newFixture(t)
	if err := f.b.Keep(context.Background(), "ada", "off-ada"); err != nil {
		t.Fatal(err)
	}
	first := f.row("ada")
	if f.stored("ada") != "off-ada" {
		t.Fatal("Keep did not store the token")
	}
	if strings.Contains(first.Sealed, "off-ada") {
		t.Fatal("the stored value is not sealed")
	}
	if err := f.b.Keep(context.Background(), "ada", "off-ada-2"); err != nil {
		t.Fatal(err)
	}
	if got := f.stored("ada"); got != "off-ada-2" {
		t.Fatalf("stored %q, want the new token", got)
	}
	if f.row("ada").Gen == first.Gen {
		t.Error("a new collection kept the gen")
	}
	if n := len(f.m.revokeCalls()); n != 0 {
		t.Errorf("%d RevokeOffline calls, want none", n)
	}
	if n := len(f.waiting()); n != 0 {
		t.Errorf("%d waiting revocations, want none", n)
	}
}

// Q46, Q98, Q102, Q109: Keep for a person an admin blocked after the host
// was asked stores no live row, keeps the token waiting and sends it; a
// final answer deletes the waiting row and ErrUnavailable leaves it.
func TestKeepBlocked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  error
		waiting int
		warns   int
		status  string // a text the one warning must carry
	}{
		{"a 2xx", nil, 0, 0, ""},
		{"no revocation endpoint", errNoEndpoint, 0, 1, "no revocation endpoint"},
		{"unavailable", errDown, 1, 1, "503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newFixture(t)
			if _, _, err := f.rows.Block(context.Background(), actor, "ada"); err != nil {
				t.Fatal(err)
			}
			f.m.answerRevokes(tc.answer)
			err := f.b.Keep(context.Background(), "ada", "off-ada")
			if !errors.Is(err, ErrBlocked) {
				t.Fatalf("Keep = %v, want ErrBlocked", err)
			}
			if f.stored("ada") != "" {
				t.Error("a live row was stored for a blocked person")
			}
			if got := f.m.revokeCalls(); len(got) != 1 || got[0] != "off-ada" {
				t.Errorf("RevokeOffline calls %q, want the collected token once", got)
			}
			w := f.waiting()
			if len(w) != tc.waiting {
				t.Fatalf("%d waiting revocations, want %d", len(w), tc.waiting)
			}
			if tc.waiting == 1 {
				if v, err := f.b.vault.open("ada", w[0].Sealed); err != nil || v != "off-ada" {
					t.Errorf("the waiting row opens to %q, %v; want the collected token", v, err)
				}
			}
			warns := warnLines(logs)
			if len(warns) != tc.warns {
				t.Fatalf("%d warnings, want %d: %q", len(warns), tc.warns, warns)
			}
			if tc.warns == 1 && !strings.Contains(warns[0], tc.status) {
				t.Errorf("the warning %q does not carry %q", warns[0], tc.status)
			}
			sealed := ""
			if len(w) == 1 {
				sealed = w[0].Sealed
			}
			noSecretIn(t, "logs", logs.String(), "off-ada", sealed)
			noSecretIn(t, "error", err.Error(), "off-ada", sealed)
		})
	}
}

// Q95: a sign-in while a revocation waits stores the new token and leaves
// the waiting one.
func TestKeepAfterARevokeThatWaits(t *testing.T) {
	f := newFixture(t)
	before := f.collect("ada", "off-ada")
	f.m.answerRevokes(errDown)
	if err := f.b.Revoke(context.Background(), actor, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := f.b.Keep(context.Background(), "ada", "off-ada-2"); err != nil {
		t.Fatal(err)
	}
	if got := f.stored("ada"); got != "off-ada-2" {
		t.Fatalf("stored %q, want the new token", got)
	}
	w := f.waiting()
	if len(w) != 1 || w[0].Sealed != before.Sealed || w[0].Gen != before.Gen {
		t.Fatalf("waiting %+v, want only the revoked token, unchanged", w)
	}
	s, err := f.b.Status(context.Background(), "ada")
	if err != nil || !s.Active {
		t.Errorf("Status = %+v, %v; want active with the new token", s, err)
	}
	f.m.script(mintStep{m: minted("svc-ada", "off-ada-2")})
	if _, err := f.b.Token(context.Background(), req("ada")); err != nil {
		t.Fatalf("Token = %v", err)
	}
	if c := f.m.mintCalls(); len(c) != 1 || c[0].offline != "off-ada-2" {
		t.Errorf("Mint calls %+v, want one with the new token", c)
	}
}

// revokers is the two ways a person's agent access is revoked through the
// broker: their own in Settings and an admin's (Journey 7; the removal is
// Task 15's, Keycloak's refusal Task 12's invalid_grant row).
var revokers = []struct {
	name    string
	revoke  func(*Broker, context.Context, string) error
	blocked bool
}{
	{"Settings revoke", func(b *Broker, ctx context.Context, p string) error { return b.Revoke(ctx, actor, p) }, false},
	{"admin revoke", func(b *Broker, ctx context.Context, p string) error { return b.Block(ctx, actor, p) }, true},
}

// Journey 7, Q87, Q95: a revoke stops agents at once: the cache is dropped,
// the next Token is ErrSignInAgain with no Mint although a cached token was
// fresh, and Status is not active. The moved token is sent and, on a 2xx,
// deleted.
func TestRevokeStopsAgents(t *testing.T) {
	for _, tc := range revokers {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.collect("ada", "off-ada")
			f.collect("bob", "off-bob")
			f.m.script(mintStep{m: minted("svc-ada", "off-ada")}, mintStep{m: minted("svc-bob", "off-bob")})
			for _, p := range []string{"ada", "bob"} {
				if _, err := f.b.Token(context.Background(), req(p)); err != nil {
					t.Fatal(err)
				}
			}
			f.m.answerRevokes(nil)
			if err := tc.revoke(f.b, context.Background(), "ada"); err != nil {
				t.Fatalf("revoke = %v", err)
			}
			if f.cached("ada") {
				t.Error("the person's cache entries were not dropped")
			}
			if !f.cached("bob") {
				t.Error("another person's cache entries were dropped")
			}
			if _, err := f.b.Token(context.Background(), req("ada")); !errors.Is(err, ErrSignInAgain) {
				t.Fatalf("Token after the revoke = %v, want ErrSignInAgain", err)
			}
			if n := len(f.m.mintCalls()); n != 2 {
				t.Errorf("%d Mint calls, want only the two before the revoke", n)
			}
			if got := f.m.revokeCalls(); len(got) != 1 || got[0] != "off-ada" {
				t.Errorf("RevokeOffline calls %q, want the moved token once", got)
			}
			if n := len(f.waiting()); n != 0 {
				t.Errorf("%d waiting revocations after a 2xx, want none", n)
			}
			s, err := f.b.Status(context.Background(), "ada")
			if err != nil || s.Active || !s.Since.IsZero() || s.Blocked != tc.blocked {
				t.Errorf("Status = %+v, %v; want not active, blocked %v", s, err, tc.blocked)
			}
			if ok, err := f.b.Wanted(context.Background(), "ada"); err != nil || ok == tc.blocked {
				t.Errorf("Wanted = %v, %v; want %v", ok, err, !tc.blocked)
			}
			if _, err := f.b.Token(context.Background(), req("bob")); err != nil {
				t.Errorf("another person's Token = %v", err)
			}
		})
	}
}

// Q87, Q95, spec row "Broker to identity provider": after a revoke Token is
// ErrSignInAgain with no Mint also while a cached token for the person is
// fresh. The revoke runs on one replica and empties only that one's cache;
// another replica's entry is still fresh, and its Token must read the row
// before the cache.
func TestRevokeStopsAnotherReplica(t *testing.T) {
	for _, tc := range revokers {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			other := f.broker(f.key, f.m, f.clock)
			f.collect("ada", "off-ada")
			f.m.script(mintStep{m: minted("svc-ada", "off-ada")})
			if _, err := other.Token(context.Background(), req("ada")); err != nil {
				t.Fatal(err)
			}
			f.m.answerRevokes(nil)
			if err := tc.revoke(f.b, context.Background(), "ada"); err != nil {
				t.Fatalf("revoke = %v", err)
			}
			other.cache.mu.Lock()
			fresh := len(other.cache.m["ada"]) > 0
			other.cache.mu.Unlock()
			if !fresh {
				t.Fatal("the other replica's cached token is gone: the case is not set up")
			}
			got, err := other.Token(context.Background(), req("ada"))
			if !errors.Is(err, ErrSignInAgain) || got != (Issued{}) {
				t.Fatalf("the other replica's Token = %+v, %v; want nothing and ErrSignInAgain", got, err)
			}
			if n := len(f.m.mintCalls()); n != 1 {
				t.Errorf("%d Mint calls, want only the one before the revoke", n)
			}
		})
	}
}

// Q87, Q102: whatever the provider answers, a revoke returns nil; a final
// answer deletes the waiting row, ErrUnavailable leaves it with one warning
// whose err names the HTTP status. No token or sealed value is logged.
func TestRevokeProviderAnswers(t *testing.T) {
	for _, r := range revokers {
		for _, tc := range []struct {
			name    string
			answer  error
			waiting int
			warns   int
			status  string
		}{
			{"a 2xx", nil, 0, 0, ""},
			{"no revocation endpoint", errNoEndpoint, 0, 1, "no revocation endpoint"},
			{"unavailable", errDown, 1, 1, "503"},
		} {
			t.Run(r.name+", "+tc.name, func(t *testing.T) {
				logs := captureLogs(t)
				f := newFixture(t)
				before := f.collect("ada", "off-ada")
				f.m.answerRevokes(tc.answer)
				if err := r.revoke(f.b, context.Background(), "ada"); err != nil {
					t.Fatalf("revoke = %v, want nil", err)
				}
				if f.stored("ada") != "" {
					t.Error("the live row is still there")
				}
				w := f.waiting()
				if len(w) != tc.waiting {
					t.Fatalf("%d waiting revocations, want %d", len(w), tc.waiting)
				}
				if tc.waiting == 1 && (w[0].Sealed != before.Sealed || w[0].Gen != before.Gen) {
					t.Error("the waiting row is not the moved row unchanged")
				}
				warns := warnLines(logs)
				if len(warns) != tc.warns {
					t.Fatalf("%d warnings, want %d: %q", len(warns), tc.warns, warns)
				}
				if tc.warns == 1 && !strings.Contains(warns[0], tc.status) {
					t.Errorf("the warning %q does not carry %q", warns[0], tc.status)
				}
				noSecretIn(t, "logs", logs.String(), "off-ada", before.Sealed)
			})
		}
	}
}

// A revoke with no live row moves nothing and sends nothing; an admin's
// still leaves the block (Q46, Q87).
func TestRevokeNothingStored(t *testing.T) {
	for _, r := range revokers {
		t.Run(r.name, func(t *testing.T) {
			f := newFixture(t)
			if err := r.revoke(f.b, context.Background(), "ada"); err != nil {
				t.Fatalf("revoke = %v", err)
			}
			if n := len(f.m.revokeCalls()); n != 0 {
				t.Errorf("%d RevokeOffline calls, want none", n)
			}
			if n := len(f.waiting()); n != 0 {
				t.Errorf("%d waiting revocations, want none", n)
			}
			s, err := f.b.Status(context.Background(), "ada")
			if err != nil || s.Blocked != r.blocked {
				t.Errorf("Status = %+v, %v; want blocked %v", s, err, r.blocked)
			}
		})
	}
}

// A moved value that does not open is deleted without asking the provider.
func TestRevokeValueDoesNotOpen(t *testing.T) {
	for _, r := range revokers {
		t.Run(r.name, func(t *testing.T) {
			f := newFixture(t)
			other := vault{key: newKey(t)}
			sealed, err := other.seal("ada", "off-ada")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.rows.Put(context.Background(), "ada", sealed); err != nil {
				t.Fatal(err)
			}
			if err := r.revoke(f.b, context.Background(), "ada"); err != nil {
				t.Fatalf("revoke = %v", err)
			}
			if _, err := f.rows.Get(context.Background(), "ada"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the live row: %v, want it moved", err)
			}
			if n := len(f.m.revokeCalls()); n != 0 {
				t.Errorf("%d RevokeOffline calls, want none", n)
			}
			if n := len(f.waiting()); n != 0 {
				t.Errorf("%d waiting revocations, want none", n)
			}
		})
	}
}

// Q46, Q59: Unblock lets the person's next sign-in collect a token again.
func TestUnblock(t *testing.T) {
	f := newFixture(t)
	if err := f.b.Block(context.Background(), actor, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := f.b.Unblock(context.Background(), actor, "ada"); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.b.Wanted(context.Background(), "ada"); err != nil || !ok {
		t.Fatalf("Wanted after Unblock = %v, %v", ok, err)
	}
	if err := f.b.Keep(context.Background(), "ada", "off-ada"); err != nil {
		t.Fatalf("Keep after Unblock = %v", err)
	}
	if f.stored("ada") != "off-ada" {
		t.Error("Keep after Unblock stored nothing")
	}
	if err := f.b.Unblock(context.Background(), actor, "ada"); err != nil {
		t.Errorf("Unblock with no block = %v", err)
	}
}

// Q75, Q87, Q95: Status reads the live row and the block only; the value is
// not opened.
func TestStatus(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*fixture) time.Time // the collected time Since should be, or zero
		want  Status
	}{
		{"nothing stored", func(*fixture) time.Time { return time.Time{} }, Status{}},
		{"a live token", func(f *fixture) time.Time { return f.collect("ada", "off-ada").CollectedAt }, Status{Active: true}},
		{"past MaxAge", func(f *fixture) time.Time {
			f.collect("ada", "off-ada")
			f.clock.add(maxAge + time.Minute)
			return time.Time{}
		}, Status{}},
		{"a value that does not open", func(f *fixture) time.Time {
			if _, err := f.rows.Put(context.Background(), "ada", "v1.not-sealed"); err != nil {
				f.t.Fatal(err)
			}
			return f.row("ada").CollectedAt
		}, Status{Active: true}},
		{"blocked", func(f *fixture) time.Time {
			f.collect("ada", "off-ada")
			if _, _, err := f.rows.Block(context.Background(), actor, "ada"); err != nil {
				f.t.Fatal(err)
			}
			return time.Time{}
		}, Status{Blocked: true}},
		{"a revocation waits", func(f *fixture) time.Time {
			f.collect("ada", "off-ada")
			if _, err := f.rows.MarkRevoking(context.Background(), actor, "ada"); err != nil {
				f.t.Fatal(err)
			}
			return time.Time{}
		}, Status{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			want := tc.want
			want.Since = tc.setup(f)
			got, err := f.b.Status(context.Background(), "ada")
			if err != nil || !got.Since.Equal(want.Since) || got.Active != want.Active || got.Blocked != want.Blocked {
				t.Fatalf("Status = %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

// moves is the three ways a token is moved to the waiting revocations and
// sent at once: a person's revoke, an admin's block, and a sign-in for a
// person blocked after the host was asked. Each sets up its person and
// makes the call; Keep's answer is ErrBlocked, the others' nil.
var moves = []struct {
	name    string
	setup   func(t *testing.T, f *fixture)
	call    func(b *Broker, ctx context.Context) error
	wantErr error
}{
	{"Settings revoke",
		func(t *testing.T, f *fixture) { f.collect("ada", "off-ada") },
		func(b *Broker, ctx context.Context) error { return b.Revoke(ctx, actor, "ada") }, nil},
	{"admin revoke",
		func(t *testing.T, f *fixture) { f.collect("ada", "off-ada") },
		func(b *Broker, ctx context.Context) error { return b.Block(ctx, actor, "ada") }, nil},
	{"sign-in of a blocked person",
		func(t *testing.T, f *fixture) {
			if _, _, err := f.rows.Block(context.Background(), actor, "ada"); err != nil {
				t.Fatal(err)
			}
		},
		func(b *Broker, ctx context.Context) error { return b.Keep(ctx, "ada", "off-ada") }, ErrBlocked},
}

// cancelMinter cancels the caller's context as the provider is asked, as
// a browser that went away right after the move would, and answers
// ErrUnavailable when the context it is given has ended, as an HTTP client
// would. Otherwise it passes the call on to the fake.
type cancelMinter struct {
	*fakeMinter
	cancel   func()
	deadline time.Duration // how long the context it was given had left; 0 for none
}

func (c *cancelMinter) RevokeOffline(ctx context.Context, offline string) error {
	c.cancel()
	if d, ok := ctx.Deadline(); ok {
		c.deadline = time.Until(d)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %v", authprovider.ErrUnavailable, ctx.Err())
	}
	return c.fakeMinter.RevokeOffline(ctx, offline)
}

// Owner decision (Slice 11 round): the moved token is sent, and its
// waiting row deleted on a 2xx, although the caller's context ends right
// after the move; the send runs within a bound.
func TestMovedTokenSentAfterCallerCancels(t *testing.T) {
	for _, tc := range moves {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(t, f)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m := &cancelMinter{fakeMinter: f.m, cancel: cancel}
			b := f.broker(f.key, m, f.clock)
			f.m.answerRevokes(nil)
			if err := tc.call(b, ctx); !errors.Is(err, tc.wantErr) || tc.wantErr == nil && err != nil {
				t.Fatalf("call = %v, want %v", err, tc.wantErr)
			}
			if got := f.m.revokeCalls(); len(got) != 1 || got[0] != "off-ada" {
				t.Errorf("the provider received %q, want the moved token", got)
			}
			if n := len(f.waiting()); n != 0 {
				t.Errorf("%d waiting rows after a 2xx, want none", n)
			}
			if m.deadline <= 0 || m.deadline > revokeSendFor {
				t.Errorf("the send had %v left, want a deadline within %v", m.deadline, revokeSendFor)
			}
		})
	}
}

// Owner decision (Slice 11 round): a store error after the move and a
// final answer is one agent_token.revoke_waits warning and not an error:
// Revoke and Block answer nil, Keep still ErrBlocked, and the waiting row
// stays for the janitor. No token is logged.
func TestMovedTokenDeleteFailsAfterFinalAnswer(t *testing.T) {
	for _, tc := range moves {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newFixture(t)
			tc.setup(t, f)
			f.b.deleteRevoking = func(context.Context, string, string) (bool, error) {
				return false, errors.New("database is locked")
			}
			f.m.answerRevokes(nil)
			err := tc.call(f.b, context.Background())
			if err != tc.wantErr {
				t.Fatalf("call = %v, want %v", err, tc.wantErr)
			}
			w := f.waiting()
			if len(w) != 1 {
				t.Fatalf("%d waiting rows, want the one the delete left", len(w))
			}
			lines := logs.lines("agent_token.revoke_waits")
			if len(lines) != 1 || !strings.Contains(lines[0], "person=ada") || !strings.Contains(lines[0], "database is locked") {
				t.Errorf("agent_token.revoke_waits lines %q, want one naming the person and the error", lines)
			}
			noSecretIn(t, "logs", logs.String(), "off-ada", w[0].Sealed)
		})
	}
}

// agent_kind is the kind of the request's agent: session, token and job join
// app and approval, and the broker logs each as it is.
func TestTokenLogsEachAgentKind(t *testing.T) {
	for _, kind := range []string{AgentApp, AgentApproval, AgentSession, AgentToken, AgentJob} {
		t.Run(kind, func(t *testing.T) {
			logs := captureLogs(t)
			f := newFixture(t)
			f.collect("ada", "off-ada")
			f.m.script(mintStep{m: minted("svc-ada", "off-ada-2")})
			r := req("ada")
			r.Agent = Agent{Kind: kind}
			if _, err := f.b.Token(context.Background(), r); err != nil {
				t.Fatal(err)
			}
			lines := logs.lines("agent_token.issued")
			if len(lines) != 1 || !strings.Contains(lines[0], "agent_kind="+kind+" ") {
				t.Fatalf("issued lines %q, want one with agent_kind=%s", lines, kind)
			}
		})
	}
}
