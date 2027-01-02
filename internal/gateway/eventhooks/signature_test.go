package eventhooks

import (
	"strings"
	"testing"
)

// The example the Standard Webhooks project publishes for its own
// libraries (TestWebhookSign in its Go library).
const (
	exampleSecret    = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	exampleID        = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	exampleTime      = "1614265330"
	exampleBody      = `{"test": 2432232314}`
	exampleSignature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
)

// The signature header is a list: one right v1 entry is enough, whatever
// stands beside it, and nothing else passes.
func TestSignaturesAreStandardWebhooks(t *testing.T) {
	t.Parallel()
	wrong := "v1,Ceo5qEr07ixe2NLpvHk3FH9bwy/WavXrAFQ/9tdO6mc="
	for name, tc := range map[string]struct {
		header string
		want   bool
	}{
		"the published example":         {exampleSignature, true},
		"among others":                  {wrong + " v2a,kG9XaxZjAEpKB8KeQQb5G1Xp73YH5Rf5== " + exampleSignature, true},
		"after malformed entries":       {"v1 ,,, v1,not,base64  " + exampleSignature, true},
		"another signature":             {wrong, false},
		"the right one as another kind": {strings.Replace(exampleSignature, "v1,", "v2,", 1), false},
		"with text after it":            {exampleSignature + ",extra", false},
		"an empty one":                  {"v1,", false},
		"none":                          {"", false},
	} {
		if got := signedWith(exampleSecret, tc.header, exampleID, exampleTime, []byte(exampleBody)); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if signedWith("whsec_not base64", exampleSignature, exampleID, exampleTime, []byte(exampleBody)) {
		t.Error("a secret that is no base64 signs")
	}
}
