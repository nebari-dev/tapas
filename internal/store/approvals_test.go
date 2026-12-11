package store_test

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var appOwner = model.Actor{Person: "dave", Token: "tok-1"}

// purchase is a request from the purchases app that asks bob, then the
// finance group.
func purchase(id string) (store.ApprovalRequest, []store.ApprovalApprover) {
	r := store.ApprovalRequest{
		ID: id, AppNamespace: "javo-apps", AppName: "purchases-dave", AppShort: "purchases", AppOwner: "dave",
		Requester: "alice", Title: "Laptop for Alice", Details: "£1,200", State: store.ApprovalPending,
		Steps: json.RawMessage(`[{},{}]`), CreatedAt: t0, ExpiresAt: t0.Add(time.Hour),
	}
	return r, []store.ApprovalApprover{{Step: 0, Kind: "person", Name: "bob"}, {Step: 1, Kind: "group", Name: "finance"}}
}

func createPurchase(t *testing.T, s *store.Store, id string, edit ...func(*store.ApprovalRequest)) store.ApprovalRequest {
	t.Helper()
	r, approvers := purchase(id)
	for _, e := range edit {
		e(&r)
	}
	if err := s.Approvals().Create(ctx, appOwner, r, approvers, store.ApprovalCaps{PerApp: 10, PerOwner: 10}, store.ApprovalAudit{Detail: map[string]string{"title": r.Title}}); err != nil {
		t.Fatal(err)
	}
	return r
}

func inbox(person string) store.ApprovalInbox {
	return store.ApprovalInbox{Person: person, Limit: 10, PerOwner: 10}
}

func ids(rs []store.ApprovalRequest) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

func TestApprovalRequestIsStoredAndAuditedAsTheAppsOwner(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	createPurchase(t, s, "r1")
	got, err := s.Approvals().Get(ctx, "r1")
	if err != nil || got.Title != "Laptop for Alice" || got.AppShort != "purchases" || got.Requester != "alice" ||
		!got.ExpiresAt.Equal(t0.Add(time.Hour)) || got.State != store.ApprovalPending || got.Step != 0 {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := s.Approvals().Get(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing request: %v", err)
	}
	evs, _ := s.Audit().List(ctx, 10)
	if len(evs) != 1 || evs[0].Action != "approval.create" || evs[0].Actor != "dave" || evs[0].Via != "token:tok-1" ||
		evs[0].ObjectKind != "approval" || evs[0].ObjectName != "r1" || evs[0].ObjectOwner != "dave" || evs[0].ObjectNamespace != "javo-apps" {
		t.Fatalf("audit %+v", evs)
	}
}

func TestWaitingListsOnlyTheCurrentStepsApprovers(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	createPurchase(t, s, "r1")
	if got, _ := s.Approvals().Waiting(ctx, "person", "bob", inbox("bob")); len(got) != 1 || got[0].ID != "r1" {
		t.Fatalf("bob waits for %v", ids(got))
	}
	if got, _ := s.Approvals().Waiting(ctx, "group", "finance", inbox("carol")); len(got) != 0 {
		t.Fatalf("finance waits before bob decided: %v", ids(got))
	}
	if _, err := s.Approvals().Move(ctx, model.Actor{Person: "bob"}, "r1", 0,
		store.ApprovalMove{State: store.ApprovalPending, Step: 1, Steps: json.RawMessage(`[{"d":1},{}]`), At: t0},
		store.ApprovalAudit{Action: "approval.approve"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Approvals().Waiting(ctx, "person", "bob", inbox("bob")); len(got) != 0 {
		t.Fatalf("bob still waits: %v", ids(got))
	}
	if got, _ := s.Approvals().Waiting(ctx, "group", "finance", inbox("carol")); len(got) != 1 {
		t.Fatalf("finance waits for %v", ids(got))
	}
	got, _ := s.Approvals().Get(ctx, "r1")
	if string(got.Steps) != `[{"d":1},{}]` || !got.DecidedAt.IsZero() {
		t.Fatalf("after step 0: %+v", got)
	}
	evs, _ := s.Audit().List(ctx, 1)
	if evs[0].Action != "approval.approve" || evs[0].Actor != "bob" || evs[0].Via != "session" || evs[0].ObjectName != "r1" {
		t.Fatalf("decision audit %+v", evs[0])
	}
}

func TestAStepIsDecidedOnceUnderRace(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	createPurchase(t, s, "r1")
	results := make([]error, 8)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = s.Approvals().Move(ctx, model.Actor{Person: "bob"}, "r1", 0,
				store.ApprovalMove{State: store.ApprovalDeclined, Step: 0, Steps: json.RawMessage(`[]`), At: t0},
				store.ApprovalAudit{Action: "approval.decline"})
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range results {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, store.ErrConflict):
			t.Errorf("loser got %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d decisions won, want 1", won)
	}
	got, _ := s.Approvals().Get(ctx, "r1")
	if got.State != store.ApprovalDeclined || !got.DecidedAt.Equal(t0) {
		t.Fatalf("got %+v", got)
	}
}

func TestPendingRequestsPerAppAreCapped(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for _, id := range []string{"r1", "r2"} {
		r, a := purchase(id)
		if err := s.Approvals().Create(ctx, appOwner, r, a, store.ApprovalCaps{PerApp: 2, PerOwner: 10}, store.ApprovalAudit{}); err != nil {
			t.Fatal(err)
		}
	}
	r, a := purchase("r3")
	if err := s.Approvals().Create(ctx, appOwner, r, a, store.ApprovalCaps{PerApp: 2, PerOwner: 10}, store.ApprovalAudit{}); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("third pending request: %v", err)
	}
	// Another app has its own count.
	r.AppName = "other-dave"
	if err := s.Approvals().Create(ctx, appOwner, r, a, store.ApprovalCaps{PerApp: 2, PerOwner: 10}, store.ApprovalAudit{}); err != nil {
		t.Fatalf("another app: %v", err)
	}
}

func TestACallbackIsClaimedOnceAndAChangeWhileSendingKeepsItDue(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	createPurchase(t, s, "r1", func(r *store.ApprovalRequest) { r.CallbackPath = "/cb" })
	createPurchase(t, s, "r2") // no callback path: never due
	move := func(from, to int, at time.Time) {
		t.Helper()
		if _, err := s.Approvals().Move(ctx, model.Actor{Person: "bob"}, "r1", from,
			store.ApprovalMove{State: store.ApprovalPending, Step: to, Steps: json.RawMessage(`[]`), At: at}, store.ApprovalAudit{}); err != nil {
			t.Fatal(err)
		}
	}
	move(0, 1, t0)
	due, _ := s.Approvals().DueCallbacks(ctx, t0, 10, 10)
	if len(due) != 1 || due[0].ID != "r1" || !due[0].CallbackDue.Equal(t0) {
		t.Fatalf("due %+v", due)
	}
	next := t0.Add(5 * time.Second)
	if ok, err := s.Approvals().ClaimCallback(ctx, "r1", t0, next); !ok || err != nil {
		t.Fatalf("claim %v %v", ok, err)
	}
	if ok, _ := s.Approvals().ClaimCallback(ctx, "r1", t0, next); ok {
		t.Fatal("claimed twice")
	}
	if due, _ := s.Approvals().DueCallbacks(ctx, t0, 10, 10); len(due) != 0 {
		t.Fatalf("due while claimed: %v", ids(due))
	}
	// A decision lands while the first callback is on its way: the send's
	// success must not clear the new one.
	move(1, 2, t0.Add(time.Second))
	if err := s.Approvals().CallbackSent(ctx, "r1", next); err != nil {
		t.Fatal(err)
	}
	due, _ = s.Approvals().DueCallbacks(ctx, t0.Add(time.Second), 10, 10)
	if len(due) != 1 || due[0].CallbackAttempts != 0 {
		t.Fatalf("the newer change is not due: %+v", due)
	}
	if ok, _ := s.Approvals().ClaimCallback(ctx, "r1", due[0].CallbackDue, next); !ok {
		t.Fatal("claim the newer change")
	}
	if err := s.Approvals().CallbackSent(ctx, "r1", next); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.Approvals().DueCallbacks(ctx, t0.Add(time.Hour), 10, 10); len(due) != 0 {
		t.Fatalf("still due after sending: %v", ids(due))
	}
}

func TestPastExpiryListsPendingRequestsOnly(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	createPurchase(t, s, "old")
	createPurchase(t, s, "young", func(r *store.ApprovalRequest) { r.ExpiresAt = t0.Add(48 * time.Hour) })
	createPurchase(t, s, "done")
	if _, err := s.Approvals().Move(ctx, model.Actor{Person: "bob"}, "done", 0,
		store.ApprovalMove{State: store.ApprovalDeclined, Steps: json.RawMessage(`[]`), At: t0}, store.ApprovalAudit{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Approvals().PastExpiry(ctx, t0.Add(2*time.Hour), 10)
	if err != nil || len(got) != 1 || got[0].ID != "old" {
		t.Fatalf("past expiry %v %v", ids(got), err)
	}
}

func TestSweepDeletesEndedRequestsOnly(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	createPurchase(t, s, "pending")
	createPurchase(t, s, "ended")
	if _, err := s.Approvals().Move(ctx, model.Actor{Person: "bob"}, "ended", 0,
		store.ApprovalMove{State: store.ApprovalDeclined, Steps: json.RawMessage(`[]`), At: t0}, store.ApprovalAudit{}); err != nil {
		t.Fatal(err)
	}
	n, err := s.Approvals().Sweep(ctx, t0.Add(time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("swept %d %v", n, err)
	}
	if _, err := s.Approvals().Get(ctx, "ended"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ended request kept: %v", err)
	}
	if got, _ := s.Approvals().Waiting(ctx, "person", "bob", inbox("bob")); len(got) != 1 || got[0].ID != "pending" {
		t.Fatalf("pending request after sweep: %v", ids(got))
	}
}
