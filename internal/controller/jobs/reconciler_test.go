package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/capacity/nodes"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/controller/ctrltest"
	"github.com/nebari-dev/javo/internal/controller/dbsource"
	"github.com/nebari-dev/javo/internal/controller/loop/managed"
	"github.com/nebari-dev/javo/internal/controller/manager"
	"github.com/nebari-dev/javo/internal/executor/kube"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
	"github.com/nebari-dev/javo/internal/workload"
)

const owner = "alice-1a2b3c4d"

var (
	bg         = context.Background()
	actor      = model.Actor{Person: owner}
	k8s        client.Client
	restConfig *rest.Config
	scheme     = runtime.NewScheme()
	// fixedNow keeps the next 06:00 Berlin run days away, so nextRunTimes does
	// not move while a test runs.
	fixedNow = time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	nsCount  atomic.Int32
)

func TestMain(m *testing.M) {
	rest, stop, err := ctrltest.Start()
	if err != nil {
		panic(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		panic(err)
	}
	k8s, err = client.New(rest, client.Options{Scheme: scheme})
	if err != nil {
		panic(err)
	}
	restConfig = rest
	code := m.Run()
	stop()
	os.Exit(code)
}

// access is the test Access: it answers allow for every owner.
type access struct{ allow atomic.Bool }

func (a *access) MayUse(context.Context, string, *model.Template) (bool, error) {
	return a.allow.Load(), nil
}

// harness is one namespace and one database with their own manager, so tests
// do not see each other's objects.
type harness struct {
	t      *testing.T
	ns     string
	db     *store.Store
	access *access
	rec    *Reconciler
	stop   func()
	// configure changes the reconciler before it starts.
	configure func(*Reconciler)
	// managedOnly makes the executor keep to managed namespaces.
	managedOnly bool
}

func newHarness(t *testing.T) *harness { return newHarnessWith(t, nil) }

// newHarnessWith is newHarness with the reconciler changed by configure
// before it starts.
func newHarnessWith(t *testing.T, configure func(*Reconciler)) *harness {
	t.Helper()
	h := &harness{t: t, ns: fmt.Sprintf("jobs-%d", nsCount.Add(1)), db: storetest.New(t), access: &access{}, configure: configure}
	h.access.allow.Store(true)
	if err := k8s.Create(bg, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: h.ns}}); err != nil {
		t.Fatal(err)
	}
	h.start()
	// A closure, not h.stop itself: a test that restarts the controller
	// replaces h.stop, and the manager running at the end is the one to stop.
	t.Cleanup(func() { h.stop() })
	return h
}

// newReconciler builds a reconciler over the harness's database whose runs
// are Jobs of the cluster as e sees it.
func (h *harness) newReconciler(e *kube.Executor) *Reconciler {
	r := &Reconciler{
		Exec: e.Runs(), Legacy: e.Runs(), Secrets: kube.Secrets{Reader: k8s, Client: k8s, Runs: true}, OnKubernetes: true,
		Store: h.db, RunnerImage: podspec.Image{Ref: "example.com/javo:9"},
		Storage: podstorage.Resolver{Homes: h.db.Homes(), Folders: h.db.SharedFolders()},
		Access:  h.access, Now: func() time.Time { return fixedNow },
		// A short resync stands in for announcements the tests make by
		// writing to the database behind the store's back.
		ResyncEvery: 200 * time.Millisecond,
	}
	if h.configure != nil {
		h.configure(r)
	}
	return r
}

// start runs a manager and returns when it is stopped by h.stop.
func (h *harness) start() {
	h.t.Helper()
	// The controller's own cache rules (manager.Options), so a run is judged
	// from exactly what the controller can see.
	opts := manager.Options(scheme, []string{h.ns}, "0", "0")
	opts.LeaderElection = false
	opts.Controller = ctrlconfig.Controller{SkipNameValidation: ptr.To(true)}
	mgr, err := ctrl.NewManager(restConfig, opts)
	if err != nil {
		h.t.Fatal(err)
	}
	exec := &kube.Executor{Machines: nodes.Source{Reader: mgr.GetClient()}, ManagedOnly: h.managedOnly}
	if err := exec.SetupWithManager(mgr); err != nil {
		h.t.Fatal(err)
	}
	r := h.newReconciler(exec)
	feed := dbsource.NewFeed(h.db.Changes())
	if err := r.Setup(managed.Driver(mgr), feed); err != nil {
		h.t.Fatal(err)
	}
	h.rec = r
	// The informers the controller watches start with the caches, not when
	// the controller starts, so they are synced before the wait below ends
	// and the controller's first reconcile does not wait for them.
	for _, o := range []client.Object{&batchv1.Job{}, &batchv1.CronJob{}, &corev1.Event{}} {
		if _, err := mgr.GetCache().GetInformer(bg, o); err != nil {
			h.t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(bg)
	if err := h.db.StartFeed(ctx); err != nil {
		h.t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); feed.Run(ctx) }()
	go func() {
		defer wg.Done()
		if err := mgr.Start(ctx); err != nil {
			h.t.Error(err)
		}
	}()
	h.stop = func() { cancel(); wg.Wait() }
	// Tests call Reconcile at once: wait until the cache it reads is filled.
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		h.t.Fatal("the controller's caches did not sync")
	}
}

func (h *harness) tplName() string { return "lab" }

func (h *harness) template(mutate func(*model.TemplateSpec)) model.Template {
	h.t.Helper()
	spec := model.TemplateSpec{
		DisplayName: "Lab", Kind: "jupyterlab", Image: "example.com/lab:1", Port: 8888,
		Command: []string{"lab"}, Args: []string{"--base-url", "{{.BaseURL}}"},
		Jobs: &model.TemplateJobs{Engines: []string{"papermill", "command"}, Kernels: []string{"python3"}},
	}
	if mutate != nil {
		mutate(&spec)
	}
	tpl, err := h.db.Templates().Put(bg, actor, model.Template{Name: h.tplName(), Source: store.SourceAdmin, Spec: spec}, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return tpl
}

func (h *harness) definition(name string, mutate func(*model.Job)) model.Job {
	h.t.Helper()
	j := &model.Job{
		Namespace: h.ns, Name: name, Owner: owner,
		Spec: model.JobSpec{
			Template: h.tplName(), Engine: "papermill", Kernel: "python3",
			Source:   model.JobSource{Path: "reports/nightly.ipynb"},
			Schedule: &model.JobSchedule{Cron: "0 6 * * 1-5", TimeZone: "Europe/Berlin", Concurrency: "Forbid"},
		},
	}
	if mutate != nil {
		mutate(j)
	}
	got, err := h.db.Jobs().Create(bg, model.Actor{Person: j.Owner}, j)
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

func (h *harness) cronJob(j model.Job) *batchv1.CronJob {
	return &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: jobName(&j), Namespace: h.ns}}
}

func (h *harness) job(id string) model.Job {
	j, err := h.db.Jobs().Get(bg, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return j
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (h *harness) waitPhase(j model.Job, phase string) model.Job {
	h.t.Helper()
	var got model.Job
	eventually(h.t, j.Name+" phase "+phase, func() bool {
		got = h.job(j.ID)
		return got.Status.Phase == phase
	})
	return got
}

func condReason(j model.Job, typ string) string {
	for _, c := range j.Status.Conditions {
		if c.Type == typ {
			return c.Reason
		}
	}
	return ""
}

func (h *harness) cronJobExists(j model.Job) bool {
	cj := h.cronJob(j)
	err := k8s.Get(bg, client.ObjectKeyFromObject(cj), cj)
	return err == nil
}

// scheduledJob is a Job as the CronJob controller makes it: labels and
// template from the CronJob's jobTemplate, no finalizer.
func (h *harness) scheduledJob(j model.Job, tpl model.Template, name string) *batchv1.Job {
	h.t.Helper()
	return h.scheduledJobAt(j, tpl, name, fixedNow)
}

// scheduledJobAt is scheduledJob for the slot at.
func (h *harness) scheduledJobAt(j model.Job, tpl model.Template, name string, at time.Time) *batchv1.Job {
	h.t.Helper()
	k := h.cronJobsJob(j, tpl, name, at)
	if err := k8s.Create(bg, k); err != nil {
		h.t.Fatal(err)
	}
	return k
}

// cronJobsJob is a Job called name as the CronJob of an earlier version
// made them for the job's slot at: a scheduled run with no finalizer and
// no time to live, reading the secrets its CronJob owned.
func (h *harness) cronJobsJob(j model.Job, tpl model.Template, name string, at time.Time) *batchv1.Job {
	h.t.Helper()
	run, err := plan(Inputs{Job: &j, Template: &tpl, RunnerImage: podspec.Image{Ref: "example.com/javo:9"}}, name, "", nil, jobName(&j)+".job-secrets")
	if err != nil {
		h.t.Fatal(err)
	}
	run.Batch.Slot = at
	k := kube.RenderRun(run, podspec.Isolation{})
	k.Finalizers, k.Spec.TTLSecondsAfterFinished = nil, nil
	return k
}

// requestRun asks for a run as the gateway does and waits until the
// controller has made its Job.
func (h *harness) requestRun(j model.Job, params map[string]string) (model.Run, *batchv1.Job) {
	h.t.Helper()
	run, err := h.db.Jobs().RequestRun(bg, actor, j.ID, params)
	if err != nil {
		h.t.Fatal(err)
	}
	run = h.waitRunWhere(j, run.ID, " to start", func(r model.Run) bool { return r.Handle != "" })
	k := &batchv1.Job{}
	eventually(h.t, "the run's Job", func() bool {
		return k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: run.Handle}, k) == nil
	})
	return run, k
}

// failJob stands in for the Job controller (envtest runs none): it adds a pod
// whose app container ended with the given termination message, then marks the
// Job Failed.
func (h *harness) failJob(j *batchv1.Job, message string) {
	h.t.Helper()
	// The Job controller gives a pod the Job template's labels plus job-name.
	podLabels := map[string]string{kube.LabelJobName: j.Name}
	maps.Copy(podLabels, j.Spec.Template.Labels)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: j.Name + "-pod", Namespace: h.ns, Labels: podLabels},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: podspec.ContainerName, Image: "example.com/lab:1"}}},
	}
	if err := k8s.Create(bg, pod); err != nil {
		h.t.Fatal(err)
	}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: podspec.ContainerName, State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{ExitCode: 65, Reason: "Error", Message: message}}}}
	if err := k8s.Status().Update(bg, pod); err != nil {
		h.t.Fatal(err)
	}
	start := metav1.NewTime(fixedNow.Add(-2 * time.Minute))
	end := metav1.NewTime(fixedNow.Add(-time.Minute))
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		got := &batchv1.Job{}
		if err := k8s.Get(bg, client.ObjectKeyFromObject(j), got); err != nil {
			return err
		}
		got.Status.StartTime = &start
		got.Status.Failed = 1
		got.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue, Reason: "PodFailurePolicy", LastTransitionTime: end},
			{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "PodFailurePolicy", LastTransitionTime: end},
		}
		return k8s.Status().Update(bg, got)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) hasFinalizer(name string) (found, exists bool) {
	j := &batchv1.Job{}
	err := k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: name}, j)
	if apierrors.IsNotFound(err) {
		return false, false
	}
	for _, f := range j.Finalizers {
		if f == kube.FinalizerRecordRun {
			return true, true
		}
	}
	return false, true
}

func (h *harness) runs(j model.Job) []model.Run {
	runs, err := h.db.Jobs().Runs(bg, j.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return runs
}

// runOfHandle is the run recorded for the Kubernetes Job of that name.
func (h *harness) runOfHandle(j model.Job, k8sJob string) (model.Run, bool) {
	for _, r := range h.runs(j) {
		if r.Handle == k8sJob {
			return r, true
		}
	}
	return model.Run{}, false
}

// waitRun returns the run of the Kubernetes Job as soon as it is recorded,
// Running or not.
func (h *harness) waitRun(j model.Job, k8sJob string) model.Run {
	h.t.Helper()
	var got model.Run
	eventually(h.t, "run of "+k8sJob+" in "+j.Name, func() bool {
		var ok bool
		got, ok = h.runOfHandle(j, k8sJob)
		return ok
	})
	return got
}

// waitFinalRun returns the run once its outcome is final. The controller can
// record a Job as Running before failJob marks it Failed.
func (h *harness) waitFinalRun(j model.Job, k8sJob string) model.Run {
	h.t.Helper()
	var got model.Run
	eventually(h.t, "run of "+k8sJob+" in "+j.Name+" to finish", func() bool {
		var ok bool
		got, ok = h.runOfHandle(j, k8sJob)
		return ok && final(got.Outcome)
	})
	return got
}

func (h *harness) waitRunWhere(j model.Job, runID, what string, ok func(model.Run) bool) model.Run {
	h.t.Helper()
	var got model.Run
	eventually(h.t, "run "+runID+" in "+j.Name+what, func() bool {
		r, err := h.db.Jobs().Run(bg, runID)
		got = r
		return err == nil && ok(r)
	})
	return got
}

const cellErrorMessage = `{"reason":"CellError","message":"Cell 7 raised KeyError: 'region'","outputPath":"jobs/nightly/run"}`

func TestAScheduledJobIsReadyAndShowsItsNextRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)

	got := h.waitPhase(d, model.JobPhaseReady)
	if len(got.Status.NextRunTimes) != 3 {
		t.Fatalf("nextRunTimes = %v, want 3", got.Status.NextRunTimes)
	}
	if condReason(got, model.ConditionValid) != string(reasons.Ready) || condReason(got, model.ConditionScheduled) != string(reasons.Ready) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
	if got.Status.ObservedVersion != got.Version {
		t.Fatalf("observed version %d, want %d", got.Status.ObservedVersion, got.Version)
	}
	// The controller fires the schedule itself: nothing is made for it
	// where the runs run.
	if h.cronJobExists(d) {
		t.Fatal("a CronJob was made for the schedule")
	}
}

func TestAPausedJobShowsNoNextRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", func(j *model.Job) { j.Spec.Schedule.Paused = true })

	got := h.waitPhase(d, model.JobPhasePaused)
	if len(got.Status.NextRunTimes) != 0 {
		t.Fatalf("paused job shows next runs %v", got.Status.NextRunTimes)
	}
	if condReason(got, model.ConditionScheduled) != string(reasons.SchedulePaused) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
}

func TestAJobWithoutScheduleShowsNoNextRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("once", func(j *model.Job) { j.Spec.Schedule = nil })

	got := h.waitPhase(d, model.JobPhaseReady)
	if len(got.Status.NextRunTimes) != 0 || condReason(got, model.ConditionScheduled) != "" {
		t.Fatalf("status of an on-demand job = %+v", got.Status)
	}
}

func TestRemovingTheScheduleEndsTheNextRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)

	if _, err := h.db.Jobs().UpdateSpec(bg, actor, d.ID, h.job(d.ID).Version, func(j *model.Job) error {
		j.Spec.Schedule = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "no next runs", func() bool {
		st := h.job(d.ID).Status
		return len(st.NextRunTimes) == 0 && st.FiredThrough.IsZero()
	})
}

func TestTemplateMissingBlocksThenRecovers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)

	if err := h.db.Templates().Delete(bg, actor, h.tplName()); err != nil {
		t.Fatal(err)
	}
	got := h.waitPhase(d, model.JobPhaseBlocked)
	if condReason(got, model.ConditionValid) != string(reasons.TemplateMissing) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
	if condReason(got, model.ConditionScheduled) != string(reasons.TemplateMissing) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}

	h.template(nil)
	got = h.waitPhase(d, model.JobPhaseReady)
	if condReason(got, model.ConditionScheduled) != string(reasons.Ready) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
}

func TestOwnerLosingAccessBlocks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	h.access.allow.Store(false)
	d := h.definition("nightly", nil)

	got := h.waitPhase(d, model.JobPhaseBlocked)
	if condReason(got, model.ConditionValid) != string(reasons.OwnerLostAccess) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
	if !got.Status.FiredThrough.IsZero() || len(got.Status.NextRunTimes) != 0 {
		t.Fatalf("a blocked job that never could run has a schedule going: %+v", got.Status)
	}
}

func TestTemplateProblemsMakeJobInvalid(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate func(*model.TemplateSpec)
		def    func(*model.Job)
		want   reasons.Code
	}{
		"no jobs":        {mutate: func(s *model.TemplateSpec) { s.Jobs = nil }, want: reasons.JobsNotAllowed},
		"engine missing": {def: func(j *model.Job) { j.Spec.Engine, j.Spec.Kernel = "quarto", "" }, want: reasons.EngineMissing},
		"kernel missing": {def: func(j *model.Job) { j.Spec.Kernel = "ir" }, want: reasons.KernelMissing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.template(tc.mutate)
			d := h.definition("nightly", tc.def)
			got := h.waitPhase(d, model.JobPhaseInvalid)
			if condReason(got, model.ConditionValid) != string(tc.want) {
				t.Fatalf("conditions = %+v, want reason %s", got.Status.Conditions, tc.want)
			}
		})
	}
}

// The API refuses a bad schedule, so one can only be stored by hand (or by a
// time zone database that no longer knows the zone); the controller then
// marks the job invalid instead of making a CronJob.
func TestInvalidScheduleMakesJobInvalid(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	h.access.allow.Store(false) // keeps the job quiet until its spec is bad
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseBlocked)
	bad := d.Spec
	bad.Schedule = &model.JobSchedule{Cron: "not a cron", TimeZone: "Europe/Berlin", Concurrency: "Forbid"}
	spec, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, h.db, "UPDATE jobs SET spec = ? WHERE id = ?", string(spec), d.ID)
	h.access.allow.Store(true)

	got := h.waitPhase(d, model.JobPhaseInvalid)
	if condReason(got, model.ConditionValid) != string(reasons.ScheduleInvalid) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
	if len(got.Status.NextRunTimes) != 0 {
		t.Fatalf("an invalid schedule shows next runs %v", got.Status.NextRunTimes)
	}
}

func TestRequestedRunBecomesAJobAndItsFailureIsRecorded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	req, k := h.requestRun(d, nil)
	if f, _ := h.hasFinalizer(k.Name); !f {
		t.Fatal("a manual Job must carry the record-run finalizer from creation")
	}
	h.failJob(k, cellErrorMessage)

	run := h.waitFinalRun(d, k.Name)
	if run.ID != req.ID {
		t.Fatalf("the Job's outcome went to run %s, want the requested row %s", run.ID, req.ID)
	}
	if run.Outcome != model.RunOutcomeFailed || run.Reason != string(reasons.CellError) || run.Trigger != "manual" {
		t.Fatalf("run = %+v", run)
	}
	if run.Message != "Cell 7 raised KeyError: 'region'" || run.OutputPath != "jobs/nightly/run" {
		t.Fatalf("run = %+v", run)
	}
	eventually(t, "finalizer removed", func() bool { f, exists := h.hasFinalizer(k.Name); return exists && !f })
}

func TestRunningJobKeepsItsFinalizer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	_, k := h.requestRun(d, nil)

	run := h.waitRun(d, k.Name)
	if run.Outcome != model.RunOutcomeRunning {
		t.Fatalf("run = %+v", run)
	}
	if f, _ := h.hasFinalizer(k.Name); !f {
		t.Fatal("finalizer removed from a Job that has not finished")
	}
}

func TestScheduledJobGetsFinalizerAndARun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	tpl := h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	k := h.scheduledJob(d, tpl, "nightly-29")

	eventually(t, "finalizer added", func() bool { f, _ := h.hasFinalizer(k.Name); return f })
	if run := h.waitRun(d, k.Name); run.Trigger != "schedule" || run.ScheduledTime.IsZero() {
		t.Fatalf("run = %+v", run)
	}
}

// The CronJob history limit deletes finished Jobs; the run
// must already be in the database by then.
func TestRunRecordedBeforeJobDeleted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	tpl := h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	k := h.scheduledJob(d, tpl, "nightly-29")
	eventually(t, "finalizer added", func() bool { f, _ := h.hasFinalizer(k.Name); return f })

	h.failJob(k, cellErrorMessage)
	if err := k8s.Delete(bg, k, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
		t.Fatal(err)
	}

	run := h.waitFinalRun(d, k.Name)
	if run.Reason != string(reasons.CellError) {
		t.Fatalf("run = %+v", run)
	}
	eventually(t, "job gone", func() bool { _, exists := h.hasFinalizer(k.Name); return !exists })
}

// A Job that fails and is deleted while the controller is
// down is held by its finalizer until the next controller records it.
func TestRunRecordedAfterControllerRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	tpl := h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	k := h.scheduledJob(d, tpl, "nightly-29")
	eventually(t, "finalizer added", func() bool { f, _ := h.hasFinalizer(k.Name); return f })

	h.stop()
	h.failJob(k, cellErrorMessage)
	if err := k8s.Delete(bg, k, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
		t.Fatal(err)
	}
	if _, exists := h.hasFinalizer(k.Name); !exists {
		t.Fatal("job vanished while the controller was down")
	}
	h.start()

	if run := h.waitFinalRun(d, k.Name); run.Reason != string(reasons.CellError) {
		t.Fatalf("run = %+v", run)
	}
	eventually(t, "job gone", func() bool { _, exists := h.hasFinalizer(k.Name); return !exists })
}

// Deleting a job removes its CronJob and Jobs (a Job held by the finalizer
// is released first: its run has nowhere to be recorded) and then the row.
func TestDeletingAJobRemovesItsObjectsAndRow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	_, k := h.requestRun(d, nil)

	if err := h.db.Jobs().MarkDeleted(bg, actor, d.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "row purged", func() bool {
		_, err := h.db.Jobs().Get(bg, d.ID)
		return err == store.ErrNotFound
	})
	if _, exists := h.hasFinalizer(k.Name); exists {
		t.Fatal("Job left behind")
	}
}

// A job's runs mount its owner's home, so a job of someone with no app yet
// gets the home made, as an app would.
func TestAJobGivesItsOwnerAHome(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	if _, err := h.db.Homes().ByOwner(bg, h.ns, owner); err != nil {
		t.Fatalf("no home for the job's owner: %v", err)
	}
}

// A job from a template that gives an API token runs with its owner's token,
// made once and kept in a Secret; deleting the job revokes it.
func TestAJobFromATokenTemplateGetsItsOwnersToken(t *testing.T) {
	t.Parallel()
	h, tokens, d, sec := tokenJob(t)
	got, err := tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
	// It is the job's own, kept from its owner's secrets like an app's.
	if err != nil || got.Owner != d.Owner || got.Scope != token.ScopeReadWrite || got.Job != d.ID || !got.Workload() {
		t.Fatalf("token = %+v, %v", got, err)
	}
	// A run reads it from that Secret.
	_, k := h.requestRun(d, nil)
	env := k.Spec.Template.Spec.Containers[0].Env
	i := slices.IndexFunc(env, func(e corev1.EnvVar) bool { return e.Name == "JAVO_TOKEN" })
	if i < 0 || env[i].ValueFrom == nil || env[i].ValueFrom.SecretKeyRef == nil || env[i].ValueFrom.SecretKeyRef.Name != sec.Name {
		t.Fatalf("env = %+v", env)
	}

	if err := h.db.Jobs().MarkDeleted(bg, actor, d.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "token revoked", func() bool {
		ok, err := tokens.Exists(bg, got.ID)
		return err == nil && !ok
	})
	eventually(t, "secret gone", func() bool {
		return apierrors.IsNotFound(k8s.Get(bg, client.ObjectKeyFromObject(sec), &corev1.Secret{}))
	})
}

// A job's token made before tokens recorded their job is an ordinary token
// of its owner, which secrets do not refuse: the controller replaces it with
// one of the job's own and revokes it.
func TestAJobTokenNotMarkedAsTheJobsIsReplaced(t *testing.T) {
	t.Parallel()
	_, tokens, d, sec := tokenJob(t)
	text, old, err := tokens.Create(bg, actor, token.Token{Name: "job nightly", Owner: d.Owner, Scope: token.ScopeReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	sec.Annotations[model.AnnotationTokenID] = old.ID
	sec.Data[APITokenKey] = []byte(text)
	if err := k8s.Update(bg, sec); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a token of the job's own", func() bool {
		if err := k8s.Get(bg, client.ObjectKeyFromObject(sec), sec); err != nil {
			return false
		}
		got, err := tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
		return err == nil && got.Job == d.ID
	})
	if ok, err := tokens.Exists(bg, old.ID); err != nil || ok {
		t.Fatalf("the unmarked token is still there: %v, %v", ok, err)
	}
}

// tokenJob is a ready job, of a person, from a template that gives an API
// token, and the Secret holding its token.
func tokenJob(t *testing.T) (*harness, *token.DBStore, model.Job, *corev1.Secret) {
	t.Helper()
	tokens := &token.DBStore{}
	h := newHarnessWith(t, func(r *Reconciler) {
		tokens.Tokens = r.Store.Tokens()
		r.Tokens, r.APIURL = tokens, "https://javo.example.com"
	})
	h.template(func(s *model.TemplateSpec) { s.APIToken = true })
	// A token is its owner's, so the owner is a person.
	p, err := h.db.People(store.IDRange{}).Ensure(bg, store.Claims{Issuer: "local", Subject: "alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	d := h.definition("nightly", func(j *model.Job) { j.Owner = p.Name })
	h.waitPhase(d, model.JobPhaseReady)
	sec := &corev1.Secret{}
	if err := k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: apiSecretName(&d)}, sec); err != nil {
		t.Fatal(err)
	}
	return h, tokens, d, sec
}

func (h *harness) runsWith(j model.Job, outcome string) []model.Run {
	var out []model.Run
	for _, r := range h.runs(j) {
		if r.Outcome == outcome {
			out = append(out, r)
		}
	}
	return out
}

func TestReconcilingTwiceWritesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	_, k := h.requestRun(d, nil)
	h.failJob(k, cellErrorMessage)
	h.waitFinalRun(d, k.Name)
	eventually(t, "finalizer removed", func() bool { f, _ := h.hasFinalizer(k.Name); return !f })

	state := func() string {
		job := &batchv1.Job{}
		if err := k8s.Get(bg, client.ObjectKeyFromObject(k), job); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal([]any{h.job(d.ID), h.runs(d), job.ResourceVersion})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	req := d.ID
	// The first call may meet a cache that is a moment behind the server.
	eventually(t, "a clean reconcile", func() bool {
		_, err := h.rec.Reconcile(bg, req)
		return err == nil
	})
	before := state()
	if _, err := h.rec.Reconcile(bg, req); err != nil {
		t.Fatal(err)
	}
	if after := state(); after != before {
		t.Fatalf("a repeat reconcile changed state:\n%s\n%s", before, after)
	}
}

func TestRunWhoseJobVanishedWhileRunningIsLost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	_, k := h.requestRun(d, nil)
	h.waitRun(d, k.Name)

	// Deleted by someone who did not honour the finalizer.
	got := &batchv1.Job{}
	if err := k8s.Get(bg, client.ObjectKeyFromObject(k), got); err != nil {
		t.Fatal(err)
	}
	got.Finalizers = nil
	if err := k8s.Update(bg, got); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Delete(bg, got, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
		t.Fatal(err)
	}

	eventually(t, "lost run", func() bool {
		r, ok := h.runOfHandle(d, k.Name)
		return ok && r.Outcome == model.RunOutcomeLost && r.Reason == string(reasons.RunLost) && !r.FinishTime.IsZero()
	})
}

// Once a run is recorded as final it stays as recorded, even if the pods that
// explained it are gone before the Job is.
func TestFinalRunSurvivesLossOfItsPods(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	_, k := h.requestRun(d, nil)
	h.failJob(k, cellErrorMessage)
	h.waitFinalRun(d, k.Name)

	// Drop the pod while the Job still exists.
	if err := k8s.Delete(bg, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: k.Name + "-pod", Namespace: h.ns}}); err != nil {
		t.Fatal(err)
	}
	// A later, unrelated run forces a reconcile after the pod is gone.
	_, k2 := h.requestRun(d, nil)
	h.failJob(k2, cellErrorMessage)
	h.waitFinalRun(d, k2.Name)

	run := h.waitFinalRun(d, k.Name)
	if run.Outcome != model.RunOutcomeFailed || run.Reason != string(reasons.CellError) || run.OutputPath != "jobs/nightly/run" {
		t.Fatalf("run = %+v, want the recorded CellError failure", run)
	}
}

// Cancelling a running run deletes its Job; the run ends Cancelled and the
// Job, released from its finalizer, goes.
func TestCancelStopsARunningJob(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	req, k := h.requestRun(d, nil)
	h.waitRun(d, k.Name)

	if err := h.db.Jobs().RequestCancel(bg, actor, req.ID); err != nil {
		t.Fatal(err)
	}
	run := h.waitFinalRun(d, k.Name)
	if run.Outcome != model.RunOutcomeCancelled || run.Reason != string(reasons.RunCancelled) {
		t.Fatalf("run = %+v", run)
	}
	eventually(t, "job gone", func() bool { _, exists := h.hasFinalizer(k.Name); return !exists })
}

// A reconciler with no manager: the requests are handled by calling
// startRequested, so what it does with each one is not racing a running
// controller.
func (h *harness) direct() *Reconciler {
	return h.newReconciler(&kube.Executor{Client: k8s, Reader: k8s})
}

// sweeper is a reconciler that sees this test's namespace only: other
// tests' jobs have rows in other databases, so what they left would be
// orphans here.
func (h *harness) sweeper() *Reconciler {
	return h.newReconciler(&kube.Executor{Client: client.NewNamespacedClient(k8s, h.ns), Reader: k8s})
}

func (h *harness) readyVerdict(j model.Job) verdict {
	h.t.Helper()
	tpl := h.template(nil)
	return verdict{phase: model.JobPhaseReady, tpl: &tpl}
}

func TestCancelBeforeTheStartEndsTheRunWithoutAJob(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stop()
	d := h.definition("nightly", nil)
	v := h.readyVerdict(d)
	run, err := h.db.Jobs().RequestRun(bg, actor, d.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.Jobs().RequestCancel(bg, actor, run.ID); err != nil {
		t.Fatal(err)
	}

	if err := h.direct().startRequested(bg, &d, &v, fixedNow); err != nil {
		t.Fatal(err)
	}
	got, _ := h.db.Jobs().Run(bg, run.ID)
	if got.Outcome != model.RunOutcomeCancelled || got.Reason != string(reasons.RunCancelled) || got.FinishTime.IsZero() || got.Handle != "" {
		t.Fatalf("run = %+v", got)
	}
	var jobs batchv1.JobList
	if err := k8s.List(bg, &jobs, client.InNamespace(h.ns)); err != nil || len(jobs.Items) != 0 {
		t.Fatalf("jobs = %d, %v; want none", len(jobs.Items), err)
	}
}

func TestRequestOnABlockedJobFailsWithTheBlockingReason(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stop()
	d := h.definition("nightly", nil)
	run, err := h.db.Jobs().RequestRun(bg, actor, d.ID, nil)
	if err != nil {
		t.Fatal(err)
	}

	blocked := verdict{phase: model.JobPhaseBlocked, code: reasons.OwnerLostAccess}
	if err := h.direct().startRequested(bg, &d, &blocked, fixedNow); err != nil {
		t.Fatal(err)
	}
	got, _ := h.db.Jobs().Run(bg, run.ID)
	if got.Outcome != model.RunOutcomeFailed || got.Reason != string(reasons.OwnerLostAccess) {
		t.Fatalf("run = %+v", got)
	}
}

// A parameter the job stopped declaring after the request was made fails the
// run instead of retrying for ever.
func TestRequestWithAnUndeclaredParameterFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stop()
	d := h.definition("nightly", nil)
	v := h.readyVerdict(d)
	run, err := h.db.Jobs().RequestRun(bg, actor, d.ID, map[string]string{"region": "apac"})
	if err != nil {
		t.Fatal(err)
	}

	if err := h.direct().startRequested(bg, &d, &v, fixedNow); err != nil {
		t.Fatal(err)
	}
	got, _ := h.db.Jobs().Run(bg, run.ID)
	if got.Outcome != model.RunOutcomeFailed || got.Reason != string(reasons.ParametersInvalid) {
		t.Fatalf("run = %+v", got)
	}
}

// The Job's name comes from the run row, so starting the same request twice
// (a retry after a crash between creating the Job and recording it) finds the
// Job it made and makes no second one.
func TestRunRequestCreatesOneJob(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stop()
	d := h.definition("nightly", nil)
	v := h.readyVerdict(d)
	run, err := h.db.Jobs().RequestRun(bg, actor, d.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := h.direct()
	if err := r.startRequested(bg, &d, &v, fixedNow); err != nil {
		t.Fatal(err)
	}
	// The crash: the Job exists, the row forgot it.
	storetest.Exec(t, h.db, "UPDATE job_runs SET handle = '', outcome = '', reason = '' WHERE id = ?", run.ID)
	if err := r.startRequested(bg, &d, &v, fixedNow); err != nil {
		t.Fatal(err)
	}

	var jobs batchv1.JobList
	if err := k8s.List(bg, &jobs, client.InNamespace(h.ns)); err != nil || len(jobs.Items) != 1 {
		t.Fatalf("jobs = %d, %v; want one", len(jobs.Items), err)
	}
	got, _ := h.db.Jobs().Run(bg, run.ID)
	if got.Handle != jobs.Items[0].Name || got.Outcome != model.RunOutcomeRunning {
		t.Fatalf("run = %+v, job %s", got, jobs.Items[0].Name)
	}
}

// Only the newest keepRuns finished runs are kept; the cap is the job's own
// setting, not a fixed list length.
func TestPruneToKeepRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", func(j *model.Job) { j.Spec.History.KeepRuns = 2 })
	h.waitPhase(d, model.JobPhaseReady)
	for i := range 4 {
		if _, err := h.db.Jobs().RecordRun(bg, model.Run{
			JobID: d.ID, Trigger: "schedule", Handle: fmt.Sprintf("old-%d", i),
			Outcome: model.RunOutcomeSucceeded, FinishTime: fixedNow.Add(-time.Duration(4-i) * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}

	eventually(t, "two runs kept", func() bool { return len(h.runs(d)) == 2 })
	for _, r := range h.runs(d) {
		if r.Handle != "old-3" && r.Handle != "old-2" {
			t.Fatalf("kept %s, want the newest two", r.Handle)
		}
	}
}

// Finished Jobs the cluster still keeps are never pruned from the history,
// even above keepRuns: pruning one would make the next reconcile record it
// again as a new run, newer than genuinely newer ones, and notify it again.
func TestPruneKeepsRunsOfJobsThatStillExist(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	tpl := h.template(nil)
	d := h.definition("nightly", func(j *model.Job) { j.Spec.History.KeepRuns = 2 })
	h.waitPhase(d, model.JobPhaseReady)
	names := []string{"nightly-1", "nightly-2", "nightly-3"}
	for i, name := range names {
		k := h.scheduledJobAt(d, tpl, name, fixedNow.Add(-time.Duration(len(names)-i)*time.Hour))
		h.failJob(k, cellErrorMessage)
	}
	ids := func() map[string]string {
		out := map[string]string{}
		for _, r := range h.runs(d) {
			if final(r.Outcome) {
				out[r.Handle] = r.ID
			}
		}
		return out
	}
	var first map[string]string
	eventually(t, "all three runs final", func() bool { first = ids(); return len(first) == 3 })

	// Several reconciles later the same rows are there: none was pruned and
	// re-recorded under a new id.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := ids(); !maps.Equal(got, first) {
			t.Fatalf("runs changed from %v to %v: a pruned run came back", first, got)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The controller writes status and never the spec: an edit made through the
// store keeps its version, and the status catches up with it.
func TestStatusWriteKeepsSpecEdit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)
	edited, err := h.db.Jobs().UpdateSpec(bg, actor, d.ID, h.job(d.ID).Version, func(j *model.Job) error {
		j.Spec.Schedule.Paused = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	got := h.waitPhase(d, model.JobPhasePaused)
	if got.Version != edited.Version || got.Status.ObservedVersion != edited.Version || !got.Spec.Schedule.Paused {
		t.Fatalf("version %d observed %d paused %v, want the edit's version %d kept",
			got.Version, got.Status.ObservedVersion, got.Spec.Schedule.Paused, edited.Version)
	}
}

// With allocated uids, a job runs as its owner, as the owner's apps do; until
// the owner has a uid it is Blocked and a run asked for fails, and it runs
// as soon as the uid is allocated.
func TestJobsRunAsTheOwnersAllocatedUID(t *testing.T) {
	t.Parallel()
	h := newHarnessWith(t, func(r *Reconciler) { r.UIDMode = config.UIDModeAllocated })
	h.template(nil)
	person, err := h.db.People(store.IDRange{}).Ensure(bg, store.Claims{Issuer: "https://idp.example.com", Subject: "dora", Username: "dora"})
	if err != nil {
		t.Fatal(err)
	}
	d := h.definition("nightly", func(j *model.Job) { j.Owner = person.Name })

	got := h.waitPhase(d, model.JobPhaseBlocked)
	if condReason(got, model.ConditionValid) != string(reasons.IdentityPending) {
		t.Fatalf("conditions = %+v", got.Status.Conditions)
	}
	run, err := h.db.Jobs().RequestRun(bg, actor, d.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	run = h.waitRunWhere(d, run.ID, " to fail", func(r model.Run) bool { return r.Outcome != "" })
	if run.Outcome != model.RunOutcomeFailed || run.Reason != string(reasons.IdentityPending) || run.Handle != "" {
		t.Fatalf("a job whose owner has no uid ran: %+v", run)
	}

	storetest.Exec(t, h.db, "UPDATE people SET uid = ? WHERE id = ?", 70001, person.ID)
	h.waitPhase(d, model.JobPhaseReady)
	_, k := h.requestRun(d, nil)
	if uid := ptr.Deref(k.Spec.Template.Spec.SecurityContext.RunAsUser, 0); uid != 70001 {
		t.Fatalf("the run is uid %d, want the owner's 70001", uid)
	}
}

// Where the controller sees more than the one workspace namespace, it runs
// jobs only in namespaces it manages: elsewhere there are no Pod Security
// labels and no gateway-only policy. It looks again later, so a namespace
// labelled after the job was made is picked up.
func TestJobsOnlyInManagedNamespaces(t *testing.T) {
	t.Parallel()
	h := &harness{t: t, ns: fmt.Sprintf("jobs-%d", nsCount.Add(1)), db: storetest.New(t), access: &access{}, managedOnly: true}
	h.access.allow.Store(true)
	if err := k8s.Create(bg, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: h.ns}}); err != nil {
		t.Fatal(err)
	}
	h.start()
	t.Cleanup(func() { h.stop() })
	h.template(nil)
	d := h.definition("nightly", nil)
	req := d.ID
	run, err := h.db.Jobs().RequestRun(bg, actor, d.ID, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := h.rec.Reconcile(bg, req)
	if err != nil || res == 0 {
		t.Fatalf("unmanaged namespace: result %+v, err %v; want a later look", res, err)
	}
	if got, _ := h.db.Jobs().Run(bg, run.ID); got.Outcome != "" || got.Handle != "" || h.job(d.ID).Status.Phase != "" {
		t.Fatalf("a job in an unmanaged namespace must be left alone: run %+v", got)
	}

	ns := &corev1.Namespace{}
	if err := k8s.Get(bg, client.ObjectKey{Name: h.ns}, ns); err != nil {
		t.Fatal(err)
	}
	ns.Labels = map[string]string{model.LabelManaged: "true"}
	if err := k8s.Update(bg, ns); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run once the namespace is managed", func() bool {
		_, _ = h.rec.Reconcile(bg, req)
		got, _ := h.db.Jobs().Run(bg, run.ID)
		return got.Outcome == model.RunOutcomeRunning && h.job(d.ID).Status.Phase == model.JobPhaseReady
	})
}

// A run whose job row is gone is removed, and so is the CronJob an earlier
// version left for such a job; those of a live row are kept (a row removed
// while the controller was down must not leave its CronJob firing).
func TestSweepDeletesOrphanCronJobsAndJobsOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stop()
	tpl := h.template(nil)
	live := h.definition("live", nil)
	gone := h.definition("gone", nil)
	cronJobOf := func(j model.Job) *batchv1.CronJob {
		return (&timed{h: h, job: j}).oldCronJob(fixedNow)
	}
	jobOf := func(j model.Job, name string) *batchv1.Job {
		return h.scheduledJob(j, tpl, name)
	}
	keepCJ, dropCJ := cronJobOf(live), cronJobOf(gone)
	keepJob, dropJob := jobOf(live, "live-1"), jobOf(gone, "gone-1")
	// A running run's Job carries the finalizer; with the row gone nothing
	// else would ever release it.
	controllerutil.AddFinalizer(dropJob, kube.FinalizerRecordRun)
	if err := k8s.Update(bg, dropJob); err != nil {
		t.Fatal(err)
	}
	// A job of someone else, without the label, is never touched.
	other := &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: h.ns}, Spec: dropCJ.Spec}
	if err := k8s.Create(bg, other); err != nil {
		t.Fatal(err)
	}
	// The row goes without the controller: purged directly, as after a restore.
	if err := h.db.Jobs().MarkDeleted(bg, actor, gone.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.Jobs().Purge(bg, actor, gone.ID); err != nil {
		t.Fatal(err)
	}

	// The sweep sees this test's namespace only: other tests' jobs have rows
	// in other databases, so their objects would be orphans here.
	if err := h.sweeper().Sweep(bg); err != nil {
		t.Fatal(err)
	}
	// Gone, not merely deleting: the finalizer is released and the pods go
	// with the Job (a foreground or orphan delete would leave it behind).
	for _, o := range []client.Object{dropCJ, dropJob} {
		if err := k8s.Get(bg, client.ObjectKeyFromObject(o), o); !apierrors.IsNotFound(err) {
			t.Errorf("%T %s of a removed job still exists: %v (finalizers %v)", o, o.GetName(), err, o.GetFinalizers())
		}
	}
	for _, o := range []client.Object{keepCJ, keepJob, other} {
		if err := k8s.Get(bg, client.ObjectKeyFromObject(o), o); err != nil {
			t.Errorf("%T %s was deleted: %v", o, o.GetName(), err)
		}
	}
}

// At limits.activeRunsPerJob the job's schedule is held, so no more runs
// start (also with concurrency Allow); when a run ends, the schedule goes
// on.
func TestScheduleIsHeldWhileTheJobIsAtItsRunCap(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.db.SetLimits(store.Limits{RunsPerJob: 1})
	tpl := h.template(nil)
	d := h.definition("nightly", func(j *model.Job) { j.Spec.Schedule.Concurrency = "Allow" })
	if got := h.waitPhase(d, model.JobPhaseReady); condReason(got, model.ConditionScheduled) != string(reasons.Ready) {
		t.Fatalf("held before any run: %+v", got.Status.Conditions)
	}
	k := h.scheduledJob(d, tpl, "nightly-1")
	h.waitRun(d, k.Name)
	eventually(t, "the schedule held at the cap, and the Scheduled condition says why", func() bool {
		return condReason(h.job(d.ID), model.ConditionScheduled) == string(reasons.RunLimitReached)
	})
	h.failJob(k, cellErrorMessage)
	eventually(t, "the schedule going again after the run ended", func() bool {
		return condReason(h.job(d.ID), model.ConditionScheduled) == string(reasons.Ready)
	})
}

// The person's cap (limits.activeRunsPerPerson) holds the schedules of all
// their jobs, and a run asked for while at it fails as RunLimitReached
// instead of starting a pod.
func TestThePersonsRunCapHoldsSchedulesAndFailsRequests(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stop()
	tpl := h.template(nil)
	busy := h.definition("busy", nil)
	other := h.definition("other", nil)
	k := h.scheduledJob(busy, tpl, "busy-1")
	if _, err := h.db.Jobs().RecordRun(bg, model.Run{JobID: busy.ID, Handle: k.Name, Trigger: TriggerSchedule,
		ScheduledTime: fixedNow, Outcome: model.RunOutcomeRunning, Reason: string(reasons.Running)}); err != nil {
		t.Fatal(err)
	}
	// The request is let in first, as by a gateway that saw no run going.
	run, err := h.db.Jobs().RequestRun(bg, actor, other.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.db.SetLimits(store.Limits{RunsPerPerson: 1})
	h.start()
	got := h.waitRunWhere(other, run.ID, " to fail", func(r model.Run) bool { return final(r.Outcome) })
	if got.Outcome != model.RunOutcomeFailed || got.Reason != string(reasons.RunLimitReached) || got.Handle != "" {
		t.Fatalf("run = %+v, want failed as RunLimitReached without a Job", got)
	}
	eventually(t, "the other job's schedule held", func() bool {
		return condReason(h.job(other.ID), model.ConditionScheduled) == string(reasons.RunLimitReached)
	})
}

// A job with a call list has a token of scope connectors, made once into its
// bundle <job>.job-connectors and kept across reconciles; its runs' helper
// reads it. Removing the call list, or deleting the job, revokes the token
// and deletes the bundle.
func TestAJobWithCallsHasAConnectorsTokenUntilTheyGo(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		end  func(h *harness, d model.Job)
		// runAfter: the run started before ends first, so nothing waits
		// on the bundle, and a run started after the end has no helper.
		runAfter bool
	}{
		{name: "the call list is removed", end: func(h *harness, d model.Job) {
			if _, err := h.db.Jobs().DropConnectors(bg, actor, d.ID, h.job(d.ID).Version); err != nil {
				h.t.Fatal(err)
			}
		}, runAfter: true},
		{name: "the job is deleted", end: func(h *harness, d model.Job) {
			if err := h.db.Jobs().MarkDeleted(bg, actor, d.ID); err != nil {
				h.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, tokens, d, sec := connectorsJob(t)
			got, err := tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
			if err != nil || got.Owner != d.Owner || got.Scope != token.ScopeConnectors || got.Job != d.ID ||
				sec.Annotations[model.AnnotationTokenID] != got.ID || sec.Annotations[model.AnnotationTokenScope] != string(token.ScopeConnectors) {
				t.Fatalf("token = %+v, %v; annotations %v", got, err, sec.Annotations)
			}
			// The template gives no API token: the job has no other bundle.
			if err := k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: apiSecretName(&d)}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
				t.Fatalf("the job's API bundle: %v", err)
			}
			// Kept, not made again, however often the job is reconciled.
			for range 2 {
				if _, err := h.direct().Reconcile(bg, d.ID); err != nil {
					t.Fatal(err)
				}
			}
			again := &corev1.Secret{}
			if err := k8s.Get(bg, client.ObjectKeyFromObject(sec), again); err != nil {
				t.Fatal(err)
			}
			if again.Annotations[model.AnnotationTokenID] != got.ID || string(again.Data[APITokenKey]) != string(sec.Data[APITokenKey]) {
				t.Fatalf("the token was made again: %v", again.Annotations)
			}
			// A run's helper reads it; its main container does not.
			_, k := h.requestRun(d, nil)
			pod := k.Spec.Template.Spec
			i := slices.IndexFunc(pod.InitContainers, func(c corev1.Container) bool { return c.Name == "agent-helper" })
			if i < 0 {
				t.Fatalf("no helper in %+v", pod.InitContainers)
			}
			reads := func(c corev1.Container) bool {
				return slices.ContainsFunc(c.Env, func(e corev1.EnvVar) bool {
					return e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == sec.Name
				})
			}
			if !reads(pod.InitContainers[i]) || reads(pod.Containers[0]) {
				t.Fatalf("helper env %+v, main env %+v", pod.InitContainers[i].Env, pod.Containers[0].Env)
			}

			if c.runAfter {
				h.failJob(k, cellErrorMessage)
				h.waitFinalRun(d, k.Name)
			}
			c.end(h, d)
			eventually(t, "token revoked", func() bool {
				ok, err := tokens.Exists(bg, got.ID)
				return err == nil && !ok
			})
			eventually(t, "bundle gone", func() bool {
				return apierrors.IsNotFound(k8s.Get(bg, client.ObjectKeyFromObject(sec), &corev1.Secret{}))
			})
			if c.runAfter {
				_, k := h.requestRun(d, nil)
				for _, init := range k.Spec.Template.Spec.InitContainers {
					if init.Name == "agent-helper" {
						t.Fatalf("a run after the end has the helper: %+v", init)
					}
				}
			}
		})
	}
}

// Removing a job's call list revokes its connectors token at once. While a
// run of the job is still going its bundle stays, so a retry or a
// replacement pod can still start (its helper's calls are refused); the
// first reconcile after the last run ends deletes it. With no run going,
// both go at once. Reconciling in between neither fails nor makes the
// token again.
func TestRemovingTheCallListKeepsTheBundleWhileARunIsGoing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		going bool
	}{
		{"a run is going", true},
		{"no run is going", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, tokens, d, sec := connectorsJob(t)
			id := sec.Annotations[model.AnnotationTokenID]
			_, k := h.requestRun(d, nil)
			if !c.going {
				h.failJob(k, cellErrorMessage)
				h.waitFinalRun(d, k.Name)
			}
			if _, err := h.db.Jobs().DropConnectors(bg, actor, d.ID, h.job(d.ID).Version); err != nil {
				t.Fatal(err)
			}
			eventually(t, "token revoked", func() bool {
				ok, err := tokens.Exists(bg, id)
				return err == nil && !ok
			})
			bundleGone := func() bool {
				return apierrors.IsNotFound(k8s.Get(bg, client.ObjectKeyFromObject(sec), &corev1.Secret{}))
			}
			if !c.going {
				eventually(t, "bundle gone", bundleGone)
				return
			}
			for range 3 {
				if _, err := h.direct().Reconcile(bg, d.ID); err != nil {
					t.Fatal(err)
				}
			}
			kept := &corev1.Secret{}
			if err := k8s.Get(bg, client.ObjectKeyFromObject(sec), kept); err != nil {
				t.Fatalf("the bundle went while a run is going: %v", err)
			}
			if kept.Annotations[model.AnnotationTokenID] != id {
				t.Fatalf("the bundle was rewritten: %v", kept.Annotations)
			}
			if ok, err := tokens.Exists(bg, id); err != nil || ok {
				t.Fatalf("the token is back: %v, %v", ok, err)
			}
			h.failJob(k, cellErrorMessage)
			h.waitFinalRun(d, k.Name)
			eventually(t, "bundle gone", bundleGone)
		})
	}
}

// Where runs are not Kubernetes Jobs, a run's pod cannot give the helper
// its name, so no run gets the helper and a job with a call list keeps no
// connectors token: the one it has is revoked and its bundle deleted,
// whether runs are processes of a host or containers of another executor.
func TestAConnectorsTokenIsRevokedWhereRunsAreNotKubernetesJobs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		host func(workload.Ref) workload.Host
	}{
		{"processes of a host", func(workload.Ref) workload.Host { return workload.Host{} }},
		{"containers of another executor", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, tokens, d, sec := connectorsJob(t)
			id := sec.Annotations[model.AnnotationTokenID]
			// The harness's own controller would make the token again.
			h.stop()
			r := h.direct()
			r.OnKubernetes, r.Host = false, c.host
			job := h.job(d.ID)
			got, err := r.syncConnectorToken(bg, &job)
			if err != nil || got != (API{}) {
				t.Fatalf("syncConnectorToken = %+v, %v", got, err)
			}
			if ok, err := tokens.Exists(bg, id); err != nil || ok {
				t.Fatalf("the token is still there: %v, %v", ok, err)
			}
			if err := k8s.Get(bg, client.ObjectKeyFromObject(sec), &corev1.Secret{}); !apierrors.IsNotFound(err) {
				t.Fatalf("the bundle is still there: %v", err)
			}
		})
	}
}

// A workflow job (engine workflow) has the connectors token and its runs
// the helper even with no call list: the helper is how its runs ask people
// and keep state between runs. Deleting the job revokes the token.
func TestAWorkflowJobHasARunTokenWithoutACallList(t *testing.T) {
	t.Parallel()
	tokens := &token.DBStore{}
	h := newHarnessWith(t, func(r *Reconciler) {
		tokens.Tokens = r.Store.Tokens()
		r.Tokens, r.APIURL, r.APIInternalURL = tokens, "https://javo.example.com", "http://javo-gateway.javo-system.svc:80"
		r.PixiImage = "example.com/pixi:1"
	})
	h.template(func(s *model.TemplateSpec) { s.Jobs.Engines = append(s.Jobs.Engines, model.EngineWorkflow) })
	p, err := h.db.People(store.IDRange{}).Ensure(bg, store.Claims{Issuer: "local", Subject: "alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	d := h.definition("talk", func(j *model.Job) {
		j.Owner = p.Name
		j.Spec.Engine, j.Spec.Kernel, j.Spec.Schedule = model.EngineWorkflow, "", nil
		j.Spec.Source, j.Spec.Command = model.JobSource{Path: "Workflows/talk/v1"}, []string{"run"}
	})
	h.waitPhase(d, model.JobPhaseReady)
	sec := &corev1.Secret{}
	eventually(t, "the run token's bundle", func() bool {
		return k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: connectorsSecretName(&d)}, sec) == nil
	})
	got, err := tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
	if err != nil || got.Scope != token.ScopeConnectors || got.Job != d.ID {
		t.Fatalf("token = %+v, %v", got, err)
	}
	_, k := h.requestRun(d, nil)
	if !slices.ContainsFunc(k.Spec.Template.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == "agent-helper" }) {
		t.Fatalf("no helper in %+v", k.Spec.Template.Spec.InitContainers)
	}
	if err := h.db.Jobs().MarkDeleted(bg, actor, d.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "token revoked", func() bool {
		ok, err := tokens.Exists(bg, got.ID)
		return err == nil && !ok
	})
}

// connectorsJob is a ready job of a person, with a call list, from a
// template that gives no API token, and the Secret holding its connectors
// token.
func connectorsJob(t *testing.T) (*harness, *token.DBStore, model.Job, *corev1.Secret) {
	t.Helper()
	tokens := &token.DBStore{}
	h := newHarnessWith(t, func(r *Reconciler) {
		tokens.Tokens = r.Store.Tokens()
		r.Tokens, r.APIURL, r.APIInternalURL = tokens, "https://javo.example.com", "http://javo-gateway.javo-system.svc:80"
	})
	h.template(nil)
	p, err := h.db.People(store.IDRange{}).Ensure(bg, store.Claims{Issuer: "local", Subject: "alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	grant := model.JobConnectors{
		Calls:      []model.JobConnectorCall{{Tool: "github__search_issues", ConnectorID: "c1", ConnectorURL: "https://mcp.example/github", Mode: "read"}},
		Plan:       "plan-1",
		ApprovedBy: p.Name,
		ApprovedAt: fixedNow,
		OwnerEmail: "alice@example.com",
	}
	in := &model.Job{
		Namespace: h.ns, Name: "nightly", Owner: p.Name,
		Spec: model.JobSpec{
			Template: h.tplName(), Engine: "papermill", Kernel: "python3",
			Source: model.JobSource{Path: "reports/nightly.ipynb"},
		},
	}
	d, err := h.db.Jobs().CreateWith(bg, model.Actor{Person: p.Name}, in, store.JobExtras{Connectors: &grant})
	if err != nil {
		t.Fatal(err)
	}
	h.waitPhase(d, model.JobPhaseReady)
	sec := &corev1.Secret{}
	eventually(t, "the connectors bundle", func() bool {
		return k8s.Get(bg, client.ObjectKey{Namespace: h.ns, Name: connectorsSecretName(&d)}, sec) == nil
	})
	return h, tokens, d, sec
}

// succeedJob stands in for the Job controller as failJob does, for a run
// whose app container exited 0: one pod, then the Job Complete.
func (h *harness) succeedJob(j *batchv1.Job) {
	h.t.Helper()
	podLabels := map[string]string{kube.LabelJobName: j.Name}
	maps.Copy(podLabels, j.Spec.Template.Labels)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: j.Name + "-pod", Namespace: h.ns, Labels: podLabels},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: podspec.ContainerName, Image: "example.com/lab:1"}}},
	}
	if err := k8s.Create(bg, pod); err != nil {
		h.t.Fatal(err)
	}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: podspec.ContainerName, State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}}}
	if err := k8s.Status().Update(bg, pod); err != nil {
		h.t.Fatal(err)
	}
	start := metav1.NewTime(fixedNow.Add(-2 * time.Minute))
	end := metav1.NewTime(fixedNow.Add(-time.Minute))
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		got := &batchv1.Job{}
		if err := k8s.Get(bg, client.ObjectKeyFromObject(j), got); err != nil {
			return err
		}
		got.Status.StartTime, got.Status.CompletionTime = &start, &end
		got.Status.Succeeded = 1
		got.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: end},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: end},
		}
		return k8s.Status().Update(bg, got)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

// A run's last attempt's refused connector calls decide its outcome when it
// ends: it is Failed with the first refusal's reason whatever its exit code.
// A refusal of an earlier attempt of the same run does not count (Q51).
func TestARefusedCallInTheLastAttemptFailsTheRecordedRun(t *testing.T) {
	t.Parallel()
	const refusedMessage = "The call to gmail.send was not made: it is not on the job's list."
	tests := []struct {
		name string
		// earlier names the refusal's attempt as one before the run's last pod.
		earlier     bool
		succeeds    bool
		wantOutcome string
		wantReason  reasons.Code
		wantMessage string
	}{
		{"exit 0 with a refusal fails", false, true, model.RunOutcomeFailed, reasons.ConnectorCallRefused, refusedMessage},
		{"exit 1 with a refusal fails with the refusal's reason", false, false, model.RunOutcomeFailed, reasons.ConnectorCallRefused, refusedMessage},
		{"an earlier attempt's refusal leaves a success", true, true, model.RunOutcomeSucceeded, reasons.Succeeded, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.template(nil)
			d := h.definition("nightly", nil)
			h.waitPhase(d, model.JobPhaseReady)
			req, k := h.requestRun(d, nil)
			attempt := k.Name + "-pod" // the pod succeedJob and failJob make
			if tt.earlier {
				attempt = k.Name + "-earlier"
			}
			if err := h.db.Jobs().RefuseRun(bg, model.RunRefusal{
				JobID: d.ID, RunID: req.ID, Attempt: attempt, At: fixedNow.Add(-90 * time.Second),
				Reason: string(reasons.ConnectorCallRefused), Tool: "gmail.send", Message: refusedMessage,
			}); err != nil {
				t.Fatal(err)
			}
			if tt.succeeds {
				h.succeedJob(k)
			} else {
				h.failJob(k, cellErrorMessage)
			}

			run := h.waitFinalRun(d, k.Name)
			if run.ID != req.ID || run.Outcome != tt.wantOutcome || run.Reason != string(tt.wantReason) {
				t.Fatalf("run = %+v, want %s %s", run, tt.wantOutcome, tt.wantReason)
			}
			if tt.wantMessage != "" && run.Message != tt.wantMessage {
				t.Fatalf("message = %q, want %q", run.Message, tt.wantMessage)
			}
		})
	}
}

// An installed copy of a shared workflow runs someone else's code: it
// never gets its owner's API token, even on a template that gives one.
func TestAnInstalledCopyGetsNoAPIToken(t *testing.T) {
	t.Parallel()
	h, tokens, d, sec := tokenJob(t)
	got, err := tokens.Authenticate(bg, string(sec.Data[APITokenKey]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Jobs().InstallVersion(bg, actor, d.ID, d.Version, model.JobInstalled{Workflow: "wf-1", Version: 1}, func(*model.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "token revoked", func() bool {
		ok, err := tokens.Exists(bg, got.ID)
		return err == nil && !ok
	})
	eventually(t, "secret gone", func() bool {
		return apierrors.IsNotFound(k8s.Get(bg, client.ObjectKeyFromObject(sec), &corev1.Secret{}))
	})
}
