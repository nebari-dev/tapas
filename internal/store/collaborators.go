package store

import (
	"context"
	"slices"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// SetCollaborators replaces the app's collaborators and whether they may
// merge, on the version the caller read (else ErrConflict). It is a spec
// change like any other (validated, the version raised), audited as
// app.collaborators.set with the people added and removed.
func (a *Apps) SetCollaborators(ctx context.Context, actor model.Actor, id string, version int64, people []string, mayMerge bool) (model.App, error) {
	var before []string
	return appKind.updateWith(ctx, a.s, actor, "app.collaborators.set", id, version, func(app *model.App) error {
		before = app.Collaborators
		app.Collaborators = slices.Clone(people)
		app.CollaboratorsMerge = mayMerge
		return nil
	}, func(_ *sqlcgen.Queries, next *model.App) (any, error) {
		return map[string]any{
			"added":    missingFrom(next.Collaborators, before),
			"removed":  missingFrom(before, next.Collaborators),
			"mayMerge": next.CollaboratorsMerge,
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
