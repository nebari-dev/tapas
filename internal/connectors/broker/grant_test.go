package broker_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// jobs is a fake broker.Jobs: one job's grant and its run's call counts.
type jobs struct {
	mu    sync.Mutex
	grant connectors.JobGrant
	err   error // Grant answers it
	// asked are the job and run ids Grant was asked for.
	asked [][2]string
	calls map[string]int // per tool
	// lose is how many AddRunCall calls lose to another replica: each moves
	// the count by one, as the other replica's call did, and answers false.
	lose int
	// stuck makes every AddRunCall lose without moving the count: a store
	// that never counts.
	stuck bool
	// delay is how long each RunCalls after the gate and each AddRunCall
	// take, as a store round trip.
	delay time.Duration
	// gate holds the first reads, each with the count it read, until this
	// many have come, so that many calls read the same count; 0 holds none.
	gate            int
	arrived         int
	opened          chan struct{}
	runErr, addErr  error
	adds            []int // the was of each AddRunCall
	refused         []model.RunRefusal
	logged          []model.RunCallEntry
	runCallsAskedOf []string
}

func (j *jobs) Grant(_ context.Context, jobID, runID string) (connectors.JobGrant, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.asked = append(j.asked, [2]string{jobID, runID})
	return j.grant, j.err
}

func (j *jobs) RunCalls(_ context.Context, runID, tool string) (int, error) {
	j.mu.Lock()
	j.runCallsAskedOf = append(j.runCallsAskedOf, runID+" "+tool)
	n, err := j.calls[tool], j.runErr
	if j.arrived < j.gate {
		j.arrived++
		if j.arrived == j.gate {
			close(j.opened)
		}
		j.mu.Unlock()
		select {
		case <-j.opened:
		case <-time.After(5 * time.Second):
		}
		return n, err
	}
	j.mu.Unlock()
	if j.delay == 0 {
		return n, err
	}
	time.Sleep(j.delay)
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.calls[tool], j.runErr
}

func (j *jobs) AddRunCall(_ context.Context, _, _, tool string, was int) (bool, error) {
	time.Sleep(j.delay)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.adds = append(j.adds, was)
	if j.addErr != nil {
		return false, j.addErr
	}
	if j.stuck {
		return false, nil
	}
	if j.lose > 0 {
		j.lose--
		j.calls[tool]++
		return false, nil
	}
	if j.calls[tool] != was {
		return false, nil
	}
	j.calls[tool]++
	return true, nil
}

func (j *jobs) Refuse(_ context.Context, r model.RunRefusal) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.refused = append(j.refused, r)
	return nil
}

func (j *jobs) count(tool string) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.calls[tool]
}

func (j *jobs) addsMade() []int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]int(nil), j.adds...)
}

func (j *jobs) grantsAsked() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.asked)
}

// granted is a fake whose job job-1 may call fake__echo (read) and
// fake__post (write) on conn in run run-1.
func granted(conn connectors.Connector) *jobs {
	return &jobs{
		grant: connectors.JobGrant{
			Job: policy.Job{Name: "nightly", ID: "job-1"},
			Run: policy.Run{ID: "run-1", Trigger: "schedule"},
			Connectors: model.JobConnectors{
				Calls: []model.JobConnectorCall{
					{Tool: "fake__echo", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"},
					{Tool: "fake__post", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "write"},
				},
				Plan: "plan-1", ApprovedBy: "alice",
			},
		},
		calls: map[string]int{},
	}
}

// jobCaller is job-1's connectors token calling in run-1.
func jobCaller() connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: "alice", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember},
		Token: token.Token{ID: "jt-1", Owner: "alice", Scope: token.ScopeConnectors, Job: "job-1"},
		Job:   &connectors.JobCaller{ID: "job-1", Run: "run-1", Attempt: "nightly-run-1-abcde"},
	}
}

// counting is an org policy that records what it was asked and denies a
// call the run has already made n of; n 0 never denies.
type counting struct {
	mu   sync.Mutex
	n    int
	seen []policy.Input
}

func (p *counting) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, in)
	if p.n > 0 && in.Run != nil && in.Run.Calls >= p.n {
		return policy.Decision{Effect: policy.Deny, Reason: "At most 3 calls a run."}, nil
	}
	return policy.Decision{Effect: policy.Allow}, nil
}

func (p *counting) calls() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int
	for _, in := range p.seen {
		if in.Run == nil {
			out = append(out, -1)
			continue
		}
		out = append(out, in.Run.Calls)
	}
	return out
}

// A listed call of a job is forwarded once, under its grant, with no plan:
// a listed write too. The org policy is asked in phase read for a tool
// approved as read and apply for one approved as write, marked as a job's
// call by grant, job and run, never by approval.
func TestAListedCallOfAJobIsForwardedOnceWithNoPlan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tool string
		phase      policy.Phase
		mode       string
	}{
		{name: "a listed read", tool: "fake__echo", phase: policy.PhaseRead, mode: "read"},
		{name: "a listed write", tool: "fake__post", phase: policy.PhaseApply, mode: "write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pol := &counting{}
			f := newFixture(t, options{policy: pol})
			j := granted(f.conn)
			f.b = jobBroker(f, j, pol, nil)
			res := call(t, f, jobCaller(), tc.tool, `{"text":"hi"}`)
			if res.IsError {
				t.Fatalf("%s: %+v", tc.tool, res)
			}
			if got := f.fake.Calls(); len(got) != 1 || "fake__"+got[0].Tool != tc.tool {
				t.Fatalf("forwarded %v, want one call of %s", got, tc.tool)
			}
			if pending, _ := f.db.Plans().Pending(ctx, "alice"); len(pending) != 0 {
				t.Fatalf("plans made %+v, want none", pending)
			}
			if got := j.count(tc.tool); got != 1 {
				t.Fatalf("count %d, want 1", got)
			}
			if len(pol.seen) != 1 {
				t.Fatalf("policy asked %d times", len(pol.seen))
			}
			in := pol.seen[0]
			if in.Phase != tc.phase || in.Approval != nil || in.Where.Mode != tc.mode {
				t.Fatalf("policy input phase %q mode %q approval %+v", in.Phase, in.Where.Mode, in.Approval)
			}
			wantGrant, wantJob := &policy.Grant{Plan: "plan-1", By: "alice"}, &policy.Job{Name: "nightly", ID: "job-1"}
			wantRun := &policy.Run{ID: "run-1", Trigger: "schedule", Calls: 0}
			if !reflect.DeepEqual(in.Grant, wantGrant) || !reflect.DeepEqual(in.Job, wantJob) || !reflect.DeepEqual(in.Run, wantRun) {
				t.Fatalf("policy input grant %+v job %+v run %+v", in.Grant, in.Job, in.Run)
			}
		})
	}
}

// jobBroker is a broker over f's connector with jobs as its Jobs and
// forwarder (nil: the real client).
func jobBroker(f *fixture, j broker.Jobs, p policy.Checker, fw client.Forwarder) *broker.Broker {
	if fw == nil {
		fw = &client.Client{HTTP: &http.Client{}}
	}
	cfg := broker.Config{
		Connectors: f.reg, Forwarder: fw, Tokens: staticBearer{}, Policy: p, Audit: f.db.Audit(),
		PublicURL: "https://tapas.example.org", Plans: f.plans,
	}
	if j != nil {
		cfg.Jobs = j
	}
	return broker.New(cfg)
}

// staticBearer is the fixture's bearer for everyone.
type staticBearer struct{}

func (staticBearer) Token(context.Context, connectors.Connector, string) (string, error) {
	return bearer, nil
}

// A job's call is refused, and not forwarded or counted, when the grant
// does not allow it: the run is not the job's, the grant is void, the tool
// is not on the list, or the connector or the tool's mode changed since
// approval. The grant is not asked for a call that names no run.
func TestAJobsCallOutsideItsGrantIsRefused(t *testing.T) {
	t.Parallel()
	serverError := reasons.Msg(reasons.MsgServerError)
	runNotFound := reasons.Msg(reasons.MsgRunNotFound)
	for _, tc := range []struct {
		name   string
		tool   string
		caller func(*connectors.Caller)
		edit   func(j *jobs, conn connectors.Connector)
		noJobs bool
		want   string
		// asked is whether the grant is read at all.
		asked bool
	}{
		{name: "a call that names no run", caller: func(c *connectors.Caller) { c.Job.Run = "" }, want: runNotFound},
		{name: "a call that names no attempt", caller: func(c *connectors.Caller) { c.Job.Attempt = "" }, want: runNotFound},
		{name: "no grants are configured", noJobs: true, want: serverError},
		{name: "a run that is not the job's", edit: func(j *jobs, _ connectors.Connector) { j.err = store.ErrNotFound }, want: runNotFound, asked: true},
		{name: "a grant that cannot be read", edit: func(j *jobs, _ connectors.Connector) { j.err = errors.New("disk on fire") }, want: serverError, asked: true},
		{name: "a grant of another run", edit: func(j *jobs, _ connectors.Connector) { j.grant.Run.ID = "run-2" }, want: runNotFound, asked: true},
		{name: "a grant of another job", edit: func(j *jobs, _ connectors.Connector) { j.grant.Job.ID = "job-2" }, want: runNotFound, asked: true},
		{name: "a grant void as the job changed", edit: func(j *jobs, _ connectors.Connector) { j.grant.Void = connectors.VoidJobChanged },
			want: reasons.Msg(reasons.MsgJobCallGrantJobChanged, "fake__echo"), asked: true},
		{name: "a grant void as a tool's mode changed", edit: func(j *jobs, _ connectors.Connector) { j.grant.Void = connectors.VoidToolMode },
			want: reasons.Msg(reasons.MsgJobCallGrantToolModeChanged, "fake__echo"), asked: true},
		{name: "a grant void as the owner's email changed", edit: func(j *jobs, _ connectors.Connector) { j.grant.Void = connectors.VoidOwnerEmail },
			want: reasons.Msg(reasons.MsgJobCallGrantOwnerEmailChanged, "fake__echo"), asked: true},
		{name: "a grant whose end date passed", edit: func(j *jobs, _ connectors.Connector) {
			end := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
			j.grant.Void, j.grant.Connectors.Until = connectors.VoidEnded, &end
		}, want: reasons.Msg(reasons.MsgJobCallGrantEnded, "fake__echo", "31 Jan 2027, 18:00 UTC"), asked: true},
		{name: "a grant void for a reason the broker does not know", edit: func(j *jobs, _ connectors.Connector) { j.grant.Void = "moon-phase" },
			want: serverError, asked: true},
		{name: "a tool not on the list", tool: "fake__post", edit: func(j *jobs, _ connectors.Connector) {
			j.grant.Connectors.Calls = j.grant.Connectors.Calls[:1]
		}, want: reasons.Msg(reasons.MsgJobCallNotListed, "fake__post"), asked: true},
		{name: "a list with no calls", edit: func(j *jobs, _ connectors.Connector) { j.grant.Connectors.Calls = nil },
			want: reasons.Msg(reasons.MsgJobCallNotListed, "fake__echo"), asked: true},
		{name: "a connector made again since approval", edit: func(j *jobs, _ connectors.Connector) { j.grant.Connectors.Calls[0].ConnectorID = "old-id" },
			want: reasons.Msg(reasons.MsgJobCallConnectorChanged, "fake__echo"), asked: true},
		{name: "a connector moved since approval", edit: func(j *jobs, _ connectors.Connector) {
			j.grant.Connectors.Calls[0].ConnectorURL = "https://elsewhere.example/mcp"
		}, want: reasons.Msg(reasons.MsgJobCallConnectorChanged, "fake__echo"), asked: true},
		{name: "a tool whose admin mode is not the approved one", edit: func(j *jobs, _ connectors.Connector) { j.grant.Connectors.Calls[0].Mode = "write" },
			want: reasons.Msg(reasons.MsgJobCallGrantToolModeChanged, "fake__echo"), asked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pol := &counting{}
			f := newFixture(t, options{})
			j := granted(f.conn)
			if tc.edit != nil {
				tc.edit(j, f.conn)
			}
			var bj broker.Jobs = j
			if tc.noJobs {
				bj = nil
			}
			f.b = jobBroker(f, bj, pol, nil)
			c := jobCaller()
			if tc.caller != nil {
				tc.caller(&c)
			}
			tool := tc.tool
			if tool == "" {
				tool = "fake__echo"
			}
			res := call(t, f, c, tool, `{}`)
			if !res.IsError || text(t, res) != tc.want {
				t.Fatalf("got %+v, want %q", res.Content, tc.want)
			}
			if len(f.fake.Calls()) != 0 || len(pol.seen) != 0 || len(j.addsMade()) != 0 || j.count(tool) != 0 {
				t.Fatalf("forwarded %v, policy asked %d, adds %v", f.fake.Calls(), len(pol.seen), j.addsMade())
			}
			if asked := j.grantsAsked() > 0; asked != tc.asked {
				t.Fatalf("grant asked %v, want %v", asked, tc.asked)
			}
		})
	}
}

// A person's call, or their coding agent's, never reads a job's grant or a
// run's count, even on a broker that has them.
func TestAPersonsCallIgnoresJobs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		caller func() connectors.Caller
	}{
		{name: "a personal token", caller: alice},
		{name: "a coding agent's app token", caller: func() connectors.Caller {
			c := alice()
			c.Token.App = &token.App{Namespace: "ns", Name: "helper-1", Short: "helper"}
			c.AgentApp, c.Agent = true, "helper"
			return c
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			f.b = jobBroker(f, j, allowAll{}, nil)
			if res := call(t, f, tc.caller(), "fake__echo", `{}`); res.IsError {
				t.Fatalf("read: %+v", res)
			}
			if j.grantsAsked() != 0 || len(j.addsMade()) != 0 || len(j.runCallsAskedOf) != 0 {
				t.Fatalf("the call touched jobs: %+v", j)
			}
		})
	}
}

// The count of a run's calls (Q63): the rules see the count read before
// the call, one is added only when the call is to be forwarded and only
// if the count is still what was read (else it is read and the rules
// asked again), a refused call adds nothing, and a call the connector
// fails after it was sent still counts.
func TestARunsCallsAreCountedWhenForwarded(t *testing.T) {
	t.Parallel()
	serverError := reasons.Msg(reasons.MsgServerError)
	for _, tc := range []struct {
		name  string
		tool  string // "" is fake__echo
		limit int    // the policy denies at this count; 0 never
		edit  func(j *jobs)
		fw    func(*fixture) client.Forwarder
		// want is the answer's text ("" for a forwarded call's), forwarded
		// how many calls reached the connector, count the run's count after,
		// asked the counts the policy saw, and adds the was of each add.
		want      string
		denied    bool
		forwarded int
		count     int
		asked     []int
		adds      []int
	}{
		{name: "the first call of a run", forwarded: 1, count: 1, asked: []int{0}, adds: []int{0}},
		{name: "a call under the limit", limit: 3, edit: func(j *jobs) { j.calls["fake__echo"] = 2 },
			forwarded: 1, count: 3, asked: []int{2}, adds: []int{2}},
		{name: "a call at the limit is refused and adds nothing", limit: 3, edit: func(j *jobs) { j.calls["fake__echo"] = 3 },
			want: reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, "fake__echo", "At most 3 calls a run"), denied: true,
			count: 3, asked: []int{3}},
		{name: "a lost add is read and asked again, then refused", limit: 3, edit: func(j *jobs) { j.calls["fake__echo"], j.lose = 2, 1 },
			want: reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, "fake__echo", "At most 3 calls a run"), denied: true,
			count: 3, asked: []int{2, 3}, adds: []int{2}},
		{name: "a lost add is read and asked again, then forwarded", edit: func(j *jobs) { j.lose = 1 },
			forwarded: 1, count: 2, asked: []int{0, 1}, adds: []int{0, 1}},
		{name: "a call the connector fails after it was sent still counts",
			fw:   func(*fixture) client.Forwarder { return &failingCall{err: client.ErrTimeout} },
			want: "The connector did not answer in time.", count: 1, asked: []int{0}, adds: []int{0}},
		{name: "a write the connector fails after it was sent still counts and may have acted", tool: "fake__post",
			fw:    func(*fixture) client.Forwarder { return &failingCall{err: client.ErrTimeout} },
			want:  "The connector did not answer in time, so the change may have been made. Check Fake before you ask for it again.",
			count: 1, asked: []int{0}, adds: []int{0}},
		{name: "a count that cannot be read refuses", edit: func(j *jobs) { j.runErr = errors.New("disk on fire") },
			want: serverError},
		{name: "a count that cannot be added refuses", edit: func(j *jobs) { j.addErr = errors.New("disk on fire") },
			want: serverError, asked: []int{0}, adds: []int{0}},
		{name: "an add that loses many times is retried while the count moves", edit: func(j *jobs) { j.lose = 50 },
			forwarded: 1, count: 51, asked: seq(51), adds: seq(51)},
		{name: "an add that loses without the count moving refuses at once", edit: func(j *jobs) { j.stuck = true },
			want: serverError, asked: []int{0}, adds: []int{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pol := &counting{n: tc.limit}
			f := newFixture(t, options{})
			j := granted(f.conn)
			if tc.edit != nil {
				tc.edit(j)
			}
			var fw client.Forwarder
			if tc.fw != nil {
				fw = tc.fw(f)
			}
			f.b = jobBroker(f, j, pol, fw)
			tool := tc.tool
			if tool == "" {
				tool = "fake__echo"
			}
			res := call(t, f, jobCaller(), tool, `{}`)
			if tc.want == "" && res.IsError || tc.want != "" && (!res.IsError || text(t, res) != tc.want) {
				t.Fatalf("got %+v, want %q", res, tc.want)
			}
			if m, ok := res.StructuredContent.(map[string]any); tc.denied && (!ok || m["outcome"] != broker.DeniedOutcome) {
				t.Fatalf("a denied call's structured content %#v", res.StructuredContent)
			}
			if got := len(f.fake.Calls()); got != tc.forwarded {
				t.Fatalf("forwarded %d, want %d", got, tc.forwarded)
			}
			if got := j.count(tool); got != tc.count {
				t.Fatalf("count %d, want %d", got, tc.count)
			}
			if got := pol.calls(); !reflect.DeepEqual(got, tc.asked) {
				t.Fatalf("policy saw counts %v, want %v", got, tc.asked)
			}
			if got := j.addsMade(); !reflect.DeepEqual(got, tc.adds) {
				t.Fatalf("adds %v, want %v", got, tc.adds)
			}
		})
	}
}

// seq is 0, 1, ..., n-1.
func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// A run's calls are counted per tool, under the run's row id.
func TestARunsCountIsPerTool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		calls []string
		want  map[string]int
	}{
		{name: "two tools", calls: []string{"fake__echo", "fake__post", "fake__echo"}, want: map[string]int{"fake__echo": 2, "fake__post": 1}},
		{name: "one tool", calls: []string{"fake__post", "fake__post"}, want: map[string]int{"fake__echo": 0, "fake__post": 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			f.b = jobBroker(f, j, allowAll{}, nil)
			for _, tool := range tc.calls {
				if res := call(t, f, jobCaller(), tool, `{}`); res.IsError {
					t.Fatalf("%s: %+v", tool, res)
				}
			}
			for tool, n := range tc.want {
				if j.count(tool) != n {
					t.Fatalf("counts %v, want %v", j.calls, tc.want)
				}
			}
			for _, asked := range j.runCallsAskedOf {
				if asked != "run-1 fake__echo" && asked != "run-1 fake__post" {
					t.Fatalf("count read as %q", asked)
				}
			}
		})
	}
}

// An org policy that does not allow a job's call refuses it: a deny, and
// require_approval too, since nobody is there to approve it. It never
// becomes a plan, is not forwarded and is not counted.
func TestAJobsCallThePolicyDoesNotAllowIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tool string
		d          policy.Decision
		want       string
	}{
		{name: "a write the policy wants approved", tool: "fake__post",
			d:    policy.Decision{Effect: policy.RequireApproval, Reason: "Sends need a person."},
			want: reasons.Msg(reasons.MsgJobCallNeedsApproval, "fake__post", "Sends need a person")},
		{name: "a read the policy wants approved", tool: "fake__echo",
			d:    policy.Decision{Effect: policy.RequireApproval, Reason: "Reads need a person."},
			want: reasons.Msg(reasons.MsgJobCallNeedsApproval, "fake__echo", "Reads need a person")},
		{name: "a write the policy denies", tool: "fake__post",
			d:    policy.Decision{Effect: policy.Deny, Reason: "No sends today."},
			want: reasons.Msg(reasons.MsgJobCallDeniedByOrgRule, "fake__post", "No sends today")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			f.b = jobBroker(f, j, decided{tc.d}, nil)
			res := call(t, f, jobCaller(), tc.tool, `{}`)
			if !res.IsError || text(t, res) != tc.want {
				t.Fatalf("got %+v, want %q", res, tc.want)
			}
			if m, ok := res.StructuredContent.(map[string]any); !ok || m["outcome"] != broker.DeniedOutcome {
				t.Fatalf("structured content %#v", res.StructuredContent)
			}
			pending, _ := f.db.Plans().Pending(ctx, "alice")
			if len(pending) != 0 || len(f.fake.Calls()) != 0 || j.count(tc.tool) != 0 {
				t.Fatalf("plans %+v, forwarded %v, count %d", pending, f.fake.Calls(), j.count(tc.tool))
			}
		})
	}
}

// Many calls of one tool at once, as a script's Promise.all makes them,
// with each read of the count taking a store round trip: with no limit
// every one is forwarded and counted, however often its add loses to
// another; with a limit of n exactly n are forwarded.
func TestParallelCallsOfOneToolAreAllCountedAndHoldALimit(t *testing.T) {
	t.Parallel()
	const parallel = 40
	for _, tc := range []struct {
		name      string
		limit     int
		forwarded int
	}{
		{name: "no limiting rule", forwarded: parallel},
		{name: "at most 10 calls a run", limit: 10, forwarded: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			j := granted(f.conn)
			j.delay, j.gate, j.opened = 5*time.Millisecond, parallel, make(chan struct{})
			f.b = jobBroker(f, j, &counting{n: tc.limit}, nil)
			var ok, denied, other atomic.Int32
			var wg sync.WaitGroup
			for range parallel {
				wg.Add(1)
				go func() {
					defer wg.Done()
					res, _ := f.b.Call(ctx, jobCaller(), "fake__echo", []byte(`{}`))
					switch m, _ := res.StructuredContent.(map[string]any); {
					case !res.IsError:
						ok.Add(1)
					case m["outcome"] == broker.DeniedOutcome:
						denied.Add(1)
					default:
						other.Add(1)
					}
				}()
			}
			wg.Wait()
			if int(ok.Load()) != tc.forwarded || int(denied.Load()) != parallel-tc.forwarded || other.Load() != 0 {
				t.Fatalf("ok %d, denied %d, other %d; want %d forwarded", ok.Load(), denied.Load(), other.Load(), tc.forwarded)
			}
			if got := len(f.fake.Calls()); got != tc.forwarded {
				t.Fatalf("forwarded %d, want %d", got, tc.forwarded)
			}
			if got := j.count("fake__echo"); got != tc.forwarded {
				t.Fatalf("count %d, want %d", got, tc.forwarded)
			}
		})
	}
}

func (j *jobs) Log(_ context.Context, c model.RunCallEntry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.logged = append(j.logged, c)
	return nil
}

func (j *jobs) callLog() []model.RunCallEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]model.RunCallEntry(nil), j.logged...)
}

// Every call of a job's run is kept for the run's activity, allowed or
// refused, with a summary of what it asked: the arguments that say what
// the call is about, never a body or anything else.
func TestEveryCallOfARunIsLoggedWithWhatItAskedAndNeverItsBody(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{policy: &counting{}})
	j := granted(f.conn)
	f.b = jobBroker(f, j, &counting{}, nil)
	args := `{"to":["alice@example.com","bob@example.com"],"subject":"Morning PR summary","body":"secret findings","token":"abc","owner":"example-org","perPage":30,"draft":true}`
	if res := call(t, f, jobCaller(), "fake__post", args); res.IsError {
		t.Fatalf("allowed call: %+v", res)
	}
	j.grant.Connectors.Calls = j.grant.Connectors.Calls[:1] // fake__post is no longer listed
	refused := call(t, f, jobCaller(), "fake__post", `{"subject":"again"}`)
	if !refused.IsError {
		t.Fatalf("a call off the list was not refused: %+v", refused)
	}

	got := j.callLog()
	if len(got) != 2 {
		t.Fatalf("logged %d calls, want 2: %+v", len(got), got)
	}
	sent := got[0]
	wantAsked := []model.Asked{{Name: "to", Value: "alice@example.com, bob@example.com"}, {Name: "subject", Value: "Morning PR summary"}, {Name: "owner", Value: "example-org"}, {Name: "perPage", Value: "30"}}
	if sent.JobID != "job-1" || sent.RunID != "run-1" || sent.Attempt != "nightly-run-1-abcde" || sent.Tool != "fake__post" ||
		!sent.Allowed || sent.Outcome != "ok" || sent.Message != "" || !reflect.DeepEqual(sent.Asked, wantAsked) || sent.At.IsZero() {
		t.Errorf("allowed call logged as %+v", sent)
	}
	no := got[1]
	if no.Allowed || !strings.HasPrefix(no.Outcome, "denied_") || no.Message == "" || !reflect.DeepEqual(no.Asked, []model.Asked{{Name: "subject", Value: "again"}}) {
		t.Errorf("refused call logged as %+v", no)
	}
}
