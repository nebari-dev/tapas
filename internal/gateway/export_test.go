package gateway

import (
	"time"

	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/gateway/audit"
)

// ModelCredentials is modelCredentials, for the gateway's external tests.
type ModelCredentials = modelCredentials

// ErrNotRequestsPerson is errNotRequestsPerson, for the external tests.
var ErrNotRequestsPerson = errNotRequestsPerson

// RefreshingKeeper is refreshingKeeper, for the external tests.
type RefreshingKeeper = refreshingKeeper

// Wait waits for the model list refreshes k started.
func (k *refreshingKeeper) Wait() { k.bg.Wait() }

// WaitSignInRefreshes waits for the model list refreshes sign-ins started,
// and reports whether sign-ins start any (person mode).
func (s *Server) WaitSignInRefreshes() bool {
	if s.refreshes == nil {
		return false
	}
	s.refreshes.Wait()
	return true
}

// NewAuditReader is auditReader over tokens and loki, for the external tests.
func NewAuditReader(tokens serviceTokens, service string, loki *lokiread.Client) audit.Platform {
	return NewAuditReaderAt(tokens, service, loki, time.Now)
}

// NewAuditReaderAt is NewAuditReader with the clock now.
func NewAuditReaderAt(tokens serviceTokens, service string, loki *lokiread.Client, now func() time.Time) audit.Platform {
	return &auditReader{Tokens: tokens, Service: service, Loki: loki, Now: now}
}

// AdmissionTimeout is admissionTimeout, for the external tests.
const AdmissionTimeout = admissionTimeout
