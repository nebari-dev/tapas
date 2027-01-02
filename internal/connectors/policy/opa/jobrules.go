package opa

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/open-policy-agent/opa/v1/resolver"
	"github.com/open-policy-agent/opa/v1/util"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// The job rule templates (Q54, Q62): Rego that Tapas wrote, one package
// tapas.job.<id with underscores> per template, each a partial set deny
// with a METADATA title and description, like the org rules. A template
// reads input and its use's parameters as data.params, and nothing else:
// no other data (so never the org rules), no import, no require_approval
// (nobody is there to approve a job's call). They are compiled once, strict,
// against the org rules' input schema and with the same built-ins removed.
//
//go:embed jobtemplates
var jobTemplateFS embed.FS

// embeddedTemplates is the embedded templates by file name, test files
// left out.
func embeddedTemplates() (map[string]string, error) {
	entries, err := fs.ReadDir(jobTemplateFS, "jobtemplates")
	if err != nil {
		return nil, fmt.Errorf("read the job templates: %w", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".rego") || strings.HasSuffix(name, "_test.rego") {
			continue
		}
		src, err := jobTemplateFS.ReadFile(path.Join("jobtemplates", name))
		if err != nil {
			return nil, fmt.Errorf("read the job template %s: %w", name, err)
		}
		out[name] = string(src)
	}
	return out, nil
}

// JobConfig sets up JobRules.
type JobConfig struct {
	Timeout time.Duration // 0 is DefaultTimeout
}

// JobRules is a policy.JobChecker over the built-in templates.
type JobRules struct {
	timeout time.Duration
	byID    map[string]*jobTemplate
}

// jobTemplate is one template and its prepared query.
type jobTemplate struct {
	def   policy.JobTemplate
	pkg   string // tapas.job.<id with underscores>
	query rego.PreparedEvalQuery
}

var _ policy.JobChecker = (*JobRules)(nil)

// NewJobRules compiles the embedded templates once.
func NewJobRules(c JobConfig) (*JobRules, error) {
	files, err := embeddedTemplates()
	if err != nil {
		return nil, err
	}
	return newJobRules(c, files)
}

func newJobRules(c JobConfig, files map[string]string) (*JobRules, error) {
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	byPkg := map[string]policy.JobTemplate{}
	for _, t := range policy.JobTemplates() {
		byPkg[templatePackage(t.ID)] = t
	}
	modules := map[string]*ast.Module{}
	found := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		m, err := ast.ParseModuleWithOpts(name, files[name], ast.ParserOptions{ProcessAnnotation: true, RegoVersion: ast.RegoV1})
		if err != nil {
			return nil, fmt.Errorf("job template %s: %w", name, err)
		}
		pkg, err := checkJobModule(name, m, byPkg)
		if err != nil {
			return nil, err
		}
		found[pkg] = true
		modules[name] = m
	}
	for pkg, t := range byPkg {
		if !found[pkg] {
			return nil, fmt.Errorf("no Rego for the job template %s (package %s)", t.ID, pkg)
		}
	}
	comp := ast.NewCompiler().WithCapabilities(capabilities()).WithStrict(true).WithSchemas(schemas())
	if comp.Compile(modules); comp.Failed() {
		return nil, fmt.Errorf("compile the job templates: %w", comp.Errors)
	}
	r := &JobRules{timeout: c.Timeout, byID: map[string]*jobTemplate{}}
	for pkg, t := range byPkg {
		q, err := rego.New(
			rego.Query("out := data."+pkg+".deny"), rego.Compiler(comp), rego.Capabilities(capabilities()),
			rego.StrictBuiltinErrors(true), rego.SetRegoVersion(ast.RegoV1),
		).PrepareForEval(context.Background())
		if err != nil {
			return nil, fmt.Errorf("prepare the job template %s: %w", t.ID, err)
		}
		r.byID[t.ID] = &jobTemplate{def: t, pkg: pkg, query: q}
	}
	return r, nil
}

// templatePackage is the package of the template id.
func templatePackage(id string) string {
	return "tapas.job." + strings.ReplaceAll(id, "-", "_")
}

// checkJobModule refuses a module that is not one template's package, that
// imports anything, that asks for approval, whose deny is not a described
// partial set, or that reads data other than data.params. It answers the
// module's package.
func checkJobModule(name string, m *ast.Module, known map[string]policy.JobTemplate) (string, error) {
	pkg := strings.TrimPrefix(m.Package.Path.String(), "data.")
	if _, ok := known[pkg]; !ok || len(m.Package.Path) != 4 {
		return "", fmt.Errorf("%s: package %s is not tapas.job.<template>", name, pkg)
	}
	if len(m.Imports) > 0 {
		return "", fmt.Errorf("%s:%d: a job template may not import anything (import %v)", name, m.Imports[0].Location.Row, m.Imports[0].Path)
	}
	for _, r := range m.Rules {
		at := fmt.Sprintf("%s:%d", name, r.Location.Row)
		switch effect, ok := effectIn(r.Head.Ref()); {
		case ok && effect == ruleApproval:
			return "", fmt.Errorf("%s: a job template may not have require_approval: nobody is there to approve a job's call", at)
		case ok && (len(r.Head.Ref()) != 1 || r.Head.RuleKind() != ast.MultiValue || r.Default || !described(r)):
			return "", fmt.Errorf("%s: deny must be a partial set named deny with a METADATA title and description", at)
		}
		if err := readsOnlyParams(r); err != nil {
			return "", fmt.Errorf("%s: %w", at, err)
		}
	}
	return pkg, nil
}

// readsOnlyParams refuses a rule that names data other than through a
// reference starting data.params: every data in it must be the head of
// such a reference.
func readsOnlyParams(r *ast.Rule) error {
	var bad error
	heads, allowed := 0, 0
	params := ast.StringTerm("params")
	ast.NewGenericVisitor(func(x any) bool {
		switch v := x.(type) {
		case ast.Ref:
			if v[0].Equal(ast.DefaultRootDocument) {
				if len(v) >= 2 && v[1].Equal(params) {
					allowed++
				} else if bad == nil {
					bad = fmt.Errorf("a job template reads only input and data.params, not %v", v)
				}
			}
		case ast.Var:
			if v.Equal(ast.DefaultRootDocument.Value) {
				heads++
			}
		}
		return false
	}).Walk(r)
	switch {
	case bad != nil:
		return bad
	case heads != allowed:
		return errors.New("a job template reads only input and data.params, not all of data")
	}
	return nil
}

// useParams is a use's parameters, checked.
type useParams struct {
	tool       string // <slug>__<tool>
	slug, name string
	orgs       []string
	n          int
	arguments  []string   // argument-limits: every argument the tool took
	limits     []argLimit // argument-limits
}

var loginPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

// parse is the i-th use's template and its checked parameters; the error
// names what is wrong.
func (r *JobRules) parse(i int, u policy.JobRuleUse) (*jobTemplate, useParams, error) {
	t, ok := r.byID[u.Template]
	if !ok {
		return nil, useParams{}, fmt.Errorf("rule %d: no job rule template %q", i+1, u.Template)
	}
	at := fmt.Sprintf("rule %d (%s)", i+1, u.Template)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(u.Params, &raw); err != nil || raw == nil {
		return nil, useParams{}, fmt.Errorf("%s: params must be a JSON object", at)
	}
	names := map[string]bool{}
	for _, p := range t.def.Params {
		names[p.Name] = true
		if _, ok := raw[p.Name]; !ok {
			return nil, useParams{}, fmt.Errorf("%s: parameter %s is missing", at, p.Name)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if !names[k] {
			return nil, useParams{}, fmt.Errorf("%s: the template has no parameter %s", at, k)
		}
	}
	var p useParams
	var cut bool
	if json.Unmarshal(raw["tool"], &p.tool) != nil {
		return nil, useParams{}, fmt.Errorf("%s: parameter tool must be a string", at)
	}
	if p.slug, p.name, cut = strings.Cut(p.tool, "__"); !cut || p.slug == "" || p.name == "" {
		return nil, useParams{}, fmt.Errorf("%s: parameter tool %q must be a tool's full call name, <slug>__<tool>", at, p.tool)
	}
	if v, ok := raw["orgs"]; ok {
		if json.Unmarshal(v, &p.orgs) != nil || len(p.orgs) == 0 {
			return nil, useParams{}, fmt.Errorf("%s: parameter orgs must be a list of at least one GitHub login", at)
		}
		for _, o := range p.orgs {
			if !loginPattern.MatchString(o) {
				return nil, useParams{}, fmt.Errorf("%s: parameter orgs: %q is not a GitHub login", at, o)
			}
		}
	}
	if v, ok := raw["n"]; ok {
		n, err := strconv.Atoi(string(bytes.TrimSpace(v)))
		switch {
		case err != nil:
			return nil, useParams{}, fmt.Errorf("%s: parameter n must be a whole number", at)
		case n < 1:
			return nil, useParams{}, fmt.Errorf("%s: parameter n must be at least 1", at)
		}
		p.n = n
	}
	if t.def.ID == policy.TemplateArgumentLimits {
		var err error
		if p.arguments, p.limits, err = parseLimits(u.Params, raw); err != nil {
			return nil, useParams{}, fmt.Errorf("%s: %w", at, err)
		}
	}
	return t, p, nil
}

// Describe checks uses against the tools on the job's call list and words
// each as a rule, one per use in order.
func (r *JobRules) Describe(_ context.Context, uses []policy.JobRuleUse, tools []policy.UsedTool) ([]policy.Rule, error) {
	out := make([]policy.Rule, 0, len(uses))
	guarded := map[[2]string]bool{}
	named := map[string][]string{} // the templates used on each tool
	for i, u := range uses {
		t, p, err := r.parse(i, u)
		if err != nil {
			return nil, err
		}
		at := fmt.Sprintf("rule %d (%s)", i+1, u.Template)
		// Two uses of one template on one tool would derive examples each
		// other refuses, so the page would not show what is evaluated.
		key := [2]string{t.def.ID, p.tool}
		if guarded[key] {
			return nil, fmt.Errorf("%s: the job already has a %s rule on %s; use it once per tool", at, t.def.ID, p.tool)
		}
		guarded[key] = true
		k := slices.IndexFunc(tools, func(ut policy.UsedTool) bool { return ut.Tool == p.tool })
		if k < 0 {
			return nil, fmt.Errorf("%s: %s is not on the job's call list", at, p.tool)
		}
		knows := knowsTool(t.def, tools[k])
		if t.def.ID == policy.TemplateArgumentLimits {
			knows = knowsLimits(p, tools[k])
		}
		if err := knows; err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		named[p.tool] = append(named[p.tool], t.def.ID)
		title, desc := jobWords(t.def.ID, p)
		if t.def.ID == policy.TemplateArgumentLimits {
			title, desc = limitWords(p, tools[k].Destinations)
		}
		out = append(out, policy.Rule{
			ID: fmt.Sprintf("job-rule-%d", i+1), Package: t.pkg, Effect: policy.Deny,
			Title: title, Description: desc, File: strings.TrimPrefix(t.pkg, "tapas.job.") + ".rego",
			Connectors: []string{p.slug}, Tools: []string{p.name},
		})
	}
	for _, ut := range tools {
		if err := ruledWrite(ut, named[ut.Tool]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ruledWrite says why a write tool on the call list lacks the rule it
// needs (Q64, Q70): it has no use at all, or an argument-checking template
// covers it and no use of that template names it. used is the templates
// used on it.
func ruledWrite(ut policy.UsedTool, used []string) error {
	if ut.Mode != "write" {
		return nil
	}
	if len(used) == 0 {
		return fmt.Errorf("%s is a write tool with no rule: give it one", ut.Tool)
	}
	_, name, _ := strings.Cut(ut.Tool, "__")
	for _, def := range policy.JobTemplates() {
		covers := slices.ContainsFunc(def.Covers, func(c policy.TemplateTool) bool { return c.Catalog == ut.Catalog && c.Tool == name })
		if covers && !slices.Contains(used, def.ID) {
			return fmt.Errorf("%s is a write tool that %s covers, so it needs a %s rule, not only a call cap", ut.Tool, def.ID, def.ID)
		}
	}
	return nil
}

// knowsTool says why def cannot guard ut: it does not cover the tool, or
// the tool lists a property def does not know. A template that reads no
// argument covers every tool.
func knowsTool(def policy.JobTemplate, ut policy.UsedTool) error {
	if len(def.Covers) == 0 {
		return nil
	}
	_, name, _ := strings.Cut(ut.Tool, "__")
	k := slices.IndexFunc(def.Covers, func(c policy.TemplateTool) bool { return c.Catalog == ut.Catalog && c.Tool == name })
	if k < 0 {
		return fmt.Errorf("the template does not cover %s", ut.Tool)
	}
	if len(bytes.TrimSpace(ut.Schema)) == 0 {
		return fmt.Errorf("%s has no listed input schema to compare with what the template knows", ut.Tool)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(ut.Schema, &schema); err != nil {
		return fmt.Errorf("%s: read its listed input schema: %w", ut.Tool, err)
	}
	for _, prop := range slices.Sorted(maps.Keys(schema.Properties)) {
		if !slices.Contains(def.Covers[k].Arguments, prop) {
			return fmt.Errorf("%s takes %s, which the template does not know", ut.Tool, prop)
		}
	}
	return nil
}

const knownOnly = " The call may pass only the arguments the platform knows the tool takes."

// jobWords is a use's title and description, in Tapas's words, built from its
// parameters alone.
func jobWords(id string, p useParams) (string, string) {
	switch id {
	case policy.TemplateRecipientIsOwner:
		desc := fmt.Sprintf("Every address in to, cc and bcc of %s must be the job owner's email address.", p.tool)
		switch p.name {
		case "send_message":
			desc += " A saved draft (draftId) may not be sent."
		case "reply":
			desc += " The reply must name its recipients in to and cc, and may not reply to all."
		case "forward":
			desc += " The forward must name its recipients in to."
		}
		return fmt.Sprintf("Mail from %s goes only to the job's owner", p.tool), desc + knownOnly
	case policy.TemplateRepoInOrgs:
		orgs := orList(p.orgs)
		desc := fmt.Sprintf("Every repository and owner %s names must be in %s, compared without case.", p.tool, orgs)
		switch p.name {
		case "create_pull_request", "list_pull_requests":
			desc += " A head of the form owner:branch must name one of them."
		case "fork_repository":
			desc += " A fork must name one of them as its organization."
		case "issue_write":
			desc += " A parent issue's owner must be one of them."
		}
		return fmt.Sprintf("%s only in %s", p.tool, orgs), desc + knownOnly
	case policy.TemplateArgumentLimits:
		return limitWords(p, nil)
	}
	calls, times := "calls", fmt.Sprintf("%d times", p.n)
	if p.n == 1 {
		calls, times = "call", "once"
	}
	return fmt.Sprintf("At most %d %s of %s per run", p.n, calls, nameText(p.tool)),
		fmt.Sprintf("Each run of the job may call %s at most %s, over all its attempts; later calls are refused. The call's arguments are not checked.", nameText(p.tool), times)
}

// orList is "a", "a or b", "a, b or c".
func orList(xs []string) string { return listed(xs, "or") }

// andList is "a, b and c".
func andList(xs []string) string { return listed(xs, "and") }

// listed joins xs with commas and conj before the last; "" for none.
func listed(xs []string, conj string) string {
	if len(xs) <= 1 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " " + conj + " " + xs[len(xs)-1]
}

var plainAddress = regexp.MustCompile(`^[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

// Derive is one allowed and one denied example per use, and for
// recipient-is-owner one denied example per recipient field (Q31), for a
// job whose owner's verified email is ownerEmail. A cap's examples carry
// the arguments of an argument-checking use of the same tool, when there
// is one, so all of a job's uses together decide each example as labelled.
// On a tool with argument-limits, every example starts from one call all
// the tool's argument-checking uses allow (merged); limits that together
// allow no call are refused, naming the tool. A grant without
// argument-limits gets exactly the examples it got before they came.
func (r *JobRules) Derive(ctx context.Context, uses []policy.JobRuleUse, ownerEmail string) ([]policy.Example, error) {
	parsed := make([]useParams, len(uses))
	ids := make([]string, len(uses))
	limited := map[string]bool{} // the tools an argument-limits use guards
	for i, u := range uses {
		t, p, err := r.parse(i, u)
		if err != nil {
			return nil, err
		}
		owned := t.def.ID == policy.TemplateArgumentLimits && slices.ContainsFunc(p.limits, func(l argLimit) bool { return l.kind == limitIsOwner })
		if (t.def.ID == policy.TemplateRecipientIsOwner || owned) && !plainAddress.MatchString(ownerEmail) {
			return nil, fmt.Errorf("rule %d (%s): the job's owner has no verified email address the rule can check", i+1, u.Template)
		}
		parsed[i], ids[i] = p, t.def.ID
		if t.def.ID == policy.TemplateArgumentLimits {
			limited[p.tool] = true
		}
	}
	merged := mergedArguments(parsed, ids, limited, ownerEmail)
	var out []policy.Example
	for i, p := range parsed {
		switch ids[i] {
		case policy.TemplateRecipientIsOwner, policy.TemplateRepoInOrgs:
			allowed := allowedArguments(ids[i], p, ownerEmail)
			if limited[p.tool] {
				allowed = merged[p.tool]
			}
			out = append(out, argumentExamples(ids[i], p, allowed, ownerEmail)...)
		case policy.TemplateArgumentLimits:
			out = append(out, limitExamples(p, merged[p.tool], ownerEmail)...)
		default:
			args := map[string]any{}
			for j, q := range parsed {
				if q.tool == p.tool && ids[j] != policy.TemplateMaxCallsPerRun {
					args = allowedArguments(ids[j], q, ownerEmail)
					break
				}
			}
			if limited[p.tool] {
				args = merged[p.tool]
			}
			out = append(out,
				example(fmt.Sprintf("Call %d of %s in one run", p.n, nameText(p.tool)), p.tool, args, false, p.n-1),
				example(fmt.Sprintf("Call %d of %s in one run", p.n+1, nameText(p.tool)), p.tool, args, true, p.n))
		}
	}
	if len(limited) > 0 {
		if err := r.allowSome(ctx, uses, out, ownerEmail); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// mergedArguments is, for each tool in limited, a call every
// argument-checking use on it allows when they can agree: the first other
// such use's allowed call, with each limited argument set to a value its
// limit allows.
func mergedArguments(parsed []useParams, ids []string, limited map[string]bool, owner string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for i, p := range parsed {
		if !limited[p.tool] || out[p.tool] != nil {
			continue
		}
		if ids[i] == policy.TemplateRecipientIsOwner || ids[i] == policy.TemplateRepoInOrgs {
			out[p.tool] = allowedArguments(ids[i], p, owner)
		}
	}
	for i, p := range parsed {
		if ids[i] != policy.TemplateArgumentLimits {
			continue
		}
		if out[p.tool] == nil {
			out[p.tool] = map[string]any{}
		}
		for _, l := range p.limits {
			out[p.tool][l.argument] = l.allowedValue(owner)
		}
	}
	return out
}

// allowSome refuses uses under which an allowed example is denied: their
// limits allow no call of its tool together.
func (r *JobRules) allowSome(ctx context.Context, uses []policy.JobRuleUse, examples []policy.Example, owner string) error {
	for _, ex := range examples {
		if ex.Denied {
			continue
		}
		slug, name, _ := strings.Cut(ex.Tool, "__")
		d, err := r.CheckJob(ctx, uses, policy.Input{
			Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply,
			Who:   policy.Who{Email: owner},
			Where: policy.Where{Connector: slug, Tool: name, Mode: "write"},
			What:  policy.What{Arguments: ex.Arguments},
			Run:   &policy.Run{Trigger: "manual", Calls: ex.Calls},
		})
		if err != nil {
			return err
		}
		if d.Effect != policy.Allow {
			return fmt.Errorf("the rules on %s allow no call together: %s", ex.Tool, strings.TrimRight(d.Reason, "."))
		}
	}
	return nil
}

func example(title, tool string, args map[string]any, denied bool, calls int) policy.Example {
	raw, _ := json.Marshal(args) // strings, whole numbers, booleans and lists of them only
	return policy.Example{Title: title, Tool: tool, Arguments: raw, Denied: denied, Calls: calls}
}

// argumentExamples is an argument-checking use's examples: the allowed
// call, then the denied ones, each allowed with one field changed.
func argumentExamples(id string, p useParams, allowed map[string]any, owner string) []policy.Example {
	if id == policy.TemplateRecipientIsOwner {
		other := "someone.else@example.com"
		if strings.EqualFold(owner, other) {
			other = "another.person@example.com"
		}
		out := []policy.Example{example("Mail to the job's owner", p.tool, allowed, false, 0)}
		for _, field := range []string{"to", "cc", "bcc"} {
			args := maps.Clone(allowed)
			args[field] = []string{other}
			out = append(out, example("Mail with someone else in "+field, p.tool, args, true, 0))
		}
		return out
	}
	// The outsider is a login not in orgs, whatever orgs holds.
	outsider := "someone-else"
	for n := 2; slices.ContainsFunc(p.orgs, func(o string) bool { return strings.EqualFold(o, outsider) }); n++ {
		outsider = fmt.Sprintf("someone-else-%d", n)
	}
	denied := maps.Clone(allowed)
	denied["owner"] = outsider
	return []policy.Example{
		example(fmt.Sprintf("A call on %s/example-repo", p.orgs[0]), p.tool, allowed, false, 0),
		example(fmt.Sprintf("A call on %s/example-repo", outsider), p.tool, denied, true, 0),
	}
}

// allowedArguments is a call of p.tool that the use of template id lets
// through: mail to the owner, or a repository in the first org.
func allowedArguments(id string, p useParams, owner string) map[string]any {
	if id == policy.TemplateRepoInOrgs {
		args := map[string]any{"owner": p.orgs[0], "repo": "example-repo"}
		switch p.name {
		case "fork_repository":
			args["organization"] = p.orgs[0]
		case "sub_issue_write":
			args["method"] = "remove" // the only methods allowed are remove and reprioritize (Q78)
		}
		return args
	}
	to := []string{owner}
	switch p.name {
	case "reply":
		return map[string]any{"messageId": "example-message", "to": to, "cc": to, "body": "An example reply."}
	case "forward":
		return map[string]any{"messageId": "example-message", "to": to}
	case "update_draft":
		return map[string]any{"draftId": "example-draft", "to": to, "subject": "An example"}
	}
	return map[string]any{"to": to, "subject": "An example", "body": "An example message."}
}

var paramsRef = ast.MustParseRef("data.params")

// paramsResolver answers data.params with one use's parameters, so they
// reach the Rego as data for one evaluation, never as Rego text.
type paramsResolver struct{ v ast.Value }

func (p paramsResolver) Eval(context.Context, resolver.Input) (resolver.Result, error) {
	return resolver.Result{Value: p.v}, nil
}

// CheckJob decides in by every use, in at most the timeout: any deny
// denies, naming the uses that denied by their titles and giving the
// templates' reasons; else the call is allowed. A use it cannot read, an
// evaluation error or timeout, or an answer of another shape is an error.
func (r *JobRules) CheckJob(ctx context.Context, uses []policy.JobRuleUse, in policy.Input) (policy.Decision, error) {
	if r == nil {
		return policy.Decision{}, errors.New("no job rules are compiled")
	}
	doc, err := inputValue(in)
	if err != nil {
		return policy.Decision{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var fired []rule
	var titles []string
	for i, u := range uses {
		t, p, err := r.parse(i, u)
		if err != nil {
			return policy.Decision{}, err
		}
		var params any
		if err := util.UnmarshalJSON(u.Params, &params); err != nil {
			return policy.Decision{}, fmt.Errorf("rule %d (%s): decode params: %w", i+1, u.Template, err)
		}
		pv, err := ast.InterfaceToValue(params)
		if err != nil {
			return policy.Decision{}, fmt.Errorf("rule %d (%s): params: %w", i+1, u.Template, err)
		}
		if err := ctx.Err(); err != nil {
			return policy.Decision{}, fmt.Errorf("evaluate the job rules: %w", err)
		}
		rs, err := t.query.Eval(ctx, rego.EvalParsedInput(doc), rego.EvalResolver(paramsRef, paramsResolver{pv}))
		if err != nil {
			return policy.Decision{}, fmt.Errorf("evaluate rule %d (%s): %w", i+1, u.Template, &evalError{err})
		}
		denied, err := denials(rs, t.pkg)
		if err != nil {
			return policy.Decision{}, fmt.Errorf("rule %d (%s): %w", i+1, u.Template, err)
		}
		if len(denied) > 0 {
			fired = append(fired, denied...)
			title, _ := jobWords(t.def.ID, p)
			titles = append(titles, title)
		}
	}
	if len(fired) == 0 {
		return policy.Decision{Effect: policy.Allow}, nil
	}
	slices.SortFunc(fired, func(a, b rule) int { return strings.Compare(a.description, b.description) })
	fired = slices.CompactFunc(fired, func(a, b rule) bool { return a.description == b.description })
	slices.Sort(titles)
	return policy.Decision{Effect: policy.Deny, Reason: reasonOf(fired), Rules: slices.Compact(titles)}, nil
}

// evalError is an evaluation failure: its text is evalFailure's, which
// never quotes a value the Rego read, and it unwraps to OPA's error.
type evalError struct{ err error }

func (e *evalError) Error() string { return evalFailure(e.err) }
func (e *evalError) Unwrap() error { return e.err }

// denials reads a template query's one answer: its deny set.
func denials(rs rego.ResultSet, pkg string) ([]rule, error) {
	if len(rs) != 1 {
		return nil, fmt.Errorf("%d answers, want 1", len(rs))
	}
	out, ok := rs[0].Bindings["out"]
	if !ok {
		return nil, errors.New("no answer")
	}
	return rulesOf(pkg, out)
}
