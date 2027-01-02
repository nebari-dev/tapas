package apps

import (
	"context"
	"errors"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// directoryLimit is the most people one directory search returns.
const directoryLimit = 10

// accessWords is the plain-words catalog message for each access level.
var accessWords = map[string]reasons.MessageCode{
	model.AccessPrivate:    reasons.MsgAccessPrivate,
	model.AccessRestricted: reasons.MsgAccessRestricted,
	model.AccessSignedIn:   reasons.MsgAccessSignedIn,
	model.AccessPublic:     reasons.MsgAccessPublic,
}

// sharing serves the Sharing tab: reading and changing who may open an app,
// the people and group picker, and the list of apps shared with the caller.
type sharing struct {
	ws         *Workspaces
	people     authn.People
	roles      config.Roles
	urls       config.URLs
	oneHost    bool
	staleAfter time.Duration
	now        func() time.Time
	// searches limits each person's directory searches (DirectoryBurst).
	searches *ratelimit.Buckets
}

// DirectoryBurst directory searches a person may make at once, then one per
// directoryEvery, so nobody can walk the directory prefix by prefix.
const (
	DirectoryBurst = 30
	directoryEvery = time.Second
)

// Person is a person an app is shared with.
type Person struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	// Active is false when the person is gone or has not signed in for
	// identity.staleAfter. Such people are shown, never removed.
	Active bool `json:"active"`
	// Note says why an inactive person is flagged; empty for active people.
	Note string `json:"note,omitempty"`
}

// AccessLevel is one choice of General access with its button text.
type AccessLevel struct {
	Value string `json:"value" enum:"Restricted,SignedIn,Public"`
	Label string `json:"label"`
}

// Group is a group an app is shared with.
type Group struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// SharingView is who may open an app besides its owner.
type SharingView struct {
	Access    string   `json:"access" enum:"Private,Restricted,SignedIn,Public"`
	MaxAccess string   `json:"maxAccess" enum:"Private,Restricted,SignedIn,Public"`
	Users     []Person `json:"users"`
	Groups    []Group  `json:"groups"`
	Link      string   `json:"link"`
	// Levels are the General access choices in order, with their labels.
	Levels []AccessLevel `json:"levels"`
	// TooOpen explains the cap when some level is above MaxAccess; empty otherwise.
	TooOpen string `json:"tooOpen,omitempty"`
	// Exposes says what the people the app is shared with get through it;
	// empty when it cannot be shared.
	Exposes string `json:"exposes,omitempty"`
	// Look is what the owner does before others may open an app that an agent
	// made in a Slack channel, as others get it only as they looked at it.
	// Start: have it start from a copy of its files (lookAtApp). Copy: it
	// does; open it. App: it has no files to copy; open it. What they saw is
	// sent as runs with the change that lets others in. Empty for any other
	// app.
	Look string `json:"look,omitempty" enum:"Start,Copy,App"`
	// Runs names what the owner of such an app sees when they open it now;
	// empty while that does not run.
	Runs string `json:"runs,omitempty"`
	// APIAccess is the app's API access (see Workspace.apiAccess).
	APIAccess string `json:"apiAccess" enum:"None,Read,ReadWrite"`
	// ActsAsOwner says that the app calls the API, or only the model, as its
	// owner, so anyone it is shared with can make it do so; empty when it
	// has neither API access nor model access.
	ActsAsOwner string `json:"actsAsOwner,omitempty"`
}

// accessLevels are the General access choices; Private is "Restricted with nobody".
var accessLevels = []AccessLevel{
	{model.AccessRestricted, reasons.Msg(reasons.MsgAccessLabelRestricted)},
	{model.AccessSignedIn, reasons.Msg(reasons.MsgAccessLabelSignedIn)},
	{model.AccessPublic, reasons.Msg(reasons.MsgAccessLabelPublic)},
}

type sharingOutput struct{ Body SharingView }

type sharingInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the app's owner; default the caller"`
	Body  struct {
		Access string   `json:"access" enum:"Private,Restricted,SignedIn,Public"`
		Users  []string `json:"users" maxItems:"200" doc:"Identity names"`
		Groups []string `json:"groups" maxItems:"50" doc:"Group values as the identity provider reports them"`
		Runs   string   `json:"runs,omitempty" maxLength:"128" doc:"The runs that getSharing answered: an app made in a Slack channel is opened to others only while it still runs that"`
	}
}

// DirectoryPerson is one match in the people picker.
type DirectoryPerson struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
}

type directoryInput struct {
	Q string `query:"q" maxLength:"200"`
}

type directoryOutput struct {
	Body struct {
		People []DirectoryPerson `json:"people"`
		Groups []struct {
			Value string `json:"value"`
		} `json:"groups"`
	}
}

// Owner is who shared an app.
type Owner struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

// SharedApp is an app another person shared with the caller.
type SharedApp struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Template    string `json:"template"`
	Kind        string `json:"kind"`
	Phase       string `json:"phase"`
	URL         string `json:"url"`
	Owner       Owner  `json:"owner"`
	// Via is what granted access: "user", "editor", "group:<value>",
	// "signed-in" or "public".
	Via string `json:"via"`
	// Thumbnail is the app's picture; absent when thumbnails are off.
	Thumbnail *Thumbnail `json:"thumbnail,omitempty"`
	// CreatedAt is when the app was created, as on the owner's own list.
	CreatedAt time.Time `json:"createdAt,omitempty"`
	// AgentPrompt: see Workspace.
	AgentPrompt string `json:"agentPrompt,omitempty"`
}

type sharedOutput struct {
	Body struct {
		Items []SharedApp `json:"items"`
		// Empty is the sentence to show when Items is empty.
		Empty string `json:"empty,omitempty"`
	}
}

func (s *sharing) register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"sharing"}
		op.Errors = append(op.Errors, http.StatusUnauthorized)
		return op
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getSharing", Method: http.MethodGet, Path: "/api/workspaces/{name}/sharing",
		Summary: "Who can open one of the user's apps", Errors: []int{http.StatusNotFound},
	}), func(ctx context.Context, in *nameInput) (*sharingOutput, error) {
		app, err := s.ws.authorized(ctx, in, authz.ActShareApp)
		if err != nil {
			return nil, err
		}
		return s.output(ctx, app)
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setSharing", Method: http.MethodPut, Path: "/api/workspaces/{name}/sharing",
		Summary: "Change who can open one of the user's apps",
		Errors:  []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}), s.set)
	for _, op := range []struct {
		id, method, summary string
		from                string
	}{
		{"lookAtApp", http.MethodPost, "Start an app made in a Slack channel from a copy of its files, for its owner to look at before others may open it", model.NewCopy},
		{"stopLookingAtApp", http.MethodDelete, "Have an app made in a Slack channel run in its folder again", ""},
	} {
		huma.Register(api, tagged(huma.Operation{
			OperationID: op.id, Method: op.method, Path: "/api/workspaces/{name}/sharing/look", Summary: op.summary,
			Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict}, Security: authn.SessionOnly,
		}), func(ctx context.Context, in *nameInput) (*sharingOutput, error) { return s.look(ctx, in, op.from) })
	}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "searchDirectory", Method: http.MethodGet, Path: "/api/directory",
		Summary: "People and the caller's own groups matching a search",
		Errors:  []int{http.StatusForbidden},
	}), s.directory)
	huma.Register(api, tagged(huma.Operation{
		OperationID: "listShared", Method: http.MethodGet, Path: "/api/shared",
		Summary: "Apps other people shared with the user",
	}), s.shared)
	s.registerEditors(api)
}

// template reads the app's template; nil when it is gone.
func (s *sharing) template(ctx context.Context, app *model.App) (*model.Template, error) {
	t, err := s.ws.db.Templates().Get(ctx, app.Template)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, problem.Internal("read template", err)
	}
	return &t, nil
}

// exposes is what sharing app, from t, hands the people it is shared with.
func exposes(app *model.App, t *model.Template) string {
	if model.MadeInChannel(app, t) && app.Source == nil {
		if app.File == "" {
			return reasons.Msg(reasons.MsgShareExposesChannelImage)
		}
		folder := app.Status.Files.Folder
		if folder == "" {
			// Its step has not found it yet, and it cannot be shared before.
			return reasons.Msg(reasons.MsgShareExposesChannelApp, "its own folder")
		}
		return reasons.Msg(reasons.MsgShareExposesChannelApp, "~/"+folder)
	}
	return reasons.Msg(exposesOwn(t))
}

// exposesOwn is exposes for an app that has its owner's files.
func exposesOwn(t *model.Template) reasons.MessageCode {
	switch {
	case t.Spec.Build != nil:
		// The pod serves the built files and never mounts the home.
		return reasons.MsgShareExposesSite
	case model.RunsAnyCode(t):
		return reasons.MsgShareExposesCode
	}
	return reasons.MsgShareExposesApp
}

func (s *sharing) output(ctx context.Context, app *model.App) (*sharingOutput, error) {
	t, err := s.template(ctx, app)
	if err != nil {
		return nil, err
	}
	max := model.MaxSharing(t)
	v := SharingView{
		Access: model.AccessPrivate, MaxAccess: max, Users: []Person{}, Groups: []Group{},
		Link: s.ws.appURL(ctx, app), Levels: accessLevels, APIAccess: model.APIAccessNone,
	}
	if t != nil {
		v.APIAccess = model.APIAccessOf(app, t)
	}
	if max != model.AccessPrivate {
		v.Exposes = exposes(app, t)
	}
	if t != nil && model.MadeInChannel(app, t) {
		v.Runs, v.Look = runs(app), lookAt(app)
	}
	switch {
	case v.APIAccess != model.APIAccessNone:
		v.ActsAsOwner = reasons.Msg(reasons.MsgAPIAccessActsAsOwner)
	case t != nil && model.TokenAccessOf(app, t) == model.APIAccessModel:
		v.ActsAsOwner = reasons.Msg(reasons.MsgModelAccessActsAsOwner)
	}
	if model.AccessRank(max) < model.AccessRank(model.AccessPublic) {
		v.TooOpen = reasons.Msg(reasons.MsgShareTooOpen, reasons.Msg(accessWords[max]))
	}
	if sh := app.Sharing; model.AccessRank(sh.Access) >= 0 {
		v.Access = sh.Access
	}
	for _, id := range app.Sharing.Users {
		p, err := s.person(ctx, id)
		if err != nil {
			return nil, err
		}
		v.Users = append(v.Users, p)
	}
	for _, g := range app.Sharing.Groups {
		v.Groups = append(v.Groups, Group{Value: g, Label: path.Base(g)})
	}
	return &sharingOutput{Body: v}, nil
}

// What SharingView.Look says.
const (
	lookStart = "Start"
	lookCopy  = "Copy"
	lookApp   = "App"
)

// lookAt is SharingView.Look for app, which was made in a Slack channel.
// Empty also for one that others may open already without a copy, as an
// earlier version left it: it starts only once it is its owner's alone.
func lookAt(app *model.App) string {
	switch {
	case app.File == "" || app.Source != nil:
		return lookApp
	case !app.Sharing.OwnerOnly():
		return ""
	case app.FixedFiles == model.NewCopy:
		return lookCopy
	}
	return lookStart
}

// runs names what app runs for its owner to look at: its settings and the
// copy of its files. Empty while it does not run, or runs what it was before
// its last change, or runs in its folder, which its agent goes on changing.
func runs(app *model.App) string {
	if app.Status.Phase != "Running" || app.Status.ObservedVersion != app.Version ||
		lookAt(app) != lookApp && (lookAt(app) != lookCopy || app.Status.Files.Copy == "") {
		return ""
	}
	return strconv.FormatInt(app.Version, 10) + "-" + app.Status.Files.Copy
}

// fixedFor is the copy of its files that app, made in a Slack channel from
// t, runs from once next lets others open it: what its owner saw, which
// runs says (SharingView.Runs). It refuses when that is not what runs now.
func (s *sharing) fixedFor(ctx context.Context, app *model.App, t *model.Template, next model.Sharing, seen string) (string, error) {
	now := runs(app)
	switch look := lookAt(app); {
	case look == "":
		return "", problem.New(http.StatusConflict, reasons.Msg(reasons.MsgShareChannelTakeBack))
	case look == lookStart:
		return "", problem.New(http.StatusConflict, reasons.Msg(reasons.MsgShareChannelLookFirst))
	case now == "":
		return "", problem.New(http.StatusConflict, reasons.Msg(reasons.MsgShareChannelNotRunning))
	case seen != now:
		return "", problem.New(http.StatusConflict, reasons.Msg(reasons.MsgShareChannelChanged))
	}
	shared := *app
	shared.Sharing, shared.FixedFiles = next, app.Status.Files.Copy
	if err := s.ws.channelAppProblem(ctx, &shared, t); err != nil {
		return "", err
	}
	return shared.FixedFiles, nil
}

// look has an app made in a Slack channel start from what from says
// (App.FixedFiles): a new copy of its files, or its folder. Only its owner
// opens it, so nobody else sees that.
func (s *sharing) look(ctx context.Context, in *nameInput, from string) (*sharingOutput, error) {
	if authn.NoTokens(ctx) != nil {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgShareChannelSessionOnly))
	}
	app, err := s.ws.authorizedEdit(ctx, in, authz.ActShareApp)
	if err != nil {
		return nil, err
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return nil, err
	}
	if t == nil || !model.MadeInChannel(app, t) || lookAt(app) == lookApp {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgShareNoLook))
	}
	if lookAt(app) == "" {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgShareChannelTakeBack))
	}
	if from != "" && app.Paused && app.Held(s.now()) {
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgRestoreHeld))
	}
	saved, err := s.ws.updateApp(ctx, app, func(a *model.App) {
		a.FixedFiles = from
		if from != "" {
			a.Paused, a.StoppedByAdmin = false, false
		}
	})
	if err != nil {
		return nil, err
	}
	return s.output(ctx, saved)
}

// person describes one shared-with Identity; a deleted one shows by id and
// inactive. Any other read error fails the request, so an API hiccup never
// makes active people look gone.
func (s *sharing) person(ctx context.Context, id string) (Person, error) {
	ident, err := s.people.ByName(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return Person{ID: id, DisplayName: id, Note: reasons.Msg(reasons.MsgPersonInactive)}, nil
	case err != nil:
		return Person{}, problem.Internal("read identity", err)
	}
	p := Person{
		ID: id, DisplayName: displayName(ident), Email: ident.Email,
		Active: s.staleAfter <= 0 || s.now().Sub(ident.LastLoginAt) < s.staleAfter,
	}
	if !p.Active {
		p.Note = reasons.Msg(reasons.MsgPersonInactive)
	}
	return p, nil
}

func displayName(p model.Person) string {
	for _, n := range []string{p.DisplayName, p.Username, p.Name} {
		if n != "" {
			return n
		}
	}
	return ""
}

func (s *sharing) set(ctx context.Context, in *sharingInput) (*sharingOutput, error) {
	app, err := s.ws.authorizedEdit(ctx, &nameInput{Name: in.Name, Owner: in.Owner}, authz.ActShareApp)
	if err != nil {
		return nil, err
	}
	t, err := s.template(ctx, app)
	if err != nil {
		return nil, err
	}
	max := model.MaxSharing(t)
	b := in.Body
	var errs []problem.Field
	if model.AccessRank(b.Access) > model.AccessRank(max) {
		errs = append(errs, problem.Field{Name: "access", Msg: reasons.Msg(reasons.MsgShareTooOpen, reasons.Msg(accessWords[max]))})
	} else if b.Access != model.AccessPrivate && !s.urls.AppsOnOtherHost() && !s.oneHost {
		// An app on the UI host can act through the viewer's UI session.
		errs = append(errs, problem.Field{Name: "access", Msg: reasons.Msg(reasons.MsgShareNeedsAppsHost)})
	}
	for i, id := range b.Users {
		if _, err := s.people.ByName(ctx, id); errors.Is(err, store.ErrNotFound) {
			errs = append(errs, problem.Field{Name: "users[" + strconv.Itoa(i) + "]", Msg: reasons.Msg(reasons.MsgShareTargetUnknown, id)})
		} else if err != nil {
			return nil, problem.Internal("read identity", err)
		}
	}
	if len(errs) > 0 {
		return nil, problem.Fields(errs...)
	}

	next := model.Sharing{Access: b.Access}
	if b.Access != model.AccessPrivate {
		next.Users, next.Groups = dedupe(b.Users), dedupe(b.Groups)
	}
	if p := authn.User(ctx); next.WiderThan(app.Sharing) {
		if d := authz.Decide(p, authz.RolesOf(p, s.roles), authz.ActWidenSharing, authz.Object{App: app}); !d.Allowed {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(d.Code))
		}
		// Everyone an app with model access reaches spends as its owner, so
		// no app's token (a trusted agent's included) widens who that is.
		if app.ModelAccess && authn.ViaAppToken(ctx) {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgModelAccessShareOwnerOnly))
		}
	}
	fixed := app.FixedFiles
	if !next.OwnerOnly() && next.WiderThan(app.Sharing) && t != nil && model.MadeInChannel(app, t) {
		// A Trusted agent's token is no person who looked at it.
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgShareChannelSessionOnly))
		}
		if fixed == "" || fixed == model.NewCopy {
			if fixed, err = s.fixedFor(ctx, app, t, next, b.Runs); err != nil {
				return nil, err
			}
		}
	}
	saved, err := s.ws.updateApp(ctx, app, func(a *model.App) { a.Sharing, a.FixedFiles = next, fixed })
	if err != nil {
		return nil, err
	}
	return s.output(ctx, saved)
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// directory answers the people who can share an app: members, in the
// browser or with a personal token.
func (s *sharing) directory(ctx context.Context, in *directoryInput) (*directoryOutput, error) {
	if err := s.ws.mayCreate(authn.User(ctx)); err != nil {
		return nil, err
	}
	if authn.NoAppTokens(ctx) != nil {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentBrowserOnly))
	}
	out := &directoryOutput{}
	out.Body.People = []DirectoryPerson{}
	out.Body.Groups = []struct {
		Value string `json:"value"`
	}{}
	q := strings.TrimSpace(in.Q)
	if len(q) < store.MinSearchLen {
		return out, nil
	}
	if wait, ok := s.searches.Take(ratelimit.Bucket{Key: authn.User(ctx).ID, Spec: ratelimit.Spec{Every: directoryEvery, Burst: DirectoryBurst}}); !ok {
		return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgTooManySearches)).
			WithHeader("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	}
	found, err := s.people.Search(ctx, q, directoryLimit)
	if err != nil {
		return nil, problem.Internal("search identities", err)
	}
	for _, id := range found {
		out.Body.People = append(out.Body.People, DirectoryPerson{ID: id.Name, DisplayName: displayName(id), Email: id.Email})
	}
	// Only the caller's own groups are searchable, so the directory never
	// lists a group the caller is not in.
	for _, g := range authn.User(ctx).Groups {
		if strings.Contains(strings.ToLower(g), strings.ToLower(q)) {
			out.Body.Groups = append(out.Body.Groups, struct {
				Value string `json:"value"`
			}{g})
		}
	}
	return out, nil
}

// shared lists the apps other people shared with the caller: by name, by
// group, with everyone signed in or with anyone who has the link. Apps the
// caller opens only by admin rights are not listed.
func (s *sharing) shared(ctx context.Context, in *previewsInput) (*sharedOutput, error) {
	p := authn.User(ctx)
	apps, err := s.ws.db.Apps().ListShared(ctx, p.ID, p.Groups, in.Previews) // newest first
	if err != nil {
		return nil, problem.Internal("list workspaces", err)
	}
	API, err := s.ws.Templates(ctx)
	if err != nil {
		return nil, err
	}
	roles, origin := authz.RolesOf(p, s.roles), s.ws.Origin()
	out := &sharedOutput{}
	out.Body.Items = []SharedApp{}
	for i := range apps {
		app := &apps[i]
		parent, err := s.ws.db.Apps().ParentOf(ctx, app)
		if err != nil {
			return nil, problem.Internal("read the parent of a preview", err)
		}
		d, refusal := authz.OpenOn(p, roles, authz.Object{App: app, Parent: parent, Template: API[app.Template]}, origin)
		if !d.Allowed || refusal != "" || !sharedVia(d.Via) {
			continue
		}
		owner := Owner{ID: app.Owner, DisplayName: app.Owner}
		switch id, err := s.people.ByName(ctx, app.Owner); {
		case err == nil:
			owner.DisplayName = displayName(id)
		case !errors.Is(err, store.ErrNotFound):
			return nil, problem.Internal("read identity", err)
		}
		v := s.ws.View(ctx, app, API)
		out.Body.Items = append(out.Body.Items, SharedApp{
			Name: v.Name, DisplayName: v.DisplayName, Template: v.Template, Kind: v.Kind, Phase: v.Phase,
			URL: v.URL, Owner: owner, Via: d.Via, Thumbnail: v.Thumbnail, CreatedAt: v.CreatedAt,
			AgentPrompt: v.AgentPrompt,
		})
	}
	if len(out.Body.Items) == 0 {
		out.Body.Empty = reasons.Msg(reasons.MsgNothingShared)
	}
	return out, nil
}

// sharedVia is true when an open decision came from the app's sharing, not
// from being its owner or an admin.
func sharedVia(via string) bool {
	return via == "user" || via == "editor" || via == "signed-in" || via == "public" || strings.HasPrefix(via, "group:")
}
