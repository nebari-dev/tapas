package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/controller/dbsource"
	"github.com/nebari-dev/javo/internal/controller/loop/managed"
	"github.com/nebari-dev/javo/internal/controller/storage/rows"
	"github.com/nebari-dev/javo/internal/ext/storage"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/storage/ids"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/store"
)

const (
	// channelSize is the size of a channel's volume.
	channelSize = "5Gi"
	// channelUnused is how long a channel nobody asks anything is kept.
	channelUnused = 30 * 24 * time.Hour
	// channelResync is how often unused channels are looked for.
	channelResync = time.Hour
)

// ChannelReconciler gives every channel (model.Channel) its volume, a claim
// of its own made and readied as a home's, and removes a channel that is
// closed or was not asked anything for channelUnused: the app that answers
// there, then the claim and the row. While an app made there exists the
// claim stays, as it holds that app's files.
type ChannelReconciler struct {
	client.Client
	Rows
	// Reader reads claims, Jobs and Pods without the manager's filtered cache.
	Reader   client.Reader
	Backends map[model.HomeMode]storage.Backend
	UIDs     ids.UserIDs
	// Image is the javo image the prepare Job runs (`javo storage prepare`).
	Image podspec.Image
	// Now is the clock; nil is the real one.
	Now func() time.Time
}

// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch

// Reconcile moves one channel towards a prepared claim, or its end.
func (r *ChannelReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	c, err := r.Store.Channels().Get(ctx, req.Name)
	if errors.Is(err, store.ErrNotFound) {
		return ctrl.Result{}, nil
	} else if err != nil {
		return ctrl.Result{}, err
	}
	if over, err := r.over(ctx, &c); err != nil {
		return ctrl.Result{}, err
	} else if over {
		return r.remove(ctx, &c)
	}
	was := *c.Status.DeepCopy()
	b, err := r.step(ctx, &c)
	if err != nil {
		return ctrl.Result{}, err
	}
	meta.SetStatusCondition(&c.Status.Conditions, rows.ReadyCondition("The volume is ready.", b))
	if !equality.Semantic.DeepEqual(was, c.Status) {
		if err := r.Store.Channels().SetStatus(ctx, c.ID, c.Status); err != nil {
			return ctrl.Result{}, err
		}
	}
	if b == nil {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: b.Retry}, nil
}

// apps are c's apps, those being deleted included: the one that answers in
// the channel and the ones it made.
func (r *ChannelReconciler) apps(ctx context.Context, c *model.Channel) (answers, made []model.App, err error) {
	all, err := r.Store.Apps().ListAll(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range all {
		if a.Channel != c.ID {
			continue
		}
		t, err := r.Store.Templates().Get(ctx, a.Template)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, nil, err
		}
		if err == nil && t.Spec.Kind == model.KindChannel {
			answers = append(answers, a)
		} else {
			made = append(made, a)
		}
	}
	return answers, made, nil
}

// over reports whether c is to be removed. An unused one is closed first,
// so a question that comes meanwhile gets another.
func (r *ChannelReconciler) over(ctx context.Context, c *model.Channel) (bool, error) {
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	if c.Closed() || now.Sub(c.UsedAt) < channelUnused {
		return c.Closed(), nil
	}
	if _, made, err := r.apps(ctx, c); err != nil || len(made) > 0 {
		return false, err
	}
	return true, r.Store.Channels().Close(ctx, c.ID, now)
}

// remove takes c away as far as it can now.
func (r *ChannelReconciler) remove(ctx context.Context, c *model.Channel) (ctrl.Result, error) {
	answers, made, err := r.apps(ctx, c)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, a := range answers {
		if !a.DeletedAt.IsZero() {
			continue
		}
		if err := r.Store.Apps().MarkDeleted(ctx, model.Actor{System: model.SystemController}, a.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return ctrl.Result{}, err
		}
	}
	switch {
	case len(answers) > 0:
		return ctrl.Result{RequeueAfter: homeWaitRetry}, nil
	case len(made) > 0:
		return ctrl.Result{}, nil // the hourly look finds them gone
	}
	if c.Status.ClaimName != "" {
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: c.Namespace, Name: c.Status.ClaimName}}
		if err := r.Delete(ctx, claim); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.Store.Channels().Delete(ctx, c.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// step makes and readies the claim. It changes c.Status in memory.
func (r *ChannelReconciler) step(ctx context.Context, c *model.Channel) (*blocked, error) {
	if c.Status.Prepared {
		return nil, nil
	}
	cs, err := rows.Cluster(ctx, r.Rows)
	if err != nil {
		return nil, err
	}
	if c.Status.ClaimName == "" {
		if b, err := r.bind(ctx, c, cs); b != nil || err != nil {
			return b, err
		}
	}
	uid, gid, err := r.UIDs.UID(ctx, c.Owner)
	if errors.Is(err, ids.ErrNoUID) {
		return &blocked{Code: reasons.IdentityPending, Evidence: []string{"the owner has no user id yet"}, Retry: homeWaitRetry}, nil
	} else if err != nil {
		return nil, err
	}
	home := c.Home()
	owner := jobOwner{
		Namespace: c.Namespace, Label: model.LabelHome, ID: c.ID, Attempts: c.Status.PrepareAttempts,
		Count: func(ctx context.Context, n int) error {
			c.Status.PrepareAttempts = n
			return r.Store.Channels().SetStatus(ctx, c.ID, c.Status)
		},
	}
	res, err := preparer{Client: r.Client, Reader: r.Reader}.run(ctx, owner, "channel", model.RoleHomePrepare, func() *batchv1.Job {
		key := client.ObjectKey{Namespace: c.Namespace, Name: prepareJobNameFor(c.Status.ClaimName)}
		return homePrepareJob(r.Image, key, c.Owner, c.Status.ClaimName, uid, gid, podstorage.CoLocate(r.Backends, &home, cs))
	})
	if err != nil {
		return nil, err
	}
	switch res.outcome {
	case prepareDone:
		c.Status.Prepared = true
		return nil, nil
	case prepareRetry:
		return &blocked{Code: reasons.HomePrepareFailed, Evidence: res.evidence, Retry: homePrepareRetry}, nil
	case prepareForeign, prepareGaveUp:
		return &blocked{Code: reasons.HomePrepareFailed, Evidence: res.evidence}, nil
	}
	if len(res.unmounted) > 0 {
		return &blocked{Code: reasons.HomeMountFailed, Evidence: res.evidence, Retry: jobPoll}, nil
	}
	return &blocked{Code: reasons.HomePreparing, Retry: jobPoll}, nil
}

// bind makes the claim with the backend chosen for homes. Its name is the
// row's id, so one that exists is of an earlier pass.
func (r *ChannelReconciler) bind(ctx context.Context, c *model.Channel, cs *model.ClusterStorage) (*blocked, error) {
	choice := cs.Status.Choice
	if choice == nil || choice.Mode == "" || choice.HomeClass == "" {
		return &blocked{Code: reasons.HomePending, Evidence: []string{"no storage is chosen for homes yet"}, Retry: homeWaitRetry}, nil
	}
	backend, ok := r.Backends[choice.Mode]
	if !ok {
		return &blocked{Code: reasons.HomePending, Evidence: []string{fmt.Sprintf("no storage backend for mode %q", choice.Mode)}, Retry: homeClaimRetry}, nil
	}
	home := c.Home()
	claim := backend.HomeClaim(&home, choice.HomeClass, resource.MustParse(channelSize))
	claim.Name = naming.ChannelClaimName(c.ID)
	claim.Labels[model.LabelChannel] = c.ID
	if err := r.Create(ctx, claim); err != nil && !apierrors.IsAlreadyExists(err) {
		return &blocked{Code: reasons.HomePending, Evidence: []string{"create claim: " + err.Error()}, Retry: homeClaimRetry}, nil
	}
	c.Status.Mode, c.Status.ClaimName, c.Status.StorageClassName = backend.Mode(), claim.Name, choice.HomeClass
	return nil, nil
}

// SetupWithManager reconciles channels as they change and once an hour.
func (r *ChannelReconciler) SetupWithManager(mgr ctrl.Manager, feed *dbsource.Feed) error {
	if r.Store == nil || r.Reader == nil || r.UIDs == nil || len(r.Backends) == 0 || r.Image.Ref == "" {
		return errors.New("storage.ChannelReconciler needs Store, Reader, UIDs, Backends and Image")
	}
	some := func(keep func(*model.Channel) bool) func(context.Context) ([]string, error) {
		return func(ctx context.Context) ([]string, error) {
			all, err := r.Store.Channels().List(ctx)
			return dbsource.IDs(all, func(c *model.Channel) string { return c.ID }, keep), err
		}
	}
	waiting := some(func(c *model.Channel) bool { return !c.Status.Prepared })
	return ctrl.NewControllerManagedBy(mgr).Named("storage-channel").
		WatchesRawSource(managed.Source(dbsource.For(feed.Subscribe(), store.TableChannels, channelResync, some(nil)))).
		WatchesRawSource(managed.Source(dbsource.Fan(feed.Subscribe(), store.TableStorageStatus, func(ctx context.Context, _ string) ([]string, error) { return waiting(ctx) }))).
		Complete(r)
}
