// Package home serves a person's arrangement of Home, the first screen of
// the web UI: which blocks it holds, where each sits on a grid of Columns
// columns, and how each is set. Everyone starts with the standard
// arrangement, which the web UI holds. A person saves one of their own in
// its place and resets it.
//
// The blocks are the web UI's own (the greeting, today, updates, recent
// apps) and are drawn by it: a layout is data, never code. One block, the
// app block, shows an app in a frame, where every app has an origin of its
// own (EmbedSource).
package home

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

const (
	// Route is a person's layout: read, save and reset.
	Route = "/api/home"
	// Columns is how many columns the grid has.
	Columns = 12
	// MaxBlocks is the most blocks a layout may hold.
	MaxBlocks = 24
	// MaxRows is the most rows a block may be tall, and the lowest row one may start at.
	MaxRows = 400
	// MaxSettingsBytes is the most one block's settings may hold, as JSON.
	MaxSettingsBytes = 2 << 10
	// Version is the layout version this gateway stores.
	Version = 1
)

// HomeBlock is one block of Home. The web UI knows the types and what each
// one's settings mean; the gateway keeps them as they came.
type HomeBlock struct {
	ID       string         `json:"id" minLength:"1" maxLength:"32" pattern:"^[A-Za-z0-9_-]+$" doc:"Names the block within the layout"`
	Type     string         `json:"type" minLength:"1" maxLength:"32" pattern:"^[a-z][a-z0-9-]*$" doc:"What the block shows, such as hero, today, updates, recent-apps or app"`
	X        int            `json:"x" minimum:"0" maximum:"11" doc:"The column the block starts at, from 0"`
	Y        int            `json:"y" minimum:"0" maximum:"400" doc:"The row the block starts at, from 0"`
	W        int            `json:"w" minimum:"1" maximum:"12" doc:"How many of the 12 columns the block spans"`
	H        int            `json:"h" minimum:"1" maximum:"400" doc:"How many rows the block spans"`
	Settings map[string]any `json:"settings,omitempty" doc:"The block's own settings, at most 2 KiB as JSON"`
}

// HomeLayout is an arrangement of Home.
type HomeLayout struct {
	Version int         `json:"version" minimum:"1" maximum:"1" doc:"The layout's version: 1"`
	Blocks  []HomeBlock `json:"blocks" maxItems:"24" nullable:"false" doc:"The blocks, at most 24"`
}

// check answers what is wrong with l that the schema does not say.
func (l HomeLayout) check() error {
	seen := map[string]bool{}
	for _, b := range l.Blocks {
		if seen[b.ID] {
			return problem.FieldError("blocks", reasons.MsgHomeLayoutInvalid)
		}
		seen[b.ID] = true
		if b.X+b.W > Columns {
			return problem.FieldError("blocks", reasons.MsgHomeLayoutInvalid)
		}
		if raw, err := json.Marshal(b.Settings); err != nil || len(raw) > MaxSettingsBytes {
			return problem.FieldError("blocks", reasons.MsgHomeLayoutInvalid)
		}
	}
	return nil
}

// Layouts is the store of saved layouts; *store.HomeLayouts satisfies it.
type Layouts interface {
	Get(ctx context.Context, owner string) (store.HomeLayout, error)
	Put(ctx context.Context, actor model.Actor, owner, layout string) (store.HomeLayout, error)
	Reset(ctx context.Context, actor model.Actor, owner string) error
}

// API is the home routes. EmbedApps says whether the app block may show an
// app in a frame (EmbedSource is not empty).
type API struct {
	Layouts   Layouts
	EmbedApps bool
}

// EmbedSource is the source the web UI may frame apps from, for its
// Content-Security-Policy: every host of the apps domain, when each app has
// an origin of its own. Empty when apps share an origin with the web UI or
// with each other: a page framed there could act as the person on the web
// UI or on their other apps, so no app is framed.
func EmbedSource(urls config.URLs, exp exposure.Backend) string {
	if exp == nil || urls.AppsDomain == "" || exposure.SharesOrigin(exp) {
		return ""
	}
	return urls.URLScheme() + "://*." + urls.AppsDomain
}

// HomeView is a person's Home.
type HomeView struct {
	Custom    bool        `json:"custom" doc:"Whether the person saved a layout; false for the standard one"`
	Rev       int64       `json:"rev" doc:"Counts the person's saves, from 1; 0 for the standard layout"`
	Layout    *HomeLayout `json:"layout,omitempty" doc:"The saved layout; absent for the standard one, which the web UI holds"`
	UpdatedAt *time.Time  `json:"updatedAt,omitempty" doc:"When the layout was saved; absent for the standard one"`
	EmbedApps bool        `json:"embedApps" doc:"Whether an app block shows its app in a frame: only where every app has an address of its own (subdomain mode)"`
}

type viewOutput struct{ Body HomeView }

type saveInput struct{ Body HomeLayout }

func (a *API) view(ctx context.Context, owner string) (HomeView, error) {
	v := HomeView{EmbedApps: a.EmbedApps}
	l, err := a.Layouts.Get(ctx, owner)
	if errors.Is(err, store.ErrNotFound) {
		return v, nil
	}
	if err != nil {
		return v, problem.Internal("read the home layout", err)
	}
	return a.viewOf(l), nil
}

// viewOf is the view of a stored layout. One that no longer reads (a later
// version stored it, say) is answered as the standard layout rather than as
// an error the person could do nothing about but reset.
func (a *API) viewOf(l store.HomeLayout) HomeView {
	v := HomeView{EmbedApps: a.EmbedApps}
	var layout HomeLayout
	if err := json.Unmarshal([]byte(l.Layout), &layout); err != nil || layout.Version != Version {
		return v
	}
	at := l.UpdatedAt
	v.Custom, v.Rev, v.Layout, v.UpdatedAt = true, l.Rev, &layout, &at
	return v
}

// Register adds the home routes.
func (a *API) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"home"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden)
		return op
	}

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getHome", Method: http.MethodGet, Path: Route,
		Summary:     "Your Home",
		Description: "The arrangement of the web UI's first page: the layout you saved, or none for the standard one.",
	}), func(ctx context.Context, _ *struct{}) (*viewOutput, error) {
		v, err := a.view(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, err
		}
		return &viewOutput{Body: v}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "setHome", Method: http.MethodPut, Path: Route,
		Summary:      "Save your Home",
		Description:  "Replaces your layout: the blocks of Home, where each sits on a grid of 12 columns, and each one's settings.",
		MaxBodyBytes: 64 << 10,
		Errors:       []int{http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge},
	}), func(ctx context.Context, in *saveInput) (*viewOutput, error) {
		if err := in.Body.check(); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(in.Body)
		if err != nil {
			return nil, problem.Internal("encode the home layout", err)
		}
		l, err := a.Layouts.Put(ctx, authn.Actor(ctx), authn.User(ctx).ID, string(raw))
		if err != nil {
			return nil, problem.Internal("save the home layout", err)
		}
		return &viewOutput{Body: a.viewOf(l)}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "resetHome", Method: http.MethodDelete, Path: Route,
		Summary:       "Reset your Home to the standard layout",
		DefaultStatus: http.StatusNoContent,
	}), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := a.Layouts.Reset(ctx, authn.Actor(ctx), authn.User(ctx).ID); err != nil {
			return nil, problem.Internal("reset the home layout", err)
		}
		return nil, nil
	})
}
