// Package agenttoken is the agent token broker: it keeps each person's
// offline token, sealed, and hands a coding agent's request a short-lived
// token for one listed service, minted from it. The offline token never
// leaves the package.
package agenttoken

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Errors from Token, each matched with errors.Is.
var (
	// ErrOff is the switch being off: nothing was read.
	ErrOff = errors.New("agent tokens are off")
	// ErrServiceNotListed is a service not in agentTokens.services: nothing
	// was read and the provider was not asked.
	ErrServiceNotListed = errors.New("service not listed for agent tokens")
	// ErrSignInAgain means the person has no usable stored token: none was
	// collected, it does not open, the provider refused it, it was revoked
	// while a token was minted, or the provider
	// last took it more than MaxAge ago.
	ErrSignInAgain = errors.New("sign in to Tapas again")
	// ErrUnavailable means no token can be handed out now and the stored
	// token is kept: the provider could not be asked, refused the exchange,
	// issued a token that does not verify or names another audience, or
	// another replica held the refresh lease past LeaseWait.
	ErrUnavailable = errors.New("agent token unavailable")
)

// ErrBlocked is Keep's answer for a person an admin has blocked (Q46): no
// live row was stored and the collected token waits for revocation (Q109).
var ErrBlocked = errors.New("agent access blocked for this person")

// ErrScopeTooLow is the agent token's scope being below the service's
// minTokenScope (Q77): nothing was read and the provider was not asked.
var ErrScopeTooLow = errors.New("agent token scope below the service's minimum")

// The refresh lease (Q89), with Q97's values: LeaseFor 30 s, Mint under
// MintDeadline 25 s, a loser re-reads every LeaseRecheck 250 ms for up to
// LeaseWait 5 s.
const LeaseFor, MintDeadline, LeaseRecheck, LeaseWait = 30 * time.Second, 25 * time.Second, 250 * time.Millisecond, 5 * time.Second

// revokeSendFor bounds sending a token a revoke, a block or a blocked
// sign-in just moved, and deleting its waiting row after, on a context the
// caller's cancel does not reach (owner, Slice 11): the provider client's
// own timeout is 10 s, and the rest is the delete.
const revokeSendFor = 15 * time.Second

// AgentApp is the kind of an agent that is an app; its ID is the app's
// "namespace/name". The only kind until agentic jobs exist (Q45).
const AgentApp = "app"

// AgentApproval is the kind of a request made as a person applies, in their
// browser session, a change an agent proposed and they approved. It has no
// ID: the proposing agent was checked when the change was planned.
const AgentApproval = "approval"

// AgentSession is the kind of a request made for a person's own browser
// session; it has no ID.
const AgentSession = "session"

// AgentToken is the kind of a request made for a person's own API token; its
// ID is the token's id.
const AgentToken = "token"

// AgentJob is the kind of a request made for a job; its ID is the job's row
// id.
const AgentJob = "job"

// Agent is the coding agent a request came from. It is logged and
// otherwise ignored.
type Agent struct{ Kind, ID string }

// Request is a coding agent asking for a token for one service, built by
// authn.AgentRequest.
type Request struct {
	Person  string // the person's name, as in authz.Principal.ID
	Agent   Agent
	Service string // a name from agentTokens.services
	// TokenScope is the scope of the agent's own Tapas token (internal/auth/token). The broker
	// compares it with the service's MinScope only (Q77); above that the consumer decides per
	// operation what a scope may do (Q67).
	TokenScope token.Scope
}

// Issued is a token for one service and its exp.
type Issued struct {
	Token   string
	Expires time.Time
}

// Status is a person's agent access, as Settings and the admin's form show
// it. It never carries a token.
type Status struct {
	Active  bool      // a live token is stored for the person and is within the age limit (Q75); waiting revocations do not count (Q87, Q95)
	Since   time.Time // when it was collected; zero when not Active
	Blocked bool      // an admin revoked the person and has not allowed them again (Q46)
}

// Service is one entry of agentTokens.services.
type Service struct {
	Name, Audience, Scope string
	MinScope              token.Scope // from minTokenScope (Q77)
}

// Config is what New needs.
type Config struct {
	Services []Service
	Rows     *store.OfflineTokens
	Key      tink.AEAD
	Minter   authprovider.OfflineMinter
	MaxAge   time.Duration    // api.tokens.groupsMaxAge: how long after the provider last took it a stored token is used (Q75)
	People   People           // records what ConfirmAll hears; nil confirms no one
	Now      func() time.Time // nil means time.Now
}

// Broker hands out tokens minted from each person's stored offline token.
// A nil *Broker is the switch being off; every method is safe on it.
type Broker struct {
	services map[string]Service
	rows     *store.OfflineTokens
	vault    vault
	minter   authprovider.OfflineMinter
	maxAge   time.Duration
	people   People
	now      func() time.Time
	cache    cache
	// leaseFor is LeaseFor; a test shortens it.
	leaseFor time.Duration
	// leaseWait is LeaseWait; a test shortens it.
	leaseWait time.Duration
	// rotate is rows.Rotate; a test makes it block.
	rotate func(ctx context.Context, person, rev, sealed string) (string, error)
	// takeLease is rows.Lease; a test makes it slow.
	takeLease func(ctx context.Context, person, rev string, leaseFor time.Duration) (bool, error)
	// deleteRevoking is rows.DeleteRevoking; a test makes it fail.
	deleteRevoking func(ctx context.Context, person, id string) (bool, error)
	locks          keyedLock
}

// New makes a broker. It refuses a nil Key, Rows or Minter, and a MaxAge
// that is not positive.
func New(c Config) (*Broker, error) {
	switch {
	case c.Key == nil:
		return nil, errors.New("agenttoken: no key")
	case c.Rows == nil:
		return nil, errors.New("agenttoken: no rows")
	case c.Minter == nil:
		return nil, errors.New("agenttoken: no minter")
	case c.MaxAge <= 0:
		return nil, fmt.Errorf("agenttoken: MaxAge %v is not positive", c.MaxAge)
	}
	b := &Broker{
		services:  make(map[string]Service, len(c.Services)),
		rows:      c.Rows,
		vault:     vault{key: c.Key},
		minter:    c.Minter,
		maxAge:    c.MaxAge,
		people:    c.People,
		now:       c.Now,
		leaseFor:  LeaseFor,
		leaseWait: LeaseWait,
	}
	b.rotate = b.rows.Rotate
	b.takeLease = b.rows.Lease
	b.deleteRevoking = b.rows.DeleteRevoking
	if b.now == nil {
		b.now = time.Now
	}
	for _, s := range c.Services {
		b.services[s.Name] = s
	}
	return b, nil
}

// Enabled reports whether the switch is on.
func (b *Broker) Enabled() bool { return b != nil }

// Wanted reports whether a sign-in should collect an offline token for the
// person: false when an admin has blocked them (Q60) and on a nil broker.
func (b *Broker) Wanted(ctx context.Context, person string) (bool, error) {
	if b == nil {
		return false, nil
	}
	blocked, err := b.rows.Blocked(ctx, person)
	if err != nil {
		return false, fmt.Errorf("agenttoken: read the block: %w", err)
	}
	return !blocked, nil
}

// Keep stores the offline token a sign-in collected, sealed, replacing the
// person's live row with a new gen (Q3, Q47). The token it replaces is not
// ended at Keycloak (Q70), and waiting revocations are left as they are
// (Q95). For a person an admin blocked after the host was asked (Q46) the
// store keeps no live row and adds the token to the waiting revocations;
// Keep then sends it to the provider (sendMoved) and answers ErrBlocked
// (Q98, Q109). A nil broker is ErrOff and stores nothing.
func (b *Broker) Keep(ctx context.Context, person, offline string) error {
	if b == nil {
		return ErrOff
	}
	sealed, err := b.vault.seal(person, offline)
	if err != nil {
		return fmt.Errorf("agenttoken: %w", err)
	}
	w, err := b.rows.Put(ctx, person, sealed)
	switch {
	case errors.Is(err, store.ErrBlocked):
		b.sendMoved(ctx, w, offline)
		return ErrBlocked
	case err != nil:
		return fmt.Errorf("agenttoken: store the collected token: %w", err)
	}
	return nil
}

// Status is the person's agent access. It reads the live row and the block
// and opens nothing. A row past MaxAge is not active (Q75), and a
// revocation that waits for Keycloak is not a live row (Q87, Q95). A nil
// broker answers the zero Status.
func (b *Broker) Status(ctx context.Context, person string) (Status, error) {
	if b == nil {
		return Status{}, nil
	}
	var s Status
	blocked, err := b.rows.Blocked(ctx, person)
	if err != nil {
		return Status{}, fmt.Errorf("agenttoken: read the block: %w", err)
	}
	s.Blocked = blocked
	row, err := b.rows.Get(ctx, person)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return s, nil
	case err != nil:
		return Status{}, fmt.Errorf("agenttoken: read the stored token: %w", err)
	}
	if b.now().Sub(row.UpdatedAt) <= b.maxAge {
		s.Active, s.Since = true, row.CollectedAt
	}
	return s, nil
}

// Revoke is a person's own revoke (Q17, Q42): it moves their live row to
// the waiting revocations with an agent_access.revoke audit row (Q87, Q94),
// drops their cached tokens, so from here Token answers ErrSignInAgain, and
// sends the moved token to the provider (sendMoved). Whether the provider
// could be asked, and a store error after the move, do not change the
// answer (Q87); a store error before the move is returned. No live row is
// nil: a token an earlier revoke moved still waits. A nil broker does
// nothing.
func (b *Broker) Revoke(ctx context.Context, actor model.Actor, person string) error {
	if b == nil {
		return nil
	}
	w, err := b.rows.MarkRevoking(ctx, actor, person)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("agenttoken: mark the stored token for revocation: %w", err)
	}
	b.cache.drop(person)
	b.sendMoved(ctx, w, "")
	return nil
}

// Block is an admin's revoke (Q46): the store sets a lasting block and, in
// the same transaction, moves the person's live row to the waiting
// revocations, with an agent_access.revoke audit row whether or not there
// was one. Then as Revoke: the cache is dropped and a moved token is sent,
// and only a store error from the block itself is returned. A nil broker
// does nothing.
func (b *Broker) Block(ctx context.Context, actor model.Actor, person string) error {
	if b == nil {
		return nil
	}
	w, moved, err := b.rows.Block(ctx, actor, person)
	if err != nil {
		return fmt.Errorf("agenttoken: block the person: %w", err)
	}
	b.cache.drop(person)
	if moved {
		b.sendMoved(ctx, w, "")
	}
	return nil
}

// Unblock clears an admin's block, audited as agent_access.unblock when
// there was one (Q59); the person's next sign-in collects a token again. A
// nil broker does nothing.
func (b *Broker) Unblock(ctx context.Context, actor model.Actor, person string) error {
	if b == nil {
		return nil
	}
	if _, err := b.rows.Unblock(ctx, actor, person); err != nil {
		return fmt.Errorf("agenttoken: clear the block: %w", err)
	}
	return nil
}

// sendMoved ends a token that a revoke, a block or a blocked sign-in has
// just moved to the waiting revocations: end with offline, or endMoved
// when offline is "". It runs on a context the caller's cancel does not
// reach, within revokeSendFor, so a caller that goes away after the move
// does not leave the token for the janitor (owner, Slice 11). The move has
// already taken effect, so a store error after it is one slog.Warn
// agent_token.revoke_waits with person and err, the waiting row is left
// for the janitor, and nothing is returned.
func (b *Broker) sendMoved(ctx context.Context, w store.OfflineRevocation, offline string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeSendFor)
	defer cancel()
	var err error
	if offline == "" {
		_, err = b.endMoved(ctx, w)
	} else {
		_, err = b.end(ctx, w, offline)
	}
	if err != nil {
		slog.Warn("agent_token.revoke_waits", "person", w.Person, "err", err)
	}
}

// endMoved opens a token a revoke moved and ends it (end). A value that
// does not open is deleted without asking the provider. gone is whether
// this call deleted the waiting row.
func (b *Broker) endMoved(ctx context.Context, w store.OfflineRevocation) (gone bool, err error) {
	offline, err := b.vault.open(w.Person, w.Sealed)
	if err != nil {
		return b.forget(ctx, w)
	}
	return b.end(ctx, w, offline)
}

// end sends a waiting revocation's token to the provider (ask). A final
// answer deletes the waiting row; authprovider.ErrUnavailable, a refusal
// among them, keeps it for the janitor (Q87, Q79's rule). Only a store
// error is returned. gone is whether this call deleted the waiting row.
func (b *Broker) end(ctx context.Context, w store.OfflineRevocation, offline string) (gone bool, err error) {
	if b.ask(ctx, w.Person, offline) == answerWaits {
		return false, nil
	}
	return b.forget(ctx, w)
}

// ask sends offline to the provider (revokeOffline) and logs what is not a
// 2xx: agent_token.revoke_waits for ErrUnavailable, whose err names the
// HTTP status (Q102), and agent_token.revoke_not_sent for no revocation
// endpoint. Each is one slog.Warn with person and err.
func (b *Broker) ask(ctx context.Context, person, offline string) answer {
	a, err := revokeOffline(ctx, b.minter, offline)
	switch a {
	case answerWaits:
		slog.Warn("agent_token.revoke_waits", "person", person, "err", err)
	case answerNotSent:
		slog.Warn("agent_token.revoke_not_sent", "person", person, "err", err)
	}
	return a
}

// forget deletes a waiting revocation; not audited (Q94).
func (b *Broker) forget(ctx context.Context, w store.OfflineRevocation) (bool, error) {
	gone, err := b.deleteRevoking(ctx, w.Person, w.ID)
	if err != nil {
		return false, fmt.Errorf("agenttoken: delete a waiting revocation: %w", err)
	}
	return gone, nil
}

// answer is what the provider's answer to RevokeOffline means for the row
// whose token was sent (Q102).
type answer int

const (
	// answerRevoked is a 2xx: final, the row is deleted.
	answerRevoked answer = iota
	// answerNotSent is a provider with no revocation endpoint: final, the
	// row is deleted although the token may still be live (Q73).
	answerNotSent
	// answerWaits is authprovider.ErrUnavailable (no answer, or any answer
	// but a 2xx): the row is kept and asked about again later (Q79, Q102).
	answerWaits
)

// revokeOffline sends offline to m and says what the answer means. err is
// the provider's error, for a log line; it carries no token (the
// OfflineMinter contract).
func revokeOffline(ctx context.Context, m authprovider.OfflineMinter, offline string) (answer, error) {
	err := m.RevokeOffline(ctx, offline)
	switch {
	case err == nil:
		return answerRevoked, nil
	case errors.Is(err, authprovider.ErrUnavailable):
		return answerWaits, err
	}
	// The OfflineMinter contract's only other error is no revocation endpoint (Q102).
	return answerNotSent, err
}

// Token hands the request's agent a token for the named service only (its
// aud is exactly the service's audience) and for the request's person,
// with its exp. Each token handed out, cache hits included, is one
// agent_token.issued line.
func (b *Broker) Token(ctx context.Context, r Request) (Issued, error) {
	if b == nil {
		return Issued{}, ErrOff
	}
	svc, ok := b.services[r.Service]
	if !ok {
		return Issued{}, ErrServiceNotListed
	}
	if !r.TokenScope.AtLeast(svc.MinScope) {
		return Issued{}, ErrScopeTooLow
	}
	iss, hit, err := b.token(ctx, r.Person, svc)
	if err != nil {
		return Issued{}, err
	}
	slog.Info("agent_token.issued", "person", r.Person, "agent_kind", r.Agent.Kind, "agent_id", r.Agent.ID,
		"service", svc.Name, "cached", hit)
	return iss, nil
}

// token answers from the cache, or mints under the person's lock. hit is
// whether the token came from the cache.
func (b *Broker) token(ctx context.Context, person string, svc Service) (iss Issued, hit bool, err error) {
	row, _, err := b.read(ctx, person)
	if err != nil {
		return Issued{}, false, err
	}
	if iss, ok := b.cache.get(person, svc.Name, row.Gen, b.now()); ok {
		return iss, true, nil
	}
	unlock := b.locks.lock(person)
	defer unlock()
	return b.mint(ctx, person, svc, 1)
}

// read is the person's live row and its token, opened. No row, a row past
// MaxAge (left for the janitor, Q75) and a row that does not open (deleted)
// are ErrSignInAgain, with the person's cache entries dropped.
func (b *Broker) read(ctx context.Context, person string) (store.OfflineToken, string, error) {
	row, err := b.rows.Get(ctx, person)
	if errors.Is(err, store.ErrNotFound) {
		b.cache.drop(person)
		return store.OfflineToken{}, "", ErrSignInAgain
	}
	if err != nil {
		return store.OfflineToken{}, "", fmt.Errorf("agenttoken: read the stored token: %w", err)
	}
	if b.now().Sub(row.UpdatedAt) > b.maxAge {
		b.cache.drop(person)
		return store.OfflineToken{}, "", ErrSignInAgain
	}
	offline, err := b.vault.open(person, row.Sealed)
	if err != nil {
		if _, err := b.rows.DeleteRev(ctx, person, row.Rev); err != nil {
			return store.OfflineToken{}, "", fmt.Errorf("agenttoken: delete a stored token that does not open: %w", err)
		}
		b.cache.drop(person)
		return store.OfflineToken{}, "", ErrSignInAgain
	}
	return row, offline, nil
}

// mint runs under the person's lock: it reads the row again, answers from
// the cache when one that waited finds what the first one stored, takes the
// refresh lease and asks the provider. restarts is how many more times the
// call may start over with the row as it is now.
func (b *Broker) mint(ctx context.Context, person string, svc Service, restarts int) (Issued, bool, error) {
	row, offline, err := b.read(ctx, person)
	if err != nil {
		return Issued{}, false, err
	}
	if iss, ok := b.cache.get(person, svc.Name, row.Gen, b.now()); ok {
		return iss, true, nil
	}
	again := func() (Issued, bool, error) {
		if restarts == 0 {
			return Issued{}, false, ErrUnavailable
		}
		return b.mint(ctx, person, svc, restarts-1)
	}
	changed, leased, err := b.lease(ctx, row)
	if err != nil {
		return Issued{}, false, err
	}
	if changed {
		return again()
	}

	// Mint's deadline and the writes' below count from the same instant,
	// the start of the Lease call that took the lease, so a slow lease
	// commit does not let the lease pass while Mint still runs.
	mctx, cancel := context.WithDeadline(ctx, leased.Add(MintDeadline))
	m, merr := b.minter.Mint(mctx, offline, svc.Audience, svc.Scope)
	cancel()

	// The provider may have rotated the token: keep it even when the
	// caller has gone, or the stored one may be dead. The writes end when
	// the lease could pass: the database set refreshing_until no earlier
	// than leased plus leaseFor, so another replica cannot be let in while
	// these still run, and a hung write does not hold the person's lock
	// longer than the lease would keep other replicas out.
	wctx, wcancel := context.WithDeadline(context.WithoutCancel(ctx), leased.Add(b.leaseFor))
	defer wcancel()
	rotated, conflict := false, false
	if m.Offline != "" && m.Offline != offline {
		sealed, err := b.vault.seal(person, m.Offline)
		if err != nil {
			return Issued{}, false, err
		}
		_, err = b.rotate(wctx, person, row.Rev, sealed)
		switch {
		case err == nil:
			rotated = true
		case errors.Is(err, store.ErrNotFound):
			// Revoked, blocked, removed or deleted by another replica's
			// DeleteRev while this ran (Q48, Q74). One revocation ends
			// more than the token sent (Slice 1's C6), so the rotated
			// token is neither kept for revocation nor sent (Q90, Q103).
			b.cache.drop(person)
			return Issued{}, false, ErrSignInAgain
		case errors.Is(err, store.ErrConflict):
			conflict = true // another writer was first, and its value stays (Q61)
		default:
			return Issued{}, false, fmt.Errorf("agenttoken: keep the rotated token: %w", err)
		}
	}
	if !rotated {
		if err := b.rows.Release(wctx, person, row.Rev); err != nil {
			return Issued{}, false, fmt.Errorf("agenttoken: release the refresh lease: %w", err)
		}
	}

	switch {
	case errors.Is(merr, authprovider.ErrRevoked):
		return b.refused(ctx, person, row, again)
	case merr != nil && ctx.Err() != nil:
		// The caller went away, not the provider (owner, checkpoint C4).
		return Issued{}, false, ctx.Err()
	case merr != nil:
		slog.Error("agent_token.mint_failed", "service", svc.Name, "reason", mintFailure(merr))
		return Issued{}, false, ErrUnavailable
	}

	if !rotated {
		cur, err := b.rows.Get(ctx, person)
		switch {
		case errors.Is(err, store.ErrNotFound):
			// A revoke sends the token it moved (Q87); nothing rotated here.
			b.cache.drop(person)
			return Issued{}, false, ErrSignInAgain
		case err != nil:
			return Issued{}, false, fmt.Errorf("agenttoken: read the stored token: %w", err)
		case cur.Gen != row.Gen:
			// Revoked and signed in again while this ran (Q61).
			return again()
		}
	}

	if len(m.Audience) != 1 || m.Audience[0] != svc.Audience {
		slog.Error("agent_token.audience_mismatch", "service", svc.Name)
		return Issued{}, false, ErrUnavailable
	}
	iss := Issued{Token: m.Token, Expires: m.Expires}
	if !conflict {
		b.cache.put(person, svc.Name, row.Gen, iss, b.now())
	}
	return iss, false, nil
}

// lease takes the row's refresh lease (Q89). When another holds it, it
// re-reads every LeaseRecheck for up to LeaseWait: changed is true when the
// row has another rev or is gone, and the wait ending is ErrUnavailable.
// The database judges the lease by its own clock (Q105). leased is when the
// Lease call that took it started, on this replica's monotonic clock: the
// lease lasts at least leaseFor from then.
func (b *Broker) lease(ctx context.Context, row store.OfflineToken) (changed bool, leased time.Time, err error) {
	leased = time.Now()
	ok, err := b.takeLease(ctx, row.Person, row.Rev, b.leaseFor)
	if err != nil {
		return false, leased, fmt.Errorf("agenttoken: take the refresh lease: %w", err)
	}
	if ok {
		return false, leased, nil
	}
	tick := time.NewTicker(LeaseRecheck)
	defer tick.Stop()
	wait := time.NewTimer(b.leaseWait)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, leased, ctx.Err()
		case <-wait.C:
			return false, leased, ErrUnavailable
		case <-tick.C:
		}
		cur, err := b.rows.Get(ctx, row.Person)
		if errors.Is(err, store.ErrNotFound) || err == nil && cur.Rev != row.Rev {
			return true, leased, nil
		}
		if err != nil {
			return false, leased, fmt.Errorf("agenttoken: read the stored token: %w", err)
		}
		leased = time.Now()
		ok, err := b.takeLease(ctx, row.Person, row.Rev, b.leaseFor)
		if err != nil {
			return false, leased, fmt.Errorf("agenttoken: take the refresh lease: %w", err)
		}
		if ok {
			return false, leased, nil
		}
	}
}

// refused handles the provider refusing the stored token (invalid_grant):
// it reads the row once more and deletes it only when it is the one that
// was refused. Another rev mints once more with the new token; no row is a
// revoke that moved it (Q87, Q95).
func (b *Broker) refused(ctx context.Context, person string, row store.OfflineToken, again func() (Issued, bool, error)) (Issued, bool, error) {
	cur, _, err := b.read(ctx, person)
	if err != nil {
		return Issued{}, false, err
	}
	if cur.Rev != row.Rev {
		return again()
	}
	if _, err := b.rows.DeleteRev(ctx, person, row.Rev); err != nil {
		return Issued{}, false, fmt.Errorf("agenttoken: delete a refused token: %w", err)
	}
	b.cache.drop(person)
	return Issued{}, false, ErrSignInAgain
}

// mintFailure is agent_token.mint_failed's reason for a Mint error (Q51).
func mintFailure(err error) string {
	switch {
	case errors.Is(err, authprovider.ErrExchangeRefused):
		return "exchange_refused"
	case errors.Is(err, authprovider.ErrUnverifiable):
		return "unverifiable"
	}
	return "unavailable"
}
