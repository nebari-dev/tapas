package store

import (
	"reflect"

	"github.com/nebari-dev/javo/internal/model"
)

// An app or job a coding agent's token made, or whose code that token
// changed, must reach no more than the agent does, so each row says which
// agent decides what it runs (model.App.MadeBy, model.Job.MadeBy). The rule
// is here and nowhere else: every create and every spec write of both
// tables passes through it (rowKind.madeBy), so no route can forget it and
// none can set the mark itself.

// madeBy is the agent that decides what a row of owner runs after actor's
// write, given the one that did before (was) and whether the write changed
// what the row runs. A write that changed nothing of it keeps the mark. One
// by a coding agent's token (actor.Agent) sets it to that agent. One by the
// owner in the browser, with no token, takes it off: what it runs is then
// their choice. Anyone else's (a personal token, a trusted agent, an admin,
// the platform) keeps it, so no token ever takes it off. A new row counts
// as changed and was marked as it is handed in: an app an admin brings back
// from a backup keeps its mark.
func madeBy(actor model.Actor, owner, was string, changed bool) string {
	switch {
	case !changed:
		return was
	case actor.Agent != "":
		return actor.Agent
	case byOwner(actor, owner):
		return ""
	}
	return was
}

// byOwner is whether actor is owner in the browser, with no token.
func byOwner(actor model.Actor, owner string) bool {
	return actor.Agent == "" && actor.Person == owner && actor.Token == "" && actor.System == ""
}

// appMadeBy sets next.MadeBy. What an app runs is its template, file,
// sample, command, image, port, plain variables, repository and
// environment; its name, size, sharing, idle stop and whether it is
// stopped are not. A change of it by the owner also ends what confined the
// app (model.App.Confined), for good: what they let it open now, it may
// have copied to its folder.
func appMadeBy(actor model.Actor, next, old *model.App) {
	runs := func(a *model.App) any {
		return []any{a.Template, a.File, a.Sample, a.Command, a.Image, a.Port, a.Env, a.Source, a.Environment}
	}
	was, changed := next.MadeBy, true
	if old != nil {
		was, changed = old.MadeBy, !reflect.DeepEqual(runs(next), runs(old))
	}
	next.MadeBy = madeBy(actor, next.Owner, was, changed)
	if old != nil && changed && next.Confined != "" && byOwner(actor, next.Owner) {
		next.Confined = model.ConfinedNoMore
	}
}

// jobMadeBy sets next.MadeBy. What a job's runs execute is everything of
// its spec but its name, schedule, run limits, history and notifications.
func jobMadeBy(actor model.Actor, next, old *model.Job) {
	was, changed := jobRunsChanged(next, old)
	next.MadeBy = madeBy(actor, next.Owner, was, changed)
}

// jobRunsChanged is the mark next starts from (old's, or next's own for a
// new job) and whether next changes what the job runs, as jobMadeBy judges
// it. A new job counts as changed.
func jobRunsChanged(next, old *model.Job) (was string, changed bool) {
	runs := func(j *model.Job) model.JobSpec {
		s := j.Spec
		s.DisplayName, s.Schedule, s.Run, s.History, s.Notify = "", nil, model.JobRunPolicy{}, model.JobHistory{}, model.JobNotify{}
		return s
	}
	if old == nil {
		return next.MadeBy, true
	}
	return old.MadeBy, !reflect.DeepEqual(runs(next), runs(old))
}

// jobGrantMadeBy is jobMadeBy for a write that stores the grant of an
// approved job-connectors plan (Jobs.Grant, and CreateWith with
// JobExtras.Connectors); next.Connectors is that grant. Approving is the
// owner's own write in the browser, which would take the mark off and lift
// the proposing agent's limits from the job it proposed, so a plan with a
// proposing agent (ProposedBy) sets the mark to that agent when the write
// changes what the job runs or creates it, and otherwise keeps the stored
// mark whoever approved: a connectors-only grant neither moves the mark to
// its proposer nor takes it off (Q75). A plan a person proposed follows
// jobMadeBy.
func jobGrantMadeBy(actor model.Actor, next, old *model.Job) {
	if c := next.Connectors; c != nil && c.ProposedBy != "" {
		was, changed := jobRunsChanged(next, old)
		next.MadeBy = was
		if changed {
			next.MadeBy = c.ProposedBy
		}
		return
	}
	jobMadeBy(actor, next, old)
}

// jobReviewMadeBy sets next.MadeBy for the owner's review of what a job
// runs (Jobs.Review): the owner in the browser takes the mark off, as
// their own change to what it runs would; anyone else, and any token,
// keeps it. Unlike madeBy, an agent's token never sets the mark to itself
// here: a review changes nothing the job runs.
func jobReviewMadeBy(actor model.Actor, next, old *model.Job) {
	next.MadeBy = old.MadeBy
	if actor.Person == next.Owner && actor.Token == "" && actor.Agent == "" && actor.System == "" {
		next.MadeBy = ""
	}
}
