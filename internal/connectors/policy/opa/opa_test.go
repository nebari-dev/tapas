package opa_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
)

var ctx = context.Background()

// recruitingOnly denies Greenhouse to anyone outside recruiting.
const recruitingOnly = `package tapas.rules.greenhouse

# METADATA
# title: Only recruiting uses Greenhouse
# description: Greenhouse holds candidates' data, so only the recruiting group may use it.
deny contains rego.metadata.rule() if {
	input.where.connector == "greenhouse"
	not "recruiting" in input.who.groups
}
`

// emailApproval holds every email send for approval until it is approved.
const emailApproval = `package tapas.rules.email

# METADATA
# title: Email sends need approval
# description: An email leaves the company, so a person approves each send.
require_approval contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool == "send_email"
	not input.approval
}
`

// write puts files (name to content) in a fresh directory.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, files)
	return dir
}

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func input(person string, groups []string, connector, tool string) policy.Input {
	return policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseRead,
		Who:   policy.Who{Person: person, Groups: groups},
		Where: policy.Where{Connector: connector, Tool: tool, Mode: "read"},
		What:  policy.What{Arguments: json.RawMessage(`{}`)},
	}
}

func check(t *testing.T, e *opa.Engine, in policy.Input) policy.Decision {
	t.Helper()
	d, err := e.Check(ctx, in)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	return d
}

func loaded(t *testing.T, files map[string]string) *opa.Engine {
	t.Helper()
	e := opa.New(opa.Config{Dir: write(t, files)})
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	return e
}

func TestADenyRuleDeniesWithItsDescription(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"greenhouse.rego": recruitingOnly})
	d := check(t, e, input("alice", []string{"sales"}, "greenhouse", "list_candidates"))
	if d.Effect != policy.Deny || d.Reason != "Greenhouse holds candidates' data, so only the recruiting group may use it." {
		t.Fatalf("decision %+v", d)
	}
	if len(d.Rules) != 1 || d.Rules[0] != "Only recruiting uses Greenhouse" || d.Revision == "" || d.Revision != e.Revision() {
		t.Fatalf("decision %+v, revision %q", d, e.Revision())
	}
	if d := check(t, e, input("bob", []string{"recruiting"}, "greenhouse", "list_candidates")); d.Effect != policy.Allow || len(d.Rules) != 0 {
		t.Fatalf("recruiting: %+v", d)
	}
}

func TestARuleCanRequireApprovalUntilTheCallIsApproved(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"email.rego": emailApproval})
	in := input("alice", nil, "gmail", "send_email")
	if d := check(t, e, in); d.Effect != policy.RequireApproval || d.Rules[0] != "Email sends need approval" {
		t.Fatalf("decision %+v", d)
	}
	in.Phase, in.Approval = policy.PhaseApply, &policy.Approval{Plan: "p-1", By: "alice"}
	if d := check(t, e, in); d.Effect != policy.Allow {
		t.Fatalf("approved: %+v", d)
	}
}

// A deny beats a rule asking for approval, and every rule that denied is
// named.
func TestDenyWinsAndNamesEveryRule(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"email.rego": emailApproval, "noemail.rego": `package tapas.rules.noemail

# METADATA
# title: No email from agents
# description: Agents may not send email.
deny contains rego.metadata.rule() if input.where.connector == "gmail"

# METADATA
# title: Not on this tool
# description: send_email is off.
deny contains rego.metadata.rule() if input.where.tool == "send_email"
`})
	d := check(t, e, input("alice", nil, "gmail", "send_email"))
	if d.Effect != policy.Deny || d.Reason != "Agents may not send email; send_email is off." ||
		strings.Join(d.Rules, ",") != "No email from agents,Not on this tool" {
		t.Fatalf("decision %+v", d)
	}
}

// Rules see every part of the input document, arguments with their numbers
// exact.
func TestRulesSeeTheWholeInput(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"all.rego": `package tapas.rules.all

# METADATA
# title: Exact
# description: Everything matched.
deny contains rego.metadata.rule() if {
	input.checkpoint == "tool_call"
	input.phase == "propose"
	input.who.person == "alice"
	input.who.groups == ["recruiting"]
	input.agent == {"name": "helper", "app": "helper-1", "token": "t-1"}
	input.where == {"connector": "slack", "tool": "post", "mode": "write"}
	input.what.arguments.big == 12345678901234567890
	input.what.arguments.text == "hi"
	input.findings == []
	not input.approval
}
`})
	in := policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhasePropose,
		Who:   policy.Who{Person: "alice", Groups: []string{"recruiting"}},
		Agent: policy.Agent{Name: "helper", App: "helper-1", Token: "t-1"},
		Where: policy.Where{Connector: "slack", Tool: "post", Mode: "write"},
		What:  policy.What{Arguments: json.RawMessage(`{"big":12345678901234567890,"text":"hi"}`)},
	}
	if d := check(t, e, in); d.Effect != policy.Deny {
		t.Fatalf("decision %+v", d)
	}
}

// Rules can tell a shared account from a person's own, and one shared
// account from another.
func TestRulesSeeTheSharedAccount(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"shared.rego": `package tapas.rules.shared

# METADATA
# title: Sales only reads
# description: The Sales account only reads.
deny contains rego.metadata.rule() if {
	input.connection.name == "Sales"
	input.where.mode == "write"
}
`})
	in := policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhasePropose,
		Who: policy.Who{Person: "alice", Groups: []string{}}, Where: policy.Where{Connector: "slack", Tool: "post", Mode: "write"},
		What: policy.What{Arguments: json.RawMessage(`{}`)},
	}
	own := check(t, e, in)
	in.Connection = &policy.Connection{ID: "sc-1", Name: "Sales"}
	sales := check(t, e, in)
	in.Connection = &policy.Connection{ID: "sc-2", Name: "Support"}
	support := check(t, e, in)
	if own.Effect == policy.Deny || sales.Effect != policy.Deny || support.Effect == policy.Deny {
		t.Fatalf("own %+v, sales %+v, support %+v", own, sales, support)
	}
}

// jobCall is a job's write of tool with args as the broker asks the rules
// about it: phase apply, no approval, the grant with the owner's email as
// it copied it, the job and the run, and the agent that proposed the plan.
func jobCall(tool, args string) policy.Input {
	return policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply,
		Who:   policy.Who{Person: "alice", Email: "alice@example.com", Groups: []string{}},
		Agent: policy.Agent{Name: "helper", App: "helper-1", Token: "t-job"},
		Where: policy.Where{Connector: "gmail", Tool: tool, Mode: "write"},
		What:  policy.What{Arguments: json.RawMessage(args)},
		Grant: &policy.Grant{Plan: "p-1", By: "alice"},
		Job:   &policy.Job{Name: "digest", ID: "j-1"},
		Run:   &policy.Run{ID: "r-1", Trigger: "schedule", Calls: 2},
	}
}

// Rules see a job's call whole: the grant, the job, the run and the grant's
// copy of the owner's email. Reading input.grant.plan and the rest compiles
// strict.
func TestRulesSeeAJobsCall(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"jobs.rego": `package tapas.rules.jobs

# METADATA
# title: Exact
# description: Everything matched.
deny contains rego.metadata.rule() if {
	input.phase == "apply"
	input.who.person == "alice"
	input.who.email == "alice@example.com"
	input.grant.plan == "p-1"
	input.grant.by == "alice"
	input.job == {"name": "digest", "id": "j-1"}
	input.run == {"id": "r-1", "trigger": "schedule", "calls": 2}
	not input.approval
}
`})
	for _, tc := range []struct {
		name string
		in   policy.Input
		want policy.Effect
	}{
		{"a job's call matches on every job field", jobCall("send_message", `{}`), policy.Deny},
		{"a person's call has none of them", input("alice", nil, "gmail", "send_message"), policy.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if d := check(t, e, tc.in); d.Effect != tc.want {
				t.Fatalf("decision %+v, want %s", d, tc.want)
			}
		})
	}
}

// A job's call carries no approval, so a rule of the shipped shape (not
// input.approval) asks for approval on a job's write: an upgrade relaxes
// nothing (Q41).
func TestAnApprovalRuleAsksForApprovalOnAJobsWrite(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"email.rego": emailApproval})
	person := input("alice", nil, "gmail", "send_email")
	person.Phase, person.Approval = policy.PhaseApply, &policy.Approval{Plan: "p-1", By: "alice"}
	for _, tc := range []struct {
		name  string
		in    policy.Input
		want  policy.Effect
		rules []string
	}{
		{"a job's write is held for approval", jobCall("send_email", `{"to":["alice@example.com"]}`), policy.RequireApproval, []string{"Email sends need approval"}},
		{"a person's approved write goes ahead", person, policy.Allow, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if d := check(t, e, tc.in); d.Effect != tc.want || !slices.Equal(d.Rules, tc.rules) {
				t.Fatalf("decision %+v, want %s by %v", d, tc.want, tc.rules)
			}
		})
	}
}

// A rule on input.job and one keyed on phase apply tell a job's call from
// an agent's (Journey 9, Q61).
func TestRulesTellAJobsCallFromAnAgents(t *testing.T) {
	t.Parallel()
	agent := input("alice", nil, "gmail", "send_message")
	agent.Agent = policy.Agent{Name: "helper", App: "helper-1", Token: "t-1"}
	jobRead := jobCall("search_threads", `{}`)
	jobRead.Phase, jobRead.Where.Mode = policy.PhaseRead, "read"
	onTheJob := `input.job.name == "digest"`
	onApply := `input.phase == "apply"; input.agent.name == "helper"`
	for _, tc := range []struct {
		name, body string
		in         policy.Input
		want       policy.Effect
	}{
		{"a rule on the job denies the job", onTheJob, jobCall("send_message", `{}`), policy.Deny},
		{"a rule on the job allows an agent", onTheJob, agent, policy.Allow},
		{"a rule on any job allows an agent", "input.job", agent, policy.Allow},
		{"a rule on the grant allows an agent", "input.grant", agent, policy.Allow},
		{"a phase rule fires for a job's write by its proposer", onApply, jobCall("send_message", `{}`), policy.Deny},
		{"a phase rule spares a job's read", onApply, jobRead, policy.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := loaded(t, map[string]string{"x.rego": "package tapas.rules.x\n\n# METADATA\n# title: T\n# description: D.\ndeny contains rego.metadata.rule() if { " + tc.body + " }\n"})
			if d := check(t, e, tc.in); d.Effect != tc.want {
				t.Fatalf("decision %+v, want %s", d, tc.want)
			}
		})
	}
}

// Rules under tapas.admin count as well, and a shared library is usable.
func TestAdminRulesAndALibraryCount(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{
		"lib.rego": "package tapas.lib.groups\n\nmember(g) if g in input.who.groups\n",
		"admin.rego": `package tapas.admin.ui

import data.tapas.lib.groups

# METADATA
# title: Contractors stay out of Slack
# description: Contractors may not use Slack.
deny contains rego.metadata.rule() if {
	input.where.connector == "slack"
	groups.member("contractors")
}
`})
	if d := check(t, e, input("alice", []string{"contractors"}, "slack", "post")); d.Effect != policy.Deny {
		t.Fatalf("decision %+v", d)
	}
}

// failsClosed asserts e refuses to decide: an error, never an allow.
func failsClosed(t *testing.T, e *opa.Engine, in policy.Input) {
	t.Helper()
	d, err := e.Check(ctx, in)
	if err == nil {
		t.Fatalf("decided %+v", d)
	}
	if p := policy.Evaluate(ctx, e, in); p.Effect != policy.Deny || p.Reason == "" {
		t.Fatalf("evaluated %+v", p)
	}
}

func TestNoRulesDeniesEverything(t *testing.T) {
	t.Parallel()
	for name, dir := range map[string]string{
		"missing directory": filepath.Join(t.TempDir(), "nope"),
		"empty directory":   t.TempDir(),
		"only tests":        write(t, map[string]string{"x_test.rego": "package tapas.rules.x_test\n"}),
		"not set":           "",
	} {
		t.Run(name, func(t *testing.T) {
			e := opa.New(opa.Config{Dir: dir})
			if err := e.Reload(ctx); err == nil {
				t.Fatal("loaded nothing without an error")
			}
			failsClosed(t, e, input("alice", nil, "slack", "post"))
		})
	}
}

// Each of these rule sets is refused when loaded, so nothing is decided by
// it.
func TestRulesThatCannotBeLoaded(t *testing.T) {
	t.Parallel()
	meta := "# METADATA\n# title: T\n# description: D.\n"
	// valid is a rule set that loads but for what each case adds, so the
	// case is refused for that and nothing else.
	valid := "package tapas.rules.x\n\n" + meta + "deny contains rego.metadata.rule() if false\n\n"
	for name, src := range map[string]string{
		"syntax error":               "package tapas.rules.x\n\ndeny contains if {",
		"outside tapas":              "package other\n\nx := 1\n",
		"nested rules package":       "package tapas.rules.a.b\n\n" + meta + "deny contains rego.metadata.rule() if true\n",
		"tapas root":                 "package tapas\n\nx := 1\n",
		"deny in the library":        "package tapas.lib\n\n" + meta + "deny contains rego.metadata.rule() if true\n",
		"deny as a boolean":          "package tapas.rules.x\n\n" + meta + "deny if true\n",
		"deny as a value":            "package tapas.rules.x\n\n" + meta + "deny := {rego.metadata.rule()}\n",
		"deny without a title":       "package tapas.rules.x\n\n# METADATA\n# description: D.\ndeny contains rego.metadata.rule() if true\n",
		"approval without detail":    "package tapas.rules.x\n\n# METADATA\n# title: T\nrequire_approval contains rego.metadata.rule() if true\n",
		"deny under another name":    "package tapas.rules.x\n\n" + meta + "y.deny contains rego.metadata.rule() if true\n",
		"approval under a name":      "package tapas.rules.x\n\n" + meta + "y.require_approval contains rego.metadata.rule() if true\n",
		"deny deeper in the lib":     "package tapas.lib\n\n" + meta + "x.deny contains rego.metadata.rule() if true\n",
		"json schema by URL":         valid + "x := json.match_schema({}, {\"$ref\": \"http://127.0.0.1:1/s.json\"})\n",
		"json schema from a file":    valid + "x := json.verify_schema({\"$ref\": \"file:///etc/passwd\"})\n",
		"a misspelt input field":     "package tapas.rules.x\n\n" + meta + "deny contains rego.metadata.rule() if input.where.conector == \"slack\"\n",
		"a field not in the input":   "package tapas.rules.x\n\n" + meta + "deny contains rego.metadata.rule() if input.agent.client == \"x\"\n",
		"a misspelt grant field":     "package tapas.rules.x\n\n" + meta + "deny contains rego.metadata.rule() if input.grant.plans == \"p-1\"\n",
		"a field not in the run":     "package tapas.rules.x\n\n" + meta + "deny contains rego.metadata.rule() if input.run.attempt == \"1\"\n",
		"no deny or approval rule":   "package tapas.rules.x\n\nsend := {\"send_email\"}\n",
		"deny under a computed name": "package tapas.rules.x\n\n" + meta + "deny contains rego.metadata.rule() if false\n\n" + meta + "y[k] contains rego.metadata.rule() if { k := \"deny\"; input.where.connector == \"slack\" }\n",
		"http.send":                  valid + "x := http.send({\"method\": \"get\", \"url\": \"https://example.com\"})\n",
		"net.lookup_ip_addr":         valid + "x := net.lookup_ip_addr(\"example.com\")\n",
		"opa.runtime":                valid + "x := opa.runtime()\n",
		"unknown function":           valid + "x := nope(1)\n",
	} {
		t.Run(name, func(t *testing.T) {
			e := opa.New(opa.Config{Dir: write(t, map[string]string{"x.rego": src})})
			if err := e.Reload(ctx); err == nil {
				t.Fatal("loaded")
			}
			failsClosed(t, e, input("alice", nil, "slack", "post"))
		})
	}
}

// An answer Tapas cannot read is not a decision.
func TestMalformedAnswersDeny(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"a string":           `deny contains "no" if true`,
		"no description":     `deny contains {"title": "T"} if true`,
		"empty title":        `deny contains {"title": "", "description": "D."} if true`,
		"a number as title":  `deny contains {"title": 1, "description": "D."} if true`,
		"approval as string": `require_approval contains "please" if true`,
	} {
		t.Run(name, func(t *testing.T) {
			src := "package tapas.rules.x\n\n# METADATA\n# title: T\n# description: D.\n" + body + "\n"
			failsClosed(t, loaded(t, map[string]string{"x.rego": src}), input("alice", nil, "slack", "post"))
		})
	}
}

// A rule whose evaluation fails, at run time, denies.
func TestAnEvaluationErrorDenies(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"x.rego": `package tapas.rules.x

# METADATA
# title: T
# description: D.
deny contains rego.metadata.rule() if to_number(input.what.arguments.n) > 1
`})
	in := input("alice", nil, "slack", "post")
	in.What.Arguments = json.RawMessage(`{"n":"not a number"}`)
	failsClosed(t, e, in)
	in.What.Arguments = json.RawMessage(`{"n":"0"}`)
	if d := check(t, e, in); d.Effect != policy.Allow {
		t.Fatalf("decision %+v", d)
	}
}

// What a rule saw, such as an argument's value, is not in the error a
// failed check gives (which is logged).
func TestAFailedCheckDoesNotCarryTheArguments(t *testing.T) {
	t.Parallel()
	e := loaded(t, map[string]string{"x.rego": `package tapas.rules.x

# METADATA
# title: T
# description: D.
deny contains rego.metadata.rule() if to_number(input.what.arguments.n) > 1
`})
	in := input("alice", nil, "slack", "post")
	in.What.Arguments = json.RawMessage(`{"n":"SECRET-ARG-123"}`)
	_, err := e.Check(ctx, in)
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "x.rego") {
		t.Fatalf("error %v", err)
	}
}

func TestASlowEvaluationTimesOutAndDenies(t *testing.T) {
	t.Parallel()
	e := opa.New(opa.Config{Timeout: 20 * time.Millisecond, Dir: write(t, map[string]string{"slow.rego": `package tapas.rules.slow

# METADATA
# title: T
# description: D.
deny contains rego.metadata.rule() if {
	count([1 | some i in numbers.range(1, 4000); some j in numbers.range(1, 4000)]) < 0
}
`})})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	failsClosed(t, e, input("alice", nil, "slack", "post"))
	if _, err := e.Check(ctx, input("alice", nil, "slack", "post")); !strings.Contains(err.Error(), "cancel") {
		t.Fatalf("not a timeout: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %v", took)
	}
}

// A reload that fails keeps the rules that last loaded; a good one replaces
// them; files that did not change are not loaded again.
func TestAFailedReloadKeepsTheLastGoodRules(t *testing.T) {
	t.Parallel()
	dir := write(t, map[string]string{"greenhouse.rego": recruitingOnly})
	e := opa.New(opa.Config{Dir: dir})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	good := e.Revision()
	in := input("alice", []string{"sales"}, "greenhouse", "list_candidates")

	put(t, dir, map[string]string{"greenhouse.rego": "package tapas.rules.greenhouse\n\ndeny contains if {"})
	if err := e.Reload(ctx); err == nil {
		t.Fatal("a broken file loaded")
	}
	if d := check(t, e, in); d.Effect != policy.Deny || d.Revision != good || e.Revision() != good {
		t.Fatalf("after a broken reload %+v", d)
	}

	if err := os.Remove(filepath.Join(dir, "greenhouse.rego")); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(ctx); err == nil {
		t.Fatal("an empty directory loaded")
	}
	if d := check(t, e, in); d.Effect != policy.Deny || d.Revision != good {
		t.Fatalf("after emptying %+v", d)
	}

	put(t, dir, map[string]string{"email.rego": emailApproval})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if d := check(t, e, in); d.Effect != policy.Allow || d.Revision == good || d.Revision != e.Revision() {
		t.Fatalf("after a good reload %+v", d)
	}
	again := e.Revision()
	if err := e.Reload(ctx); err != nil || e.Revision() != again {
		t.Fatalf("unchanged reload: %v, %q", err, e.Revision())
	}
}

// A Kubernetes ConfigMap volume holds its files twice, under a timestamped
// directory and through ..data, with the names linked at the top. Each rule
// is loaded once, and test files are skipped.
func TestAConfigMapMountLoadsEachRuleOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ts := filepath.Join(dir, "..2026_12_01_10_00_00.000000001")
	if err := os.Mkdir(ts, 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, ts, map[string]string{"greenhouse.rego": recruitingOnly, "greenhouse_test.rego": "package tapas.rules.greenhouse_test\n\nbroken {"})
	if err := os.Symlink(filepath.Base(ts), filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"greenhouse.rego", "greenhouse_test.rego"} {
		if err := os.Symlink(filepath.Join("..data", f), filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	e := opa.New(opa.Config{Dir: dir})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if d := check(t, e, input("alice", nil, "greenhouse", "x")); d.Effect != policy.Deny || len(d.Rules) != 1 {
		t.Fatalf("decision %+v", d)
	}
}

// During a ConfigMap update the kubelet points ..data at the new files
// before it adds the top-level links of new ones: the rules are read from
// ..data, one whole version, never a mix.
func TestAConfigMapIsReadFromOneVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ts := filepath.Join(dir, "..2026_12_01_11_00_00.000000002")
	if err := os.Mkdir(ts, 0o700); err != nil {
		t.Fatal(err)
	}
	// The deny rule moved from a.rego to b.rego; b.rego's link is not there yet.
	put(t, ts, map[string]string{"a.rego": emailApproval, "b.rego": recruitingOnly})
	if err := os.Symlink(filepath.Base(ts), filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..data", "a.rego"), filepath.Join(dir, "a.rego")); err != nil {
		t.Fatal(err)
	}
	e := opa.New(opa.Config{Dir: dir})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if d := check(t, e, input("alice", nil, "greenhouse", "x")); d.Effect != policy.Deny {
		t.Fatalf("decision %+v", d)
	}
}

// Start loads the rules before it returns, then picks up a change to the
// directory without a restart.
func TestStartLoadsThenReloadsAChangedDirectory(t *testing.T) {
	t.Parallel()
	dir := write(t, map[string]string{"email.rego": emailApproval})
	e := opa.New(opa.Config{Dir: dir})
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.Start(wctx, 5*time.Millisecond)
	in := input("alice", []string{"sales"}, "greenhouse", "x")
	if d := check(t, e, in); d.Effect != policy.Allow {
		t.Fatalf("after start %+v", d)
	}
	put(t, dir, map[string]string{"greenhouse.rego": recruitingOnly})
	waitFor(t, func() bool { d, err := e.Check(ctx, in); return err == nil && d.Effect == policy.Deny })
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Decisions made while the rules are reloaded each come from one whole rule
// set: the revision a decision names is the one whose rules made it.
func TestDecisionsDuringAReloadUseOneRuleSet(t *testing.T) {
	t.Parallel()
	a := map[string]string{"r.rego": strings.Replace(recruitingOnly, "Only recruiting uses Greenhouse", "A", 1)}
	b := map[string]string{"r.rego": `package tapas.rules.greenhouse

# METADATA
# title: B
# description: Held.
require_approval contains rego.metadata.rule() if input.where.connector == "greenhouse"
`}
	dir := write(t, a)
	e := opa.New(opa.Config{Dir: dir})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	revA := e.Revision()
	put(t, dir, b)
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	revB := e.Revision()
	in := input("alice", nil, "greenhouse", "x")

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			put(t, dir, map[bool]map[string]string{true: a, false: b}[i%2 == 0])
			_ = e.Reload(ctx)
		}
	})
	var checkers sync.WaitGroup
	for range 8 {
		checkers.Go(func() {
			for range 200 {
				d, err := e.Check(ctx, in)
				switch {
				case err != nil:
					t.Errorf("check: %v", err)
				case d.Revision == revA && d.Effect == policy.Deny && len(d.Rules) == 1 && d.Rules[0] == "A":
				case d.Revision == revB && d.Effect == policy.RequireApproval && len(d.Rules) == 1 && d.Rules[0] == "B":
				default:
					t.Errorf("mixed decision %+v", d)
				}
			}
		})
	}
	checkers.Wait()
	close(stop)
	wg.Wait()
}
