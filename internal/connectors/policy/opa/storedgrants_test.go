package opa_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

var updateStoredGrants = flag.Bool("update-stored-grants", false, "rewrite testdata/stored_grants.golden.json from the code as it is")

// storedGrant is a grant's rule uses as a job or published workflow stored
// them, with the tools on its call list.
type storedGrant struct {
	Name  string              `json:"name"`
	Uses  []policy.JobRuleUse `json:"uses"`
	Tools []policy.UsedTool   `json:"tools"`
}

// storedOutcome is what the job rules make of one grant: its words, its
// examples, and each call's decision as "<effect> <r> <t>", r and t the
// indexes of the decision's reason and of its rules' titles in
// storedGolden.Reasons, comma-separated. The calls are
// storedCalls', in order, so they are not stored.
type storedOutcome struct {
	Grant     string           `json:"grant"`
	Words     []policy.Rule    `json:"words,omitempty"`
	DescErr   string           `json:"describeError,omitempty"`
	Examples  []policy.Example `json:"examples,omitempty"`
	DeriveErr string           `json:"deriveError,omitempty"`
	Decisions string           `json:"decisions"`
}

type storedGolden struct {
	Reasons []string        `json:"reasons"`
	Grants  []storedOutcome `json:"grants"`
}

// storedGrants is grants of the three built-in templates as they were
// approved before the general argument limits came, on every tool each
// covers.
func storedGrants(t *testing.T) []storedGrant {
	var out []storedGrant
	for _, tpl := range policy.JobTemplates() {
		for _, c := range tpl.Covers {
			slug := map[string]string{"google-gmail": "gmail", "github": "github"}[c.Catalog]
			full := slug + "__" + c.Tool
			tool := usedTool(c.Catalog, full, "write", c.Arguments...)
			params := fmt.Sprintf(`{"tool":%q}`, full)
			if tpl.ID == policy.TemplateRepoInOrgs {
				params = fmt.Sprintf(`{"tool":%q,"orgs":["nebari-dev","Example-Org"]}`, full)
			}
			out = append(out,
				storedGrant{Name: tpl.ID + " " + full, Uses: []policy.JobRuleUse{use(tpl.ID, params)}, Tools: []policy.UsedTool{tool}},
				storedGrant{Name: tpl.ID + " and a cap " + full, Uses: []policy.JobRuleUse{
					use(tpl.ID, params), use(policy.TemplateMaxCallsPerRun, fmt.Sprintf(`{"tool":%q,"n":2}`, full)),
				}, Tools: []policy.UsedTool{tool}})
		}
	}
	slack := policy.UsedTool{Catalog: "slack", Tool: "slack__post", Mode: "write", Schema: json.RawMessage(`{"type":"object"}`)}
	out = append(out,
		storedGrant{Name: "a cap of 1", Uses: []policy.JobRuleUse{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":1}`)}, Tools: []policy.UsedTool{slack}},
		storedGrant{Name: "a cap of 3", Uses: []policy.JobRuleUse{use(policy.TemplateMaxCallsPerRun, `{"tool":"slack__post","n":3}`)}, Tools: []policy.UsedTool{slack}},
	)
	return out
}

// storedCalls is calls to try under a grant on tool: the ones its
// template's tests know, and mixes of them.
func storedCalls(tool string) []string {
	addrs := []string{
		`["alice@example.com"]`, `["ALICE@Example.com"]`, `["Alice <alice@example.com>"]`, `["bob@example.com"]`,
		`["alice@example.com, bob@example.com"]`, `["alice@example.com\n"]`, `["\"Alice\" <alice@example.com>"]`,
		`["alice@exаmple.com"]`, `["evil@x.org <alice@example.com>"]`, `[]`, `"alice@example.com"`, `null`, `[1]`,
		`["alice@example.com","alice@example.com"]`, `[" alice@example.com"]`,
	}
	owners := []string{`"nebari-dev"`, `"NEBARI-DEV"`, `"example-org"`, `"someone"`, `"nebari-dev-evil"`, `"nebari-dеv"`, `""`, `null`, `["nebari-dev"]`, `"nebari-dev/x"`}
	repos := []string{`"tapas"`, `"../x"`, `"."`, `"a b"`, `""`, `null`, `["tapas"]`}
	var out []string
	out = append(out, `{}`, `null`, `[]`, `"x"`, `{"unknown":1}`)
	if strings.HasPrefix(tool, "gmail__") {
		for _, to := range addrs {
			out = append(out, fmt.Sprintf(`{"to":%s}`, to), fmt.Sprintf(`{"to":%s,"cc":%s}`, to, to),
				fmt.Sprintf(`{"to":["alice@example.com"],"cc":["alice@example.com"],"bcc":%s}`, to))
		}
		for _, extra := range []string{
			`"subject":"hi"`, `"subject":"hi\r\nBcc: x@y.z"`, `"subject":["hi"]`, `"subject":null`, `"draftId":"d-1"`,
			`"replyAll":true`, `"replyAll":false`, `"replyAll":"false"`, `"messageId":"m-1"`, `"replyTo":["bob@example.com"]`,
			`"body":"hello"`, `"attachments":[]`,
		} {
			out = append(out, fmt.Sprintf(`{"to":["alice@example.com"],"cc":["alice@example.com"],%s}`, extra),
				fmt.Sprintf(`{"to":["bob@example.com"],%s}`, extra), fmt.Sprintf(`{%s}`, extra))
		}
	}
	if strings.HasPrefix(tool, "github__") {
		for _, o := range owners {
			for _, r := range repos {
				out = append(out, fmt.Sprintf(`{"owner":%s,"repo":%s}`, o, r))
			}
			out = append(out, fmt.Sprintf(`{"owner":%s}`, o))
		}
		for _, extra := range []string{
			`"organization":"nebari-dev"`, `"organization":"someone"`, `"head":"fix"`, `"head":"someone:fix"`, `"head":"nebari-dev:fix"`,
			`"base":"main"`, `"base":"evil:main"`, `"base":":main"`, `"base":"example-org:main"`, `"parent_owner":"someone"`,
			`"parent_owner":"nebari-dev","parent_repo":"x"`, `"parent_repo":"../x"`, `"method":"add"`, `"method":"remove"`,
			`"method":"REPRIORITIZE"`, `"method":" remove"`, `"method":null`, `"sub_issue_id":9,"method":"remove"`, `"branch":"b"`, `"org":"x"`,
		} {
			out = append(out, fmt.Sprintf(`{"owner":"nebari-dev","repo":"tapas",%s}`, extra), fmt.Sprintf(`{"owner":"someone","repo":"tapas",%s}`, extra))
		}
	}
	return out
}

// TestStoredGrantsDecideAsBefore runs grants of the three built-in
// templates, as stored before the general argument limits, through the
// code as it is: every word, example and decision must be the one recorded
// from the code before them.
func TestStoredGrantsDecideAsBefore(t *testing.T) {
	r := jobRules(t)
	var got []storedOutcome
	seen := map[string]int{}
	var golden storedGolden
	index := func(text string) int {
		n, ok := seen[text]
		if !ok {
			n = len(golden.Reasons)
			seen[text] = n
			golden.Reasons = append(golden.Reasons, text)
		}
		return n
	}
	record := func(d policy.Decision) string {
		return fmt.Sprintf("%s %d %d", d.Effect, index(d.Reason), index(strings.Join(d.Rules, " | ")))
	}
	for _, g := range storedGrants(t) {
		o := storedOutcome{Grant: g.Name}
		words, err := r.Describe(ctx, g.Uses, g.Tools)
		if err != nil {
			o.DescErr = err.Error()
		}
		o.Words = words
		for _, email := range []string{owner, "Alice@Example.com", "not an address"} {
			exs, err := r.Derive(ctx, g.Uses, email)
			if err != nil {
				o.DeriveErr += email + ": " + err.Error() + "; "
			}
			o.Examples = append(o.Examples, exs...)
		}
		guarded := g.Tools[0].Tool
		var decisions []string
		// The owner's email matters to mail only, and the count to a cap.
		emails, counts := []string{owner}, []int{0}
		if strings.HasPrefix(guarded, "gmail__") {
			emails = []string{owner, "ALICE@example.com", ""}
		}
		if g.Uses[len(g.Uses)-1].Template == policy.TemplateMaxCallsPerRun {
			counts = []int{0, 1, 2, 3}
		}
		for _, args := range storedCalls(guarded) {
			for _, email := range emails {
				for _, calls := range counts {
					decisions = append(decisions, record(decide(t, g.Uses, guarded, email, calls, false, args)))
				}
			}
		}
		for _, tool := range []string{guarded + "x", "other__tool"} {
			decisions = append(decisions, record(decide(t, g.Uses, tool, owner, 9, false, `{"to":["bob@example.com"],"owner":"someone"}`)))
		}
		decisions = append(decisions, record(decide(t, g.Uses, guarded, owner, 0, true, `{}`)))
		o.Decisions = strings.Join(decisions, ",")
		got = append(got, o)
	}
	golden.Grants = got
	raw, err := json.MarshalIndent(golden, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "stored_grants.golden.json")
	if *updateStoredGrants {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, want) {
		var wg storedGolden
		if err := json.Unmarshal(want, &wg); err != nil {
			t.Fatal(err)
		}
		if strings.Join(wg.Reasons, "\n") != strings.Join(golden.Reasons, "\n") {
			t.Fatalf("the reasons differ:\n got %q\nwant %q", golden.Reasons, wg.Reasons)
		}
		w := wg.Grants
		for i := range got {
			if i >= len(w) {
				t.Fatalf("grant %q is new", got[i].Grant)
			}
			a, _ := json.Marshal(got[i])
			b, _ := json.Marshal(w[i])
			if !bytes.Equal(a, b) {
				t.Fatalf("grant %q decides otherwise than before:\n got %s\nwant %s", got[i].Grant, a, b)
			}
		}
		t.Fatalf("%d grants, want %d", len(got), len(w))
	}
}

func decide(t *testing.T, uses []policy.JobRuleUse, tool, email string, calls int, noRun bool, args string) policy.Decision {
	t.Helper()
	slug, name, _ := strings.Cut(tool, "__")
	in := policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply,
		Who:   policy.Who{Person: "alice", Email: email},
		Where: policy.Where{Connector: slug, Tool: name, Mode: "write"},
		What:  policy.What{Arguments: json.RawMessage(args)},
		Grant: &policy.Grant{Plan: "p-1", By: "alice"},
		Job:   &policy.Job{Name: "digest", ID: "j-1"},
		Run:   &policy.Run{ID: "r-1", Trigger: "schedule", Calls: calls},
	}
	if noRun {
		in.Run = nil
	}
	return policy.EvaluateJob(ctx, jobRules(t), uses, in)
}
