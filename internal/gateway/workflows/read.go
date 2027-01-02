package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/catalog"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Limits on what a version's view reads from the registry: SKILL.md and
// workflow.yaml are read whole up to specLimit (workflow.Read refuses
// larger at publish), and the text of other files up to textLimit each and
// textBudget together, from at most textFiles files, so one view makes a
// bounded number of registry requests and fetches a bounded amount.
const (
	specLimit  = 1 << 20
	textLimit  = 64 << 10
	textBudget = 1 << 20
	textFiles  = 64
)

// Connectors finds a connector by its short name, to name the calls a
// workflow asks for; connectors.registry.Registry in production.
type Connectors interface {
	BySlug(ctx context.Context, slug string) (connectors.Connector, error)
}

// WorkflowDetail is a workflow with every version, newest first.
type WorkflowDetail struct {
	WorkflowView
	Versions []VersionView `json:"versions"`
}

// FileView is one file of a version: its path, size and digest, and its
// text when it is a small text file.
type FileView struct {
	Path   string  `json:"path"`
	Size   int64   `json:"size"`
	Digest string  `json:"digest" doc:"sha256:<hex> of the content"`
	Text   *string `json:"text,omitempty" doc:"The content, for a UTF-8 text file of at most 64 KiB"`
}

// CallView is one connector call a workflow asks for.
type CallView struct {
	Connector     string `json:"connector" doc:"The connector's short name"`
	ConnectorName string `json:"connectorName,omitempty" doc:"Its name, when this install has it"`
	Tool          string `json:"tool" doc:"<connector>__<tool>"`
	Mode          string `json:"mode,omitempty" doc:"read or write, as the admin set it; empty when this install has no such connector"`
}

// RuleView is one job rule a workflow asks for.
type RuleView struct {
	Template string          `json:"template"`
	Tool     string          `json:"tool" doc:"The call it guards"`
	Params   json.RawMessage `json:"params" doc:"The publisher's parameters, as data"`
	// Title and Description are Tapas's words for the template and its
	// parameters, as a job-connectors plan shows them; never text from
	// workflow.yaml.
	Title       string `json:"title,omitempty" doc:"Tapas's words for the rule; empty when it cannot be worded here (see problem)"`
	Description string `json:"description,omitempty"`
	Problem     string `json:"problem,omitempty" doc:"Why Tapas cannot word or check this rule on this install"`
}

// ExampleView is a call Tapas made up to show what the rules decide.
type ExampleView struct {
	Title     string          `json:"title"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Calls     int             `json:"calls"`
	Expect    string          `json:"expect" enum:"allowed,denied"`
}

// AccessView is the connector calls and job rules a workflow asks for.
type AccessView struct {
	Calls     []CallView    `json:"calls"`
	Rules     []RuleView    `json:"rules"`
	Examples  []ExampleView `json:"examples" doc:"Calls Tapas made up for the rules, for the person reading"`
	AskPeople bool          `json:"askPeople" doc:"Whether the workflow asks people other than its owner questions, in the owner's name"`
}

// SpecView is what workflow.yaml says: the pixi task a run starts, the
// triggers it supports (a schedule's cron is only a suggestion), its
// inputs and the access it asks for.
type SpecView struct {
	Task          string                  `json:"task"`
	Triggers      []model.WorkflowTrigger `json:"triggers"`
	Inputs        []model.WorkflowInput   `json:"inputs"`
	Access        AccessView              `json:"access"`
	TriggerInputs []string                `json:"triggerInputs" doc:"The inputs its trigger fills (key, answer and status with the answer trigger): never asked at install"`
	Model         bool                    `json:"model" doc:"Whether its runs use a model: your model, charged to you"`
}

// VersionDetail is one version with its files, SKILL.md and workflow.yaml.
type VersionDetail struct {
	VersionView
	Skill    string     `json:"skill" doc:"SKILL.md as published"`
	Workflow SpecView   `json:"workflow"`
	Files    []FileView `json:"files"`
}

// FileChange is a file a version adds, removes or changes.
type FileChange struct {
	Path   string `json:"path"`
	Change string `json:"change" enum:"added,removed,changed"`
}

// Changes is what a version changes against another: its files, the
// access it asks for that the other did not and the access it drops, and
// its new inputs. Any access change needs the installer's approval again.
type Changes struct {
	Files         []FileChange          `json:"files"`
	AccessAdded   AccessView            `json:"accessAdded"`
	AccessRemoved AccessView            `json:"accessRemoved"`
	InputsAdded   []model.WorkflowInput `json:"inputsAdded"`
	ModelAdded    bool                  `json:"modelAdded" doc:"Whether this version starts using a model, yours, charged to you"`
}

type idInput struct {
	ID string `path:"id" pattern:"^[A-Za-z0-9-]{1,64}$" doc:"The workflow's id"`
}

type versionInput struct {
	ID      string `path:"id" pattern:"^[A-Za-z0-9-]{1,64}$" doc:"The workflow's id"`
	Version int64  `path:"version" minimum:"1"`
}

type changesInput struct {
	ID      string `path:"id" pattern:"^[A-Za-z0-9-]{1,64}$" doc:"The workflow's id"`
	Version int64  `path:"version" minimum:"1"`
	From    int64  `query:"from" minimum:"1" required:"true" doc:"The version to compare with"`
}

func (a *API) registerRead(api huma.API) {
	errs := []int{http.StatusForbidden, http.StatusBadGateway, http.StatusServiceUnavailable}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listWorkflows", Method: http.MethodGet, Path: "/api/workflows",
		Summary: "Published workflows, most recently published first", Errors: errs,
	}), a.list)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getWorkflow", Method: http.MethodGet, Path: "/api/workflows/{id}",
		Summary: "A published workflow with its versions, newest first", Errors: errs,
	}), a.get)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getWorkflowVersion", Method: http.MethodGet, Path: "/api/workflows/{id}/versions/{version}",
		Summary: "One version of a workflow: its files, SKILL.md and what workflow.yaml runs",
		Description: "Read from the registry by digest. Every file is listed with its size and digest; small text " +
			"files carry their text. The access is the connector calls and job rules the workflow asks for: an " +
			"install asks you to approve them for your own copy.",
		Errors: errs,
	}), a.version)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getWorkflowChanges", Method: http.MethodGet, Path: "/api/workflows/{id}/versions/{version}/changes",
		Summary: "What a version changes against another: files, new access and new inputs", Errors: errs,
	}), a.changes)
}

// reader checks the caller may read workflows: sharing on, and allowed to
// make jobs.
func (a *API) reader(ctx context.Context) error {
	if err := a.on(); err != nil {
		return err
	}
	return a.member(ctx)
}

func errNotFound() error {
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgWorkflowNotFound))
}

func (a *API) workflow(ctx context.Context, id string) (model.Workflow, error) {
	w, err := a.DB.Workflows().Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return model.Workflow{}, errNotFound()
	case err != nil:
		return model.Workflow{}, problem.Internal("read workflow", err)
	}
	return w, nil
}

func (a *API) versionOf(ctx context.Context, id string, version int64) (model.WorkflowVersion, error) {
	v, err := a.DB.Workflows().Version(ctx, id, version)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return model.WorkflowVersion{}, errNotFound()
	case err != nil:
		return model.WorkflowVersion{}, problem.Internal("read workflow version", err)
	}
	return v, nil
}

func (a *API) list(ctx context.Context, _ *struct{}) (*struct {
	Body struct {
		Items []WorkflowView `json:"items"`
	}
}, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	all, err := a.DB.Workflows().List(ctx)
	if err != nil {
		return nil, problem.Internal("list workflows", err)
	}
	out := &struct {
		Body struct {
			Items []WorkflowView `json:"items"`
		}
	}{}
	out.Body.Items = make([]WorkflowView, 0, len(all))
	for _, w := range all {
		out.Body.Items = append(out.Body.Items, view(w))
	}
	return out, nil
}

func (a *API) get(ctx context.Context, in *idInput) (*struct{ Body WorkflowDetail }, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	w, err := a.workflow(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	versions, err := a.DB.Workflows().Versions(ctx, w.ID)
	if err != nil {
		return nil, problem.Internal("list workflow versions", err)
	}
	out := &struct{ Body WorkflowDetail }{Body: WorkflowDetail{WorkflowView: view(w), Versions: []VersionView{}}}
	for _, v := range versions {
		out.Body.Versions = append(out.Body.Versions, versionView(v))
	}
	return out, nil
}

// bundle is what the routes read of a version: its manifest and parsed
// workflow.yaml, and SKILL.md's text.
type bundle struct {
	ref      oci.Ref
	manifest oci.Manifest
	spec     model.WorkflowSpec
	skill    string
}

// read inspects version v in the registry and reads its SKILL.md and
// workflow.yaml. A bundle that is not a workflow is a 502: the catalogue
// names only bundles that were checked when published.
func (a *API) read(ctx context.Context, v model.WorkflowVersion) (bundle, error) {
	if a.Bundles == nil {
		return bundle{}, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowNoRegistry))
	}
	b := bundle{ref: oci.Ref{Repository: v.Repository, Digest: v.Digest, Tag: v.Tag}}
	var err error
	if b.manifest, err = a.Bundles.Inspect(ctx, b.ref); err != nil {
		return bundle{}, registryError(v, err)
	}
	spec, err := a.Bundles.ReadFile(ctx, b.ref, workflow.SpecFile, specLimit)
	if err != nil {
		return bundle{}, registryError(v, err)
	}
	if b.spec, err = model.ParseWorkflowSpec(spec); err != nil {
		return bundle{}, registryError(v, err)
	}
	skill, err := a.Bundles.ReadFile(ctx, b.ref, workflow.SkillFile, specLimit)
	if err != nil {
		return bundle{}, registryError(v, err)
	}
	b.skill = string(skill)
	return b, nil
}

func registryError(v model.WorkflowVersion, err error) error {
	slog.Error("read workflow bundle", "ref", v.Ref(), "err", err)
	return problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgWorkflowBundleUnreadable))
}

func (a *API) version(ctx context.Context, in *versionInput) (*struct{ Body VersionDetail }, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	v, err := a.versionOf(ctx, in.ID, in.Version)
	if err != nil {
		return nil, err
	}
	b, err := a.read(ctx, v)
	if err != nil {
		return nil, err
	}
	out := VersionDetail{VersionView: versionView(v), Skill: b.skill, Workflow: a.specView(ctx, b.spec), Files: []FileView{}}
	budget, reads := int64(textBudget), textFiles
	for _, f := range b.manifest.Files {
		fv := FileView{Path: f.Path, Size: f.Size, Digest: f.Digest}
		// Each read fetches the manifest again: an empty file costs one too.
		if f.Size <= textLimit && f.Size <= budget && reads > 0 {
			reads--
			if data, err := a.Bundles.ReadFile(ctx, b.ref, f.Path, textLimit); err == nil && isText(data) {
				text := string(data)
				fv.Text, budget = &text, budget-f.Size
			}
		}
		out.Files = append(out.Files, fv)
	}
	return &struct{ Body VersionDetail }{Body: out}, nil
}

// isText says whether data is UTF-8 text without NUL bytes.
func isText(data []byte) bool { return utf8.Valid(data) && !strings.ContainsRune(string(data), 0) }

func (a *API) changes(ctx context.Context, in *changesInput) (*struct{ Body Changes }, error) {
	if err := a.reader(ctx); err != nil {
		return nil, err
	}
	to, err := a.versionOf(ctx, in.ID, in.Version)
	if err != nil {
		return nil, err
	}
	from, err := a.versionOf(ctx, in.ID, in.From)
	if err != nil {
		return nil, err
	}
	next, err := a.read(ctx, to)
	if err != nil {
		return nil, err
	}
	old, err := a.read(ctx, from)
	if err != nil {
		return nil, err
	}
	return &struct{ Body Changes }{Body: a.compare(ctx, old, next)}, nil
}

// compare is what next changes against old.
func (a *API) compare(ctx context.Context, old, next bundle) Changes {
	d := oci.Diff(old.manifest, next.manifest)
	out := Changes{Files: []FileChange{}, InputsAdded: []model.WorkflowInput{}}
	for _, c := range []struct {
		files []oci.File
		kind  string
	}{{d.Added, "added"}, {d.Removed, "removed"}, {d.Changed, "changed"}} {
		for _, f := range c.files {
			out.Files = append(out.Files, FileChange{Path: f.Path, Change: c.kind})
		}
	}
	ch := workflow.AccessChanges(old.spec, next.spec)
	out.AccessAdded = a.accessView(ctx, model.WorkflowAccess{Calls: ch.AddedCalls, Rules: ch.AddedRules, AskPeople: ch.AskPeopleAdded})
	out.ModelAdded = ch.ModelAdded
	out.AccessRemoved = a.accessView(ctx, model.WorkflowAccess{Calls: ch.RemovedCalls, Rules: ch.RemovedRules})
	had := map[string]bool{}
	for _, in := range old.spec.Inputs {
		had[in.Name] = true
	}
	for _, in := range next.spec.Inputs {
		if !had[in.Name] {
			out.InputsAdded = append(out.InputsAdded, in)
		}
	}
	return out
}

func (a *API) specView(ctx context.Context, s model.WorkflowSpec) SpecView {
	out := SpecView{Task: s.Task, Triggers: s.Triggers, Inputs: s.Inputs, Access: a.accessView(ctx, s.Access), TriggerInputs: s.TriggerInputs(), Model: s.Model}
	if out.Inputs == nil {
		out.Inputs = []model.WorkflowInput{}
	}
	return out
}

// accessView names each call's connector and mode as this install has
// them; a connector it lacks is left unnamed.
func (a *API) accessView(ctx context.Context, acc model.WorkflowAccess) AccessView {
	out := AccessView{Calls: []CallView{}, Rules: []RuleView{}, Examples: []ExampleView{}, AskPeople: acc.AskPeople}
	catalog := map[string]string{} // call -> the stored connector's catalogue id
	for _, call := range acc.Calls {
		slug, tool, _ := strings.Cut(call, "__")
		cv := CallView{Connector: slug, Tool: call}
		if a.Connectors != nil {
			if c, err := a.Connectors.BySlug(ctx, slug); err == nil {
				cv.ConnectorName, cv.Mode = c.Name, string(connectors.ModeOf(c.ToolModes, tool))
				catalog[call] = c.CatalogID
			}
		}
		out.Calls = append(out.Calls, cv)
	}
	var uses []policy.JobRuleUse
	for _, r := range acc.Rules {
		var p struct {
			Tool string `json:"tool"`
		}
		_ = json.Unmarshal(r.Params, &p)
		rv := RuleView{Template: r.Template, Tool: p.Tool, Params: r.Params}
		rv.Title, rv.Description, rv.Problem = a.wordRule(ctx, r, p.Tool, catalog)
		out.Rules = append(out.Rules, rv)
		uses = append(uses, policy.JobRuleUse{Template: r.Template, Params: r.Params})
	}
	if len(uses) > 0 && a.JobPolicy != nil {
		if exs, err := a.JobPolicy.Derive(ctx, uses, authn.User(ctx).Email); err == nil {
			for _, ex := range exs {
				expect := "allowed"
				if ex.Denied {
					expect = "denied"
				}
				out.Examples = append(out.Examples, ExampleView{Title: ex.Title, Tool: ex.Tool, Arguments: ex.Arguments, Calls: ex.Calls, Expect: expect})
			}
		}
	}
	return out
}

// wordRule is Tapas's title and description of the rule r, worded by the
// job rules from its template and parameters as a job-connectors plan
// words it, or why it cannot be: no job rules here, a connector this
// install lacks, or a rule the template refuses. The tool's arguments are
// checked against the template when the plan is proposed, not here.
func (a *API) wordRule(ctx context.Context, r model.WorkflowRule, tool string, catalogs map[string]string) (title, description, problem string) {
	if a.JobPolicy == nil {
		return "", "", reasons.Msg(reasons.MsgWorkflowRulesOff)
	}
	_, name, _ := strings.Cut(tool, "__")
	cat, ok := catalogs[tool]
	if !ok {
		return "", "", reasons.Msg(reasons.MsgWorkflowRuleConnectorMissing, tool)
	}
	rules, err := a.JobPolicy.Describe(ctx, []policy.JobRuleUse{{Template: r.Template, Params: r.Params}},
		[]policy.UsedTool{{Catalog: cat, Tool: tool, Schema: json.RawMessage(`{"type":"object"}`), Unlisted: true,
			Destinations: catalog.ToolDestinations(cat, name)}})
	if err != nil || len(rules) != 1 {
		if err == nil {
			err = errors.New("the job rules worded no rule")
		}
		return "", "", err.Error()
	}
	return rules[0].Title, rules[0].Description, ""
}
