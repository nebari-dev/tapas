package jobs_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

// A workflow job names a folder of the home and one of its pixi tasks: the
// command is the task's name, kept whole, never split or read by a shell.
func TestCreateAWorkflowJob(t *testing.T) {
	t.Parallel()
	f := apitest.JobFixture(t, apitest.Options{})
	alice := f.Session(apitest.AliceID)
	w := f.Do("POST", "/api/jobs", `{"displayName":"Sales","template":"lab","engine":"workflow","source":"flows/sales","command":"report"}`, alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	jobs := f.Jobs()
	if len(jobs) != 1 || jobs[0].Spec.Engine != model.EngineWorkflow || jobs[0].Spec.Source.Path != "flows/sales" || !slices.Equal(jobs[0].Spec.Command, []string{"report"}) {
		t.Fatalf("stored %+v", jobs)
	}
	for _, body := range []string{
		`{"displayName":"Two","template":"lab","engine":"workflow","source":"flows/sales","command":"report extra"}`,
		`{"displayName":"None","template":"lab","engine":"workflow","source":"flows/sales"}`,
		`{"displayName":"Home","template":"lab","engine":"workflow","source":"","command":"report"}`,
	} {
		if w := f.Do("POST", "/api/jobs", body, alice); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("create %s: %d %s", body, w.Code, w.Body)
		}
	}
}
