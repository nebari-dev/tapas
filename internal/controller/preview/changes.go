package preview

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/nebari-dev/javo/internal/controller/workspace"
	"github.com/nebari-dev/javo/internal/executor/kube"
	"github.com/nebari-dev/javo/internal/ext/codehost"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// openChanges opens the pull request of each change of parent that its owner
// or a collaborator requested, with the app's repository token, into the
// branch the app runs from. A refusal the person can act on (no such
// branch, a token that may not write, an author who is no longer a
// collaborator) fails the change with the reason; anything else is
// returned, so the change is tried again.
func (r *Reconciler) openChanges(ctx context.Context, parent *model.App) error {
	todo, err := r.Store.AppChanges().InState(ctx, parent.ID, model.ChangeRequested)
	if err != nil || len(todo) == 0 {
		return err
	}
	opener, ok := r.host(parent.Source.URL).(codehost.PullOpener)
	if !ok {
		return r.failAll(ctx, todo, "No code host opens pull requests for "+parent.Source.URL+".")
	}
	token, err := workspace.ReadGitToken(ctx, kube.Secrets{Reader: r.Secrets}, parent)
	if err != nil {
		return fmt.Errorf("read the repository token: %w", err)
	}
	for _, c := range todo {
		if c.Author != parent.Owner && !slices.Contains(parent.Collaborators, c.Author) {
			if err := r.fail(ctx, c, c.Author+" no longer collaborates on this app."); err != nil {
				return err
			}
			continue
		}
		pull, err := opener.OpenPull(ctx, parent.Source.URL, token, codehost.NewPull{
			Head: c.Branch, Base: parent.Source.Ref, Title: c.Title, Body: changeBody(c),
		})
		var limit *codehost.RateLimitError
		switch {
		case errors.As(err, &limit):
			return err
		case errors.Is(err, codehost.ErrRefused), errors.Is(err, codehost.ErrAuth), errors.Is(err, codehost.ErrNotFound):
			if err := r.fail(ctx, c, err.Error()); err != nil {
				return err
			}
			continue
		case err != nil:
			slog.Warn("changes: opening a pull request failed", "app", parent.ID, "change", c.ID, "error", err)
			return err
		}
		if err := r.Store.AppChanges().Opened(ctx, c.ID, pull.Number, pull.HeadSHA); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
		// The new pull request is listed at the next look, not a poll later.
		r.forget(parent.ID)
	}
	return nil
}

// changeBody is the pull request's text: the change's own, then who
// proposed it in Tapas.
func changeBody(c model.AppChange) string {
	by := "Proposed by " + c.Author + " in Tapas."
	if c.Body == "" {
		return by
	}
	return c.Body + "\n\n" + by
}

func (r *Reconciler) fail(ctx context.Context, c model.AppChange, why string) error {
	if err := r.Store.AppChanges().Failed(ctx, c.ID, c.State, cut(why)); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	return nil
}

func (r *Reconciler) failAll(ctx context.Context, cs []model.AppChange, why string) error {
	for _, c := range cs {
		if err := r.fail(ctx, c, why); err != nil {
			return err
		}
	}
	return nil
}

// authors maps the pull requests of parent's live changes to who proposed
// them, for those whose author still collaborates on parent (the owner's
// own changes are left out: their previews are the owner's anyway).
func (r *Reconciler) authors(ctx context.Context, parent *model.App) (map[int32]string, error) {
	if len(parent.Collaborators) == 0 {
		return nil, nil
	}
	changes, err := r.Store.AppChanges().List(ctx, parent.ID, maxChanges)
	if err != nil {
		return nil, err
	}
	out := map[int32]string{}
	for _, c := range changes {
		if c.PullNumber > 0 && c.Live() && c.Author != parent.Owner && slices.Contains(parent.Collaborators, c.Author) {
			out[c.PullNumber] = c.Author
		}
	}
	return out, nil
}

// maxChanges is how many of an app's newest changes the reconciler reads to
// find who proposed a pull request.
const maxChanges = 500
