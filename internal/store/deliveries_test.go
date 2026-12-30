package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// mailGrace is how long the email outbox lets other channels go first;
// signInAge is how recent a person's last sign-in must be to be mailed.
const (
	mailGrace = 2 * time.Minute
	signInAge = 7 * 24 * time.Hour
)

func mailbox(db *store.Store) deliver.Outbox { return db.Deliveries().ByEmail(mailGrace, signInAge) }

// personWith signs in username, with email as their verified address ("" for none).
func personWith(t *testing.T, db *store.Store, username, email string) model.Person {
	t.Helper()
	p, err := db.People(store.IDRange{First: 300000, Last: 399999}).Ensure(context.Background(),
		store.Claims{Issuer: "https://idp.example", Subject: "u-" + username, Username: username, Email: email})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// questionJobNamed stores alice's workflow job name.
func questionJobNamed(t *testing.T, db *store.Store, name string) model.Job {
	t.Helper()
	job, err := db.Jobs().Create(context.Background(), model.Actor{Person: "alice"}, &model.Job{
		Namespace: "javo-apps", Name: name, Owner: "alice",
		Spec: model.JobSpec{DisplayName: name, Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/" + name + "/v1"}, Command: []string{"run"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func take(t *testing.T, box deliver.Outbox, at time.Time) []deliver.Notice {
	t.Helper()
	got, err := box.Take(context.Background(), at, 50)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func sent(t *testing.T, box deliver.Outbox, n deliver.Notice) {
	t.Helper()
	if err := box.Sent(context.Background(), n, "email"); err != nil {
		t.Fatal(err)
	}
}

// A question waits for its person in the outbox: by email only for
// someone with a verified address, after other channels had their turn,
// to one sender at a time, again later when it was not sent, and never
// again once it was.
func TestAQuestionReachesItsPersonOnce(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	carol := personWith(t, db, "carol", "")
	job := questionJob(t, db, false)
	q := ask(t, db, job, bob.Name, time.Time{})
	ask(t, db, job, carol.Name, time.Time{})
	mail := mailbox(db)
	if got := take(t, mail, q.CreatedAt.Add(time.Minute)); len(got) != 0 {
		t.Fatalf("offered before other channels had their turn: %+v", got)
	}
	at := q.CreatedAt.Add(mailGrace)
	got := take(t, mail, at)
	want := deliver.Notice{Kind: deliver.Waiting, Item: "question/" + q.ID, Person: bob.Name, To: "bob@example.com",
		From: "alice's workflow Talk asks:", Words: q.Text, Link: "/questions/" + q.ID}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("offered %+v, want %+v", got, want)
	}
	if again := take(t, mailbox(db), at); len(again) != 0 {
		t.Fatalf("a second sender was offered %+v", again)
	}
	again := take(t, mail, at.Add(time.Minute+time.Second))
	if len(again) != 1 {
		t.Fatalf("not sent, then offered %+v", again)
	}
	sent(t, mail, again[0])
	if later := take(t, mail, at.Add(48*time.Hour)); len(later) != 0 {
		t.Fatalf("sent, then offered %+v", later)
	}
}

// Nothing is offered for a question that ended: answered, overdue or
// withdrawn with its job.
func TestNoNoticeOnceTheQuestionEnded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	job := questionJob(t, db, false)
	answered := ask(t, db, job, bob.Name, time.Time{})
	due := time.Now().Add(72 * time.Hour)
	late := ask(t, db, job, bob.Name, due)
	if _, err := db.Questions().Close(ctx, model.Actor{Person: bob.Name}, answered.ID, bob.Name, model.QuestionAnswered, "Yes", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := db.Questions().MarkOverdue(ctx, due); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	gone := questionJobNamed(t, db, "gone")
	ask(t, db, gone, bob.Name, time.Time{})
	if err := db.Jobs().MarkDeleted(ctx, model.Actor{Person: "alice"}, gone.ID); err != nil {
		t.Fatal(err)
	}
	if got := take(t, mailbox(db), late.CreatedAt.Add(48*time.Hour+mailGrace)); len(got) != 0 {
		t.Fatalf("offered %+v", got)
	}
}

// A notice is deleted once it was due to go before a time, unless it is
// still pending and its item still waits: a question still open keeps its
// notice, for a channel that reaches its person later.
func TestOldNoticesArePrunedButNotWhileTheirItemWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	carol := personWith(t, db, "carol", "")
	job := questionJob(t, db, false)
	open := ask(t, db, job, carol.Name, time.Time{})
	answered := ask(t, db, job, carol.Name, time.Time{})
	if _, err := db.Questions().Close(ctx, model.Actor{Person: carol.Name}, answered.ID, carol.Name, model.QuestionAnswered, "Yes", ""); err != nil {
		t.Fatal(err)
	}
	mailed := ask(t, db, job, bob.Name, time.Time{})
	for _, n := range take(t, mailbox(db), mailed.CreatedAt.Add(mailGrace)) {
		sent(t, mailbox(db), n)
	}
	later := mailed.CreatedAt.Add(31 * 24 * time.Hour)
	if n, err := db.Deliveries().Prune(ctx, later); err != nil || n != 2 {
		t.Fatalf("pruned %d, %v; want the answered and the delivered one", n, err)
	}
	personWith(t, db, "carol", "carol@example.com") // signs in again, now with an address
	got := take(t, mailbox(db), time.Now().Add(mailGrace))
	if len(got) != 1 || got[0].Item != "question/"+open.ID {
		t.Fatalf("offered %+v, want the open question", got)
	}
}

// A question with a due date is reminded once, a day before it, through
// the same outbox; never once it ended or its due date passed, and a
// question without one is not reminded.
func TestAQuestionIsRemindedOnceBeforeItIsDue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	job := questionJob(t, db, false)
	due := time.Now().Add(72 * time.Hour).Truncate(time.Millisecond)
	q := ask(t, db, job, bob.Name, due)
	answered := ask(t, db, job, bob.Name, due)
	last := ask(t, db, job, bob.Name, time.Time{})
	mail := mailbox(db)
	for _, n := range take(t, mail, last.CreatedAt.Add(mailGrace)) {
		sent(t, mail, n)
	}
	if _, err := db.Questions().Close(ctx, model.Actor{Person: bob.Name}, answered.ID, bob.Name, model.QuestionDeclined, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := take(t, mail, due.Add(-24*time.Hour)); len(got) != 0 {
		t.Fatalf("reminded before other channels had their turn: %+v", got)
	}
	got := take(t, mail, due.Add(-24*time.Hour+mailGrace))
	want := deliver.Notice{Kind: deliver.Reminder, Item: "question/" + q.ID, Person: bob.Name, To: "bob@example.com", Words: q.Text, Link: "/questions/" + q.ID, DueAt: due}
	if len(got) != 1 || got[0].Kind != want.Kind || got[0].Item != want.Item || got[0].From != "alice's workflow Talk asks:" || !got[0].DueAt.Equal(due) {
		t.Fatalf("reminded %+v, want %+v", got, want)
	}
	sent(t, mail, got[0])
	if again := take(t, mail, due.Add(-time.Hour)); len(again) != 0 {
		t.Fatalf("reminded twice: %+v", again)
	}

	// One not sent before its due date is dropped.
	late := ask(t, db, job, bob.Name, due)
	for _, n := range take(t, mail, late.CreatedAt.Add(mailGrace)) {
		sent(t, mail, n)
	}
	if got := take(t, mail, due.Add(time.Second)); len(got) != 0 {
		t.Fatalf("reminded after the due date: %+v", got)
	}
}

// A run that succeeds tells its owner when their job asked for it, once,
// with a link to the run; a failed run, or a job that did not ask, tells
// nobody this way.
func TestASucceededRunTellsTheOwnerWhoAskedForIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	alice := personWith(t, db, "alice", "alice@example.com")
	job := func(name string, onSuccess bool) model.Job {
		j, err := db.Jobs().Create(ctx, model.Actor{Person: alice.Name}, &model.Job{
			Namespace: "javo-apps", Name: name, Owner: alice.Name,
			Spec: model.JobSpec{DisplayName: "Report " + name, Template: "lab", Engine: "command", Command: []string{"run"}, Notify: model.JobNotify{OnSuccess: onSuccess}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	record := func(j model.Job, outcome string) model.Run {
		r, err := db.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "manual", Handle: j.Name + "-1", StartTime: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		r.Outcome, r.FinishTime = outcome, time.Now()
		if r, err = db.Jobs().RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		// The controller records a finished run again; it tells once.
		if _, err := db.Jobs().RecordRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	asked := job("asked", true)
	run := record(asked, model.RunOutcomeSucceeded)
	record(job("quiet", false), model.RunOutcomeSucceeded)
	record(job("broken", true), model.RunOutcomeFailed)
	got := take(t, mailbox(db), time.Now().Add(mailGrace+time.Second))
	want := deliver.Notice{Kind: deliver.Info, Item: "run/" + run.ID, Person: alice.Name, To: "alice@example.com",
		Words: "Report asked succeeded.", Link: "/jobs/asked/runs/" + run.ID}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("offered %+v, want %+v", got, want)
	}
}

// A job that succeeds again and again tells its owner at most once every
// deliver.MinGap, as failure notices do.
func TestSuccessNoticesOfOneJobAreSpacedOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	alice := personWith(t, db, "alice", "alice@example.com")
	j, err := db.Jobs().Create(ctx, model.Actor{Person: alice.Name}, &model.Job{
		Namespace: "javo-apps", Name: "often", Owner: alice.Name,
		Spec: model.JobSpec{Template: "lab", Engine: "command", Command: []string{"run"}, Notify: model.JobNotify{OnSuccess: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	var runs []model.Run
	for i, after := range []time.Duration{0, time.Minute, deliver.MinGap - time.Second, deliver.MinGap} {
		r, err := db.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: fmt.Sprintf("often-%d", i), Outcome: model.RunOutcomeSucceeded, FinishTime: start.Add(after)})
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
	}
	got := take(t, mailbox(db), time.Now())
	if len(got) != 2 || got[0].Item != "run/"+runs[0].ID || got[1].Item != "run/"+runs[3].ID {
		t.Fatalf("offered %+v, want the first run and the one %v later", got, deliver.MinGap)
	}
}

// Mail goes only to someone the platform still lets in without a live
// sign-in: whose last sign-in is recent enough, and not revoked since.
func TestMailGoesOnlyToSomeoneStillLetIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	carol := personWith(t, db, "carol", "carol@example.com")
	job := questionJob(t, db, false)
	ask(t, db, job, bob.Name, time.Time{})
	q := ask(t, db, job, carol.Name, time.Time{})
	if err := db.People(store.IDRange{}).Revoked(ctx, carol.Name); err != nil {
		t.Fatal(err)
	}
	if got := take(t, mailbox(db), q.CreatedAt.Add(mailGrace)); len(got) != 1 || got[0].Person != bob.Name {
		t.Fatalf("offered %+v, want bob's only", got)
	}
	if got := take(t, db.Deliveries().ByEmail(mailGrace, time.Millisecond), q.CreatedAt.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("offered %+v to someone whose sign-in is too old", got)
	}
}
