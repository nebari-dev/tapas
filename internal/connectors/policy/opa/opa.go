// Package opa checks connector calls against an organisation's rules,
// written in Rego and evaluated by Open Policy Agent embedded in the
// gateway. The rules are the .rego files of one directory (a ConfigMap
// mount in a cluster), read again when they change, so they can change
// without a release.
//
// The contract with the rules:
//
//   - Rules live in packages tapas.rules.<name> (from git) or
//     tapas.admin.<name> (kept for rules edited in Tapas later); shared
//     helpers in tapas.lib or below it. Any other package is refused.
//   - A rule set is the partial sets deny and require_approval of those
//     packages. Each carries a METADATA title and description; each
//     element is an object with a non-empty string title and description,
//     usually rego.metadata.rule().
//   - Any deny denies, with the descriptions as the reason; else any
//     require_approval asks for approval; else the call is allowed.
//
// It fails closed: no rules, rules that do not load, an evaluation error or
// timeout, or an answer of any other shape is an error, which the policy
// package turns into a deny. A reload that fails keeps the rules that last
// loaded. Each decision is made by one rule set and names its revision.
package opa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/open-policy-agent/opa/v1/topdown"
	"github.com/open-policy-agent/opa/v1/util"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// DefaultTimeout bounds one evaluation.
const DefaultTimeout = 2 * time.Second

// Config sets up an Engine.
type Config struct {
	// Dir holds the rules: its .rego files, not in subdirectories, except
	// those ending in _test.rego.
	Dir string
	// Timeout bounds one evaluation; 0 is DefaultTimeout.
	Timeout time.Duration
}

// Engine is a policy.Checker over the rules in a directory.
type Engine struct {
	dir     string
	timeout time.Duration
	// reload serialises Reload and guards failed; cur is read without it.
	reload sync.Mutex
	cur    atomic.Pointer[ruleSet]
	// failed is the revision that last failed to load and why, so the same
	// broken files are not compiled and logged again on every read.
	failed    string
	failedErr error
}

// ruleSet is one loaded set of rules: decisions read it whole.
type ruleSet struct {
	query    rego.PreparedEvalQuery
	revision string
	files    []policy.RuleFile
	rules    []policy.Rule
	// ids is each rule's id by what a decision knows of it: its package,
	// effect and title.
	ids map[ruleKey]string
	// compiler compiled the rules, and traces is what tracing each rule
	// needs, by id.
	compiler *ast.Compiler
	traces   map[string]traceable
}

// ruleKey is a rule as a decision sees it.
type ruleKey struct{ pkg, effect, title string }

var _ policy.Describer = (*Engine)(nil)

// New is an Engine with no rules loaded: it denies until Reload or Start
// loads some.
func New(c Config) *Engine {
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	return &Engine{dir: c.Dir, timeout: c.Timeout}
}

// Revision is the loaded rule set's revision, "" when none is loaded.
func (e *Engine) Revision() string {
	if rs := e.cur.Load(); rs != nil {
		return rs.revision
	}
	return ""
}

// Start loads the rules, then, until ctx ends, reads the directory again
// every interval and loads what changed. It returns once the first load
// is done; a failed load is logged, and the rules that last loaded stay
// (none at first, so every call is denied).
func (e *Engine) Start(ctx context.Context, every time.Duration) {
	e.reloadLogged(ctx)
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.reloadLogged(ctx)
			}
		}
	}()
}

func (e *Engine) reloadLogged(ctx context.Context) {
	err := e.load(ctx)
	var again *stillBroken
	switch {
	case err == nil || errors.Is(err, errUnchanged) || errors.As(err, &again):
	case e.Revision() == "":
		slog.Error("connector policy rules not loaded; every connector call is denied until they load", "dir", e.dir, "err", err)
	default:
		slog.Error("connector policy rules not loaded; the last rules that loaded stay", "dir", e.dir, "revision", e.Revision(), "err", err)
	}
}

// errUnchanged is a reload that found the rules as they were loaded.
var errUnchanged = errors.New("rules unchanged")

// stillBroken is a reload that found the files that last failed to load,
// unchanged: the same error, already logged.
type stillBroken struct{ err error }

func (e *stillBroken) Error() string { return e.err.Error() }
func (e *stillBroken) Unwrap() error { return e.err }

// Reload reads the rules and, when they changed and load, puts them in
// place of the old ones. On an error the old ones stay. Rules unchanged
// since the last load answer nil.
func (e *Engine) Reload(ctx context.Context) error {
	err := e.load(ctx)
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}

func (e *Engine) load(ctx context.Context) error {
	e.reload.Lock()
	defer e.reload.Unlock()
	files, err := readRules(e.dir)
	if err != nil {
		return err
	}
	rev := revision(files)
	if cur := e.cur.Load(); cur != nil && cur.revision == rev {
		e.failed, e.failedErr = "", nil
		return errUnchanged
	}
	if rev == e.failed {
		return &stillBroken{e.failedErr}
	}
	q, c, rules, traces, err := compile(ctx, files)
	if err != nil {
		if ctx.Err() == nil { // the files' fault, not a load cut short
			e.failed, e.failedErr = rev, err
		}
		return err
	}
	e.failed, e.failedErr = "", nil
	rs := &ruleSet{query: q, revision: rev, rules: rules, ids: map[ruleKey]string{}, compiler: c, traces: traces}
	for _, f := range files {
		rs.files = append(rs.files, policy.RuleFile{Name: f.name, Source: string(f.src)})
	}
	for _, r := range rules {
		k := ruleKey{r.Package, string(r.Effect), r.Title}
		if _, dup := rs.ids[k]; !dup {
			rs.ids[k] = r.ID
		}
	}
	e.cur.Store(rs)
	slog.Info("connector policy rules loaded", "dir", e.dir, "revision", rev, "files", len(files))
	return nil
}

// ruleFile is one rule file's name and content.
type ruleFile struct {
	name string
	src  []byte
}

// readRules reads dir's rule files, sorted by name. A file that is
// missing, empty of rules, or unreadable is an error.
//
// A ConfigMap volume keeps each version of its files in a dot directory,
// points ..data at the current one, and links each name at the top to
// ..data. On an update ..data moves first and the top-level links follow,
// so the files are read from the directory ..data names, resolved once:
// one whole version, never old and new files mixed.
func readRules(dir string) ([]ruleFile, error) {
	if dir == "" {
		return nil, errors.New("no rules directory is configured")
	}
	if version, err := filepath.EvalSymlinks(filepath.Join(dir, "..data")); err == nil {
		dir = version
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read the rules directory: %w", err)
	}
	var out []ruleFile
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".rego") || strings.HasSuffix(name, "_test.rego") {
			continue
		}
		path := filepath.Join(dir, name)
		if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		out = append(out, ruleFile{name: name, src: src})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no .rego files in %s", dir)
	}
	return out, nil
}

// revision names a rule set by its files' names and contents.
func revision(files []ruleFile) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%d:%s%d:", len(f.name), f.name, len(f.src))
		h.Write(f.src)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Effects, as the rules name them.
const (
	ruleDeny     = "deny"
	ruleApproval = "require_approval"
)

// query collects every deny and require_approval of the rules' packages
// whole, so a value of the wrong shape is seen, not skipped.
const query = `out := [[ns, pkg, name, value] |
	some ns in ["rules", "admin"]
	some name in ["deny", "require_approval"]
	value := data.tapas[ns][pkg][name]
]`

// capabilities are this OPA's built-in functions less those that reach
// outside the gateway: the network, local files (JSON schemas fetch their
// $ref by URL or file path) and the process's environment. No host is
// allowed to any built-in that would honour AllowNet.
var capabilities = sync.OnceValue(func() *ast.Capabilities {
	c := ast.CapabilitiesForThisVersion()
	refused := map[string]bool{
		"http.send": true, "net.lookup_ip_addr": true, "opa.runtime": true,
		"json.match_schema": true, "json.verify_schema": true,
	}
	c.Builtins = slices.DeleteFunc(slices.Clone(c.Builtins), func(b *ast.Builtin) bool { return refused[b.Name] })
	c.AllowNet = []string{}
	return c
})

// inputSchema is the shape of policy.Input, so a rule that reads a field
// the input does not have (a misspelling, or a field that was removed) is
// refused when it loads instead of never firing. Arguments are free.
const inputSchema = `{
  "type": "object", "additionalProperties": false,
  "properties": {
    "checkpoint": {"type": "string"},
    "phase": {"type": "string"},
    "who": {"type": "object", "additionalProperties": false, "properties": {
      "person": {"type": "string"}, "email": {"type": "string"}, "groups": {"type": "array", "items": {"type": "string"}}}},
    "agent": {"type": "object", "additionalProperties": false, "properties": {
      "name": {"type": "string"}, "app": {"type": "string"}, "token": {"type": "string"}}},
    "where": {"type": "object", "additionalProperties": false, "properties": {
      "connector": {"type": "string"}, "tool": {"type": "string"}, "mode": {"type": "string"}}},
    "what": {"type": "object", "additionalProperties": false, "properties": {
      "arguments": {"type": "object", "additionalProperties": true}}},
    "findings": {"type": "array", "items": {"type": "object", "additionalProperties": false, "properties": {
      "detector": {"type": "string"}, "path": {"type": "string"}}}},
    "connection": {"type": "object", "additionalProperties": false, "properties": {
      "id": {"type": "string"}, "name": {"type": "string"}, "account": {"type": "string"}}},
    "approval": {"type": "object", "additionalProperties": false, "properties": {
      "plan": {"type": "string"}, "by": {"type": "string"}}},
    "grant": {"type": "object", "additionalProperties": false, "properties": {
      "plan": {"type": "string"}, "by": {"type": "string"}}},
    "job": {"type": "object", "additionalProperties": false, "properties": {
      "name": {"type": "string"}, "id": {"type": "string"}}},
    "run": {"type": "object", "additionalProperties": false, "properties": {
      "id": {"type": "string"}, "trigger": {"type": "string"}, "calls": {"type": "integer"}}},
    "app": {"type": "object", "additionalProperties": false, "properties": {
      "id": {"type": "string"}, "name": {"type": "string"}, "owner": {"type": "string"}, "plan": {"type": "string"}}}
  }
}`

var schemas = sync.OnceValue(func() *ast.SchemaSet {
	var schema any
	if err := util.UnmarshalJSON([]byte(inputSchema), &schema); err != nil {
		panic(err) // a constant
	}
	ss := ast.NewSchemaSet()
	ss.Put(ast.SchemaRootRef, schema)
	return ss
})

// compile parses, checks and prepares files as one rule set, and
// describes its rules.
func compile(ctx context.Context, files []ruleFile) (rego.PreparedEvalQuery, *ast.Compiler, []policy.Rule, map[string]traceable, error) {
	modules := map[string]*ast.Module{}
	effects := 0
	for _, f := range files {
		m, err := ast.ParseModuleWithOpts(f.name, string(f.src), ast.ParserOptions{ProcessAnnotation: true, RegoVersion: ast.RegoV1})
		if err != nil {
			return rego.PreparedEvalQuery{}, nil, nil, nil, err
		}
		n, err := checkModule(f.name, m)
		if err != nil {
			return rego.PreparedEvalQuery{}, nil, nil, nil, err
		}
		effects += n
		modules[f.name] = m
	}
	if effects == 0 {
		return rego.PreparedEvalQuery{}, nil, nil, nil, errors.New("no deny or require_approval rule: rules that decide nothing are taken for rules that did not load")
	}
	// Described before compiling: the compiler rewrites the bodies.
	rules, traces := describe(files, modules)
	c := ast.NewCompiler().WithCapabilities(capabilities()).WithStrict(true).WithSchemas(schemas())
	if c.Compile(modules); c.Failed() {
		return rego.PreparedEvalQuery{}, nil, nil, nil, c.Errors
	}
	q, err := rego.New(
		rego.Query(query), rego.Compiler(c), rego.Capabilities(capabilities()), rego.StrictBuiltinErrors(true), rego.SetRegoVersion(ast.RegoV1),
	).PrepareForEval(ctx)
	return q, c, rules, traces, err
}

// checkModule refuses a module outside the rules' packages, and a deny or
// require_approval rule that is not a partial set with a title and
// description or that sits where it would not be collected (another
// package, or deeper in a name such as x.deny). It answers how many such
// rules m has.
func checkModule(name string, m *ast.Module) (int, error) {
	path := m.Package.Path
	if len(path) < 3 || !path[1].Equal(ast.StringTerm("tapas")) {
		return 0, fmt.Errorf("%s: package %v is not under tapas.rules, tapas.admin or tapas.lib", name, m.Package.Path)
	}
	section := path[2].Value
	collected := len(path) == 4 && (section.Compare(ast.String("rules")) == 0 || section.Compare(ast.String("admin")) == 0)
	if !collected && section.Compare(ast.String("lib")) != 0 {
		return 0, fmt.Errorf("%s: package %v is not tapas.rules.<name>, tapas.admin.<name> or under tapas.lib", name, m.Package.Path)
	}
	n := 0
	for _, r := range m.Rules {
		// A name computed at run time (y[k]) could be deny without being
		// read where deny is: in the rules' packages names are fixed.
		if collected && !r.Head.Ref().IsGround() {
			return 0, fmt.Errorf("%s:%d: %v: a rule's name may not be computed in tapas.rules or tapas.admin", name, r.Location.Row, r.Head.Ref())
		}
		rule, ok := effectIn(r.Head.Ref())
		if !ok {
			continue
		}
		n++
		at := fmt.Sprintf("%s:%d", name, r.Location.Row)
		switch {
		case !collected:
			return 0, fmt.Errorf("%s: %s is collected only in tapas.rules.<name> or tapas.admin.<name>", at, rule)
		case len(r.Head.Ref()) != 1 || r.Head.RuleKind() != ast.MultiValue || r.Default:
			return 0, fmt.Errorf("%s: %s must be a partial set named %s itself: %s contains ... if { ... }", at, rule, rule, rule)
		case !described(r):
			return 0, fmt.Errorf("%s: %s needs a METADATA title and description", at, rule)
		}
	}
	return n, nil
}

// effectIn is the effect a rule head names anywhere in its reference
// (deny, x.deny, deny.x), and whether it names one.
func effectIn(ref ast.Ref) (string, bool) {
	for _, t := range ref {
		var name string
		switch v := t.Value.(type) {
		case ast.Var:
			name = string(v)
		case ast.String:
			name = string(v)
		}
		if name == ruleDeny || name == ruleApproval {
			return name, true
		}
	}
	return "", false
}

// described reports whether r carries a title and a description.
func described(r *ast.Rule) bool {
	for _, a := range r.Annotations {
		if a.Scope == "rule" && a.Title != "" && a.Description != "" {
			return true
		}
	}
	return false
}

// Check decides in with the rules loaded now, in at most the timeout.
func (e *Engine) Check(ctx context.Context, in policy.Input) (policy.Decision, error) {
	rs := e.cur.Load()
	if rs == nil {
		return policy.Decision{}, errors.New("no connector policy rules are loaded")
	}
	doc, err := inputValue(in)
	if err != nil {
		return policy.Decision{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	rs2, err := rs.query.Eval(ctx, rego.EvalParsedInput(doc))
	if err != nil {
		return policy.Decision{}, fmt.Errorf("evaluate the rules (revision %s): %s", rs.revision, evalFailure(err))
	}
	d, fired, err := decide(rs2)
	if err != nil {
		return policy.Decision{}, fmt.Errorf("rules revision %s: %w", rs.revision, err)
	}
	d.Revision = rs.revision
	for _, r := range fired {
		d.RuleIDs = append(d.RuleIDs, rs.ids[ruleKey{r.pkg, string(d.Effect), r.title}])
	}
	return d, nil
}

// Rules is the rule set loaded now, and the newer files that did not load
// if there are any.
func (e *Engine) Rules() policy.RuleSet {
	var out policy.RuleSet
	if rs := e.cur.Load(); rs != nil {
		out.Revision, out.Files, out.Rules = rs.revision, rs.files, rs.rules
	}
	e.reload.Lock()
	if e.failed != "" && e.failedErr != nil {
		out.Failed = &policy.LoadFailure{Revision: e.failed, Error: e.failedErr.Error()}
	}
	e.reload.Unlock()
	return out
}

// evalFailure says what went wrong evaluating, by its kind and where in
// the rules, never by OPA's own message, which can quote values the rules
// read (an argument a built-in could not parse, say).
func evalFailure(err error) string {
	var te *topdown.Error
	switch {
	case errors.As(err, &te) && te.Location != nil:
		return fmt.Sprintf("%s at %s:%d", te.Code, te.Location.File, te.Location.Row)
	case errors.As(err, &te):
		return te.Code
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return "cancelled: " + err.Error()
	}
	return fmt.Sprintf("%T", err)
}

// inputValue is in as Rego reads it, numbers kept exact.
func inputValue(in policy.Input) (ast.Value, error) {
	if in.Findings == nil {
		in.Findings = []policy.Finding{}
	}
	if in.Who.Groups == nil {
		in.Who.Groups = []string{}
	}
	if len(bytes.TrimSpace(in.What.Arguments)) == 0 {
		in.What.Arguments = json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("encode the policy input: %w", err)
	}
	var doc any
	if err := util.UnmarshalJSON(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode the policy input: %w", err)
	}
	return ast.InterfaceToValue(doc)
}

// decide reads the query's one answer: deny beats require_approval, which
// beats allow. Any answer of another shape is an error.
func decide(rs rego.ResultSet) (policy.Decision, []rule, error) {
	if len(rs) != 1 {
		return policy.Decision{}, nil, fmt.Errorf("%d answers, want 1", len(rs))
	}
	out, ok := rs[0].Bindings["out"].([]any)
	if !ok {
		return policy.Decision{}, nil, errors.New("no answer")
	}
	var deny, ask []rule
	for _, row := range out {
		r, _ := row.([]any)
		if len(r) != 4 {
			return policy.Decision{}, nil, errors.New("an answer of the wrong shape")
		}
		ns, pkg, name := r[0], r[1], r[2]
		rules, err := rulesOf(fmt.Sprintf("tapas.%v.%v", ns, pkg), r[3])
		if err != nil {
			return policy.Decision{}, nil, fmt.Errorf("tapas.%v.%v.%v: %w", ns, pkg, name, err)
		}
		if name == ruleDeny {
			deny = append(deny, rules...)
		} else {
			ask = append(ask, rules...)
		}
	}
	byTitle := func(a, b rule) int { return strings.Compare(a.title, b.title) }
	slices.SortFunc(deny, byTitle)
	slices.SortFunc(ask, byTitle)
	switch {
	case len(deny) > 0:
		return policy.Decision{Effect: policy.Deny, Reason: reasonOf(deny), Rules: titles(deny)}, deny, nil
	case len(ask) > 0:
		return policy.Decision{Effect: policy.RequireApproval, Reason: reasonOf(ask), Rules: titles(ask)}, ask, nil
	}
	return policy.Decision{Effect: policy.Allow}, nil, nil
}

// rule is one rule that fired, and its package.
type rule struct{ pkg, title, description string }

// rulesOf reads a deny or require_approval set of package pkg: objects
// with a non-empty string title and description.
func rulesOf(pkg string, v any) ([]rule, error) {
	elems, ok := v.([]any)
	if !ok {
		return nil, errors.New("not a set")
	}
	out := make([]rule, 0, len(elems))
	for _, el := range elems {
		obj, _ := el.(map[string]any)
		title, _ := obj["title"].(string)
		desc, _ := obj["description"].(string)
		if strings.TrimSpace(title) == "" || strings.TrimSpace(desc) == "" {
			return nil, errors.New("an element without a title and description (use rego.metadata.rule())")
		}
		out = append(out, rule{pkg: pkg, title: title, description: desc})
	}
	return out, nil
}

// reasonOf is the rules' descriptions as one sentence, joined by "; ".
func reasonOf(rules []rule) string {
	parts := make([]string, len(rules))
	for i, r := range rules {
		parts[i] = strings.TrimRight(strings.TrimSpace(r.description), ".")
	}
	return strings.Join(parts, "; ") + "."
}

func titles(rules []rule) []string {
	out := make([]string, len(rules))
	for i, r := range rules {
		out[i] = r.title
	}
	return out
}
