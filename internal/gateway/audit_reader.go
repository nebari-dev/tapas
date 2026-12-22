package gateway

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/gateway/authn"
)

// auditReader is audit.Platform: it reads the audit store through the audit
// route with the caller's own token from the broker, so the route decides
// what they may read. Loki has no HTTP tracing: a span would carry its
// address, which holds the values of the filters.
type auditReader struct {
	Tokens  serviceTokens
	Service string // audit.read.service
	Loki    *lokiread.Client
	Now     func() time.Time

	checks singleflight.Group // the checks that run now, by person

	mu   sync.Mutex
	kept map[string]admission // by person
}

// newAuditReader is nil, not a typed nil, with no audit.read.url.
func newAuditReader(cfg Config, now func() time.Time) audit.Platform {
	if cfg.AuditRead == nil {
		return nil
	}
	return &auditReader{Tokens: cfg.AgentTokens, Service: cfg.AuditService, Loki: cfg.AuditRead, Now: now}
}

const (
	// admissionTTL is how long a replica keeps the route's answer about a
	// person.
	admissionTTL = 5 * time.Minute
	// maxAdmissions is how many people's answers a replica keeps.
	maxAdmissions = 1000
	// admissionTimeout is when a check's context ends. It leaves a mint its
	// whole deadline, since the provider may be rotating the stored token,
	// and then the route some time: less than the 10 seconds when the broker
	// first waited for another replica's mint. The check itself can end
	// later: the broker's wait for another mint for the person on this
	// replica does not look at the context.
	admissionTimeout = agenttoken.MintDeadline + 10*time.Second
)

// admission is the route's answer about one person.
type admission struct {
	admitted bool
	at       time.Time // when it was asked
}

// Admitted is audit.Platform. It answers from this replica's cache while the
// answer about the person is under admissionTTL old. Callers for one person
// at one time share a check, which belongs to none of them: it goes on when
// they leave, and each stops waiting when its own ctx ends.
func (r *auditReader) Admitted(ctx context.Context) (bool, error) {
	// First, so that no API token gets a session's answer.
	req, err := authn.AuditRequest(ctx, r.Service)
	if err != nil {
		return false, fmt.Errorf("audit access: %w", err)
	}
	if e, ok := r.answer(req.Person); ok {
		return e.admitted, nil
	}
	done := r.checks.DoChan(req.Person, func() (any, error) {
		// A check that ended since the look above has left its answer.
		if e, ok := r.answer(req.Person); ok {
			return e.admitted, nil
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), admissionTimeout)
		defer cancel()
		return r.check(ctx, req)
	})
	select {
	case res := <-done:
		if res.Err != nil {
			return false, fmt.Errorf("audit access: %w", res.Err)
		}
		return res.Val.(bool), nil
	case <-ctx.Done():
		return false, fmt.Errorf("audit access: %w", ctx.Err())
	}
}

// check asks the route whether it admits req's person, and keeps an answer.
func (r *auditReader) check(ctx context.Context, req agenttoken.Request) (bool, error) {
	at := r.Now()
	bearer, err := r.token(ctx, req)
	if err != nil {
		return false, err
	}
	admitted, err := r.Loki.Admitted(ctx, bearer)
	if err != nil {
		return false, err
	}
	r.keep(req.Person, admission{admitted: admitted, at: at})
	return admitted, nil
}

// answer is the route's answer about person, false with none that is under
// admissionTTL old.
func (r *auditReader) answer(person string) (admission, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.kept[person]
	return e, ok && r.Now().Sub(e.at) < admissionTTL
}

// keep keeps e for person. It drops the expired answers, and the oldest one
// when there is no place left.
func (r *auditReader) keep(person string, e admission) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kept == nil {
		r.kept = map[string]admission{}
	}
	delete(r.kept, person)
	oldest := ""
	for p, old := range r.kept {
		if e.at.Sub(old.at) >= admissionTTL {
			delete(r.kept, p)
		} else if oldest == "" || old.at.Before(r.kept[oldest].at) {
			oldest = p
		}
	}
	if len(r.kept) >= maxAdmissions {
		delete(r.kept, oldest)
	}
	r.kept[person] = e
}

// Events is audit.Platform. It never uses what Admitted keeps: the route
// decides about every read.
func (r *auditReader) Events(ctx context.Context, q lokiread.Query) (lokiread.Page, error) {
	req, err := authn.AuditRequest(ctx, r.Service)
	if err != nil {
		return lokiread.Page{}, fmt.Errorf("audit read: %w", err)
	}
	bearer, err := r.token(ctx, req)
	if err != nil {
		return lokiread.Page{}, fmt.Errorf("audit read: %w", err)
	}
	page, err := r.Loki.Events(ctx, bearer, q)
	if err != nil {
		return lokiread.Page{}, fmt.Errorf("audit read: %w", err)
	}
	return page, nil
}

// token is the token of req's person for the route, from the broker.
func (r *auditReader) token(ctx context.Context, req agenttoken.Request) (string, error) {
	issued, err := r.Tokens.Token(ctx, req)
	if err != nil {
		return "", err
	}
	if issued.Token == "" {
		return "", fmt.Errorf("the broker issued an empty token: %w", agenttoken.ErrUnavailable)
	}
	return issued.Token, nil
}
