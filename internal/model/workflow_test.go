package model_test

import (
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
)

const weeklyReport = `
task: report
triggers:
  - kind: schedule
    cron: "0 8 * * 1"
    timeZone: Europe/Berlin
inputs:
  - name: repo
    type: string
    default: example/widgets
    description: The repository to report on
  - name: days
    type: integer
    default: "7"
access:
  calls: [github__list_issues, slack__post_message]
  rules:
    - template: allow-channel
      params: {tool: slack__post_message, channel: reports}
`

func TestParseWorkflowSpecRefusesAFieldTheFormatDoesNotHave(t *testing.T) {
	// A misspelt key must not be dropped: "acess" would leave the
	// installer approving no access while the author meant some.
	_, err := model.ParseWorkflowSpec([]byte(weeklyReport + "acess:\n  calls: [github__delete_repo]\n"))
	if err == nil || !strings.Contains(err.Error(), "acess") {
		t.Fatalf("err = %v, want one naming the unknown field", err)
	}
}

// spec is weeklyReport with the top-level key key replaced by value
// (removed when value is "").
func spec(t *testing.T, key, value string) []byte {
	t.Helper()
	var out []string
	skipping := false
	for _, line := range strings.Split(weeklyReport, "\n") {
		if line != "" && line[0] != ' ' {
			skipping = strings.HasPrefix(line, key+":")
			if skipping && value != "" {
				out = append(out, key+":"+value)
			}
		}
		if !skipping {
			out = append(out, line)
		}
	}
	return []byte(strings.Join(out, "\n"))
}

func TestParseWorkflowSpecChecksWhatRunsAndHowItStarts(t *testing.T) {
	for _, tc := range []struct {
		name, key, value, field, msg string
	}{
		{"no task", "task", "", "task", "required"},
		{"a task that is not a pixi task name", "task", " report; rm -rf ~", "task", "task name"},
		{"no trigger", "triggers", "", "triggers", "at least one"},
		{"a kind that does not exist", "triggers", "\n  - kind: github-push", "triggers[0].kind", "unsupported"},
		{"a schedule with a cron that does not parse", "triggers", "\n  - kind: schedule\n    cron: every monday\n    timeZone: UTC", "triggers[0].cron", ""},
		{"a schedule with an unknown time zone", "triggers", "\n  - kind: schedule\n    cron: \"0 8 * * 1\"\n    timeZone: Mars/Olympus", "triggers[0].timeZone", ""},
		{"a cron without a time zone", "triggers", "\n  - kind: schedule\n    cron: \"0 8 * * 1\"", "triggers[0].timeZone", "together"},
		{"the same kind twice", "triggers", "\n  - kind: schedule\n  - kind: schedule", "triggers[1].kind", "more than once"},
		{"an answer trigger with a cron", "triggers", "\n  - kind: answer\n    cron: \"0 8 * * 1\"\n    timeZone: UTC", "triggers[0].cron", "schedule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := model.ParseWorkflowSpec(spec(t, tc.key, tc.value))
			wantInvalid(t, err, tc.field, tc.msg)
		})
	}
}

func TestParseWorkflowSpecChecksInputsAndAccess(t *testing.T) {
	for _, tc := range []struct {
		name, key, value, field, msg string
	}{
		{"an input type a job has not", "inputs", "\n  - name: repo\n    type: url", "inputs[0].type", "unsupported"},
		{"a default that is not its type", "inputs", "\n  - name: days\n    type: integer\n    default: seven", "inputs[0].default", "integer"},
		{"an input named twice", "inputs", "\n  - name: repo\n    type: string\n  - name: repo\n    type: string", "inputs[1].name", "more than once"},
		{"a long description", "inputs", "\n  - name: repo\n    type: string\n    description: " + strings.Repeat("x", 501), "inputs[0].description", "500"},
		{"a description with a hidden right-to-left override", "inputs", "\n  - name: repo\n    type: string\n    description: \"ok \u202egnp.exe\"", "inputs[0].description", "visible"},
		{"a call not named <connector>__<tool>", "access", "\n  calls: [list_issues]", "access.calls[0]", "<connector>__<tool>"},
		{"a call listed twice", "access", "\n  calls: [github__list_issues, github__list_issues]", "access.calls[1]", "more than once"},
		{"more calls than a job may make", "access", "\n  calls: [" + calls(17) + "]", "access.calls", "at most 16"},
		{"a rule guarding a call not listed", "access", "\n  calls: [github__list_issues]\n  rules:\n    - template: allow-channel\n      params: {tool: slack__post_message}", "access.rules[0].params", "names no call"},
		{"a rule without params.tool", "access", "\n  calls: [github__list_issues]\n  rules:\n    - template: allow-channel\n      params: {channel: reports}", "access.rules[0].params", "tool"},
		{"a rule without a template", "access", "\n  calls: [github__list_issues]\n  rules:\n    - params: {tool: github__list_issues}", "access.rules[0].template", "required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := model.ParseWorkflowSpec(spec(t, tc.key, tc.value))
			wantInvalid(t, err, tc.field, tc.msg)
		})
	}
}

func calls(n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = "github__tool" + strings.Repeat("x", i+1)
	}
	return strings.Join(out, ", ")
}

func TestParseWorkflowSpecTakesAWorkflowThatNeedsNoAccessOrInputs(t *testing.T) {
	s, err := model.ParseWorkflowSpec([]byte("task: report\ntriggers: [{kind: schedule}]\n"))
	valid(t, err)
	if len(s.Access.Calls) != 0 || len(s.Inputs) != 0 {
		t.Errorf("spec = %+v", s)
	}
}

func TestParseWorkflowSpecTakesAScheduleWithoutASuggestedTime(t *testing.T) {
	s, err := model.ParseWorkflowSpec(spec(t, "triggers", "\n  - kind: schedule"))
	valid(t, err)
	if s.Triggers[0].Cron != "" {
		t.Errorf("cron = %q, want none", s.Triggers[0].Cron)
	}
}

// An input with an empty default is optional; one with none must be
// filled by the installer, unless the answer trigger sets it.
func TestInstallerFillsOnlyInputsWithNoDefault(t *testing.T) {
	s, err := model.ParseWorkflowSpec([]byte("task: run\ntriggers: [{kind: answer}]\ninputs:\n" +
		"  - {name: report, type: string, default: \"\"}\n  - {name: region, type: string}\n  - {name: key, type: string}\n  - {name: status, type: string}\n"))
	valid(t, err)
	for name, want := range map[string]bool{"report": false, "region": true, "key": false, "status": false, "nothing": false} {
		if got := s.InstallerFills(name); got != want {
			t.Errorf("InstallerFills(%s) = %v, want %v", name, got, want)
		}
	}
	if got := s.TriggerInputs(); len(got) != 2 || got[0] != "key" || got[1] != "status" {
		t.Errorf("TriggerInputs = %v", got)
	}
	noTrigger, err := model.ParseWorkflowSpec([]byte("task: run\ntriggers: [{kind: schedule}]\ninputs:\n  - {name: key, type: string}\n"))
	valid(t, err)
	if !noTrigger.InstallerFills("key") {
		t.Error("without the answer trigger, key with no default is the installer's to fill")
	}
}

// A workflow may run again when a question it asked is answered: the
// answer trigger, alone or with a schedule.
func TestParseWorkflowSpecTakesTheAnswerTrigger(t *testing.T) {
	s, err := model.ParseWorkflowSpec([]byte("task: talk\ntriggers: [{kind: answer}, {kind: schedule}]\n"))
	valid(t, err)
	if !s.HasTrigger(model.WorkflowTriggerAnswer) || !s.HasTrigger(model.WorkflowTriggerSchedule) {
		t.Errorf("triggers = %+v", s.Triggers)
	}
	if s, _ := model.ParseWorkflowSpec([]byte("task: talk\ntriggers: [{kind: schedule}]\n")); s.HasTrigger(model.WorkflowTriggerAnswer) {
		t.Errorf("a schedule alone has the answer trigger")
	}
}

// Keys match exactly: "TASK" or "Calls" is not the field another reader of
// workflow.yaml would see, so a spec may not hide one behind it.
func TestParseWorkflowSpecRefusesAKeyInAnotherCase(t *testing.T) {
	for _, doc := range []string{
		"TASK: report\ntriggers: [{kind: schedule}]\n",
		"task: report\ntriggers: [{KIND: schedule}]\n",
		"task: report\ntriggers: [{kind: schedule}]\naccess:\n  Calls: [github__delete_repo]\n",
		"task: report\ntask: publish\ntriggers: [{kind: schedule}]\n",
	} {
		if _, err := model.ParseWorkflowSpec([]byte(doc)); err == nil {
			t.Errorf("ParseWorkflowSpec(%q) took it", doc)
		}
	}
}

func TestParseWorkflowSpecReadsAFullSpec(t *testing.T) {
	s, err := model.ParseWorkflowSpec([]byte(weeklyReport))
	if err != nil {
		t.Fatal(err)
	}
	if s.Task != "report" {
		t.Errorf("task = %q", s.Task)
	}
	if len(s.Triggers) != 1 || s.Triggers[0].Kind != "schedule" || s.Triggers[0].Cron != "0 8 * * 1" || s.Triggers[0].TimeZone != "Europe/Berlin" {
		t.Errorf("triggers = %+v", s.Triggers)
	}
	if len(s.Inputs) != 2 || s.Inputs[0].Description != "The repository to report on" || s.Inputs[1].DefaultValue() != "7" {
		t.Errorf("inputs = %+v", s.Inputs)
	}
	if strings.Join(s.Access.Calls, ",") != "github__list_issues,slack__post_message" {
		t.Errorf("calls = %v", s.Access.Calls)
	}
	if len(s.Access.Rules) != 1 || s.Access.Rules[0].Template != "allow-channel" || !strings.Contains(string(s.Access.Rules[0].Params), `"channel":"reports"`) {
		t.Errorf("rules = %+v", s.Access.Rules)
	}
}

// YAML 1.1 reads an unquoted n, y, yes, no, on or off as a boolean, also as
// a key, so a rule's {tool: ..., n: 1} would reach the rule as "false": 1.
// workflow.yaml is read as YAML 1.2: keys stay the words they are.
func TestParseWorkflowSpecKeepsRuleParamNamesAsWritten(t *testing.T) {
	s, err := model.ParseWorkflowSpec([]byte("task: report\ntriggers: [{kind: schedule}]\naccess:\n  calls: [slack__post]\n  rules:\n    - template: max-calls-per-run\n      params: {tool: slack__post, n: 1}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(s.Access.Rules[0].Params); got != `{"n":1,"tool":"slack__post"}` && got != `{"tool":"slack__post","n":1}` {
		t.Fatalf("params = %s, want n kept as n", got)
	}
}

// YAML 1.2 still refuses a key given twice, as YAML 1.1 strict reading did.
func TestParseWorkflowSpecRefusesAKeyGivenTwice(t *testing.T) {
	if _, err := model.ParseWorkflowSpec([]byte("task: report\ntask: other\ntriggers: [{kind: schedule}]\n")); err == nil {
		t.Fatal("a key given twice was taken")
	}
}

// A workflow may start when something happens: the event trigger names the
// declared inputs an event fills, which the installer then does not.
func TestParseWorkflowSpecTakesTheEventTrigger(t *testing.T) {
	s, err := model.ParseWorkflowSpec([]byte("task: triage\ntriggers: [{kind: event, inputs: [title, count]}]\ninputs:\n" +
		"  - {name: title, type: string}\n  - {name: count, type: integer}\n  - {name: team, type: string}\n"))
	valid(t, err)
	if !s.HasTrigger(model.WorkflowTriggerEvent) {
		t.Fatalf("triggers = %+v", s.Triggers)
	}
	if got := s.EventInputs(); len(got) != 2 || got[0] != "title" || got[1] != "count" {
		t.Errorf("EventInputs = %v", got)
	}
	if s.InstallerFills("title") || !s.InstallerFills("team") {
		t.Errorf("InstallerFills: title %v, team %v; want the event to fill title and the installer team", s.InstallerFills("title"), s.InstallerFills("team"))
	}
}

func TestParseWorkflowSpecChecksTheEventTrigger(t *testing.T) {
	for _, tc := range []struct {
		name, key, value, field, msg string
	}{
		{"an event filling an input it does not declare", "triggers", "\n  - kind: event\n    inputs: [owner]", "triggers[0].inputs[0]", "no input"},
		{"an event filling an input twice", "triggers", "\n  - kind: event\n    inputs: [repo, repo]", "triggers[0].inputs[1]", "more than once"},
		{"a schedule filling inputs", "triggers", "\n  - kind: schedule\n    inputs: [repo]", "triggers[0].inputs", "event"},
		{"an event with a cron", "triggers", "\n  - kind: event\n    cron: \"0 8 * * 1\"\n    timeZone: UTC", "triggers[0].cron", "schedule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := model.ParseWorkflowSpec(spec(t, tc.key, tc.value))
			wantInvalid(t, err, tc.field, tc.msg)
		})
	}
	// With the answer trigger, its inputs say a person answered: an event
	// may not fill them. Without it they are inputs like any other.
	inputs := "inputs:\n  - {name: answer, type: string}\n  - {name: title, type: string}\n"
	_, err := model.ParseWorkflowSpec([]byte("task: run\ntriggers: [{kind: answer}, {kind: event, inputs: [title, answer]}]\n" + inputs))
	wantInvalid(t, err, "triggers[1].inputs[1]", "answer trigger")
	_, err = model.ParseWorkflowSpec([]byte("task: run\ntriggers: [{kind: event, inputs: [title, answer]}]\n" + inputs))
	valid(t, err)
}
