package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// jobFixture is a fixture with alice's job "nightly", granted fake's
// tools, and a run of it that is going.
type jobFixture struct {
	*fixture
	job model.Job
	run model.Run
}

func newJobFixture(t *testing.T, o options, tools ...string) *jobFixture {
	t.Helper()
	f := newFixture(t, o)
	in := &model.Job{
		Namespace: "tapas-apps", Name: "nightly", Owner: "alice",
		Spec: model.JobSpec{
			Template: "lab", Engine: "papermill", Source: model.JobSource{Path: "report.ipynb"},
			Connectors: []model.JobConnectorGrant{{Connector: "fake", Tools: tools}},
		},
	}
	in.ApplyDefaults()
	job, err := f.db.Jobs().Create(ctx, model.Actor{Person: "alice"}, in)
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.db.Jobs().RecordRun(ctx, model.Run{
		JobID: job.ID, Handle: "nightly-1", Trigger: "schedule", Outcome: model.RunOutcomeRunning, StartTime: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &jobFixture{fixture: f, job: job, run: run}
}

// caller is the job's run calling with its connectors token and run.
func (f *jobFixture) caller(run string) connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: "alice", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember},
		Token:  token.Token{ID: "t-job", Owner: "alice", Job: f.job.ID, Scope: token.ScopeConnectors},
		JobRun: run,
	}
}

func (f *jobFixture) calls(t *testing.T) []store.RunToolCall {
	t.Helper()
	got, err := f.db.Jobs().RunToolCalls(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func notFound(t *testing.T, res *sdk.CallToolResult) {
	t.Helper()
	if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgConnectorToolNotFound) {
		t.Fatalf("want no such tool, got %+v", res)
	}
}

// A job's run calls the read tools its owner granted, as its owner, and
// nothing else: other tools answer as unknown, and so does a granted tool
// the admin no longer has as a read.
func TestAJobCallsOnlyItsGrantedReadTools(t *testing.T) {
	t.Parallel()
	f := newJobFixture(t, options{}, "echo", "post")
	res := call(t, f.fixture, f.caller("nightly-1"), "fake__echo", `{"text":"hi"}`)
	if res.IsError || text(t, res) != `{"text":"hi"}` {
		t.Fatalf("granted read: %+v", res)
	}
	if calls := f.fake.Calls(); len(calls) != 1 || calls[0].Bearer != bearer {
		t.Fatalf("calls %+v", calls)
	}
	// post is granted but a write: a job never writes.
	notFound(t, call(t, f.fixture, f.caller("nightly-1"), "fake__post", `{}`))
	if tools := names(f.b.Tools(ctx, f.caller("nightly-1"))); len(tools) != 1 || tools["fake__echo"] == nil {
		t.Fatalf("job's tools %v", tools)
	}

	g := newJobFixture(t, options{}, "post")
	notFound(t, call(t, g.fixture, g.caller("nightly-1"), "fake__echo", `{}`))
	if tools := g.b.Tools(ctx, g.caller("nightly-1")); len(tools) != 0 {
		t.Fatalf("ungranted tools listed: %v", names(tools))
	}
	if n := len(g.fake.Calls()); n != 0 {
		t.Fatalf("an ungranted call reached the connector %d times", n)
	}
}

// A job's call needs a run of that job that is going now, named by its
// handle; anything else answers as an unknown tool and lists nothing.
func TestAJobCallNeedsARunOfItsJobGoingNow(t *testing.T) {
	t.Parallel()
	f := newJobFixture(t, options{}, "echo")
	other := newJob(t, f.db, "weekly")
	if _, err := f.db.Jobs().RecordRun(ctx, model.Run{JobID: other.ID, Handle: "weekly-1", Trigger: "manual", Outcome: model.RunOutcomeRunning}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"", "nightly-2", "weekly-1"} {
		notFound(t, call(t, f.fixture, f.caller(run), "fake__echo", `{}`))
		if tools := f.b.Tools(ctx, f.caller(run)); len(tools) != 0 {
			t.Fatalf("run %q lists %v", run, names(tools))
		}
	}
	done := f.run
	done.Outcome, done.FinishTime = model.RunOutcomeSucceeded, time.Now()
	if _, err := f.db.Jobs().RecordRun(ctx, done); err != nil {
		t.Fatal(err)
	}
	notFound(t, call(t, f.fixture, f.caller("nightly-1"), "fake__echo", `{}`))
	if n := len(f.fake.Calls()); n != 0 {
		t.Fatalf("refused calls reached the connector %d times", n)
	}
}

// Any other job token is refused as before (D15): a job's read or
// read-write token never reaches a connector, whatever its grant.
func TestAJobsTemplateTokenIsStillRefused(t *testing.T) {
	t.Parallel()
	f := newJobFixture(t, options{}, "echo")
	for _, scope := range []token.Scope{token.ScopeRead, token.ScopeReadWrite} {
		c := f.caller("nightly-1")
		c.Token.Scope = scope
		res := call(t, f.fixture, c, "fake__echo", `{}`)
		if !res.IsError || text(t, res) != reasons.Msg(reasons.MsgConnectorNotForAppTokens) {
			t.Fatalf("%s: %+v", scope, res)
		}
		if tools := f.b.Tools(ctx, c); len(tools) != 0 {
			t.Fatalf("%s lists %v", scope, names(tools))
		}
	}
	// An app's token of scope connectors is not a job's.
	c := f.caller("nightly-1")
	c.Token.Job, c.Token.App = "", &token.App{Namespace: "ns", Name: "app-1", Short: "app"}
	if res := call(t, f.fixture, c, "fake__echo", `{}`); !res.IsError {
		t.Fatalf("app token of scope connectors: %+v", res)
	}
	if n := len(f.fake.Calls()); n != 0 {
		t.Fatalf("refused calls reached the connector %d times", n)
	}
}

// The policy is told the job, its run and its grant, and that a job, not a
// person or their agent, makes the call. A rule
// that wants the call approved denies it: nobody is there to approve.
func TestAJobsCallIsAskedOfThePolicyAndNeverBecomesAPlan(t *testing.T) {
	t.Parallel()
	r := &recording{}
	f := newJobFixture(t, options{policy: r}, "echo")
	call(t, f.fixture, f.caller("nightly-1"), "fake__echo", `{}`)
	in := r.seen[0]
	if in.Job == nil || *in.Job != (policy.Job{ID: f.job.ID, Name: "nightly"}) ||
		in.Run == nil || *in.Run != (policy.Run{ID: f.run.ID, Trigger: "schedule"}) ||
		in.Grant == nil || len(in.Grant.Connectors) != 1 || !slices.Equal(in.Grant.Connectors[0].Tools, []string{"echo"}) ||
		in.Agent != (policy.Agent{Kind: policy.AgentJob, Token: f.caller("nightly-1").Token.ID}) || in.Phase != policy.PhaseRead {
		t.Fatalf("input %+v", in)
	}

	for _, d := range []policy.Decision{{Effect: policy.RequireApproval}, {Effect: policy.Deny, Reason: "Not tonight."}} {
		g := newJobFixture(t, options{policy: decided{d}}, "echo")
		res := call(t, g.fixture, g.caller("nightly-1"), "fake__echo", `{}`)
		want := reasons.Msg(reasons.MsgConnectorDeniedByPolicy, "Not tonight")
		if d.Effect == policy.RequireApproval {
			want = reasons.Msg(reasons.MsgConnectorDeniedByPolicy, reasons.Msg(reasons.MsgConnectorJobNeedsApproval))
		}
		if !res.IsError || text(t, res) != want || len(g.fake.Calls()) != 0 {
			t.Fatalf("%s: %+v", d.Effect, res)
		}
		if ps, err := g.db.Plans().Pending(ctx, "alice", time.Now()); err != nil || len(ps) != 0 {
			t.Fatalf("%s made plans %+v %v", d.Effect, ps, err)
		}
	}
}

// Each of a run's calls of a granted tool is counted by outcome, next to
// its audit row, which names the job and the run.
func TestAJobsCallsAreCountedForItsRun(t *testing.T) {
	t.Parallel()
	f := newJobFixture(t, options{}, "echo")
	call(t, f.fixture, f.caller("nightly-1"), "fake__echo", `{}`)
	call(t, f.fixture, f.caller("nightly-1"), "fake__echo", `{}`)
	got := f.calls(t)
	if len(got) != 1 || got[0].Connector != "fake" || got[0].Tool != "echo" || got[0].Outcome != "ok" || got[0].Calls != 2 {
		t.Fatalf("calls %+v", got)
	}
	rows := callRows(t, f.db)
	var d map[string]any
	if json.Unmarshal(rows[0].Detail, &d) != nil || d["job"] != f.job.ID || d["run"] != f.run.ID || d["agent"] != "" {
		t.Fatalf("detail %s", rows[0].Detail)
	}

	g := newJobFixture(t, options{tokens: noConnection{}}, "echo")
	res := call(t, g.fixture, g.caller("nightly-1"), "fake__echo", `{}`)
	if !res.IsError {
		t.Fatalf("not connected: %+v", res)
	}
	if got := g.calls(t); len(got) != 1 || got[0].Outcome != "not_connected" || got[0].Calls != 1 {
		t.Fatalf("calls %+v", got)
	}
}

// A call whose count cannot be written is withheld, as one whose audit row
// cannot be (D19).
func TestAJobCallWhoseCountFailsIsWithheld(t *testing.T) {
	t.Parallel()
	f := newJobFixture(t, options{jobs: func(db *store.Store) broker.Jobs { return failingCount{broker.StoreJobs{DB: db}} }}, "echo")
	res := call(t, f.fixture, f.caller("nightly-1"), "fake__echo", `{"text":"secret"}`)
	if !res.IsError || text(t, res) == `{"text":"secret"}` {
		t.Fatalf("withheld: %+v", res)
	}
}

type failingCount struct{ broker.StoreJobs }

func (failingCount) CountCall(context.Context, string, string, string, string, time.Time) error {
	return errors.New("database gone")
}

// noConnection is a token source with nobody connected.
type noConnection struct{}

func (noConnection) Token(context.Context, connectors.Connector, string) (string, error) {
	return "", connectors.ErrNotConnected
}

func newJob(t *testing.T, db *store.Store, name string) model.Job {
	t.Helper()
	in := &model.Job{
		Namespace: "tapas-apps", Name: name, Owner: "alice",
		Spec: model.JobSpec{Template: "lab", Engine: "papermill", Source: model.JobSource{Path: "weekly.ipynb"}},
	}
	in.ApplyDefaults()
	job, err := db.Jobs().Create(ctx, model.Actor{Person: "alice"}, in)
	if err != nil {
		t.Fatal(err)
	}
	return job
}
