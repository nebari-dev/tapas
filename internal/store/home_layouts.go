package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// HomeLayout is a person's own arrangement of Home: the JSON the web UI
// saved, checked by the gateway (internal/gateway/home). Rev counts the
// person's saves, from 1.
type HomeLayout struct {
	Owner     string
	Layout    string
	Rev       int64
	UpdatedAt time.Time
}

// HomeLayouts is the home_layouts table. A person with no row has the
// standard arrangement, which the web UI holds.
type HomeLayouts struct{ s *Store }

// HomeLayouts returns the home_layouts table.
func (s *Store) HomeLayouts() *HomeLayouts { return &HomeLayouts{s} }

const homeLayoutKind = "home_layout"

func homeLayoutOf(r sqlcgen.HomeLayout) HomeLayout {
	return HomeLayout{Owner: r.Owner, Layout: r.Layout, Rev: r.Rev, UpdatedAt: r.UpdatedAt.Time()}
}

// Put stores layout as owner's own, replacing an earlier one, and returns the
// row as stored. It is audited, with its size and not its text.
func (h *HomeLayouts) Put(ctx context.Context, actor model.Actor, owner, layout string) (HomeLayout, error) {
	var out HomeLayout
	err := h.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		r, err := q.UpsertHomeLayout(ctx, sqlcgen.UpsertHomeLayoutParams{Owner: owner, Layout: layout, UpdatedAt: dbtime.From(now())})
		if err != nil {
			return effect{}, err
		}
		out = homeLayoutOf(r)
		return effect{audit: &auditRow{action: "home_layout.set", kind: homeLayoutKind, name: owner, owner: owner,
			detail: map[string]int64{"bytes": int64(len(layout)), "rev": r.Rev}}}, nil
	})
	return out, err
}

// Get returns owner's layout, or ErrNotFound when they have the standard one.
func (h *HomeLayouts) Get(ctx context.Context, owner string) (HomeLayout, error) {
	r, err := h.s.q.GetHomeLayout(ctx, owner)
	if errors.Is(err, sql.ErrNoRows) {
		return HomeLayout{}, ErrNotFound
	}
	if err != nil {
		return HomeLayout{}, err
	}
	return homeLayoutOf(r), nil
}

// Reset deletes owner's layout, so they have the standard one again. It is
// audited when there was one; with none it does nothing.
func (h *HomeLayouts) Reset(ctx context.Context, actor model.Actor, owner string) error {
	return h.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteHomeLayout(ctx, owner)
		if err != nil || n == 0 {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "home_layout.reset", kind: homeLayoutKind, name: owner, owner: owner}}, nil
	})
}
