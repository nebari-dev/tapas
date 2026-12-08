//go:build !local

package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// agentJobFixture is the grant fixture with a template "agents" whose jobs
// run the coding agent (engine agent) or a command.
type agentJobFixture struct{ grantFixture }

func newAgentJobFixture(t *testing.T) agentJobFixture {
	t.Helper()
	f := newGrantFixture(t)
	addAgentsTemplate(t, f.Fixture)
	return agentJobFixture{f}
}

// addAgentsTemplate adds the template "agents" to f.
func addAgentsTemplate(t *testing.T, f *apitest.Fixture) {
	t.Helper()
	tpl := gatewaytest.Template("agents", "jupyterlab")
	tpl.Source = "admin"
	tpl.Spec.Jobs = &model.TemplateJobs{Engines: []string{"agent", "command"}}
	if _, err := f.Db.Templates().Put(context.Background(), model.Actor{Person: "admin"}, *tpl, 0); err != nil {
		t.Fatal(err)
	}
}

// Trust lets an agent act without asking, but never set a job's agent
// block: the block outlives the trust, so its owner always approves it.
func TestATrustedAgentStillProposesAJobsAgent(t *testing.T) {
	f := newTrustFixture(t, apitest.Options{})
	addAgentsTemplate(t, f.Fixture)
	wantCode(t, "owner create", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":{"prompt":"first"}}`, f.alice), http.StatusCreated)
	f.trust(f.alice, 8)
	wantTitle(t, "set", f.agent("PUT", "/api/jobs/weekly/agent", `{"agent":`+weeklyAgent+`}`), http.StatusForbidden, reasons.Msg(reasons.MsgJobAgentAgentProposes))
	wantTitle(t, "create", f.agent("POST", "/api/jobs", `{"displayName":"Other","template":"agents","engine":"agent","agent":`+weeklyAgent+`}`), http.StatusForbidden, reasons.Msg(reasons.MsgJobAgentAgentProposes))
	j, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.LocalAlice(), "weekly")
	if err != nil || j.Spec.Agent.Prompt != "first" {
		t.Fatalf("stored %+v %v", j.Spec.Agent, err)
	}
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

// The agent block is a credential the job holds: a coding agent cannot make
// a job with one nor change a job that has one; changing the job keeps it.
func TestAnAgentBlockIsHeldLikeACredential(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	wantTitle(t, "agent create", f.agent("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":`+weeklyAgent+`}`),
		http.StatusForbidden, reasons.Msg(reasons.MsgJobAgentAgentProposes))
	wantCode(t, "create", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":`+weeklyAgent+`}`, f.alice), http.StatusCreated)
	wantTitle(t, "agent update", f.agent("PUT", "/api/jobs/weekly", `{"displayName":"Weekly 2","template":"agents","engine":"agent"}`),
		http.StatusForbidden, reasons.Msg(reasons.MsgAgentNeedsPerson))
	wantCode(t, "owner update", f.Do("PUT", "/api/jobs/weekly", `{"displayName":"Weekly 2","template":"agents","engine":"agent","schedule":{"cron":"0 8 * * 1","timeZone":"UTC"}}`, f.alice), http.StatusOK)
	if got := f.agentOf(t, "weekly"); got == nil || got.Prompt != "Read my reviews and write my focus areas" {
		t.Fatalf("after update %+v", got)
	}
}

// Only the owner sets a job's agent block, with PUT /api/jobs/{name}/agent:
// a platform admin is refused, someone else does not find the job, and a
// coding agent's token is told to propose it instead.
func TestOnlyTheOwnerSetsAJobsAgent(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	wantCode(t, "create", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":{"prompt":"first"}}`, f.alice), http.StatusCreated)
	body := `{"agent":` + weeklyAgent + `}`
	admin := f.Session("root-cccccccc", "javo-admins")
	wantTitle(t, "admin", f.Do("PUT", "/api/jobs/weekly/agent?owner="+apitest.LocalAlice(), body, admin), http.StatusForbidden, reasons.Msg(reasons.MsgJobAgentOwnerOnly))
	wantCode(t, "bob", f.Do("PUT", "/api/jobs/weekly/agent?owner="+apitest.LocalAlice(), body, f.Session("bob-0000")), http.StatusNotFound)
	wantTitle(t, "agent", f.agent("PUT", "/api/jobs/weekly/agent", body), http.StatusForbidden, reasons.Msg(reasons.MsgJobAgentAgentProposes))
	if got := f.agentOf(t, "weekly"); got.Prompt != "first" {
		t.Fatalf("changed by someone else: %+v", got)
	}
	w := f.Do("PUT", "/api/jobs/weekly/agent", body, f.alice)
	wantCode(t, "owner", w, http.StatusOK)
	if got := apitest.Decode[struct{ Agent *agentJSON }](t, w).Agent; got == nil || got.Folder != "notes" || got.MaxTokens != 50000 {
		t.Fatalf("answer %+v", got)
	}
	w = f.Do("PUT", "/api/jobs/weekly/agent", `{"agent":{"prompt":"x","folder":"/abs"}}`, f.alice)
	if p := apitest.Decode[apitest.Problem](t, w); w.Code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != "body.agent.folder" {
		t.Fatalf("bad folder: %d %s", w.Code, w.Body)
	}
	wantCode(t, "a command job", f.Do("PUT", "/api/jobs/plainjob/agent", body, f.alice), http.StatusUnprocessableEntity)
}

// proposeAgent has the coding agent propose set-job-agent for job with
// params and returns the plan.
func (f agentJobFixture) proposeAgent(t *testing.T, job string, params map[string]string) plans.Plan {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"source": "mcp:pi", "proposal": map[string]any{
		"action": "set-job-agent", "target": job, "params": params,
	}})
	w := f.agent("POST", "/api/plans", string(body))
	wantCode(t, "propose", w, http.StatusCreated)
	return apitest.Decode[plans.Plan](t, w)
}

// A coding agent proposes the agent block and the tools in one plan; the
// plan pins the job's version and shows the prompt, folder, skills, cap,
// model use and tools; the owner approves it once and the job holds both.
func TestAnAgentProposesAJobsAgentTheOwnerApproves(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	wantCode(t, "create", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":{"prompt":"first"},"schedule":{"cron":"0 8 * * 1","timeZone":"UTC"}}`, f.alice), http.StatusCreated)
	job := f.stored(t, "weekly")
	p := f.proposeAgent(t, "weekly", map[string]string{"agent": weeklyAgent, "connectors": `[{"connector":"fake","tools":["search"]}]`, "version": "999"})
	if p.Planned.Params["version"] != jsonInt(job.Version) || p.Planned.Params["job"] != job.ID || p.Planned.TargetName != "Weekly" {
		t.Fatalf("planned %+v", p.Planned)
	}
	for _, s := range []string{"Read my reviews and write my focus areas", "notes", "skills/focus.md", "50000", "platform model", "fake: search", "0 8 * * 1", "as they are in your home folder when it starts"} {
		if !strings.Contains(p.Planned.Summary, s) {
			t.Fatalf("summary %q lacks %q", p.Planned.Summary, s)
		}
	}
	changed := map[string]actions.Change{}
	for _, c := range p.Planned.Changes {
		changed[c.Field] = c
	}
	if c := changed["prompt"]; c.From != "first" || c.To != "Read my reviews and write my focus areas" {
		t.Fatalf("prompt change %+v", c)
	}
	for _, field := range []string{"folder", "skills", "maxTokens", "model", "fake"} {
		if _, ok := changed[field]; !ok {
			t.Fatalf("no change of %s in %+v", field, p.Planned.Changes)
		}
	}
	if got := f.stored(t, "weekly").Spec; got.Agent.Prompt != "first" || len(got.Connectors) != 0 {
		t.Fatalf("proposing changed the job: %+v", got)
	}

	if got := f.decide(t, p.ID, http.StatusOK); got.State != plans.Applied {
		t.Fatalf("approved %+v", got)
	}
	got := f.stored(t, "weekly").Spec
	if got.Agent == nil || got.Agent.Folder != "notes" || len(got.Connectors) != 1 || !slices.Equal(got.Connectors[0].Tools, []string{"search"}) {
		t.Fatalf("stored %+v %+v", got.Agent, got.Connectors)
	}
}

// A plan approved after the job changed is refused, and a plan that asks
// for nothing new or for an unreadable block is refused when proposed.
func TestAnAgentPlanIsChecked(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	wantCode(t, "create", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":{"prompt":"first"}}`, f.alice), http.StatusCreated)
	p := f.proposeAgent(t, "weekly", map[string]string{"agent": weeklyAgent})
	wantCode(t, "rename", f.Do("PUT", "/api/jobs/weekly", `{"displayName":"Weekly 2","template":"agents","engine":"agent"}`, f.alice), http.StatusOK)
	wantTitle(t, "approve", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusConflict, reasons.Msg(reasons.MsgJobChangedSinceAsked))
	if got := f.agentOf(t, "weekly"); got.Prompt != "first" {
		t.Fatalf("applied %+v", got)
	}
	propose := func(params map[string]string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"source": "mcp:pi", "proposal": map[string]any{"action": "set-job-agent", "target": "weekly", "params": params}})
		return f.agent("POST", "/api/plans", string(body))
	}
	wantCode(t, "the same block", propose(map[string]string{"agent": `{"prompt":"first"}`}), http.StatusConflict)
	wantTitle(t, "not an object", propose(map[string]string{"agent": `"hi"`}), http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgJobAgentParamInvalid))
	wantCode(t, "a folder outside", propose(map[string]string{"agent": `{"prompt":"x","folder":"../up"}`}), http.StatusUnprocessableEntity)
	wantCode(t, "a write tool", propose(map[string]string{"agent": `{"prompt":"x"}`, "connectors": `[{"connector":"fake","tools":["post"]}]`}), http.StatusUnprocessableEntity)
	wantCode(t, "a command job", func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"source": "mcp:pi", "proposal": map[string]any{"action": "set-job-agent", "target": "plainjob", "params": map[string]string{"agent": `{"prompt":"x"}`}}})
		return f.agent("POST", "/api/plans", string(body))
	}(), http.StatusUnprocessableEntity)
}

// A job deleted and made again under the same name is not the job an agent
// block was asked for, though its version starts over.
func TestAnAgentPlanIsRefusedForAJobMadeAgain(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	wantCode(t, "create", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":{"prompt":"first"}}`, f.alice), http.StatusCreated)
	p := f.proposeAgent(t, "weekly", map[string]string{"agent": weeklyAgent})
	old := f.stored(t, "weekly")
	wantCode(t, "delete", f.Do("DELETE", "/api/jobs/weekly", "", f.alice), http.StatusNoContent)
	if err := f.Db.Jobs().Purge(context.Background(), model.Actor{System: model.SystemController}, old.ID); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "make again", f.Do("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"agent","agent":{"prompt":"first"}}`, f.alice), http.StatusCreated)
	if again := f.stored(t, "weekly"); again.Version != old.Version {
		t.Fatalf("versions %d and %d: the test needs them equal", old.Version, again.Version)
	}
	wantTitle(t, "approve", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusConflict, reasons.Msg(reasons.MsgJobChangedSinceAsked))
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

// The flow a coding agent follows: it makes a plain job on a template that
// runs agents (no credential, so no approval), then proposes the agent
// block and the tools in one plan. Approving it, once, makes the job an
// agent job: its engine becomes agent, the plan says so, and the command
// it had is gone.
func TestAnAgentTurnsItsJobIntoAnAgentJobWithOneApproval(t *testing.T) {
	t.Parallel()
	f := newAgentJobFixture(t)
	wantCode(t, "agent creates", f.agent("POST", "/api/jobs", `{"displayName":"Weekly","template":"agents","engine":"command","command":"true","schedule":{"cron":"0 8 * * 1","timeZone":"UTC"}}`), http.StatusCreated)
	p := f.proposeAgent(t, "weekly", map[string]string{"agent": weeklyAgent, "connectors": `[{"connector":"fake","tools":["search"]}]`})
	if i := slices.IndexFunc(p.Planned.Changes, func(c actions.Change) bool { return c.Field == "engine" }); i < 0 ||
		p.Planned.Changes[i].From != "command" || p.Planned.Changes[i].To != model.JobEngineAgent {
		t.Fatalf("changes %+v", p.Planned.Changes)
	}
	if got := f.decide(t, p.ID, http.StatusOK); got.State != plans.Applied {
		t.Fatalf("approved %+v", got)
	}
	got := f.stored(t, "weekly").Spec
	if got.Engine != model.JobEngineAgent || len(got.Command) != 0 || got.Agent == nil || got.Agent.Folder != "notes" ||
		len(got.Connectors) != 1 || got.Schedule == nil || got.Schedule.Cron != "0 8 * * 1" {
		t.Fatalf("stored %+v", got)
	}
	// The agent can no longer change it: it holds credentials now.
	wantCode(t, "agent changes it", f.agent("PUT", "/api/jobs/weekly", `{"displayName":"Weekly","template":"agents","engine":"command","command":"true"}`), http.StatusForbidden)
}
