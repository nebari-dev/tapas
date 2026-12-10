package personmodels

// Wait blocks until every background refresh started so far has finished.
func (s *Source) Wait() { s.bg.Wait() }
