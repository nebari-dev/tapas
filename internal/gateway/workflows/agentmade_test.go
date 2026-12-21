package workflows_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
)

type jobPreviewJSON struct {
	Plan       string `json:"plan"`
	AgentMade  bool   `json:"agentMade"`
	JobVersion int64  `json:"jobVersion"`
	Latest     int64  `json:"latest"`
}

// agentMade has a coding agent change what alice's job sales runs, as the
// agent's token would, and answers the job as stored.
func agentMade(t *testing.T, f *apitest.Fixture) model.Job {
	t.Helper()
	job, err := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.AliceID, "sales")
	if err != nil {
		t.Fatal(err)
	}
	agent := model.Actor{Person: apitest.AliceID, Token: "t1", Agent: "pi"}
	job, err = f.Db.Jobs().UpdateSpec(t.Context(), agent, job.ID, job.Version, func(j *model.Job) error {
		j.Spec.Env = append(j.Spec.Env, model.EnvVar{Name: "MODE", Value: "nightly"})
		return nil
	})
	if err != nil || job.MadeBy != "pi" {
		t.Fatalf("agent change: %q, %v", job.MadeBy, err)
	}
	return job
}

func madeBy(t *testing.T, f *apitest.Fixture) string {
	t.Helper()
	job, err := f.Db.Jobs().GetByOwnerName(t.Context(), apitest.AliceID, "sales")
	if err != nil {
		t.Fatal(err)
	}
	return job.MadeBy
}

// A job a coding agent made or last changed can be previewed, and the
// preview says so with the job's version. Publishing it needs the owner,
// in the browser, to say they checked what it runs at that version: that
// takes the agent's mark off (audited as job.review by them) and publishes
// in one step. Without it, at another version, or with a token, nothing is
// pushed and the mark stays.
func TestPublishingAJobAnAgentMade(t *testing.T) {
	t.Parallel()
	f, reg, _ := published(t)
	job := agentMade(t, f)
	alice := f.Session(apitest.AliceID)

	w := f.Do("GET", "/api/jobs/sales/publish-preview", "", alice)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[jobPreviewJSON](t, w)
	if !p.AgentMade || p.JobVersion != job.Version {
		t.Fatalf("preview %+v, want agentMade at version %d", p, job.Version)
	}
	reviewed := func(version int64) string { return fmt.Sprintf(`{"reviewed":%d,"plan":%q}`, version, p.Plan) }

	if w := f.Do("POST", "/api/jobs/sales/publish", fmt.Sprintf(`{"plan":%q}`, p.Plan), alice); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("publish unreviewed: %d %s", w.Code, w.Body)
	}
	// The review is of the files shown: without the preview's plan it is refused.
	if w := f.Do("POST", "/api/jobs/sales/publish", fmt.Sprintf(`{"reviewed":%d}`, job.Version), alice); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("publish reviewed with no plan: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/sales/publish", reviewed(job.Version-1), alice); w.Code != http.StatusConflict {
		t.Fatalf("publish reviewed at an older version: %d %s", w.Code, w.Body)
	}
	tok := f.NewToken(alice, `{"name":"cli","scope":"read-write"}`)
	if w := f.Bearer("POST", "/api/jobs/sales/publish", reviewed(job.Version), tok.Token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("publish reviewed with a token: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 || madeBy(t, f) != "pi" {
		t.Fatalf("pushed %d, mark %q: want nothing pushed and the mark kept", reg.Count(), madeBy(t, f))
	}

	if w := f.Do("POST", "/api/jobs/sales/publish", reviewed(job.Version), alice); w.Code != http.StatusCreated {
		t.Fatalf("publish reviewed: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 1 || madeBy(t, f) != "" {
		t.Fatalf("pushed %d, mark %q: want one bundle and the mark off", reg.Count(), madeBy(t, f))
	}
	events, _ := f.Db.Audit().List(t.Context(), 20)
	audited := false
	for _, e := range events {
		audited = audited || e.Action == "job.review" && e.ObjectID == job.ID && e.Actor == apitest.AliceID
	}
	if !audited {
		t.Fatal("no job.review audit row by alice")
	}
}

// The review is recorded only once the version is: a publish refused
// after the checks (here, the same files as the latest version) leaves the
// agent's mark on the job.
func TestAFailedPublishKeepsTheAgentsMark(t *testing.T) {
	t.Parallel()
	f, reg, _ := published(t)
	alice := f.Session(apitest.AliceID)
	if w := f.Do("POST", "/api/jobs/sales/publish", `{}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("first publish: %d %s", w.Code, w.Body)
	}
	job := agentMade(t, f)
	p := apitest.Decode[jobPreviewJSON](t, f.Do("GET", "/api/jobs/sales/publish-preview", "", alice))
	w := f.Do("POST", "/api/jobs/sales/publish", fmt.Sprintf(`{"reviewed":%d,"plan":%q}`, job.Version, p.Plan), alice)
	if w.Code != http.StatusConflict {
		t.Fatalf("publish of unchanged files: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 1 || madeBy(t, f) != "pi" {
		t.Fatalf("pushed %d, mark %q: want only the first bundle and the mark kept", reg.Count(), madeBy(t, f))
	}
}

// A job the owner made needs no review: the flag is ignored and the job
// keeps no mark. A job that runs no file in a folder is still refused,
// reviewed or not.
func TestTheReviewFlagChangesNothingElse(t *testing.T) {
	t.Parallel()
	f, reg, _ := published(t)
	alice := f.Session(apitest.AliceID)
	w := f.Do("GET", "/api/jobs/sales/publish-preview", "", alice)
	if p := apitest.Decode[jobPreviewJSON](t, w); w.Code != http.StatusOK || p.AgentMade {
		t.Fatalf("preview of alice's own job: %d %s", w.Code, w.Body)
	}
	cmd := `{"displayName":"Cmd","template":"lab","engine":"command","command":"python run.py"}`
	if w := f.Do("POST", "/api/jobs", cmd, alice); w.Code != http.StatusCreated {
		t.Fatalf("create command job: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/jobs/cmd/publish", `{"reviewed":1}`, alice); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("publish a job with no folder: %d %s", w.Code, w.Body)
	}
	if reg.Count() != 0 {
		t.Fatal("a bundle was pushed")
	}
}

// The preview says whether this publish is the workflow's first version.
// The first takes what it does in the publisher's words; a later one keeps
// SKILL.md's.
func TestTheFirstVersionTakesWhatItDoes(t *testing.T) {
	t.Parallel()
	f, _, _ := published(t)
	alice := f.Session(apitest.AliceID)
	latest := func() int64 {
		w := f.Do("GET", "/api/jobs/sales/publish-preview", "", alice)
		return apitest.Decode[jobPreviewJSON](t, w).Latest
	}
	if n := latest(); n != 0 {
		t.Fatalf("latest before the first publish = %d", n)
	}
	w := f.Do("POST", "/api/jobs/sales/publish", `{"description":"Sums each region's sales every night."}`, alice)
	if w.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	if got := apitest.Decode[publishedJSON](t, w).Workflow.Description; got != "Sums each region's sales every night." {
		t.Fatalf("description %q", got)
	}
	if n := latest(); n != 1 {
		t.Fatalf("latest after the first publish = %d", n)
	}
	for _, d := range []string{"\u202eSneaky", "   "} {
		if w := f.Do("POST", "/api/jobs/sales/publish", fmt.Sprintf(`{"description":%q}`, d), alice); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("description %q: %d %s", d, w.Code, w.Body)
		}
	}
}
