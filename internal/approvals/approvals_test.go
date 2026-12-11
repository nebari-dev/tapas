package approvals_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/approvals"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

var ctx = context.Background()

// people are alice, bob and carol; nobody else exists.
type people struct{}

func (people) ByName(_ context.Context, name string) (model.Person, error) {
	switch name {
	case "alice", "bob", "carol":
		return model.Person{Name: name, DisplayName: strings.ToUpper(name[:1]) + name[1:]}, nil
	}
	return model.Person{}, store.ErrNotFound
}

var purchases = approvals.App{Namespace: "javo-apps", Name: "purchases-dave", Short: "purchases", Owner: "dave", DisplayName: "Purchases"}

var (
	bob   = authz.Principal{ID: "bob", DisplayName: "Bob"}
	carol = authz.Principal{ID: "carol", DisplayName: "Carol", Groups: []string{"finance"}}
)

type fixture struct {
	svc *approvals.Service
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{now: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}
	f.svc = &approvals.Service{DB: storetest.New(t), People: people{}, Now: func() time.Time { return f.now }}
	return f
}

// laptop is the issue's sample: Alice asks, Bob then anyone in finance approve.
func laptop() approvals.NewApprovalRequest {
	return approvals.NewApprovalRequest{
		Title: "Laptop for Alice", Details: "£1,200", RequestedBy: "alice",
		Steps: []approvals.NewApprovalStep{
			{Approvers: []approvals.Approver{{Person: "bob"}}},
			{Approvers: []approvals.Approver{{Group: "finance"}}},
		},
	}
}

func (f *fixture) create(t *testing.T, in approvals.NewApprovalRequest) approvals.ApprovalRequest {
	t.Helper()
	r, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, purchases, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestApprovalsRunStepByStepToApproved(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.create(t, laptop())
	if r.State != "pending" || r.Step != 0 || r.RequestedBy.DisplayName != "Alice" || r.Steps[0].Approvers[0].DisplayName != "Bob" ||
		!r.ExpiresAt.Equal(f.now.Add(approvals.DefaultExpiry)) || r.App.DisplayName != "Purchases" {
		t.Fatalf("created %+v", r)
	}
	if _, err := f.svc.Decide(ctx, carol, r.ID, true, ""); !errors.Is(err, approvals.ErrNotYourTurn) {
		t.Fatalf("carol before bob: %v", err)
	}
	got, err := f.svc.Decide(ctx, bob, r.ID, true, "Fine by me")
	if err != nil || got.State != "pending" || got.Step != 1 || got.Steps[0].Decision == nil ||
		got.Steps[0].Decision.By != "bob" || got.Steps[0].Decision.ByName != "Bob" || got.Steps[0].Decision.Comment != "Fine by me" {
		t.Fatalf("after bob: %+v %v", got, err)
	}
	if _, err := f.svc.Decide(ctx, bob, r.ID, true, ""); !errors.Is(err, approvals.ErrNotYourTurn) {
		t.Fatalf("bob deciding finance's step: %v", err)
	}
	got, err = f.svc.Decide(ctx, carol, r.ID, true, "")
	if err != nil || got.State != "approved" || got.DecidedAt.IsZero() {
		t.Fatalf("after carol: %+v %v", got, err)
	}
	if _, err := f.svc.Decide(ctx, carol, r.ID, false, ""); !errors.Is(err, approvals.ErrDone) {
		t.Fatalf("deciding again: %v", err)
	}
}

func TestATurnDownEndsTheRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.create(t, laptop())
	got, err := f.svc.Decide(ctx, bob, r.ID, false, "Not this quarter")
	if err != nil || got.State != "declined" || got.Steps[0].Decision.Decision != "decline" {
		t.Fatalf("got %+v %v", got, err)
	}
	if w, _ := f.svc.Waiting(ctx, carol); len(w) != 0 {
		t.Fatalf("finance still asked: %+v", w)
	}
}

func TestOnlyNamedPeopleSeeAndTheRequesterCannotDecide(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := laptop()
	// Alice is in finance too: she still may not approve her own request.
	in.Steps = []approvals.NewApprovalStep{{Approvers: []approvals.Approver{{Group: "finance"}}}}
	r := f.create(t, in)
	aliceInFinance := authz.Principal{ID: "alice", Groups: []string{"finance"}}
	if _, err := f.svc.Decide(ctx, aliceInFinance, r.ID, true, ""); !errors.Is(err, approvals.ErrOwnRequest) {
		t.Fatalf("alice approving her own request: %v", err)
	}
	if w, _ := f.svc.Waiting(ctx, aliceInFinance); len(w) != 0 {
		t.Fatalf("alice's inbox: %+v", w)
	}
	if _, err := f.svc.ForPerson(ctx, bob, r.ID); !errors.Is(err, approvals.ErrNotFound) {
		t.Fatalf("bob reading a request that does not name him: %v", err)
	}
	if _, err := f.svc.Decide(ctx, bob, r.ID, true, ""); !errors.Is(err, approvals.ErrNotFound) {
		t.Fatalf("bob deciding it: %v", err)
	}
	if _, err := f.svc.ForPerson(ctx, carol, r.ID); err != nil {
		t.Fatalf("carol reading it: %v", err)
	}
}

func TestOnlyTheAppThatAskedReadsOrCancels(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.create(t, laptop())
	other := purchases
	other.Name = "purchases-erin"
	if _, err := f.svc.ForApp(ctx, other, r.ID); !errors.Is(err, approvals.ErrNotFound) {
		t.Fatalf("another app reading: %v", err)
	}
	if _, err := f.svc.Cancel(ctx, model.Actor{Person: "erin"}, other, r.ID); !errors.Is(err, approvals.ErrNotFound) {
		t.Fatalf("another app cancelling: %v", err)
	}
	got, err := f.svc.Cancel(ctx, model.Actor{Person: "dave"}, purchases, r.ID)
	if err != nil || got.State != "cancelled" {
		t.Fatalf("cancel %+v %v", got, err)
	}
	if _, err := f.svc.Decide(ctx, bob, r.ID, true, ""); !errors.Is(err, approvals.ErrDone) {
		t.Fatalf("deciding a cancelled request: %v", err)
	}
}

func TestARequestExpires(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := laptop()
	in.ExpiresInSeconds = 3600
	r := f.create(t, in)
	f.now = f.now.Add(time.Hour)
	got, err := f.svc.ForApp(ctx, purchases, r.ID)
	if err != nil || got.State != "expired" {
		t.Fatalf("read at expiry: %+v %v", got, err)
	}
	if _, err := f.svc.Decide(ctx, bob, r.ID, true, ""); !errors.Is(err, approvals.ErrDone) {
		t.Fatalf("deciding at expiry: %v", err)
	}
	if w, _ := f.svc.Waiting(ctx, bob); len(w) != 0 {
		t.Fatalf("expired request still waits: %+v", w)
	}
	if n, err := f.svc.ExpireDue(ctx); err != nil || n != 1 {
		t.Fatalf("expire %d %v", n, err)
	}
	evs, _ := f.svc.DB.Audit().List(ctx, 1)
	if evs[0].Action != "approval.expire" || evs[0].Actor != model.SystemGateway {
		t.Fatalf("expiry audit %+v", evs[0])
	}
}

func TestCreateRefusesBadRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for name, edit := range map[string]func(*approvals.NewApprovalRequest){
		"no title":            func(r *approvals.NewApprovalRequest) { r.Title = " " },
		"no steps":            func(r *approvals.NewApprovalRequest) { r.Steps = nil },
		"empty step":          func(r *approvals.NewApprovalRequest) { r.Steps[0].Approvers = nil },
		"person and group":    func(r *approvals.NewApprovalRequest) { r.Steps[0].Approvers[0].Group = "finance" },
		"neither":             func(r *approvals.NewApprovalRequest) { r.Steps[0].Approvers[0] = approvals.Approver{} },
		"unknown person":      func(r *approvals.NewApprovalRequest) { r.Steps[0].Approvers[0].Person = "mallory" },
		"unknown requester":   func(r *approvals.NewApprovalRequest) { r.RequestedBy = "mallory" },
		"short expiry":        func(r *approvals.NewApprovalRequest) { r.ExpiresInSeconds = 10 },
		"long expiry":         func(r *approvals.NewApprovalRequest) { r.ExpiresInSeconds = 31 * 24 * 3600 },
		"absolute callback":   func(r *approvals.NewApprovalRequest) { r.CallbackPath = "http://evil.example.com/x" },
		"host callback":       func(r *approvals.NewApprovalRequest) { r.CallbackPath = "//evil.example.com/x" },
		"dot-dot callback":    func(r *approvals.NewApprovalRequest) { r.CallbackPath = "/a/../../admin" },
		"query in callback":   func(r *approvals.NewApprovalRequest) { r.CallbackPath = "/cb?x=1" },
		"relative callback":   func(r *approvals.NewApprovalRequest) { r.CallbackPath = "cb" },
		"too many steps":      func(r *approvals.NewApprovalRequest) { r.Steps = make([]approvals.NewApprovalStep, 6) },
		"control in title":    func(r *approvals.NewApprovalRequest) { r.Title = "a\x00b" },
		"details too long":    func(r *approvals.NewApprovalRequest) { r.Details = strings.Repeat("x", 8001) },
		"title too long":      func(r *approvals.NewApprovalRequest) { r.Title = strings.Repeat("x", 201) },
		"external ref length": func(r *approvals.NewApprovalRequest) { r.ExternalRef = strings.Repeat("x", 201) },
	} {
		in := laptop()
		edit(&in)
		var bad *approvals.InvalidError
		if _, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, purchases, in); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCreateRefusesAnAppOverItsPendingCap(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.svc.MaxPending = 1
	f.create(t, laptop())
	if _, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, purchases, laptop()); !errors.Is(err, approvals.ErrTooMany) {
		t.Fatalf("second request: %v", err)
	}
}

// An app made later under the same object name by another owner (names
// are unique only while an app exists) does not get the old app's requests.
func TestAnotherOwnersAppOfTheSameNameGetsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.create(t, laptop())
	reused := purchases
	reused.Owner = "erin"
	if _, err := f.svc.ForApp(ctx, reused, r.ID); !errors.Is(err, approvals.ErrNotFound) {
		t.Fatalf("read: %v", err)
	}
	if _, err := f.svc.Cancel(ctx, model.Actor{Person: "erin"}, reused, r.ID); !errors.Is(err, approvals.ErrNotFound) {
		t.Fatalf("cancel: %v", err)
	}
}

// One person decides at most one step of a request: Bob, also in finance,
// cannot approve both his own step and finance's.
func TestOnePersonDecidesOneStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.create(t, laptop())
	bobInFinance := authz.Principal{ID: "bob", DisplayName: "Bob", Groups: []string{"finance"}}
	if _, err := f.svc.Decide(ctx, bobInFinance, r.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Decide(ctx, bobInFinance, r.ID, true, ""); !errors.Is(err, approvals.ErrDecidedAStep) {
		t.Fatalf("bob deciding finance's step too: %v", err)
	}
	if w, _ := f.svc.Waiting(ctx, bobInFinance); len(w) != 0 {
		t.Fatalf("bob is still asked: %+v", w)
	}
	if got, err := f.svc.Decide(ctx, carol, r.ID, true, ""); err != nil || got.State != "approved" {
		t.Fatalf("carol: %+v %v", got, err)
	}
}

// Text that would show other than it reads (bidirectional overrides) is
// refused, so an amount cannot be shown reversed.
func TestBidiControlsAreRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := laptop()
	in.Title = "Laptop ‮002,1£"
	var bad *approvals.InvalidError
	if _, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, purchases, in); !errors.As(err, &bad) || bad.Field != "title" {
		t.Fatalf("title: %v", err)
	}
	in = laptop()
	in.Details = "ok⁦hidden⁩"
	if _, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, purchases, in); !errors.As(err, &bad) || bad.Field != "details" {
		t.Fatalf("details: %v", err)
	}
	r := f.create(t, laptop())
	if _, err := f.svc.Decide(ctx, bob, r.ID, true, "fine‮"); !errors.As(err, &bad) || bad.Field != "comment" {
		t.Fatalf("comment: %v", err)
	}
}

// An owner's apps together have a cap of pending requests, and an inbox
// lists at most MaxWaiting, the oldest.
func TestPendingRequestsAreCappedPerOwnerAndInboxesAreBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.svc.MaxPendingPerOwner = 2
	other := purchases
	other.Name, other.Short = "travel-dave", "travel"
	first := f.create(t, laptop())
	f.now = f.now.Add(time.Second)
	if _, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, other, laptop()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, model.Actor{Person: "dave"}, other, laptop()); !errors.Is(err, approvals.ErrTooMany) {
		t.Fatalf("third request of the owner: %v", err)
	}
	f.svc.MaxWaiting = 1
	if w, _ := f.svc.Waiting(ctx, bob); len(w) != 1 || w[0].ID != first.ID {
		t.Fatalf("bob's inbox %+v", w)
	}
}

// Another owner's apps cannot crowd real requests out of an inbox: requests
// the person asked for or decided do not take its places, and one owner's
// requests take at most WaitingPerOwner of them.
func TestOneOwnersAppsCannotCrowdAnInbox(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	erins := approvals.App{Namespace: "javo-apps", Name: "spam-erin", Short: "spam", Owner: "erin"}
	finance := approvals.NewApprovalRequest{Title: "Junk", Steps: []approvals.NewApprovalStep{{Approvers: []approvals.Approver{{Group: "finance"}}}}}
	asCarol := finance
	asCarol.RequestedBy = "carol"
	for range 3 {
		if _, err := f.svc.Create(ctx, model.Actor{Person: "erin"}, erins, asCarol); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(time.Second)
	}
	for range approvals.WaitingPerOwner + 5 {
		if _, err := f.svc.Create(ctx, model.Actor{Person: "erin"}, erins, finance); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(time.Second)
	}
	in := laptop()
	in.Steps = []approvals.NewApprovalStep{{Approvers: []approvals.Approver{{Group: "finance"}}}}
	real := f.create(t, in)
	f.svc.MaxWaiting = approvals.WaitingPerOwner + 1
	w, err := f.svc.Waiting(ctx, carol)
	if err != nil || len(w) != approvals.WaitingPerOwner+1 || w[len(w)-1].ID != real.ID {
		t.Fatalf("carol's inbox has %d, last %+v, err %v", len(w), w[len(w)-1].ID, err)
	}
}
