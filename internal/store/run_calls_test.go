package store_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/store/storetest"
)

func TestAddRunCallCountsOnlyFromTheCountItRead(t *testing.T) {
	t.Parallel()
	type add struct {
		run, tool string
		was       int
		wantOK    bool
	}
	cases := []struct {
		name string
		adds []add
		// want is each (run, tool)'s count afterwards.
		want map[[2]string]int
	}{
		{
			name: "no calls reads as 0",
			want: map[[2]string]int{{"r1", "send"}: 0},
		},
		{
			name: "from 0",
			adds: []add{{"r1", "send", 0, true}},
			want: map[[2]string]int{{"r1", "send"}: 1},
		},
		{
			name: "from N",
			adds: []add{{"r1", "send", 0, true}, {"r1", "send", 1, true}, {"r1", "send", 2, true}},
			want: map[[2]string]int{{"r1", "send"}: 3},
		},
		{
			name: "a stale count adds nothing",
			adds: []add{{"r1", "send", 0, true}, {"r1", "send", 1, true}, {"r1", "send", 1, false}, {"r1", "send", 0, false}, {"r1", "send", 5, false}},
			want: map[[2]string]int{{"r1", "send"}: 2},
		},
		{
			name: "a count above 0 with no row adds nothing",
			adds: []add{{"r1", "send", 3, false}},
			want: map[[2]string]int{{"r1", "send"}: 0},
		},
		{
			name: "each run and tool is counted apart",
			adds: []add{{"r1", "send", 0, true}, {"r1", "send", 1, true}, {"r1", "list", 0, true}, {"r2", "send", 0, true}},
			want: map[[2]string]int{{"r1", "send"}: 2, {"r1", "list"}: 1, {"r2", "send"}: 1, {"r2", "list"}: 0},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			before := auditCount(t, s)
			for i, a := range tc.adds {
				ok, err := s.Jobs().AddRunCall(ctx, "j1", a.run, a.tool, a.was)
				if err != nil || ok != a.wantOK {
					t.Fatalf("add %d: AddRunCall(%s, %s, %d) = %v, %v; want %v", i, a.run, a.tool, a.was, ok, err, a.wantOK)
				}
			}
			for k, want := range tc.want {
				got, err := s.Jobs().RunCalls(ctx, k[0], k[1])
				if err != nil || got != want {
					t.Fatalf("RunCalls(%s, %s) = %d, %v; want %d", k[0], k[1], got, err, want)
				}
			}
			if n := auditCount(t, s); n != before {
				t.Fatalf("audit rows %d -> %d: call counts are not audited", before, n)
			}
		})
	}
}

// Two gateway replicas that read the same count and both add one: exactly
// one of them wins, so they cannot both pass a call limit. Each round races
// both the first call (insert) and a later one (update).
func TestAddRunCallOneOfTwoConcurrentWins(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// prime is the count each round's tool has before the race starts.
		prime int
		// wases are the counts raced from, in order; each race leaves the
		// count at was + 1.
		wases []int
	}{
		{name: "racing from 0 and on from there", wases: []int{0, 1, 2}},
		{name: "racing from N", prime: 5, wases: []int{5, 6}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			for round := range 20 {
				tool := fmt.Sprintf("tool_%d", round)
				for n := range tc.prime {
					if ok, err := s.Jobs().AddRunCall(ctx, "j1", "r1", tool, n); err != nil || !ok {
						t.Fatalf("round %d: priming AddRunCall(%d) = %v, %v", round, n, ok, err)
					}
				}
				for _, was := range tc.wases {
					start := make(chan struct{})
					var wg sync.WaitGroup
					type result struct {
						ok  bool
						err error
					}
					results := make(chan result, 2)
					for range 2 {
						wg.Add(1)
						go func() {
							defer wg.Done()
							<-start
							ok, err := s.Jobs().AddRunCall(ctx, "j1", "r1", tool, was)
							results <- result{ok, err}
						}()
					}
					close(start)
					wg.Wait()
					close(results)
					wins := 0
					for r := range results {
						if r.err != nil {
							t.Fatalf("round %d, was %d: AddRunCall = %v", round, was, r.err)
						}
						if r.ok {
							wins++
						}
					}
					if wins != 1 {
						t.Fatalf("round %d, was %d: %d writers won, want exactly 1", round, was, wins)
					}
					if got, err := s.Jobs().RunCalls(ctx, "r1", tool); err != nil || got != was+1 {
						t.Fatalf("round %d, was %d: RunCalls = %d, %v; want %d", round, was, got, err, was+1)
					}
				}
			}
		})
	}
}
