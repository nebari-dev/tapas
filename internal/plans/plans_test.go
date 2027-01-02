package plans_test

import (
	"context"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// A connector call's changes are read from the arguments that applying it
// sends, whatever was stored beside them: one stored before they were laid
// out holds JSON there.
func TestACallsChangesAreTheArgumentsItSends(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := &plans.Service{DB: storetest.New(t)}
	made, err := s.Create(ctx, "alice", "mcp:pi", plans.Requester{}, actions.Planned{
		Proposal: actions.Proposal{Action: actions.ConnectorCall, Target: "mail__send", Owner: "alice",
			Params: map[string]string{actions.ArgumentsParam: `{"to":["bob@example.com"]}`}},
		Changes: []actions.Change{{Field: "to", To: `["alice@example.com"]`}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []actions.Change{{Field: "to › #1", To: "bob@example.com"}}
	got, err := s.Get(ctx, "alice", made.ID)
	if err != nil || !slices.Equal(got.Planned.Changes, want) {
		t.Errorf("read %+v, %v", got.Planned.Changes, err)
	}
	waiting, err := s.Pending(ctx, "alice")
	if err != nil || len(waiting) != 1 || !slices.Equal(waiting[0].Planned.Changes, want) {
		t.Errorf("listed %+v, %v", waiting, err)
	}
}
