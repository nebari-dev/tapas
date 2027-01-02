package opa_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
)

var updateStoredGrants = flag.Bool("update-stored-grants", false, "rewrite testdata/stored_grants.golden.jsonl from the code as it is")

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
	var labels [][]string // per grant, each decision's call in words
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
		var decisions, called []string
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
					called = append(called, fmt.Sprintf("%s %s as %q after %d calls", guarded, args, email, calls))
				}
			}
		}
		for _, tool := range []string{guarded + "x", "other__tool"} {
			decisions = append(decisions, record(decide(t, g.Uses, tool, owner, 9, false, `{"to":["bob@example.com"],"owner":"someone"}`)))
			called = append(called, tool+" (not the guarded tool)")
		}
		decisions = append(decisions, record(decide(t, g.Uses, guarded, owner, 0, true, `{}`)))
		called = append(called, guarded+" outside a run")
		o.Decisions = strings.Join(decisions, ",")
		got = append(got, o)
		labels = append(labels, called)
	}
	golden.Grants = got
	raw, err := encodeStored(golden)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "stored_grants.golden.jsonl")
	if *updateStoredGrants {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(raw, file) {
		return
	}
	want, err := decodeStored(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(want.Grants) != len(got) {
		t.Fatalf("%d grants, want %d", len(got), len(want.Grants))
	}
	diffs := 0
	differ := func(format string, args ...any) {
		t.Errorf(format, args...)
		if diffs++; diffs == 20 {
			t.Fatal("more differences not shown")
		}
	}
	for i, g := range got {
		w := want.Grants[i]
		if g.Grant != w.Grant {
			t.Fatalf("grant %d is %q, want %q", i+1, g.Grant, w.Grant)
		}
		for _, f := range []struct {
			field     string
			got, want any
		}{{"words", g.Words, w.Words}, {"describe error", g.DescErr, w.DescErr}, {"examples", g.Examples, w.Examples}, {"derive error", g.DeriveErr, w.DeriveErr}} {
			a, _ := json.Marshal(f.got)
			b, _ := json.Marshal(f.want)
			if !bytes.Equal(a, b) {
				differ("grant %q, %s:\n got %s\nwant %s", g.Grant, f.field, a, b)
			}
		}
		gd, wd := strings.Split(g.Decisions, ","), strings.Split(w.Decisions, ",")
		if len(gd) != len(wd) {
			differ("grant %q: %d decisions, want %d", g.Grant, len(gd), len(wd))
			continue
		}
		for j := range gd {
			if a, b := spell(gd[j], golden.Reasons), spell(wd[j], want.Reasons); a != b {
				differ("grant %q, call %s:\n got %s\nwant %s", g.Grant, labels[i][j], a, b)
			}
		}
	}
	if !t.Failed() {
		t.Fatalf("%s says the same as the code but in another form: rewrite it with -update-stored-grants", path)
	}
}

// encodeStored is g as the golden file holds it: the reasons on the first
// line, then one line per grant.
func encodeStored(g storedGolden) ([]byte, error) {
	var b bytes.Buffer
	reasons, err := json.Marshal(storedGolden{Reasons: g.Reasons})
	if err != nil {
		return nil, err
	}
	b.Write(append(reasons, '\n'))
	for _, o := range g.Grants {
		line, err := json.Marshal(o)
		if err != nil {
			return nil, err
		}
		b.Write(append(line, '\n'))
	}
	return b.Bytes(), nil
}

func decodeStored(file []byte) (storedGolden, error) {
	var g storedGolden
	lines := strings.Split(strings.TrimSuffix(string(file), "\n"), "\n")
	if err := json.Unmarshal([]byte(lines[0]), &g); err != nil {
		return g, err
	}
	for i, l := range lines[1:] {
		var o storedOutcome
		if err := json.Unmarshal([]byte(l), &o); err != nil {
			return g, fmt.Errorf("line %d: %w", i+2, err)
		}
		g.Grants = append(g.Grants, o)
	}
	return g, nil
}

// spell is a recorded decision, "<effect> <r> <t>", in words from reasons.
func spell(decision string, reasons []string) string {
	var effect string
	var r, t int
	if _, err := fmt.Sscanf(decision, "%s %d %d", &effect, &r, &t); err != nil || r >= len(reasons) || t >= len(reasons) {
		return "unreadable " + strconv.Quote(decision)
	}
	return fmt.Sprintf("%s: %q by %q", effect, reasons[r], reasons[t])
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

// A stored end date is a rule use no template has: a version that reads it
// as a rule, as the one before end dates does, refuses every call, those of
// a job with no other rule included.
func TestAStoredEndDateIsRefusedAsAnUnknownRule(t *testing.T) {
	end := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
	stored, err := json.Marshal(model.JobConnectors{Until: &end})
	if err != nil {
		t.Fatal(err)
	}
	var previous struct {
		Rules []policy.JobRuleUse `json:"rules"`
	}
	if err := json.Unmarshal(stored, &previous); err != nil {
		t.Fatal(err)
	}
	if d := decide(t, previous.Rules, "slack__read", owner, 0, false, `{}`); d.Effect != policy.Deny {
		t.Errorf("decided %+v under %s, want a refusal", d, stored)
	}
	if _, err := jobRules(t).CheckJob(ctx, previous.Rules, policy.Input{}); err == nil || !strings.Contains(err.Error(), "no job rule template") {
		t.Errorf("the rule check says %v, want an unknown template", err)
	}
}
