package workflows

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// archiveSlots is how many installs and moves may pull a bundle at once,
// in this gateway: another is 503 until one ends.
const archiveSlots = 4

// slots is the API's archive slots, made on first use.
func (a *API) slots() chan struct{} {
	a.slotsOnce.Do(func() { a.archives = make(chan struct{}, archiveSlots) })
	return a.archives
}

// InstallsFolder is the folder of a home that installed workflows go to,
// one folder per workflow and version: Workflows/<name>/v<N>.
const InstallsFolder = "Workflows"

// installFolder is where version v of workflow w goes in a home.
func installFolder(w model.Workflow, v int64) string {
	return path.Join(InstallsFolder, w.Name, "v"+strconv.FormatInt(v, 10))
}

// freeFolder is the folder version v of workflow w is unpacked into in
// person's home: Workflows/<name>/v<N>, or, when that is there already,
// Workflows/<name>/v<N>-<tag digits>. A version's files never go into, or
// run from, a folder already there: its files may be anyone's (another
// workflow of the same name, or code of an earlier version that ran as the
// person). Both there is 409. The bundle is not fetched before a folder is
// found.
func (a *API) freeFolder(ctx context.Context, person string, w model.Workflow, v model.WorkflowVersion) (string, error) {
	base := installFolder(w, v.Version)
	for _, dir := range []string{base, base + "-" + strings.TrimPrefix(v.Tag, "sha-")} {
		_, err := a.Homes.List(ctx, person, dir)
		switch {
		case errors.Is(err, files.ErrNotFound):
			return dir, nil
		case errors.Is(err, files.ErrHomeStarting):
			return "", homeStarting()
		case err != nil:
			return "", problem.Internal("check workflow folder", err)
		}
	}
	return "", problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowInstalledAt, base))
}

// ScheduleBody is the installer's own schedule.
type ScheduleBody struct {
	Cron     string `json:"cron" maxLength:"256"`
	TimeZone string `json:"timeZone" maxLength:"64"`
}

type installInput struct {
	ID string `path:"id" pattern:"^[A-Za-z0-9-]{1,64}$" doc:"The workflow's id"`
	// A pointer makes the body optional.
	Body *struct {
		Version     int64             `json:"version,omitempty" minimum:"1" doc:"The version to install; default the newest"`
		DisplayName string            `json:"displayName,omitempty" maxLength:"100" doc:"Your copy's name; default the workflow's"`
		Template    string            `json:"template,omitempty" maxLength:"253" doc:"The template your copy runs on; default one you may use that runs workflows"`
		Schedule    *ScheduleBody     `json:"schedule,omitempty" doc:"When your copy runs, your choice (the publisher's is a suggestion); null or absent runs it only when you ask. It starts paused."`
		Inputs      map[string]string `json:"inputs,omitempty" maxProperties:"32" doc:"Values of the workflow's inputs, by name; one left out keeps the workflow's default, and one without a default must be given"`
		Digest      string            `json:"digest,omitempty" maxLength:"128" doc:"The digest of the version you reviewed; a version with another is refused (409)"`
	}
}

// Installed is the caller's new copy.
type Installed struct {
	Job jobs.JobDetail `json:"job"`
}

func (a *API) registerInstall(api huma.API) {
	huma.Register(api, tagged(huma.Operation{
		OperationID: "installWorkflow", Method: http.MethodPost, Path: "/api/workflows/{id}/install",
		Summary: "Install your own copy of a workflow version as a job (browser session only)",
		Description: "The version's files, pulled by digest and checked, go to your home folder under " +
			"Workflows/<name>/v<N>/, and a job of yours runs its pixi task there: your account, your secrets, your " +
			"connected accounts and your model allowance, never the publisher's. Its code can read and change your " +
			"home folder as any job of yours can, so read the files first (GET /api/workflows/{id}/versions/{version}). " +
			"It gets no variables, secrets or connector calls; your schedule starts paused. A version already in your " +
			"home is 409. A newer version reaches the copy only when you move it.",
		DefaultStatus: http.StatusCreated, Security: authn.SessionOnly,
		Errors: []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadGateway, http.StatusServiceUnavailable},
	}), a.install)
}

// installer checks the caller may install: in the browser, allowed to make
// jobs, on an install with a registry and a home to write.
func (a *API) installer(ctx context.Context) error {
	if err := a.session(ctx); err != nil {
		return err
	}
	if err := a.member(ctx); err != nil {
		return err
	}
	switch {
	case a.Bundles == nil:
		return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgWorkflowNoRegistry))
	case a.Homes == nil || a.Jobs == nil:
		return problem.Unavailable()
	}
	return nil
}

func (a *API) install(ctx context.Context, in *installInput) (*struct{ Body Installed }, error) {
	if err := a.installer(ctx); err != nil {
		return nil, err
	}
	w, err := a.workflow(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	version, display, template := w.Latest, w.Name, ""
	var schedule *model.JobSchedule
	var inputs map[string]string
	digest := ""
	if b := in.Body; b != nil {
		if b.Version != 0 {
			version = b.Version
		}
		if b.DisplayName != "" {
			display = b.DisplayName
		}
		if b.Schedule != nil {
			schedule = &model.JobSchedule{Cron: b.Schedule.Cron, TimeZone: b.Schedule.TimeZone}
		}
		template, inputs, digest = b.Template, b.Inputs, b.Digest
	}
	v, err := a.versionOf(ctx, w.ID, version)
	if err != nil {
		return nil, err
	}
	if err := pinned(v, digest); err != nil {
		return nil, err
	}
	bun, err := a.read(ctx, v)
	if err != nil {
		return nil, err
	}
	params, err := withInputs(&bun.spec, bun.spec.Parameters(), inputs)
	if err != nil {
		return nil, err
	}
	if template, err = a.Jobs.WorkflowTemplate(ctx, template); err != nil {
		return nil, err
	}
	u := authn.User(ctx)
	folder, err := a.freeFolder(ctx, u.ID, w, v)
	if err != nil {
		return nil, err
	}
	detail, err := a.Jobs.CreateInstalled(ctx, jobs.Installing{
		DisplayName: display, Template: template, Folder: folder, Task: bun.spec.Task, Parameters: params, Schedule: schedule,
	}, model.JobInstalled{Workflow: w.ID, Version: v.Version, OnAnswer: bun.spec.HasTrigger(model.WorkflowTriggerAnswer), AskOthers: bun.spec.Access.AskPeople, Model: bun.spec.Model},
		func() error { return a.unpack(ctx, u.ID, folder, bun) },
		func() { a.removeFolder(ctx, u.ID, folder) })
	if err != nil {
		return nil, err
	}
	return &struct{ Body Installed }{Body: Installed{Job: detail}}, nil
}

// withInputs is spec's inputs as job parameters, each default replaced by
// the installer's value when they gave one; a value for an input the
// workflow does not have is refused. Values are checked against their
// types with the job.
func withInputs(spec *model.WorkflowSpec, params []model.JobParameter, values map[string]string) ([]model.JobParameter, error) {
	for name, value := range values {
		i := -1
		for j, p := range params {
			if p.Name == name {
				i = j
			}
		}
		if i < 0 {
			return nil, problem.FieldError("inputs."+name, reasons.MsgWorkflowInputUnknown, name)
		}
		params[i].Default = value
	}
	// An input workflow.yaml gives no default is one the person must fill;
	// one with an empty default is optional, and the trigger fills its own.
	for _, p := range params {
		if p.Default == "" && spec.InstallerFills(p.Name) {
			return nil, problem.FieldError("inputs."+p.Name, reasons.MsgWorkflowInputRequired, p.Name)
		}
	}
	return params, nil
}

// pinned refuses a version other than the one the person reviewed, when
// they name its digest.
func pinned(v model.WorkflowVersion, digest string) error {
	if digest != "" && digest != v.Digest {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowDigestChanged))
	}
	return nil
}

// unpack writes the bundle's files, as the registry serves them and each
// checked against its digest, into the new folder dir of person's home.
// Unpack refuses links, paths that leave the folder and more than the
// bundle's size; a folder already there is never written over.
func (a *API) unpack(ctx context.Context, person, dir string, b bundle) error {
	// Each archive holds up to a bundle's size on the gateway's disk
	// while it is checked: a few at once, for everyone.
	select {
	case a.slots() <- struct{}{}:
		defer func() { <-a.slots() }()
	default:
		return busy()
	}
	var total int64
	for _, f := range b.manifest.Files {
		total += f.Size
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := a.Bundles.Archive(ctx, b.ref, pw)
		// On an error the tar is cut short, so Unpack refuses it whole.
		pw.CloseWithError(err)
	}()
	_, err := a.Homes.Unpack(ctx, person, dir, pr, files.UploadLimits{Bytes: total, Entries: 2*len(b.manifest.Files) + 1}, false)
	pr.CloseWithError(errors.New("unpack ended"))
	switch {
	case errors.Is(err, files.ErrExists):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgWorkflowInstalledAt, dir))
	case errors.Is(err, files.ErrHomeStarting):
		return homeStarting()
	case errors.Is(err, files.ErrNoSpace):
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNoSpace))
	case err != nil:
		slog.Error("unpack workflow bundle", "ref", b.ref.String(), "err", err)
		return problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgWorkflowBundleUnreadable))
	}
	return nil
}

// removeFolder deletes dir of person's home after a failed install; a
// failure is only logged.
func (a *API) removeFolder(ctx context.Context, person, dir string) {
	if err := a.Homes.RemoveFolder(context.WithoutCancel(ctx), person, dir); err != nil {
		slog.Error("remove workflow folder after a failed install", "folder", dir, "err", err)
	}
}
