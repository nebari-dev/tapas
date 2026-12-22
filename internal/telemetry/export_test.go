package telemetry

import "net/http"

// AuditSenderClient is the sender's own HTTP client, for the tests to
// check its settings and give it a transport of theirs.
func AuditSenderClient(s *AuditSender) *http.Client { return s.client }
