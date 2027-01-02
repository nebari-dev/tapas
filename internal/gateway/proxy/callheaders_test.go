package proxy

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/model"
)

// callAsked records what the proxy asked CallHeaders for.
type callAsked struct {
	mu      sync.Mutex
	app     string
	who     string
	session string
	n       int
}

func (c *callAsked) headers(app *model.App, who authz.Principal, uiSession string) http.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.app, c.who, c.session, c.n = app.Name, who.ID, uiSession, c.n+1
	return http.Header{"X-Tapas-Call-Token": {"minted-for-" + who.ID}}
}

func callSetup(t *testing.T, backend http.Handler, asked *callAsked) *fixture {
	t.Helper()
	f := setup(t, backend)
	u, _ := url.Parse(f.backend.URL)
	f.proxy = New(Config{
		Store: f.db, Sessions: f.store, Activity: f.activity,
		Exposure:    exposuresubdomain.New(config.URLs{Mode: "subdomain", UIHost: "javo.example.com", AppsDomain: "apps.example.com"}),
		Revalidator: authn.NewRevalidator(nil, f.store, nil, 0, nil),
		Resolve: func(context.Context, *model.App, *model.Template) (Backend, error) {
			return Backend{URL: u}, nil
		},
		CallHeaders: asked.headers,
	})
	return f
}

// A signed-in viewer's request carries the call headers made for them, for
// that app and their ui session, in place of any the client sent; nobody
// signed in gets none, and none is asked for.
func TestCallHeadersAreTheViewersOwn(t *testing.T) {
	t.Parallel()
	v := &viewerHeaders{}
	asked := &callAsked{}
	f := callSetup(t, v, asked)
	forged := http.Header{"X-Tapas-Call-Token": {"forged"}}
	if code := openShared(t, f, model.AccessSignedIn, &carol, forged, nil); code != 200 {
		t.Fatalf("got %d", code)
	}
	if got := v.seen()["x-tapas-call-token"]; len(got) != 1 || got[0] != "minted-for-carol-cccccccc" {
		t.Fatalf("app got call token %v", got)
	}
	if asked.app != "board" || asked.who != "carol-cccccccc" || asked.session == "" {
		t.Fatalf("asked %+v", asked)
	}

	v2, asked2 := &viewerHeaders{}, &callAsked{}
	f2 := callSetup(t, v2, asked2)
	if code := openShared(t, f2, model.AccessPublic, nil, forged, nil); code != 200 {
		t.Fatalf("got %d", code)
	}
	if got := v2.seen()["x-tapas-call-token"]; len(got) != 0 || asked2.n != 0 {
		t.Fatalf("anonymous: app got %v, asked %d times", got, asked2.n)
	}
}
