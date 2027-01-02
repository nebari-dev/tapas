package store_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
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

// take is everything box offers the email channel at at.
func take(t *testing.T, box deliver.Outbox, at time.Time) []deliver.Notice {
	t.Helper()
	var got []deliver.Notice
	for {
		ns, err := box.Next(context.Background(), "email", at)
		if err != nil {
			t.Fatal(err)
		}
		if len(ns) == 0 {
			return got
		}
		got = append(got, ns...)
	}
}

func sent(t *testing.T, box deliver.Outbox, n deliver.Notice) {
	t.Helper()
	if err := box.Sent(context.Background(), "email", []deliver.Notice{n}); err != nil {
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
		From: "alice's workflow Talk", Words: q.Text, Link: "/questions/" + q.ID}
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

// A notice is deleted once it was due to go before a time, unless its
// question is still open: one pending is there for a channel that reaches
// its person later, and one delivered is not queued again.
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
	if n, err := db.Deliveries().Prune(ctx, later); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v; want the answered one", n, err)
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
	if len(got) != 1 || got[0].Kind != want.Kind || got[0].Item != want.Item || got[0].From != "alice's workflow Talk" || !got[0].DueAt.Equal(due) {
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
// with a link to the run; one that failed tells them unless the job asks not
// to. A job that did not ask to hear of success tells nobody of it.
func TestAnEndedRunTellsTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	alice := personWith(t, db, "alice", "alice@example.com")
	job := func(name string, notify model.JobNotify) model.Job {
		j, err := db.Jobs().Create(ctx, model.Actor{Person: alice.Name}, &model.Job{
			Namespace: "javo-apps", Name: name, Owner: alice.Name,
			Spec: model.JobSpec{DisplayName: "Report " + name, Template: "lab", Engine: "command", Command: []string{"run"}, Notify: notify},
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
	off := false
	asked := record(job("asked", model.JobNotify{OnSuccess: true}), model.RunOutcomeSucceeded)
	record(job("quiet", model.JobNotify{}), model.RunOutcomeSucceeded)
	broken := record(job("broken", model.JobNotify{}), model.RunOutcomeFailed)
	slow := record(job("slow", model.JobNotify{OnSuccess: true}), model.RunOutcomeTimedOut)
	record(job("hushed", model.JobNotify{OnFailure: &off}), model.RunOutcomeFailed)
	record(job("stopped", model.JobNotify{OnSuccess: true}), model.RunOutcomeCancelled)
	got := take(t, mailbox(db), time.Now().Add(mailGrace+time.Second))
	want := []deliver.Notice{
		{Kind: deliver.Info, Item: "run/" + asked.ID, Words: "Report asked succeeded.", Link: "/jobs/asked/runs/" + asked.ID},
		{Kind: deliver.Failed, Item: "run/" + broken.ID, Words: "Report broken failed.", Link: "/jobs/broken/runs/" + broken.ID},
		{Kind: deliver.Failed, Item: "run/" + slow.ID, Words: "Report slow failed.", Link: "/jobs/slow/runs/" + slow.ID},
	}
	for i := range want {
		want[i].Person, want[i].To = alice.Name, "alice@example.com"
	}
	byItem := func(a, b deliver.Notice) int { return strings.Compare(a.Item, b.Item) }
	slices.SortFunc(got, byItem)
	slices.SortFunc(want, byItem)
	if !slices.Equal(got, want) {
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
	var runs []model.Run
	for i, later := range []time.Duration{0, time.Minute, deliver.MinGap - 2*time.Minute, time.Minute} {
		pass(t, db, later)
		r, err := db.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: fmt.Sprintf("often-%d", i), Outcome: model.RunOutcomeSucceeded, FinishTime: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
	}
	got := take(t, mailbox(db), time.Now().Add(mailGrace))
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

// A failure is told also right after a success: only notices that say the
// same are spaced out.
func TestAFailureRightAfterASuccessIsTold(t *testing.T) {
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
	for i, outcome := range []string{model.RunOutcomeSucceeded, model.RunOutcomeFailed, model.RunOutcomeFailed} {
		if _, err := db.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: fmt.Sprintf("often-%d", i), Outcome: outcome, FinishTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	got := take(t, mailbox(db), time.Now().Add(mailGrace))
	slices.SortFunc(got, func(a, b deliver.Notice) int { return strings.Compare(string(b.Kind), string(a.Kind)) })
	if len(got) != 2 || got[0].Kind != deliver.Info || got[1].Kind != deliver.Failed {
		t.Fatalf("offered %+v, want the success and the first failure", got)
	}
}

// Each channel waits on its own after it failed: while Slack refuses a
// notice again and again, email is still offered it on time.
func TestOneChannelsFailuresDoNotDelayAnother(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	q := ask(t, db, questionJob(t, db, false), bob.Name, time.Time{})
	// The outbox's claims and waits are the same whatever lists it.
	box := db.Deliveries().ByEmail(0, signInAge)
	at := q.CreatedAt
	for _, wait := range []time.Duration{0, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute} {
		at = at.Add(wait + time.Millisecond)
		if ns, err := box.Next(ctx, "slack", at); err != nil || len(ns) != 1 {
			t.Fatalf("slack was offered %+v, %v", ns, err)
		}
	}
	if ns, err := box.Next(ctx, "email", at); err != nil || len(ns) != 0 {
		t.Fatalf("email was offered %+v, %v while slack was sending it", ns, err)
	}
	if ns, err := box.Next(ctx, "email", at.Add(time.Minute+time.Millisecond)); err != nil || len(ns) != 1 {
		t.Fatalf("email was offered %+v, %v once slack had failed", ns, err)
	}
}

// What waits for one person goes to them together, and nobody else's with it;
// each message is claimed only as it is sent, so what comes later is free.
func TestWhatWaitsForOnePersonGoesTogether(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	carol := personWith(t, db, "carol", "carol@example.com")
	job := questionJob(t, db, false)
	ask(t, db, job, bob.Name, time.Time{})
	ask(t, db, job, carol.Name, time.Time{})
	last := ask(t, db, job, bob.Name, time.Time{})
	at := last.CreatedAt.Add(mailGrace)
	first, err := mailbox(db).Next(ctx, "email", at)
	if err != nil || len(first) != 2 || first[0].Person != bob.Name || first[1].Person != bob.Name {
		t.Fatalf("offered %+v, %v, want bob's two", first, err)
	}
	if other, err := mailbox(db).Next(ctx, "another", at); err != nil || len(other) != 1 || other[0].Person != carol.Name {
		t.Fatalf("another channel was offered %+v, %v, want carol's, which nobody is sending", other, err)
	}
}

// Nobody is mailed who switched these mails off, until they switch them on.
func TestNobodyIsMailedWhoSwitchedItOff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	q := ask(t, db, questionJob(t, db, false), bob.Name, time.Time{})
	people := db.People(store.IDRange{})
	if got, err := people.NoticeSettings(ctx, bob.Name); err != nil || got != (store.NoticeSettings{Mail: true, SlackRuns: true}) {
		t.Fatalf("starts as %+v, %v", got, err)
	}
	set := func(mail bool) {
		if err := people.SetNoticeSettings(ctx, model.Actor{Person: bob.Name}, bob.Name, store.NoticeSettings{Mail: mail, SlackRuns: true}); err != nil {
			t.Fatal(err)
		}
	}
	set(false)
	personWith(t, db, "bob", "bob@example.com") // signing in again keeps it off
	if got, err := people.NoticeSettings(ctx, bob.Name); err != nil || got.Mail || !got.SlackRuns {
		t.Fatalf("switched off, then %+v, %v", got, err)
	}
	if got := take(t, mailbox(db), q.CreatedAt.Add(mailGrace)); len(got) != 0 {
		t.Fatalf("offered %+v", got)
	}
	set(true)
	if got := take(t, mailbox(db), q.CreatedAt.Add(mailGrace)); len(got) != 1 {
		t.Fatalf("switched on, then offered %+v", got)
	}
}

// A question asked before the outbox, or by the version before serving beside
// this one, is in no outbox: it still goes to its person in Slack, once, as
// it did before, and nobody is mailed or reminded of it.
func TestAQuestionFromBeforeTheOutboxGoesToSlackOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	conn := createConnector(t, db, "slack")
	if _, err := db.ConnectorConnections().Put(ctx, model.Actor{Person: bob.Name}, store.ConnectorConnection{
		ConnectorID: conn.ID, Subject: bob.Name, ConnectedBy: bob.Name, Resource: conn.URL, AccountTeam: "T0001", AccountUser: "U0002",
	}, conn.SignInBinding(), sealedTokens("a", "r")); err != nil {
		t.Fatal(err)
	}
	job := questionJob(t, db, false)
	due := time.Now().Add(72 * time.Hour)
	shown := ask(t, db, job, bob.Name, due)
	q := ask(t, db, job, bob.Name, due)
	if err := db.MigrateDownTo(ctx, 78); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if first, err := db.SlackQuestions().ToPost(ctx, shown.ID, time.Now(), time.Minute); err != nil || !first {
		t.Fatal(first, err)
	}
	if err := db.SlackQuestions().Posted(ctx, store.SlackCard{Question: shown.ID, Channel: "D0001", TS: "ts-1"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.Deliveries().QueueOld(ctx, conn, "T0001", 20); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []time.Time{time.Now().Add(mailGrace), due.Add(-time.Hour)} {
		if got := take(t, mailbox(db), at); len(got) != 0 {
			t.Fatalf("to be mailed: %+v", got)
		}
	}
	got := take(t, db.Deliveries().BySlack(conn, "T0001"), due.Add(-time.Hour))
	if len(got) != 1 || got[0].Item != "question/"+q.ID || got[0].Kind != deliver.Waiting || got[0].To != "U0002" || got[0].From != "alice's workflow Talk" {
		t.Fatalf("to Slack: %+v, want the one without a card", got)
	}
}

// A version before the outbox that answers a question knows nothing of its
// notices: none is offered all the same.
func TestNoNoticeOnceTheVersionBeforeEndedTheQuestion(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	bob := personWith(t, db, "bob", "bob@example.com")
	q := ask(t, db, questionJob(t, db, false), bob.Name, time.Now().Add(72*time.Hour))
	storetest.Exec(t, db, "UPDATE workflow_questions SET state = 'answered' WHERE id = ?", q.ID)
	if got := take(t, mailbox(db), q.CreatedAt.Add(71*time.Hour)); len(got) != 0 {
		t.Fatalf("offered %+v", got)
	}
}

// pass has d go by, for all the outbox knows.
func pass(t *testing.T, db *store.Store, d time.Duration) {
	t.Helper()
	ms := d.Milliseconds()
	storetest.Exec(t, db, "UPDATE job_notices SET told_at = told_at - ?, succeeded_at = succeeded_at - ?", ms, ms)
	storetest.Exec(t, db, "UPDATE deliveries SET send_at = send_at - ?, held_until = held_until - ?", ms, ms)
	storetest.Exec(t, db, "UPDATE delivery_tries SET held_until = held_until - ?", ms)
}

// runsOf records a run of j every gap, one per outcome, and answers the
// notices that waited for alice by mail, in order, as if it were looked for
// after every run.
func runsOf(t *testing.T, db *store.Store, j model.Job, gap time.Duration, outcomes ...string) []string {
	t.Helper()
	box := db.Deliveries().ByEmail(0, 365*24*time.Hour)
	var told []string
	for i, outcome := range outcomes {
		if i > 0 {
			pass(t, db, gap)
		}
		if _, err := db.Jobs().RecordRun(context.Background(), model.Run{JobID: j.ID, Trigger: "schedule", Handle: fmt.Sprintf("%s-%d", j.Name, i), Outcome: outcome, FinishTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
		// What a job keeps of its runs must not matter.
		storetest.Exec(t, db, "DELETE FROM job_runs WHERE job_id = ?", j.ID)
		for _, n := range take(t, box, time.Now()) {
			sent(t, box, n)
			told = append(told, n.Words)
		}
	}
	return told
}

// reportJob is a new person's job Report.
func reportJob(t *testing.T, db *store.Store, notify model.JobNotify) model.Job {
	t.Helper()
	alice := personWith(t, db, "alice", "alice@example.com")
	j, err := db.Jobs().Create(context.Background(), model.Actor{Person: alice.Name}, &model.Job{
		Namespace: "javo-apps", Name: "report", Owner: alice.Name,
		Spec: model.JobSpec{DisplayName: "Report", Template: "lab", Engine: "command", Command: []string{"run"}, Notify: notify},
	})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// An owner is told when their job starts to fail, then rarely while it goes
// on, with how many runs failed since, and once when it works again.
func TestAFailingJobTellsWhenItStartsThenRarely(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	j := reportJob(t, db, model.JobNotify{})
	var outcomes []string
	for range 49 { // every 10 minutes for 8 hours
		outcomes = append(outcomes, model.RunOutcomeFailed)
	}
	outcomes = append(outcomes, model.RunOutcomeSucceeded, model.RunOutcomeSucceeded)
	got := runsOf(t, db, j, 10*time.Minute, outcomes...)
	want := []string{
		"Report failed.",
		"Report keeps failing: 24 runs failed since the last notice.",
		"Report keeps failing: 24 runs failed since the last notice.",
		"Report works again.",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
}

// A job that fails and works in turns is not told of each time: a failure
// soon after the last one told waits, and is dropped if the job works again
// meanwhile; one that lasts is told then, without another run.
func TestAJobThatFailsInTurnsIsToldRarely(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	j := reportJob(t, db, model.JobNotify{})
	var outcomes []string
	for range 60 { // a minute each, for 2 hours
		outcomes = append(outcomes, model.RunOutcomeFailed, model.RunOutcomeSucceeded)
	}
	got := runsOf(t, db, j, time.Minute, append(outcomes, model.RunOutcomeFailed)...)
	if want := []string{"Report failed.", "Report works again."}; !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
	box := db.Deliveries().ByEmail(0, 365*24*time.Hour)
	if early := take(t, box, time.Now().Add(deliver.RepeatEvery-2*time.Hour-time.Minute)); len(early) != 0 {
		t.Fatalf("told early: %+v", early)
	}
	late := take(t, box, time.Now().Add(deliver.RepeatEvery-2*time.Hour))
	if len(late) != 1 || late[0].Words != "Report keeps failing: 60 runs failed since the last notice." {
		t.Fatalf("told %+v of the failure that lasts", late)
	}
}

// A notice about a run that reached nobody is dropped: whoever connects a
// channel later hears of what is so now, not of every run since.
func TestANoticeAboutARunGoesStale(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	j := reportJob(t, db, model.JobNotify{OnSuccess: true})
	for i := range 48 {
		pass(t, db, 30*time.Minute)
		if _, err := db.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: fmt.Sprintf("r-%d", i), Outcome: model.RunOutcomeFailed, FinishTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if got := take(t, mailbox(db), time.Now().Add(15*time.Minute)); len(got) != 1 {
		t.Fatalf("offered %d notices, want the latest: %+v", len(got), got)
	}
}

// What the platform learns of late, as after its controller was down, is told
// all the same: its age counts from then. Many at once are told as one.
func TestAFailureLearnedOfLateIsTold(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	j := reportJob(t, db, model.JobNotify{})
	ended := time.Now().Add(-48 * time.Hour)
	for i := range 20 {
		if _, err := db.Jobs().RecordRun(context.Background(), model.Run{JobID: j.ID, Trigger: "schedule", Handle: fmt.Sprintf("r-%d", i), Outcome: model.RunOutcomeFailed, FinishTime: ended.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := take(t, mailbox(db), time.Now().Add(mailGrace)); len(got) != 1 || got[0].Words != "Report failed." {
		t.Fatalf("offered %+v, want the failure once", got)
	}
}

// Nobody is told of the runs of a job that was deleted: neither what waited,
// though the run itself is no longer kept, nor a run that ends after it.
func TestADeletedJobTellsNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	j := reportJob(t, db, model.JobNotify{OnSuccess: true})
	record := func(handle, outcome string) {
		t.Helper()
		if _, err := db.Jobs().RecordRun(ctx, model.Run{JobID: j.ID, Trigger: "schedule", Handle: handle, Outcome: outcome, FinishTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	record("r-1", model.RunOutcomeFailed)
	storetest.Exec(t, db, "DELETE FROM job_runs WHERE job_id = ?", j.ID)
	if err := db.Jobs().MarkDeleted(ctx, model.Actor{Person: j.Owner}, j.ID); err != nil {
		t.Fatal(err)
	}
	if got := take(t, mailbox(db), time.Now().Add(mailGrace)); len(got) != 0 {
		t.Fatalf("offered %+v", got)
	}
	record("r-2", model.RunOutcomeSucceeded)
	if got := take(t, mailbox(db), time.Now().Add(mailGrace)); len(got) != 0 {
		t.Fatalf("offered %+v of a run that ended after", got)
	}
}
