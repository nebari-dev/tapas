package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// TriggerAnswer is the trigger of a run an answer started: an installed
// workflow copy with the answer trigger runs again when a question it asked
// is answered, declined or passes its due date.
const TriggerAnswer = "answer"

// The most open questions one job may have, in all and for one person,
// and the most one person may have waiting from all jobs: a workflow that
// asks in a loop fills its own cap, and many workflows together cannot
// bury a person's page.
const (
	MaxOpenQuestionsPerJob    = 50
	MaxOpenQuestionsPerPerson = 10
	MaxOpenQuestionsOfPerson  = 100
)

// maxListed bounds what one read of a person's questions returns.
const maxListed = 200

// Questions is the workflow_questions table: what jobs' runs asked people,
// and how each question ended.
type Questions struct{ s *Store }

// Questions returns the workflow_questions table.
func (s *Store) Questions() *Questions { return &Questions{s} }

// Ask stores q, asked by its job's run, as open. Its job must exist and not
// be deleted, and hold fewer than MaxOpenQuestionsPerJob open questions,
// fewer than MaxOpenQuestionsPerPerson of them to q.Person, and q.Person
// fewer than MaxOpenQuestionsOfPerson in all (else ErrLimit). The asked
// person's write lock is held while it counts, so two asks at once cannot
// both pass a cap on them. It is audited as job.question.ask on the job,
// naming the person asked and whether they are the job's owner.
func (qs *Questions) Ask(ctx context.Context, actor model.Actor, q model.Question) (model.Question, error) {
	if err := q.Validate(); err != nil {
		return model.Question{}, err
	}
	q.ID, q.State, q.Answer, q.AnsweredAt, q.WokeRun, q.CreatedAt = newID(), model.QuestionOpen, "", time.Time{}, "", now()
	choices, err := marshal(q.Choices, "[]")
	if err != nil {
		return model.Question{}, err
	}
	err = qs.s.mutatePerson(ctx, actor, q.Person, func(tx *sqlcgen.Queries) (effect, error) {
		job, err := readJob(ctx, tx, q.JobID)
		if err != nil {
			return effect{}, err
		}
		if !job.DeletedAt.IsZero() || job.Owner != q.Owner {
			return effect{}, ErrNotFound
		}
		if n, err := tx.CountOpenQuestionsByJob(ctx, job.ID); err != nil || n >= MaxOpenQuestionsPerJob {
			return effect{}, orLimit(err)
		}
		if n, err := tx.CountOpenQuestionsByJobPerson(ctx, sqlcgen.CountOpenQuestionsByJobPersonParams{JobID: job.ID, Person: q.Person}); err != nil || n >= MaxOpenQuestionsPerPerson {
			return effect{}, orLimit(err)
		}
		if n, err := tx.CountOpenQuestionsByPerson(ctx, q.Person); err != nil || n >= MaxOpenQuestionsOfPerson {
			return effect{}, orLimit(err)
		}
		err = tx.InsertQuestion(ctx, sqlcgen.InsertQuestionParams{
			ID: q.ID, JobID: q.JobID, RunID: q.RunID, Owner: q.Owner, Person: q.Person, AskedAs: q.AskedAs,
			Text: q.Text, Context: q.Context, Choices: choices, Correlation: q.Key, DueAt: nullTime(q.DueAt),
			State: q.State, Answer: "", AnsweredAt: dbtime.NullTime{}, WokeRun: "", CreatedAt: dbtime.From(q.CreatedAt),
		})
		if err != nil {
			return effect{}, err
		}
		if err := addQuestionDeliveries(ctx, tx, q, job); err != nil {
			return effect{}, err
		}
		eff := jobKind.effect("job.question.ask", job, Change{"workflow_questions", q.ID})
		eff.audit.detail = map[string]any{"question": q.ID, "person": q.Person, "owner_asked": q.Person == job.Owner, "run": q.RunID}
		return eff, nil
	})
	if err != nil {
		return model.Question{}, err
	}
	return qs.Get(ctx, q.ID)
}

// addQuestionDeliveries tells q's person that it, asked by job, waits for
// them, and, when it has a due date, reminds them once before it
// (deliver.RemindAt).
func addQuestionDeliveries(ctx context.Context, tx *sqlcgen.Queries, q model.Question, job model.Job) error {
	n, err := questionNotice(ctx, tx, q, job)
	if err != nil {
		return err
	}
	if err := addDelivery(ctx, tx, n, q.JobID, q.CreatedAt, false); err != nil {
		return err
	}
	at, ok := deliver.RemindAt(q.CreatedAt, q.DueAt)
	if !ok {
		return nil
	}
	n.Kind = deliver.Reminder
	return addDelivery(ctx, tx, n, q.JobID, at, false)
}

// questionNotice is the notice that q, asked by job, waits for its person. It
// says who asks as the person's question page does: the owner's display
// name, else username, and the job's display name, else its name.
func questionNotice(ctx context.Context, tx *sqlcgen.Queries, q model.Question, job model.Job) (deliver.Notice, error) {
	owner := q.Owner
	if p, err := tx.GetPersonByName(ctx, q.Owner); err == nil {
		owner = cmpOr(p.DisplayName, p.Username, owner)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return deliver.Notice{}, err
	}
	from := deliver.Asker(owner, cmpOr(job.Spec.DisplayName, job.Name), q.Owner == q.Person)
	return deliver.Notice{Kind: deliver.Waiting, Item: QuestionItem(q.ID), Person: q.Person, From: from, Words: q.Text, Link: "/questions/" + q.ID, DueAt: q.DueAt}, nil
}

// cmpOr is the first of vs that is not blank.
func cmpOr(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// orLimit is err, or ErrLimit when there is none: a count at its cap.
func orLimit(err error) error {
	if err != nil {
		return err
	}
	return ErrLimit
}

// Get returns the question id, or ErrNotFound.
func (qs *Questions) Get(ctx context.Context, id string) (model.Question, error) {
	return readQuestion(ctx, qs.s.q, id)
}

// ByWokeRun returns the question whose answer started run, or ErrNotFound.
func (qs *Questions) ByWokeRun(ctx context.Context, run string) (model.Question, error) {
	row, err := qs.s.q.GetQuestionByWokeRun(ctx, run)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Question{}, ErrNotFound
	}
	if err != nil {
		return model.Question{}, err
	}
	return questionOf(row)
}

// Open returns the questions waiting on person, oldest first.
func (qs *Questions) Open(ctx context.Context, person string) ([]model.Question, error) {
	rows, err := qs.s.q.ListOpenQuestionsByPerson(ctx, sqlcgen.ListOpenQuestionsByPersonParams{Person: person, Limit: maxListed})
	if err != nil {
		return nil, err
	}
	return questionsOf(rows)
}

// Thread returns the questions job asked person, newest first, at most
// limit of them.
func (qs *Questions) Thread(ctx context.Context, jobID, person string, limit int) ([]model.Question, error) {
	rows, err := qs.s.q.ListQuestionThread(ctx, sqlcgen.ListQuestionThreadParams{JobID: jobID, Person: person, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	return questionsOf(rows)
}

// Close ends the open question id that was asked of person: answered with
// answer, or declined. A question asked of someone else is ErrNotFound; one
// no longer open is ErrConflict. When its job is an installed copy with the
// answer trigger, a run of it is requested (TriggerAnswer) in the same
// transaction and named in WokeRun. It is audited as job.question.answer or
// job.question.decline by actor, with from when it is not "": where they
// answered, if not in the browser.
func (qs *Questions) Close(ctx context.Context, actor model.Actor, id, person, state, answer, from string) (model.Question, error) {
	if state != model.QuestionAnswered && state != model.QuestionDeclined {
		return model.Question{}, errors.New("store: a person answers or declines a question")
	}
	if state == model.QuestionDeclined {
		answer = ""
	} else if err := model.ValidAnswer(answer); err != nil {
		return model.Question{}, err
	}
	err := qs.s.mutate(ctx, actor, func(tx *sqlcgen.Queries) (effect, error) {
		q, err := readQuestion(ctx, tx, id)
		if err != nil {
			return effect{}, err
		}
		if q.Person != person {
			return effect{}, ErrNotFound
		}
		eff, err := closeQuestion(ctx, tx, q, state, answer, "job.question."+map[string]string{model.QuestionAnswered: "answer", model.QuestionDeclined: "decline"}[state])
		if err == nil && from != "" {
			eff.audit.detail.(map[string]any)["answered_in"] = from
		}
		return eff, err
	})
	if err != nil {
		return model.Question{}, err
	}
	return qs.Get(ctx, id)
}

// MarkOverdue ends every open question whose due date is at or before at as
// overdue, as Close does (waking its copy), audited as job.question.overdue
// by the controller, and says how many it ended. A question answered
// meanwhile is left as it is.
func (qs *Questions) MarkOverdue(ctx context.Context, at time.Time) (int, error) {
	rows, err := qs.s.q.ListDueQuestions(ctx, sqlcgen.ListDueQuestionsParams{DueAt: nullTime(at), Limit: maxListed})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range rows {
		err := qs.s.mutate(ctx, model.Actor{System: model.SystemController}, func(tx *sqlcgen.Queries) (effect, error) {
			q, err := readQuestion(ctx, tx, row.ID)
			if err != nil {
				return effect{}, err
			}
			return closeQuestion(ctx, tx, q, model.QuestionOverdue, "", "job.question.overdue")
		})
		switch {
		case errors.Is(err, ErrConflict), errors.Is(err, ErrNotFound):
		case err != nil:
			return n, err
		default:
			n++
		}
	}
	return n, nil
}

// closeQuestion ends q, open, with state and answer, waking its job when it
// is a copy with the answer trigger, and answers the effect audited as
// action.
func closeQuestion(ctx context.Context, tx *sqlcgen.Queries, q model.Question, state, answer, action string) (effect, error) {
	if q.State != model.QuestionOpen {
		return effect{}, ErrConflict
	}
	job, err := readJob(ctx, tx, q.JobID)
	if err != nil {
		return effect{}, err
	}
	changes := []Change{{"workflow_questions", q.ID}}
	woke := ""
	if job.DeletedAt.IsZero() && job.Installed != nil && job.Installed.OnAnswer {
		run := model.Run{ID: newID(), JobID: job.ID, Trigger: TriggerAnswer, RequestedAt: now(),
			Parameters: answerParams(job.Spec.Parameters, map[string]string{
				model.AnswerInputKey: q.Key, model.AnswerInputAnswer: answer, model.AnswerInputStatus: state,
			})}
		if err := insertRun(ctx, tx, run); err != nil {
			return effect{}, err
		}
		woke = run.ID
		changes = append(changes, Change{"job_runs", run.ID})
	}
	n, err := tx.CloseQuestion(ctx, sqlcgen.CloseQuestionParams{State: state, Answer: answer, AnsweredAt: nullTime(now()), WokeRun: woke, ID: q.ID})
	if err != nil {
		return effect{}, err
	}
	if n == 0 {
		return effect{}, ErrConflict
	}
	eff := jobKind.effect(action, job, changes...)
	eff.audit.detail = map[string]any{"question": q.ID, "person": q.Person, "woke_run": woke}
	return eff, nil
}

// answerParams are the values of an answer's run for the parameters the job
// declares among them: a run is given no parameter its job does not
// declare (the controller fails such a run). nil when it declares none.
func answerParams(declared []model.JobParameter, values map[string]string) map[string]string {
	var out map[string]string
	for _, p := range declared {
		if v, ok := values[p.Name]; ok {
			if out == nil {
				out = map[string]string{}
			}
			out[p.Name] = v
		}
	}
	return out
}

func readQuestion(ctx context.Context, q *sqlcgen.Queries, id string) (model.Question, error) {
	row, err := q.GetQuestion(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Question{}, ErrNotFound
	}
	if err != nil {
		return model.Question{}, err
	}
	return questionOf(row)
}

func questionsOf(rows []sqlcgen.WorkflowQuestion) ([]model.Question, error) {
	out := make([]model.Question, len(rows))
	for i, r := range rows {
		var err error
		if out[i], err = questionOf(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func questionOf(r sqlcgen.WorkflowQuestion) (model.Question, error) {
	q := model.Question{
		ID: r.ID, JobID: r.JobID, RunID: r.RunID, Owner: r.Owner, Person: r.Person, AskedAs: r.AskedAs,
		Text: r.Text, Context: r.Context, Key: r.Correlation, DueAt: timeOf(r.DueAt), State: r.State,
		Answer: r.Answer, AnsweredAt: timeOf(r.AnsweredAt), WokeRun: r.WokeRun, CreatedAt: r.CreatedAt.Time(),
	}
	return q, unmarshal(r.Choices, &q.Choices)
}
