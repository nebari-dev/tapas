package policy_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

type fixed struct {
	d   policy.Decision
	err error
}

func (f fixed) Check(context.Context, policy.Input) (policy.Decision, error) { return f.d, f.err }

// Evaluate fails closed: anything but a well-formed answer denies, with a
// reason.
func TestEvaluate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		c      policy.Checker
		effect policy.Effect
		reason string // empty: any non-empty reason
	}{
		{"allow passes", fixed{d: policy.Decision{Effect: policy.Allow}}, policy.Allow, "-"},
		{"approval passes through", fixed{d: policy.Decision{Effect: policy.RequireApproval, Reason: "writes need a look"}}, policy.RequireApproval, "writes need a look"},
		{"deny keeps its reason", fixed{d: policy.Decision{Effect: policy.Deny, Reason: "not on weekends"}}, policy.Deny, "not on weekends"},
		{"deny without a reason gets one", fixed{d: policy.Decision{Effect: policy.Deny}}, policy.Deny, ""},
		{"error denies", fixed{d: policy.Decision{Effect: policy.Allow}, err: errors.New("engine down")}, policy.Deny, ""},
		{"unknown effect denies", fixed{d: policy.Decision{Effect: "maybe"}}, policy.Deny, ""},
		{"empty effect denies", fixed{}, policy.Deny, ""},
		{"nil checker denies", nil, policy.Deny, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := policy.Evaluate(context.Background(), tc.c, policy.Input{Phase: policy.PhaseRead, Where: policy.Where{Connector: "slack", Tool: "post_message"}})
			if d.Effect != tc.effect {
				t.Fatalf("effect %q, want %q", d.Effect, tc.effect)
			}
			switch {
			case tc.reason == "-":
			case tc.reason == "" && d.Reason == "":
				t.Fatal("denied without a reason")
			case tc.reason != "" && d.Reason != tc.reason:
				t.Fatalf("reason %q, want %q", d.Reason, tc.reason)
			}
		})
	}
}

// An error's text can carry what the checker saw; it never reaches the
// reason the agent is shown.
func TestEvaluateDoesNotLeakTheError(t *testing.T) {
	d := policy.Evaluate(context.Background(), fixed{err: errors.New("token xoxb-123")}, policy.Input{})
	if d.Reason == "" || strings.Contains(d.Reason, "xoxb") {
		t.Fatalf("reason %q", d.Reason)
	}
}

// An interactive call's input marshals byte for byte as it did before a
// job's call had grant, job, run and who.email: those keys never appear
// for it. The goldens were taken from policy.Input before they were added.
func TestInteractiveInputIsUnchanged(t *testing.T) {
	who := policy.Who{Person: "alice", Groups: []string{"recruiting"}}
	agent := policy.Agent{Name: "helper", App: "helper-1", Token: "t-1"}
	where := policy.Where{Connector: "gmail", Tool: "send_message", Mode: "write"}
	what := policy.What{Arguments: json.RawMessage(`{"to":["bob@example.com"]}`)}
	for _, tc := range []struct {
		name   string
		in     policy.Input
		golden string
	}{
		{"a read", policy.Input{Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseRead, Who: who, Agent: agent,
			Where: policy.Where{Connector: "gmail", Tool: "search_threads", Mode: "read"}, What: policy.What{Arguments: json.RawMessage(`{}`)}}, `{"checkpoint":"tool_call","phase":"read","who":{"person":"alice","groups":["recruiting"]},"agent":{"name":"helper","app":"helper-1","token":"t-1"},"where":{"connector":"gmail","tool":"search_threads","mode":"read"},"what":{"arguments":{}},"findings":null}`},
		{"a proposed write", policy.Input{Checkpoint: policy.CheckpointToolCall, Phase: policy.PhasePropose, Who: who, Agent: agent, Where: where, What: what}, `{"checkpoint":"tool_call","phase":"propose","who":{"person":"alice","groups":["recruiting"]},"agent":{"name":"helper","app":"helper-1","token":"t-1"},"where":{"connector":"gmail","tool":"send_message","mode":"write"},"what":{"arguments":{"to":["bob@example.com"]}},"findings":null}`},
		{"an approved write", policy.Input{Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply, Who: who, Agent: agent, Where: where, What: what,
			Approval: &policy.Approval{Plan: "p-1", By: "alice"}}, `{"checkpoint":"tool_call","phase":"apply","who":{"person":"alice","groups":["recruiting"]},"agent":{"name":"helper","app":"helper-1","token":"t-1"},"where":{"connector":"gmail","tool":"send_message","mode":"write"},"what":{"arguments":{"to":["bob@example.com"]}},"findings":null,"approval":{"plan":"p-1","by":"alice"}}`},
		{"a personal token with no groups", policy.Input{Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseRead, Who: policy.Who{Person: "bob"},
			Agent: policy.Agent{Token: "t-2"}, Where: policy.Where{Connector: "slack", Tool: "post", Mode: "read"}}, `{"checkpoint":"tool_call","phase":"read","who":{"person":"bob","groups":null},"agent":{"name":"","app":"","token":"t-2"},"where":{"connector":"slack","tool":"post","mode":"read"},"what":{"arguments":null},"findings":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tc.golden {
				t.Fatalf("input\n %s\nwant\n %s", raw, tc.golden)
			}
		})
	}
}

// fixedJob is a JobChecker that answers CheckJob with d and err.
type fixedJob struct {
	d   policy.Decision
	err error
}

func (f fixedJob) Describe(context.Context, []policy.JobRuleUse, []policy.UsedTool) ([]policy.Rule, error) {
	return nil, nil
}

func (f fixedJob) Derive(context.Context, []policy.JobRuleUse, string) ([]policy.Example, error) {
	return nil, nil
}

func (f fixedJob) CheckJob(context.Context, []policy.JobRuleUse, policy.Input) (policy.Decision, error) {
	return f.d, f.err
}

// EvaluateJob fails closed like Evaluate, and a job rule never asks for
// approval: nobody is there to give it.
func TestEvaluateJobFailsClosed(t *testing.T) {
	uses := []policy.JobRuleUse{{Template: "max-calls-per-run", Params: json.RawMessage(`{"tool":"gmail__send_message","n":1}`)}}
	for _, tc := range []struct {
		name   string
		c      policy.JobChecker
		uses   []policy.JobRuleUse
		effect policy.Effect
		reason string // empty: any non-empty reason; "-": not checked
	}{
		{"allow passes", fixedJob{d: policy.Decision{Effect: policy.Allow}}, uses, policy.Allow, "-"},
		{"deny keeps its reason", fixedJob{d: policy.Decision{Effect: policy.Deny, Reason: "too many calls"}}, uses, policy.Deny, "too many calls"},
		{"deny without a reason gets one", fixedJob{d: policy.Decision{Effect: policy.Deny}}, uses, policy.Deny, ""},
		{"an error denies", fixedJob{d: policy.Decision{Effect: policy.Allow}, err: errors.New("timed out")}, uses, policy.Deny, ""},
		{"require_approval denies", fixedJob{d: policy.Decision{Effect: policy.RequireApproval, Reason: "ask"}}, uses, policy.Deny, ""},
		{"an unknown effect denies", fixedJob{d: policy.Decision{Effect: "maybe"}}, uses, policy.Deny, ""},
		{"an empty effect denies", fixedJob{}, uses, policy.Deny, ""},
		{"a nil checker with a use denies", nil, uses, policy.Deny, ""},
		{"a nil checker with no use allows", nil, nil, policy.Allow, "-"},
		{"no use allows without asking", fixedJob{err: errors.New("not asked")}, nil, policy.Allow, "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := policy.EvaluateJob(context.Background(), tc.c, tc.uses, policy.Input{Where: policy.Where{Connector: "gmail", Tool: "send_message"}})
			if d.Effect != tc.effect {
				t.Fatalf("effect %q, want %q", d.Effect, tc.effect)
			}
			switch {
			case tc.reason == "-":
			case tc.reason == "" && d.Reason == "":
				t.Fatal("denied without a reason")
			case tc.reason != "" && d.Reason != tc.reason:
				t.Fatalf("reason %q, want %q", d.Reason, tc.reason)
			}
		})
	}
}

// An error's text never reaches the reason of a job's refused call.
func TestEvaluateJobDoesNotLeakTheError(t *testing.T) {
	uses := []policy.JobRuleUse{{Template: "max-calls-per-run", Params: json.RawMessage(`{}`)}}
	d := policy.EvaluateJob(context.Background(), fixedJob{err: errors.New("token xoxb-123")}, uses, policy.Input{})
	if d.Reason == "" || strings.Contains(d.Reason, "xoxb") {
		t.Fatalf("reason %q", d.Reason)
	}
}
