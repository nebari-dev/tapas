package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/appfiles"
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
	// channelSize is the size of each of a channel's two volumes.
	channelSize = "5Gi"
	// channelUnused is how long a channel nobody asks anything is kept.
	channelUnused = 30 * 24 * time.Hour
	// channelResync is how often unused channels are looked for.
	channelResync = time.Hour
	// channelPrepareDeadline is prepareDeadline for a Job that may have the
	// files of a channel to move. One that is cut off goes on in the next.
	channelPrepareDeadline = 3600
	// workVolume is the second volume of that Job; its first is the home's.
	workVolume    = "work"
	workMountPath = "/work-root"
)

// ChannelReconciler gives every channel (model.Channel) its two volumes: one
// for the folders of the apps made there, one for what is private to its
// agent, its saved conversations above all. One Job readies both, and moves
// what is private off the first where an earlier version had all on that. It
// runs while no pod has either, and none gets one before it is done
// (Channel.Ready).
//
// It removes a channel that is closed or was not asked anything for
// channelUnused: the app that answers there, then the claims and the row.
// While an app made there exists they stay, as they hold that app's files.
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
		if left, res, err := r.remove(ctx, &c); err != nil || !left || c.Ready() {
			return res, err
		}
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

// remove takes c away as far as it can now. left is whether only apps made
// there are left, which go on running on its volume.
func (r *ChannelReconciler) remove(ctx context.Context, c *model.Channel) (left bool, res ctrl.Result, err error) {
	answers, made, err := r.apps(ctx, c)
	if err != nil {
		return false, ctrl.Result{}, err
	}
	for _, a := range answers {
		if !a.DeletedAt.IsZero() {
			continue
		}
		if err := r.Store.Apps().MarkDeleted(ctx, model.Actor{System: model.SystemController}, a.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, ctrl.Result{}, err
		}
	}
	switch {
	case len(answers) > 0:
		return false, ctrl.Result{RequeueAfter: homeWaitRetry}, nil
	case len(made) > 0:
		return true, ctrl.Result{}, nil // the hourly look finds them gone
	}
	for _, name := range []string{naming.ChannelClaimName(c.ID), naming.ChannelPrivateClaimName(c.ID)} {
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: c.Namespace, Name: name}}
		if err := r.Delete(ctx, claim); client.IgnoreNotFound(err) != nil {
			return false, ctrl.Result{}, err
		}
	}
	if err := r.Store.Channels().Delete(ctx, c.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, ctrl.Result{}, err
	}
	return false, ctrl.Result{}, nil
}

// step makes and readies the claims. It changes c.Status in memory.
func (r *ChannelReconciler) step(ctx context.Context, c *model.Channel) (*blocked, error) {
	if c.Ready() {
		return nil, nil
	}
	cs, err := rows.Cluster(ctx, r.Rows)
	if err != nil {
		return nil, err
	}
	if c.Status.Channel == nil {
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
	home, work := c.Home(), c.Work()
	jobName := prepareJobNameFor(work.Status.ClaimName + "-" + c.Status.Channel.Move)
	if busy, err := r.busy(ctx, c, jobName, home.Status.ClaimName, work.Status.ClaimName); err != nil {
		return nil, err
	} else if busy != "" {
		// An app an earlier version started: the app controller stops it.
		return &blocked{Code: reasons.HomePreparing, Evidence: []string{"waits for " + busy + " to stop"}, Retry: jobPoll}, nil
	}
	owner := jobOwner{
		Namespace: c.Namespace, Label: model.LabelHome, ID: c.ID, Attempts: c.Status.PrepareAttempts,
		Count: func(ctx context.Context, n int) error {
			c.Status.PrepareAttempts = n
			return r.Store.Channels().SetStatus(ctx, c.ID, c.Status)
		},
	}
	res, err := preparer{Client: r.Client, Reader: r.Reader}.run(ctx, owner, "channel", model.RoleHomePrepare, func() *batchv1.Job {
		key := client.ObjectKey{Namespace: c.Namespace, Name: jobName}
		job := homePrepareJob(r.Image, key, c.Owner, home.Status.ClaimName, uid, gid, podstorage.CoLocate(r.Backends, &home, cs))
		withWork(job, work.Status.ClaimName, uid, gid, c.Folders())
		return job
	})
	if err != nil {
		return nil, err
	}
	switch res.outcome {
	case prepareDone:
		c.Status.Channel.Ready = true
		// A version before this one counts on from here (ChannelVolumes.Ready).
		c.Status.PrepareAttempts = 0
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

// withWork is job, which readies a channel's private volume, made to ready
// the one with folders too, which claim is, and to move there what belongs
// there. One pod has both, so disks that one node attaches at a time are made
// where the same node can attach the two.
func withWork(job *batchv1.Job, claim string, uid, gid int64, folders []string) {
	pod := &job.Spec.Template.Spec
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: workVolume, VolumeSource: corev1.VolumeSource{
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
	}})
	c := &pod.Containers[0]
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: workVolume, MountPath: workMountPath})
	c.Args = []string{"storage", "prepare-channel", "--private", prepareMountPath, "--work", workMountPath,
		"--uid", fmt.Sprint(uid), "--gid", fmt.Sprint(gid), "--mode", prepareMode}
	for _, f := range folders {
		c.Args = append(c.Args, "--folder="+f)
	}
	*job.Spec.ActiveDeadlineSeconds = channelPrepareDeadline
	// One pod at a time: by default another starts while the one before it is
	// still ending, and both would move files.
	job.Spec.PodReplacementPolicy = ptr.To(batchv1.Failed)
}

// busy names a pod that has one of claims and may still write there, "" for
// none. Those of the Job called job do not count; those of an earlier move do.
func (r *ChannelReconciler) busy(ctx context.Context, c *model.Channel, job string, claims ...string) (string, error) {
	var pods corev1.PodList
	if err := r.Reader.List(ctx, &pods, client.InNamespace(c.Namespace)); err != nil {
		return "", err
	}
	for _, p := range pods.Items {
		if p.Labels[batchv1.JobNameLabel] == job || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim != nil && slices.Contains(claims, v.PersistentVolumeClaim.ClaimName) {
				return p.Name, nil
			}
		}
	}
	return "", nil
}

// bind makes the claims with the backend chosen for homes, the second like
// the first where there is one of an earlier version. Their names are of the
// row's id, so one that exists is of an earlier pass.
func (r *ChannelReconciler) bind(ctx context.Context, c *model.Channel, cs *model.ClusterStorage) (*blocked, error) {
	mode, class := c.Status.Mode, c.Status.StorageClassName
	if c.Status.ClaimName == "" {
		choice := cs.Status.Choice
		if choice == nil || choice.Mode == "" || choice.HomeClass == "" {
			return &blocked{Code: reasons.HomePending, Evidence: []string{"no storage is chosen for homes yet"}, Retry: homeWaitRetry}, nil
		}
		mode, class = choice.Mode, choice.HomeClass
	}
	backend, ok := r.Backends[mode]
	if !ok {
		return &blocked{Code: reasons.HomePending, Evidence: []string{fmt.Sprintf("no storage backend for mode %q", mode)}, Retry: homeClaimRetry}, nil
	}
	folders, err := r.folders(ctx, c)
	if err != nil {
		return nil, err
	}
	home, work := c.Home(), c.Work()
	for _, h := range []*model.Home{&work, &home} {
		claim := backend.HomeClaim(h, class, resource.MustParse(channelSize))
		claim.Name = h.Status.ClaimName
		claim.Labels[model.LabelChannel] = c.ID
		if err := r.Create(ctx, claim); err != nil && !apierrors.IsAlreadyExists(err) {
			return &blocked{Code: reasons.HomePending, Evidence: []string{"create claim: " + err.Error()}, Retry: homeClaimRetry}, nil
		}
	}
	c.Status.Mode, c.Status.ClaimName, c.Status.StorageClassName = backend.Mode(), work.Status.ClaimName, class
	c.Status.Prepared, c.Status.PrepareAttempts = false, 0
	c.Status.Channel = &model.ChannelVolumes{PrivateClaimName: home.Status.ClaimName, Folders: folders, Move: strings.ToLower(rand.Text()[:8])}
	return nil, nil
}

// folders are the folders at the top of the home that hold apps:
// model.ChannelFolders, and those an app made by an earlier version is in.
func (r *ChannelReconciler) folders(ctx context.Context, c *model.Channel) ([]string, error) {
	_, made, err := r.apps(ctx, c)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(model.ChannelFolders)
	for _, a := range made {
		if a.File == "" || a.Source != nil || appfiles.Check(a.File) != nil {
			continue
		}
		if top, _, _ := strings.Cut(appfiles.Folder(a.File), "/"); !slices.Contains(out, top) {
			out = append(out, top)
		}
	}
	return out, nil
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
	waiting := some(func(c *model.Channel) bool { return !c.Ready() })
	return ctrl.NewControllerManagedBy(mgr).Named("storage-channel").
		WatchesRawSource(managed.Source(dbsource.For(feed.Subscribe(), store.TableChannels, channelResync, some(nil)))).
		WatchesRawSource(managed.Source(dbsource.Fan(feed.Subscribe(), store.TableStorageStatus, func(ctx context.Context, _ string) ([]string, error) { return waiting(ctx) }))).
		Complete(r)
}
