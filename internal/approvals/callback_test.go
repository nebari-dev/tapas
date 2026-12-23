package approvals_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/approvals"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// sent is one callback the fake sender got.
type sent struct {
	ID, Path string
	Body     map[string]any
}

func callbacksOf(f *fixture, fail *bool, got *[]sent) *approvals.Callbacks {
	return &approvals.Callbacks{Service: f.svc, Send: func(_ context.Context, r store.ApprovalRequest, body []byte) error {
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		*got = append(*got, sent{ID: r.ID, Path: r.CallbackPath, Body: b})
		if *fail {
			return errors.New("app down")
		}
		return nil
	}}
}

func TestEveryChangeCallsTheAppBackOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := laptop()
	in.CallbackPath = "/approvals/callback"
	r := f.create(t, in)
	quiet := f.create(t, laptop()) // no callback path
	var fail bool
	var got []sent
	cb := callbacksOf(f, &fail, &got)
	if n, err := cb.SendDue(ctx); n != 0 || err != nil {
		t.Fatalf("callbacks before any change: %d %v", n, err)
	}
	if _, err := f.svc.Decide(ctx, bob, r.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Decide(ctx, bob, quiet.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if n, err := cb.SendDue(ctx); n != 1 || err != nil {
		t.Fatalf("sent %d %v", n, err)
	}
	if len(got) != 1 || got[0].ID != r.ID || got[0].Path != "/approvals/callback" ||
		got[0].Body["id"] != r.ID || got[0].Body["state"] != "pending" || got[0].Body["step"] != float64(1) {
		t.Fatalf("callback %+v", got)
	}
	if n, _ := cb.SendDue(ctx); n != 0 {
		t.Fatal("sent the same change twice")
	}
	if _, err := f.svc.Decide(ctx, carol, r.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := cb.SendDue(ctx); err != nil || got[len(got)-1].Body["state"] != "approved" {
		t.Fatalf("final callback %+v %v", got, err)
	}
}

func TestAFailedCallbackIsRetriedLaterThenGivenUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := laptop()
	in.CallbackPath = "/cb"
	r := f.create(t, in)
	fail := true
	var got []sent
	cb := callbacksOf(f, &fail, &got)
	if _, err := f.svc.Cancel(ctx, model.Actor{Person: "dave"}, purchases, r.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := cb.SendDue(ctx); n != 0 || len(got) != 1 {
		t.Fatalf("first try: %d sent, %d tried", n, len(got))
	}
	if _, _ = cb.SendDue(ctx); len(got) != 1 {
		t.Fatal("retried at once")
	}
	for range approvals.MaxCallbackAttempts {
		f.now = f.now.Add(time.Hour)
		_, _ = cb.SendDue(ctx)
	}
	if len(got) != approvals.MaxCallbackAttempts {
		t.Fatalf("tried %d times, want %d", len(got), approvals.MaxCallbackAttempts)
	}
	fail = false
	f.now = f.now.Add(time.Hour)
	if _, _ = cb.SendDue(ctx); len(got) != approvals.MaxCallbackAttempts {
		t.Fatal("tried after giving up")
	}
}

func TestExpiryCallsTheAppBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := laptop()
	in.CallbackPath, in.ExpiresInSeconds = "/cb", 60
	f.create(t, in)
	var fail bool
	var got []sent
	cb := callbacksOf(f, &fail, &got)
	f.now = f.now.Add(time.Minute)
	if _, err := f.svc.ExpireDue(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := cb.SendDue(ctx); n != 1 || got[0].Body["state"] != "expired" {
		t.Fatalf("expiry callback %d %+v", n, got)
	}
}

// An app that does not answer holds up no other app's callback, and one
// round sends only a few of one app's.
func TestAHangingAppHoldsUpNoOtherApp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	travel := purchases
	travel.Name, travel.Short = "travel-dave", "travel"
	in := laptop()
	in.CallbackPath = "/cb"
	for range approvals.CallbacksPerApp + 2 {
		r := f.create(t, in)
		if _, err := f.svc.Cancel(ctx, model.Actor{Person: "dave"}, purchases, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	other, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, travel, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Cancel(ctx, model.Actor{Person: "dave"}, travel, other.ID); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	travelSent := make(chan struct{})
	hung := 0
	var mu sync.Mutex
	cb := &approvals.Callbacks{Service: f.svc, Send: func(ctx context.Context, r store.ApprovalRequest, _ []byte) error {
		if r.AppName == travel.Name {
			close(travelSent)
			return nil
		}
		mu.Lock()
		hung++
		mu.Unlock()
		<-release
		return nil
	}}
	done := make(chan int)
	go func() { n, _ := cb.SendDue(ctx); done <- n }()
	select {
	case <-travelSent:
	case <-time.After(5 * time.Second):
		t.Fatal("the travel app's callback waited for the hanging app")
	}
	close(release)
	if n := <-done; n != approvals.CallbacksPerApp+1 {
		t.Fatalf("sent %d in one round, want %d", n, approvals.CallbacksPerApp+1)
	}
	if hung != approvals.CallbacksPerApp {
		t.Fatalf("%d callbacks to the hanging app in one round", hung)
	}
}
