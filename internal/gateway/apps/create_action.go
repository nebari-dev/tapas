package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// createAction is the catalog action create-app: an agent proposes a new
// app for the person, and the person approves it in the browser, where it
// is created through createFor, the path of POST /api/workspaces: the same
// checks, limits, naming and audit. Planning runs those checks as the
// proposer's person and stores nothing. The plan pins what it shows: the
// app's short name as its target, the name as given, the size, and the
// coding agent that proposed it, whose app it then is (model.App.MadeBy),
// as one it created itself would be.
type createAction struct{ s *Workspaces }

// The params of a create-app proposal; name and agent are Tapas's, pinned
// when it is planned.
const (
	createTemplate = "template"
	createFile     = "file"
	createSize     = "size"
	createCommand  = "command"
	createName     = "name"
	createAgent    = "agent"
	createAgentID  = "agentId"
	createDigest   = "templateDigest"
	createConfined = "confined"
)

func (createAction) Info() actions.Info {
	return actions.Info{
		ID:      actions.CreateApp,
		Summary: reasons.Msg(reasons.MsgActionCreateAppInfo),
		Params: []actions.Param{
			{Name: createTemplate, Doc: "The template's name, from GET /api/templates"},
			{Name: createFile, Doc: "The file the template opens, from the home folder, for a template with fileExtensions; with files, a path among them (default the only one the template opens)"},
			{Name: createFiles, Doc: "The app's files, when they are not in the home yet: a JSON object of each path in the app's new folder deploys/<short name> to its text. Written there once the person approves"},
			{Name: createFilesBase64, Doc: "As files, for binary files: each path to its content in base64"},
			{Name: createSize, Doc: "One of the names from GET /api/sizes; default the default size"},
			{Name: createCommand, Doc: "The command line, for a template whose userCommand is Optional or Required"},
		},
		Hidden: true,
	}
}

// request is the create p asks for, named name, for the coding agent agent
// ("" for none).
func (createAction) request(p actions.Proposal, name, agent string) appRequest {
	return appRequest{displayName: name, template: p.Params[createTemplate], file: p.Params[createFile],
		size: p.Params[createSize], launch: launch{command: p.Params[createCommand]}, madeBy: agent, confined: p.Params[createConfined] != ""}
}

// mayPropose refuses a proposal for another person, and one with an app's
// or job's own token that may not create apps (a coding agent with deploy
// rights may, within its limits).
func mayPropose(ctx context.Context, p actions.Proposal) error {
	if p.Owner != "" && p.Owner != authn.User(ctx).ID {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCreateAppOwnOnly))
	}
	if authn.NoAppTokensExceptAgents(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgWorkloadTokenReadOnly))
	}
	return nil
}

// Plan checks the app p asks for as a create would (template, name, file,
// command, size, the limits) and that its name is free, as the person who
// proposes it, and creates nothing. The target is the app's name as shown.
func (a createAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error) {
	if err := mayPropose(ctx, p); err != nil {
		return actions.Planned{}, err
	}
	s, u := a.s, authn.User(ctx)
	b := a.request(p, p.Target, authn.Actor(ctx).Agent)
	fs, folder, err := a.files(ctx, p, &b)
	if err != nil {
		return actions.Planned{}, err
	}
	app, err := a.check(ctx, b)
	if err != nil {
		return actions.Planned{}, err
	}
	// An app's or job's token may not list the home, so it is not told what
	// is there: approving refuses a folder that exists.
	if fs != nil && authn.NoAppTokens(ctx) == nil && s.folderTaken(ctx, app.Namespace, u.ID, folder) {
		return actions.Planned{}, problem.FieldError(createFiles, reasons.MsgCreateAppFolderTaken, folder)
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	if err != nil {
		return actions.Planned{}, problem.Internal("read template", err)
	}
	tpl := t.Spec.DisplayName
	if tpl == "" {
		tpl = t.Name
	}
	digest, err := templateDigest(&t)
	if err != nil {
		return actions.Planned{}, problem.Internal("digest template", err)
	}
	agentID := ""
	if b.madeBy != "" {
		// Actor.Agent is set only for a coding agent's own app token.
		tok, _ := authn.APIToken(ctx)
		maker, err := s.db.Apps().GetByObjectName(ctx, tok.App.Name)
		if err != nil {
			return actions.Planned{}, problem.Internal("read the proposing agent", err)
		}
		agentID = maker.ID
	}
	pinned := actions.Proposal{Action: p.Action, Target: app.Name, Owner: u.ID, Params: map[string]string{
		createTemplate: app.Template, createName: b.displayName, createDigest: digest,
	}}
	changes := []actions.Change{{Field: "app", To: b.displayName}, {Field: "template", To: tpl}}
	if app.Confined != "" {
		pinned.Params[createConfined] = app.Confined
	}
	if fs != nil {
		fs.pin(pinned.Params, folder)
		// The content is kept apart from the plan, once it is stored.
		digest, content := pinned.Params[createFilesDigest], fs.content()
		if !plans.WhenStored(ctx, func(id string, err error) error {
			if err != nil {
				return nil
			}
			return s.db.Plans().PutFiles(ctx, id, digest, content)
		}) {
			return actions.Planned{}, problem.Unavailable()
		}
		changes = append(changes, actions.Change{Field: createFolder, To: folder}, actions.Change{Field: createFiles, To: fs.words()})
	}
	for _, v := range []struct{ param, field, value string }{
		{createFile, "file", app.File}, {createCommand, "command", app.Command}, {createSize, "size", app.Size},
		{createAgent, "", b.madeBy}, {createAgentID, "", agentID}, {"", "credentials", credentialWords(app, &t)},
	} {
		if v.value == "" {
			continue
		}
		if v.param != "" {
			pinned.Params[v.param] = v.value
		}
		if v.field != "" {
			changes = append(changes, actions.Change{Field: v.field, To: v.value})
		}
	}
	return actions.Planned{Proposal: pinned, TargetName: b.displayName, Changes: changes,
		Summary: reasons.Msg(reasons.MsgActionCreateApp, b.displayName, tpl)}, nil
}

// check is every check a create of b makes (planCreate), that its name is
// free and that one more app is within the limits, as the person in ctx,
// creating nothing; it returns the app b would make.
func (a createAction) check(ctx context.Context, b appRequest) (*model.App, error) {
	s, u := a.s, authn.User(ctx)
	app, _, err := s.planCreate(ctx, u, b)
	if err != nil {
		return nil, err
	}
	if err := s.nameFree(ctx, u, b.displayName); err != nil {
		return nil, err
	}
	if err := s.db.Apps().Room(ctx, u.ID); err != nil {
		return nil, problem.Internal("count apps", err)
	}
	return app, nil
}

// files reads the files a proposal p carries, with the folder they go to,
// within the limits of a folder upload, and points b's file at the one the
// app opens there; nil when p carries none.
func (a createAction) files(ctx context.Context, p actions.Proposal, b *appRequest) (*appFiles, string, error) {
	if p.Params[createFiles] == "" && p.Params[createFilesBase64] == "" {
		return nil, "", nil
	}
	if a.s.homes == nil || a.s.cfg.Folders == nil {
		return nil, "", problem.Unavailable()
	}
	// A locked agent's files would land outside its folders, where the
	// app it gets (locked as it is) could not read them.
	if b.madeBy != "" && a.s.cfg.Run.LockAgents {
		return nil, "", problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgCreateAppFilesLockedAgent))
	}
	name, err := naming.WorkspaceName(p.Target)
	if err != nil {
		return nil, "", problem.FieldError("displayName", reasons.MsgNameNeedsLetter)
	}
	folder := filesFolder(name)
	fs, err := parseFiles(p.Params, folder)
	if err != nil {
		return nil, "", err
	}
	if err := fs.within(a.s.cfg.Folders.Upload); err != nil {
		return nil, "", err
	}
	var exts []string
	if t, err := a.s.db.Templates().Get(ctx, b.template); err == nil {
		exts = t.Spec.FileExtensions
	}
	entry, err := fs.entry(b.file, exts)
	if err != nil {
		return nil, "", err
	}
	b.file = path.Join(folder, entry)
	return fs, folder, nil
}

// credentialWords says what app, on t, gets that acts as its owner (an API
// token, their Nebi token, a model key), one after another; "" for nothing.
// Whoever proposes the app, the person reads it before approving.
func credentialWords(app *model.App, t *model.Template) string {
	var out []string
	switch model.APIAccessOf(app, t) {
	case model.APIAccessRead:
		out = append(out, reasons.Msg(reasons.MsgCreateAppAPIToken, "read only"))
	case model.APIAccessReadWrite:
		out = append(out, reasons.Msg(reasons.MsgCreateAppAPIToken, "read and write"))
	}
	if model.NebiTokenFor(app, t) {
		out = append(out, reasons.Msg(reasons.MsgCreateAppNebiToken))
	}
	if t.Spec.AgentModel {
		out = append(out, reasons.Msg(reasons.MsgCreateAppModelKey))
	}
	return strings.Join(out, "; ")
}

// templateDigest names the content of t, so a plan approved after the
// template changed is refused: the person approved what it was then.
func templateDigest(t *model.Template) (string, error) {
	b, err := json.Marshal(t.Spec)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Apply creates the approved app as the person approving it, in their
// browser session, through createFor: every check again, and the coding
// agent that proposed it as pinned then. The template must be as it was
// when planned, and the proposing agent the same app (by its id), still
// there.
func (a createAction) Apply(ctx context.Context, p actions.Proposal) error {
	if err := mayPropose(ctx, p); err != nil {
		return err
	}
	s, u := a.s, authn.User(ctx)
	switch t, err := s.db.Templates().Get(ctx, p.Params[createTemplate]); {
	case errors.Is(err, store.ErrNotFound):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgCreateAppTemplateChanged, p.Params[createTemplate]))
	case err != nil:
		return problem.Internal("read template", err)
	default:
		if d, err := templateDigest(&t); err != nil || d != p.Params[createDigest] {
			return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgCreateAppTemplateChanged, t.Name))
		}
	}
	if agent := p.Params[createAgent]; agent != "" {
		maker, err := s.db.Apps().GetByOwnerName(ctx, u.ID, agent)
		switch {
		case errors.Is(err, store.ErrNotFound), err == nil && (!maker.DeletedAt.IsZero() || maker.ID != p.Params[createAgentID]):
			return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgCreateAppAgentChanged, agent))
		case err != nil:
			return problem.Internal("read the proposing agent", err)
		}
	}
	b := a.request(p, p.Params[createName], p.Params[createAgent])
	fs, ok, err := s.storedFilesOf(ctx, plans.ApplyingID(ctx), p)
	switch {
	case err != nil:
		return err
	case !ok:
		_, err := s.createFor(ctx, u, b)
		return err
	}
	return a.applyWithFiles(ctx, b, fs, p.Params[createFolder])
}

// applyWithFiles writes fs to the new folder of the person's home and
// creates the app b on them: the create's checks first, so nothing is
// written for an app that cannot be made, then the files through the path
// of a folder upload (its limits, all or nothing, never over a folder that
// is there, audited as file.upload), then the create. A create that fails
// then says where the files are.
func (a createAction) applyWithFiles(ctx context.Context, b appRequest, fs *appFiles, folder string) error {
	s, u := a.s, authn.User(ctx)
	if s.homes == nil || s.cfg.Folders == nil {
		return problem.Unavailable()
	}
	app, err := a.check(ctx, b)
	if err != nil {
		return err
	}
	// A plan that fails cannot be approved again: wait for a home whose
	// file pod is starting, as making an app editable does.
	if err := s.homeOpen(files.WithNamespace(ctx, app.Namespace), u.ID, folder); err != nil {
		return err
	}
	if s.folderTaken(ctx, app.Namespace, u.ID, folder) {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgCreateAppFolderTaken, folder))
	}
	archive, err := fs.archive()
	if err != nil {
		return problem.Internal("pack the app's files", err)
	}
	if _, err := s.cfg.Folders.WriteFolder(ctx, s.homes, app.Namespace, folder, archive, false); err != nil {
		return err
	}
	if _, err := s.createFor(ctx, u, b); err != nil {
		return filesKept(folder, err)
	}
	return nil
}

// PlanAudit names the app a plan creates in the audit log, by its short name.
func (createAction) PlanAudit(p actions.Proposal) plans.Audit {
	return plans.Audit{Kind: "app", Name: p.Target, Owner: p.Owner}
}
