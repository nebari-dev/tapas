package jobs

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/placementperteam"
	"github.com/nebari-dev/javo/internal/gateway/namespaces"
	"github.com/nebari-dev/javo/internal/model"
)

// weekly is a scheduled command job that sets nothing else.
func weekly() *model.Job {
	j := &model.Job{Name: "weekly-review", Owner: "alice", Size: "small", Spec: model.JobSpec{
		DisplayName: "Weekly review", Template: "lab", Engine: "command", Command: []string{"python", "review.py", "--team=a b"},
		Schedule: &model.JobSchedule{Cron: "0 9 * * 1", TimeZone: "Europe/London"},
	}}
	j.ApplyDefaults()
	return j
}

// everything is a job with a value in every setting.
func everything() *model.Job {
	j := weekly()
	s := &j.Spec
	s.Source.Path, s.Kernel = "review.py", "python3"
	s.Parameters = []model.JobParameter{{Name: "days", Type: "integer", Default: "7"}}
	s.Env = []model.EnvVar{{Name: "MODE", Value: "full"}}
	s.Environment = &model.Environment{Source: "nebi", ID: "e-1", Name: "reviews", Version: "3", Digest: "d"}
	s.Run = model.JobRunPolicy{Timeout: &metav1.Duration{Duration: 2 * time.Hour}, Retries: 2, CellTimeout: &metav1.Duration{Duration: time.Minute}}
	s.Schedule.StartingDeadline, s.Schedule.Paused, s.Schedule.Concurrency = &metav1.Duration{Duration: 10 * time.Minute}, true, "Allow"
	s.Notify.OnSuccess = true
	return j
}

// A new job is told by what it sets; what every job has is left out.
func TestANewJobsSettingsAreSaidInWords(t *testing.T) {
	t.Parallel()
	got, unshown := settingsOf(nil, weekly())
	want := []actions.Change{
		{Field: "Schedule", To: "Every Monday at 09:00 (Europe/London)"}, {Field: "Command", To: "python review.py '--team=a b'"},
		{Field: "Template", To: "lab"}, {Field: "Size", To: "small"},
	}
	if !slices.Equal(got, want) || len(unshown) != 0 {
		t.Errorf("settings %q, not shown %q", got, unshown)
	}
	got, unshown = settingsOf(nil, everything())
	for _, c := range []actions.Change{
		{Field: "Schedule paused", To: "Yes"}, {Field: "When a run is still going", To: "The next one starts beside it"},
		{Field: "A late run may start for", To: "10 minutes"}, {Field: "Command", To: "python review.py '--team=a b'\nwith the file review.py"},
		{Field: "Kernel", To: "python3"}, {Field: "Environment", To: "reviews, version 3 (e-1 in nebi, files d)"}, {Field: "Parameter days", To: `"7" (integer)`},
		{Field: "Variable MODE", To: `"full"`}, {Field: "A run is stopped after", To: "2 hours"}, {Field: "A step is stopped after", To: "1 minute"},
		{Field: "Tries again when the platform fails", To: "2"}, {Field: "Notice when a run succeeds", To: "Yes"},
	} {
		if !slices.Contains(got, c) {
			t.Errorf("settings %q lack %q", got, c)
		}
	}
	if len(unshown) != 0 {
		t.Errorf("not shown %q", unshown)
	}
}

// What there are no words for is named, so that a card does not pass for all
// of the job.
func TestAJobWithSomethingThatHasNoWordsSaysSo(t *testing.T) {
	t.Parallel()
	odd := weekly()
	odd.Spec.Schedule.Cron = "*/7 * * * *"
	if got, unshown := settingsOf(nil, odd); !slices.Equal(unshown, []string{itsSchedule}) || !slices.Contains(got, actions.Change{Field: "Schedule", To: "As stored: */7 * * * * (Europe/London)"}) {
		t.Errorf("settings %q, not shown %q", got, unshown)
	}
	// What the schedule was is part of the change.
	was := actions.Change{Field: "Schedule", From: "As stored: */7 * * * * (Europe/London)", To: "Every Monday at 09:00 (Europe/London)"}
	if got, unshown := settingsOf(odd, weekly()); !slices.Equal(unshown, []string{itsSchedule}) || !slices.Contains(got, was) {
		t.Errorf("settings %q, not shown %q", got, unshown)
	}
	copied := weekly()
	copied.Installed = &model.JobInstalled{Workflow: "reviews", Version: 2}
	if _, unshown := settingsOf(nil, copied); !slices.Equal(unshown, []string{anotherSetting}) {
		t.Errorf("not shown %q", unshown)
	}
}

// A change says what each setting was, and what is no longer there.
func TestAChangeOfAJobSaysWhatItWas(t *testing.T) {
	t.Parallel()
	cur, next := everything(), weekly()
	next.Spec.Schedule.Cron = "30 8 * * 2"
	next.Spec.DisplayName = "Tuesday review"
	got, unshown := settingsOf(cur, next)
	for _, c := range []actions.Change{
		{Field: "Name", From: "Weekly review", To: "Tuesday review"}, {Field: "Short name", To: "weekly-review"},
		{Field: "Schedule", From: "Every Monday at 09:00 (Europe/London)", To: "Every Tuesday at 08:30 (Europe/London)"},
		{Field: "Schedule paused", From: "Yes", To: "No"}, {Field: "Parameter days", From: `"7" (integer)`, To: "None"},
		{Field: "Variable MODE", From: `"full"`, To: "None"}, {Field: "Kernel", From: "python3", To: "None"},
		{Field: "Template", To: "lab"},
	} {
		if !slices.Contains(got, c) {
			t.Errorf("settings %q lack %q", got, c)
		}
	}
	if len(unshown) != 0 {
		t.Errorf("not shown %q", unshown)
	}
}

// Every field of a job, one added later included, shows when it changes or
// is said not to: it never goes unseen.
func TestNoFieldOfAJobChangesUnseen(t *testing.T) {
	t.Parallel()
	// Those a plan does not change, or that say nothing about what runs.
	aside := map[string]bool{
		"ID": true, "Namespace": true, "Name": true, "Owner": true, "MadeBy": true, "Version": true, "CreatedAt": true, "DeletedAt": true,
		"Status": true, "Connectors": true,
	}
	for path, change := range leaves(reflect.TypeFor[model.Job](), "") {
		if aside[path] {
			continue
		}
		cur, next := everything(), everything()
		change(reflect.ValueOf(next).Elem())
		got, unshown := settingsOf(cur, next)
		if len(unshown) == 0 && !slices.ContainsFunc(got, func(c actions.Change) bool { return c.From != "" }) {
			t.Errorf("a change of %s goes unseen: %q", path, got)
		}
	}
}

// leaves are the fields of the struct type t by path, each with a change of
// it: a pointer or a list is made to hold one when it has none.
func leaves(t reflect.Type, path string) map[string]func(reflect.Value) {
	out := map[string]func(reflect.Value){}
	switch t {
	case reflect.TypeFor[metav1.Duration]():
		out[path] = func(v reflect.Value) { v.Field(0).SetInt(v.Field(0).Int() + int64(time.Hour)) }
		return out
	case reflect.TypeFor[resource.Quantity]():
		out[path] = func(v reflect.Value) { v.Set(reflect.ValueOf(resource.MustParse("3"))) }
		return out
	case reflect.TypeFor[time.Time](), reflect.TypeFor[model.JobStatus](), reflect.TypeFor[model.JobConnectors]():
		out[path] = func(reflect.Value) {}
		return out
	}
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			at := t.Field(i).Name
			if path != "" {
				at = path + "." + at
			}
			for p, change := range leaves(t.Field(i).Type, at) {
				out[p] = func(v reflect.Value) { change(v.Field(i)) }
			}
		}
	case reflect.Pointer:
		for p, change := range leaves(t.Elem(), path) {
			out[p] = func(v reflect.Value) {
				if v.IsNil() {
					v.Set(reflect.New(t.Elem()))
				}
				change(v.Elem())
			}
		}
	case reflect.Slice:
		for p, change := range leaves(t.Elem(), path) {
			out[p] = func(v reflect.Value) {
				if v.Len() == 0 {
					v.Set(reflect.MakeSlice(t, 1, 1))
				}
				change(v.Index(0))
			}
		}
	case reflect.Bool:
		out[path] = func(v reflect.Value) { v.SetBool(!v.Bool()) }
	case reflect.Int, reflect.Int32, reflect.Int64:
		out[path] = func(v reflect.Value) { v.SetInt(v.Int() + 1) }
	default:
		out[path] = func(v reflect.Value) { v.SetString(v.String() + "x") }
	}
	return out
}

// The runs of a job with the engine workflow can also ask and tell anyone
// here, and keep notes: the plan says so for a new one, for one that becomes a
// workflow, and for one a coding agent made, whose runs could not yet.
func TestAWorkflowJobSaysWhatItsRunsCanAlsoDo(t *testing.T) {
	t.Parallel()
	flow := func(maker string) *model.Job {
		j := weekly()
		j.MadeBy, j.Spec.Engine, j.Spec.Source.Path, j.Spec.Command = maker, model.EngineWorkflow, "flows/review", []string{"run"}
		return j
	}
	can := actions.Change{Field: "Its runs can also", To: "Send questions and notices to anyone here in your name, and keep notes from run to run"}
	gains := actions.Change{Field: can.Field, From: "None", To: can.To}
	for name, tc := range map[string]struct {
		cur, next *model.Job
		want      actions.Change
	}{
		"new":                    {nil, flow(""), can},
		"becomes a workflow":     {weekly(), flow(""), gains},
		"a coding agent made it": {flow("pi"), flow("pi"), gains},
		"was one":                {flow(""), flow(""), can},
		"no longer one":          {flow(""), weekly(), actions.Change{Field: can.Field, From: can.To, To: "None"}},
	} {
		if got, _ := settingsOf(tc.cur, tc.next); !slices.Contains(got, tc.want) {
			t.Errorf("%s: settings %q lack %q", name, got, tc.want)
		}
	}
	if got, _ := settingsOf(nil, weekly()); slices.ContainsFunc(got, func(c actions.Change) bool { return c.Field == can.Field }) {
		t.Errorf("a job that is no workflow says %q", got)
	}
}

// A value that is the text None, or empty, is not one that is not there.
func TestAValueThatSaysNoneIsNotNoValue(t *testing.T) {
	t.Parallel()
	with := func(value string) *model.Job {
		j := weekly()
		j.Spec.Env = []model.EnvVar{{Name: "MODE", Value: value}}
		return j
	}
	for _, tc := range []struct {
		cur, next *model.Job
		want      actions.Change
	}{
		{weekly(), with("None"), actions.Change{Field: "Variable MODE", From: "None", To: `"None"`}},
		{with(""), weekly(), actions.Change{Field: "Variable MODE", From: `""`, To: "None"}},
	} {
		if got, _ := settingsOf(tc.cur, tc.next); !slices.Contains(got, tc.want) {
			t.Errorf("settings %q lack %q", got, tc.want)
		}
	}
	kernel := weekly()
	kernel.Spec.Kernel = "None"
	if got, _ := settingsOf(weekly(), kernel); !slices.Contains(got, actions.Change{Field: "Kernel", From: "None", To: `"None"`}) {
		t.Errorf("settings %q", got)
	}
}

// A new job of a person in more than one team says which it goes to; one of a
// person in a single team has nothing to say.
func TestANewJobSaysItsTeamWhenThereAreSeveral(t *testing.T) {
	t.Parallel()
	teams := []config.Team{{Slug: "research", Group: "research"}, {Slug: "sales", Group: "sales"}}
	for name, tc := range map[string]struct {
		groups []string
		want   []actions.Change
	}{
		"two teams": {[]string{"research", "sales"}, []actions.Change{{Field: "Team", To: "sales"}}},
		"one team":  {[]string{"sales"}, nil},
	} {
		s := &API{Namespaces: namespaces.New(placementperteam.New(config.Namespaces{Teams: teams}), nil)}
		if got := s.teamSetting(authz.Principal{ID: "alice", Groups: tc.groups}, "sales"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
