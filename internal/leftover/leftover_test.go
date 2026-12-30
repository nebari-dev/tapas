package leftover

import (
	"math"
	"testing"
)

func TestOnlyWhatHasAMarkOfNoneUnderWayIsEnded(t *testing.T) {
	t.Parallel()
	own := limits{math.MaxUint64, 819_200}
	for _, c := range []struct {
		what  string
		l     limits
		ended bool
	}{
		{"the platform's own", own, false},
		{"one of an answer under way", limits{7, pair - 7}, false},
		{"one of an answer that ended", limits{6, pair - 6}, true},
		{"one that lowered its mark to a live one", limits{7, pair - 8}, true},
		{"one that lowered both", limits{7, 7}, true},
	} {
		if got := c.l.ended(own, []int{7, 9}); got != c.ended {
			t.Errorf("%s: ended %v", c.what, got)
		}
	}
}
