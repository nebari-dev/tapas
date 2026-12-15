package gateway_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/followups"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/store"
)

// nudgeFixture is a gateway with follow-ups on, alice's session, and a
// nudger over the same database whose clock the test moves.
type nudgeFixture struct {
	*apitest.Fixture
	alice *http.Cookie
	now   time.Time
	n     *followups.Nudger
}

func newNudgeFixture(t *testing.T) *nudgeFixture {
	t.Helper()
	f := &nudgeFixture{Fixture: apitest.New(t, apitest.Options{FollowUps: true}), now: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	f.alice = f.Session(apitest.LocalAlice())
	f.n = &followups.Nudger{DB: f.Db, Plans: &plans.Service{DB: f.Db}, Now: func() time.Time { return f.now }}
	return f
}

func (f *nudgeFixture) add(due string) string {
	f.T.Helper()
	w := f.Do("POST", "/api/follow-ups", `{"title":"Open the PR","owner":"bob","due":"`+due+`","meeting":"Weekly sync"}`, f.alice)
	wantCode(f.T, "add", w, http.StatusCreated)
	return apitest.Decode[followUpJSON](f.T, w).ID
}

func (f *nudgeFixture) sweep() {
	f.T.Helper()
	if err := f.n.Sweep(context.Background()); err != nil {
		f.T.Fatal(err)
	}
}

// nudges are alice's pending plans that nudge her about a follow-up.
func (f *nudgeFixture) nudges() []apitest.PlanJSON {
	f.T.Helper()
	var out []apitest.PlanJSON
	for _, p := range apitest.Decode[[]apitest.PlanJSON](f.T, f.Do("GET", "/api/plans", "", f.alice)) {
		if p.Planned.Action == followups.DoneAction {
			out = append(out, p)
		}
	}
	return out
}

func (f *nudgeFixture) state(id string) string {
	f.T.Helper()
	for _, it := range apitest.Decode[[]followUpJSON](f.T, f.Do("GET", "/api/follow-ups", "", f.alice)) {
		if it.ID == id {
			return it.State
		}
	}
	f.T.Fatalf("no follow-up %s", id)
	return ""
}

// An open item past its due date comes back once in the person's approval
// queue; items not yet due, or done, do not.
func TestFollowUpOverdueIsNudgedOnce(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	overdue := f.add("2026-12-18")
	f.add("2026-12-20") // due today: not overdue yet
	done := f.add("2026-12-10")
	wantCode(t, "done", f.Do("POST", "/api/follow-ups/"+done+"/done", "", f.alice), http.StatusOK)

	f.sweep()
	f.sweep()

	got := f.nudges()
	if len(got) != 1 {
		t.Fatalf("nudges %+v, want one", got)
	}
	p := got[0]
	if p.Planned.Target != overdue || p.State != "pending" || p.Source != plans.SourceFollowUps || p.Planned.TargetName != "Open the PR" || p.Planned.Summary == "" {
		t.Fatalf("nudge %+v", p)
	}
}

// Approving the nudge marks the item done.
func TestFollowUpNudgeApprovedMarksDone(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	id := f.add("2026-12-18")
	f.sweep()
	p := f.nudges()[0]
	wantCode(t, "approve", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusOK)
	if got := f.state(id); got != "done" {
		t.Fatalf("state %q after approving, want done", got)
	}
}

// Declining keeps the item open, and it comes back after NudgeEvery, not
// before.
func TestFollowUpNudgeDeclinedComesBackLater(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	id := f.add("2026-12-18")
	f.sweep()
	wantCode(t, "decline", f.Do("POST", "/api/plans/"+f.nudges()[0].ID+"/reject", "", f.alice), http.StatusOK)
	if got := f.state(id); got != "open" {
		t.Fatalf("state %q after declining, want open", got)
	}

	f.now = f.now.Add(followups.NudgeEvery - time.Hour)
	f.sweep()
	if got := f.nudges(); len(got) != 0 {
		t.Fatalf("nudged again too soon: %+v", got)
	}
	f.now = f.now.Add(2 * time.Hour)
	f.sweep()
	if got := f.nudges(); len(got) != 1 || got[0].Planned.Target != id {
		t.Fatalf("nudges %+v, want one for %s", got, id)
	}
}

// A nudge left undecided is not doubled when NudgeEvery passes.
func TestFollowUpPendingNudgeIsNotDoubled(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	f.add("2026-12-18")
	f.sweep()
	f.now = f.now.Add(2 * followups.NudgeEvery)
	f.sweep()
	if got := f.nudges(); len(got) != 1 {
		t.Fatalf("nudges %+v, want one", got)
	}
}

// Marking the item done on its own takes its nudge out of the queue.
func TestFollowUpDoneWithdrawsItsNudge(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	id := f.add("2026-12-18")
	f.sweep()
	if len(f.nudges()) != 1 {
		t.Fatal("no nudge")
	}
	wantCode(t, "done", f.Do("POST", "/api/follow-ups/"+id+"/done", "", f.alice), http.StatusOK)
	if got := f.nudges(); len(got) != 0 {
		t.Fatalf("nudges %+v after done, want none", got)
	}
}

// Only Tapas proposes a nudge: an agent or a person asking for one through
// the plans route is refused.
func TestFollowUpNudgeCannotBeProposed(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	id := f.add("2026-12-18")
	w := f.Do("POST", "/api/plans", `{"source":"mcp:agent","proposal":{"action":"`+followups.DoneAction+`","target":"`+id+`"}}`, f.alice)
	wantCode(t, "propose", w, http.StatusUnprocessableEntity)
	if got := f.nudges(); len(got) != 0 {
		t.Fatalf("nudges %+v", got)
	}
}

// One question at a time: a person with many overdue items has one nudge
// waiting, and the next comes once that one is decided and NudgeEvery has
// passed, so nudges never fill the approval queue.
func TestFollowUpNudgesOneAtATime(t *testing.T) {
	t.Parallel()
	f := newNudgeFixture(t)
	for range 3 {
		f.add("2026-12-18")
	}
	f.sweep()
	got := f.nudges()
	if len(got) != 1 {
		t.Fatalf("nudges %+v, want one", got)
	}
	first := got[0].Planned.Target
	wantCode(t, "approve", f.Do("POST", "/api/plans/"+got[0].ID+"/approve", "", f.alice), http.StatusOK)
	f.sweep()
	if got := f.nudges(); len(got) != 0 {
		t.Fatalf("nudged again at once: %+v", got)
	}
	f.now = f.now.Add(followups.NudgeEvery + time.Hour)
	f.sweep()
	if got := f.nudges(); len(got) != 1 || got[0].Planned.Target == first {
		t.Fatalf("nudges %+v, want one for another item", got)
	}
}

// The nudge says which app added the item, so text an agent wrote is not
// taken for Tapas's own.
func TestFollowUpNudgeNamesTheAppThatAddedIt(t *testing.T) {
	t.Parallel()
	a := newAgentFixtureWith(t, false, apitest.Options{FollowUps: true})
	wantCode(t, "add with an app token", a.agent("POST", "/api/follow-ups", `{"title":"Open the PR","owner":"bob","due":"2026-12-18"}`), http.StatusCreated)
	n := &followups.Nudger{DB: a.Db, Plans: &plans.Service{DB: a.Db}, Now: func() time.Time { return time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) }}
	if err := n.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := apitest.Decode[[]apitest.PlanJSON](t, a.Do("GET", "/api/plans", "", a.alice))
	if len(list) != 1 || list[0].Planned.Summary != "bob's follow-up was due 2026-12-18. Added by your app pi." {
		t.Fatalf("plans %+v", list)
	}
}

// A nudge made while follow-ups were on can still be approved after they
// are turned off: it only marks the person's own item done.
func TestFollowUpNudgeApprovedWhileOff(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	alice := f.Session(apitest.LocalAlice())
	if err := f.Db.FollowUps().Create(context.Background(), store.FollowUp{ID: "f-1", Person: apitest.LocalAlice(), Title: "Open the PR", Owner: "bob", Due: "2026-12-18", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	n := &followups.Nudger{DB: f.Db, Plans: &plans.Service{DB: f.Db}, Now: func() time.Time { return time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) }}
	if err := n.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := apitest.Decode[[]apitest.PlanJSON](t, f.Do("GET", "/api/plans", "", alice))
	if len(list) != 1 {
		t.Fatalf("plans %+v", list)
	}
	wantCode(t, "approve while off", f.Do("POST", "/api/plans/"+list[0].ID+"/approve", "", alice), http.StatusOK)
	if it, err := f.Db.FollowUps().Get(context.Background(), apitest.LocalAlice(), "f-1"); err != nil || it.State != store.FollowUpDone {
		t.Fatalf("item %+v, %v; want done", it, err)
	}
}
