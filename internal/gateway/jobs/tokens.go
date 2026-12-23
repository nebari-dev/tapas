package jobs

import (
	"context"
	"errors"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// JobTokenWanted is the token.JobCheck over db: a job's token is wanted while
// the job exists, is not deleted, and its template still gives its runs a
// token of that scope (model.DefaultAPIAccess). A token of scope connectors
// is wanted while the job exists, is not deleted and has a grant, whatever
// its template gives, also while the grant is void: a call then gets the
// refusal that says why, not a bare 401; a workflow job's is wanted with
// no grant too (model.Job.HasRunToken).
func JobTokenWanted(db *store.Store) token.JobCheck {
	return func(ctx context.Context, id string, scope token.Scope) (string, bool, error) {
		job, err := db.Jobs().Get(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return "", false, nil
		case err != nil:
			return "", false, err
		case !job.DeletedAt.IsZero():
			return job.Spec.Template, false, nil
		case scope == token.ScopeConnectors:
			return job.Spec.Template, job.HasRunToken(), nil
		}
		tpl, err := db.Templates().Get(ctx, job.Spec.Template)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return job.Spec.Template, false, nil
		case err != nil:
			return "", false, err
		}
		return job.Spec.Template, token.ScopeFor(model.DefaultAPIAccess(&tpl)) == scope, nil
	}
}
