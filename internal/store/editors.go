package store

import (
	"context"
	"slices"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SetEditors replaces the app's editors and whether they may
// publish, on the version the caller read (else ErrConflict). It is a spec
// change like any other (validated, the version raised), audited as
// app.editors.set with the people added and removed.
func (a *Apps) SetEditors(ctx context.Context, actor model.Actor, id string, version int64, people []string, mayPublish bool) (model.App, error) {
	var before []string
	return appKind.updateWith(ctx, a.s, actor, "app.editors.set", id, version, func(app *model.App) error {
		before = app.Editors
		app.Editors = slices.Clone(people)
		app.EditorsPublish = mayPublish
		return nil
	}, func(_ *sqlcgen.Queries, next *model.App) (any, error) {
		return map[string]any{
			"added":      missingFrom(next.Editors, before),
			"removed":    missingFrom(before, next.Editors),
			"mayPublish": next.EditorsPublish,
		}, nil
	})
}

// missingFrom is the values of have that want lacks, never nil.
func missingFrom(have, want []string) []string {
	out := []string{}
	for _, v := range have {
		if !slices.Contains(want, v) {
			out = append(out, v)
		}
	}
	return out
}
