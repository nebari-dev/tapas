package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Run triggers.
const (
	TriggerManual   = "manual"
	TriggerSchedule = "schedule"
)

// Jobs is the jobs and job_runs tables. As with apps, the gateway writes
// spec columns and requests (RequestRun, RequestCancel); the controller
// writes status columns and the record of each run (SetStatus, RecordRun).
type Jobs struct{ s *Store }

// Jobs returns the jobs table.
func (s *Store) Jobs() *Jobs { return &Jobs{s} }

var jobKind = rowKind[model.Job]{
	kind: "job", table: "jobs", read: readJob,
	info: func(j model.Job) rowInfo {
		return rowInfo{ID: j.ID, Namespace: j.Namespace, Name: j.Name, Owner: j.Owner, Version: j.Version, Deleted: !j.DeletedAt.IsZero()}
	},
	prepare:  func(j *model.Job) { j.ApplyDefaults() },
	validate: func(next, old *model.Job) error { return next.ValidateUpdate(old) },
	madeBy:   jobMadeBy,
	writeSpec: func(ctx context.Context, q *sqlcgen.Queries, id string, version int64, next *model.Job) (int64, error) {
		spec, err := marshal(jobSpecOf(next), "{}")
		if err != nil {
			return 0, err
		}
		cpu, mem := resourceColumns(next.Resources)
		return q.UpdateJobSpec(ctx, sqlcgen.UpdateJobSpecParams{
			Template: next.Spec.Template, Paused: paused(next.Spec), Spec: spec,
			Size: next.Size, CpuMillis: cpu, MemoryBytes: mem, ID: id, Version: version,
		})
	},
	deleteRow: func(ctx context.Context, q *sqlcgen.Queries, id string, at time.Time) (int64, error) {
		n, err := q.MarkJobDeleted(ctx, sqlcgen.MarkJobDeletedParams{DeletedAt: nullTime(at), ID: id})
		if err != nil || n == 0 {
			return n, err
		}
		// Its open questions wait on nobody once it is gone, and its
		// state goes with it.
		if err := q.WithdrawQuestionsByJob(ctx, sqlcgen.WithdrawQuestionsByJobParams{AnsweredAt: nullTime(at), JobID: id}); err != nil {
			return 0, err
		}
		return n, q.DeleteStateByJob(ctx, id)
	},
	purgeRow: func(ctx context.Context, q *sqlcgen.Queries, id string) (int64, error) {
		n, err := q.PurgeJob(ctx, id)
		if err != nil || n == 0 {
			return n, err
		}
		// The job's runs went with it (ON DELETE CASCADE); their connector
		// refusals, call counts and call log have no foreign key, so they
		// go here.
		if err := q.DeleteRunRefusalsByJob(ctx, id); err != nil {
			return 0, err
		}
		if err := q.DeleteRunCallLogByJob(ctx, id); err != nil {
			return 0, err
		}
		return n, q.DeleteRunCallsByJob(ctx, id)
	},
	writeStatus: func(ctx context.Context, q *sqlcgen.Queries, id string, observed int64, status string, at time.Time) (int64, error) {
		return q.SetJobStatus(ctx, sqlcgen.SetJobStatusParams{Status: status, ObservedVersion: observed, StatusAt: nullTime(at), ID: id})
	},
}

// jobSpec is a job's spec column: what the person wrote and, beside it,
// what is not theirs to write.
type jobSpec struct {
	model.JobSpec
	// MadeBy: see model.Job.
	MadeBy string `json:"madeBy,omitempty"`
	// Connectors: see model.Job. Only Grant, CreateWith and DropConnectors
	// change it; every other spec write keeps the stored value.
	Connectors *model.JobConnectors `json:"connectors,omitempty"`
	// Installed: see model.Job. Only CreateWith and InstallVersion change
	// it; every other spec write keeps the stored value.
	Installed *model.JobInstalled `json:"installed,omitempty"`
}

func jobSpecOf(j *model.Job) jobSpec {
	return jobSpec{JobSpec: j.Spec, MadeBy: j.MadeBy, Connectors: j.Connectors, Installed: j.Installed}
}

func paused(s model.JobSpec) bool { return s.Schedule != nil && s.Schedule.Paused }

// Create stores a new job at version 1; a taken (owner, name) is ErrExists.
func (j *Jobs) Create(ctx context.Context, actor model.Actor, in *model.Job) (model.Job, error) {
	return j.CreateWith(ctx, actor, in, JobExtras{})
}

// JobExtras is what CreateWith stores with a new job: the person's secrets
// its runs get, by variable name, the files of the environment it names
// (nil when it names none), and the grant of an approved job-connectors
// plan (nil for a job that makes no connector calls).
type JobExtras struct {
	Secrets     []model.SecretBinding
	Environment *model.EnvironmentFiles
	Connectors  *model.JobConnectors
	// Installed is the workflow version an installed copy comes from (nil
	// for a job its owner made).
	Installed *model.JobInstalled
}

// CreateWith is Create plus extras, in the same transaction: a binding that
// names no secret of the owner (*SecretMissingError) refuses the job and
// leaves nothing behind. The job's Connectors are extras.Connectors, never
// in.Connectors, with RunsDigest set by the store from the job as stored
// (after its defaults), whatever the caller put there; a grant that then
// fails its Validate refuses the job, and one with a proposing agent sets
// the new job's MadeBy to that agent (jobGrantMadeBy).
func (j *Jobs) CreateWith(ctx context.Context, actor model.Actor, in *model.Job, extras JobExtras) (model.Job, error) {
	if err := checkEnvironment(in.Spec.Environment, extras.Environment); err != nil {
		return model.Job{}, err
	}
	job := *in
	job.ApplyDefaults()
	if err := job.Validate(); err != nil {
		return model.Job{}, err
	}
	job.Connectors, job.Installed = nil, nil
	if i := extras.Installed; i != nil {
		kept := *i
		job.Installed = &kept
	}
	if c := extras.Connectors; c != nil {
		kept := *c
		kept.RunsDigest = job.RunsDigest()
		if err := kept.Validate(); err != nil {
			return model.Job{}, err
		}
		job.Connectors = &kept
		jobGrantMadeBy(actor, &job, nil)
	} else {
		jobKind.madeBy(actor, &job, nil)
	}
	spec, err := marshal(jobSpecOf(&job), "{}")
	if err != nil {
		return model.Job{}, err
	}
	id := newID()
	var out model.Job
	err = j.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		if err := within(ctx, q, job.Owner, j.s.jobCap(ctx, q, job.Owner)); err != nil {
			return effect{}, err
		}
		if err := insertJob(ctx, q, id, job, spec, now()); err != nil {
			return effect{}, err
		}
		if err := writeJobEnvironment(ctx, q, id, extras.Environment); err != nil {
			return effect{}, err
		}
		if err := writeJobBindings(ctx, q, id, job.Owner, extras.Secrets); err != nil {
			return effect{}, err
		}
		var err error
		if out, err = readJob(ctx, q, id); err != nil {
			return effect{}, err
		}
		return jobKind.effect("job.create", out), nil
	})
	return out, err
}

// insertJob writes a new job row at version 1; a taken (owner, name) is
// ErrExists. Create and Import share it.
func insertJob(ctx context.Context, q *sqlcgen.Queries, id string, job model.Job, spec string, createdAt time.Time) error {
	cpu, mem := resourceColumns(job.Resources)
	n, err := q.InsertJob(ctx, sqlcgen.InsertJobParams{
		ID: id, Namespace: job.Namespace, Name: job.Name, Owner: job.Owner, Template: job.Spec.Template,
		Paused: paused(job.Spec), Spec: spec, CreatedAt: dbtime.From(createdAt),
		Size: job.Size, CpuMillis: cpu, MemoryBytes: mem,
	})
	if err == nil && n == 0 {
		err = ErrExists
	}
	return err
}

// Get returns the job (also one marked deleted) or ErrNotFound.
func (j *Jobs) Get(ctx context.Context, id string) (model.Job, error) {
	return readJob(ctx, j.s.q, id)
}

func readJob(ctx context.Context, q *sqlcgen.Queries, id string) (model.Job, error) {
	row, err := q.GetJob(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Job{}, ErrNotFound
	}
	if err != nil {
		return model.Job{}, err
	}
	return jobOf(row)
}

// GetByOwnerName returns the person's job with this short name (also one
// marked deleted), or ErrNotFound.
func (j *Jobs) GetByOwnerName(ctx context.Context, owner, name string) (model.Job, error) {
	row, err := j.s.q.GetJobByOwnerName(ctx, sqlcgen.GetJobByOwnerNameParams{Owner: owner, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return model.Job{}, ErrNotFound
	}
	if err != nil {
		return model.Job{}, err
	}
	return jobOf(row)
}

// List returns the person's jobs, newest first, without deleted ones.
func (j *Jobs) List(ctx context.Context, owner string) ([]model.Job, error) {
	rows, err := j.s.q.ListJobsByOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	return jobsOf(rows)
}

// ListAll returns every job, deleted ones included: the controller's resync.
func (j *Jobs) ListAll(ctx context.Context) ([]model.Job, error) {
	rows, err := j.s.q.ListAllJobs(ctx)
	if err != nil {
		return nil, err
	}
	return jobsOf(rows)
}

// UpdateSpec changes a job's spec with the same rules as Apps.UpdateSpec.
// It keeps the stored Connectors whatever fn does to the field: fn gets a
// copy of them, and the value read from the store is put back after it.
func (j *Jobs) UpdateSpec(ctx context.Context, actor model.Actor, id string, version int64, fn func(*model.Job) error) (model.Job, error) {
	return jobKind.update(ctx, j.s, actor, id, version, func(job *model.Job) error {
		stored, installed := job.Connectors, job.Installed
		copied, err := cloneConnectors(stored)
		if err != nil {
			return err
		}
		job.Connectors = copied
		if installed != nil {
			mark := *installed
			job.Installed = &mark
		}
		err = fn(job)
		job.Connectors, job.Installed = stored, installed
		return err
	})
}

// Review records that the job's owner checked what a job a coding agent
// made or last changed runs: what it runs stays as it is, and the owner in
// the browser takes the agent's mark off, as saving a change to it would
// (jobReviewMadeBy); a token keeps the mark. ErrConflict when the job
// changed since version, the one the owner checked. Audited as job.review.
func (j *Jobs) Review(ctx context.Context, actor model.Actor, id string, version int64) (model.Job, error) {
	k := jobKind
	k.madeBy = jobReviewMadeBy
	return k.updateAs(ctx, j.s, actor, "job.review", id, version, func(*model.Job) error { return nil })
}

// InstallVersion moves an installed copy to the workflow version inst: fn
// gives the job that version's spec, and in the same write the job's mark
// becomes inst and its connector grant and secret bindings are taken off,
// so the owner gives the new version's code its credentials again.
// ErrConflict when the job moved from version; audited as
// job.workflow_version.
func (j *Jobs) InstallVersion(ctx context.Context, actor model.Actor, id string, version int64, inst model.JobInstalled, fn func(*model.Job) error) (model.Job, error) {
	return jobKind.updateWith(ctx, j.s, actor, "job.workflow_version", id, version, func(job *model.Job) error {
		if err := fn(job); err != nil {
			return err
		}
		mark := inst
		job.Installed, job.Connectors = &mark, nil
		return nil
	}, func(q *sqlcgen.Queries, _ *model.Job) (any, error) {
		if err := q.DeleteJobSecrets(ctx, id); err != nil {
			return nil, err
		}
		return map[string]any{"workflow": inst.Workflow, "version": inst.Version}, nil
	})
}

// cloneConnectors is a copy of c that shares nothing with it.
func cloneConnectors(c *model.JobConnectors) (*model.JobConnectors, error) {
	if c == nil {
		return nil, nil
	}
	text, err := marshal(c, "{}")
	if err != nil {
		return nil, fmt.Errorf("store: copy job connectors: %w", err)
	}
	var out model.JobConnectors
	if err := unmarshal(text, &out); err != nil {
		return nil, fmt.Errorf("store: copy job connectors: %w", err)
	}
	return &out, nil
}

// Grant stores the grant of an approved job-connectors plan on the job and
// applies fn (nil for none) to its spec, in one transaction, if the job is
// still at version (else ErrConflict): the spec and the grant are written
// together or not at all. The store sets c.RunsDigest from the job as it
// is stored, after fn and the job's defaults, whatever the caller put
// there; a grant that then fails its Validate writes nothing. What fn
// does to Connectors is replaced by c. The proposing agent (c.ProposedBy),
// if any, is MadeBy when fn changes what runs, else it stays (jobGrantMadeBy).
// The audit row is the jobs API's job.update, with the plan and the calls'
// tools as its connectors detail.
func (j *Jobs) Grant(ctx context.Context, actor model.Actor, id string, version int64, c model.JobConnectors, fn func(*model.Job) error) (model.Job, error) {
	k := jobKind
	k.prepare = func(job *model.Job) {
		jobKind.prepare(job)
		job.Connectors.RunsDigest = job.RunsDigest()
	}
	k.validate = func(next, old *model.Job) error {
		if err := jobKind.validate(next, old); err != nil {
			return err
		}
		return next.Connectors.Validate()
	}
	k.madeBy = jobGrantMadeBy
	return k.updateWith(ctx, j.s, actor, "job.update", id, version, func(job *model.Job) error {
		if fn != nil {
			if err := fn(job); err != nil {
				return err
			}
		}
		granted := c
		job.Connectors = &granted
		return nil
	}, func(_ *sqlcgen.Queries, job *model.Job) (any, error) {
		return map[string]any{"connectors": connectorsAudit(job.Connectors)}, nil
	})
}

// connectorsAudit is the audit detail of a grant: its plan and the tools it
// lists, nothing of its rules' parameters or the owner's email.
func connectorsAudit(c *model.JobConnectors) map[string]any {
	tools := make([]string, 0, len(c.Calls))
	for _, call := range c.Calls {
		tools = append(tools, call.Tool)
	}
	return map[string]any{"plan": c.Plan, "calls": tools}
}

// DropConnectors removes the job's grant if the job is still at version
// (else ErrConflict), raising the version; the audit row is
// job.connectors.remove. A job with no grant is returned as it is, with
// nothing written and no audit row, so removing twice is the same as once.
// A job marked deleted is ErrNotFound.
func (j *Jobs) DropConnectors(ctx context.Context, actor model.Actor, id string, version int64) (model.Job, error) {
	var out model.Job
	err := j.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		old, err := readJob(ctx, q, id)
		switch {
		case err != nil:
			return effect{}, err
		case !old.DeletedAt.IsZero():
			return effect{}, ErrNotFound
		case old.Version != version:
			return effect{}, ErrConflict
		case old.Connectors == nil:
			out = old
			return effect{}, nil
		}
		next := old
		next.Connectors = nil
		jobKind.madeBy(actor, &next, &old)
		n, err := jobKind.writeSpec(ctx, q, id, version, &next)
		if err != nil {
			return effect{}, err
		}
		if n == 0 {
			return effect{}, ErrConflict
		}
		if out, err = readJob(ctx, q, id); err != nil {
			return effect{}, err
		}
		return jobKind.effect("job.connectors.remove", out), nil
	})
	return out, err
}

// MarkDeleted records that the owner deleted the job; the controller removes
// its CronJob and Jobs, then calls Purge.
func (j *Jobs) MarkDeleted(ctx context.Context, actor model.Actor, id string) error {
	return jobKind.markDeleted(ctx, j.s, actor, id, nil)
}

// Purge removes a job marked deleted, with its runs and their connector
// refusals and call counts.
func (j *Jobs) Purge(ctx context.Context, actor model.Actor, id string) error {
	return jobKind.purge(ctx, j.s, actor, id)
}

// SetStatus records what the controller observed; see Apps.SetStatus. The
// Notified condition belongs to the notifier: the stored one replaces any in
// st, in the same transaction, so a status built from an older read of the
// row cannot drop it.
func (j *Jobs) SetStatus(ctx context.Context, id string, observedVersion int64, st model.JobStatus) error {
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		job, err := readJob(ctx, q, id)
		if err != nil {
			return err
		}
		st.Conditions = withoutNotified(st.Conditions)
		if kept := meta.FindStatusCondition(job.Status.Conditions, model.ConditionNotified); kept != nil {
			st.Conditions = append(st.Conditions, *kept)
		}
		return writeJobStatus(ctx, q, id, observedVersion, st)
	})
}

// SetCondition sets one condition on the stored status, leaving the rest of
// the status as it is. It reads, merges and writes in one transaction, so it
// cannot bring back an older phase written by the controller meanwhile.
func (j *Jobs) SetCondition(ctx context.Context, id string, cond metav1.Condition) error {
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		job, err := readJob(ctx, q, id)
		if err != nil {
			return err
		}
		st := job.Status
		st.Conditions = append([]metav1.Condition(nil), st.Conditions...)
		meta.SetStatusCondition(&st.Conditions, cond)
		return writeJobStatus(ctx, q, id, st.ObservedVersion, st)
	})
}

func withoutNotified(conds []metav1.Condition) []metav1.Condition {
	return slices.DeleteFunc(slices.Clone(conds), func(c metav1.Condition) bool { return c.Type == model.ConditionNotified })
}

func writeJobStatus(ctx context.Context, q *sqlcgen.Queries, id string, observed int64, st model.JobStatus) error {
	text, err := marshal(st, "{}")
	if err != nil {
		return err
	}
	n, err := jobKind.writeStatus(ctx, q, id, observed, text, now())
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// RequestRun adds a manual run for the controller to start. Until it does,
// the run has an empty Outcome.
func (j *Jobs) RequestRun(ctx context.Context, actor model.Actor, jobID string, params map[string]string) (model.Run, error) {
	run := model.Run{ID: newID(), JobID: jobID, Trigger: TriggerManual, RequestedAt: now(), Parameters: params}
	var out model.Run
	err := j.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		job, err := readJob(ctx, q, jobID)
		if err != nil {
			return effect{}, err
		}
		if !job.DeletedAt.IsZero() {
			return effect{}, ErrNotFound
		}
		if err := within(ctx, q, job.Owner, j.s.runCaps(ctx, q, job.Owner, job.ID)...); err != nil {
			return effect{}, err
		}
		if err := insertRun(ctx, q, run); err != nil {
			return effect{}, err
		}
		if out, err = readRun(ctx, q, run.ID); err != nil {
			return effect{}, err
		}
		return jobKind.effect("job.run", job, Change{"job_runs", run.ID}), nil
	})
	return out, err
}

// RequestCancel asks the controller to cancel a run. A run that already
// finished is ErrConflict.
func (j *Jobs) RequestCancel(ctx context.Context, actor model.Actor, runID string) error {
	return j.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		run, err := readRun(ctx, q, runID)
		if err != nil {
			return effect{}, err
		}
		job, err := readJob(ctx, q, run.JobID)
		if err != nil {
			return effect{}, err
		}
		n, err := q.RequestRunCancel(ctx, runID)
		if err == nil && n == 0 {
			err = ErrConflict
		}
		return jobKind.effect("job.cancel", job, Change{"job_runs", runID}), err
	})
}

// RecordRun is the controller's record of a run. With an ID it updates what
// the controller reports (handle, times, outcome, reason, outputs)
// and leaves a pending cancel request, the notified time, and any time,
// output path or outputs the report leaves empty alone, or returns
// ErrNotFound; without an ID it adds the run (a scheduled one), unless the
// job already has a run with the same handle, which is updated
// instead, so recording a Job again after a resync or retry keeps one run.
// It is neither audited nor announced.
func (j *Jobs) RecordRun(ctx context.Context, run model.Run) (model.Run, error) {
	var out model.Run
	err := j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		added, before := false, ""
		if run.ID == "" {
			var err error
			if added, err = addRun(ctx, q, &run); err != nil {
				return err
			}
		}
		if !added {
			stored, err := readRun(ctx, q, run.ID)
			if err != nil {
				return err
			}
			before = stored.Outcome
			mergeRun(&run, stored)
			outputs, err := marshal(run.Outputs, "[]")
			if err != nil {
				return err
			}
			n, err := q.UpdateRun(ctx, sqlcgen.UpdateRunParams{
				Handle: run.Handle, StartedAt: nullTime(run.StartTime), FinishedAt: nullTime(run.FinishTime),
				Outcome: run.Outcome, Reason: run.Reason, Message: run.Message, OutputPath: run.OutputPath,
				Outputs: outputs, ID: run.ID,
			})
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrNotFound
			}
		}
		var err error
		if out, err = readRun(ctx, q, run.ID); err != nil {
			return err
		}
		if out.Outcome == before {
			return nil
		}
		return tellEnded(ctx, q, out, before)
	})
	return out, err
}

// failedRun says whether outcome is a run's failure.
func failedRun(outcome string) bool {
	return outcome == model.RunOutcomeFailed || outcome == model.RunOutcomeTimedOut || outcome == model.RunOutcomeLost
}

// tellEnded tells the owner of run's job that it failed, unless the job asks
// not to (spec.notify.onFailure), or succeeded, when the job asks for that
// (spec.notify.onSuccess); not when the job told them the same of another
// run within deliver.MinGap of this one. before is its outcome until now.
func tellEnded(ctx context.Context, q *sqlcgen.Queries, run model.Run, before string) error {
	failed := failedRun(run.Outcome)
	if !failed && run.Outcome != model.RunOutcomeSucceeded || failed && failedRun(before) {
		return nil
	}
	job, err := readJob(ctx, q, run.JobID)
	if err != nil {
		return err
	}
	kind, said, asked := deliver.Info, " succeeded.", job.Spec.Notify.OnSuccess
	if failed {
		on := job.Spec.Notify.OnFailure
		kind, said, asked = deliver.Failed, " failed.", on == nil || *on
	}
	if !asked {
		return nil
	}
	name := job.Spec.DisplayName
	if name == "" {
		name = job.Name
	}
	at := run.FinishTime
	if at.IsZero() {
		at = now()
	}
	near, err := q.CountRunDeliveriesBetween(ctx, sqlcgen.CountRunDeliveriesBetweenParams{
		JobID: job.ID, Kind: string(kind), SendAt: dbtime.From(at.Add(-deliver.MinGap)), SendAt_2: dbtime.From(at.Add(deliver.MinGap)),
	})
	if err != nil || near > 0 {
		return err
	}
	return addDelivery(ctx, q, deliver.Notice{Kind: kind, Item: "run/" + run.ID, Person: job.Owner, Words: name + said, Link: "/jobs/" + job.Name + "/runs/" + run.ID}, at, false)
}

// mergeRun fills what a report leaves empty (handle, times, output
// path, outputs) from the stored run, so a Job recorded again from the Job
// object alone does not wipe what an earlier report stored.
func mergeRun(run *model.Run, stored model.Run) {
	if run.Handle == "" {
		run.Handle = stored.Handle
	}
	if run.StartTime.IsZero() {
		run.StartTime = stored.StartTime
	}
	if run.FinishTime.IsZero() {
		run.FinishTime = stored.FinishTime
	}
	if run.OutputPath == "" {
		run.OutputPath = stored.OutputPath
	}
	if len(run.Outputs) == 0 {
		run.Outputs = stored.Outputs
	}
}

// MarkRunNotified records that the owner was told about the run. Only this
// sets the time; RecordRun never touches it, so recording a run again cannot
// make the controller notify twice. A missing run is ErrNotFound.
func (j *Jobs) MarkRunNotified(ctx context.Context, runID string, at time.Time) error {
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.MarkRunNotified(ctx, sqlcgen.MarkRunNotifiedParams{NotifiedAt: nullTime(at), ID: runID})
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return err
	})
}

// UnnotifiedFailedRuns returns the finished runs that failed (Failed, TimedOut
// or Lost) and whose owner has not been told yet, oldest first.
func (j *Jobs) UnnotifiedFailedRuns(ctx context.Context) ([]model.Run, error) {
	rows, err := j.s.q.ListUnnotifiedRuns(ctx, sqlcgen.ListUnnotifiedRunsParams{
		Outcome: model.RunOutcomeFailed, Outcome_2: model.RunOutcomeTimedOut, Outcome_3: model.RunOutcomeLost,
	})
	if err != nil {
		return nil, err
	}
	return runsOf(rows)
}

// addRun inserts run under a new id. When its job already has a run with
// the same handle, nothing is inserted: run.ID becomes that run's id and
// added is false. When another run holds its slot, it is added without
// one: the run exists, whoever started it.
func addRun(ctx context.Context, q *sqlcgen.Queries, run *model.Run) (added bool, err error) {
	run.ID = newID()
	err = insertRun(ctx, q, *run)
	if !errors.Is(err, ErrExists) || run.Handle == "" {
		return err == nil, err
	}
	existing, err := q.GetRunByHandle(ctx, sqlcgen.GetRunByHandleParams{JobID: run.JobID, Handle: run.Handle})
	if errors.Is(err, sql.ErrNoRows) && !run.Slot.IsZero() {
		run.Slot = time.Time{}
		err = insertRun(ctx, q, *run)
		return err == nil, err
	}
	if err != nil {
		return false, err
	}
	run.ID = existing.ID
	return false, nil
}

// ClaimSlot adds run as the job's run for the slot run.Slot of its
// schedule, and reports true; when the job already has a run for that slot
// it adds nothing and returns that run and false. So a slot is decided
// once, whoever asks and however often. It is neither audited nor
// announced.
func (j *Jobs) ClaimSlot(ctx context.Context, run model.Run) (model.Run, bool, error) {
	if run.Slot.IsZero() {
		return model.Run{}, false, errors.New("store: claim a slot: the run has none")
	}
	var out model.Run
	claimed := false
	err := j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		run.ID = newID()
		err := insertRun(ctx, q, run)
		claimed = err == nil
		if errors.Is(err, ErrExists) {
			var row sqlcgen.JobRun
			if row, err = q.GetRunBySlot(ctx, sqlcgen.GetRunBySlotParams{JobID: run.JobID, Slot: nullTime(run.Slot)}); err == nil {
				out, err = runOf(row)
			}
			return err
		}
		if err != nil {
			return err
		}
		out, err = readRun(ctx, q, run.ID)
		return err
	})
	return out, claimed, err
}

// SetRunResult records text as the one line people see for run, over any
// earlier one; ErrNotFound when there is no such run. The run's own
// bookkeeping, as its state is: not audited.
func (j *Jobs) SetRunResult(ctx context.Context, runID, text string) error {
	if err := model.ValidRunResult(text); err != nil {
		return err
	}
	return j.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.SetRunResult(ctx, sqlcgen.SetRunResultParams{Result: text, ID: runID})
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return err
	})
}

// Run returns one run or ErrNotFound.
func (j *Jobs) Run(ctx context.Context, id string) (model.Run, error) {
	return readRun(ctx, j.s.q, id)
}

// Runs returns the job's runs, newest first.
func (j *Jobs) Runs(ctx context.Context, jobID string) ([]model.Run, error) {
	rows, err := j.s.q.ListRunsByJob(ctx, jobID)
	if err != nil {
		return nil, err
	}
	return runsOf(rows)
}

// PruneRuns deletes the job's finished runs beyond the newest keep and
// returns how many went. Newest is by when the run was scheduled or started
// (insert order breaks ties), not by when its row was written. Runs still
// going, runs whose handle is named in live (the executor still has them,
// and the controller would record them again as new runs) and other jobs'
// runs are kept. A pruned run's connector refusals and call counts go with it.
// Deleting run history is audited; a prune that deletes nothing is not.
func (j *Jobs) PruneRuns(ctx context.Context, actor model.Actor, jobID string, keep int, live []string) (int64, error) {
	if keep < 0 {
		return 0, fmt.Errorf("store: prune runs: keep %d", keep)
	}
	var n int64
	err := j.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		n = 0
		rows, err := q.ListRunsByJob(ctx, jobID)
		if err != nil {
			return effect{}, err
		}
		runs, err := runsOf(rows)
		if err != nil {
			return effect{}, err
		}
		var finished []model.Run
		for _, r := range runs { // newest insert first, the tiebreak below
			if !r.FinishTime.IsZero() {
				finished = append(finished, r)
			}
		}
		slices.SortStableFunc(finished, func(a, b model.Run) int { return runTime(b).Compare(runTime(a)) })
		if len(finished) <= keep {
			return effect{}, nil
		}
		for _, r := range finished[keep:] {
			if r.Handle != "" && slices.Contains(live, r.Handle) {
				continue
			}
			deleted, err := q.DeleteRun(ctx, r.ID)
			if err != nil {
				return effect{}, err
			}
			if deleted > 0 {
				if err := q.DeleteRunRefusalsByRun(ctx, r.ID); err != nil {
					return effect{}, err
				}
				if err := q.DeleteRunCallsByRun(ctx, r.ID); err != nil {
					return effect{}, err
				}
				if err := q.DeleteRunCallLogByRun(ctx, r.ID); err != nil {
					return effect{}, err
				}
			}
			n += deleted
		}
		if n == 0 {
			return effect{}, nil
		}
		job, err := readJob(ctx, q, jobID)
		if err != nil {
			return effect{}, err
		}
		// The runs are gone, so the change names the job: a job_runs change
		// is looked up by run id.
		eff := jobKind.effect("job.prune_runs", job)
		eff.audit.detail = map[string]int64{"removed": n, "keep": int64(keep)}
		return eff, nil
	})
	return n, err
}

// runTime is when the run was scheduled, or else started, requested or
// finished: the order a person reads history in.
func runTime(r model.Run) time.Time {
	for _, t := range []time.Time{r.ScheduledTime, r.StartTime, r.RequestedAt, r.FinishTime} {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func insertRun(ctx context.Context, q *sqlcgen.Queries, r model.Run) error {
	outputs, err := marshal(r.Outputs, "[]")
	if err != nil {
		return err
	}
	params, err := marshal(r.Parameters, "{}")
	if err != nil {
		return err
	}
	n, err := q.InsertRun(ctx, sqlcgen.InsertRunParams{
		ID: r.ID, JobID: r.JobID, Handle: r.Handle, Trigger: r.Trigger, CreatedAt: dbtime.From(now()),
		RequestedAt: nullTime(r.RequestedAt), ScheduledAt: nullTime(r.ScheduledTime),
		StartedAt: nullTime(r.StartTime), FinishedAt: nullTime(r.FinishTime), Outcome: r.Outcome,
		Reason: r.Reason, Message: r.Message, OutputPath: r.OutputPath, Outputs: outputs, Parameters: params,
		CancelRequested: r.CancelRequested, NotifiedAt: nullTime(r.NotifiedAt), Slot: nullTime(r.Slot),
	})
	if err == nil && n == 0 {
		err = ErrExists
	}
	return err
}

func readRun(ctx context.Context, q *sqlcgen.Queries, id string) (model.Run, error) {
	row, err := q.GetRun(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Run{}, ErrNotFound
	}
	if err != nil {
		return model.Run{}, err
	}
	return runOf(row)
}

func jobsOf(rows []sqlcgen.Job) ([]model.Job, error) {
	out := make([]model.Job, len(rows))
	for i, r := range rows {
		var err error
		if out[i], err = jobOf(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func jobOf(r sqlcgen.Job) (model.Job, error) {
	job := model.Job{
		ID: r.ID, Namespace: r.Namespace, Name: r.Name, Owner: r.Owner, Version: r.Version,
		Size: r.Size, Resources: resourcesOf(r.CpuMillis, r.MemoryBytes),
		CreatedAt: r.CreatedAt.Time(), DeletedAt: timeOf(r.DeletedAt),
	}
	var spec jobSpec
	if err := unmarshal(r.Spec, &spec); err != nil {
		return model.Job{}, err
	}
	job.Spec, job.MadeBy, job.Connectors, job.Installed = spec.JobSpec, spec.MadeBy, spec.Connectors, spec.Installed
	if err := unmarshal(r.Status, &job.Status); err != nil {
		return model.Job{}, err
	}
	job.Status.ObservedVersion = r.ObservedVersion
	return job, nil
}

func runsOf(rows []sqlcgen.JobRun) ([]model.Run, error) {
	out := make([]model.Run, len(rows))
	for i, r := range rows {
		var err error
		if out[i], err = runOf(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func runOf(r sqlcgen.JobRun) (model.Run, error) {
	run := model.Run{
		ID: r.ID, JobID: r.JobID, Handle: r.Handle, Trigger: r.Trigger, RequestedAt: timeOf(r.RequestedAt),
		ScheduledTime: timeOf(r.ScheduledAt), StartTime: timeOf(r.StartedAt), FinishTime: timeOf(r.FinishedAt),
		Outcome: r.Outcome, Reason: r.Reason, Message: r.Message, OutputPath: r.OutputPath,
		NotifiedAt: timeOf(r.NotifiedAt), CancelRequested: r.CancelRequested, Slot: timeOf(r.Slot), Result: r.Result,
	}
	if err := unmarshal(r.Outputs, &run.Outputs); err != nil {
		return model.Run{}, err
	}
	return run, unmarshal(r.Parameters, &run.Parameters)
}
