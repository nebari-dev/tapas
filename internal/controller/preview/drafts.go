package preview

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/store"
)

// syncDrafts gives each draft of parent, an app whose code Tapas keeps, a
// preview of the draft's commit, newest drafts first, up to MaxPerApp. The
// preview runs as the draft's author; a draft whose author neither owns nor
// edits the app gets none. Previews of drafts that are gone are removed.
func (r *Reconciler) syncDrafts(ctx context.Context, parent *model.App) (reconcile.Result, error) {
	drafts, err := r.Store.Repos().Drafts(ctx, parent.ID)
	if err != nil {
		return reconcile.Result{}, err
	}
	slices.SortFunc(drafts, func(a, b model.Draft) int { return cmp.Compare(b.Number, a.Number) })
	kids, err := r.Store.Previews().Children(ctx, parent.ID)
	if err != nil {
		return reconcile.Result{}, err
	}
	res := reconcile.Result{}
	wanted := map[int32]bool{}
	for _, d := range drafts {
		if len(wanted) >= int(r.MaxPerApp) {
			break
		}
		if d.Author != parent.Owner && !slices.Contains(parent.Editors, d.Author) {
			continue
		}
		wanted[d.Number] = true
		child := DraftChild(parent, d)
		if replaced, err := r.replaceOtherOwner(ctx, kids, &child); err != nil {
			return reconcile.Result{}, err
		} else if replaced {
			res.RequeueAfter = busyRetry
			continue
		}
		_, err := r.Store.Previews().Put(ctx, &child)
		var capped *store.LimitError
		switch {
		case errors.As(err, &capped):
			// The author's previews across all apps are at their cap.
			delete(wanted, d.Number)
		case errors.Is(err, store.ErrExists):
			res.RequeueAfter = busyRetry
		case errors.Is(err, store.ErrConflict):
			return reconcile.Result{RequeueAfter: conflictRetry}, nil
		case errors.Is(err, store.ErrNotFound):
			return reconcile.Result{}, nil
		case err != nil:
			return reconcile.Result{}, fmt.Errorf("preview of draft %d: %w", d.Number, err)
		}
	}
	for _, k := range kids {
		if k.DeletedAt.IsZero() && !wanted[k.PullNumber] {
			if err := r.Store.Previews().Remove(ctx, k.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return reconcile.Result{}, err
			}
		}
	}
	return res, nil
}

// DraftChild is the app that previews draft d of parent: the parent's own
// settings, run from the draft's commit, as the draft's author, private
// (authz lets the parent's owner and editors open it), with no API access,
// no secrets (previews never get any) and none of anyone's home (previews
// run without one). PullNumber holds the draft's number.
func DraftChild(parent *model.App, d model.Draft) model.App {
	name := cmp.Or(parent.DisplayName, parent.Name)
	child := model.App{
		Namespace:   parent.Namespace,
		Name:        naming.DraftPreviewName(parent.Name, d.Number),
		Owner:       d.Author,
		DisplayName: fmt.Sprintf("%s draft %d", name, d.Number),
		Template:    parent.Template,
		File:        parent.File,
		Size:        parent.Size,
		Command:     parent.Command,
		Image:       parent.Image,
		Port:        parent.Port,
		APIAccess:   model.APIAccessNone,
		Source:      &model.Source{Managed: true, Ref: d.Head, Path: parent.Source.Path, Build: parent.Source.Build},
		Environment: parent.Environment,
		Sharing:     model.Sharing{Access: model.AccessPrivate},
		ParentID:    parent.ID,
		PullNumber:  d.Number,
	}
	if parent.Resources != nil {
		child.Resources = &model.AppResources{CPU: parent.Resources.CPU.DeepCopy(), Memory: parent.Resources.Memory.DeepCopy()}
	}
	return child
}

// replaceOtherOwner marks deleted the live preview of child's number when it
// runs as someone else: an app never changes owner, so it is made again at
// the next look. It reports whether it did.
func (r *Reconciler) replaceOtherOwner(ctx context.Context, kids []model.App, child *model.App) (bool, error) {
	i := slices.IndexFunc(kids, func(k model.App) bool { return k.PullNumber == child.PullNumber && k.DeletedAt.IsZero() })
	if i < 0 || kids[i].Owner == child.Owner {
		return false, nil
	}
	if err := r.Store.Previews().Remove(ctx, kids[i].ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	return true, nil
}
