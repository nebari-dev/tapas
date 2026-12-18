package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// WorkflowView is a published workflow as the API shows it.
type WorkflowView struct {
	ID          string    `json:"id"`
	Name        string    `json:"name" doc:"SKILL.md's name, unique per publisher"`
	Description string    `json:"description" doc:"SKILL.md's description"`
	Publisher   string    `json:"publisher" doc:"Identity name of the person who published it"`
	Latest      int64     `json:"latest" doc:"The newest version"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// VersionView is one published version: a bundle pinned by digest.
type VersionView struct {
	Version     int64     `json:"version"`
	Repository  string    `json:"repository" doc:"The OCI repository of the bundle"`
	Digest      string    `json:"digest" doc:"The manifest digest every install pulls by"`
	Tag         string    `json:"tag"`
	Ref         string    `json:"ref" doc:"repository@digest"`
	Changes     string    `json:"changes" doc:"What changed since the version before, in the publisher's words"`
	PublishedAt time.Time `json:"publishedAt"`
}

// Published is the answer to a publish: the workflow and its new version.
type Published struct {
	Workflow WorkflowView `json:"workflow"`
	Version  VersionView  `json:"version"`
}

type publishBody struct {
	Changes string `json:"changes,omitempty" maxLength:"2000" doc:"What this version changes"`
	Plan    string `json:"plan,omitempty" maxLength:"128" doc:"The plan of the preview you reviewed (publish-preview): only exactly those files go out, else 409"`
	Tag     string `json:"tag,omitempty" maxLength:"64" doc:"The tag of the preview you reviewed: a folder whose files now make another tag is refused (409)"`
}

type publishJobInput struct {
	Name string `path:"name" maxLength:"63"`
	Body publishBody
}

type publishFolderInput struct {
	Body struct {
		Folder  string `json:"folder" minLength:"1" maxLength:"4096" doc:"The workflow folder, relative to your home"`
		Changes string `json:"changes,omitempty" maxLength:"2000" doc:"What this version changes"`
		Plan    string `json:"plan,omitempty" maxLength:"128" doc:"The plan of the preview you reviewed (publish-preview): only exactly those files go out, else 409"`
		Tag     string `json:"tag,omitempty" maxLength:"64" doc:"The tag of the preview you reviewed: a folder whose files now make another tag is refused (409)"`
	}
}

type publishedOutput struct{ Body Published }

func (a *API) registerPublish(api huma.API) {
	errs := []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadGateway, http.StatusServiceUnavailable}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "publishJob", Method: http.MethodPost, Path: "/api/jobs/{name}/publish",
		Summary: "Publish the folder your job runs from as the next version of a workflow (browser session only)",
		Description: "Only the job's owner, signed in in the browser. The folder is the one holding the job's file. " +
			"It must be a workflow folder (SKILL.md, workflow.yaml, pixi.toml, pixi.lock). Its files are pushed to the " +
			"workflows registry as a Nebi bundle, notebooks without their outputs; the job's variables, secrets and " +
			"connector grant are never part of it. A folder holding a credentials file (.env, a private key and so on) " +
			"is refused. A published version never changes; the same files again are refused (409).",
		DefaultStatus: http.StatusCreated, Security: authn.SessionOnly, Errors: errs,
	}), a.publishJob)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "publishFolder", Method: http.MethodPost, Path: "/api/workflows/publish",
		Summary:       "Publish a workflow folder of your home as the next version of a workflow (browser session only)",
		Description:   "As POST /api/jobs/{name}/publish, for a folder you name instead of a job's.",
		DefaultStatus: http.StatusCreated, Security: authn.SessionOnly, Errors: errs,
	}), a.publishFolder)
}

func (a *API) publishJob(ctx context.Context, in *publishJobInput) (*publishedOutput, error) {
	if err := a.publisher(ctx); err != nil {
		return nil, err
	}
	folder, err := a.jobFolder(ctx, in.Name)
	if err != nil {
		return nil, err
	}
	return a.publish(ctx, folder, in.Body)
}

func (a *API) publishFolder(ctx context.Context, in *publishFolderInput) (*publishedOutput, error) {
	if err := a.publisher(ctx); err != nil {
		return nil, err
	}
	folder, err := homeFolder(in.Body.Folder)
	if err != nil {
		return nil, err
	}
	return a.publish(ctx, folder, publishBody{Changes: in.Body.Changes, Plan: in.Body.Plan, Tag: in.Body.Tag})
}

// jobFolder is the folder the caller's own job name publishes: the one
// holding its file, or its folder for a workflow job. A job a coding agent
// made and the backup job are refused, and so is a file at the top of the
// home: the home itself is never published.
func (a *API) jobFolder(ctx context.Context, name string) (string, error) {
	job, err := a.ownJob(ctx, name)
	if err != nil {
		return "", err
	}
	switch {
	case job.MadeBy != "":
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowAgentMade))
	case job.Spec.Template == model.BackupTemplate:
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowBackup))
	}
	folder := path.Dir(job.Spec.Source.Path)
	if job.Spec.Engine == "workflow" { // a job that runs a workflow folder in place

		folder = job.Spec.Source.Path
	}
	if job.Spec.Source.Path == "" || folder == "." {
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNotAFolder))
	}
	return folder, nil
}

// homeFolder is a folder the caller names, inside their home.
func homeFolder(name string) (string, error) {
	folder, err := files.CleanPath(name)
	if err != nil || folder == "" {
		return "", problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, "name a folder inside your home"))
	}
	return folder, nil
}

// publisher checks the caller may publish: in the browser, allowed to make
// jobs, on an install with a catalogue, a registry and a home to read.
func (a *API) publisher(ctx context.Context) error {
	if err := a.session(ctx); err != nil {
		return err
	}
	if err := a.member(ctx); err != nil {
		return err
	}
	switch {
	case a.Bundles == nil:
		return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowNoRegistry))
	case a.Homes == nil:
		return problem.Unavailable()
	}
	return nil
}

// repository is the registry repository of publisher's workflow name, under
// the registry's namespace: one path segment, as registries such as Quay
// allow no deeper nesting. A publisher (an identity name) and a workflow
// name are lowercase letters, digits and dashes, so the dot between them
// cannot be part of either.
func repository(publisher, name string) string { return publisher + "." + name }

// publish pushes the caller's folder and records it as the next version.
// The push comes first: a push whose recording fails leaves a bundle no
// version names, never a version without its bundle.
func (a *API) publish(ctx context.Context, folder string, b publishBody) (*publishedOutput, error) {
	u := authn.User(ctx)
	fsys := publishFS{files.HomeFS(ctx, a.Homes, u.ID, folder)}
	contents, err := workflow.Read(fsys)
	if err != nil {
		return nil, folderError(err)
	}
	repo := repository(u.ID, contents.Name)
	if b.Tag != "" {
		// The tag is nebi's hash of the files: checked before anything
		// leaves, so a folder changed since its preview sends nothing.
		p, err := oci.Preview(fsys, oci.DefaultLimits)
		if err != nil {
			return nil, folderError(err)
		}
		if p.Tag != b.Tag {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowChangedSincePreview))
		}
	}
	var m oci.Manifest
	if b.Plan != "" {
		m, err = a.Bundles.PublishPlan(ctx, repo, fsys, b.Plan)
	} else {
		m, err = a.Bundles.Publish(ctx, repo, fsys)
	}
	changes := b.Changes
	if err != nil {
		if errors.Is(err, oci.ErrChanged) {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowChangedSincePreview))
		}
		if p := folderProblem(err); p != nil {
			return nil, p
		}
		slog.Error("push workflow bundle", "workflow", contents.Name, "err", err)
		return nil, problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgWorkflowPushFailed))
	}
	w := model.Workflow{Publisher: u.ID, Name: contents.Name, Description: contents.Description}
	v, err := a.DB.Workflows().Publish(ctx, authn.Actor(ctx), w,
		model.WorkflowVersion{Repository: m.Ref.Repository, Digest: m.Ref.Digest, Tag: m.Ref.Tag, Changes: changes})
	var invalid *model.ValidationError
	switch {
	case errors.Is(err, store.ErrUnchanged):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowUnchanged))
	case errors.Is(err, store.ErrConflict):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowPublishing))
	case errors.As(err, &invalid):
		return nil, problem.Invalid(err)
	case err != nil:
		return nil, problem.Internal("record workflow version", err)
	}
	saved, err := a.DB.Workflows().Get(ctx, v.WorkflowID)
	if err != nil {
		return nil, problem.Internal("read workflow", err)
	}
	return &publishedOutput{Body: Published{Workflow: view(saved), Version: versionView(v)}}, nil
}

// folderError is the answer to a folder that cannot be read or is not a
// workflow folder.
func folderError(err error) error {
	if p := folderProblem(err); p != nil {
		return p
	}
	return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, err.Error()))
}

// folderProblem is the answer to a known failure reading the folder; nil
// for any other error.
func folderProblem(err error) error {
	var cred *credentialError
	var nb *notebookError
	switch {
	case errors.As(err, &cred):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowCredentialFile, cred.path))
	case errors.As(err, &nb):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNotebook, nb.path))
	case errors.Is(err, files.ErrHomeStarting):
		return homeStarting()
	case errors.Is(err, files.ErrFolderTooLarge), errors.Is(err, files.ErrTooLarge), errors.Is(err, oci.ErrTooLarge):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, "it holds too many files, or too large ones"))
	case errors.Is(err, oci.ErrInvalid):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, err.Error()))
	case errors.Is(err, fs.ErrNotExist):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowFolderInvalid, "it is not in your home"))
	}
	return nil
}

func view(w model.Workflow) WorkflowView {
	return WorkflowView{ID: w.ID, Name: w.Name, Description: w.Description, Publisher: w.Publisher, Latest: w.Latest, UpdatedAt: w.UpdatedAt.UTC()}
}

func versionView(v model.WorkflowVersion) VersionView {
	return VersionView{Version: v.Version, Repository: v.Repository, Digest: v.Digest, Tag: v.Tag, Ref: v.Ref(), Changes: v.Changes, PublishedAt: v.PublishedAt.UTC()}
}

// publishFS is a folder as it is published: a file that usually holds
// credentials cannot be opened (credentialError), so the push fails
// rather than send it, and a notebook reads without its outputs. Only
// files the push opens are checked, so one the folder's .gitignore leaves
// out is no obstacle.
type publishFS struct{ fsys fs.FS }

type credentialError struct{ path string }

func (e *credentialError) Error() string { return e.path + " usually holds credentials" }

type notebookError struct{ path string }

func (e *notebookError) Error() string { return e.path + " is not a notebook" }

func (p publishFS) Open(name string) (fs.File, error) {
	if credentialFile(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: &credentialError{path: name}}
	}
	f, err := p.fsys.Open(name)
	if err != nil || !isNotebook(name) {
		return f, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return p.fsys.Open(name)
	}
	nb, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if nb, err = withoutOutputs(nb); err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: &notebookError{path: name}}
	}
	return &memFile{Reader: bytes.NewReader(nb), info: sizedInfo{info, int64(len(nb))}}, nil
}

// ReadDir lists a folder; a notebook's size is its size without outputs,
// the size it reads at.
func (p publishFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(p.fsys, name)
	for i, e := range entries {
		if !e.IsDir() && isNotebook(e.Name()) {
			entries[i] = notebookEntry{DirEntry: e, fsys: p, path: path.Join(name, e.Name())}
		}
	}
	return entries, err
}

func (p publishFS) Stat(name string) (fs.FileInfo, error) {
	f, err := p.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

type notebookEntry struct {
	fs.DirEntry
	fsys publishFS
	path string
}

func (e notebookEntry) Info() (fs.FileInfo, error) { return e.fsys.Stat(e.path) }

type memFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *memFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *memFile) Close() error               { return nil }

type sizedInfo struct {
	fs.FileInfo
	size int64
}

func (i sizedInfo) Size() int64 { return i.size }

// credentialFile says whether the file at p is one that usually holds
// credentials: dotenv files, private keys and keystores, and the config
// files of tools that keep tokens or passwords.
func credentialFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	switch base {
	case ".env.example", ".env.sample", ".env.template", ".env.dist":
		return false
	case ".env", ".netrc", "_netrc", ".pgpass", ".pypirc", ".npmrc", ".git-credentials", ".dockercfg",
		"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials.json", "client_secret.json",
		".renviron", "token.json", "token.pickle", ".s3cfg", ".boto", "rclone.conf", "secrets.toml",
		".databrickscfg", "service-account.json", "service_account.json":
		return true
	}
	if strings.HasPrefix(base, ".env.") {
		return true
	}
	switch path.Ext(base) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".ppk":
		return true
	}
	for _, dir := range strings.Split(path.Dir(p), "/") {
		if dir == ".ssh" || dir == ".gnupg" {
			// Everything in these folders is a key, or says where one opens.
			return true
		}
	}
	dir := path.Base(path.Dir(p))
	return dir == ".aws" && base == "credentials" || dir == ".docker" && base == "config.json" || dir == ".kube" && base == "config"
}

// withoutOutputs is the notebook nb with every code cell's outputs and
// execution count cleared, every cell's attachments removed, and the
// notebook's saved widget state removed: each may hold data or printed
// tokens of the publisher's. The code and every other field are kept.
func withoutOutputs(nb []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(nb, &doc); err != nil {
		return nil, err
	}
	var cells []map[string]json.RawMessage
	if err := json.Unmarshal(doc["cells"], &cells); err != nil {
		return nil, err
	}
	for _, c := range cells {
		delete(c, "attachments")
		if string(c["cell_type"]) == `"code"` {
			c["outputs"], c["execution_count"] = json.RawMessage(`[]`), json.RawMessage(`null`)
		}
	}
	b, err := json.Marshal(cells)
	if err != nil {
		return nil, err
	}
	doc["cells"] = b
	if meta, ok := doc["metadata"]; ok {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, err
		}
		delete(m, "widgets")
		if doc["metadata"], err = json.Marshal(m); err != nil {
			return nil, err
		}
	}
	return json.Marshal(doc)
}

// isNotebook says whether the file at p is a Jupyter notebook, whatever the
// case of its extension.
func isNotebook(p string) bool { return strings.EqualFold(path.Ext(p), ".ipynb") }
