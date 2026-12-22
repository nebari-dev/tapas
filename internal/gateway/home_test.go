package gateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/home"
	"github.com/nebari-dev/javo/internal/model"
)

type homeBlock struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	X        int            `json:"x"`
	Y        int            `json:"y"`
	W        int            `json:"w"`
	H        int            `json:"h"`
	Settings map[string]any `json:"settings,omitempty"`
}

type homePage struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Blocks []homeBlock `json:"blocks"`
}

type homeLayout struct {
	Version int        `json:"version"`
	Pages   []homePage `json:"pages"`
}

type homeView struct {
	Custom    bool        `json:"custom"`
	Rev       int64       `json:"rev"`
	Layout    *homeLayout `json:"layout"`
	EmbedApps bool        `json:"embedApps"`
}

func layoutOf(blocks ...homeBlock) string {
	if blocks == nil {
		blocks = []homeBlock{}
	}
	return pagesOf(homePage{ID: "home", Name: "Home", Blocks: blocks})
}

func pagesOf(pages ...homePage) string {
	raw, _ := json.Marshal(homeLayout{Version: 1, Pages: pages})
	return string(raw)
}

var (
	heroBlock = homeBlock{ID: "hero", Type: "hero", X: 0, Y: 0, W: 12, H: 7, Settings: map[string]any{"animate": false}}
	appBlock  = homeBlock{ID: "app-1", Type: "app", X: 0, Y: 7, W: 6, H: 8, Settings: map[string]any{"app": "plots"}}
)

func TestHomeIsTheStandardLayoutUntilOneIsSaved(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	got := apitest.Decode[homeView](t, f.Do(http.MethodGet, "/api/home", "", f.LoginAlice()))
	if got.Custom || got.Rev != 0 || got.Layout != nil {
		t.Errorf("a person who saved nothing: %+v, want the standard layout (no layout)", got)
	}
	if w := f.Do(http.MethodGet, "/api/home", "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d, want 401", w.Code)
	}
}

func TestHomeSaveAndReset(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	alice, bob := f.LoginAlice(), f.Session("bob-0000")

	w := f.Do(http.MethodPut, "/api/home", layoutOf(heroBlock, appBlock), alice)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	for what, got := range map[string]homeView{
		"PUT answered":        apitest.Decode[homeView](t, w),
		"after a save, GET =": apitest.Decode[homeView](t, f.Do(http.MethodGet, "/api/home", "", alice)),
	} {
		if !got.Custom || got.Rev != 1 || got.Layout == nil || len(got.Layout.Pages) != 1 || len(got.Layout.Pages[0].Blocks) != 2 {
			t.Fatalf("%s %+v", what, got)
		}
		if b := got.Layout.Pages[0].Blocks[1]; b.ID != "app-1" || b.Type != "app" || b.X != 0 || b.Y != 7 || b.W != 6 || b.H != 8 || b.Settings["app"] != "plots" {
			t.Errorf("%s block %+v, want it as saved", what, b)
		}
		if b := got.Layout.Pages[0].Blocks[0]; b.Settings["animate"] != false {
			t.Errorf("%s hero settings %+v, want them as saved", what, b.Settings)
		}
	}
	if got := apitest.Decode[homeView](t, f.Do(http.MethodPut, "/api/home", layoutOf(heroBlock), alice)); got.Rev != 2 {
		t.Errorf("second save has rev %d, want 2", got.Rev)
	}
	if got := apitest.Decode[homeView](t, f.Do(http.MethodGet, "/api/home", "", bob)); got.Custom {
		t.Errorf("bob's home changed with alice's")
	}
	// Two pages, each with blocks of its own: a block's name need only be its own on its page.
	two := pagesOf(homePage{ID: "home", Name: "Home", Blocks: []homeBlock{heroBlock}}, homePage{ID: "ops", Name: "Operations", Blocks: []homeBlock{heroBlock, appBlock}})
	if got := apitest.Decode[homeView](t, f.Do(http.MethodPut, "/api/home", two, alice)); got.Layout == nil || len(got.Layout.Pages) != 2 || got.Layout.Pages[1].Name != "Operations" || len(got.Layout.Pages[1].Blocks) != 2 {
		t.Errorf("two pages came back as %+v", got.Layout)
	}
	// A layout with no blocks is a layout: an empty Home is the person's to choose.
	if w := f.Do(http.MethodPut, "/api/home", layoutOf(), alice); w.Code != http.StatusOK {
		t.Errorf("an empty layout: %d %s", w.Code, w.Body)
	}

	for i := 0; i < 2; i++ { // the second reset finds nothing, and is fine
		if w := f.Do(http.MethodDelete, "/api/home", "", alice); w.Code != http.StatusNoContent {
			t.Fatalf("DELETE %d: %d %s", i, w.Code, w.Body)
		}
	}
	if got := apitest.Decode[homeView](t, f.Do(http.MethodGet, "/api/home", "", alice)); got.Custom || got.Layout != nil {
		t.Errorf("after a reset, GET = %+v", got)
	}
}

func TestHomeRefusesALayoutThatDoesNotFit(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	alice := f.LoginAlice()
	with := func(change func(*homeBlock)) string {
		b := heroBlock
		change(&b)
		return layoutOf(b)
	}
	many := make([]homeBlock, home.MaxBlocks+1)
	for i := range many {
		many[i] = homeBlock{ID: fmt.Sprintf("b%d", i), Type: "updates", Y: i, W: 12, H: 1}
	}
	manyPages := make([]homePage, home.MaxPages+1)
	for i := range manyPages {
		manyPages[i] = homePage{ID: fmt.Sprintf("p%d", i), Name: "Page", Blocks: []homeBlock{}}
	}
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"another version":               {`{"version":2,"pages":[{"id":"home","name":"Home","blocks":[]}]}`, http.StatusUnprocessableEntity},
		"no pages field":                {`{"version":1}`, http.StatusUnprocessableEntity},
		"no pages":                      {pagesOf(), http.StatusUnprocessableEntity},
		"blocks and no pages":           {`{"version":1,"blocks":[]}`, http.StatusUnprocessableEntity},
		"a page with no blocks field":   {`{"version":1,"pages":[{"id":"home","name":"Home"}]}`, http.StatusUnprocessableEntity},
		"a page with no name":           {pagesOf(homePage{ID: "home", Blocks: []homeBlock{}}), http.StatusUnprocessableEntity},
		"two pages with one id":         {pagesOf(homePage{ID: "a", Name: "A", Blocks: []homeBlock{}}, homePage{ID: "a", Name: "B", Blocks: []homeBlock{}}), http.StatusUnprocessableEntity},
		"more pages than a layout has":  {pagesOf(manyPages...), http.StatusUnprocessableEntity},
		"two blocks with one id":        {layoutOf(heroBlock, heroBlock), http.StatusUnprocessableEntity},
		"a block past the last column":  {with(func(b *homeBlock) { b.X, b.W = 6, 7 }), http.StatusUnprocessableEntity},
		"a block with no width":         {with(func(b *homeBlock) { b.W = 0 }), http.StatusUnprocessableEntity},
		"a block with no height":        {with(func(b *homeBlock) { b.H = 0 }), http.StatusUnprocessableEntity},
		"a block before the first row":  {with(func(b *homeBlock) { b.Y = -1 }), http.StatusUnprocessableEntity},
		"a type that is not a name":     {with(func(b *homeBlock) { b.Type = "<script>" }), http.StatusUnprocessableEntity},
		"an id that is not a name":      {with(func(b *homeBlock) { b.ID = "a b" }), http.StatusUnprocessableEntity},
		"settings that are too long":    {with(func(b *homeBlock) { b.Settings = map[string]any{"x": strings.Repeat("a", home.MaxSettingsBytes)} }), http.StatusUnprocessableEntity},
		"more blocks than a layout has": {layoutOf(many...), http.StatusUnprocessableEntity},
		"a type this gateway never saw": {with(func(b *homeBlock) { b.Type = "weather" }), http.StatusOK},
		// The web UI lets a note hold 1500 characters, whatever they are and however JSON writes them.
		"a full note in another script": {with(func(b *homeBlock) { b.Settings = map[string]any{"text": strings.Repeat("日", 1500)} }), http.StatusOK},
		"a full note JSON escapes":      {with(func(b *homeBlock) { b.Settings = map[string]any{"text": strings.Repeat("<", 1500)} }), http.StatusOK},
	} {
		if w := f.Do(http.MethodPut, "/api/home", tc.body, alice); w.Code != tc.want {
			t.Errorf("%s: status %d, want %d (%.200s)", name, w.Code, tc.want, w.Body)
		}
	}
}

func TestHomeIsSavedWithAnAPIToken(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	f.LoginAlice()
	for _, tc := range []struct {
		scope token.Scope
		want  int
	}{{token.ScopeReadWrite, http.StatusOK}, {token.ScopeRead, http.StatusForbidden}} {
		tok, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()},
			token.Token{Name: "home-" + string(tc.scope), Owner: apitest.LocalAlice(), Scope: tc.scope})
		if err != nil {
			t.Fatal(err)
		}
		wantCode(t, string(tc.scope)+" token reads home", f.Bearer(http.MethodGet, "/api/home", "", tok, nil), http.StatusOK)
		wantCode(t, string(tc.scope)+" token saves home", f.Bearer(http.MethodPut, "/api/home", layoutOf(heroBlock), tok, nil), tc.want)
	}
}

// URL settings that put the web UI inside the apps' domain, or on it.
var (
	uiInAppsDomain = func() config.URLs { u := subdomainURLs; u.UIHost = "hub." + appsHost; return u }()
	uiIsAppsDomain = func() config.URLs { u := subdomainURLs; u.UIHost = appsHost; return u }()
)

// An app is framed on Home only where every app has an origin of its own:
// there the web UI may frame the apps' hosts, and the view says so.
func TestHomeFramesAppsOnlyWhereEachHasItsOwnOrigin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>index</html>"), 0o644)
	for name, tc := range map[string]struct {
		o        apitest.Options
		host     string
		embed    bool
		frameSrc string
	}{
		"apps under the UI's host": {apitest.Options{UiDir: dir}, "example.com", false, "frame-src example.com/api/files/raw;"},
		"each app on its own host": {apitest.Options{UiDir: dir, Urls: subdomainURLs}, uiHost, true,
			"frame-src " + uiHost + "/api/files/raw https://*." + appsHost + ";"},
		// An app could then be given the web UI's own host, so no app is framed.
		"the UI's host inside the apps' domain": {apitest.Options{UiDir: dir, Urls: uiInAppsDomain}, "hub." + appsHost, false,
			"frame-src hub." + appsHost + "/api/files/raw;"},
		"the UI's host is the apps' domain": {apitest.Options{UiDir: dir, Urls: uiIsAppsDomain}, appsHost, false,
			"frame-src " + appsHost + "/api/files/raw;"},
	} {
		f := apitest.New(t, tc.o)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		f.Srv.ServeHTTP(w, r)
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, tc.frameSrc) {
			t.Errorf("%s: the UI's policy is %q, want %q in it", name, csp, tc.frameSrc)
		}
		r = httptest.NewRequest(http.MethodGet, "/api/home", nil)
		r.Host = tc.host
		r.AddCookie(f.LoginAlice())
		w = httptest.NewRecorder()
		f.Srv.ServeHTTP(w, r)
		if got := apitest.Decode[homeView](t, w); got.EmbedApps != tc.embed {
			t.Errorf("%s: embedApps %v, want %v (%d %s)", name, got.EmbedApps, tc.embed, w.Code, w.Body)
		}
	}
}

// A layout saved before Home had pages holds its blocks alone. It reads as one page.
func TestHomeReadsALayoutSavedBeforePages(t *testing.T) {
	t.Parallel()
	f := apitest.New(t, apitest.Options{})
	alice := f.LoginAlice()
	old := `{"version":1,"blocks":[{"id":"hero","type":"hero","x":0,"y":0,"w":12,"h":7}]}`
	if _, err := f.Db.HomeLayouts().Put(context.Background(), model.Actor{Person: apitest.LocalAlice()}, apitest.LocalAlice(), old); err != nil {
		t.Fatal(err)
	}
	got := apitest.Decode[homeView](t, f.Do(http.MethodGet, "/api/home", "", alice))
	if !got.Custom || got.Layout == nil || len(got.Layout.Pages) != 1 || got.Layout.Pages[0].ID != "home" || len(got.Layout.Pages[0].Blocks) != 1 {
		t.Errorf("an old layout reads as %+v, want one page with its block", got.Layout)
	}
}
