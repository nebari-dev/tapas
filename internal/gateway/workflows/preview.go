package workflows

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workflow"
	"github.com/nebari-dev/javo/internal/workflow/oci"
)

// PreviewFile is one file a publish would send.
type PreviewFile struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest" doc:"sha256:<hex> of the content as it would go out (a notebook without its outputs)"`
	Generated bool   `json:"generated,omitempty" doc:"Written into the published copy from the job: a workflow file the folder lacks (workflow.yaml, SKILL.md, pixi.toml, pixi.lock), or its pixi.toml with a task for the job's command added. Your home is never written."`
	Text      string `json:"text,omitempty" doc:"A generated file's content, but pixi.lock's, to read before publishing"`
}

// Preview is what a publish of a folder would send, read now.
type Preview struct {
	Name        string        `json:"name" doc:"SKILL.md's name: the workflow it publishes to"`
	Description string        `json:"description" doc:"SKILL.md's description"`
	Tag         string        `json:"tag" doc:"The content tag the version would get"`
	Plan        string        `json:"plan" doc:"Names exactly these files: publish with it to send them and nothing else"`
	Files       []PreviewFile `json:"files"`
	Left        []string      `json:"left" doc:"Paths of the folder that would not go out: what .gitignore and [tool.nebi.bundle] leave out, and .git and .pixi (shown as <name>/)"`
	Latest      int64         `json:"latest" doc:"Your workflow of this name's newest version; 0 when this publish would be its first"`
	AgentMade   bool          `json:"agentMade,omitempty" doc:"For a job: a coding agent made it or last changed what it runs, so publishing it needs reviewed"`
	JobVersion  int64         `json:"jobVersion,omitempty" doc:"For a job: its version as read; publish sends it as reviewed for a job a coding agent made"`
	Folder      string        `json:"folder" doc:"The folder read, relative to your home; publish a job with it"`
	Script      string        `json:"script,omitempty" doc:"For a command job: the script its command runs, found in your home"`
	// What the files Tapas writes from the job hold (inspect).
	Secrets          []SecretFound       `json:"secrets,omitempty" doc:"Your secret values in the files Tapas writes from the job: publishing is refused until they move into secrets the job reads"`
	Warnings         []CredentialWarning `json:"warnings,omitempty" doc:"Words of those files that look like credentials; they do not stop the publish"`
	SecretsUnchecked bool                `json:"secretsUnchecked,omitempty" doc:"Some of your secret values could not be looked for yet"`
}

type previewJobInput struct {
	Name   string `path:"name" maxLength:"63"`
	Folder string `query:"folder" maxLength:"4096" doc:"A folder of your home to publish instead of the job's own (the one holding its file, or the script a command job runs)"`
}

type previewFolderInput struct {
	Body struct {
		Folder string `json:"folder" minLength:"1" maxLength:"4096" doc:"The workflow folder, relative to your home"`
	}
}

func (a *API) registerPreview(api huma.API) {
	errs := []int{http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusServiceUnavailable}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "previewJobPublish", Method: http.MethodGet, Path: "/api/jobs/{name}/publish-preview",
		Summary: "What publishing your job's folder would send, without sending anything",
		Description: "The files with their digests, the tag and the paths left out, read now. Publish with its plan " +
			"to send exactly these files: a folder changed since is refused.", Errors: errs,
	}), a.previewJob)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "previewFolderPublish", Method: http.MethodPost, Path: "/api/workflows/publish-preview",
		Summary: "What publishing a folder of your home would send, without sending anything",
		Description: "As GET /api/jobs/{name}/publish-preview, for a folder you name. Browser session only: it reads " +
			"your files to show them to you.",
		Security: authn.SessionOnly, Errors: errs,
	}), a.previewFolder)
}

func (a *API) previewJob(ctx context.Context, in *previewJobInput) (*struct{ Body Preview }, error) {
	if err := a.publisher(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := a.reading(ctx)
	defer cancel()
	src, err := a.jobSource(ctx, in.Name, in.Folder)
	if err != nil {
		return nil, err
	}
	fsys, made, err := a.fsys(ctx, src)
	if err != nil {
		return nil, err
	}
	out, err := a.preview(ctx, fsys, src.folder, made)
	if err != nil {
		return nil, err
	}
	out.Body.AgentMade, out.Body.JobVersion, out.Body.Script = src.job.MadeBy != "", src.job.Version, src.script
	found, err := a.inspect(ctx, fsys, made)
	if err != nil {
		return nil, err
	}
	out.Body.Secrets, out.Body.Warnings, out.Body.SecretsUnchecked = found.secrets, found.warnings, found.unchecked
	return out, nil
}

func (a *API) previewFolder(ctx context.Context, in *previewFolderInput) (*struct{ Body Preview }, error) {
	if err := a.publisher(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := a.reading(ctx)
	defer cancel()
	folder, err := homeFolder(in.Body.Folder)
	if err != nil {
		return nil, err
	}
	return a.preview(ctx, publishFS{files.HomeFS(ctx, a.Homes, authn.User(ctx).ID, folder)}, folder, nil)
}

// preview reads the caller's folder as publish would and says what would go
// out, with the plan that pins it, and what would not.
// made marks the files fsys adds to the folder, which are shown with
// their text.
func (a *API) preview(ctx context.Context, fsys fs.FS, folder string, made map[string]bool) (*struct{ Body Preview }, error) {
	contents, err := workflow.Read(fsys)
	if err != nil {
		return nil, folderError(err)
	}
	p, err := oci.Preview(fsys, oci.DefaultLimits)
	if err != nil {
		return nil, folderError(err)
	}
	out := Preview{Name: contents.Name, Description: contents.Description, Tag: p.Tag, Plan: p.ID, Files: []PreviewFile{}, Left: []string{}, Folder: folder}
	switch cur, err := a.DB.Workflows().ByName(ctx, authn.User(ctx).ID, contents.Name); {
	case err == nil:
		out.Latest = cur.Latest
	case !errors.Is(err, store.ErrNotFound):
		return nil, problem.Internal("read workflow", err)
	}
	kept := map[string]bool{}
	for _, f := range p.Files {
		kept[f.Path] = true
		pf := PreviewFile{Path: f.Path, Size: f.Size, Digest: f.Digest, Generated: made[f.Path]}
		if pf.Generated && f.Path != workflow.PixiLock {
			b, err := fs.ReadFile(fsys, f.Path)
			if err != nil {
				return nil, folderError(err)
			}
			pf.Text = string(b)
		}
		out.Files = append(out.Files, pf)
	}
	// What the walk left out, a pruned folder as <name>/: never entered.
	out.Left = append(out.Left, p.Left...)
	return &struct{ Body Preview }{Body: out}, nil
}

// DefaultReadTimeout bounds reading a folder for a preview when
// Options.ReadTimeout is 0: a listing of the home that does not answer
// ends the preview with WorkflowFolderSlow rather than leaving it pending.
const DefaultReadTimeout = 20 * time.Second

// reading is ctx bounded by the read timeout.
func (a *API) reading(ctx context.Context) (context.Context, context.CancelFunc) {
	d := a.ReadTimeout
	if d <= 0 {
		d = DefaultReadTimeout
	}
	return context.WithTimeout(ctx, d)
}
