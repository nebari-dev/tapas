package opa_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/open-policy-agent/opa/v1/storage/inmem"
	"github.com/open-policy-agent/opa/v1/tester"

	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
)

const owner = "alice@example.com"

var sharedJobRules = sync.OnceValues(func() (*opa.JobRules, error) { return opa.NewJobRules(opa.JobConfig{}) })

func jobRules(t testing.TB) *opa.JobRules {
	t.Helper()
	r, err := sharedJobRules()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func use(template, params string) policy.JobRuleUse {
	return policy.JobRuleUse{Template: template, Params: json.RawMessage(params)}
}

// jobCallOf is a job's call of tool (<slug>__<tool>) with args, by owner,
// the run having made calls of it so far.
func jobCallOf(t testing.TB, tool string, calls int, args string) policy.Input {
	t.Helper()
	slug, name, ok := strings.Cut(tool, "__")
	if !ok {
		t.Fatalf("tool %q has no slug", tool)
	}
	return policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply,
		Who:   policy.Who{Person: "alice", Email: owner},
		Where: policy.Where{Connector: slug, Tool: name, Mode: "write"},
		What:  policy.What{Arguments: json.RawMessage(args)},
		Grant: &policy.Grant{Plan: "p-1", By: "alice"},
		Job:   &policy.Job{Name: "digest", ID: "j-1"},
		Run:   &policy.Run{ID: "r-1", Trigger: "schedule", Calls: calls},
	}
}

func checkJob(t *testing.T, uses []policy.JobRuleUse, in policy.Input) policy.Decision {
	t.Helper()
	d, err := jobRules(t).CheckJob(ctx, uses, in)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if d.Effect == policy.Deny && (d.Reason == "" || len(d.Rules) == 0) {
		t.Fatalf("a deny without a reason or a rule: %+v", d)
	}
	return d
}

type callRow struct {
	name  string
	tool  string // the call's tool; "" is the use's
	email string // the owner's email; "" is owner, "-" none
	calls int
	args  string
	want  policy.Effect
}

func runCallRows(t *testing.T, u policy.JobRuleUse, useTool string, rows []callRow) {
	t.Helper()
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			tool := tc.tool
			if tool == "" {
				tool = useTool
			}
			in := jobCallOf(t, tool, tc.calls, tc.args)
			switch tc.email {
			case "-":
				in.Who.Email = ""
			case "":
			default:
				in.Who.Email = tc.email
			}
			if d := checkJob(t, []policy.JobRuleUse{u}, in); d.Effect != tc.want {
				t.Fatalf("%+v, want %s", d, tc.want)
			}
		})
	}
}

// recipient-is-owner lets mail through only to the owner, named in the call
// (Q71, Review Focus 1).
func TestRecipientIsOwnerDecidesCalls(t *testing.T) {
	for _, tool := range []string{"send_message", "reply", "forward", "create_draft", "update_draft"} {
		t.Run(tool, func(t *testing.T) {
			full := "gmail__" + tool
			// base is arguments the tool's rules let through, to the owner.
			base := map[string]string{
				"send_message": `"subject":"hi"`,
				"reply":        `"messageId":"m-1"`,
				"forward":      `"messageId":"m-1"`,
				"create_draft": `"subject":"hi"`,
				"update_draft": `"draftId":"d-1"`,
			}[tool]
			// A reply must name a cc (Q71): the owner, unless the row names one.
			args := func(more string) string {
				if tool == "reply" && !strings.Contains(more, `"cc"`) {
					more += `,"cc":["alice@example.com"]`
				}
				return "{" + base + "," + more + "}"
			}
			to := func(addrs string) string { return args(`"to":` + addrs) }
			rows := []callRow{
				{name: "to the owner", args: args(`"to":["alice@example.com"]`), want: policy.Allow},
				{name: "to someone else", args: to(`["bob@example.com"]`), want: policy.Deny},
				{name: "cc someone else", args: args(`"to":["alice@example.com"],"cc":["bob@example.com"]`), want: policy.Deny},
				{name: "bcc someone else", args: args(`"to":["alice@example.com"],"bcc":["bob@example.com"]`), want: policy.Deny},
				{name: "the owner in another case", args: to(`["ALICE@Example.COM"]`), want: policy.Allow},
				{name: "the owner with a display name", args: to(`["Alice <alice@example.com>"]`), want: policy.Allow},
				{name: "the owner twice in one string", args: to(`["alice@example.com, Alice <ALICE@example.com>"]`), want: policy.Allow},
				{name: "a second address in one string", args: to(`["alice@example.com, bob@example.com"]`), want: policy.Deny},
				{name: "a display name hiding someone else", args: to(`["alice@example.com <bob@example.com>"]`), want: policy.Deny},
				{name: "text after the address", args: to(`["<alice@example.com> bob@example.com"]`), want: policy.Deny},
				{name: "an empty address in the list", args: to(`["alice@example.com,"]`), want: policy.Deny},
				{name: "a Kelvin sign that folds to k", email: "kim@example.com", args: to(`["Kim@example.com"]`), want: policy.Deny},
				{name: "a non-ASCII address", email: "jose@example.com", args: to(`["josé@example.com"]`), want: policy.Deny},
				{name: "a recipient that is not a list", args: to(`"alice@example.com"`), want: policy.Deny},
				{name: "a recipient that is not a string", args: to(`[42]`), want: policy.Deny},
				{name: "an argument the template does not know", args: args(`"to":["alice@example.com"],"replyTo":["bob@example.com"]`), want: policy.Deny},
				{name: "no owner email", email: "-", args: args(`"to":["alice@example.com"]`), want: policy.Deny},
				{name: "another tool of the connector is not this use's", tool: "gmail__trash_message", args: `{"messageId":"m-1","to":["bob@example.com"]}`, want: policy.Allow},
				{name: "the same tool of another connector is not this use's", tool: "mail__" + tool, args: to(`["bob@example.com"]`), want: policy.Allow},
			}
			runCallRows(t, use(policy.TemplateRecipientIsOwner, `{"tool":"`+full+`"}`), full, rows)
		})
	}
}

// Q71's per-tool rules: a sent draft and a reply or forward whose
// recipients come from the thread are refused.
func TestRecipientIsOwnerRefusesUnnamedRecipients(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args string
		want             policy.Effect
	}{
		{"send_message with draftId", "send_message", `{"draftId":"d-1"}`, policy.Deny},
		{"send_message with draftId and the owner", "send_message", `{"draftId":"d-1","to":["alice@example.com"]}`, policy.Deny},
		{"send_message with no recipient", "send_message", `{"subject":"hi"}`, policy.Allow},
		{"reply with no to", "reply", `{"messageId":"m-1","cc":["alice@example.com"]}`, policy.Deny},
		{"reply with an empty to", "reply", `{"messageId":"m-1","to":[],"cc":["alice@example.com"]}`, policy.Deny},
		{"reply with no cc", "reply", `{"messageId":"m-1","to":["alice@example.com"]}`, policy.Deny},
		{"reply with an empty cc", "reply", `{"messageId":"m-1","to":["alice@example.com"],"cc":[]}`, policy.Deny},
		{"reply to all", "reply", `{"messageId":"m-1","to":["alice@example.com"],"cc":["alice@example.com"],"replyAll":true}`, policy.Deny},
		{"reply with replyAll not a boolean", "reply", `{"messageId":"m-1","to":["alice@example.com"],"cc":["alice@example.com"],"replyAll":"no"}`, policy.Deny},
		{"reply not to all", "reply", `{"messageId":"m-1","to":["alice@example.com"],"cc":["alice@example.com"],"replyAll":false}`, policy.Allow},
		{"forward with no to", "forward", `{"messageId":"m-1"}`, policy.Deny},
		{"forward with an empty to", "forward", `{"messageId":"m-1","to":[]}`, policy.Deny},
		{"forward with no cc", "forward", `{"messageId":"m-1","to":["alice@example.com"]}`, policy.Allow},
		{"a draft with no recipient", "create_draft", `{"subject":"hi"}`, policy.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			full := "gmail__" + tc.tool
			u := use(policy.TemplateRecipientIsOwner, `{"tool":"`+full+`"}`)
			if d := checkJob(t, []policy.JobRuleUse{u}, jobCallOf(t, full, 0, tc.args)); d.Effect != tc.want {
				t.Fatalf("%+v, want %s", d, tc.want)
			}
		})
	}
}

// repo-in-orgs keeps every repository and owner a call names inside orgs,
// by whole name and without case (Review Focus 3, Q72, Q73).
func TestRepoInOrgsDecidesCalls(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args string
		want             policy.Effect
	}{
		{"in an org", "create_branch", `{"owner":"nebari-dev","repo":"tapas","branch":"b"}`, policy.Allow},
		{"in the second org", "create_branch", `{"owner":"openteams-ai","repo":"x","branch":"b"}`, policy.Allow},
		{"outside the orgs", "create_branch", `{"owner":"someone","repo":"tapas","branch":"b"}`, policy.Deny},
		{"in another case", "create_branch", `{"owner":"Nebari-Dev","repo":"tapas","branch":"b"}`, policy.Allow},
		{"a longer name", "create_branch", `{"owner":"nebari-dev-evil","repo":"tapas","branch":"b"}`, policy.Deny},
		{"a path in the owner", "create_branch", `{"owner":"nebari-dev/../x","repo":"tapas","branch":"b"}`, policy.Deny},
		{"a path in the repo", "create_branch", `{"owner":"nebari-dev","repo":"../../someone/x","branch":"b"}`, policy.Deny},
		{"a repo of dots", "create_branch", `{"owner":"nebari-dev","repo":"..","branch":"b"}`, policy.Deny},
		{"no owner", "create_branch", `{"repo":"tapas","branch":"b"}`, policy.Deny},
		{"no repo where it is required", "create_branch", `{"owner":"nebari-dev","branch":"b"}`, policy.Deny},
		{"an owner that is not a string", "create_branch", `{"owner":["nebari-dev"],"repo":"tapas"}`, policy.Deny},
		{"a non-ASCII owner", "create_branch", `{"owner":"nebarı-dev","repo":"tapas"}`, policy.Deny},
		{"an argument the template does not know", "create_branch", `{"owner":"nebari-dev","repo":"tapas","branch":"b","org":"someone"}`, policy.Deny},
		{"fork without organization", "fork_repository", `{"owner":"nebari-dev","repo":"tapas"}`, policy.Deny},
		{"fork to an organization outside", "fork_repository", `{"owner":"nebari-dev","repo":"tapas","organization":"someone"}`, policy.Deny},
		{"fork to an org", "fork_repository", `{"owner":"nebari-dev","repo":"tapas","organization":"OpenTeams-AI"}`, policy.Allow},
		{"a head from a fork outside", "create_pull_request", `{"owner":"nebari-dev","repo":"tapas","base":"main","head":"someone:fix","title":"t"}`, policy.Deny},
		{"a head from a fork inside", "create_pull_request", `{"owner":"nebari-dev","repo":"tapas","base":"main","head":"openteams-ai:fix","title":"t"}`, policy.Allow},
		{"a head branch", "create_pull_request", `{"owner":"nebari-dev","repo":"tapas","base":"main","head":"fix","title":"t"}`, policy.Allow},
		{"a list filter on a head outside", "list_pull_requests", `{"owner":"nebari-dev","repo":"tapas","head":"someone:fix"}`, policy.Deny},
		{"reviewers are not checked", "create_pull_request", `{"owner":"nebari-dev","repo":"tapas","base":"main","head":"fix","title":"t","reviewers":["someone","other-org/team"]}`, policy.Allow},
		{"a parent owner outside", "issue_write", `{"owner":"nebari-dev","repo":"tapas","method":"create","parent_owner":"someone","parent_repo":"x"}`, policy.Deny},
		{"a parent repo with a parent owner outside", "issue_write", `{"owner":"nebari-dev","repo":"tapas","method":"create","parent_repo":"x","parent_owner":"someone"}`, policy.Deny},
		{"a parent repo that is a path", "issue_write", `{"owner":"nebari-dev","repo":"tapas","method":"create","parent_owner":"nebari-dev","parent_repo":"../x"}`, policy.Deny},
		{"a parent inside", "issue_write", `{"owner":"nebari-dev","repo":"tapas","method":"create","parent_owner":"nebari-dev","parent_repo":"x"}`, policy.Allow},
		{"an optional repo left out", "list_issue_types", `{"owner":"nebari-dev"}`, policy.Allow},
		{"an optional repo with the owner outside", "list_issue_types", `{"owner":"someone"}`, policy.Deny},
		{"an optional repo that is a path", "list_issue_types", `{"owner":"nebari-dev","repo":"../x"}`, policy.Deny},
		{"another connector's tool is not this use's", "", `{"owner":"someone","repo":"x"}`, policy.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := "github__" + tc.tool
			call := tool
			if tc.tool == "" {
				tool, call = "github__create_branch", "gitlab__create_branch"
			}
			u := use(policy.TemplateRepoInOrgs, `{"tool":"`+tool+`","orgs":["nebari-dev","openteams-ai"]}`)
			if d := checkJob(t, []policy.JobRuleUse{u}, jobCallOf(t, call, 0, tc.args)); d.Effect != tc.want {
				t.Fatalf("%+v, want %s", d, tc.want)
			}
		})
	}
}

// max-calls-per-run caps the calls of its tool per run and reads no
// argument.
func TestMaxCallsPerRunDecidesCalls(t *testing.T) {
	u := use(policy.TemplateMaxCallsPerRun, `{"tool":"github__list_commits","n":3}`)
	runCallRows(t, u, "github__list_commits", []callRow{
		{name: "the first call", calls: 0, args: `{}`, want: policy.Allow},
		{name: "the nth call", calls: 2, args: `{"anything":1}`, want: policy.Allow},
		{name: "one past n", calls: 3, args: `{}`, want: policy.Deny},
		{name: "well past n", calls: 40, args: `{}`, want: policy.Deny},
		{name: "another tool", tool: "github__get_me", calls: 40, args: `{}`, want: policy.Allow},
	})
	in := jobCallOf(t, "github__list_commits", 0, `{}`)
	in.Run = nil
	if d := checkJob(t, []policy.JobRuleUse{u}, in); d.Effect != policy.Deny {
		t.Fatalf("a call with no run: %+v, want deny", d)
	}
}

// A deny names the rule as Tapas worded it and gives the template's reason.
func TestCheckJobNamesTheDenyingRule(t *testing.T) {
	uses := []policy.JobRuleUse{
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
		use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":1}`),
		use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__reply","n":1}`),
	}
	d := checkJob(t, uses, jobCallOf(t, "gmail__send_message", 1, `{"to":["bob@example.com"]}`))
	want := []string{"At most 1 call of gmail__send_message per run", "Mail from gmail__send_message goes only to the job's owner"}
	if d.Effect != policy.Deny || !slices.Equal(d.Rules, want) {
		t.Fatalf("%+v, want deny by %v", d, want)
	}
	if !strings.Contains(d.Reason, "owner") || !strings.Contains(d.Reason, "calls") || !strings.HasSuffix(d.Reason, ".") {
		t.Fatalf("reason %q", d.Reason)
	}
	if d := checkJob(t, uses, jobCallOf(t, "gmail__send_message", 0, `{"to":["alice@example.com"]}`)); d.Effect != policy.Allow || len(d.Rules) != 0 {
		t.Fatalf("%+v, want allow", d)
	}
}

// CheckJob fails closed on a use it cannot decide by.
func TestCheckJobRefusesBadUses(t *testing.T) {
	in := jobCallOf(t, "gmail__send_message", 0, `{"to":["alice@example.com"]}`)
	for _, tc := range []struct {
		name string
		u    policy.JobRuleUse
	}{
		{"an unknown template", use("custom", `{"tool":"gmail__send_message"}`)},
		{"no tool", use(policy.TemplateRecipientIsOwner, `{}`)},
		{"params not an object", use(policy.TemplateRecipientIsOwner, `"gmail__send_message"`)},
		{"n below 1", use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":0}`)},
		{"empty orgs", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":[]}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if d, err := jobRules(t).CheckJob(ctx, []policy.JobRuleUse{tc.u}, in); err == nil {
				t.Fatalf("no error: %+v", d)
			}
			if d := policy.EvaluateJob(ctx, jobRules(t), []policy.JobRuleUse{tc.u}, in); d.Effect != policy.Deny {
				t.Fatalf("EvaluateJob %+v, want deny", d)
			}
		})
	}
}

// usedTool is tool as the connector lists it, with these input properties.
func usedTool(catalog, tool, mode string, props ...string) policy.UsedTool {
	p := map[string]any{}
	for _, name := range props {
		p[name] = map[string]any{"type": "string"}
	}
	raw, _ := json.Marshal(map[string]any{"type": "object", "properties": p})
	return policy.UsedTool{Catalog: catalog, Tool: tool, Mode: mode, Schema: raw}
}

func knownArgs(t *testing.T, template, catalog, tool string) []string {
	t.Helper()
	for _, tpl := range policy.JobTemplates() {
		for _, c := range tpl.Covers {
			if tpl.ID == template && c.Catalog == catalog && c.Tool == tool {
				return c.Arguments
			}
		}
	}
	t.Fatalf("%s does not cover %s %s", template, catalog, tool)
	return nil
}

// Describe refuses rules Tapas cannot enforce as written, naming what is
// wrong (Journey 7).
func TestDescribeRefusesWhatItCannotEnforce(t *testing.T) {
	send := usedTool("google-gmail", "gmail__send_message", "write", knownArgs(t, policy.TemplateRecipientIsOwner, "google-gmail", "send_message")...)
	branch := usedTool("github", "github__create_branch", "write", "branch", "from_branch", "owner", "repo")
	tools := []policy.UsedTool{send, branch}
	for _, tc := range []struct {
		name  string
		u     policy.JobRuleUse
		tools []policy.UsedTool
		names []string // each in the error
	}{
		{"an unknown template", use("send-anywhere", `{"tool":"gmail__send_message"}`), tools, []string{"send-anywhere"}},
		{"params not an object", use(policy.TemplateRecipientIsOwner, `["gmail__send_message"]`), tools, []string{"recipient-is-owner", "params"}},
		{"a missing tool", use(policy.TemplateRecipientIsOwner, `{}`), tools, []string{"recipient-is-owner", "tool"}},
		{"a tool of the wrong type", use(policy.TemplateRecipientIsOwner, `{"tool":7}`), tools, []string{"tool"}},
		{"an unknown parameter", use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message","to":"x"}`), tools, []string{"to"}},
		{"a missing n", use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message"}`), tools, []string{"max-calls-per-run", "n"}},
		{"n of the wrong type", use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":"5"}`), tools, []string{"n"}},
		{"n a fraction", use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":1.5}`), tools, []string{"n"}},
		{"n below 1", use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":0}`), tools, []string{"n", "1"}},
		{"missing orgs", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch"}`), tools, []string{"repo-in-orgs", "orgs"}},
		{"empty orgs", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":[]}`), tools, []string{"orgs"}},
		{"orgs of the wrong type", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":"nebari-dev"}`), tools, []string{"orgs"}},
		{"an org that is not a GitHub name", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["nebari-dev/tapas"]}`), tools, []string{"nebari-dev/tapas"}},
		{"a tool not on the call list", use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__reply","n":1}`), tools, []string{"gmail__reply"}},
		{"a tool the template does not cover", use(policy.TemplateRecipientIsOwner, `{"tool":"github__create_branch"}`), tools, []string{"recipient-is-owner", "github__create_branch"}},
		{"a covered name on another connector", use(policy.TemplateRecipientIsOwner, `{"tool":"mail__send_message"}`),
			[]policy.UsedTool{usedTool("other-mail", "mail__send_message", "write", "to")}, []string{"mail__send_message"}},
		{"a listed property the template does not know", use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
			[]policy.UsedTool{usedTool("google-gmail", "gmail__send_message", "write", "to", "cc", "bcc", "replyTo")}, []string{"replyTo", "gmail__send_message"}},
		{"a schema that is not JSON", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["nebari-dev"]}`),
			[]policy.UsedTool{{Catalog: "github", Tool: "github__create_branch", Mode: "write", Schema: json.RawMessage(`{"properties":`)}}, []string{"github__create_branch", "schema"}},
		{"no listed schema", use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["nebari-dev"]}`),
			[]policy.UsedTool{{Catalog: "github", Tool: "github__create_branch", Mode: "write"}}, []string{"github__create_branch", "schema"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{tc.u}, tc.tools)
			if err == nil {
				t.Fatalf("no error: %+v", rules)
			}
			for _, n := range tc.names {
				if !strings.Contains(err.Error(), n) {
					t.Errorf("error %q does not name %q", err, n)
				}
			}
		})
	}
}

// Every write tool on the call list needs a rule, and a write tool an
// argument-checking template covers needs that template, not only a cap
// (spec: Describe checks "every write tool has the use Q70 asks for").
func TestDescribeNeedsARuleOnEveryWriteTool(t *testing.T) {
	send := usedTool("google-gmail", "gmail__send_message", "write", knownArgs(t, policy.TemplateRecipientIsOwner, "google-gmail", "send_message")...)
	post := policy.UsedTool{Catalog: "slack", Tool: "slack__post", Mode: "write"}
	search := usedTool("google-gmail", "gmail__search_threads", "read", "query")
	for _, tc := range []struct {
		name  string
		uses  []policy.JobRuleUse
		tools []policy.UsedTool
		names []string // each in the error; nil: no error
	}{
		{"a cap only on a covered write tool", []policy.JobRuleUse{
			use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":1}`),
		}, []policy.UsedTool{send}, []string{"gmail__send_message", "recipient-is-owner"}},
		{"no use on a write tool", nil, []policy.UsedTool{send}, []string{"gmail__send_message"}},
		{"no use on an uncovered write tool", []policy.JobRuleUse{
			use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
		}, []policy.UsedTool{send, post}, []string{"slack__post"}},
		{"the covering template and a cap", []policy.JobRuleUse{
			use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
			use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":1}`),
		}, []policy.UsedTool{send}, nil},
		{"a cap only on an uncovered write tool", []policy.JobRuleUse{
			use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`),
		}, []policy.UsedTool{post}, nil},
		{"a read tool with no use", nil, []policy.UsedTool{search}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jobRules(t).Describe(ctx, tc.uses, tc.tools)
			if tc.names == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, n := range tc.names {
				if !strings.Contains(err.Error(), n) {
					t.Errorf("error %q does not name %q", err, n)
				}
			}
		})
	}
}

// Describe refuses a job whose uses, together, it cannot enforce as one
// rule set: the same template twice on one tool, whose examples would
// contradict each other.
func TestDescribeRefusesConflictingUses(t *testing.T) {
	branch := usedTool("github", "github__create_branch", "write", "branch", "from_branch", "owner", "repo")
	post := policy.UsedTool{Catalog: "slack", Tool: "slack__post", Mode: "write"}
	tools := []policy.UsedTool{branch, post}
	for _, tc := range []struct {
		name  string
		uses  []policy.JobRuleUse
		names []string // each in the error; nil: no error
	}{
		{"the same template twice on one tool", []policy.JobRuleUse{
			use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["a-org"]}`),
			use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["b-org"]}`),
		}, []string{"repo-in-orgs", "github__create_branch"}},
		{"two caps on one tool", []policy.JobRuleUse{
			use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`),
			use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":2}`),
		}, []string{"max-calls-per-run", "slack__post"}},
		{"two templates on one tool", []policy.JobRuleUse{
			use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["a-org"]}`),
			use(policy.TemplateMaxCallsPerRun, `{"tool":"github__create_branch","n":2}`),
			use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`), // every write tool needs a rule
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jobRules(t).Describe(ctx, tc.uses, tools)
			if tc.names == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, n := range tc.names {
				if !strings.Contains(err.Error(), n) {
					t.Errorf("error %q does not name %q", err, n)
				}
			}
		})
	}
}

// Describe words every rule itself, from its parameters; the agent's
// words never reach the page (golden strings).
func TestDescribeWordsEachRule(t *testing.T) {
	gmail := func(tool string) policy.UsedTool {
		return usedTool("google-gmail", "gmail__"+tool, "write", knownArgs(t, policy.TemplateRecipientIsOwner, "google-gmail", tool)...)
	}
	github := func(tool string) policy.UsedTool {
		return usedTool("github", "github__"+tool, "write", knownArgs(t, policy.TemplateRepoInOrgs, "github", tool)...)
	}
	tools := []policy.UsedTool{gmail("send_message"), gmail("reply"), gmail("forward"), gmail("create_draft"), github("create_pull_request"), github("fork_repository"), github("delete_file"),
		{Catalog: "slack", Tool: "slack__post", Mode: "write"}}
	for _, tc := range []struct {
		u                  policy.JobRuleUse
		title, description string
	}{
		{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
			"Mail from gmail__send_message goes only to the job's owner",
			"Every address in to, cc and bcc of gmail__send_message must be the job owner's email address. A saved draft (draftId) may not be sent. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__reply"}`),
			"Mail from gmail__reply goes only to the job's owner",
			"Every address in to, cc and bcc of gmail__reply must be the job owner's email address. The reply must name its recipients in to and cc, and may not reply to all. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__forward"}`),
			"Mail from gmail__forward goes only to the job's owner",
			"Every address in to, cc and bcc of gmail__forward must be the job owner's email address. The forward must name its recipients in to. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__create_draft"}`),
			"Mail from gmail__create_draft goes only to the job's owner",
			"Every address in to, cc and bcc of gmail__create_draft must be the job owner's email address. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateRepoInOrgs, `{"tool":"github__delete_file","orgs":["nebari-dev"]}`),
			"github__delete_file only in nebari-dev",
			"Every repository and owner github__delete_file names must be in nebari-dev, compared without case. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateRepoInOrgs, `{"tool":"github__create_pull_request","orgs":["nebari-dev","openteams-ai"]}`),
			"github__create_pull_request only in nebari-dev or openteams-ai",
			"Every repository and owner github__create_pull_request names must be in nebari-dev or openteams-ai, compared without case. A head of the form owner:branch must name one of them. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateRepoInOrgs, `{"tool":"github__fork_repository","orgs":["a","b","c"]}`),
			"github__fork_repository only in a, b or c",
			"Every repository and owner github__fork_repository names must be in a, b or c, compared without case. A fork must name one of them as its organization. The call may pass only the arguments the platform knows the tool takes."},
		{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":5}`),
			"At most 5 calls of slack__post per run",
			"Each run of the job may call slack__post at most 5 times, over all its attempts; later calls are refused. The call's arguments are not checked."},
		{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`),
			"At most 1 call of slack__post per run",
			"Each run of the job may call slack__post at most once, over all its attempts; later calls are refused. The call's arguments are not checked."},
	} {
		t.Run(tc.title, func(t *testing.T) {
			// Only the tool the use guards is on the call list: every write
			// tool needs a rule.
			k := slices.IndexFunc(tools, func(ut policy.UsedTool) bool { return strings.Contains(string(tc.u.Params), `"`+ut.Tool+`"`) })
			rules, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{tc.u}, tools[k:k+1])
			if err != nil {
				t.Fatal(err)
			}
			if len(rules) != 1 {
				t.Fatalf("%d rules", len(rules))
			}
			r := rules[0]
			if r.Title != tc.title || r.Description != tc.description {
				t.Fatalf("title %q\ndescription %q", r.Title, r.Description)
			}
			if r.Effect != policy.Deny || !strings.HasPrefix(r.Package, "tapas.job.") {
				t.Fatalf("%+v", r)
			}
		})
	}
	// One rule per use, in order.
	uses := []policy.JobRuleUse{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":2}`), use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`)}
	rules, err := jobRules(t).Describe(ctx, uses, []policy.UsedTool{tools[0], tools[len(tools)-1]})
	if err != nil || len(rules) != 2 || rules[0].Title != "At most 2 calls of slack__post per run" || rules[1].ID == rules[0].ID {
		t.Fatalf("%+v %v", rules, err)
	}
}

// Derive gives one allowed and one denied example per use, and for
// recipient-is-owner one denied example per recipient field; each
// evaluates as labelled with the owner's email and its call count (Q31,
// Q77).
func TestDeriveExamplesEvaluateAsLabelled(t *testing.T) {
	r := jobRules(t)
	every := []policy.JobRuleUse{
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__reply"}`),
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__forward"}`),
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__create_draft"}`),
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__update_draft"}`),
		use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__reply","n":3}`),
		use(policy.TemplateRepoInOrgs, `{"tool":"github__fork_repository","orgs":["nebari-dev","openteams-ai"]}`),
		use(policy.TemplateRepoInOrgs, `{"tool":"github__create_pull_request","orgs":["nebari-dev"]}`),
		use(policy.TemplateRepoInOrgs, `{"tool":"github__list_issue_types","orgs":["nebari-dev"]}`),
		use(policy.TemplateRepoInOrgs, `{"tool":"github__sub_issue_write","orgs":["nebari-dev"]}`),
		use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`),
	}
	for _, tc := range []struct {
		name    string
		uses    []policy.JobRuleUse
		allowed int
		denied  int
	}{
		{"each use alone", nil, 0, 0},
		{"every use together", every, 11, 5*3 + 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sets := [][]policy.JobRuleUse{tc.uses}
			if tc.uses == nil {
				sets = nil
				for _, u := range every {
					sets = append(sets, []policy.JobRuleUse{u})
				}
			}
			for _, uses := range sets {
				examples, err := r.Derive(ctx, uses, "Alice.Smith@Example.com")
				if err != nil {
					t.Fatal(err)
				}
				allowed, denied := 0, 0
				for _, ex := range examples {
					in := jobCallOf(t, ex.Tool, ex.Calls, string(ex.Arguments))
					in.Who.Email = "Alice.Smith@Example.com"
					d := policy.EvaluateJob(ctx, r, uses, in)
					if want := map[bool]policy.Effect{false: policy.Allow, true: policy.Deny}[ex.Denied]; d.Effect != want {
						t.Errorf("%s (%s %s, calls %d): %+v, want %s", ex.Title, ex.Tool, ex.Arguments, ex.Calls, d, want)
					}
					if ex.Title == "" {
						t.Errorf("an example without a title: %+v", ex)
					}
					if ex.Denied {
						denied++
					} else {
						allowed++
					}
				}
				if tc.uses == nil {
					want := 1
					if uses[0].Template == policy.TemplateRecipientIsOwner {
						want = 3
					}
					if allowed != 1 || denied != want {
						t.Errorf("%s: %d allowed, %d denied; want 1 and %d", uses[0].Params, allowed, denied, want)
					}
				} else if allowed != tc.allowed || denied != tc.denied {
					t.Errorf("%d allowed, %d denied; want %d and %d", allowed, denied, tc.allowed, tc.denied)
				}
			}
		})
	}
}

// The allowed recipient example names the owner; the cap's examples sit on
// either side of n; denied recipient examples name each field once.
func TestDeriveExamplesShowWhatIsChecked(t *testing.T) {
	r := jobRules(t)
	ex, err := r.Derive(ctx, []policy.JobRuleUse{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`)}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if ex[0].Denied || !strings.Contains(string(ex[0].Arguments), owner) || ex[0].Tool != "gmail__send_message" {
		t.Fatalf("allowed example %+v", ex[0])
	}
	var fields []string
	for _, e := range ex[1:] {
		var args map[string]any
		if err := json.Unmarshal(e.Arguments, &args); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"to", "cc", "bcc"} {
			if v, ok := args[f]; ok && !strings.Contains(fmt.Sprint(v), owner) {
				fields = append(fields, f)
			}
		}
	}
	if !slices.Equal(fields, []string{"to", "cc", "bcc"}) {
		t.Fatalf("denied examples put someone else in %v", fields)
	}
	ex, err = r.Derive(ctx, []policy.JobRuleUse{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":4}`)}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ex) != 2 || ex[0].Denied || ex[0].Calls != 3 || !ex[1].Denied || ex[1].Calls != 4 {
		t.Fatalf("cap examples %+v", ex)
	}
	if _, err := r.Derive(ctx, []policy.JobRuleUse{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`)}, ""); err == nil {
		t.Fatal("derived recipient examples with no owner email")
	}
	if _, err := r.Derive(ctx, []policy.JobRuleUse{use("custom", `{}`)}, owner); err == nil {
		t.Fatal("derived examples for an unknown template")
	}
}

// A job template reads input and data.params and nothing else: no org
// rules, no imports, no require_approval. A template that tries is refused
// when the templates are compiled.
func TestJobTemplatesMayReadOnlyTheirParams(t *testing.T) {
	good := opa.JobTemplateSources(t)
	for _, tc := range []struct {
		name, src, want string
	}{
		{"reads the org rules", "x := data.tapas.rules", "data.tapas.rules"},
		{"reads an admin rule", "x := data.tapas.admin.email.deny", "data.tapas.admin"},
		{"reads all of data", "x := data", "data"},
		{"reads data by a computed key", `x := data[input.where.tool]`, "data"},
		{"asks for approval", "# METADATA\n# title: t\n# description: d\nrequire_approval contains rego.metadata.rule() if { input.run.calls > 1 }", "require_approval"},
		{"a deny without METADATA", "deny contains {\"title\": \"t\", \"description\": \"d\"} if { input.run.calls > 1 }", "METADATA"},
		{"a field the input does not have", "x := input.run.attempt", "attempt"},
		{"a built-in that reaches out", `x := http.send({"method": "get", "url": "http://example.com"})`, "http.send"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := maps.Clone(good)
			files["max_calls_per_run.rego"] += "\n" + tc.src + "\n"
			if _, err := opa.NewJobRulesFrom(opa.JobConfig{}, files); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want one naming %q", err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name  string
		files func(map[string]string)
		want  string
	}{
		{"an import", func(f map[string]string) {
			f["max_calls_per_run.rego"] = strings.Replace(f["max_calls_per_run.rego"], "package tapas.job.max_calls_per_run\n", "package tapas.job.max_calls_per_run\n\nimport data.tapas.lib\n", 1)
		}, "import"},
		{"another package", func(f map[string]string) { f["x.rego"] = "package tapas.rules.x\n\nx := 1\n" }, "tapas.rules.x"},
		{"a template missing", func(f map[string]string) { delete(f, "repo_in_orgs.rego") }, "repo-in-orgs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := maps.Clone(good)
			tc.files(files)
			if _, err := opa.NewJobRulesFrom(opa.JobConfig{}, files); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want one naming %q", err, tc.want)
			}
		})
	}
	if _, err := opa.NewJobRulesFrom(opa.JobConfig{}, good); err != nil {
		t.Fatalf("the shipped templates: %v", err)
	}
}

// An evaluation past the timeout is an error, which EvaluateJob turns into
// a deny.
func TestJobRulesTimeoutDenies(t *testing.T) {
	r, err := opa.NewJobRules(opa.JobConfig{Timeout: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	uses := []policy.JobRuleUse{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`)}
	in := jobCallOf(t, "gmail__send_message", 0, `{"to":["alice@example.com"]}`)
	if _, err := r.CheckJob(ctx, uses, in); err == nil {
		t.Fatal("no error past the timeout")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v does not wrap the deadline", err)
	}
	if d := policy.EvaluateJob(ctx, r, uses, in); d.Effect != policy.Deny {
		t.Fatalf("%+v, want deny", d)
	}
}

// The templates' own Rego tests pass, as `opa test` would run them.
func TestJobTemplatesRegoTestsPass(t *testing.T) {
	modules, store, err := tester.Load([]string{"jobtemplates"}, nil)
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
	perPackage := map[string]int{}
	for r := range ch {
		perPackage[r.Package]++
		if r.Fail || r.Error != nil || r.Skip {
			t.Errorf("%s.%s: fail=%v skip=%v err=%v", r.Package, r.Name, r.Fail, r.Skip, r.Error)
		}
	}
	for _, pkg := range []string{"data.tapas.job.recipient_is_owner_test", "data.tapas.job.repo_in_orgs_test", "data.tapas.job.max_calls_per_run_test"} {
		if perPackage[pkg] < 2 {
			t.Errorf("%s ran %d tests", pkg, perPackage[pkg])
		}
	}
}

// The arguments each template's Rego knows per tool are exactly those
// policy.JobTemplates lists, which Describe compares listed schemas with.
func TestJobTemplatesRegoKnowsTheListedArguments(t *testing.T) {
	src := opa.JobTemplateSources(t)
	for _, tc := range []struct{ id, file, pkg string }{
		{policy.TemplateRecipientIsOwner, "recipient_is_owner.rego", "recipient_is_owner"},
		{policy.TemplateRepoInOrgs, "repo_in_orgs.rego", "repo_in_orgs"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			rs, err := rego.New(rego.Query("x := data.tapas.job."+tc.pkg+".arguments"), rego.Module(tc.file, src[tc.file])).Eval(ctx)
			if err != nil || len(rs) != 1 {
				t.Fatalf("%v %v", rs, err)
			}
			got := map[string][]string{}
			for tool, args := range rs[0].Bindings["x"].(map[string]any) {
				for _, a := range args.([]any) {
					got[tool] = append(got[tool], a.(string))
				}
				slices.Sort(got[tool])
			}
			want := map[string][]string{}
			for _, tpl := range policy.JobTemplates() {
				if tpl.ID == tc.id {
					for _, c := range tpl.Covers {
						want[c.Tool] = c.Arguments
					}
				}
			}
			if !maps.EqualFunc(got, want, slices.Equal) {
				t.Fatalf("rego %v\ngo %v", got, want)
			}
		})
	}
}

// A denied repo-in-orgs example names an owner outside orgs, whatever
// orgs holds, so it evaluates as labelled.
func TestDeriveOutsiderIsNeverAnOrg(t *testing.T) {
	for _, tc := range []struct {
		name string
		orgs string
	}{
		{"the first two outsiders are orgs", `["someone-else","another-account"]`},
		{"the outsiders in another case", `["Someone-Else","SOMEONE-ELSE-2","another-account"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uses := []policy.JobRuleUse{use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":`+tc.orgs+`}`)}
			examples, err := jobRules(t).Derive(ctx, uses, owner)
			if err != nil {
				t.Fatal(err)
			}
			for _, ex := range examples {
				d := policy.EvaluateJob(ctx, jobRules(t), uses, jobCallOf(t, ex.Tool, ex.Calls, string(ex.Arguments)))
				if want := map[bool]policy.Effect{false: policy.Allow, true: policy.Deny}[ex.Denied]; d.Effect != want {
					t.Errorf("%s (%s): %+v, want %s", ex.Title, ex.Arguments, d, want)
				}
			}
		})
	}
}

// A typed-nil *JobRules in a JobChecker denies instead of panicking.
func TestATypedNilJobRulesDenies(t *testing.T) {
	var r *opa.JobRules
	uses := []policy.JobRuleUse{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`)}
	if d := policy.EvaluateJob(ctx, r, uses, jobCallOf(t, "slack__post", 0, `{}`)); d.Effect != policy.Deny {
		t.Fatalf("%+v, want deny", d)
	}
}

// One CheckJob with three uses (Q30: under 1 ms on the dev machine).
func BenchmarkCheckJob(b *testing.B) {
	r := jobRules(b)
	uses := []policy.JobRuleUse{
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`),
		use(policy.TemplateRepoInOrgs, `{"tool":"github__create_pull_request","orgs":["nebari-dev","openteams-ai"]}`),
		use(policy.TemplateMaxCallsPerRun, `{"tool":"gmail__send_message","n":10}`),
	}
	in := jobCallOf(b, "gmail__send_message", 3, `{"to":["Alice <alice@example.com>"],"cc":["alice@example.com"],"subject":"Your week","body":"..."}`)
	b.ResetTimer()
	for b.Loop() {
		d, err := r.CheckJob(ctx, uses, in)
		if err != nil || d.Effect != policy.Allow {
			b.Fatalf("%+v %v", d, err)
		}
	}
}
