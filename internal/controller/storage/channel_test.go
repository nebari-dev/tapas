package storage

import (
	"errors"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// A channel's volume is a claim of its own, small, never the person's home,
// and nothing that looks for homes takes it for one.
func TestAChannelGetsAVolumeOfItsOwn(t *testing.T) {
	t.Parallel()
	homeStorage(t, storageOpts{mode: model.HomeModePerUser, class: "fast", nodes: 1})
	owner := uniqueOwner("alice")
	newHome(t, owner, "10Gi")
	settled(t, homeReconciler(t, env(t).k8s), owner)
	home := getHome(t, owner)

	c, r := newChannel(t, owner), channelReconciler(t, time.Now())
	reconcileChannel(t, r, c.ID)
	got := getChannel(t, c.ID)
	if got.Status.ClaimName == "" || got.Status.ClaimName == home.Status.ClaimName || got.Status.Prepared {
		t.Fatalf("status = %+v, the home's claim is %s", got.Status, home.Status.ClaimName)
	}
	claim := getClaim(t, got.Status.ClaimName)
	if size := claim.Spec.Resources.Requests[corev1.ResourceStorage]; size.String() != "5Gi" || claim.Labels[model.LabelOwner] != owner {
		t.Errorf("claim of %s labelled %v", size.String(), claim.Labels)
	}
	reconcileChannel(t, r, c.ID)
	var jobs []string
	for _, j := range ownersJobs(t, owner) {
		if j.Labels[model.LabelHome] != c.ID {
			continue
		}
		jobs = append(jobs, j.Name)
		if v := j.Spec.Template.Spec.Volumes; len(v) != 1 || v[0].PersistentVolumeClaim.ClaimName != claim.Name {
			t.Errorf("the job mounts %+v", v)
		}
		finishJob(t, j, true, "")
	}
	if len(jobs) != 1 {
		t.Fatalf("prepare jobs %v", jobs)
	}
	reconcileChannel(t, r, c.ID)
	if got := getChannel(t, c.ID); !got.Status.Prepared {
		t.Errorf("not prepared: %+v", got.Status)
	}
	if gen := naming.HomeClaimGen(owner, claim.Name); gen >= 1 {
		t.Errorf("the claim %s would be found as a home of generation %d", claim.Name, gen)
	}
	if after := getHome(t, owner); after.Status.ClaimName != home.Status.ClaimName {
		t.Errorf("the home moved to %s", after.Status.ClaimName)
	}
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
			claim := getChannel(t, c.ID).Status.ClaimName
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
			pvc := &corev1.PersistentVolumeClaim{}
			err = env(t).k8s.Get(ctx, client.ObjectKey{Namespace: homeNS, Name: claim}, pvc)
			if gone := apierrors.IsNotFound(err) || err == nil && !pvc.DeletionTimestamp.IsZero(); gone != tc.gone {
				t.Errorf("volume gone %v (%v), want %v", gone, err, tc.gone)
			}
		})
	}
}
