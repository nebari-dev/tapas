package model_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/model"
)

// A workflow job has the run token, unless a coding agent made it or last
// changed what it runs: then only its owner's review (or a call list they
// approved) gives it one, so an agent cannot make a job that asks people.
func TestHasRunToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		job  model.Job
		want bool
	}{
		{"a workflow job", model.Job{Spec: model.JobSpec{Engine: model.EngineWorkflow}}, true},
		{"a workflow job an agent made", model.Job{Spec: model.JobSpec{Engine: model.EngineWorkflow}, MadeBy: "pi"}, false},
		{"a command job", model.Job{Spec: model.JobSpec{Engine: "command"}}, false},
		{"a job with a call list", model.Job{Spec: model.JobSpec{Engine: "command"}, Connectors: &model.JobConnectors{}, MadeBy: "pi"}, true},
	} {
		if got := tc.job.HasRunToken(); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
