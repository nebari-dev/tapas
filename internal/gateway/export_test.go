package gateway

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
