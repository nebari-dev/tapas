package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// questionJob stores alice's workflow job talk, an installed copy that
// wakes on answers when onAnswer.
func questionJob(t *testing.T, db *store.Store, onAnswer bool) model.Job {
	t.Helper()
	job, err := db.Jobs().CreateWith(context.Background(), model.Actor{Person: "alice"}, &model.Job{
		Namespace: "javo-apps", Name: "talk", Owner: "alice",
		Spec: model.JobSpec{DisplayName: "Talk", Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/talk/v1"}, Command: []string{"run"},
			Parameters: []model.JobParameter{{Name: "key", Type: "string"}, {Name: "status", Type: "string"}, {Name: "topic", Type: "string", Default: "x"}}},
	}, store.JobExtras{Installed: &model.JobInstalled{Workflow: "w-1", Version: 1, OnAnswer: onAnswer}})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func ask(t *testing.T, db *store.Store, job model.Job, person string, due time.Time) model.Question {
	t.Helper()
	q, err := db.Questions().Ask(context.Background(), model.Actor{Person: "alice", Token: "t-run"}, model.Question{
		JobID: job.ID, Owner: job.Owner, Person: person, AskedAs: person, Text: "What is your view?", Choices: []string{"Yes", "No"}, Key: "k-1", DueAt: due,
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestAQuestionIsAskedAnsweredOnceAndAudited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := questionJob(t, db, false)
	q := ask(t, db, job, "bob", time.Time{})
	if q.State != model.QuestionOpen || q.ID == "" || q.CreatedAt.IsZero() {
		t.Fatalf("asked %+v", q)
	}
	open, err := db.Questions().Open(ctx, "bob")
	if err != nil || len(open) != 1 || open[0].ID != q.ID {
		t.Fatalf("open for bob = %+v, %v", open, err)
	}
	if mine, _ := db.Questions().Open(ctx, "carol"); len(mine) != 0 {
		t.Errorf("carol sees %+v", mine)
	}
	got, err := db.Questions().Close(ctx, model.Actor{Person: "bob"}, q.ID, "bob", model.QuestionAnswered, "Yes", "")
	if err != nil || got.State != model.QuestionAnswered || got.Answer != "Yes" || got.AnsweredAt.IsZero() || got.WokeRun != "" {
		t.Fatalf("answered %+v, %v", got, err)
	}
	if _, err := db.Questions().Close(ctx, model.Actor{Person: "bob"}, q.ID, "bob", model.QuestionDeclined, "", ""); !errors.Is(err, store.ErrConflict) {
		t.Errorf("a second answer: %v, want ErrConflict", err)
	}
	if _, err := db.Questions().Close(ctx, model.Actor{Person: "carol"}, q.ID, "carol", model.QuestionAnswered, "No", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("someone else's answer: %v, want ErrNotFound", err)
	}
	events, err := db.Audit().List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, e := range events {
		if e.ObjectKind == "job" && e.ObjectID == job.ID && e.Action != "job.create" {
			actions = append(actions, e.Action+" by "+e.Actor)
		}
	}
	want := map[string]bool{"job.question.ask by alice": true, "job.question.answer by bob": true}
	if len(actions) != len(want) {
		t.Fatalf("audit %v, want %v", actions, want)
	}
	for _, a := range actions {
		if !want[a] {
			t.Errorf("audit has %s", a)
		}
	}
}

// An installed copy with the answer trigger gets a run, started by its
// trigger, for each answer, decline and due date passing; one without it
// gets none.
func TestAnAnswerWakesACopyWithTheAnswerTrigger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, on := range []bool{true, false} {
		db := storetest.New(t)
		job := questionJob(t, db, on)
		q := ask(t, db, job, "bob", time.Time{})
		got, err := db.Questions().Close(ctx, model.Actor{Person: "bob"}, q.ID, "bob", model.QuestionDeclined, "", "")
		if err != nil {
			t.Fatal(err)
		}
		runs, err := db.Jobs().Runs(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !on {
			if got.WokeRun != "" || len(runs) != 0 {
				t.Errorf("no trigger: woke %q, runs %+v", got.WokeRun, runs)
			}
			continue
		}
		if len(runs) != 1 || runs[0].ID != got.WokeRun || runs[0].Trigger != store.TriggerAnswer || runs[0].RequestedAt.IsZero() {
			t.Fatalf("woke %q, runs %+v", got.WokeRun, runs)
		}
		if p := runs[0].Parameters; len(p) != 2 || p["key"] != "k-1" || p["status"] != model.QuestionDeclined {
			t.Errorf("the run's values %v, want the key and status only: answer and topic are not given", p)
		}
		by, err := db.Questions().ByWokeRun(ctx, got.WokeRun)
		if err != nil || by.ID != q.ID {
			t.Errorf("question of the run = %+v, %v", by, err)
		}
	}
}

func TestDueQuestionsGoOverdueAndWake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := questionJob(t, db, true)
	past := ask(t, db, job, "bob", time.Now().Add(-time.Minute))
	later := ask(t, db, job, "bob", time.Now().Add(time.Hour))
	n, err := db.Questions().MarkOverdue(ctx, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("overdue %d, %v", n, err)
	}
	got, err := db.Questions().Get(ctx, past.ID)
	if err != nil || got.State != model.QuestionOverdue || got.WokeRun == "" {
		t.Errorf("past = %+v, %v", got, err)
	}
	if got, _ := db.Questions().Get(ctx, later.ID); got.State != model.QuestionOpen {
		t.Errorf("later = %+v", got)
	}
}

func TestAJobsOpenQuestionsAreCapped(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	job := questionJob(t, db, false)
	for range store.MaxOpenQuestionsPerPerson {
		ask(t, db, job, "bob", time.Time{})
	}
	_, err := db.Questions().Ask(context.Background(), model.Actor{Person: "alice"}, model.Question{
		JobID: job.ID, Owner: job.Owner, Person: "bob", AskedAs: "bob", Text: "One more?",
	})
	if !errors.Is(err, store.ErrLimit) {
		t.Errorf("past the cap: %v, want ErrLimit", err)
	}
}

// Many workflows together cannot bury one person's page: past
// MaxOpenQuestionsOfPerson waiting on them, a new question is refused.
func TestAPersonsOpenQuestionsAreCappedAcrossWorkflows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	var job model.Job
	for i := range store.MaxOpenQuestionsOfPerson {
		if i%store.MaxOpenQuestionsPerPerson == 0 {
			var err error
			job, err = db.Jobs().Create(ctx, model.Actor{Person: "alice"}, &model.Job{
				Namespace: "javo-apps", Name: fmt.Sprintf("talk-%d", i), Owner: "alice",
				Spec: model.JobSpec{Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/talk/v1"}, Command: []string{"run"}},
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		ask(t, db, job, "bob", time.Time{})
	}
	other := questionJob(t, db, false)
	_, err := db.Questions().Ask(ctx, model.Actor{Person: "alice"}, model.Question{JobID: other.ID, Owner: "alice", Person: "bob", AskedAs: "bob", Text: "One more?"})
	if !errors.Is(err, store.ErrLimit) {
		t.Errorf("past bob's cap: %v, want ErrLimit", err)
	}
}

// Deleting the job withdraws its open questions, so they wait on nobody.
func TestDeletingTheJobWithdrawsItsQuestions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	job := questionJob(t, db, true)
	q := ask(t, db, job, "bob", time.Time{})
	if err := db.Jobs().MarkDeleted(ctx, model.Actor{Person: "alice"}, job.ID); err != nil {
		t.Fatal(err)
	}
	if open, _ := db.Questions().Open(ctx, "bob"); len(open) != 0 {
		t.Errorf("open after the delete: %+v", open)
	}
	if got, _ := db.Questions().Get(ctx, q.ID); got.State != model.QuestionWithdrawn {
		t.Errorf("question = %+v", got)
	}
	if _, err := db.Questions().Ask(ctx, model.Actor{Person: "alice"}, model.Question{JobID: job.ID, Owner: "alice", Person: "bob", AskedAs: "bob", Text: "Still there?"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("asking for a deleted job: %v, want ErrNotFound", err)
	}
}
