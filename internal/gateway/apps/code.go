package apps

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/repo"
	"github.com/nebari-dev/javo/internal/store"
)

// CodePath is where people reach, with Git, the code of the apps they may
// edit: /api/code/<owner>/<app>.git/.
const CodePath = "/api/code/"

// Limits of a person's drafts of one app.
const maxDraftsPerPerson = 20

// draftName is what a draft may be called: one path segment.
var draftName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// CodeSignIn is the sign-in in front of Code: a Git client sends its token
// as a Basic password, which becomes a bearer token; one that sends none is
// asked for it, under brand (the install's short name), which Git shows. A
// browser session never counts (its cookie is dropped), so no page can push
// as whoever views it.
func CodeSignIn(brand string, next http.Handler) http.Handler {
	realm := `Basic realm="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(brand) + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("Cookie")
		if _, pass, ok := r.BasicAuth(); ok && pass != "" {
			r.Header.Set("Authorization", "Bearer "+pass)
		}
		if _, ok := authn.BearerToken(r); !ok {
			w.Header().Set("WWW-Authenticate", realm)
			http.Error(w, "sign in with a "+brand+" API token as the password", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Code serves Git over HTTP for the apps whose code Tapas keeps, as the
// signed-in person (a personal token, or the token of their own coding
// agent). Its owner and editors fetch it, and push their own drafts
// (drafts/<their name>/<draft>): never the live version, never another
// person's draft; the owner may remove anyone's. Nobody else reads it, a
// platform admin included, and no app's or job's own token. Every push is
// saved as its pusher.
func (s *Workspaces) Code() http.Handler {
	return repo.Serve(repo.Service{
		Open: func(r *http.Request) (*repo.Repo, error) {
			app, _, err := s.codeTarget(r)
			if err != nil {
				return nil, err
			}
			return loadRepo(r.Context(), s.db, app.ID)
		},
		Push: s.allowPush,
		Save: func(r *http.Request, rp *repo.Repo) error {
			app, _, err := s.codeTarget(r)
			if err != nil {
				return err
			}
			switch err := saveRepo(r.Context(), s.db, authn.Actor(r.Context()), app.ID, rp, nil); {
			case errors.Is(err, store.ErrConflict):
				return errors.New("it changed since you fetched it: fetch, then push again")
			case errors.Is(err, store.ErrRepoTooLarge):
				return errors.New("the app's code would be too large")
			case err != nil:
				return errors.New("the push could not be saved")
			}
			return nil
		},
	})
}

// codeTarget is the app a Git request is for, once the caller may change
// its code, and what allowed them.
func (s *Workspaces) codeTarget(r *http.Request) (*model.App, authz.Decision, error) {
	ctx := r.Context()
	p := authn.User(ctx)
	notFound := &repo.HTTPError{Status: http.StatusNotFound, Text: reasons.Msg(reasons.MsgAppNotFound)}
	if p.ID == "" || p.Anonymous {
		return nil, authz.Decision{}, &repo.HTTPError{Status: http.StatusUnauthorized, Text: reasons.Msg(reasons.MsgSignInRequired)}
	}
	// A person's own token or their own coding agent's: no other app's or
	// job's token, which runs code nobody may have written.
	if authn.ViaAppToken(ctx) && !authn.ViaAgentToken(ctx) && !authn.Trusted(ctx) {
		return nil, authz.Decision{}, &repo.HTTPError{Status: http.StatusForbidden, Text: reasons.Msg(reasons.MsgAgentBrowserOnly)}
	}
	rest := strings.TrimPrefix(r.URL.Path, CodePath)
	owner, rest, ok1 := strings.Cut(rest, "/")
	name, _, ok2 := strings.Cut(rest, ".git/")
	if !ok1 || !ok2 || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, authz.Decision{}, notFound
	}
	app, err := s.byName(ctx, &nameInput{Name: name, Owner: owner})
	if err != nil {
		return nil, authz.Decision{}, notFound
	}
	t, err := s.db.Templates().Get(ctx, app.Template)
	var tpl *model.Template
	if err == nil {
		tpl = &t
	}
	d := authz.Decide(p, s.rolesOf(p), authz.ActChangeCode, authz.Object{App: app, Template: tpl})
	switch {
	case !d.Allowed && (d.Code == reasons.MsgAppNotFound || d.Code == ""):
		return nil, d, notFound
	case !d.Allowed:
		return nil, d, &repo.HTTPError{Status: http.StatusForbidden, Text: reasons.Msg(d.Code)}
	case p.ID != app.Owner && !slices.Contains(app.Editors, p.ID):
		// Only the team reads the code: a platform admin's rights do not
		// reach what the owner keeps there.
		return nil, d, &repo.HTTPError{Status: http.StatusForbidden, Text: reasons.Msg(reasons.MsgEditorsOnly)}
	case !s.cfg.Editing:
		return nil, d, &repo.HTTPError{Status: http.StatusForbidden, Text: reasons.Msg(reasons.MsgEditingOff)}
	case app.Source == nil || !app.Source.Managed:
		return nil, d, notFound
	}
	return app, d, nil
}

// allowPush lets the owner and the app's editors (codeTarget) push their
// own drafts, within maxDraftsPerPerson, and the owner remove anyone's.
func (s *Workspaces) allowPush(r *http.Request, updates []repo.RefUpdate) error {
	app, _, err := s.codeTarget(r)
	if err != nil {
		return err
	}
	me := authn.User(r.Context()).ID
	own := "drafts/" + me + "/<name>"
	added := 0
	for _, u := range updates {
		author, name, ok := model.ParseDraftRef(u.Name)
		switch {
		case ok && u.New == "" && me == app.Owner:
			// The owner removes anyone's draft.
		case !ok || author != me:
			return errors.New("push only to your own drafts: " + own)
		case !draftName.MatchString(name) || model.CheckGitRef(strings.TrimPrefix(u.Name, "refs/heads/")) != nil:
			return errors.New("name the draft with letters, digits, dots, dashes or underscores: " + own)
		case u.Old == "" && u.New != "":
			added++
		}
	}
	if added == 0 {
		return nil
	}
	drafts, err := s.db.Repos().Drafts(r.Context(), app.ID)
	if err != nil {
		return errors.New("the drafts could not be read")
	}
	for _, dr := range drafts {
		if dr.Author == me {
			added++
		}
	}
	if added > maxDraftsPerPerson {
		return errors.New("you have too many drafts of this app: remove some first")
	}
	return nil
}
