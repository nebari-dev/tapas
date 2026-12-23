package workflows

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing/fstest"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow"
	"github.com/nebari-dev/javo/internal/workflow/gitsrc"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// Sources is where an import reads a workflow made outside: a folder of a
// Git repository, or a bundle in any OCI registry (NewSources in
// production).
type Sources interface {
	// Git fetches src's folder at the commit its ref names; a non-empty
	// token signs in to src's host.
	Git(ctx context.Context, src gitsrc.Source, token string) (gitsrc.Folder, error)
	// OCI reads the bundle ref, pinned by digest, anonymously.
	OCI(ctx context.Context, ref oci.Ref) (oci.Manifest, fs.FS, error)
}

// GitHubTokens gives the token of a person's own GitHub connection, ""
// when they have none. The token is used for one import and never kept.
type GitHubTokens interface {
	GitHubToken(ctx context.Context, person string) (string, error)
}

// ConnectorGitHub is GitHubTokens from the connectors: the person's own
// connection to the GitHub connector an admin added (catalogue entry
// github), whatever its short name.
type ConnectorGitHub struct {
	Connectors interface {
		ListEnabled(ctx context.Context) ([]connectors.Connector, error)
	}
	Tokens connectors.TokenSource
}

func (g ConnectorGitHub) GitHubToken(ctx context.Context, person string) (string, error) {
	list, err := g.Connectors.ListEnabled(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range list {
		if c.CatalogID != "github" {
			continue
		}
		tok, err := g.Tokens.Token(ctx, c, person)
		if errors.Is(err, connectors.ErrNotConnected) {
			return "", nil
		}
		return tok, err
	}
	return "", nil
}

// ImportLimits bound what one import fetches from Git: those of a
// published bundle (oci.DefaultLimits), twice their bytes for the packs a
// server sends, and two minutes.
var ImportLimits = gitsrc.Limits{
	Files: oci.DefaultLimits.Files, FileBytes: oci.DefaultLimits.FileBytes, TotalBytes: oci.DefaultLimits.TotalBytes,
	PackBytes: 2 * oci.DefaultLimits.TotalBytes, Time: 2 * time.Minute,
}

// NewSources reads Git repositories and OCI registries on the network,
// over https only, refusing loopback, private and metadata addresses
// except the hosts in allow (workflows.imports.allowHosts), which may be
// private.
func NewSources(allow []string) Sources {
	return netSources{
		git: &gitsrc.Fetcher{Client: gitsrc.Client(allow), Limits: ImportLimits},
		oci: oci.NewPublic(allow, oci.DefaultLimits),
	}
}

type netSources struct {
	git *gitsrc.Fetcher
	oci *oci.Client
}

func (n netSources) Git(ctx context.Context, src gitsrc.Source, token string) (gitsrc.Folder, error) {
	return n.git.Fetch(ctx, src, token)
}

func (n netSources) OCI(ctx context.Context, ref oci.Ref) (oci.Manifest, fs.FS, error) {
	return n.oci.Files(ctx, ref)
}

// GitSource is a folder of a Git repository.
type GitSource struct {
	URL  string `json:"url" minLength:"1" maxLength:"2048" doc:"The repository's https address, such as https://github.com/example/flows"`
	Ref  string `json:"ref,omitempty" maxLength:"255" doc:"A branch, a tag or a full 40-character commit SHA; default the repository's default branch. Import with the preview's source.revision to take exactly the commit you reviewed."`
	Path string `json:"path,omitempty" maxLength:"1024" doc:"The workflow's folder in the repository; default its root"`
}

// OCISource is a bundle in an OCI registry, pinned by digest.
type OCISource struct {
	Ref string `json:"ref" minLength:"1" maxLength:"512" doc:"registry/repository@sha256:<digest>; a reference by tag is refused"`
}

// ImportSource names where a workflow is imported from: one of Git or OCI.
type ImportSource struct {
	Git *GitSource `json:"git,omitempty" doc:"A folder of a Git repository, fetched at one commit"`
	OCI *OCISource `json:"oci,omitempty" doc:"A nebi bundle in an OCI registry"`
}

// WorkflowSourceView is where an imported workflow, or one of its versions, comes
// from.
type WorkflowSourceView struct {
	Kind     string `json:"kind" enum:"git,oci"`
	URL      string `json:"url" doc:"The repository's https address, or registry/repository"`
	Path     string `json:"path,omitempty" doc:"The folder in the repository"`
	Revision string `json:"revision,omitempty" doc:"The full commit SHA, or the manifest digest, the version is pinned to"`
}

// ImportPreview is what an import would add, read now.
type ImportPreview struct {
	Name        string             `json:"name" doc:"SKILL.md's name: the workflow it imports to"`
	Description string             `json:"description" doc:"SKILL.md's description"`
	Source      WorkflowSourceView `json:"source" doc:"Where it is read, pinned to a commit or digest: import with that revision"`
	Skill       string             `json:"skill" doc:"SKILL.md as it is there"`
	Workflow    *SpecView          `json:"workflow,omitempty" doc:"What workflow.yaml runs; absent while the task is to pick (taskNeeded)"`
	SpecWritten bool               `json:"specWritten" doc:"The folder has no workflow.yaml: one that runs the task was written for the version"`
	Tasks       []string           `json:"tasks" doc:"The tasks of pixi.toml"`
	TaskNeeded  bool               `json:"taskNeeded" doc:"The folder has no workflow.yaml and nothing names its task: preview and import again with task, one of tasks"`
	Plan        string             `json:"plan,omitempty" doc:"Names exactly these files: import with it to take them and nothing else"`
	Files       []FileView         `json:"files" doc:"Every file the version would carry, small text files with their text"`
	Latest      int64              `json:"latest" doc:"Your workflow of this name's newest version; 0 when this import would be its first"`
}

type workflowImportPreviewInput struct {
	Body struct {
		ImportSource
		Task string `json:"task,omitempty" maxLength:"64" doc:"For a folder without workflow.yaml: the pixi task a run starts"`
	}
}

type workflowImportInput struct {
	Body struct {
		ImportSource
		Task    string `json:"task,omitempty" maxLength:"64" doc:"For a folder without workflow.yaml: the pixi task a run starts"`
		Plan    string `json:"plan,omitempty" maxLength:"128" doc:"The plan of the preview you reviewed: only exactly those files are imported, else 409"`
		Changes string `json:"changes,omitempty" maxLength:"2000" doc:"What this version changes"`
	}
}

func (a *API) registerImport(api huma.API) {
	errs := []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadGateway, http.StatusServiceUnavailable}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "previewWorkflowImport", Method: http.MethodPost, Path: "/api/workflows/import-preview",
		Summary: "What importing a workflow from a Git repository or an OCI registry would add (browser session only)",
		Description: "Reads the folder (a Git repository's, at the commit its ref names) or the bundle (by digest) and checks it " +
			"as a publish is checked, without importing anything: every file, SKILL.md, what workflow.yaml runs, and the " +
			"commit or digest it is pinned to. A folder without workflow.yaml imports as it is; with several pixi tasks, " +
			"taskNeeded lists them to pick one.",
		Security: authn.SessionOnly, Errors: errs,
	}), a.importPreview)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "importWorkflow", Method: http.MethodPost, Path: "/api/workflows/import",
		Summary: "Import a workflow from a Git repository or an OCI registry as the next version of yours (browser session only)",
		Description: "The files are read again at the commit or digest named, checked as a publish is (a credentials file is " +
			"refused), and pushed to the workflows registry as a Nebi bundle pinned by digest, so installs never depend on " +
			"the source. The catalogue keeps where it came from. Importing the same repository folder at a new commit adds " +
			"the next version; the same commit again is 409. Agents propose an import as a plan (action import-workflow).",
		DefaultStatus: http.StatusCreated, Security: authn.SessionOnly, Errors: errs,
	}), a.importWorkflow)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getWorkflowSchema", Method: http.MethodGet, Path: "/api/workflows/schema",
		Summary: "The JSON Schema of workflow.yaml, every field documented",
	}), a.schema)
}

func (a *API) schema(ctx context.Context, _ *struct{}) (*struct {
	ContentType string `header:"Content-Type"`
	Body        []byte
}, error) {
	if err := a.on(); err != nil {
		return nil, err
	}
	return &struct {
		ContentType string `header:"Content-Type"`
		Body        []byte
	}{ContentType: "application/schema+json", Body: workflow.Schema()}, nil
}

// importer checks the caller may import: in the browser, allowed to make
// jobs, with a registry to push to and sources to read.
func (a *API) importer(ctx context.Context) error {
	if err := a.session(ctx); err != nil {
		return err
	}
	if err := a.member(ctx); err != nil {
		return err
	}
	if a.Bundles == nil {
		return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowNoRegistry))
	}
	if a.Sources == nil {
		return problem.Unavailable()
	}
	return nil
}

func (a *API) importPreview(ctx context.Context, in *workflowImportPreviewInput) (*struct{ Body ImportPreview }, error) {
	if err := a.importer(ctx); err != nil {
		return nil, err
	}
	got, err := a.fetchSource(ctx, in.Body.ImportSource)
	if err != nil {
		return nil, err
	}
	p, err := a.prepare(got, in.Body.Task)
	if err != nil {
		return nil, err
	}
	out := ImportPreview{
		Name: p.Name, Description: p.Description, Skill: p.skill, SpecWritten: p.Written, Tasks: p.Tasks, TaskNeeded: p.taskNeeded,
		Source: sourceView(got.source, got.revision), Files: []FileView{},
	}
	if out.Tasks == nil {
		out.Tasks = []string{}
	}
	if !p.taskNeeded {
		spec := a.specView(ctx, p.Spec)
		out.Workflow, out.Plan = &spec, p.plan.ID
	}
	switch cur, err := a.DB.Workflows().ByName(ctx, authn.User(ctx).ID, p.Name); {
	case err == nil:
		out.Latest = cur.Latest
	case !errors.Is(err, store.ErrNotFound):
		return nil, problem.Internal("read workflow", err)
	}
	budget := int64(textBudget)
	for _, f := range p.plan.Files {
		fv := FileView{Path: f.Path, Size: f.Size, Digest: f.Digest}
		if f.Size <= textLimit && f.Size <= budget {
			if data, err := fs.ReadFile(p.fsys, f.Path); err == nil && isText(data) {
				text := string(data)
				fv.Text, budget = &text, budget-f.Size
			}
		}
		out.Files = append(out.Files, fv)
	}
	return &struct{ Body ImportPreview }{Body: out}, nil
}

func (a *API) importWorkflow(ctx context.Context, in *workflowImportInput) (*publishedOutput, error) {
	if err := a.importer(ctx); err != nil {
		return nil, err
	}
	b := in.Body
	return a.importFrom(ctx, b.ImportSource, b.Task, b.Plan, b.Changes)
}

// importFrom imports src as the caller's: read again, checked, pushed and
// recorded. With plan, the files must be the ones it names.
func (a *API) importFrom(ctx context.Context, src ImportSource, task, plan, changes string) (*publishedOutput, error) {
	got, err := a.fetchSource(ctx, src)
	if err != nil {
		return nil, err
	}
	p, err := a.prepare(got, task)
	if err != nil {
		return nil, err
	}
	if p.taskNeeded {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportTask, strings.Join(p.Tasks, ", ")))
	}
	if plan != "" && plan != p.plan.ID {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowChangedSincePreview))
	}
	u := authn.User(ctx)
	w := model.Workflow{Publisher: u.ID, Name: p.Name, Description: p.Description, Source: got.source}
	if err := w.Validate(); err != nil {
		return nil, problem.Invalid(err)
	}
	m, err := a.Bundles.PublishPlan(ctx, repository(u.ID, p.Name), p.fsys, p.plan.ID)
	if err != nil {
		if fp := folderProblem(err); fp != nil {
			return nil, fp
		}
		slog.Error("push imported workflow bundle", "workflow", p.Name, "err", err)
		return nil, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgWorkflowPushFailed))
	}
	v, err := a.DB.Workflows().Publish(ctx, authn.Actor(ctx), w, model.WorkflowVersion{
		Repository: m.Ref.Repository, Digest: m.Ref.Digest, Tag: m.Ref.Tag, Changes: changes, SourceRevision: got.revision,
	})
	if err != nil {
		return nil, recordError(err)
	}
	saved, err := a.DB.Workflows().Get(ctx, v.WorkflowID)
	if err != nil {
		return nil, problem.Internal("read workflow", err)
	}
	return &publishedOutput{Body: Published{Workflow: view(saved), Version: versionView(v)}}, nil
}

// fetched is a source as an import read it: where, at which commit or
// digest, and its files.
type fetched struct {
	source   model.WorkflowSource
	revision string
	files    fstest.MapFS
}

// fetchSource reads src: a Git folder anonymously first, then, for a
// github.com repository that needs a sign-in, with the caller's own GitHub
// connection, if they have one; an OCI bundle by digest only.
func (a *API) fetchSource(ctx context.Context, src ImportSource) (fetched, error) {
	if (src.Git == nil) == (src.OCI == nil) {
		return fetched{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportSource))
	}
	// An import holds a folder in memory: a few at once, as installs.
	select {
	case a.slots() <- struct{}{}:
		defer func() { <-a.slots() }()
	default:
		return fetched{}, busy()
	}
	if g := src.Git; g != nil {
		raw, err := gitsrc.CheckURL(g.URL)
		if err != nil {
			return fetched{}, importError(err)
		}
		dir, err := gitsrc.CleanPath(g.Path)
		if err != nil {
			return fetched{}, importError(err)
		}
		s := gitsrc.Source{URL: raw, Ref: g.Ref, Path: dir}
		folder, err := a.Sources.Git(ctx, s, "")
		if errors.Is(err, gitsrc.ErrAuth) {
			if tok := a.githubToken(ctx, raw); tok != "" {
				folder, err = a.Sources.Git(ctx, s, tok)
			}
		}
		if err != nil {
			return fetched{}, importError(err)
		}
		return fetched{source: model.WorkflowSource{Kind: model.WorkflowSourceGit, URL: raw, Path: dir}, revision: folder.Commit, files: folder.Files}, nil
	}
	ref, err := oci.ParseRef(strings.TrimSpace(src.OCI.Ref))
	if err != nil {
		if !strings.Contains(src.OCI.Ref, "@") {
			return fetched{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportTag))
		}
		return fetched{}, importError(err)
	}
	_, fsys, err := a.Sources.OCI(ctx, ref)
	if err != nil {
		return fetched{}, importError(err)
	}
	files := fstest.MapFS{}
	if err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		files[p] = &fstest.MapFile{Data: b, Mode: 0o644}
		return err
	}); err != nil {
		return fetched{}, importError(err)
	}
	return fetched{source: model.WorkflowSource{Kind: model.WorkflowSourceOCI, URL: ref.Repository}, revision: ref.Digest, files: files}, nil
}

// githubToken is the caller's GitHub connection's token for a repository
// on github.com, "" for any other host or without one. It is only ever
// sent to github.com.
func (a *API) githubToken(ctx context.Context, repo string) string {
	u, err := url.Parse(repo)
	if a.GitHub == nil || err != nil || !strings.EqualFold(u.Host, "github.com") {
		return ""
	}
	tok, err := a.GitHub.GitHubToken(ctx, authn.User(ctx).ID)
	if err != nil {
		slog.Warn("read the person's GitHub token for an import", "err", err)
		return ""
	}
	return tok
}

// importError is the answer to a source that cannot be read.
func importError(err error) error {
	switch {
	case errors.Is(err, gitsrc.ErrInvalid), errors.Is(err, gitsrc.ErrBySHA), errors.Is(err, oci.ErrInvalid):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportInvalid, detail(err)))
	case errors.Is(err, gitsrc.ErrNotFound):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportNotFound, detail(err)))
	case errors.Is(err, gitsrc.ErrAuth):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportAuth))
	case errors.Is(err, gitsrc.ErrTooLarge), errors.Is(err, oci.ErrTooLarge):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportTooLarge))
	case errors.Is(err, httpx.ErrBlockedAddress), errors.Is(err, httpx.ErrNotHTTPS):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowImportUnreachable))
	}
	slog.Warn("read a workflow to import", "err", err)
	return problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgWorkflowImportUnreachable))
}

// detail is err's words after its package's prefix ("git: invalid
// source: ").
func detail(err error) string {
	s := err.Error()
	for _, prefix := range []error{gitsrc.ErrInvalid, gitsrc.ErrNotFound, gitsrc.ErrBySHA, oci.ErrInvalid} {
		s = strings.TrimPrefix(s, prefix.Error()+": ")
	}
	return strings.TrimSuffix(s, ".")
}

// prepared is a fetched folder checked as a workflow: what ReadImport
// says, the bundle's files (with a written workflow.yaml) and its plan;
// taskNeeded when the task is still to pick, with no plan.
type prepared struct {
	workflow.Imported
	skill      string
	fsys       fs.FS
	plan       oci.Plan
	taskNeeded bool
}

// prepare checks got's files as a publish checks a folder: a credentials
// file is refused and notebooks go without their outputs.
func (a *API) prepare(got fetched, task string) (prepared, error) {
	fsys := publishFS{got.files}
	imp, err := workflow.ReadImport(fsys, task)
	var need *workflow.TaskNeededError
	if errors.As(err, &need) {
		// Read with the first task, to show what the folder holds while the
		// person picks.
		imp, err = workflow.ReadImport(fsys, need.Tasks[0])
		if err != nil {
			return prepared{}, folderError(err)
		}
		return prepared{Imported: imp, skill: string(got.files[workflow.SkillFile].Data), taskNeeded: true}, nil
	}
	if err != nil {
		return prepared{}, folderError(err)
	}
	if imp.Written {
		got.files[workflow.SpecFile] = &fstest.MapFile{Data: imp.SpecFile, Mode: 0o644}
	}
	p, err := oci.Preview(fsys, oci.DefaultLimits)
	if err != nil {
		return prepared{}, folderError(err)
	}
	return prepared{Imported: imp, skill: string(got.files[workflow.SkillFile].Data), fsys: fsys, plan: p}, nil
}

func sourceView(s model.WorkflowSource, revision string) WorkflowSourceView {
	return WorkflowSourceView{Kind: s.Kind, URL: s.URL, Path: s.Path, Revision: revision}
}

// recordError is the answer to a version the catalogue refused.
func recordError(err error) error {
	var invalid *model.ValidationError
	switch {
	case errors.Is(err, store.ErrUnchanged):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowUnchanged))
	case errors.Is(err, store.ErrOtherSource):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowOtherSource))
	case errors.Is(err, store.ErrConflict):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowPublishing))
	case errors.As(err, &invalid):
		return problem.Invalid(err)
	}
	return problem.Internal("record workflow version", err)
}
