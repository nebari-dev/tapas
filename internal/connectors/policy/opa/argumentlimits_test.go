package opa_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// limitsUse is an argument-limits use of tool, which takes arguments, with
// limits (a JSON list).
func limitsUse(tool, arguments, limits string) policy.JobRuleUse {
	return use(policy.TemplateArgumentLimits, `{"tool":"`+tool+`","arguments":`+arguments+`,"limits":`+limits+`}`)
}

// typedTool is tool as its connector lists it, with each argument's schema.
func typedTool(catalog, tool, mode string, props map[string]string) policy.UsedTool {
	p := map[string]json.RawMessage{}
	for name, schema := range props {
		p[name] = json.RawMessage(schema)
	}
	raw, _ := json.Marshal(map[string]any{"type": "object", "properties": p})
	return policy.UsedTool{Catalog: catalog, Tool: tool, Mode: mode, Schema: raw}
}

var postArgs = map[string]string{
	"channel": `{"type":"string"}`, "text": `{"type":"string"}`, "to": `{"type":"array","items":{"type":"string"}}`,
	"priority": `{"type":"integer"}`, "urgent": `{"type":"boolean"}`,
}

const postArguments = `["channel","priority","text","to","urgent"]`

// Each general limit lets through only a call that names the argument with
// a value inside it, compared exactly, and refuses everything else.
func TestArgumentLimitsDecideCalls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits string
		rows   []callRow
	}{
		{"equals a string", `[{"argument":"channel","equals":"C1"}]`, []callRow{
			{name: "the value", args: `{"channel":"C1","text":"hi"}`, want: policy.Allow},
			{name: "another value", args: `{"channel":"C2"}`, want: policy.Deny},
			{name: "another case", args: `{"channel":"c1"}`, want: policy.Deny},
			{name: "a lookalike", args: `{"channel":"С1"}`, want: policy.Deny},
			{name: "a trailing space", args: `{"channel":"C1 "}`, want: policy.Deny},
			{name: "two in one string", args: `{"channel":"C1,C2"}`, want: policy.Deny},
			{name: "a list of it", args: `{"channel":["C1"]}`, want: policy.Deny},
			{name: "an object", args: `{"channel":{"id":"C1"}}`, want: policy.Deny},
			{name: "null", args: `{"channel":null}`, want: policy.Deny},
			{name: "left out", args: `{"text":"hi"}`, want: policy.Deny},
			{name: "no arguments", args: `{}`, want: policy.Deny},
			{name: "arguments not an object", args: `["C1"]`, want: policy.Deny},
			{name: "arguments null", args: `null`, want: policy.Deny},
			{name: "an argument the tool did not take", args: `{"channel":"C1","also":"C2"}`, want: policy.Deny},
			{name: "an argument in another case", args: `{"channel":"C1","Channel":"C2"}`, want: policy.Deny},
			{name: "another tool", tool: "slack__other", args: `{"channel":"C9"}`, want: policy.Allow},
		}},
		{"is one of", `[{"argument":"channel","oneOf":["C1","C2"]}]`, []callRow{
			{name: "the first", args: `{"channel":"C1"}`, want: policy.Allow},
			{name: "the second", args: `{"channel":"C2"}`, want: policy.Allow},
			{name: "neither", args: `{"channel":"C3"}`, want: policy.Deny},
			{name: "both in a list", args: `{"channel":["C1","C2"]}`, want: policy.Deny},
		}},
		{"equals a number", `[{"argument":"priority","equals":2}]`, []callRow{
			{name: "the number", args: `{"priority":2}`, want: policy.Allow},
			{name: "it as text", args: `{"priority":"2"}`, want: policy.Deny},
			{name: "another number", args: `{"priority":3}`, want: policy.Deny},
		}},
		{"equals a boolean", `[{"argument":"urgent","equals":false}]`, []callRow{
			{name: "false", args: `{"urgent":false}`, want: policy.Allow},
			{name: "true", args: `{"urgent":true}`, want: policy.Deny},
			{name: "zero", args: `{"urgent":0}`, want: policy.Deny},
			{name: "false as text", args: `{"urgent":"false"}`, want: policy.Deny},
		}},
		{"is the owner", `[{"argument":"channel","isOwner":true}]`, []callRow{
			{name: "the owner's address", args: `{"channel":"alice@example.com"}`, want: policy.Allow},
			{name: "another case", args: `{"channel":"Alice@example.com"}`, want: policy.Deny},
			{name: "a display name", args: `{"channel":"Alice <alice@example.com>"}`, want: policy.Deny},
			{name: "two addresses", args: `{"channel":"alice@example.com, bob@example.com"}`, want: policy.Deny},
			{name: "someone else", args: `{"channel":"bob@example.com"}`, want: policy.Deny},
			{name: "a lookalike", args: `{"channel":"alice@exаmple.com"}`, want: policy.Deny},
			{name: "no owner address", email: "-", args: `{"channel":""}`, want: policy.Deny},
			{name: "an owner address that is not plain", email: "alice@example.com\n", args: `{"channel":"alice@example.com\n"}`, want: policy.Deny},
		}},
		{"each item of a list", `[{"argument":"to","isOwner":true,"list":true}]`, []callRow{
			{name: "the owner", args: `{"to":["alice@example.com"]}`, want: policy.Allow},
			{name: "the owner twice", args: `{"to":["alice@example.com","alice@example.com"]}`, want: policy.Allow},
			{name: "the owner and someone else", args: `{"to":["alice@example.com","bob@example.com"]}`, want: policy.Deny},
			{name: "an empty list", args: `{"to":[]}`, want: policy.Deny},
			{name: "a single value", args: `{"to":"alice@example.com"}`, want: policy.Deny},
			{name: "a list in the list", args: `{"to":[["alice@example.com"]]}`, want: policy.Deny},
		}},
		{"two limits", `[{"argument":"channel","equals":"C1"},{"argument":"priority","oneOf":[1,2]}]`, []callRow{
			{name: "both inside", args: `{"channel":"C1","priority":1}`, want: policy.Allow},
			{name: "one outside", args: `{"channel":"C1","priority":3}`, want: policy.Deny},
			{name: "one left out", args: `{"channel":"C1"}`, want: policy.Deny},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runCallRows(t, limitsUse("slack__post", postArguments, tc.limits), "slack__post", tc.rows)
		})
	}
}

// A deny names the rule as worded and says what to do.
func TestArgumentLimitsNameTheDenyingRule(t *testing.T) {
	u := limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"}]`)
	d := checkJob(t, []policy.JobRuleUse{u}, jobCallOf(t, "slack__post", 0, `{"channel":"C2"}`))
	if d.Effect != policy.Deny || len(d.Rules) != 1 || d.Rules[0] != "Limits on slack__post" {
		t.Fatalf("%+v", d)
	}
	if !strings.Contains(d.Reason, "outside") {
		t.Fatalf("reason %q", d.Reason)
	}
}

// Describe refuses a general limit it cannot enforce as written, naming
// what is wrong, and words one it can.
func TestArgumentLimitsDescribe(t *testing.T) {
	post := typedTool("slack", "slack__post", "write", postArgs)
	for _, tc := range []struct {
		name  string
		u     policy.JobRuleUse
		tools []policy.UsedTool
		want  string // in the error; "" for none
	}{
		{"a limit on a string", limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"}]`), nil, ""},
		{"a limit on a list", limitsUse("slack__post", postArguments, `[{"argument":"to","isOwner":true,"list":true}]`), nil, ""},
		{"an argument the tool does not take", limitsUse("slack__post", postArguments, `[{"argument":"room","equals":"C1"}]`), nil, "room"},
		{"arguments the tool does not list", limitsUse("slack__post", `["channel"]`, `[{"argument":"channel","equals":"C1"}]`), nil, "priority"},
		{"an argument the tool no longer takes", limitsUse("slack__post", `["channel","old","priority","text","to","urgent"]`, `[{"argument":"channel","equals":"C1"}]`), nil, "old"},
		{"an argument listed twice", limitsUse("slack__post", `["channel","channel","priority","text","to","urgent"]`, `[{"argument":"channel","equals":"C1"}]`), nil, "twice"},
		{"a list where the tool takes one value", limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1","list":true}]`), nil, "channel"},
		{"one value where the tool takes a list", limitsUse("slack__post", postArguments, `[{"argument":"to","isOwner":true}]`), nil, "list"},
		{"a value of another type", limitsUse("slack__post", postArguments, `[{"argument":"priority","equals":"2"}]`), nil, "priority"},
		{"a number with a fraction", limitsUse("slack__post", postArguments, `[{"argument":"priority","equals":2.5}]`), nil, "whole"},
		{"null", limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":null}]`), nil, "channel"},
		{"the owner on a number", limitsUse("slack__post", postArguments, `[{"argument":"priority","isOwner":true}]`), nil, "priority"},
		{"isOwner false", limitsUse("slack__post", postArguments, `[{"argument":"channel","isOwner":false}]`), nil, "isOwner"},
		{"two kinds in one limit", limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1","oneOf":["C1"]}]`), nil, "one of"},
		{"no kind", limitsUse("slack__post", postArguments, `[{"argument":"channel"}]`), nil, "one of"},
		{"a key in another case", limitsUse("slack__post", postArguments, `[{"argument":"channel","OneOf":["C1"]}]`), nil, "OneOf"},
		{"an empty oneOf", limitsUse("slack__post", postArguments, `[{"argument":"channel","oneOf":[]}]`), nil, "oneOf"},
		{"no limits", limitsUse("slack__post", postArguments, `[]`), nil, "limits"},
		{"one argument limited twice", limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"},{"argument":"channel","equals":"C2"}]`), nil, "channel"},
		{"a key given twice", use(policy.TemplateArgumentLimits, `{"tool":"slack__post","arguments":`+postArguments+`,"limits":[{"argument":"channel","argument":"text","equals":"C1"}]}`), nil, "twice"},
		{"an untyped argument", limitsUse("slack__post", `["channel"]`, `[{"argument":"channel","equals":"C1"}]`),
			[]policy.UsedTool{typedTool("slack", "slack__post", "write", map[string]string{"channel": `{}`})}, "type"},
		{"an argument of several types", limitsUse("slack__post", `["channel"]`, `[{"argument":"channel","equals":"C1"}]`),
			[]policy.UsedTool{typedTool("slack", "slack__post", "write", map[string]string{"channel": `{"type":["string","array"]}`})}, "type"},
		{"an argument that is an object", limitsUse("slack__post", `["channel"]`, `[{"argument":"channel","equals":"C1"}]`),
			[]policy.UsedTool{typedTool("slack", "slack__post", "write", map[string]string{"channel": `{"type":"object"}`})}, "type"},
		{"a tool with no listed schema", limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"}]`),
			[]policy.UsedTool{{Catalog: "slack", Tool: "slack__post", Mode: "write"}}, "schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := tc.tools
			if tools == nil {
				tools = []policy.UsedTool{post}
			}
			rules, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{tc.u}, tools)
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want == "" && len(rules) != 1:
				t.Fatalf("%d rules", len(rules))
			case tc.want != "" && err == nil:
				t.Fatalf("no error: %+v", rules)
			case tc.want != "" && !strings.Contains(err.Error(), tc.want):
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

// CheckJob refuses to decide by a use whose parameters are malformed, so a
// stored grant that is not what Describe let through denies every call.
func TestArgumentLimitsCheckJobRefusesBadParams(t *testing.T) {
	in := jobCallOf(t, "slack__post", 0, `{"channel":"C1"}`)
	for _, params := range []string{
		`{"tool":"slack__post","limits":[{"argument":"channel","equals":"C1"}]}`,
		`{"tool":"slack__post","arguments":["channel"]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[{"argument":"text","equals":"C1"}]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[{"argument":"channel","equals":"C1","more":1}]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[{"argument":"channel","equals":["C1"]}]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[{"argument":"channel","oneOf":"C1"}]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[{"argument":"channel","equals":"C1","list":"yes"}]}`,
		`{"tool":"slack__post","arguments":["channel"],"limits":[{"argument":"channel","equals":"C1"}],"extra":1}`,
	} {
		t.Run(params, func(t *testing.T) {
			u := use(policy.TemplateArgumentLimits, params)
			if d, err := jobRules(t).CheckJob(ctx, []policy.JobRuleUse{u}, in); err == nil {
				t.Fatalf("no error: %+v", d)
			}
			if d := policy.EvaluateJob(ctx, jobRules(t), []policy.JobRuleUse{u}, in); d.Effect != policy.Deny {
				t.Fatalf("EvaluateJob %+v, want deny", d)
			}
		})
	}
}

// Describe words each limit plainly, quoting a value so that a hidden or
// lookalike character shows, and naming where the call goes when the
// connector's catalogue entry says which argument that is.
func TestArgumentLimitsWords(t *testing.T) {
	post := typedTool("slack", "slack__post", "write", postArgs)
	branchProps := map[string]string{}
	for _, a := range knownArgs(t, policy.TemplateRepoInOrgs, "github", "create_branch") {
		branchProps[a] = `{"type":"string"}`
	}
	branch := typedTool("github", "github__create_branch", "read", branchProps)
	branch.Destinations = map[string]string{"owner": "account", "repo": "repository"}
	bidi := typedTool("slack", "slack__post", "write", map[string]string{"chan\u202enel": `{"type":"string"}`, "text": `{"type":"string"}`})
	for _, tc := range []struct {
		tool        policy.UsedTool
		arguments   string
		limits      string
		description string
	}{
		{post, postArguments, `[{"argument":"channel","equals":"C1"}]`, `Only when channel is "C1".`},
		{post, postArguments, `[{"argument":"channel","oneOf":["C1","C2"]}]`, `Only when channel is "C1" or "C2".`},
		{post, postArguments, `[{"argument":"channel","equals":"С1\u200b"}]`, `Only when channel is "\u04211\u200b".`},
		{post, postArguments, `[{"argument":"channel","isOwner":true}]`, `Only when channel is the job owner's verified email address.`},
		{post, postArguments, `[{"argument":"to","isOwner":true,"list":true}]`, `Only when to is the job owner's verified email address. to is a list of at least one item, each of which must be so.`},
		{post, postArguments, `[{"argument":"priority","oneOf":[1,2,3]}]`, `Only when priority is 1, 2 or 3.`},
		{post, postArguments, `[{"argument":"channel","equals":"C1"},{"argument":"urgent","equals":false}]`, `Only when channel is "C1". Only when urgent is false.`},
		{branch, `["branch","from_branch","owner","repo"]`, `[{"argument":"repo","oneOf":["tapas","site"]},{"argument":"owner","equals":"nebari-dev"},{"argument":"branch","equals":"main"}]`,
			`Only to repository "tapas" or "site" (repo). Only to account "nebari-dev" (owner). Only when branch is "main".`},
		// A destination argument left free is said to be free.
		{branch, `["branch","from_branch","owner","repo"]`, `[{"argument":"repo","equals":"site"}]`,
			`Only to repository "site" (repo). The account (owner) is not limited.`},
		// A name that is not plain printable ASCII is shown escaped, so it cannot hide or reorder text.
		{bidi, `["chan\u202enel","text"]`, `[{"argument":"chan\u202enel","equals":"C1"},{"argument":"text","equals":"hi"}]`,
			`Only when "chan\u202enel" is "C1". Only when text is "hi".`},
	} {
		t.Run(tc.limits, func(t *testing.T) {
			rules, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{limitsUse(tc.tool.Tool, tc.arguments, tc.limits)}, []policy.UsedTool{tc.tool})
			if err != nil {
				t.Fatal(err)
			}
			r := rules[0]
			tail := " Values are compared exactly, letter case included. A call that leaves out a limited argument, gives it another type, or passes an argument the tool did not take when this was approved is refused."
			if r.Title != "Limits on "+tc.tool.Tool || r.Description != tc.description+tail {
				t.Fatalf("title %q\ndescription %q", r.Title, r.Description)
			}
			if r.Package != "tapas.job.argument_limits" || r.Effect != policy.Deny {
				t.Fatalf("%+v", r)
			}
		})
	}
	// The owner as a destination.
	send := map[string]string{}
	for _, a := range knownArgs(t, policy.TemplateRecipientIsOwner, "google-gmail", "create_draft") {
		send[a] = `{"type":"string"}`
	}
	send["to"] = `{"type":"array","items":{"type":"string"}}`
	names, _ := json.Marshal(knownArgs(t, policy.TemplateRecipientIsOwner, "google-gmail", "create_draft"))
	draft := typedTool("google-gmail", "gmail__create_draft", "write", send)
	draft.Destinations = map[string]string{"to": "recipient", "cc": "recipient", "bcc": "recipient"}
	rules, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{
		use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__create_draft"}`),
		limitsUse("gmail__create_draft", string(names), `[{"argument":"to","isOwner":true,"list":true}]`),
	}, []policy.UsedTool{draft})
	if err != nil || !strings.HasPrefix(rules[1].Description, `Only to the job's owner as recipient (to). to is a list`) {
		t.Fatalf("%+v %v", rules, err)
	}
}

// A tool not listed here (a published workflow's rule, worded before it is
// proposed) is worded without comparing its arguments.
func TestArgumentLimitsWordAnUnlistedTool(t *testing.T) {
	u := limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"}]`)
	rules, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{u}, []policy.UsedTool{{Catalog: "slack", Tool: "slack__post", Unlisted: true}})
	if err != nil || len(rules) != 1 || rules[0].Title != "Limits on slack__post" || !strings.HasPrefix(rules[0].Description, `Only when channel is "C1".`) {
		t.Fatalf("%+v %v", rules, err)
	}
}

// Derive's examples evaluate as labelled, alone and with the other
// templates on the same tool, and limits that together allow no call are
// refused.
func TestArgumentLimitsDerive(t *testing.T) {
	r := jobRules(t)
	branch := knownArgs(t, policy.TemplateRepoInOrgs, "github", "create_branch")
	branchArgs, _ := json.Marshal(branch)
	for _, tc := range []struct {
		name            string
		uses            []policy.JobRuleUse
		allowed, denied int
	}{
		{"one limit", []policy.JobRuleUse{limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"}]`)}, 1, 1},
		{"every kind", []policy.JobRuleUse{limitsUse("slack__post", postArguments,
			`[{"argument":"channel","oneOf":["C1","someone-else"]},{"argument":"to","isOwner":true,"list":true},{"argument":"priority","equals":2},{"argument":"urgent","oneOf":[true,false]}]`)}, 1, 4},
		{"with a cap", []policy.JobRuleUse{
			limitsUse("slack__post", postArguments, `[{"argument":"channel","equals":"C1"}]`),
			use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":2}`),
		}, 2, 2},
		{"with repo-in-orgs", []policy.JobRuleUse{
			use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["nebari-dev"]}`),
			limitsUse("github__create_branch", string(branchArgs), `[{"argument":"repo","equals":"tapas"},{"argument":"branch","equals":"main"}]`),
		}, 2, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			examples, err := r.Derive(ctx, tc.uses, owner)
			if err != nil {
				t.Fatal(err)
			}
			allowed, denied := 0, 0
			for _, ex := range examples {
				d := policy.EvaluateJob(ctx, r, tc.uses, jobCallOf(t, ex.Tool, ex.Calls, string(ex.Arguments)))
				if (d.Effect == policy.Deny) != ex.Denied {
					t.Errorf("%s (%s): %+v, want denied %v", ex.Title, ex.Arguments, d, ex.Denied)
				}
				if ex.Denied {
					denied++
				} else {
					allowed++
				}
			}
			if allowed != tc.allowed || denied != tc.denied {
				t.Fatalf("%d allowed, %d denied; want %d and %d: %+v", allowed, denied, tc.allowed, tc.denied, examples)
			}
		})
	}
	conflict := []policy.JobRuleUse{
		use(policy.TemplateRepoInOrgs, `{"tool":"github__create_branch","orgs":["nebari-dev"]}`),
		limitsUse("github__create_branch", string(branchArgs), `[{"argument":"owner","equals":"someone"}]`),
	}
	if _, err := r.Derive(ctx, conflict, owner); err == nil || !strings.Contains(err.Error(), "github__create_branch") {
		t.Fatalf("limits that allow no call together: %v", err)
	}
	if _, err := r.Derive(ctx, []policy.JobRuleUse{limitsUse("slack__post", postArguments, `[{"argument":"channel","isOwner":true}]`)}, "not an address"); err == nil {
		t.Fatal("derived owner examples with no plain owner email")
	}
}

// argument-limits does not stand in for a template that covers the tool:
// that template's own checks (a saved draft, a head from a fork) still
// apply, so a write tool it covers needs it.
func TestArgumentLimitsDoNotReplaceACoveringTemplate(t *testing.T) {
	args := knownArgs(t, policy.TemplateRecipientIsOwner, "google-gmail", "send_message")
	props := map[string]string{}
	for _, a := range args {
		props[a] = `{"type":"string"}`
	}
	props["to"] = `{"type":"array","items":{"type":"string"}}`
	send := typedTool("google-gmail", "gmail__send_message", "write", props)
	names, _ := json.Marshal(args)
	u := limitsUse("gmail__send_message", string(names), `[{"argument":"to","isOwner":true,"list":true}]`)
	if _, err := jobRules(t).Describe(ctx, []policy.JobRuleUse{u}, []policy.UsedTool{send}); err == nil || !strings.Contains(err.Error(), policy.TemplateRecipientIsOwner) {
		t.Fatalf("argument-limits alone on a covered write tool: %v", err)
	}
	both := []policy.JobRuleUse{use(policy.TemplateRecipientIsOwner, `{"tool":"gmail__send_message"}`), u}
	if _, err := jobRules(t).Describe(ctx, both, []policy.UsedTool{send}); err != nil {
		t.Fatal(err)
	}
	if d := checkJob(t, both, jobCallOf(t, "gmail__send_message", 0, `{"to":["alice@example.com"],"draftId":"d-1"}`)); d.Effect != policy.Deny {
		t.Fatalf("a saved draft under both: %+v", d)
	}
}
