package store_test

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// object is what an audit row says about the thing acted on.
type object struct{ name, id, namespace, owner string }

func appObject(a model.App) object { return object{a.Name, a.ID, a.Namespace, a.Owner} }
func jobObject(j model.Job) object { return object{j.Name, j.ID, j.Namespace, j.Owner} }

// Every method that changes data on behalf of an actor leaves exactly one
// audit row naming the actor, the action and the object: for apps and jobs,
// short names repeat across owners, so the row also carries the row id,
// namespace and owner.
func TestWriteAudited(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	var app model.App
	var job model.Job
	var run model.Run
	tpl := model.Template{Name: "lab", Source: "admin", Spec: model.TemplateSpec{
		DisplayName: "Lab", Kind: "jupyterlab", Image: "registry.example.com/lab:1", Port: 8888,
	}}
	steps := []struct {
		action, kind string
		do           func() (object, error)
	}{
		{"app.create", "app", func() (object, error) {
			var err error
			app, err = s.Apps().Create(ctx, alice, newApp("alice", "lab"))
			return appObject(app), err
		}},
		{"app.update", "app", func() (object, error) {
			_, err := s.Apps().UpdateSpec(ctx, alice, app.ID, 1, func(a *model.App) error { a.Size = "large"; return nil })
			return appObject(app), err
		}},
		{"app.delete", "app", func() (object, error) { return appObject(app), s.Apps().MarkDeleted(ctx, alice, app.ID) }},
		{"app.purge", "app", func() (object, error) { return appObject(app), s.Apps().Purge(ctx, alice, app.ID) }},
		{"job.create", "job", func() (object, error) {
			var err error
			job, err = s.Jobs().Create(ctx, alice, newJob("alice", "nightly"))
			return jobObject(job), err
		}},
		{"job.update", "job", func() (object, error) {
			_, err := s.Jobs().UpdateSpec(ctx, alice, job.ID, 1, func(j *model.Job) error { j.Spec.Kernel = "k"; return nil })
			return jobObject(job), err
		}},
		{"job.run", "job", func() (object, error) {
			var err error
			run, err = s.Jobs().RequestRun(ctx, alice, job.ID, nil)
			return jobObject(job), err
		}},
		{"job.cancel", "job", func() (object, error) { return jobObject(job), s.Jobs().RequestCancel(ctx, alice, run.ID) }},
		{"job.delete", "job", func() (object, error) { return jobObject(job), s.Jobs().MarkDeleted(ctx, alice, job.ID) }},
		{"job.purge", "job", func() (object, error) { return jobObject(job), s.Jobs().Purge(ctx, alice, job.ID) }},
		{"template.put", "template", func() (object, error) {
			_, err := s.Templates().Put(ctx, alice, tpl, 0)
			return object{name: "lab"}, err
		}},
		{"template.delete", "template", func() (object, error) { return object{name: "lab"}, s.Templates().Delete(ctx, alice, "lab") }},
		{"account.put", "account", func() (object, error) {
			return object{name: "bob"}, s.LocalAccounts().Put(ctx, alice, store.LocalAccount{Username: "bob", Hash: "h"})
		}},
		{"account.delete", "account", func() (object, error) { return object{name: "bob"}, s.LocalAccounts().Delete(ctx, alice, "bob") }},
		{"session.create", "person", func() (object, error) {
			return object{name: "alice"}, s.Sessions().Create(ctx, alice, uiSession("ui1", "alice", t0.Add(time.Hour)))
		}},
		{"session.delete", "person", func() (object, error) { return object{name: "alice"}, s.Sessions().Delete(ctx, alice, "ui1") }},
		{"group.create", "group", func() (object, error) {
			_, err := s.Groups(store.IDRange{First: 200000, Last: 200100}).Ensure(ctx, alice, "data")
			return object{name: "data"}, err
		}},
	}
	for _, step := range steps {
		before := auditCount(t, s)
		want, err := step.do()
		if err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		events, _ := s.Audit().List(ctx, 100)
		if len(events) != before+1 {
			t.Fatalf("%s left %d audit rows, want 1", step.action, len(events)-before)
		}
		e := events[0]
		got := object{e.ObjectName, e.ObjectID, e.ObjectNamespace, e.ObjectOwner}
		if e.Action != step.action || e.ObjectKind != step.kind || got != want || e.Actor != "alice" || !e.Allowed || e.At.IsZero() {
			t.Errorf("%s audit row = %+v, want object %+v", step.action, e, want)
		}
	}
}

// In per-user namespace mode alice and bob may both have an app named lab.
// When someone else (an admin, the controller) removes bob's, the log must
// say it was bob's.
func TestAuditTellsApartSameNamedAppsOfDifferentOwners(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	var bobs model.App
	for _, owner := range []string{"alice", "bob"} {
		a := newApp(owner, "lab")
		a.Namespace = "javo-" + owner
		created, err := s.Apps().Create(ctx, model.Actor{Person: owner}, a)
		if err != nil {
			t.Fatal(err)
		}
		bobs = created
	}
	if err := s.Apps().MarkDeleted(ctx, model.Actor{Person: "admin"}, bobs.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Apps().Purge(ctx, model.Actor{System: model.SystemController}, bobs.ID); err != nil {
		t.Fatal(err)
	}
	events, _ := s.Audit().List(ctx, 2)
	for _, e := range events {
		if got := (object{e.ObjectName, e.ObjectID, e.ObjectNamespace, e.ObjectOwner}); got != appObject(bobs) {
			t.Errorf("%s by %s names %+v, want bob's app %+v", e.Action, e.Actor, got, appObject(bobs))
		}
	}
}

func TestAuditNamesTheActorAndHowTheyActed(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	for i, a := range []model.Actor{
		{Person: "alice", Token: "tok1"}, {Person: "alice"}, {System: model.SystemController},
	} {
		if _, err := s.Templates().Put(ctx, a, model.Template{Name: "t", Source: "admin", Spec: model.TemplateSpec{
			DisplayName: "T", Kind: "jupyterlab", Image: "registry.example.com/t:1", Port: 1,
		}}, int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	events, _ := s.Audit().List(ctx, 10)
	got := [][2]string{{events[2].Actor, events[2].Via}, {events[1].Actor, events[1].Via}, {events[0].Actor, events[0].Via}}
	want := [][2]string{{"alice", "token:tok1"}, {"alice", "session"}, {model.SystemController, "system"}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d actor/via = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestAuditRecordsDeniedActions(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	err := s.Audit().Append(ctx, store.AuditEvent{Actor: "bob", Via: "session", Action: "app.open", ObjectKind: "app", ObjectName: "lab", Allowed: false})
	if err != nil {
		t.Fatal(err)
	}
	events, _ := s.Audit().List(ctx, 10)
	if len(events) != 1 || events[0].Allowed || events[0].Actor != "bob" {
		t.Fatalf("events = %+v", events)
	}
}

// A write and its audit row commit together or not at all.
func TestFailedAuditRollsBackTheWrite(t *testing.T) {
	s := storetest.New(t)
	if _, err := s.Templates().Put(ctx, alice, model.Template{Name: "first", Source: "admin", Spec: model.TemplateSpec{
		DisplayName: "T", Kind: "jupyterlab", Image: "registry.example.com/t:1", Port: 1,
	}}, 0); err != nil {
		t.Fatal(err)
	}
	events, _ := s.Audit().List(ctx, 1)
	store.ForceNextIDs(t, events[0].ID) // the next audit row reuses an id: its insert fails
	_, err := s.Templates().Put(ctx, alice, model.Template{Name: "second", Source: "admin", Spec: model.TemplateSpec{
		DisplayName: "T", Kind: "jupyterlab", Image: "registry.example.com/t:1", Port: 1,
	}}, 0)
	if err == nil {
		t.Fatal("Put succeeded although its audit row could not be written")
	}
	if _, err := s.Templates().Get(ctx, "second"); err != store.ErrNotFound {
		t.Fatalf("the write survived its failed audit row: %v", err)
	}
}

func TestFailedWriteLeavesNoAuditRowAndNoChange(t *testing.T) {
	t.Parallel()
	s, _ := startedStore(t)
	app := createApp(t, s, "alice", "lab")
	drain(s)
	before := auditCount(t, s)
	_, err := s.Apps().UpdateSpec(ctx, alice, app.ID, app.Version, func(*model.App) error { return context.Canceled })
	if err == nil {
		t.Fatal("expected the callback error")
	}
	if auditCount(t, s) != before {
		t.Error("a failed update wrote an audit row")
	}
	requireNoChange(t, s, "a failed update")
}

// seedAudit appends 450 events, one a second, except that the 48th to the
// 52nd newest share one millisecond, so pages of 50 split them. Ids do not
// follow time, and rows are not written in time order. It returns the events
// newest first by (at, id).
func seedAudit(t *testing.T, s *store.Store) []store.AuditEvent {
	t.Helper()
	const n = 450
	events := make([]store.AuditEvent, n)
	for i := range events { // i counts from the newest
		second := n - i
		if i >= 47 && i < 52 {
			second = n - 47
		}
		events[i] = store.AuditEvent{
			ID: fmt.Sprintf("%03d", i*7%n), At: t0.Add(time.Duration(second) * time.Second),
			Actor: []string{"alice", "bob", "system:cli"}[i%3], Via: "session",
			Action:     []string{"app.create", "app.delete"}[i/3%2],
			ObjectKind: []string{"app", "job"}[i/6%2], ObjectName: "lab",
			ObjectID: fmt.Sprintf("o%d", i/12%4), Allowed: i%5 != 0,
		}
	}
	for i := range events {
		if err := s.Audit().Append(ctx, events[i*11%n]); err != nil {
			t.Fatal(err)
		}
	}
	slices.SortFunc(events, func(a, b store.AuditEvent) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID))
	})
	return events
}

func auditIDs(events []store.AuditEvent) []string {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	return ids
}

// pageThrough reads every page of size limit, each after the last row of the
// one before, until a page comes back empty.
func pageThrough(t *testing.T, s *store.Store, f store.AuditFilter, limit int) []string {
	t.Helper()
	ids := []string{}
	var after store.AuditCursor
	for range 1000 {
		page, err := s.Audit().Page(ctx, f, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) > limit {
			t.Fatalf("a page of %d rows, want at most %d", len(page), limit)
		}
		if len(page) == 0 {
			return ids
		}
		ids = append(ids, auditIDs(page)...)
		last := page[len(page)-1]
		after = store.AuditCursor{At: last.At, ID: last.ID}
	}
	t.Fatal("paging never ended")
	return nil
}

func TestAuditPageReturnsEveryMatchOnceNewestFirst(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	events := seedAudit(t, s)
	yes, no := true, false
	from, to := events[300].At, events[100].At // both are the time of a row
	tied := events[49].At
	for _, tc := range []struct {
		name   string
		filter store.AuditFilter
		match  func(store.AuditEvent) bool
		want   int
	}{
		{"no filter", store.AuditFilter{}, func(store.AuditEvent) bool { return true }, 450},
		{"action", store.AuditFilter{Action: "app.delete"}, func(e store.AuditEvent) bool { return e.Action == "app.delete" }, 225},
		{"actor", store.AuditFilter{Actor: "bob"}, func(e store.AuditEvent) bool { return e.Actor == "bob" }, 150},
		{"object kind", store.AuditFilter{ObjectKind: "job"}, func(e store.AuditEvent) bool { return e.ObjectKind == "job" }, 222},
		{"object id", store.AuditFilter{ObjectID: "o2"}, func(e store.AuditEvent) bool { return e.ObjectID == "o2" }, 108},
		{"allowed", store.AuditFilter{Allowed: &yes}, func(e store.AuditEvent) bool { return e.Allowed }, 360},
		{"refused", store.AuditFilter{Allowed: &no}, func(e store.AuditEvent) bool { return !e.Allowed }, 90},
		{"from is inclusive", store.AuditFilter{From: from}, func(e store.AuditEvent) bool { return !e.At.Before(from) }, 301},
		{"to is exclusive", store.AuditFilter{To: to}, func(e store.AuditEvent) bool { return e.At.Before(to) }, 349},
		{"from a shared millisecond", store.AuditFilter{From: tied}, func(e store.AuditEvent) bool { return !e.At.Before(tied) }, 52},
		{"to a shared millisecond", store.AuditFilter{To: tied}, func(e store.AuditEvent) bool { return e.At.Before(tied) }, 398},
		{
			"every field",
			store.AuditFilter{Action: "app.delete", Actor: "bob", ObjectKind: "job", ObjectID: "o2", Allowed: &yes, From: from, To: to},
			func(e store.AuditEvent) bool {
				return e.Action == "app.delete" && e.Actor == "bob" && e.ObjectKind == "job" && e.ObjectID == "o2" &&
					e.Allowed && !e.At.Before(from) && e.At.Before(to)
			},
			3,
		},
		{"nothing matches", store.AuditFilter{Action: "app.delete", Actor: "carol"}, func(store.AuditEvent) bool { return false }, 0},
		{"an empty range", store.AuditFilter{From: from, To: from}, func(store.AuditEvent) bool { return false }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []string{}
			for _, e := range events {
				if tc.match(e) {
					want = append(want, e.ID)
				}
			}
			if len(want) != tc.want {
				t.Fatalf("the seed has %d matching events, want %d", len(want), tc.want)
			}
			for _, limit := range []int{50, 7} {
				if got := pageThrough(t, s, tc.filter, limit); !slices.Equal(got, want) {
					t.Errorf("pages of %d returned %d ids %v\nwant %d ids %v", limit, len(got), got, len(want), want)
				}
			}
		})
	}
}

// Events keep arriving while someone reads back: the older ones still come
// once each.
func TestAuditPageIsNotMovedByEventsWrittenBetweenPages(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{7, 50} {
		t.Run(fmt.Sprintf("pages of %d", limit), func(t *testing.T) {
			s := storetest.New(t)
			events := seedAudit(t, s)
			got := []string{}
			var after store.AuditCursor
			for i := range 1000 {
				page, err := s.Audit().Page(ctx, store.AuditFilter{}, after, limit)
				if err != nil {
					t.Fatal(err)
				}
				if len(page) == 0 {
					break
				}
				got = append(got, auditIDs(page)...)
				last := page[len(page)-1]
				after = store.AuditCursor{At: last.At, ID: last.ID}
				newer := store.AuditEvent{ID: fmt.Sprintf("new%d", i), At: events[0].At.Add(time.Duration(i+1) * time.Second)}
				if err := s.Audit().Append(ctx, newer); err != nil {
					t.Fatal(err)
				}
			}
			if want := auditIDs(events); !slices.Equal(got, want) {
				t.Errorf("paging returned %d ids %v\nwant %d ids %v", len(got), got, len(want), want)
			}
		})
	}
}

func TestAuditPageReturnsWholeEvents(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	want := store.AuditEvent{
		ID: "e1", At: t0, Actor: "alice", Via: "token:tok1", Action: "app.open", ObjectKind: "app", ObjectName: "lab",
		ObjectID: "a1", ObjectNamespace: "javo-bob", ObjectOwner: "bob", Allowed: true, Detail: []byte(`{"k":1}`),
	}
	if err := s.Audit().Append(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Audit().Page(ctx, store.AuditFilter{}, store.AuditCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || fmt.Sprintf("%+v", got[0]) != fmt.Sprintf("%+v", want) {
		t.Errorf("Page = %+v, want one event %+v", got, want)
	}
}

// Rows hold whole milliseconds. A range bound between two of them keeps the
// rows on its own side, and a cursor made from the time an event was appended
// with still names that event's row.
func TestAuditPageComparesTimesFinerThanAMillisecond(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	const us = time.Microsecond
	// Stored as 0 ms: a, b, c. Stored as 1 ms: d.
	for _, e := range []store.AuditEvent{
		{ID: "a", At: t0}, {ID: "b", At: t0.Add(400 * us)}, {ID: "c", At: t0.Add(900 * us)}, {ID: "d", At: t0.Add(1000 * us)},
	} {
		if err := s.Audit().Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		filter store.AuditFilter
		after  store.AuditCursor
		want   []string
	}{
		{"from between two milliseconds", store.AuditFilter{From: t0.Add(500 * us)}, store.AuditCursor{}, []string{"d"}},
		{"to between two milliseconds", store.AuditFilter{To: t0.Add(500 * us)}, store.AuditCursor{}, []string{"c", "b", "a"}},
		{"from a nanosecond past a row", store.AuditFilter{From: t0.Add(1)}, store.AuditCursor{}, []string{"d"}},
		{"to a nanosecond past a row", store.AuditFilter{To: t0.Add(1)}, store.AuditCursor{}, []string{"c", "b", "a"}},
		{"cursor at the time the event was appended with", store.AuditFilter{}, store.AuditCursor{At: t0.Add(400 * us), ID: "b"}, []string{"a"}},
		{"cursor later than to", store.AuditFilter{To: t0.Add(500 * us)}, store.AuditCursor{At: t0.Add(1000 * us), ID: "d"}, []string{"c", "b", "a"}},
		{"cursor earlier than to", store.AuditFilter{To: t0.Add(1000 * us)}, store.AuditCursor{At: t0, ID: "c"}, []string{"b", "a"}},
		{"cursor with an id and no time", store.AuditFilter{}, store.AuditCursor{ID: "a"}, []string{}},
		{"cursor with a time and no id", store.AuditFilter{}, store.AuditCursor{At: t0.Add(1000 * us)}, []string{"c", "b", "a"}},
		{"cursor in the millisecond to excludes", store.AuditFilter{To: t0.Add(1000 * us)}, store.AuditCursor{At: t0.Add(1000 * us), ID: "z"}, []string{"c", "b", "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.Audit().Page(ctx, tc.filter, tc.after, 10)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(auditIDs(got), tc.want) {
				t.Errorf("ids = %v, want %v", auditIDs(got), tc.want)
			}
		})
	}
}
