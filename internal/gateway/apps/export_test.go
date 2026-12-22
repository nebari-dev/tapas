package apps

import (
	"testing"
	"time"
)

// SetHomeWait shortens how long making an app editable waits for its
// owner's home, for the test's duration. Only for tests that are not
// parallel: it is the package's.
func SetHomeWait(t *testing.T, d time.Duration) {
	old := homeWait
	homeWait = d
	t.Cleanup(func() { homeWait = old })
}
