package modelerr_test

import (
	"fmt"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/modelerr"
)

// piText is the error text pi 1.4.0 records on the failed assistant message
// for an HTTP error from an OpenAI-compatible server: the openai SDK keeps
// the body's error object, and pi-ai's formatProviderError writes
// "<status>: <that object as JSON>".
func piText(status int, body []byte) string {
	return fmt.Sprintf("%d: %s", status, body)
}

func TestTheGatewaysRefusalsReadBackAsTheirKind(t *testing.T) {
	cases := []struct {
		name string
		text string
		want modelerr.Kind
	}{
		{"token cap", piText(modelerr.TokenCapStatus, modelerr.TokenCapBody("This run used its 1000 tokens.")), modelerr.TokenCap},
		{"no model", piText(modelerr.UnavailableStatus, modelerr.UnavailableBody("No model is set up.")), modelerr.Unavailable},
		{"any 503", "503 status code (no body)", modelerr.Unavailable},
		{"pi has no model", "No models available. Check your installation or add models to models.json.", modelerr.Unavailable},
		{"other error", `400: {"message":"bad request","type":"invalid_request_error"}`, modelerr.Other},
		{"a number that is not the status", "request 15030 failed: connection refused", modelerr.Other},
	}
	for _, c := range cases {
		if got := modelerr.Classify(c.text); got != c.want {
			t.Errorf("%s: Classify(%q) = %v, want %v", c.name, c.text, got, c.want)
		}
	}
}

// The token cap's body names insufficient_quota, which pi 1.4.0 treats as an
// error it must not retry (pi-ai utils/retry.js), so a capped run stops at
// the first refusal instead of asking again.
func TestTheTokenCapBodyIsOneThatPiDoesNotRetry(t *testing.T) {
	want := `{"error":{"message":"Used up.","type":"insufficient_quota","code":"tapas_token_cap_reached"}}`
	if got := string(modelerr.TokenCapBody("Used up.")); got != want {
		t.Errorf("TokenCapBody = %s, want %s", got, want)
	}
}
