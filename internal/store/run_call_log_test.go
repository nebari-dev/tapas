package store_test

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// logged is the i-th call of run r1, i seconds after t0.
func logged(run string, i int) model.RunCallEntry {
	return model.RunCallEntry{
		JobID: "j1", RunID: run, Attempt: "a1", At: t0.Add(time.Duration(i) * time.Second),
		Tool: fmt.Sprintf("github__tool_%d", i), Outcome: "ok", Allowed: true,
		Asked: []model.Asked{{Name: "owner", Value: "example-org"}},
	}
}

func TestRunCallLogKeepsARunsCallsOldestFirstUpToItsCap(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	before := auditCount(t, s)
	sent := model.RunCallEntry{
		JobID: "j1", RunID: "r1", Attempt: "a1", At: t0.Add(5 * time.Second), Tool: "google-gmail__send_message",
		Outcome: "denied_policy", Message: "Mail goes only to the job's owner.",
		Asked: []model.Asked{{Name: "to", Value: "bob@example.com"}, {Name: "subject", Value: "Morning PR summary"}},
	}
	for _, c := range []model.RunCallEntry{sent, logged("r1", 1), logged("r2", 2), logged("r1", 0)} {
		if err := s.Jobs().LogRunCall(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Jobs().RunCallLog(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.RunCallEntry{logged("r1", 0), logged("r1", 1), sent}
	if len(got) != len(want) {
		t.Fatalf("got %d calls, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		g := got[i]
		g.At = g.At.UTC()
		if !reflect.DeepEqual(g, want[i]) {
			t.Errorf("call %d =\n%+v\nwant\n%+v", i, g, want[i])
		}
	}
	if n := auditCount(t, s); n != before {
		t.Errorf("audit rows %d -> %d: the call log is not audited (each call has its connector.call row)", before, n)
	}

	for i := 3; i < 3+model.MaxRunCallEntries; i++ {
		if err := s.Jobs().LogRunCall(ctx, logged("r1", i)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Jobs().RunCallLog(ctx, "r1"); len(got) != model.MaxRunCallEntries {
		t.Errorf("a run keeps %d calls, want the first %d", len(got), model.MaxRunCallEntries)
	}
}
