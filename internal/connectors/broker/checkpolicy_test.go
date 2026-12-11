package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// orgInputs is an org policy that allows every call and keeps what it was
// asked, as the JSON the rules would see.
type orgInputs struct {
	mu   sync.Mutex
	seen []string
}

func (p *orgInputs) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, err := json.Marshal(in)
	if err != nil {
		return policy.Decision{}, err
	}
	p.seen = append(p.seen, string(b))
	return policy.Decision{Effect: policy.Allow}, nil
}

// jobRules is a fake policy.JobChecker: it answers d, or err, to every
// call and keeps the uses and inputs it was asked with.
type jobRules struct {
	mu   sync.Mutex
	d    policy.Decision
	err  error
	uses [][]policy.JobRuleUse
	seen []string
}

func (r *jobRules) Describe(context.Context, []policy.JobRuleUse, []policy.UsedTool) ([]policy.Rule, error) {
	return nil, errors.New("not used")
}

func (r *jobRules) Derive(context.Context, []policy.JobRuleUse, string) ([]policy.Example, error) {
	return nil, errors.New("not used")
}

func (r *jobRules) CheckJob(_ context.Context, uses []policy.JobRuleUse, in policy.Input) (policy.Decision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := json.Marshal(in)
	r.uses = append(r.uses, uses)
	r.seen = append(r.seen, string(b))
	return r.d, r.err
}

func (r *jobRules) asked() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

// ruled is granted with one job rule, a use of recipient-is-owner on
// fake__post, a proposing agent and the owner's email.
func ruled(conn connectors.Connector) *jobs {
	j := granted(conn)
	j.grant.Connectors.Rules = []model.JobRuleUse{{Template: "recipient-is-owner", Params: json.RawMessage(`{"tool":"fake__post"}`)}}
	j.grant.Connectors.ProposedBy, j.grant.Connectors.ProposedByName = "pi", "pi-agent-1"
	j.grant.Connectors.OwnerEmail = "alice@example.com"
	return j
}

// realClient forwards to the fake connector over HTTP.
func realClient() client.Forwarder { return &client.Client{HTTP: &http.Client{}} }

// refusals are the refusal rows the broker wrote.
func (j *jobs) refusals() []model.RunRefusal {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]model.RunRefusal(nil), j.refused...)
}

// jobConfig is a broker config over f's connector for a job's calls.
func jobConfig(f *fixture, j broker.Jobs, p policy.Checker, jp policy.JobChecker) broker.Config {
	return broker.Config{
		Connectors: f.reg, Forwarder: realClient(), Tokens: staticBearer{}, Policy: p, Audit: f.db.Audit(),
		PublicURL: "https://tapas.example.org", Plans: f.plans, Jobs: j, JobPolicy: jp,
	}
}

// Both rule sets are always asked about a job's call and both decisions
// are recorded; the call is forwarded only when both allow. An org rule's
// deny or require_approval wins over the job's rules (Journey 5); a job
// rule's deny, or job rules that cannot be checked, refuse with the job's
// message. Every refusal has today's structured denial and a refusal row.
func TestAJobsCallIsForwardedOnlyWhenBothRuleSetsAllow(t *testing.T) {
	t.Parallel()
	type job struct {
		name string
		d    policy.Decision
		err  error
		// effect and rules as the audit records them, and the reason the
		// refusal gives.
		effect string
		rules  []any
		reason string
	}
	type org struct {
		name   string
		d      policy.Decision
		effect string
		rules  []any
	}
	jobSets := []job{
		{name: "job rules allow", d: policy.Decision{Effect: policy.Allow}, effect: "allow"},
		{name: "job rules deny", d: policy.Decision{Effect: policy.Deny, Reason: "Mail goes only to the owner.", Rules: []string{"Owner only"}},
			effect: "deny", rules: []any{"Owner only"}, reason: "Mail goes only to the owner"},
		{name: "job rules fail", err: errors.New("rego blew up"), effect: "deny", reason: "The job's rules could not be checked"},
	}
	orgSets := []org{
		{name: "org rules allow", d: policy.Decision{Effect: policy.Allow, Revision: "rev-1"}, effect: "allow"},
		{name: "org rules deny", d: policy.Decision{Effect: policy.Deny, Reason: "No mail on weekends.", Rules: []string{"Weekdays"}, Revision: "rev-1"},
			effect: "deny", rules: []any{"Weekdays"}},
		{name: "org rules ask approval", d: policy.Decision{Effect: policy.RequireApproval, Reason: "Sends need a person.", Rules: []string{"Held"}, Revision: "rev-1"},
			effect: "require_approval", rules: []any{"Held"}},
	}
	for _, js := range jobSets {
		for _, og := range orgSets {
			t.Run(js.name+", "+og.name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t, options{})
				j := ruled(f.conn)
				jr := &jobRules{d: js.d, err: js.err}
				f.b = broker.New(jobConfig(f, j, decided{og.d}, jr))
				res := call(t, f, jobCaller(), "fake__post", `{"to":["alice@example.com"]}`)

				var want string
				switch {
				case og.d.Effect == policy.Deny:
					want = reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, "fake__post", "No mail on weekends")
				case og.d.Effect == policy.RequireApproval:
					want = reasons.Msg(reasons.MsgJobCallNeedsApproval, "fake__post", "Sends need a person")
				case js.reason != "":
					want = reasons.Msg(reasons.MsgJobCallDeniedByJobRule, "fake__post", js.reason)
				}
				forwarded := want == ""
				if forwarded == res.IsError || !forwarded && text(t, res) != want {
					t.Fatalf("got %+v, want %q", res.Content, want)
				}
				if m, _ := res.StructuredContent.(map[string]any); !forwarded && (m["outcome"] != broker.DeniedOutcome || m["message"] != want || len(m) != 2) {
					t.Fatalf("structured content %#v", res.StructuredContent)
				}
				if got := len(f.fake.Calls()); got != map[bool]int{true: 1}[forwarded] {
					t.Fatalf("forwarded %d", got)
				}
				if jr.asked() != 1 {
					t.Fatalf("job rules asked %d times, want 1", jr.asked())
				}
				if want := []policy.JobRuleUse{{Template: "recipient-is-owner", Params: json.RawMessage(`{"tool":"fake__post"}`)}}; !reflect.DeepEqual(jr.uses[0], want) {
					t.Fatalf("job rules asked with uses %+v", jr.uses[0])
				}

				rows := callRows(t, f.db)
				if len(rows) != 1 || rows[0].Allowed != forwarded {
					t.Fatalf("rows %+v", rows)
				}
				var d map[string]any
				if err := json.Unmarshal(rows[0].Detail, &d); err != nil {
					t.Fatal(err)
				}
				if d["policy"] != og.effect || !sameRules(d["policyRules"], og.rules) || d["policyRevision"] != "rev-1" ||
					d["jobPolicy"] != js.effect || !sameRules(d["jobPolicyRules"], js.rules) ||
					d["job"] != "job-1" || d["run"] != "run-1" {
					t.Fatalf("detail %v", d)
				}
				if forwarded != (len(j.refusals()) == 0) {
					t.Fatalf("refusals %+v", j.refusals())
				}
			})
		}
	}
}

// sameRules reports whether an audit detail's rule titles are want; an
// absent field is no titles.
func sameRules(got any, want []any) bool {
	if got == nil {
		return len(want) == 0
	}
	return reflect.DeepEqual(got, want)
}

// A rule whose reason is empty is not shown as an empty pair of brackets
// or a dangling colon: the job's message is worded without a reason.
func TestAJobsRefusalWithNoReasonReadsWithoutOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		job  policy.Decision
		org  policy.Decision
		want string
	}{
		{name: "an org rule asking approval with no reason",
			job: policy.Decision{Effect: policy.Allow}, org: policy.Decision{Effect: policy.RequireApproval},
			want: reasons.Msg(reasons.MsgJobCallNeedsApprovalNoReason, "fake__post")},
		{name: "an org rule asking approval whose reason is a full stop",
			job: policy.Decision{Effect: policy.Allow}, org: policy.Decision{Effect: policy.RequireApproval, Reason: "."},
			want: reasons.Msg(reasons.MsgJobCallNeedsApprovalNoReason, "fake__post")},
		{name: "an org deny whose reason is a full stop",
			job: policy.Decision{Effect: policy.Allow}, org: policy.Decision{Effect: policy.Deny, Reason: "."},
			want: reasons.Msg(reasons.MsgJobCallDeniedByOrgRuleNoReason, "fake__post")},
		{name: "a job rule deny whose reason is a full stop",
			job: policy.Decision{Effect: policy.Deny, Reason: "."}, org: policy.Decision{Effect: policy.Allow},
			want: reasons.Msg(reasons.MsgJobCallDeniedByJobRuleNoReason, "fake__post")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := ruled(f.conn)
			f.b = broker.New(jobConfig(f, j, decided{tc.org}, &jobRules{d: tc.job}))
			res := call(t, f, jobCaller(), "fake__post", `{}`)
			got := text(t, res)
			if !res.IsError || got != tc.want || strings.Contains(got, "()") || strings.Contains(got, ": .") {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A job's call is asked about with the grant it runs under, the job, the
// run with its count, the owner's email as the grant copied it, and the
// agent that proposed the plan with the job's token: never an approval
// (Q41). Both rule sets see the same input.
func TestAJobsPolicyInputCarriesTheGrantAndNoApproval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tool, want string
		edit             func(*jobs)
	}{
		{name: "a listed write proposed by an agent", tool: "fake__post",
			want: `{"checkpoint":"tool_call","phase":"apply","who":{"person":"alice","email":"alice@example.com","groups":["sales"]},` +
				`"agent":{"name":"pi","app":"pi-agent-1","token":"jt-1"},"where":{"connector":"fake","tool":"post","mode":"write"},` +
				`"what":{"arguments":{"to":["alice@example.com"]}},"findings":null,"grant":{"plan":"plan-1","by":"alice"},` +
				`"job":{"name":"nightly","id":"job-1"},"run":{"id":"run-1","trigger":"schedule","calls":2}}`},
		{name: "a listed read proposed by a person", tool: "fake__echo", edit: func(j *jobs) {
			j.grant.Connectors.ProposedBy, j.grant.Connectors.ProposedByName, j.grant.Connectors.OwnerEmail = "", "", ""
		},
			want: `{"checkpoint":"tool_call","phase":"read","who":{"person":"alice","groups":["sales"]},` +
				`"agent":{"name":"","app":"","token":"jt-1"},"where":{"connector":"fake","tool":"echo","mode":"read"},` +
				`"what":{"arguments":{"to":["alice@example.com"]}},"findings":null,"grant":{"plan":"plan-1","by":"alice"},` +
				`"job":{"name":"nightly","id":"job-1"},"run":{"id":"run-1","trigger":"schedule","calls":2}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := ruled(f.conn)
			j.calls[tc.tool] = 2
			if tc.edit != nil {
				tc.edit(j)
			}
			org, jr := &orgInputs{}, &jobRules{d: policy.Decision{Effect: policy.Allow}}
			f.b = broker.New(jobConfig(f, j, org, jr))
			if res := call(t, f, jobCaller(), tc.tool, `{"to":["alice@example.com"]}`); res.IsError {
				t.Fatalf("%+v", res)
			}
			if len(org.seen) != 1 || org.seen[0] != tc.want {
				t.Fatalf("org rules saw\n %v\nwant\n %s", org.seen, tc.want)
			}
			if len(jr.seen) != 1 || jr.seen[0] != tc.want {
				t.Fatalf("job rules saw\n %v\nwant\n %s", jr.seen, tc.want)
			}
			if strings.Contains(org.seen[0], `"approval"`) {
				t.Fatalf("a job's input has an approval: %s", org.seen[0])
			}
		})
	}
}

// An interactive call's policy input is byte for byte what it was before
// jobs could make calls: no who.email, grant, job or run (golden).
func TestAnInteractiveCallsPolicyInputIsUnchanged(t *testing.T) {
	t.Parallel()
	agent := alice()
	agent.Token.App = &token.App{Namespace: "ns", Name: "helper-1", Short: "helper"}
	agent.AgentApp, agent.Agent = true, "helper"
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, f *fixture)
		want []string
	}{
		{name: "a person's read", run: func(t *testing.T, f *fixture) { call(t, f, alice(), "fake__echo", `{"text":"hi"}`) },
			want: []string{`{"checkpoint":"tool_call","phase":"read","who":{"person":"alice","groups":["sales"]},"agent":{"name":"","app":"","token":"t-1"},"where":{"connector":"fake","tool":"echo","mode":"read"},"what":{"arguments":{"text":"hi"}},"findings":null}`}},
		{name: "an agent's read", run: func(t *testing.T, f *fixture) { call(t, f, agent, "fake__echo", `{}`) },
			want: []string{`{"checkpoint":"tool_call","phase":"read","who":{"person":"alice","groups":["sales"]},"agent":{"name":"helper","app":"helper-1","token":"t-1"},"where":{"connector":"fake","tool":"echo","mode":"read"},"what":{"arguments":{}},"findings":null}`}},
		{name: "a write planned, then applied by its owner", run: func(t *testing.T, f *fixture) {
			pl, err := as(f, writer()).Plan(ctx, proposal(`{"text": "hello"}`))
			if err != nil {
				t.Fatal(err)
			}
			if err := as(f, owner()).Apply(ctx, pl.Proposal); err != nil {
				t.Fatal(err)
			}
		}, want: []string{
			`{"checkpoint":"tool_call","phase":"propose","who":{"person":"alice","groups":["sales"]},"agent":{"name":"","app":"","token":"t-1"},"where":{"connector":"fake","tool":"post","mode":"write"},"what":{"arguments":{"text":"hello"}},"findings":null}`,
			`{"checkpoint":"tool_call","phase":"apply","who":{"person":"alice","groups":["sales"]},"agent":{"name":"","app":"","token":"t-1"},"where":{"connector":"fake","tool":"post","mode":"write"},"what":{"arguments":{"text":"hello"}},"findings":null,"approval":{"plan":"","by":"alice"}}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			org := &orgInputs{}
			f := newFixture(t, options{policy: org})
			tc.run(t, f)
			if !reflect.DeepEqual(org.seen, tc.want) {
				t.Fatalf("input\n %v\nwant\n %v", org.seen, tc.want)
			}
		})
	}
}

// An org rule on input.job denies a job's call and lets the same call
// from a person's token through (Journey 9): the real rules engine.
func TestAnOrgRuleOnTheJobTellsAJobsCallFromAPersons(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rule := `package tapas.rules.jobs

# METADATA
# title: No nightly job
# description: The nightly job may not use Fake.
deny contains rego.metadata.rule() if {
	input.where.connector == "fake"
	input.job.name == "nightly"
}
`
	if err := os.WriteFile(filepath.Join(dir, "jobs.rego"), []byte(rule), 0o600); err != nil {
		t.Fatal(err)
	}
	e := opa.New(opa.Config{Dir: dir})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		caller connectors.Caller
		want   string
	}{
		{name: "the job's call", caller: jobCaller(), want: reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, "fake__echo", "The nightly job may not use Fake")},
		{name: "a person's call", caller: alice()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{policy: e})
			j := granted(f.conn)
			f.b = broker.New(jobConfig(f, j, e, nil))
			res := call(t, f, tc.caller, "fake__echo", `{}`)
			if tc.want == "" && res.IsError || tc.want != "" && (!res.IsError || text(t, res) != tc.want) {
				t.Fatalf("got %+v, want %q", res.Content, tc.want)
			}
		})
	}
}

// A job's call whose arguments name a field twice (in any case) is refused
// by the same check as a person's, before either rule set is asked, so no
// rule and the connector can read different values.
func TestAJobsCallWithADuplicateArgumentIsRefusedBeforeTheRules(t *testing.T) {
	t.Parallel()
	invalid := reasons.Msg(reasons.MsgConnectorArgumentsInvalid)
	for _, tc := range []struct {
		name, args string
		caller     func() connectors.Caller
	}{
		{name: "a job's call naming to twice", args: `{"to":["alice@example.com"],"to":["eve@example.com"]}`, caller: jobCaller},
		{name: "a job's call naming to in two cases", args: `{"to":["alice@example.com"],"TO":["eve@example.com"]}`, caller: jobCaller},
		{name: "a person's call naming to twice", args: `{"to":["alice@example.com"],"to":["eve@example.com"]}`, caller: writer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := ruled(f.conn)
			org, jr := &orgInputs{}, &jobRules{d: policy.Decision{Effect: policy.Allow}}
			f.b = broker.New(jobConfig(f, j, org, jr))
			res := call(t, f, tc.caller(), "fake__echo", tc.args)
			if !res.IsError || text(t, res) != invalid {
				t.Fatalf("got %+v, want %q", res.Content, invalid)
			}
			if len(org.seen) != 0 || jr.asked() != 0 || len(f.fake.Calls()) != 0 || len(j.addsMade()) != 0 {
				t.Fatalf("org asked %d, job rules asked %d, forwarded %v, adds %v", len(org.seen), jr.asked(), f.fake.Calls(), j.addsMade())
			}
		})
	}
}
