package gateway_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// With connectors off, Home is told there is no calendar to read, not an
// error.
func TestCalendarEventsWithConnectorsOff(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	w := f.Do(http.MethodGet, "/api/calendar/events?from=2026-12-14T00:00:00Z&to=2026-12-15T00:00:00Z", "", f.LoginAlice())
	var a struct {
		State  string            `json:"state"`
		Events []json.RawMessage `json:"events"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &a) != nil || a.State != "off" || a.Events == nil || len(a.Events) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
