package store_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// refusal is the i-th refusal of a run and attempt, i seconds after t0.
func refusal(job, run, attempt string, i int) model.RunRefusal {
	return model.RunRefusal{
		JobID: job, RunID: run, Attempt: attempt, At: t0.Add(time.Duration(i) * time.Second),
		Reason: "not_on_list", Tool: fmt.Sprintf("tool_%d", i), Message: fmt.Sprintf("refused %d", i),
	}
}

func refusals(job, run, attempt string, from, to int) []model.RunRefusal {
	var out []model.RunRefusal
	for i := from; i < to; i++ {
		out = append(out, refusal(job, run, attempt, i))
	}
	return out
}

func sameRefusals(got, want []model.RunRefusal) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.JobID != w.JobID || g.RunID != w.RunID || g.Attempt != w.Attempt || !g.At.Equal(w.At) ||
			g.Reason != w.Reason || g.Tool != w.Tool || g.Message != w.Message {
			return false
		}
	}
	return true
}

func TestRunRefusalsAreKeptPerRunAndAttempt(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		write []model.RunRefusal
		run   string
		att   string
		want  []model.RunRefusal
	}{
		{
			name: "no refusals reads as none",
			run:  "r1", att: "1",
		},
		{
			name: "refusals are read oldest first",
			write: []model.RunRefusal{
				refusal("j1", "r1", "1", 2), refusal("j1", "r1", "1", 0), refusal("j1", "r1", "1", 1),
			},
			run: "r1", att: "1",
			want: refusals("j1", "r1", "1", 0, 3),
		},
		{
			name: "another attempt's and another run's refusals are not returned",
			write: []model.RunRefusal{
				refusal("j1", "r1", "1", 0), refusal("j1", "r1", "2", 1), refusal("j1", "r2", "1", 2),
			},
			run: "r1", att: "2",
			want: []model.RunRefusal{refusal("j1", "r1", "2", 1)},
		},
		{
			name:  "the 21st refusal of one run and attempt is not stored",
			write: refusals("j1", "r1", "1", 0, 21),
			run:   "r1", att: "1",
			want: refusals("j1", "r1", "1", 0, 20),
		},
		{
			name:  "the cap counts each attempt on its own",
			write: append(refusals("j1", "r1", "1", 0, 21), refusal("j1", "r1", "2", 30)),
			run:   "r1", att: "2",
			want: []model.RunRefusal{refusal("j1", "r1", "2", 30)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			before := auditCount(t, s)
			for _, r := range tc.write {
				if err := s.Jobs().RefuseRun(ctx, r); err != nil {
					t.Fatalf("RefuseRun(%+v) = %v", r, err)
				}
			}
			got, err := s.Jobs().RunRefusals(ctx, tc.run, tc.att)
			if err != nil {
				t.Fatal(err)
			}
			if !sameRefusals(got, tc.want) {
				t.Fatalf("RunRefusals(%s, %s) =\n%+v\nwant\n%+v", tc.run, tc.att, got, tc.want)
			}
			if n := auditCount(t, s); n != before {
				t.Fatalf("audit rows %d -> %d: refusals are not audited", before, n)
			}
		})
	}
}

// Refusals written at once by several gateway replicas still stop at 20 for
// one run and attempt, and each attempt of a run keeps its own 20.
func TestRefuseRunKeepsTwentyWhenWrittenAtOnce(t *testing.T) {
	// Not parallel: its ~30 connections per row would exhaust Postgres's client limit beside parallel tests.
	cases := []struct {
		name     string
		attempts []string
	}{
		{name: "one attempt", attempts: []string{"1"}},
		{name: "two attempts of one run keep 20 each", attempts: []string{"1", "2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := storetest.New(t)
			const perAttempt = 30
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make(chan error, perAttempt*len(tc.attempts))
			for _, attempt := range tc.attempts {
				for i := range perAttempt {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						errs <- s.Jobs().RefuseRun(ctx, refusal("j1", "r1", attempt, i))
					}()
				}
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatalf("RefuseRun = %v", err)
				}
			}
			for _, attempt := range tc.attempts {
				got, err := s.Jobs().RunRefusals(ctx, "r1", attempt)
				if err != nil || len(got) != 20 {
					t.Fatalf("attempt %s: RunRefusals = %d rows, %v; want 20", attempt, len(got), err)
				}
			}
		})
	}
}

// The three tables' rows go with their run: PruneRuns takes the pruned runs'
// rows, Purge the purged job's, and every other run's rows stay.
func TestRunConnectorRowsGoWithTheirRun(t *testing.T) {
	t.Parallel()
	finished := func(t *testing.T, s *store.Store, job string, at time.Time) model.Run {
		t.Helper()
		r, err := s.Jobs().RecordRun(ctx, model.Run{JobID: job, Trigger: "schedule", Outcome: model.RunOutcomeSucceeded,
			StartTime: at, FinishTime: at.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	cases := []struct {
		name string
		// setup makes the runs, returning the runs that will go and the runs
		// that stay.
		setup func(t *testing.T, s *store.Store) (gone, kept []model.Run)
		// remove removes the gone runs.
		remove func(t *testing.T, s *store.Store, gone []model.Run)
	}{
		{
			name: "PruneRuns",
			setup: func(t *testing.T, s *store.Store) ([]model.Run, []model.Run) {
				j := createJob(t, s, "alice", "nightly")
				other := createJob(t, s, "alice", "other")
				old := finished(t, s, j.ID, t0)
				newer := finished(t, s, j.ID, t0.Add(time.Hour))
				otherRun := finished(t, s, other.ID, t0)
				return []model.Run{old}, []model.Run{newer, otherRun}
			},
			remove: func(t *testing.T, s *store.Store, gone []model.Run) {
				if n, err := s.Jobs().PruneRuns(ctx, model.Actor{System: model.SystemController}, gone[0].JobID, 1, nil); err != nil || n != 1 {
					t.Fatalf("PruneRuns = %d, %v", n, err)
				}
			},
		},
		{
			name: "Purge",
			setup: func(t *testing.T, s *store.Store) ([]model.Run, []model.Run) {
				j := createJob(t, s, "alice", "nightly")
				other := createJob(t, s, "alice", "other")
				run := finished(t, s, j.ID, t0)
				otherRun := finished(t, s, other.ID, t0)
				return []model.Run{run}, []model.Run{otherRun}
			},
			remove: func(t *testing.T, s *store.Store, gone []model.Run) {
				if err := s.Jobs().MarkDeleted(ctx, alice, gone[0].JobID); err != nil {
					t.Fatal(err)
				}
				if err := s.Jobs().Purge(ctx, alice, gone[0].JobID); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			gone, kept := tc.setup(t, s)
			for _, r := range append(append([]model.Run(nil), gone...), kept...) {
				if err := s.Jobs().RefuseRun(ctx, refusal(r.JobID, r.ID, "1", 0)); err != nil {
					t.Fatal(err)
				}
				if ok, err := s.Jobs().AddRunCall(ctx, r.JobID, r.ID, "send", 0); err != nil || !ok {
					t.Fatalf("AddRunCall = %v, %v", ok, err)
				}
				if err := s.Jobs().LogRunCall(ctx, model.RunCallEntry{JobID: r.JobID, RunID: r.ID, Attempt: "1", At: t0, Tool: "send", Outcome: "ok", Allowed: true}); err != nil {
					t.Fatal(err)
				}
			}
			tc.remove(t, s, gone)
			check := func(runs []model.Run, wantRows int) {
				t.Helper()
				for _, r := range runs {
					got, err := s.Jobs().RunRefusals(ctx, r.ID, "1")
					if err != nil || len(got) != wantRows {
						t.Fatalf("run %s: RunRefusals = %d rows, %v; want %d", r.ID, len(got), err, wantRows)
					}
					calls, err := s.Jobs().RunCalls(ctx, r.ID, "send")
					if err != nil || calls != wantRows {
						t.Fatalf("run %s: RunCalls = %d, %v; want %d", r.ID, calls, err, wantRows)
					}
					logged, err := s.Jobs().RunCallLog(ctx, r.ID)
					if err != nil || len(logged) != wantRows {
						t.Fatalf("run %s: RunCallLog = %d rows, %v; want %d", r.ID, len(logged), err, wantRows)
					}
				}
			}
			check(gone, 0)
			check(kept, 1)
		})
	}
}
