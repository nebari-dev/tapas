//go:build !local

package jobs_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// Removing the call list writes only the job as it was read: a change of
// the job after the checks and before the write (a race) answers 409
// MsgJobChanged, and the list stays.
func TestRemovingTheCallListOfAJobChangedMeanwhileIsAConflict(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(j *model.Job)
	}{
		{"its display name changed", func(j *model.Job) { j.Spec.DisplayName = "nightly report" }},
		{"its command changed", func(j *model.Job) { j.Spec.Command = []string{"python", "other.py"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWithCalls(t)
			between := func() {
				if _, err := f.Db.Jobs().UpdateSpec(context.Background(), model.Actor{Person: apitest.AliceID}, f.job.ID, f.job.Version,
					func(j *model.Job) error { tc.change(j); return nil }); err != nil {
					t.Errorf("change the job: %v", err)
				}
			}
			var err error
			f.As(f.Session(apitest.AliceID), "", func(ctx context.Context) {
				err = f.JobsAPI().RemoveConnectorsWith(ctx, "nightly", "", between)
			})
			var d *problem.Details
			if !errors.As(err, &d) || d.Status != http.StatusConflict || d.Title != reasons.Msg(reasons.MsgJobChanged) {
				t.Fatalf("remove: %v, want 409 %q", err, reasons.Msg(reasons.MsgJobChanged))
			}
			if j := f.stored(t); !reflect.DeepEqual(j.Connectors, f.job.Connectors) {
				t.Errorf("connectors = %+v, want %+v", j.Connectors, f.job.Connectors)
			}
		})
	}
}
