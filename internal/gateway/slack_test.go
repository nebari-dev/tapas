package gateway_test

import (
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// Off by default, the Slack events endpoint is not there, signed or not.
func TestSlackEventsAreOffByDefault(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	if w := f.Do("POST", "/slack/events", `{"type":"url_verification","challenge":"c"}`, nil); w.Code != http.StatusNotFound {
		t.Fatalf("POST /slack/events: %d %s", w.Code, w.Body)
	}
}
