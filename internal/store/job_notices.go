package store

import (
	"context"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// failedRun says whether outcome is a run's failure.
func failedRun(outcome string) bool {
	return outcome == model.RunOutcomeFailed || outcome == model.RunOutcomeTimedOut || outcome == model.RunOutcomeLost
}

// tellEnded tells the owner of run's job how it ended, as alerts are told:
// when the job starts to fail, unless it asks not to (spec.notify.onFailure),
// then at most every deliver.RepeatEvery while it goes on, with how many runs
// failed since; once when it works again after that; and of its other
// successes, when it asks for them (spec.notify.onSuccess), at most every
// deliver.MinGap. All of it counts from when the platform learned of the
// runs, which is later than they ended when its controller was down. A
// deleted job tells nothing. before is run's outcome until now.
func tellEnded(ctx context.Context, q *sqlcgen.Queries, run model.Run, before string) error {
	failed := failedRun(run.Outcome)
	if !failed && run.Outcome != model.RunOutcomeSucceeded || failed && failedRun(before) {
		return nil
	}
	// Before the job is read, so that it is not deleted meanwhile
	// (forgetRunNotices).
	told, err := q.LockJobNotices(ctx, run.JobID)
	if err != nil {
		return err
	}
	job, err := readJob(ctx, q, run.JobID)
	if err != nil || !job.DeletedAt.IsZero() {
		return err
	}
	onFailure := job.Spec.Notify.OnFailure == nil || *job.Spec.Notify.OnFailure
	if failed && !onFailure {
		return nil
	}
	at := now()
	n := deliver.Notice{Item: runItemPrefix + run.ID, Person: job.Owner, Link: "/jobs/" + job.Name + "/runs/" + run.ID}
	name := cmpOr(job.Spec.DisplayName, job.Name)
	sendAt := at
	if failed {
		n.Kind = deliver.Failed
		n.Words, sendAt = tellFailed(&told, name, n.Item, at)
	} else {
		n.Kind = deliver.Info
		recovered, err := endFailing(ctx, q, &told, at)
		if err != nil {
			return err
		}
		switch {
		case recovered && onFailure:
			n.Words = name + " works again."
		case job.Spec.Notify.OnSuccess && (!told.SucceededAt.Valid || at.Sub(told.SucceededAt.Time.Time()) >= deliver.MinGap):
			n.Words = name + " succeeded."
		}
		if n.Words != "" {
			told.SucceededAt = nullTime(at)
		}
	}
	err = q.SetJobNotices(ctx, sqlcgen.SetJobNoticesParams{
		Failing: told.Failing, ToldAt: told.ToldAt, ToldItem: told.ToldItem, ToldRuns: told.ToldRuns, Missed: told.Missed, SucceededAt: told.SucceededAt, JobID: job.ID,
	})
	if err != nil || n.Words == "" {
		return err
	}
	return addDelivery(ctx, q, n, job.ID, sendAt, false)
}

// forgetRunNotices drops what waits to be told of the runs of the job id, as
// it is deleted.
func forgetRunNotices(ctx context.Context, q *sqlcgen.Queries, id string) error {
	if _, err := q.LockJobNotices(ctx, id); err != nil {
		return err
	}
	return q.DeleteRunDeliveriesByJob(ctx, id)
}

// tellFailed counts in told a run that failed, learned of at at, and is what
// to say of it under item and when; "" when it is only counted. A job that
// fails again soon after its last notice, having worked in between, is told of
// once deliver.RepeatEvery passed, unless it works again by then (endFailing).
func tellFailed(told *sqlcgen.JobNotice, name, item string, at time.Time) (string, time.Time) {
	started := told.Failing == 0
	told.Failing = 1
	told.Missed++
	sendAt := at
	if told.ToldAt.Valid {
		if next := told.ToldAt.Time.Time().Add(deliver.RepeatEvery); at.Before(next) {
			if !started {
				return "", at
			}
			sendAt = next
		}
	}
	words := name + " failed."
	switch {
	case told.Missed > 1:
		words = fmt.Sprintf("%s keeps failing: %d runs failed since the last notice.", name, told.Missed)
	case !started:
		words = name + " failed again."
	}
	told.ToldAt, told.ToldItem, told.ToldRuns, told.Missed = nullTime(sendAt), item, told.Missed, 0
	return words, sendAt
}

// endFailing records in told that a run succeeded, learned of at at, and is
// whether the owner was told that the job fails. A failure notice still waiting for its
// time is taken back.
func endFailing(ctx context.Context, q *sqlcgen.Queries, told *sqlcgen.JobNotice, at time.Time) (bool, error) {
	if told.Failing == 0 {
		return false, nil
	}
	told.Failing = 0
	if !told.ToldAt.Time.Time().After(at) {
		told.Missed = 0
		return true, nil
	}
	n, err := q.CancelDelivery(ctx, sqlcgen.CancelDeliveryParams{Item: told.ToldItem, Kind: string(deliver.Failed), HeldUntil: dbtime.From(at)})
	if err != nil || n == 0 {
		return err == nil, err
	}
	told.ToldAt = nullTime(told.ToldAt.Time.Time().Add(-deliver.RepeatEvery))
	told.Missed += told.ToldRuns
	return false, nil
}
