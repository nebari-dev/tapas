package opa_test

import (
	"encoding/json"
	"testing"

	"github.com/open-policy-agent/opa/v1/storage/inmem"
	"github.com/open-policy-agent/opa/v1/tester"

	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
)

// examples are the example rules shipped with Tapas, with their tests.
const examples = "../../../../deploy/policy/examples"

// The examples' own Rego tests pass, as `opa test deploy/policy/examples`
// would run them.
func TestTheExamplesRegoTestsPass(t *testing.T) {
	t.Parallel()
	modules, store, err := tester.Load([]string{examples}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if store == nil {
		store = inmem.New()
	}
	txn, err := store.NewTransaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Abort(ctx, txn)
	ch, err := tester.NewRunner().SetStore(store).SetModules(modules).RaiseBuiltinErrors(true).RunTests(ctx, txn)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range ch {
		n++
		if r.Fail || r.Error != nil || r.Skip {
			t.Errorf("%s.%s: fail=%v skip=%v err=%v", r.Package, r.Name, r.Fail, r.Skip, r.Error)
		}
	}
	if n < 10 {
		t.Fatalf("ran %d tests", n)
	}
}

// The examples load as Tapas loads rules, and decide calls as their
// descriptions say.
func TestTheExamplesDecideCalls(t *testing.T) {
	t.Parallel()
	e := opa.New(opa.Config{Dir: examples})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	in := func(groups []string, connector, tool string) policy.Input {
		return policy.Input{
			Checkpoint: policy.CheckpointToolCall, Phase: policy.PhasePropose,
			Who:   policy.Who{Person: "alice@example.com", Groups: groups},
			Where: policy.Where{Connector: connector, Tool: tool, Mode: "write"},
			What:  policy.What{Arguments: json.RawMessage(`{}`)},
		}
	}
	approved := func(i policy.Input, by string) policy.Input {
		i.Phase, i.Approval = policy.PhaseApply, &policy.Approval{Plan: "p-1", By: by}
		return i
	}
	frames := func(i policy.Input) policy.Input {
		i.Where.Connector = "frames"
		return i
	}
	for _, tc := range []struct {
		name string
		in   policy.Input
		want policy.Effect
	}{
		{"greenhouse for sales", in([]string{"sales"}, "greenhouse", "list_candidates"), policy.Deny},
		{"greenhouse for recruiting", in([]string{"recruiting"}, "greenhouse", "list_candidates"), policy.Allow},
		{"an email send", in(nil, "gmail", "send_message"), policy.RequireApproval},
		{"a reply", in(nil, "gmail", "reply"), policy.RequireApproval},
		{"a forward", in(nil, "gmail", "forward"), policy.RequireApproval},
		{"an approved email send", approved(in(nil, "gmail", "send_message"), "alice@example.com"), policy.Allow},
		{"an agent's draft", in(nil, "gmail", "create_draft"), policy.Allow},
		{"a job's send to its owner", jobCall("send_message", `{"to":["alice@example.com"]}`), policy.Allow},
		{"a job's send to someone else", jobCall("send_message", `{"to":["bob@example.com"]}`), policy.Deny},
		{"a job's draft to someone else", jobCall("create_draft", `{"to":["alice@example.com"],"bcc":["bob@example.com"]}`), policy.Deny},
		{"a job's Frames create is held", frames(jobCall("create_frame", `{}`)), policy.RequireApproval},
		{"a job's Frames update is held", frames(jobCall("update_frame", `{}`)), policy.RequireApproval},
		{"a Frames update", in(nil, "frames", "update_frame"), policy.RequireApproval},
		{"a Frames create approved by its owner", approved(in(nil, "frames", "create_frame"), "alice@example.com"), policy.Allow},
		{"a Frames read", in(nil, "frames", "get_frame"), policy.Allow},
		{"anything else", in(nil, "slack", "post"), policy.Allow},
	} {
		if d := check(t, e, tc.in); d.Effect != tc.want || (d.Effect != policy.Allow && d.Reason == "") {
			t.Errorf("%s: %+v, want %s", tc.name, d, tc.want)
		}
	}
}
