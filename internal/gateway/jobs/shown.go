package jobs

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/cmdline"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/jobs/schedule"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// shownFields are the fields of a job that settingsOf words, or that say
// nothing about what its runs do. A job with a value in any other field has
// no words for it (anotherSetting), so it is not approved from a card alone.
var shownFields = map[reflect.Type][]string{
	reflect.TypeFor[model.Job](): {
		"Spec", "Size", "Resources",
		// Who and where it is, and what became of it.
		"ID", "Namespace", "Name", "Owner", "MadeBy", "Version", "CreatedAt", "DeletedAt", "Status",
		// Shown as the calls the job had.
		"Connectors",
	},
	reflect.TypeFor[model.JobSpec](): {
		"DisplayName", "Template", "Engine", "Source", "Command", "Kernel", "Parameters", "Env", "Environment", "Run", "Schedule", "Paused", "History", "Notify",
	},
	reflect.TypeFor[model.JobSource]():     {"Path"},
	reflect.TypeFor[model.JobParameter]():  {"Name", "Type", "Default"},
	reflect.TypeFor[model.EnvVar]():        {"Name", "Value"},
	reflect.TypeFor[model.Environment]():   {"Source", "ID", "Name", "Version", "Digest"},
	reflect.TypeFor[model.JobRunPolicy]():  {"Timeout", "Retries", "CellTimeout"},
	reflect.TypeFor[model.JobSchedule]():   {"Cron", "TimeZone", "Concurrency", "StartingDeadline", "Paused"},
	reflect.TypeFor[model.JobHistory]():    {"KeepRuns", "KeepSucceeded", "KeepFailed"},
	reflect.TypeFor[model.JobNotify]():     {"OnFailure", "OnSuccess"},
	reflect.TypeFor[model.JobStatus]():     nil,
	reflect.TypeFor[model.JobConnectors](): nil,
	reflect.TypeFor[model.AppResources]():  nil,
	reflect.TypeFor[metav1.Duration]():     nil,
	reflect.TypeFor[resource.Quantity]():   nil,
	reflect.TypeFor[time.Time]():           nil,
}

// What a job has that settingsOf has no words for.
const (
	itsSchedule    = "its schedule"
	itsCommand     = "its command"
	anotherSetting = "one of its settings"
)

// none is the value of a setting that is not there, and noWords that of one
// there are no words for.
const (
	none    = "None"
	noWords = "Not shown here"
)

// setting is one thing a job is set to, in words; quiet when that is what a
// job has that sets nothing.
type setting struct {
	label, value string
	quiet        bool
}

// settingsOf is all that next sets, a line each, and, when it changes cur,
// what each line that differs said before. unshown names what there are no
// words for. A setting left as every job has it is left out.
func settingsOf(cur, next *model.Job) (out []actions.Change, unshown []string) {
	// Its approved calls give next's runs their token (model.Job.HasRunToken).
	now, unshown := settingWords(next, true)
	if cur == nil {
		for _, s := range now {
			if !s.quiet {
				out = append(out, actions.Change{Field: s.label, To: s.value})
			}
		}
		return out, unshown
	}
	was, before := settingWords(cur, cur.HasRunToken())
	for _, w := range before {
		// What it is changed from cannot be shown either.
		if !slices.Contains(unshown, w) {
			unshown = append(unshown, w)
		}
	}
	old := map[string]string{}
	for _, s := range was {
		old[s.label] = s.value
	}
	for _, s := range now {
		from, had := old[s.label]
		delete(old, s.label)
		if !had {
			from = none
		}
		switch {
		case from != s.value:
			out = append(out, actions.Change{Field: s.label, From: from, To: s.value})
		case !s.quiet:
			out = append(out, actions.Change{Field: s.label, To: s.value})
		}
	}
	for _, s := range was { // a parameter or variable no longer there
		if from, gone := old[s.label]; gone {
			out = append(out, actions.Change{Field: s.label, From: from, To: none})
		}
	}
	return out, unshown
}

// asksPeople is what the run token lets a workflow job's runs do besides
// connector calls (mcp's run tools).
const asksPeople = "Send questions and notices to anyone here in your name, and keep notes from run to run"

// settingWords is all that j sets; runToken is whether its runs get one.
func settingWords(j *model.Job, runToken bool) (out []setting, unshown []string) {
	s := &j.Spec
	add := func(label, value, usual string) {
		out = append(out, setting{label, value, value == usual})
	}
	yes := func(b bool) string {
		if b {
			return "Yes"
		}
		return "No"
	}
	add("Name", s.DisplayName, s.DisplayName)
	short, _ := naming.WorkspaceName(s.DisplayName)
	add("Short name", j.Name, short)
	sc, when := s.Schedule, "Run on demand"
	if sc == nil {
		sc = &model.JobSchedule{}
	} else if when = schedule.Words(sc.Cron, sc.TimeZone); when == "" {
		when, unshown = "As stored: "+sc.Cron+" ("+sc.TimeZone+")", append(unshown, itsSchedule)
	}
	add("Schedule", when, "")
	add("Schedule paused", yes(sc.Paused), "No")
	add("Events paused", yes(s.Paused), "No")
	overlap := map[string]string{
		"": "The next one is skipped", "Forbid": "The next one is skipped", "Allow": "The next one starts beside it", "Replace": "It is stopped and the next one starts",
	}[sc.Concurrency]
	add("When a run is still going", overlap, "The next one is skipped")
	add("A late run may start for", durationText(sc.StartingDeadline), none)
	command, ok := runsText(s)
	if !ok {
		command, unshown = noWords, append(unshown, itsCommand)
	}
	add("Command", command, "")
	also := none
	if s.Engine == model.EngineWorkflow && runToken {
		also = asksPeople
	}
	add("Its runs can also", also, none)
	add("Kernel", orNone(s.Kernel), none)
	add("Template", s.Template, "")
	add("Size", sizeText(j), none)
	software := none
	if e := s.Environment; e != nil {
		// Two may have one name, and one version may be copied anew.
		software = e.Name
		if e.Version != "" {
			software += ", version " + e.Version
		}
		software += " (" + e.ID + " in " + e.Source + ", files " + e.Digest[:min(12, len(e.Digest))] + ")"
	}
	add("Environment", software, none)
	for _, p := range s.Parameters {
		out = append(out, setting{label: "Parameter " + p.Name, value: quoted(p.Default) + " (" + p.Type + ")"})
	}
	for _, e := range s.Env {
		out = append(out, setting{label: "Variable " + e.Name, value: quoted(e.Value)})
	}
	add("A run is stopped after", durationText(s.Run.Timeout), none)
	add("A step is stopped after", durationText(s.Run.CellTimeout), none)
	add("Tries again when the platform fails", strconv.Itoa(int(s.Run.Retries)), "0")
	add("Notice when a run fails", yes(ptr.Deref(s.Notify.OnFailure, true)), "Yes")
	add("Notice when a run succeeds", yes(s.Notify.OnSuccess), "No")
	usual := &model.Job{}
	usual.ApplyDefaults()
	add("Finished runs kept", historyText(s.History), historyText(usual.Spec.History))
	if actions.Unlisted(j, shownFields) {
		unshown = append(unshown, anotherSetting)
	}
	return out, unshown
}

// runsText is what s runs; false when its command cannot be written.
func runsText(s *model.JobSpec) (string, bool) {
	switch {
	case s.Engine == bashEngine:
		return "The bash script " + strings.Join(s.Command, "\n") + with(s.Source.Path), true
	case s.RunsCommand():
		line, err := cmdline.Join(s.Command)
		return line + with(s.Source.Path), err == nil
	case s.Engine == model.EngineWorkflow:
		return "The task " + strings.Join(s.Command, " ") + " of the workflow " + s.Source.Path, true
	}
	return s.Source.Path + " with " + s.Engine, true
}

// with is the file a command names beside its line, "" for none.
func with(file string) string {
	if file == "" {
		return ""
	}
	return "\nwith the file " + file
}

// quoted is a value that may be any text, none and the empty one included.
func quoted(s string) string { return `"` + s + `"` }

// orNone is s, or none when it is not set: a name that is the same word is
// quoted.
func orNone(s string) string {
	switch s {
	case "":
		return none
	case none:
		return quoted(s)
	}
	return s
}

func sizeText(j *model.Job) string {
	if r := j.Resources; r != nil {
		return r.CPU.String() + " CPU, " + r.Memory.String() + " memory"
	}
	return orNone(j.Size)
}

func historyText(h model.JobHistory) string {
	return fmt.Sprintf("%d, the pods of %d that succeeded and %d that failed", h.KeepRuns, ptr.Deref(h.KeepSucceeded, 0), ptr.Deref(h.KeepFailed, 0))
}

func durationText(d *metav1.Duration) string {
	switch {
	case d == nil:
		return none
	case d.Duration%time.Minute == 0 && d.Duration > 0:
		return reasons.Minutes(int32(d.Duration / time.Minute))
	case d.Duration%time.Second == 0 && d.Duration > 0:
		return strconv.Itoa(int(d.Duration/time.Second)) + " seconds"
	}
	return d.Duration.String()
}

// show adds to d.planned all of the job for the person who approves it: what
// it is called, each setting, the team a new one goes to, the secrets it binds
// (bound) and whether its runs get an API token, and for a change what it
// had. tpl is next's template.
func (s *API) show(ctx context.Context, d *jobDraft, next *model.Job, tpl *model.Template, bound []model.SecretBinding) error {
	p := &d.planned
	p.DisplayName = next.Spec.DisplayName
	if d.current != nil {
		p.DisplayName = d.current.Spec.DisplayName
	}
	p.Settings, p.Unshown = settingsOf(d.current, next)
	if d.current == nil {
		p.Settings = append(p.Settings, s.teamSetting(authn.User(ctx), d.form.Team)...)
	}
	token := actions.Change{Field: "API token", To: tokenText(tpl)}
	if d.current != nil && d.current.Spec.Template != tpl.Name {
		was, err := s.DB.Templates().Get(ctx, d.current.Spec.Template)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return problem.Internal("read template", err)
		case tokenText(&was) != token.To:
			token.From = tokenText(&was)
		}
	}
	p.Settings = append(p.Settings, actions.Change{Field: "Secrets", To: secretsText(bound)}, token)
	if d.current == nil || d.current.Connectors == nil {
		return nil
	}
	void, err := GrantVoid(ctx, s.DB, d.current, time.Now())
	if err != nil {
		return problem.Internal("check job grant", err)
	}
	if void == "" {
		p.Had = d.current.Connectors
	}
	return nil
}

// teamSetting is the team a new job of who goes to, when who has several to
// pick from: then the form names one.
func (s *API) teamSetting(who authz.Principal, team string) []actions.Change {
	if !s.Namespaces.Several(who) {
		return nil
	}
	return []actions.Change{{Field: "Team", To: team}}
}

// secretsText is the secrets bound, each with the variable it fills.
func secretsText(bound []model.SecretBinding) string {
	out := make([]string, len(bound))
	for i, b := range bound {
		out[i] = b.Secret + " in the variable " + b.Env
	}
	return orNone(strings.Join(out, ", "))
}

func tokenText(tpl *model.Template) string {
	if model.DefaultAPIAccess(tpl) == model.APIAccessNone {
		return none
	}
	return "Each run gets one that acts as you"
}
