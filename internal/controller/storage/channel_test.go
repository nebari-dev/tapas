package storage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/store"
)

func channelReconciler(t *testing.T, at time.Time) *ChannelReconciler {
	return &ChannelReconciler{
		Client: env(t).k8s, Reader: env(t).k8s, Rows: testRows(t), Image: testImage,
		Backends: testBackends(), UIDs: fixedUIDs(t), Now: func() time.Time { return at },
	}
}

func newChannel(t *testing.T, owner string) model.Channel {
	t.Helper()
	c, err := env(t).db.Channels().Ensure(ctx, homeNS, owner, "T1/C1", time.Now())
	must(t, err)
	return c
}

func reconcileChannel(t *testing.T, r *ChannelReconciler, id string) {
	t.Helper()
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: id}}); err != nil {
		t.Fatal(err)
	}
}

func getChannel(t *testing.T, id string) model.Channel {
	t.Helper()
	c, err := env(t).db.Channels().Get(ctx, id)
	must(t, err)
	return c
}

func ownersJobs(t *testing.T, owner string) []batchv1.Job {
	t.Helper()
	var l batchv1.JobList
	must(t, env(t).k8s.List(ctx, &l, client.InNamespace(homeNS), client.MatchingLabels{model.LabelOwner: owner}))
	return l.Items
}

// channelApp is an app of c from a template of kind.
func channelApp(t *testing.T, c model.Channel, kind string) model.App {
	t.Helper()
	db := env(t).db
	_, err := db.Templates().Put(ctx, model.Actor{Person: "admin"}, model.Template{Name: kind, Source: store.SourceAdmin, Spec: model.TemplateSpec{
		DisplayName: kind, Kind: kind, Image: "example.com/app:1", Port: 8080, Command: []string{"run"},
	}}, 0)
	must(t, err)
	app, err := db.Apps().Create(ctx, model.Actor{Person: c.Owner, Channel: c.ID}, &model.App{Namespace: homeNS, Name: kind, Owner: c.Owner, Template: kind})
	must(t, err)
	return app
}

// channelJobs are the Jobs of c.
func channelJobs(t *testing.T, c model.Channel) (out []batchv1.Job) {
	t.Helper()
	for _, j := range ownersJobs(t, c.Owner) {
		if j.Labels[model.LabelHome] == c.ID {
			out = append(out, j)
		}
	}
	return out
}

// A channel's volumes are two claims of its own, small, never the person's
// home, and nothing that looks for homes takes one for it. One Job has both.
func TestAChannelGetsVolumesOfItsOwn(t *testing.T) {
	t.Parallel()
	homeStorage(t, storageOpts{mode: model.HomeModePerUser, class: "fast", nodes: 1})
	owner := uniqueOwner("alice")
	newHome(t, owner, "10Gi")
	settled(t, homeReconciler(t, env(t).k8s), owner)
	home := getHome(t, owner)

	c, r := newChannel(t, owner), channelReconciler(t, time.Now())
	reconcileChannel(t, r, c.ID)
	names := []string{naming.ChannelPrivateClaimName(c.ID), naming.ChannelClaimName(c.ID)}
	if got := getChannel(t, c.ID); got.Ready() || got.Home().Status.ClaimName != names[0] || got.Work().Status.ClaimName != names[1] {
		t.Fatalf("status = %+v", got.Status)
	}
	for _, name := range names {
		claim := getClaim(t, name)
		if size := claim.Spec.Resources.Requests[corev1.ResourceStorage]; name == home.Status.ClaimName || size.String() != "5Gi" || claim.Labels[model.LabelOwner] != owner || claim.Labels[model.LabelChannel] != c.ID {
			t.Errorf("claim %s of %s labelled %v", name, size.String(), claim.Labels)
		}
		if gen := naming.HomeClaimGen(owner, name); gen >= 1 {
			t.Errorf("the claim %s would be found as a home of generation %d", name, gen)
		}
	}
	reconcileChannel(t, r, c.ID)
	jobs := channelJobs(t, c)
	if len(jobs) != 1 {
		t.Fatalf("%d jobs", len(jobs))
	}
	pod := jobs[0].Spec.Template.Spec
	if v := pod.Volumes; len(v) != 2 || v[0].PersistentVolumeClaim.ClaimName != names[0] || v[1].PersistentVolumeClaim.ClaimName != names[1] || len(pod.Containers[0].VolumeMounts) != 2 {
		t.Errorf("the job mounts %+v", v)
	}
	if p := jobs[0].Spec.PodReplacementPolicy; p == nil || *p != batchv1.Failed {
		t.Errorf("two pods of the job may move files at once: %v", p)
	}
	if args := pod.Containers[0].Args; !slices.Contains(args, "--folder=projects") || !slices.Contains(args, "--folder=samples") {
		t.Errorf("the job runs %q", args)
	}
	finishJob(t, jobs[0], true, "")
	reconcileChannel(t, r, c.ID)
	if got := getChannel(t, c.ID); !got.Ready() || !got.Home().Status.Prepared || !got.Work().Status.Prepared {
		t.Errorf("not ready: %+v", got.Status)
	}
	if after := getHome(t, owner); after.Status.ClaimName != home.Status.ClaimName {
		t.Errorf("the home moved to %s", after.Status.ClaimName)
	}
}

// A channel of an earlier version has all on one claim, its conversations
// too. It is not ready, so nothing of it starts, until a Job that runs once
// every pod with that claim is gone has moved what is private. Its apps keep
// their claim. A version before this one that comes back readies that claim
// again, and then so does this one, with what was written there meanwhile.
func TestAnEarlierChannelsPrivateFilesMoveBeforeItsAppsStart(t *testing.T) {
	t.Parallel()
	homeStorage(t, storageOpts{mode: model.HomeModePerUser, class: "slow", nodes: 1})
	owner := uniqueOwner("alice")
	newHome(t, owner, "10Gi")
	c, r := newChannel(t, owner), channelReconciler(t, time.Now())
	old := naming.ChannelClaimName(c.ID)
	app := channelApp(t, c, "streamlit")
	db := env(t).db
	if _, err := db.Apps().UpdateSpec(ctx, model.Actor{Person: owner, Channel: c.ID}, app.ID, app.Version, func(a *model.App) error { a.File = "votes/app.py"; return nil }); err != nil {
		t.Fatal(err)
	}
	earlier := func() {
		t.Helper()
		must(t, db.Channels().SetStatus(ctx, c.ID, model.HomeStatus{Mode: model.HomeModePerUser, ClaimName: old, StorageClassName: "fast", Prepared: true, PrepareAttempts: 2}))
	}
	earlier()
	if got := getChannel(t, c.ID); got.Ready() || got.Home().Status.Prepared || got.Work().Status.Prepared {
		t.Fatal("it is ready as it is")
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: homeNS, Name: "wide-" + c.ID}, Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "app", Image: "example.com/app:1"}},
		Volumes:    []corev1.Volume{{Name: "home", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: old}}}},
	}}
	must(t, env(t).k8s.Create(ctx, pod))
	reconcileChannel(t, r, c.ID)
	reconcileChannel(t, r, c.ID)
	if jobs := channelJobs(t, c); len(jobs) != 0 {
		t.Fatal("files move while a pod writes them")
	}
	if got := getChannel(t, c.ID); got.Ready() || !strings.Contains(fmt.Sprint(got.Status.Conditions), pod.Name) {
		t.Errorf("it says %+v", got.Status)
	}
	if class := getClaim(t, naming.ChannelPrivateClaimName(c.ID)).Spec.StorageClassName; *class != "fast" {
		t.Errorf("the second claim is of class %s, not the first one's", *class)
	}
	must(t, env(t).k8s.Delete(ctx, pod, client.GracePeriodSeconds(0)))
	moved := map[types.UID]bool{}
	for range 3 {
		reconcileChannel(t, r, c.ID)
		// The finished Job of the move before is still there.
		jobs := slices.DeleteFunc(channelJobs(t, c), func(j batchv1.Job) bool { return moved[j.UID] })
		if got := getChannel(t, c.ID); got.Ready() {
			t.Fatal("ready with no move, so what the earlier version wrote stays with the apps")
		}
		if len(jobs) != 1 || !slices.Contains(jobs[0].Spec.Template.Spec.Containers[0].Args, "--folder=votes") {
			t.Fatalf("jobs %+v", jobs)
		}
		finishJob(t, jobs[0], true, "")
		reconcileChannel(t, r, c.ID)
		got := getChannel(t, c.ID)
		if !got.Ready() || got.Status.ClaimName != old || !slices.Contains(got.Folders(), "votes") {
			t.Errorf("status %+v", got.Status)
		}
		// So the earlier version readies its claim again, and drops the rest.
		if got.Status.Prepared || got.Status.PrepareAttempts != 0 {
			t.Errorf("an earlier version would take it as it is: %+v", got.Status)
		}
		moved[jobs[0].UID] = true
		earlier()
	}
	// A pod of an earlier move, on a node that is cut off, may still write.
	reconcileChannel(t, r, c.ID)
	job := slices.DeleteFunc(channelJobs(t, c), func(j batchv1.Job) bool { return moved[j.UID] })[0]
	mover := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: homeNS, Name: "mover-" + c.ID, Labels: job.Spec.Template.Labels}, Spec: job.Spec.Template.Spec}
	mover.Labels[batchv1.JobNameLabel] = job.Name
	must(t, env(t).k8s.Create(ctx, mover))
	reconcileChannel(t, r, c.ID)
	if got := getChannel(t, c.ID); strings.Contains(fmt.Sprint(got.Status.Conditions), mover.Name) {
		t.Errorf("it waits for its own Job: %+v", got.Status)
	}
	earlier()
	reconcileChannel(t, r, c.ID)
	if got := getChannel(t, c.ID); !strings.Contains(fmt.Sprint(got.Status.Conditions), mover.Name) {
		t.Errorf("two moves at once: %+v", got.Status)
	}
	must(t, env(t).k8s.Delete(ctx, mover, client.GracePeriodSeconds(0)))
}

// A channel nobody asked for long goes, its app first, then its volume, then
// its row; so does a closed one. An app made there keeps the volume, which
// holds its files.
func TestAnUnusedChannelGoesWithItsVolume(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		later  time.Duration
		closed bool
		made   bool
		// appGone and gone are whether the app that answers and the whole
		// channel are removed.
		appGone, gone bool
	}{
		{"used", 29 * 24 * time.Hour, false, false, false, false},
		{"unused", 31 * 24 * time.Hour, false, false, true, true},
		{"unused, with an app", 31 * 24 * time.Hour, false, true, false, false},
		{"closed", time.Minute, true, false, true, true},
		{"closed, with an app", time.Minute, true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			homeStorage(t, storageOpts{mode: model.HomeModePerUser, class: "fast", nodes: 1})
			db, owner := env(t).db, uniqueOwner("alice")
			c := newChannel(t, owner)
			reconcileChannel(t, channelReconciler(t, c.UsedAt), c.ID)
			r := channelReconciler(t, c.UsedAt.Add(tc.later))
			answers := channelApp(t, c, model.KindChannel)
			var made model.App
			if tc.made {
				made = channelApp(t, c, "streamlit")
			}
			if tc.closed {
				must(t, db.Channels().Close(ctx, c.ID, time.Now()))
			}
			reconcileChannel(t, r, c.ID)
			app, err := db.Apps().Get(ctx, answers.ID)
			must(t, err)
			if gone := !app.DeletedAt.IsZero(); gone != tc.appGone {
				t.Fatalf("its app deleted %v, want %v", gone, tc.appGone)
			}
			if tc.made {
				if app, err := db.Apps().Get(ctx, made.ID); err != nil || !app.DeletedAt.IsZero() {
					t.Errorf("the app made there: %+v, %v", app.DeletedAt, err)
				}
			}
			// Until the app is really gone its pod still writes the volume.
			if _, err := db.Channels().Get(ctx, c.ID); err != nil {
				t.Fatalf("the channel went before its app: %v", err)
			}
			if tc.appGone {
				must(t, db.Apps().Purge(ctx, model.Actor{System: model.SystemController}, answers.ID))
			}
			reconcileChannel(t, r, c.ID)
			_, err = db.Channels().Get(ctx, c.ID)
			if gone := errors.Is(err, store.ErrNotFound); gone != tc.gone {
				t.Errorf("gone %v (%v), want %v", gone, err, tc.gone)
			}
			for _, claim := range []string{naming.ChannelClaimName(c.ID), naming.ChannelPrivateClaimName(c.ID)} {
				pvc := &corev1.PersistentVolumeClaim{}
				err = env(t).k8s.Get(ctx, client.ObjectKey{Namespace: homeNS, Name: claim}, pvc)
				if gone := apierrors.IsNotFound(err) || err == nil && !pvc.DeletionTimestamp.IsZero(); gone != tc.gone {
					t.Errorf("%s gone %v (%v), want %v", claim, gone, err, tc.gone)
				}
			}
			// The app made there goes on, on volumes that are made ready.
			if tc.closed && tc.made {
				for _, j := range channelJobs(t, c) {
					finishJob(t, j, true, "")
				}
				reconcileChannel(t, r, c.ID)
				if c := getChannel(t, c.ID); !c.Ready() {
					t.Errorf("the app left there never starts: %+v", c.Status)
				}
			}
		})
	}
}
