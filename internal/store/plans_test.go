package store_test

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func plan(id, owner string) store.Plan {
	return store.Plan{ID: id, Owner: owner, Source: "rules", State: store.PlanPending,
		Body: json.RawMessage(`{"action":"restart","target":"sales"}`), CreatedAt: t0}
}

func TestPlanIsDecidedOnceUnderRace(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if err := s.Plans().Create(ctx, plan("p1", "alice-a")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = s.Plans().Transition(ctx, alice, "p1", store.PlanPending, store.PlanApplied, "", store.PlanAudit{Kind: "app", Name: "sales"})
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range results {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, store.ErrConflict):
			t.Errorf("loser got %v, want ErrConflict", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d requests applied the plan, want 1", won)
	}
	got, err := s.Plans().Get(ctx, "p1")
	if err != nil || got.State != store.PlanApplied || got.DecidedAt.IsZero() {
		t.Fatalf("plan %+v %v", got, err)
	}
}

func TestPlanDecisionIsAuditedWithItsSource(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	p := plan("p1", "alice-a")
	p.Source = "mcp:claude-code"
	if err := s.Plans().Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Plans().Transition(ctx, alice, "p1", store.PlanPending, store.PlanApplied, "",
		store.PlanAudit{Kind: "app", Name: "sales", Owner: "alice-a", Detail: map[string]string{"summary": "Restart Sales"}}); err != nil {
		t.Fatal(err)
	}
	evs, err := s.Audit().List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("%d audit rows, want 1: %+v", len(evs), evs)
	}
	e := evs[0]
	var detail map[string]string
	_ = json.Unmarshal(e.Detail, &detail)
	if e.Action != "ActionApplied" || e.ObjectName != "sales" || e.Actor != alice.Person ||
		detail["source"] != "mcp:claude-code" || detail["summary"] != "Restart Sales" {
		t.Fatalf("audit row %+v detail %v", e, detail)
	}
}

func TestSweepDeletesOnlyPlansDecidedBeforeTheCutoff(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, p := range []store.Plan{plan("decided", "a"), plan("pending", "a")} {
		if err := s.Plans().Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Plans().Transition(ctx, alice, "decided", store.PlanPending, store.PlanRejected, "", store.PlanAudit{}); err != nil {
		t.Fatal(err)
	}
	// Decided just now: kept by a cutoff in the past.
	if n, err := s.Plans().Sweep(ctx, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("Sweep before the decision = %d, %v", n, err)
	}
	n, err := s.Plans().Sweep(ctx, time.Now().Add(time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if _, err := s.Plans().Get(ctx, "decided"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("decided plan still there: %v", err)
	}
	// A pending plan waits for its owner however old it is.
	if _, err := s.Plans().Get(ctx, "pending"); err != nil {
		t.Errorf("pending plan gone: %v", err)
	}
}

func TestAIUsageHoldsTheLimitAcrossCallers(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	u := s.AIUsage()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = u.Reserve(ctx, "alice-a", "2026-11-01", 600, 1000) }()
	}
	wg.Wait()
	ok, used := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, store.ErrLimit):
			used++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || used != 1 {
		t.Fatalf("reserved %d, refused %d; want one each", ok, used)
	}
	// The call used 250 of its 600: the rest is free again.
	if err := u.Release(ctx, "alice-a", "2026-11-01", 350); err != nil {
		t.Fatal(err)
	}
	if err := u.Reserve(ctx, "alice-a", "2026-11-01", 750, 1000); err != nil {
		t.Fatalf("after release: %v", err)
	}
	if err := u.Reserve(ctx, "alice-a", "2026-11-02", 1000, 1000); err != nil {
		t.Fatalf("a new day starts at zero: %v", err)
	}
	if err := u.Reserve(ctx, "bob-b", "2026-11-01", 1001, 1000); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("one call over the limit: %v", err)
	}
}

func TestPendingListsOnlyTheOwnersUndecidedPlans(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, p := range []store.Plan{
		plan("live", "alice-a"),
		plan("decided", "alice-a"),
		plan("bobs", "bob-b"),
	} {
		if err := s.Plans().Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Plans().Transition(ctx, alice, "decided", store.PlanPending, store.PlanRejected, "", store.PlanAudit{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Plans().Pending(ctx, "alice-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "live" || string(got[0].Body) == "" {
		t.Fatalf("pending %+v", got)
	}
}

func TestDecidedListsTheOwnersPlansDecidedSinceTheCutoff(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, p := range []store.Plan{plan("live", "alice-a"), plan("rejected", "alice-a"), plan("applied", "alice-a"), plan("bobs", "bob-b")} {
		if err := s.Plans().Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for id, to := range map[string]string{"rejected": store.PlanRejected, "applied": store.PlanApplied, "bobs": store.PlanRejected} {
		if _, err := s.Plans().Transition(ctx, alice, id, store.PlanPending, to, "", store.PlanAudit{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Plans().Decided(ctx, "alice-a", time.Now().Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, p := range got {
		ids[p.ID] = true
		if p.DecidedAt.IsZero() || string(p.Body) == "" {
			t.Errorf("decided plan %+v has no time or body", p)
		}
	}
	if len(got) != 2 || !ids["rejected"] || !ids["applied"] {
		t.Fatalf("decided %+v", got)
	}
	if got, _ := s.Plans().Decided(ctx, "alice-a", time.Now().Add(-time.Hour), 1); len(got) != 1 {
		t.Errorf("limit 1 gave %d plans", len(got))
	}
	// Decided before the cutoff: not listed.
	if got, _ := s.Plans().Decided(ctx, "alice-a", time.Now().Add(time.Hour), 10); len(got) != 0 {
		t.Errorf("decided before the cutoff %+v", got)
	}
}

// A plan withdrawn by whoever asked, or never approvable once stored, was
// not decided by anyone: it ends failed but is not listed as decided.
func TestWithdrawnPlansAreNotListedAsDecided(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, p := range []store.Plan{plan("withdrawn", "alice-a"), plan("failed", "alice-a")} {
		if err := s.Plans().Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Plans().Withdraw(ctx, alice, "withdrawn", "the caller went")
	if err != nil || got.State != store.PlanFailed || got.Error != "the caller went" || got.DecidedAt.IsZero() {
		t.Fatalf("Withdraw = %+v, %v", got, err)
	}
	if _, err := s.Plans().Withdraw(ctx, alice, "withdrawn", "again"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("second Withdraw: %v, want ErrConflict", err)
	}
	if _, err := s.Plans().Transition(ctx, alice, "failed", store.PlanPending, store.PlanFailed, "apply failed", store.PlanAudit{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Plans().Decided(ctx, "alice-a", time.Now().Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "failed" {
		t.Fatalf("decided %+v", list)
	}
}

// A plan's files are kept apart from its body, so listing plans never
// reads them, and they go with the plan when it is swept.
func TestAPlansFilesAreKeptApartAndSweptWithIt(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if err := s.Plans().Create(ctx, plan("with-files", "a")); err != nil {
		t.Fatal(err)
	}
	if err := s.Plans().PutFiles(ctx, "with-files", "d1", `{"files":{"index.html":"<h1>Hi</h1>"}}`); err != nil {
		t.Fatal(err)
	}
	digest, files, err := s.Plans().Files(ctx, "with-files")
	if err != nil || digest != "d1" || files != `{"files":{"index.html":"<h1>Hi</h1>"}}` {
		t.Fatalf("Files = %q %q %v", digest, files, err)
	}
	if _, _, err := s.Plans().Files(ctx, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another plan's files: %v", err)
	}
	if _, err := s.Plans().Transition(ctx, alice, "with-files", store.PlanPending, store.PlanApplied, "", store.PlanAudit{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Plans().Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Plans().Files(ctx, "with-files"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("files of a swept plan: %v", err)
	}
}
