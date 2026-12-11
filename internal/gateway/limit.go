package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/authn"
)

// limitTTL is how long a replica keeps a person's limit status (spec T14).
const limitTTL = 5 * time.Second

// limitEntry is one person's cached limit status.
type limitEntry struct {
	limit packapi.Limit
	off   bool // the pack's limits are off
	at    time.Time
}

// packLimits reads and changes limits in the pack's key manager in person
// mode (spec T14, T15), always with the caller's own token from the broker,
// never another person's and never the admin key. It keeps each person's
// limit status for limitTTL in this replica; Seen drops it.
type packLimits struct {
	creds modelCredentials // Tokens and Service: the token and the refusal
	pack  *packapi.Client
	now   func() time.Time

	mu      sync.Mutex
	entries map[string]limitEntry
	// gens counts each person's Seen calls, so a read that started before
	// one does not store its now stale answer.
	gens map[string]uint64
}

func newPackLimits(cfg Config, now func() time.Time) *packLimits {
	return &packLimits{
		creds: modelCredentials{Tokens: cfg.AgentTokens, Service: cfg.PersonModels.Service},
		pack:  cfg.PackAPI, now: now,
		entries: map[string]limitEntry{}, gens: map[string]uint64{},
	}
}

// Mine is apps.Config.Limit: the caller's limit status from the pack, read
// with their own token (authn.ModelRequest), from this replica's cache
// while it is under limitTTL old. on is false when the pack's limits are
// off. A broker refusal wraps provider.ErrAccessOff, ErrAccessBlocked or
// ErrUnavailable, as the model calls' do; a caller that may not call a
// model as a person is authn.ErrNoModelCaller.
func (l *packLimits) Mine(ctx context.Context) (limit packapi.Limit, on bool, err error) {
	r, _, err := authn.ModelRequest(ctx, l.creds.Service)
	if err != nil {
		return packapi.Limit{}, false, fmt.Errorf("limit status: %w", err)
	}
	return l.mine(ctx, r)
}

// mine is Mine for the broker request r.
func (l *packLimits) mine(ctx context.Context, r agenttoken.Request) (limit packapi.Limit, on bool, err error) {
	l.mu.Lock()
	e, cached := l.entries[r.Person]
	gen := l.gens[r.Person]
	l.mu.Unlock()
	// The cache is read before the broker is asked: a person blocked in
	// the last few seconds may still see their read-only figures for up to
	// limitTTL, which is acceptable; no model call is made from here.
	if cached && l.now().Sub(e.at) < limitTTL {
		return e.limit, !e.off, nil
	}
	bearer, err := l.token(ctx, r)
	if err != nil {
		return packapi.Limit{}, false, err
	}
	limit, err = l.pack.MyLimit(ctx, bearer)
	off := errors.Is(err, packapi.ErrLimitsOff)
	if err != nil && !off {
		return packapi.Limit{}, false, fmt.Errorf("limit status: %w", err)
	}
	l.store(r.Person, gen, limitEntry{limit: limit, off: off, at: l.now()})
	return limit, !off, nil
}

// store keeps e for person unless Seen ran since gen was read, and drops
// expired entries.
func (l *packLimits) store(person string, gen uint64, e limitEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gens[person] != gen {
		return
	}
	for p, old := range l.entries {
		if e.at.Sub(old.at) >= limitTTL {
			delete(l.entries, p)
		}
	}
	l.entries[person] = e
}

// Seen is agentproxy.Proxy.LimitSeen: the proxy relayed a spend-limit
// refusal for person, so their next read asks the pack (Q14). It never
// blocks on I/O.
func (l *packLimits) Seen(person string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, person)
	l.gens[person]++
}

// Forward is admin.API.Limits: method and path of the pack's limits admin
// API (packapi.Forward's routes), with the signed-in admin's own token
// (kind session), never that of a person the query or body names (D16).
// A request that is not a browser session is authn.ErrNoSession.
func (l *packLimits) Forward(ctx context.Context, method, path string, query url.Values, body []byte) (int, []byte, error) {
	r, _, err := authn.ModelRequest(ctx, l.creds.Service)
	if err != nil {
		return 0, nil, fmt.Errorf("limits admin: %w", err)
	}
	// The routes refuse a token before they get here.
	if authn.ViaToken(ctx) || r.Agent.Kind != agenttoken.AgentSession {
		return 0, nil, fmt.Errorf("limits admin: %w", authn.ErrNoSession)
	}
	bearer, err := l.token(ctx, r)
	if err != nil {
		return 0, nil, err
	}
	status, answer, err := l.pack.Forward(ctx, bearer, method, path, query, body)
	if err != nil {
		return 0, nil, fmt.Errorf("limits admin: %w", err)
	}
	return status, answer, nil
}

// token is r's token from the broker; a refusal is modelCredentials'.
func (l *packLimits) token(ctx context.Context, r agenttoken.Request) (string, error) {
	issued, err := l.creds.Tokens.Token(ctx, r)
	if err != nil {
		return "", l.creds.refusal(ctx, r.Person, err)
	}
	if issued.Token == "" {
		return "", fmt.Errorf("limits: the broker issued an empty token: %w", provider.ErrUnavailable)
	}
	return issued.Token, nil
}
