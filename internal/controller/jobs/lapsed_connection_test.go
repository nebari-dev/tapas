package jobs

import (
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// succeedJob stands in for the Job controller: it marks the run's Job
// complete.
func (h *harness) succeedJob(k *batchv1.Job) {
	h.t.Helper()
	done := metav1.NewTime(fixedNow.Add(-30 * time.Second))
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		got := &batchv1.Job{}
		if err := k8s.Get(bg, client.ObjectKeyFromObject(k), got); err != nil {
			return err
		}
		got.Status.StartTime = &done
		got.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: done},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: done},
		}
		got.Status.CompletionTime = &done
		return k8s.Status().Update(bg, got)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

// A run that called a connector its owner is no longer connected to did
// not do its work, even when its code went on and exited 0: it is recorded
// as Failed, naming the connector and where to reconnect, and the failure
// notice sweep picks it up. A run whose calls all went through keeps its
// outcome.
func TestARunWhoseConnectorWasNotConnectedFails(t *testing.T) {
	t.Parallel()
	h := newHarnessWith(t, func(r *Reconciler) { r.APIURL = "https://tapas.example.org" })
	h.template(nil)
	d := h.definition("nightly", nil)
	h.waitPhase(d, model.JobPhaseReady)

	req, k := h.requestRun(d, nil)
	h.waitRun(d, k.Name)
	for _, c := range []struct{ conn, outcome string }{{"github", "ok"}, {"github", "not_connected"}, {"slack", "not_connected"}} {
		if err := h.db.Jobs().CountToolCall(bg, req.ID, c.conn, "search", c.outcome, fixedNow); err != nil {
			t.Fatal(err)
		}
	}
	h.succeedJob(k)
	run := h.waitFinalRun(d, k.Name)
	if run.Outcome != model.RunOutcomeFailed || run.Reason != string(reasons.ConnectorNotConnected) {
		t.Fatalf("run = %+v", run)
	}
	for _, want := range []string{"github", "slack", "https://tapas.example.org/settings/connections"} {
		if !strings.Contains(run.Message, want) {
			t.Errorf("message %q does not name %s", run.Message, want)
		}
	}
	failed, err := h.db.Jobs().UnnotifiedFailedRuns(bg)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(failed, func(r model.Run) bool { return r.ID == run.ID }) {
		t.Fatalf("the notice sweep does not see the run: %+v", failed)
	}

	ok, k2 := h.requestRun(d, nil)
	h.waitRun(d, k2.Name)
	if err := h.db.Jobs().CountToolCall(bg, ok.ID, "github", "search", "ok", fixedNow); err != nil {
		t.Fatal(err)
	}
	h.succeedJob(k2)
	if run := h.waitFinalRun(d, k2.Name); run.Outcome != model.RunOutcomeSucceeded {
		t.Fatalf("a run whose calls went through: %+v", run)
	}
}
