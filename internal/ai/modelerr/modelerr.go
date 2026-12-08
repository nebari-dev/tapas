// Package modelerr is the contract between the gateway, which refuses a
// job's model call, and a job's headless agent run, which reads the refusal
// back from the error text pi records (docs/architecture/contracts.md,
// "Agent run model errors").
//
// The gateway answers a refused call in the OpenAI error shape, with the
// bodies below. pi 1.4.0 keeps the body's error object in the failed
// assistant message's errorMessage ("<status>: <the object as JSON>"), so
// the code is in the text the run classifies.
package modelerr

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

const (
	// TokenCapStatus and TokenCapCode answer a call from a run that has
	// used its token cap (agent.maxTokens).
	TokenCapStatus = http.StatusTooManyRequests
	TokenCapCode   = "tapas_token_cap_reached"
	// TokenCapType is OpenAI's quota error type, which pi 1.4.0 does not
	// retry (pi-ai utils/retry.js), so the run stops at the first refusal.
	TokenCapType = "insufficient_quota"

	// UnavailableStatus and UnavailableCode answer a call when the platform
	// has no model for coding agents. pi retries a 503 a few times first.
	UnavailableStatus = http.StatusServiceUnavailable
	UnavailableCode   = "tapas_model_unavailable"
	UnavailableType   = "service_unavailable"
)

// TokenCapBody is the body of the token cap refusal, message its text.
func TokenCapBody(message string) []byte { return body(message, TokenCapType, TokenCapCode) }

// UnavailableBody is the body of the no-model refusal, message its text.
func UnavailableBody(message string) []byte {
	return body(message, UnavailableType, UnavailableCode)
}

func body(message, typ, code string) []byte {
	b, _ := json.Marshal(map[string]any{"error": struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	}{message, typ, code}})
	return b
}

// Kind is what a model error means for the run.
type Kind int

const (
	Other Kind = iota
	TokenCap
	Unavailable
)

func (k Kind) String() string {
	return [...]string{"Other", "TokenCap", "Unavailable"}[k]
}

// status503 is a 503 at the start of the text, as pi writes a status.
var status503 = regexp.MustCompile(`^503(?:[^0-9]|$)`)

// Classify reads pi's error text: the gateway's codes, any 503, and pi's
// own "No model" errors (no model configured at all).
func Classify(text string) Kind {
	switch {
	case strings.Contains(text, TokenCapCode):
		return TokenCap
	case strings.Contains(text, UnavailableCode), status503.MatchString(text),
		strings.HasPrefix(text, "No model"):
		return Unavailable
	}
	return Other
}
