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

// mergeChanges merges each change of parent someone asked to merge, at the
// head they saw, with the app's repository token, once their right to is
// checked again: the owner's, a platform admin's (taken as it was when
// asked: the controller knows no roles), or a collaborator's while they
// still collaborate and the owner still lets collaborators merge. A merge
// the host refuses, or one no longer allowed, is a Conflict with the
// reason; nothing is forced. A merged change asks the live app to restart.
func (r *Reconciler) mergeChanges(ctx context.Context, parent *model.App) error {
	todo, err := r.Store.AppChanges().InState(ctx, parent.ID, model.ChangeMerging)
	if err != nil || len(todo) == 0 {
		return err
	}
	merger, ok := r.host(parent.Source.URL).(codehost.PullMerger)
	if !ok {
		for _, c := range todo {
			if err := r.conflict(ctx, c, "No code host merges pull requests for "+parent.Source.URL+"."); err != nil {
				return err
			}
		}
		return nil
	}
	token, err := workspace.ReadGitToken(ctx, kube.Secrets{Reader: r.Secrets}, parent)
	if err != nil {
		return fmt.Errorf("read the repository token: %w", err)
	}
	for _, c := range todo {
		if !mayStillMerge(parent, c) {
			if err := r.conflict(ctx, c, c.MergeRequestedBy+" may no longer merge this app's changes."); err != nil {
				return err
			}
			continue
		}
		commit, err := merger.MergePull(ctx, parent.Source.URL, token, c.PullNumber, c.MergeHead, fmt.Sprintf("%s (#%d)", c.Title, c.PullNumber))
		var limit *codehost.RateLimitError
		switch {
		case errors.As(err, &limit):
			return err
		case errors.Is(err, codehost.ErrRefused), errors.Is(err, codehost.ErrAuth), errors.Is(err, codehost.ErrNotFound):
			if err := r.conflict(ctx, c, err.Error()); err != nil {
				return err
			}
			continue
		case err != nil:
			slog.Warn("changes: merging a pull request failed", "app", parent.ID, "change", c.ID, "error", err)
			return err
		}
		if err := r.Store.AppChanges().Merged(ctx, c.ID, commit); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
		r.forget(parent.ID)
	}
	return nil
}

// mayStillMerge is whether the right c's merge was asked with still holds.
func mayStillMerge(parent *model.App, c model.AppChange) bool {
	switch c.MergeVia {
	case "owner":
		return c.MergeRequestedBy == parent.Owner
	case "platform-admin":
		return true
	case "collaborator":
		return parent.CollaboratorsMerge && slices.Contains(parent.Collaborators, c.MergeRequestedBy)
	}
	return false
}

func (r *Reconciler) conflict(ctx context.Context, c model.AppChange, why string) error {
	if err := r.Store.AppChanges().Conflicted(ctx, c.ID, cut(why)); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	return nil
}

// trackChanges brings parent's open changes in line with pulls, the open
// pull requests the host listed: a head that moved is recorded (a merge is
// made only at the head its merger saw), and a pull request no longer
// listed closes its change. A full list may have left older pull requests
// out, so then nothing is closed.
func (r *Reconciler) trackChanges(ctx context.Context, parent *model.App, pulls []codehost.PullRequest) error {
	changes, err := r.Store.AppChanges().List(ctx, parent.ID, maxChanges)
	if err != nil {
		return err
	}
	heads := map[int32]string{}
	for _, p := range pulls {
		heads[p.Number] = p.HeadSHA
	}
	for _, c := range changes {
		if c.PullNumber == 0 || (c.State != model.ChangeOpen && c.State != model.ChangeConflict) {
			continue
		}
		head, open := heads[c.PullNumber]
		switch {
		case open && head != "" && head != c.HeadSHA:
			err = r.Store.AppChanges().MovedHead(ctx, c.ID, head)
		case !open && len(pulls) < codehost.MaxPulls:
			err = r.Store.AppChanges().Closed(ctx, c.ID)
		}
		if err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	return nil
}

// hasOpenChanges is whether parent has a change whose pull request is open,
// which trackChanges follows even while the app has no previews.
func (r *Reconciler) hasOpenChanges(ctx context.Context, parent *model.App) (bool, error) {
	for _, state := range []string{model.ChangeOpen, model.ChangeConflict} {
		cs, err := r.Store.AppChanges().InState(ctx, parent.ID, state)
		if err != nil || len(cs) > 0 {
			return len(cs) > 0, err
		}
	}
	return false, nil
}
