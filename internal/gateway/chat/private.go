package chat

import (
	"context"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/authn"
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

// openRoute starts the path of a message whose answer others read
// (chatbridge.RouteSendOpen).
const openRoute = "/v1/open/"

// openRun records that others read what t's app answers in the conversation
// id, before it is asked, and reports whether they still may: not one that
// asked for anything private before it was asked again.
func (a *API) openRun(ctx context.Context, id string, t target) (bool, error) {
	runs, now := a.DB.OpenRuns(), time.Now()
	if err := runs.Open(ctx, id, runApp(t), now); err != nil {
		return false, err
	}
	r, err := runs.Get(ctx, id)
	return r.Open(now), err
}

// Within reports whether the file rel of the caller's home is one the agent
// may give others in the conversation id: in its uploads, or in the folder
// of one of the caller's apps, the chat's own project among them (as
// pod/files/agents/chat-open.mjs holds it to).
func (a *API) Within(ctx context.Context, id, rel string) (bool, error) {
	if strings.HasPrefix(rel, UploadsDir+"/"+id+"/") {
		return true, nil
	}
	apps, err := a.DB.Apps().List(ctx, authn.User(ctx).ID, false)
	if err != nil {
		return false, err
	}
	for i := range apps {
		app := &apps[i]
		if app.Owner != authn.User(ctx).ID || app.Source != nil || app.File == "" {
			continue
		}
		file := path.Clean(app.File)
		if strings.HasPrefix(rel, file+"/") {
			return true, nil
		}
		if dir := path.Dir(file); dir == "." || !strings.HasPrefix(rel, dir+"/") {
			continue
		}
		// The folder of the app's file, unless that is a folder itself.
		if rel == file {
			return true, nil
		}
		body, _, err := a.openFile(ctx, file)
		if err == nil {
			body.Close()
			return true, nil
		}
	}
	return false, nil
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
