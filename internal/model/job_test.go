package model_test

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/model"
)

// newConnectors is a valid grant: a read call with no rule and a write call
// with one, approved by the owner.
func newConnectors(edit func(*model.JobConnectors)) *model.JobConnectors {
	c := &model.JobConnectors{
		Calls: []model.JobConnectorCall{
			{Tool: "github__list_issues", ConnectorID: "c1", ConnectorURL: "https://gh.example/mcp", Mode: "read"},
			{Tool: "gmail__send_message", ConnectorID: "c2", ConnectorURL: "https://gm.example/mcp", Mode: "write"},
		},
		Rules:      []model.JobRuleUse{{Template: "recipient-is-owner", Params: json.RawMessage(`{"tool":"gmail__send_message"}`)}},
		Described:  []model.JobRule{{Title: "Mail only you", Description: "Every recipient is you.", Template: "recipient-is-owner"}},
		Plan:       "plan-1",
		ApprovedBy: "alice-aaaaaaaa",
		ApprovedAt: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC),
		RunsDigest: "abc",
	}
	if edit != nil {
		edit(c)
	}
	return c
}

func manyCalls(n int) []model.JobConnectorCall {
	calls := make([]model.JobConnectorCall, n)
	for i := range calls {
		calls[i] = model.JobConnectorCall{Tool: fmt.Sprintf("github__tool_%d", i), ConnectorID: "c1", ConnectorURL: "https://gh.example/mcp", Mode: "read"}
	}
	return calls
}

func TestJobConnectorsValidate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*model.JobConnectors)
		field string // "" when valid
		subs  []string
	}{
		{name: "a grant with no calls is refused", edit: func(c *model.JobConnectors) { c.Calls = nil }, field: "connectors.calls", subs: []string{"at least one call"}},
		{name: "a tool listed twice is refused", edit: func(c *model.JobConnectors) {
			c.Calls = append(c.Calls, c.Calls[0])
		}, field: "connectors.calls[2].tool", subs: []string{"github__list_issues", "more than once"}},
		{name: "17 calls are refused", edit: func(c *model.JobConnectors) { c.Calls = manyCalls(17) }, field: "connectors.calls", subs: []string{"at most 16"}},
		{name: "16 calls are allowed", edit: func(c *model.JobConnectors) { c.Calls, c.Rules, c.Described = manyCalls(16), nil, nil }},
		{name: "17 rule uses are refused", edit: func(c *model.JobConnectors) {
			for range 16 {
				c.Rules = append(c.Rules, c.Rules[0])
				c.Described = append(c.Described, c.Described[0])
			}
		}, field: "connectors.rules", subs: []string{"at most 16"}},
		{name: "a write call with no rule use is refused", edit: func(c *model.JobConnectors) { c.Rules, c.Described = nil, nil }, field: "connectors.calls[1].tool", subs: []string{"gmail__send_message", "write", "rule"}},
		{name: "a write call whose only rule names another tool is refused", edit: func(c *model.JobConnectors) {
			c.Rules[0].Params = json.RawMessage(`{"tool":"github__list_issues","n":3}`)
		}, field: "connectors.calls[1].tool", subs: []string{"gmail__send_message"}},
		{name: "a rule naming the short tool name does not cover the call", edit: func(c *model.JobConnectors) {
			c.Rules[0].Params = json.RawMessage(`{"tool":"send_message"}`)
		}, field: "connectors.calls[1].tool", subs: []string{"gmail__send_message"}},
		{name: "a rule use whose params have no tool is refused", edit: func(c *model.JobConnectors) {
			c.Rules = append(c.Rules, model.JobRuleUse{Template: "max-calls-per-run", Params: json.RawMessage(`{"n":3}`)})
			c.Described = append(c.Described, c.Described[0])
		}, field: "connectors.rules[1].params", subs: []string{"tool"}},
		{name: "a rule use whose tool is not a string is refused", edit: func(c *model.JobConnectors) {
			c.Rules[0].Params = json.RawMessage(`{"tool":7}`)
		}, field: "connectors.rules[0].params", subs: []string{"tool"}},
		{name: "a rule use whose params are not an object is refused", edit: func(c *model.JobConnectors) {
			c.Rules[0].Params = json.RawMessage(`["gmail__send_message"]`)
		}, field: "connectors.rules[0].params", subs: []string{"tool"}},
		{name: "a rule use with no params is refused", edit: func(c *model.JobConnectors) { c.Rules[0].Params = nil }, field: "connectors.rules[0].params", subs: []string{"tool"}},
		{name: "a read call needs no rule use", edit: func(c *model.JobConnectors) { c.Calls = c.Calls[:1]; c.Rules, c.Described = nil, nil }},
		{name: "a write call covered by max-calls-per-run passes here", edit: func(c *model.JobConnectors) {
			c.Rules = []model.JobRuleUse{{Template: "max-calls-per-run", Params: json.RawMessage(`{"tool":"gmail__send_message","n":3}`)}}
		}},
		{name: "fewer descriptions than rule uses are refused", edit: func(c *model.JobConnectors) { c.Described = nil }, field: "connectors.described", subs: []string{"one entry per rule use"}},
		{name: "more descriptions than rule uses are refused", edit: func(c *model.JobConnectors) {
			c.Described = append(c.Described, c.Described[0])
		}, field: "connectors.described", subs: []string{"one entry per rule use"}},
		{name: "a plan with no approver is refused", edit: func(c *model.JobConnectors) { c.ApprovedBy = "" }, field: "connectors.plan", subs: []string{"set together"}},
		{name: "a plan with no approval time is refused", edit: func(c *model.JobConnectors) { c.ApprovedAt = time.Time{} }, field: "connectors.plan", subs: []string{"set together"}},
		{name: "a plan with no digest is refused", edit: func(c *model.JobConnectors) { c.RunsDigest = "" }, field: "connectors.plan", subs: []string{"set together"}},
		{name: "an approver with no plan is refused", edit: func(c *model.JobConnectors) { c.Plan = "" }, field: "connectors.plan", subs: []string{"set together"}},
		{name: "an end date after the approval is allowed", edit: func(c *model.JobConnectors) {
			end := c.ApprovedAt.Add(time.Hour)
			c.Until = &end
		}},
		{name: "an end date at the approval is refused", edit: func(c *model.JobConnectors) {
			end := c.ApprovedAt
			c.Until = &end
		}, field: "connectors.until", subs: []string{"after"}},
		{name: "a call with no mode is refused", edit: func(c *model.JobConnectors) { c.Calls[0].Mode = "" }, field: "connectors.calls[0].mode", subs: []string{`""`, `"read"`, `"write"`}},
		{name: "a call with mode Write is refused", edit: func(c *model.JobConnectors) { c.Calls[1].Mode = "Write" }, field: "connectors.calls[1].mode", subs: []string{`"Write"`, `"read"`, `"write"`}},
		{name: "a rule use naming no listed call is refused", edit: func(c *model.JobConnectors) {
			c.Rules = append(c.Rules, model.JobRuleUse{Template: "max-calls-per-run", Params: json.RawMessage(`{"tool":"slack__post_message","n":3}`)})
			c.Described = append(c.Described, c.Described[0])
		}, field: "connectors.rules[1].params", subs: []string{"slack__post_message", "no call"}},
		{name: "a complete grant is valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := newConnectors(tc.edit).Validate()
			if tc.field == "" {
				valid(t, err)
				return
			}
			wantInvalid(t, err, tc.field, tc.subs...)
		})
	}
}

// newDigestJob is a scheduled papermill job with every field the digest
// reads set.
func newDigestJob() *model.Job {
	return &model.Job{
		ID: "j1", Name: "nightly", Owner: "alice-aaaaaaaa",
		Spec: model.JobSpec{
			DisplayName: "Nightly",
			Template:    "lab",
			Engine:      "papermill",
			Source:      model.JobSource{Path: "work/sync.ipynb"},
			Kernel:      "python3",
			Parameters:  []model.JobParameter{{Name: "days", Type: "integer", Default: "1"}},
			Env:         []model.EnvVar{{Name: "B_MODE", Value: "fast"}, {Name: "A_REGION", Value: "eu"}},
			Environment: &model.Environment{Source: "nebi", ID: "e1", Name: "data", Digest: "d1"},
			Schedule: &model.JobSchedule{
				Cron: "0 3 * * *", TimeZone: "Europe/Berlin", Concurrency: "Forbid",
				StartingDeadline: &metav1.Duration{Duration: time.Minute},
			},
		},
	}
}

func TestRunsDigest(t *testing.T) {
	base := newDigestJob().RunsDigest()
	for _, tc := range []struct {
		name    string
		edit    func(*model.Job)
		changed bool
		// golden, when set, is the exact digest the edited job must have.
		golden string
	}{
		// Golden: a fixed job with every digest field set (newDigestJob plus a
		// command). A grant stores this digest and is void when the job's
		// digest differs, so changing this value, or the code that makes
		// it, voids every stored grant on upgrade.
		{name: "a fixed job with every digest field set has the golden digest", edit: func(j *model.Job) {
			j.Spec.Command = []string{"--log-output"}
		}, golden: "476d9e5bccdade99527da0e09617065bdaf8c5095e0ca5bb81289cc3148a9159"},
		{name: "a new command changes it", edit: func(j *model.Job) { j.Spec.Command = []string{"python", "sync.py"} }, changed: true},
		{name: "a new engine changes it", edit: func(j *model.Job) { j.Spec.Engine = "marimo" }, changed: true},
		{name: "a new source path changes it", edit: func(j *model.Job) { j.Spec.Source.Path = "work/other.ipynb" }, changed: true},
		{name: "a new template changes it", edit: func(j *model.Job) { j.Spec.Template = "gpu" }, changed: true},
		{name: "a new kernel changes it", edit: func(j *model.Job) { j.Spec.Kernel = "ir" }, changed: true},
		{name: "a new parameter default changes it", edit: func(j *model.Job) { j.Spec.Parameters[0].Default = "7" }, changed: true},
		{name: "a new environment changes it", edit: func(j *model.Job) { j.Spec.Environment.Digest = "d2" }, changed: true},
		{name: "no environment changes it", edit: func(j *model.Job) { j.Spec.Environment = nil }, changed: true},
		{name: "a new env value changes it", edit: func(j *model.Job) { j.Spec.Env[0].Value = "slow" }, changed: true},
		{name: "an added env variable changes it", edit: func(j *model.Job) {
			j.Spec.Env = append(j.Spec.Env, model.EnvVar{Name: "C", Value: "1"})
		}, changed: true},
		{name: "a new cron expression changes it", edit: func(j *model.Job) { j.Spec.Schedule.Cron = "0 4 * * *" }, changed: true},
		{name: "a new time zone changes it", edit: func(j *model.Job) { j.Spec.Schedule.TimeZone = "UTC" }, changed: true},
		{name: "removing the schedule changes it", edit: func(j *model.Job) { j.Spec.Schedule = nil }, changed: true},
		{name: "pausing keeps it", edit: func(j *model.Job) { j.Spec.Schedule.Paused = true }},
		{name: "a new overlap rule keeps it", edit: func(j *model.Job) { j.Spec.Schedule.Concurrency = "Replace" }},
		{name: "a new starting deadline keeps it", edit: func(j *model.Job) { j.Spec.Schedule.StartingDeadline = nil }},
		{name: "a new display name keeps it", edit: func(j *model.Job) { j.Spec.DisplayName = "Nightly sync" }},
		{name: "run limits, history, notices, size and mark keep it", edit: func(j *model.Job) {
			j.Spec.Run.Retries = 3
			j.Spec.History.KeepRuns = 50
			j.Spec.Notify.OnSuccess = true
			j.Size, j.MadeBy, j.Version = "large", "agent-1", 9
		}},
		{name: "the same env in another slice order keeps it", edit: func(j *model.Job) {
			j.Spec.Env = []model.EnvVar{j.Spec.Env[1], j.Spec.Env[0]}
		}},
		{name: "a round trip through JSON keeps it", edit: func(j *model.Job) {
			b, err := json.Marshal(j)
			if err != nil {
				t.Fatal(err)
			}
			*j = model.Job{}
			if err := json.Unmarshal(b, j); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newDigestJob()
			tc.edit(j)
			got := j.RunsDigest()
			if tc.golden != "" {
				if got != tc.golden {
					t.Fatalf("digest = %s, want the golden %s", got, tc.golden)
				}
				return
			}
			if (got != base) != tc.changed {
				t.Fatalf("digest changed = %v, want %v", got != base, tc.changed)
			}
		})
	}
}

func TestRunsDigestOfAJobWithNoScheduleChangesWhenOneIsAdded(t *testing.T) {
	for _, tc := range []struct {
		name     string
		schedule *model.JobSchedule
		changed  bool
	}{
		{name: "no schedule keeps it", schedule: nil},
		{name: "adding a schedule changes it", schedule: &model.JobSchedule{Cron: "0 3 * * *", TimeZone: "UTC"}, changed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newDigestJob()
			j.Spec.Schedule = nil
			base := j.RunsDigest()
			j.Spec.Schedule = tc.schedule
			if got := j.RunsDigest(); (got != base) != tc.changed {
				t.Fatalf("digest changed = %v, want %v", got != base, tc.changed)
			}
		})
	}
}

// A slice the stored JSON leaves out reads back nil, so an empty slice and
// a nil one are the same job to the digest.
func TestRunsDigestTreatsAnEmptySliceAsNone(t *testing.T) {
	for _, tc := range []struct {
		name  string
		empty func(*model.Job)
		none  func(*model.Job)
	}{
		{name: "an empty env is no env", empty: func(j *model.Job) { j.Spec.Env = []model.EnvVar{} }, none: func(j *model.Job) { j.Spec.Env = nil }},
		{name: "empty parameters are no parameters", empty: func(j *model.Job) { j.Spec.Parameters = []model.JobParameter{} }, none: func(j *model.Job) { j.Spec.Parameters = nil }},
		{name: "an empty command is no command", empty: func(j *model.Job) { j.Spec.Command = []string{} }, none: func(j *model.Job) { j.Spec.Command = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			empty, none := newDigestJob(), newDigestJob()
			tc.empty(empty)
			tc.none(none)
			if empty.RunsDigest() != none.RunsDigest() {
				t.Fatal("an empty slice and a nil one give different digests")
			}
		})
	}
}

func TestRunsDigestIsHexSHA256AndLeavesEnvAlone(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check func(t *testing.T, j *model.Job, digest string)
	}{
		{name: "the digest is 64 hex characters", check: func(t *testing.T, _ *model.Job, d string) {
			if len(d) != 64 {
				t.Fatalf("digest %q is not 64 hex characters", d)
			}
			if _, err := hex.DecodeString(d); err != nil {
				t.Fatalf("digest %q is not hex: %v", d, err)
			}
		}},
		{name: "the job's env keeps its order", check: func(t *testing.T, j *model.Job, _ string) {
			if j.Spec.Env[0].Name != "B_MODE" {
				t.Fatalf("RunsDigest reordered the job's env: %v", j.Spec.Env)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newDigestJob()
			tc.check(t, j, j.RunsDigest())
		})
	}
}

func TestJobRuleUseTool(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params string
		want   string
	}{
		{"tool present", `{"tool":"google-gmail__send_message","n":3}`, "google-gmail__send_message"},
		{"tool absent", `{"n":3}`, ""},
		{"tool not a string", `{"tool":7}`, ""},
		{"params an array", `["gmail__send_message"]`, ""},
		{"params not JSON", `not json`, ""},
		{"params empty", ``, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := model.JobRuleUse{Template: "max-calls-per-run", Params: json.RawMessage(tc.params)}
			if got := u.Tool(); got != tc.want {
				t.Errorf("Tool() = %q, want %q", got, tc.want)
			}
		})
	}
}

// A workflow job runs one pixi task of a folder: the folder and one task
// name are required, and the task is a name, never a command line.
func TestAWorkflowJobRunsOneTaskOfAFolder(t *testing.T) {
	ok := model.JobSpec{Template: "jobs-python", Engine: "workflow", Source: model.JobSource{Path: "Workflows/sales/v1"}, Command: []string{"report"}}
	job := model.Job{Name: "sales", Owner: "alice-1", Spec: ok}
	job.ApplyDefaults()
	if err := job.Validate(); err != nil {
		t.Fatalf("a valid workflow job: %v", err)
	}
	for name, change := range map[string]func(*model.JobSpec){
		"no folder":      func(s *model.JobSpec) { s.Source.Path = "" },
		"no task":        func(s *model.JobSpec) { s.Command = nil },
		"two tasks":      func(s *model.JobSpec) { s.Command = []string{"a", "b"} },
		"a command line": func(s *model.JobSpec) { s.Command = []string{"report; rm -rf ~"} },
		"a flag":         func(s *model.JobSpec) { s.Command = []string{"--help"} },
		"a kernel":       func(s *model.JobSpec) { s.Kernel = "python3" },
	} {
		bad := job
		bad.Spec.Command = slices.Clone(ok.Command)
		change(&bad.Spec)
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// A schedule that never runs is refused for a new job and for a change of the
// schedule; a job stored with one can still be changed otherwise, paused say.
func TestAJobStoredWithAScheduleThatNeverRuns(t *testing.T) {
	t.Parallel()
	never := func() *model.Job {
		j := &model.Job{Name: "nightly", Owner: "alice", Spec: model.JobSpec{
			DisplayName: "Nightly", Template: "lab", Engine: "command", Command: []string{"true"},
			Schedule: &model.JobSchedule{Cron: "0 9 31 2 *", TimeZone: "Europe/London"},
		}}
		j.ApplyDefaults()
		return j
	}
	if err := never().Validate(); err == nil {
		t.Error("a new job that never runs is taken")
	}
	paused, moved, usual := never(), never(), never()
	paused.Spec.Schedule.Paused = true
	moved.Spec.Schedule.Cron = "0 9 30 2 *"
	usual.Spec.Schedule.Cron = "0 9 * * 1"
	if err := paused.ValidateUpdate(never()); err != nil {
		t.Errorf("pausing it: %v", err)
	}
	if err := usual.ValidateUpdate(never()); err != nil {
		t.Errorf("giving it a schedule: %v", err)
	}
	if moved.ValidateUpdate(never()) == nil || never().ValidateUpdate(usual) == nil {
		t.Error("a change to a schedule that never runs is taken")
	}
}

// previousConnectors is a grant as the version before end dates reads and
// writes it: a field it does not know is dropped when it saves the job.
type previousConnectors struct {
	Calls      []model.JobConnectorCall `json:"calls"`
	Rules      []model.JobRuleUse       `json:"rules,omitempty"`
	Described  []model.JobRule          `json:"described,omitempty"`
	Plan       string                   `json:"plan"`
	ApprovedBy string                   `json:"approvedBy"`
	ApprovedAt time.Time                `json:"approvedAt"`
	RunsDigest string                   `json:"runsDigest"`
}

func reread(t *testing.T, in, out any) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
}

// A grant's end date is stored as one more rule use, which the version
// before end dates refuses every call for, keeps when it saves the job, and
// shows in words. Reading it back gives the grant as it was.
func TestAGrantsEndDateIsStoredAsARule(t *testing.T) {
	end := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
	for name, edit := range map[string]func(*model.JobConnectors){
		"with rules":    func(c *model.JobConnectors) { c.Until = &end },
		"with no rules": func(c *model.JobConnectors) { c.Until, c.Calls, c.Rules, c.Described = &end, c.Calls[:1], nil, nil },
		"no end date":   func(*model.JobConnectors) {},
	} {
		t.Run(name, func(t *testing.T) {
			want := newConnectors(edit)
			var old previousConnectors
			reread(t, want, &old)
			rules := len(want.Rules)
			if want.Until != nil {
				if len(old.Rules) != rules+1 || len(old.Described) != rules+1 {
					t.Fatalf("stored rules %+v, described %+v, want one more than %d", old.Rules, old.Described, rules)
				}
				if got := old.Rules[rules]; got.Template != "approval-ends" || string(got.Params) != `{"until":"2027-01-31T18:00:00Z"}` {
					t.Errorf("stored end date %s %s", got.Template, got.Params)
				}
				if got := old.Described[rules].Title; got != "The approval ends on 31 Jan 2027, 18:00 UTC" {
					t.Errorf("end date in words %q", got)
				}
			} else if len(old.Rules) != rules {
				t.Errorf("stored rules %+v, want %d", old.Rules, rules)
			}
			var got model.JobConnectors
			reread(t, old, &got)
			if !reflect.DeepEqual(&got, want) {
				t.Errorf("read back %+v\nwant %+v", got, want)
			}
			if len(want.Rules) != rules {
				t.Errorf("storing the grant changed its rules to %+v", want.Rules)
			}
		})
	}
}

// An end date that cannot be read stays a rule no template has, so every
// call is refused: it never reads as no end date.
func TestAnUnreadableEndDateStaysARule(t *testing.T) {
	for _, params := range []string{`{}`, `{"until":null}`, `{"until":"soon"}`, `{"until":"2027-01-31T18:00:00Z","x":1}`, `[]`} {
		old := previousConnectors{
			Rules:     []model.JobRuleUse{{Template: "approval-ends", Params: json.RawMessage(params)}},
			Described: []model.JobRule{{Template: "approval-ends", Title: "t"}},
		}
		var got model.JobConnectors
		reread(t, old, &got)
		if got.Until != nil || len(got.Rules) != 1 || len(got.Described) != 1 {
			t.Errorf("%s read as until %v, rules %+v", params, got.Until, got.Rules)
		}
	}
}
