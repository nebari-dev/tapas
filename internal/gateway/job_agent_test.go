//go:build !local

package gateway_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
)

// agentJobFixture is the grant fixture with a template "agents" whose jobs
// run the coding agent (engine agent) or a command.
type agentJobFixture struct{ grantFixture }

func newAgentJobFixture(t *testing.T) agentJobFixture {
	t.Helper()
	f := newGrantFixture(t)
	tpl := gatewaytest.Template("agents", "jupyterlab")
	tpl.Source = "admin"
	tpl.Spec.Jobs = &model.TemplateJobs{Engines: []string{"agent", "command"}}
	if _, err := f.Db.Templates().Put(context.Background(), model.Actor{Person: "admin"}, *tpl, 0); err != nil {
		t.Fatal(err)
	}
	return agentJobFixture{f}
}

// agentJSON is a job's agent block as GET /api/jobs/{name} shows it.
type agentJSON struct {
	Prompt, Folder string
	Skills         []string
	MaxTokens      int64
}

func (f agentJobFixture) agentOf(t *testing.T, job string) *agentJSON {
	t.Helper()
	w := f.Do("GET", "/api/jobs/"+job, "", f.alice)
	wantCode(t, "get "+job, w, http.StatusOK)
	return apitest.Decode[struct{ Agent *agentJSON }](t, w).Agent
}

const weeklyAgent = `{"prompt":"Read my reviews and write my focus areas","folder":"notes","skills":["skills/focus.md"],"maxTokens":50000}`

// The owner makes a job that runs the coding agent: no file, the agent
// block instead, which the job holds and its page shows.
func TestTheOwnerMakesAnAgentJob(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	w := f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":`+weeklyAgent+`}`, f.alice)
	wantCode(t, "create", w, http.StatusCreated)
	got := f.agentOf(t, "weekly")
	if got == nil || got.Prompt != "Read my reviews and write my focus areas" || got.Folder != "notes" || !slices.Equal(got.Skills, []string{"skills/focus.md"}) || got.MaxTokens != 50000 {
		t.Fatalf("agent %+v", got)
	}
	if a := f.stored(t, "weekly").Spec.Agent; a == nil || a.Prompt != got.Prompt {
		t.Fatalf("stored %+v", a)
	}
}

// An agent job needs its block, no other job takes one, and the block is
// checked: each problem is a field error at agent.
func TestAnAgentJobsBlockIsChecked(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	for _, c := range []struct{ what, body, field string }{
		{"no block", `{"displayName":"A","template":"agents","engine":"agent"}`, "agent"},
		{"a block on a command job", `{"displayName":"A","template":"agents","engine":"command","command":"date","agent":{"prompt":"hi"}}`, "agent"},
		{"a folder outside the home", `{"displayName":"A","template":"agents","engine":"agent","agent":{"prompt":"hi","folder":"../bob"}}`, "agent.folder"},
		{"a skill outside the home", `{"displayName":"A","template":"agents","engine":"agent","agent":{"prompt":"hi","skills":["ok.md","/etc/passwd"]}}`, "agent.skills[1]"},
		{"a blank prompt", `{"displayName":"A","template":"agents","engine":"agent","agent":{"prompt":"  "}}`, "agent.prompt"},
		{"a template without the engine", `{"displayName":"A","template":"lab","engine":"agent","agent":{"prompt":"hi"}}`, "engine"},
	} {
		w := f.Do("POST", "/api/jobs", c.body, f.alice)
		p := apitest.Decode[apitest.Problem](t, w)
		if w.Code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != "body."+c.field {
			t.Errorf("%s: %d %s", c.what, w.Code, w.Body)
		}
	}
}
