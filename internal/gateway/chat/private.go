package chat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/confine"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/store"
)

// PrivateRoute is where a chat app says that pi is about to use what the
// gateway does not see it use (pod/files/agents/chat-open.mjs).
const PrivateRoute = Route + "/private"

// privately is what an app may say it uses, and what its person is told.
// The app does not word it: it may be the agent that asks.
var privately = map[string]string{"files": "your files", "tools": "a tool of your own"}

type privateInput struct {
	Body struct {
		What string `json:"what" enum:"files,tools" doc:"files: the home folder outside the project; tools: a tool the platform does not provide"`
	}
}

func (a *API) registerPrivate(api huma.API, tags []string) {
	huma.Register(api, huma.Operation{
		OperationID: "chatUsesPrivate", Method: http.MethodPost, Path: PrivateRoute,
		Summary: "Say that the chat app is about to use something private", Tags: tags, DefaultStatus: http.StatusNoContent,
		Description: "For a chat app's own token. The answers it is writing in a Slack channel go on in the person's direct messages " +
			"from here, for good. Once this is answered, the app may go ahead.",
	}, func(ctx context.Context, in *privateInput) (*struct{}, error) {
		tok, ok := authn.APIToken(ctx)
		if !ok || tok.App == nil {
			return nil, nil // no app of theirs asks
		}
		if err := a.DB.OpenRuns().Private(ctx, store.OpenRunApp(tok.App.Namespace, tok.App.Name), privately[in.Body.What], time.Now()); err != nil {
			return nil, problem.Internal("marking a run private", err)
		}
		return nil, nil
	})
}

// OpenRoute is where a chat app whose answer others read asks which folders
// of the home its shell may open for the next command or file.
const OpenRoute = Route + "/open"

type reachInput struct {
	Body struct {
		Conversation string `json:"conversation" pattern:"^[A-Za-z0-9-]{1,64}$" maxLength:"64"`
		File         string `json:"file,omitempty" maxLength:"4096" doc:"The file asked for, relative to the home folder"`
	}
}

type reachOutput struct {
	Body struct {
		Private bool     `json:"private" doc:"The answer goes on in private, and nothing is held back from here"`
		Project string   `json:"project" doc:"The folder of this conversation's own, relative to the home folder"`
		Folders []string `json:"folders" doc:"What may be read and changed, relative to the home folder"`
	}
}

func (a *API) registerReach(api huma.API, tags []string) {
	huma.Register(api, huma.Operation{
		OperationID: "chatReaches", Method: http.MethodPost, Path: OpenRoute,
		Summary: "Ask what the shell of a chat app may open while others read its answer", Tags: tags,
		Description: "For a chat app's own token. A file outside these folders has the answer go on in the person's direct messages.",
	}, func(ctx context.Context, in *reachInput) (*reachOutput, error) {
		out := &reachOutput{}
		out.Body.Private, out.Body.Folders = true, []string{}
		tok, ok := authn.APIToken(ctx)
		if !ok || tok.App == nil {
			return out, nil // no app of theirs asks
		}
		app, err := a.DB.Apps().GetByObjectName(ctx, tok.App.Name)
		if err != nil {
			return nil, problem.Internal("read the asking app", err)
		}
		out.Body.Project = confine.RunFolder(&app, in.Body.Conversation)
		folders, err := a.Confine.Folders(ctx, &app, in.Body.Conversation)
		if err != nil {
			return nil, problem.Internal("what an open answer may reach", err)
		}
		if in.Body.File != "" && !inside(folders, in.Body.File) {
			if err := a.DB.OpenRuns().Private(ctx, store.OpenRunApp(tok.App.Namespace, tok.App.Name), privately["files"], time.Now()); err != nil {
				return nil, problem.Internal("marking a run private", err)
			}
			return out, nil
		}
		out.Body.Private, out.Body.Folders = false, folders
		return out, nil
	})
}

// openRoute starts the path of a message whose answer others read
// (chatbridge.RouteSendOpen).
const openRoute = "/v1/open/"

// openRun records that others read what t's app answers in the conversation
// id, before it is asked, and reports whether they still may: not one that
// asked for anything private before it was asked again. first is whether
// there was no record of it.
func (a *API) openRun(ctx context.Context, id string, t target) (still, first bool, err error) {
	runs, now := a.DB.OpenRuns(), time.Now()
	if _, err = runs.Get(ctx, id); errors.Is(err, store.ErrNotFound) {
		first, err = true, nil
	}
	if err == nil {
		err = runs.Open(ctx, id, runApp(t), now)
	}
	if err != nil {
		return false, first, err
	}
	r, err := runs.Get(ctx, id)
	return r.Open(now), first, err
}

// Within reports whether the file rel of the caller's home is one the agent
// may give others in the conversation id: one its shell may read there
// (confine.Apps.Folders).
func (a *API) Within(ctx context.Context, id, rel string) (bool, error) {
	app, _, err := a.findApp(ctx)
	if err != nil || app == nil {
		return false, err
	}
	folders, err := a.Confine.Folders(ctx, app, id)
	return inside(folders, rel), err
}

// OpenShown opens the file rel of the caller's home for others to read, sent
// by the answer in the conversation id: a copy the chat app made of it from
// the folders Within goes by, not what its name leads to by now.
func (a *API) OpenShown(ctx context.Context, id, rel string) (io.ReadCloser, int64, error) {
	t, err := a.chatApp(ctx)
	if err != nil {
		return nil, 0, err
	}
	folders, err := a.Confine.Folders(ctx, &t.app, id)
	if err != nil {
		return nil, 0, err
	}
	resp, err := a.call(ctx, t, http.MethodPost, openRoute+id+"/file", chatbridge.OpenFileBody{Path: rel, Folders: folders})
	if err != nil {
		return nil, 0, err
	}
	a.audit(ctx, "file.read", id, t.app.Namespace, resp.ContentLength)
	return resp.Body, resp.ContentLength, nil
}

// ConfinedSince are the names of the caller's apps that the platform held to
// their own folder since at (confine.Apps.Since).
func (a *API) ConfinedSince(ctx context.Context, at time.Time) ([]string, error) {
	return a.Confine.Since(ctx, authn.User(ctx).ID, at)
}

// inside is whether the file rel is in one of folders.
func inside(folders []string, rel string) bool {
	return slices.ContainsFunc(folders, func(dir string) bool { return strings.HasPrefix(path.Clean(rel), dir+"/") })
}

// runApp is t's app as its own token names it.
func runApp(t target) string { return store.OpenRunApp(t.app.Namespace, t.app.ObjectName()) }

// sign has req say to t's bridge that the gateway sends it.
func (a *API) sign(req *http.Request, t target) error {
	app := runApp(t)
	had, ok := a.keys.Load(app)
	if !ok {
		made, err := a.DB.OpenRuns().BridgeKey(req.Context(), app)
		if err != nil {
			return problem.Internal("the chat bridge's key", err)
		}
		had, _ = a.keys.LoadOrStore(app, made)
	}
	req.Header.Set(chatbridge.KeyHeader, had.(string))
	return nil
}
