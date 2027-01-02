package connectors_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
)

// A plan stored before sizes and namespaces were pinned still applies; one
// that has them holds the job to both.
func TestAPinStoredBeforeAFieldWasPinnedStillHolds(t *testing.T) {
	t.Parallel()
	now := connectors.JobPin{ID: "j-1", Version: 2, Size: "Small", Namespace: "team-a"}
	if !(connectors.JobPin{ID: "j-1", Version: 2}).Equal(now) {
		t.Error("a pin without them is refused")
	}
	for name, pin := range map[string]connectors.JobPin{
		"size":      {ID: "j-1", Version: 2, Size: "Large", Namespace: "team-a"},
		"namespace": {ID: "j-1", Version: 2, Size: "Small", Namespace: "team-b"},
	} {
		if pin.Equal(now) {
			t.Errorf("another %s is taken", name)
		}
	}
}
